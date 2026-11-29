package user

import "sort"

// Position é a quantidade de um ativo, livre e reservada em ordens.
type Position struct {
	Available int64 `json:"available"`
	Reserved  int64 `json:"reserved"`
}

// OpenOrder é uma ordem que ainda tem quantidade no livro ou a liquidar.
type OpenOrder struct {
	ID       string `json:"id"`
	Ticker   string `json:"ticker"`
	Side     int8   `json:"type"`
	Price    int64  `json:"price"`
	Quantity int64  `json:"quantity"`         // ainda no livro
	Pending  int64  `json:"pending_quantity"` // executada, aguardando liquidação
}

// Snapshot é uma cópia consistente da conta de um único investidor.
type Snapshot struct {
	UserID       string              `json:"user_id"`
	Cash         int64               `json:"cash"`
	ReservedCash int64               `json:"reserved_cash"`
	Positions    map[string]Position `json:"positions"`
	Orders       []OpenOrder         `json:"orders"`
}

// AddUser disponibiliza em memória uma conta recém-persistida. Uma conta já
// carregada nunca é sobrescrita.
func (um *UserManager) AddUser(id string, cash int64, inventory map[string]int64) {
	um.Lock()
	defer um.Unlock()
	if um.Users == nil {
		um.Users = make(map[string]*User)
	}
	if _, exists := um.Users[id]; exists {
		return
	}
	u := &User{Id: id, Saldo: cash, Inventory: map[string]int64{}, InventoryCativo: map[string]int64{}}
	for ticker, quantity := range inventory {
		u.Inventory[ticker] = quantity
	}
	um.Users[id] = u
}

// Snapshot copia saldo, carteira e ordens abertas sob o mesmo lock.
func (um *UserManager) Snapshot(id string) (Snapshot, error) {
	um.RLock()
	defer um.RUnlock()
	u := um.Users[id]
	if u == nil {
		return Snapshot{}, ErrUserNotFound
	}
	s := Snapshot{UserID: id, Cash: u.Saldo, ReservedCash: u.SaldoCativo,
		Positions: map[string]Position{}, Orders: []OpenOrder{}}
	for ticker, quantity := range u.Inventory {
		s.Positions[ticker] = Position{Available: quantity}
	}
	for ticker, quantity := range u.InventoryCativo {
		p := s.Positions[ticker]
		p.Reserved = quantity
		s.Positions[ticker] = p
	}
	for _, r := range um.Reservas {
		if r.UserID == id {
			s.Orders = append(s.Orders, OpenOrder{ID: r.OrderID, Ticker: r.Ticker, Side: int8(r.Side),
				Price: r.LimitPrice, Quantity: r.OpenQuantity, Pending: r.PendingQuantity})
		}
	}
	sort.Slice(s.Orders, func(i, j int) bool { return s.Orders[i].ID < s.Orders[j].ID })
	return s, nil
}
