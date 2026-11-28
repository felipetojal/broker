package user

import (
	"errors"
	"math"
	"sync"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
)

var (
	ErrUserNotFound         = errors.New("usuário não encontrado no sistema")
	ErrInsufficientFunds    = errors.New("saldo financeiro insuficiente")
	ErrInsufficientAssets   = errors.New("quantidade de ativos insuficiente em carteira")
	ErrTradeInvalidQuantity = errors.New("trade com quantidade inválida")
	ErrTradeInvalidPrice    = errors.New("trade com preço inválido")
	ErrReserveExists        = errors.New("ID da ordem já utilizado")
	ErrBuyReserveNotExists  = errors.New("reserva da compra não existe")
	ErrSellReserveNotExists = errors.New("reserva da venda não existe")
	ErrReserveNotExists     = errors.New("reserva não existe")
	ErrArithmeticOverflow   = errors.New("operação excede os limites de int64")
	ErrInvalidReserve       = errors.New("reserva ou recursos em estado inválido")
	ErrTradeNotRegistered   = errors.New("execução ainda não registrada")
	ErrTradeIDConflict      = errors.New("TradeID reutilizado com dados diferentes")
)

type Reserva struct {
	OrderID         string
	UserID          string
	Ticker          string
	Side            engine.OrderSide
	LimitPrice      int64
	OpenQuantity    int64
	PendingQuantity int64
}

type User struct {
	Id              string
	Saldo           int64
	SaldoCativo     int64
	Inventory       map[string]int64
	InventoryCativo map[string]int64
}

// Guarda os dados relevantes da execução, sem ponteiros para ordens mutáveis.
// Horário em UTC normaliza localização e remove diferenças do relógio monotônico.
type tradeIdentity struct {
	BuyOrder, SellOrder, Buyer, Seller, Ticker string
	Price, BuyerPrice, Quantity                int64
	At                                         string
}

type executionRecord struct {
	Identity tradeIdentity
	Settled  bool
}

type UserManager struct {
	Users    map[string]*User
	Reservas map[string]*Reserva

	// Mantidos depois de encerrar a reserva: sua remoção não libera os IDs.
	// São registros EM MEMÓRIA; recovery precisa persistir/restaurar esses dados.
	usedOrderIDs map[string]struct{}
	executions   map[string]executionRecord
	sync.RWMutex
}

func identityOf(t engine.Trade) tradeIdentity {
	return tradeIdentity{
		BuyOrder: t.IdBuyOrder, SellOrder: t.IdSellOrder,
		Buyer: t.IdBuy, Seller: t.IdSell, Ticker: t.Ticker,
		Price: t.PriceSell, BuyerPrice: t.PriceBuy, Quantity: t.QuantitySell,
		At: t.TradeAt.UTC().Format(time.RFC3339Nano),
	}
}

// Estes helpers aceitam somente recursos/quantidades não negativos.
func addResource(a, b int64) (int64, error) {
	if a < 0 || b < 0 {
		return 0, ErrInvalidReserve
	}
	if b > math.MaxInt64-a {
		return 0, ErrArithmeticOverflow
	}
	return a + b, nil
}

func multiplyResource(a, b int64) (int64, error) {
	if a < 0 || b < 0 {
		return 0, ErrInvalidReserve
	}
	if a != 0 && b > math.MaxInt64/a {
		return 0, ErrArithmeticOverflow
	}
	return a * b, nil
}

func validateAccount(u *User, id, ticker string) error {
	if u == nil || u.Id != id {
		return ErrUserNotFound
	}
	if u.Saldo < 0 || u.SaldoCativo < 0 || u.Inventory[ticker] < 0 || u.InventoryCativo[ticker] < 0 {
		return ErrInvalidReserve
	}
	return nil
}

// Só inicializa mapas depois de concluir todas as validações da operação.
func initializeInventory(u *User) {
	if u.Inventory == nil {
		u.Inventory = make(map[string]int64)
	}
	if u.InventoryCativo == nil {
		u.InventoryCativo = make(map[string]int64)
	}
}

func (um *UserManager) LockerPreTrade(o engine.Order) error {
	um.Lock()
	defer um.Unlock()

	if o.Id == "" || o.IdUser == "" || o.Ticker == "" {
		return errors.New("ID, usuário e ticker são obrigatórios")
	}
	if o.OrderSide != engine.Buy && o.OrderSide != engine.Sell {
		return errors.New("lado inválido")
	}
	if o.Quantity <= 0 {
		return ErrTradeInvalidQuantity
	}
	if o.Price <= 0 {
		return ErrTradeInvalidPrice
	}
	if _, exists := um.usedOrderIDs[o.Id]; exists {
		return ErrReserveExists
	}
	if _, exists := um.Reservas[o.Id]; exists {
		return ErrReserveExists
	}
	u := um.Users[o.IdUser]
	if err := validateAccount(u, o.IdUser, o.Ticker); err != nil {
		return err
	}

	var cost, newLocked int64
	var err error
	if o.OrderSide == engine.Buy {
		cost, err = multiplyResource(o.Price, o.Quantity)
		if err != nil {
			return err
		}
		if cost > u.Saldo {
			return ErrInsufficientFunds
		}
		newLocked, err = addResource(u.SaldoCativo, cost)
	} else {
		if o.Quantity > u.Inventory[o.Ticker] {
			return ErrInsufficientAssets
		}
		newLocked, err = addResource(u.InventoryCativo[o.Ticker], o.Quantity)
	}
	if err != nil {
		return err
	}

	// Commit em memória: não há validações nem retornos de erro após este ponto.
	initializeInventory(u)
	if o.OrderSide == engine.Buy {
		u.Saldo -= cost
		u.SaldoCativo = newLocked
	} else {
		u.Inventory[o.Ticker] -= o.Quantity
		u.InventoryCativo[o.Ticker] = newLocked
	}
	if um.Reservas == nil {
		um.Reservas = make(map[string]*Reserva)
	}
	if um.usedOrderIDs == nil {
		um.usedOrderIDs = make(map[string]struct{})
	}
	um.Reservas[o.Id] = &Reserva{
		OrderID: o.Id, UserID: o.IdUser, Ticker: o.Ticker, Side: o.OrderSide,
		LimitPrice: o.Price, OpenQuantity: o.Quantity,
	}
	um.usedOrderIDs[o.Id] = struct{}{}
	return nil
}

// Deve ser chamado somente enquanto um.Lock estiver adquirido.
func (um *UserManager) tradeReserves(t engine.Trade) (*Reserva, *Reserva, error) {
	if t.IdTrade == "" || t.IdBuyOrder == "" || t.IdSellOrder == "" ||
		t.IdBuyOrder == t.IdSellOrder || t.IdBuy == "" || t.IdSell == "" || t.Ticker == "" {
		return nil, nil, errors.New("identificação da execução inválida")
	}
	if t.QuantitySell <= 0 {
		return nil, nil, ErrTradeInvalidQuantity
	}
	b, s := um.Reservas[t.IdBuyOrder], um.Reservas[t.IdSellOrder]
	if b == nil {
		return nil, nil, ErrBuyReserveNotExists
	}
	if s == nil {
		return nil, nil, ErrSellReserveNotExists
	}
	if b.OrderID != t.IdBuyOrder || s.OrderID != t.IdSellOrder ||
		b.Side != engine.Buy || s.Side != engine.Sell ||
		b.UserID != t.IdBuy || s.UserID != t.IdSell ||
		b.Ticker != t.Ticker || s.Ticker != t.Ticker {
		return nil, nil, errors.New("reservas incompatíveis com o trade")
	}
	if b.OpenQuantity < 0 || b.PendingQuantity < 0 || s.OpenQuantity < 0 || s.PendingQuantity < 0 {
		return nil, nil, ErrInvalidReserve
	}
	if b.LimitPrice <= 0 || s.LimitPrice <= 0 || t.PriceSell <= 0 ||
		t.PriceSell > b.LimitPrice || t.PriceSell < s.LimitPrice || t.PriceBuy != b.LimitPrice {
		return nil, nil, ErrTradeInvalidPrice
	}
	return b, s, nil
}

func (um *UserManager) RegistrarExecucao(t engine.Trade) error {
	um.Lock()
	defer um.Unlock()
	if t.IdTrade == "" {
		return errors.New("TradeID obrigatório")
	}
	identity := identityOf(t)
	if previous, exists := um.executions[t.IdTrade]; exists {
		if previous.Identity != identity {
			return ErrTradeIDConflict
		}
		return nil // Já registrado, inclusive quando já liquidado.
	}
	b, s, err := um.tradeReserves(t)
	if err != nil {
		return err
	}
	if t.QuantitySell > b.OpenQuantity || t.QuantitySell > s.OpenQuantity {
		return ErrTradeInvalidQuantity
	}
	if err := validateAccount(um.Users[t.IdBuy], t.IdBuy, t.Ticker); err != nil {
		return err
	}
	if err := validateAccount(um.Users[t.IdSell], t.IdSell, t.Ticker); err != nil {
		return err
	}
	newBuyPending, err := addResource(b.PendingQuantity, t.QuantitySell)
	if err != nil {
		return err
	}
	newSellPending, err := addResource(s.PendingQuantity, t.QuantitySell)
	if err != nil {
		return err
	}
	if _, err := multiplyResource(t.QuantitySell, b.LimitPrice); err != nil {
		return err
	}

	b.OpenQuantity -= t.QuantitySell
	b.PendingQuantity = newBuyPending
	s.OpenQuantity -= t.QuantitySell
	s.PendingQuantity = newSellPending
	if um.executions == nil {
		um.executions = make(map[string]executionRecord)
	}
	um.executions[t.IdTrade] = executionRecord{Identity: identity}
	return nil
}

func (um *UserManager) LiquidarTrade(t engine.Trade) error {
	um.Lock()
	defer um.Unlock()
	previous, exists := um.executions[t.IdTrade]
	if !exists {
		return ErrTradeNotRegistered
	}
	if previous.Identity != identityOf(t) {
		return ErrTradeIDConflict
	}
	if previous.Settled {
		return nil
	} // Não depende de reservas já removidas.
	b, s, err := um.tradeReserves(t)
	if err != nil {
		return err
	}
	if t.QuantitySell > b.PendingQuantity || t.QuantitySell > s.PendingQuantity {
		return ErrTradeInvalidQuantity
	}
	buyer, seller := um.Users[t.IdBuy], um.Users[t.IdSell]
	if err := validateAccount(buyer, t.IdBuy, t.Ticker); err != nil {
		return err
	}
	if err := validateAccount(seller, t.IdSell, t.Ticker); err != nil {
		return err
	}
	reserved, err := multiplyResource(t.QuantitySell, b.LimitPrice)
	if err != nil {
		return err
	}
	paid, err := multiplyResource(t.QuantitySell, t.PriceSell)
	if err != nil {
		return err
	}
	if buyer.SaldoCativo < reserved {
		return ErrInsufficientFunds
	}
	if seller.InventoryCativo[t.Ticker] < t.QuantitySell {
		return ErrInsufficientAssets
	}
	newInventory, err := addResource(buyer.Inventory[t.Ticker], t.QuantitySell)
	if err != nil {
		return err
	}

	var newBuyerBalance, newSellerBalance int64
	if buyer == seller {
		// A mesma conta recebe o preço pago e a diferença do limite: soma reserved.
		newBuyerBalance, err = addResource(buyer.Saldo, reserved)
	} else {
		newBuyerBalance, err = addResource(buyer.Saldo, reserved-paid)
		if err == nil {
			newSellerBalance, err = addResource(seller.Saldo, paid)
		}
	}
	if err != nil {
		return err
	}

	// Todas as validações terminaram: aplicar ambos os lados sob o mesmo lock.
	initializeInventory(buyer)
	initializeInventory(seller)
	buyer.Saldo = newBuyerBalance
	buyer.SaldoCativo -= reserved
	buyer.Inventory[t.Ticker] = newInventory
	if buyer != seller {
		seller.Saldo = newSellerBalance
	}
	seller.InventoryCativo[t.Ticker] -= t.QuantitySell
	b.PendingQuantity -= t.QuantitySell
	s.PendingQuantity -= t.QuantitySell
	previous.Settled = true
	um.executions[t.IdTrade] = previous
	um.removeEmptyReserve(t.IdBuyOrder)
	um.removeEmptyReserve(t.IdSellOrder)
	return nil
}

func (um *UserManager) EstornarMargem(o *engine.Order) error {
	if o == nil {
		return errors.New("ordem inválida")
	}
	um.Lock()
	defer um.Unlock()
	r := um.Reservas[o.Id]
	if r == nil {
		return ErrReserveNotExists
	}
	if r.OrderID != o.Id || r.UserID != o.IdUser || r.Ticker != o.Ticker || r.Side != o.OrderSide {
		return errors.New("ordem incompatível com a reserva")
	}
	if r.Side != engine.Buy && r.Side != engine.Sell {
		return ErrInvalidReserve
	}
	if r.OpenQuantity <= 0 {
		return errors.New("não existe quantidade aberta para cancelar")
	}
	if r.PendingQuantity < 0 || r.LimitPrice <= 0 {
		return ErrInvalidReserve
	}
	u := um.Users[r.UserID]
	if err := validateAccount(u, r.UserID, r.Ticker); err != nil {
		return err
	}
	var released, available int64
	var err error
	if r.Side == engine.Buy {
		released, err = multiplyResource(r.OpenQuantity, r.LimitPrice)
		if err != nil {
			return err
		}
		if u.SaldoCativo < released {
			return ErrInsufficientFunds
		}
		available, err = addResource(u.Saldo, released)
	} else {
		released = r.OpenQuantity
		if u.InventoryCativo[r.Ticker] < released {
			return ErrInsufficientAssets
		}
		available, err = addResource(u.Inventory[r.Ticker], released)
	}
	if err != nil {
		return err
	}

	initializeInventory(u)
	if r.Side == engine.Buy {
		u.Saldo = available
		u.SaldoCativo -= released
	} else {
		u.Inventory[r.Ticker] = available
		u.InventoryCativo[r.Ticker] -= released
	}
	r.OpenQuantity = 0
	um.removeEmptyReserve(o.Id)
	return nil
}

// Chamado somente sob o lock do UserManager.
func (um *UserManager) removeEmptyReserve(id string) {
	r := um.Reservas[id]
	if r != nil && r.OpenQuantity == 0 && r.PendingQuantity == 0 {
		delete(um.Reservas, id)
	}
}

// Startup only: completed payloads do not move any financial resources.
func (um *UserManager) RestoreSettledExecution(t engine.Trade) error {
	um.Lock()
	defer um.Unlock()
	if t.IdTrade == "" || t.TradeAt.IsZero() {
		return ErrTradeNotRegistered
	}
	identity := identityOf(t)
	if previous, exists := um.executions[t.IdTrade]; exists {
		if previous.Identity != identity {
			return ErrTradeIDConflict
		}
		if !previous.Settled {
			return ErrInvalidReserve
		}
		return nil
	}
	if um.executions == nil {
		um.executions = make(map[string]executionRecord)
	}
	um.executions[t.IdTrade] = executionRecord{Identity: identity, Settled: true}
	if um.usedOrderIDs == nil {
		um.usedOrderIDs = make(map[string]struct{})
	}
	um.usedOrderIDs[t.IdBuyOrder] = struct{}{}
	um.usedOrderIDs[t.IdSellOrder] = struct{}{}
	return nil
}
func (um *UserManager) RememberOrderID(id string) {
	um.Lock()
	defer um.Unlock()
	if um.usedOrderIDs == nil {
		um.usedOrderIDs = make(map[string]struct{})
	}
	um.usedOrderIDs[id] = struct{}{}
}
