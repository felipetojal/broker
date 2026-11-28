// Package randomtrader contains the strategy and its local accounting model.
// The exchange remains the authority; the runner reconciles this model with DB.
package randomtrader

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"time"
)

type Order struct {
	ID       string `json:"id"`
	User     string `json:"id_user"`
	Ticker   string `json:"ticker"`
	Price    int64  `json:"price"`
	Quantity int64  `json:"quantity"`
	Side     int    `json:"type"`
	Cancel   bool   `json:"cancel"`
}
type OpenOrder struct {
	Order
	Remaining  int64     `json:"remaining"`
	State      string    `json:"state"`
	Sent       time.Time `json:"sent"`
	Canceling  bool      `json:"canceling"`
	LastCancel time.Time `json:"last_cancel"`
}
type Account struct {
	Strategy     string `json:"strategy"`
	ID           string `json:"id"`
	Cash         int64  `json:"cash"`
	Stock        int64  `json:"stock"`
	InitialCash  int64  `json:"initial_cash"`
	InitialStock int64  `json:"initial_stock"`
	Bought       int64  `json:"bought"`
	Sold         int64  `json:"sold"`
	Accepted     int    `json:"accepted"`
	Rejected     int    `json:"rejected"`
	Canceled     int    `json:"canceled"`
}

// Both random and rule-based agents reuse the same reservations/accounting.
type Decider interface {
	Decide(*Ledger, string, string, string, time.Time) (Order, string)
}
type DecisionInfo struct {
	WindowReady   bool    `json:"window_ready"`
	Strategy      string  `json:"strategy"`
	Baseline      int64   `json:"baseline_price"`
	Observed      int64   `json:"observed_price"`
	ChangePct     float64 `json:"change_pct"`
	ThresholdPct  float64 `json:"threshold_pct"`
	WindowSeconds float64 `json:"window_seconds"`
	Signal        string  `json:"signal"`
}
type Trade struct {
	ID         string    `json:"id_trade"`
	BuyOrder   string    `json:"buy_order_id"`
	SellOrder  string    `json:"sell_order_id"`
	LegacySell string    `json:"buy_sell_id,omitempty"`
	Buyer      string    `json:"id_buy"`
	Seller     string    `json:"id_sell"`
	Ticker     string    `json:"ticker"`
	Price      int64     `json:"price"`
	Quantity   int64     `json:"quantity"`
	BuyerPrice int64     `json:"buyer_price"`
	At         time.Time `json:"TradeAt"`
}

func (t Trade) Normalized() Trade {
	if t.SellOrder == "" {
		t.SellOrder = t.LegacySell
	}
	t.LegacySell = ""
	t.At = t.At.UTC()
	return t
}

type Ledger struct {
	Accounts map[string]*Account
	Orders   map[string]*OpenOrder
	Seen     map[string]Trade
	Trades   []Trade
	Mark     int64
	LastMark time.Time
}

func New(accounts []*Account, mark int64) *Ledger {
	l := &Ledger{Accounts: map[string]*Account{}, Orders: map[string]*OpenOrder{}, Seen: map[string]Trade{}, Mark: mark}
	for _, a := range accounts {
		a.InitialCash = a.Cash
		a.InitialStock = a.Stock
		l.Accounts[a.ID] = a
	}
	return l
}
func (l *Ledger) Available(id string) (cash, stock int64) {
	a := l.Accounts[id]
	cash, stock = a.Cash, a.Stock
	for _, o := range l.Orders {
		if o.User == id && o.Remaining > 0 && o.State != "rejected" {
			if o.Side == 1 {
				cash -= o.Price * o.Remaining
			} else {
				stock -= o.Remaining
			}
		}
	}
	return
}
func (l *Ledger) OpenCount(id string) int {
	n := 0
	for _, o := range l.Orders {
		if o.User == id && o.Remaining > 0 && o.State != "rejected" {
			n++
		}
	}
	return n
}
func (l *Ledger) Add(o Order, now time.Time) error {
	if l.Accounts[o.User] == nil || o.ID == "" || o.Ticker == "" || o.Price <= 0 || o.Quantity <= 0 || (o.Side != 1 && o.Side != 2) || o.Price > math.MaxInt64/o.Quantity {
		return fmt.Errorf("ordem inválida")
	}
	if l.Orders[o.ID] != nil {
		return fmt.Errorf("ID repetido")
	}
	cash, stock := l.Available(o.User)
	if (o.Side == 1 && cash < o.Price*o.Quantity) || (o.Side == 2 && stock < o.Quantity) {
		return fmt.Errorf("recursos disponíveis insuficientes")
	}
	for _, p := range l.Orders {
		if p.User == o.User && p.Ticker == o.Ticker && p.Remaining > 0 && p.State != "rejected" && p.Side != o.Side {
			if (o.Side == 1 && o.Price >= p.Price) || (o.Side == 2 && o.Price <= p.Price) {
				return fmt.Errorf("evitar cruzamento com ordem do próprio agente")
			}
		}
	}
	l.Orders[o.ID] = &OpenOrder{Order: o, Remaining: o.Quantity, State: "submitting", Sent: now}
	return nil
}
func (l *Ledger) Status(user, id, status string) error {
	o := l.Orders[id]
	if o == nil || o.User != user {
		return fmt.Errorf("resposta sem ordem conhecida: %s", id)
	}
	a := l.Accounts[user]
	switch status {
	case "accepted":
		if o.State == "submitting" {
			a.Accepted++
			o.State = "accepted"
		}
	case "canceled":
		o.Canceling = false
		o.State = "cancel_wait" // Reconcile committed fills before releasing the remainder.
	case "error":
		if o.Canceling {
			o.Canceling = false
			return nil
		} // Failed cancel never releases an unsettled reservation.
		if o.State == "submitting" {
			if o.Remaining != o.Quantity {
				return fmt.Errorf("rejeição depois de execução: estado incerto")
			}
			a.Rejected++
			o.Remaining = 0
			o.State = "rejected"
		}
	}
	return nil
}
func (l *Ledger) FinishCancel(id string) {
	o := l.Orders[id]
	if o != nil && o.State == "cancel_wait" {
		l.Accounts[o.User].Canceled++
		o.Remaining = 0
		o.State = "canceled"
	}
}
func (l *Ledger) Apply(t Trade) (bool, error) {
	t = t.Normalized()
	if old, ok := l.Seen[t.ID]; ok {
		if old != t {
			return false, fmt.Errorf("TradeID com payload conflitante: %s", t.ID)
		}
		return false, nil
	}
	if t.ID == "" || t.BuyOrder == "" || t.SellOrder == "" || t.BuyOrder == t.SellOrder || t.Quantity <= 0 || t.Price <= 0 || t.Price > math.MaxInt64/t.Quantity {
		return false, fmt.Errorf("trade inválido")
	}
	for _, v := range []struct {
		id, user string
		side     int
	}{{t.BuyOrder, t.Buyer, 1}, {t.SellOrder, t.Seller, 2}} {
		if l.Accounts[v.user] == nil {
			continue
		}
		o := l.Orders[v.id]
		if o == nil || o.User != v.user || o.Side != v.side || o.Ticker != t.Ticker || o.Remaining < t.Quantity || o.State == "rejected" || o.State == "canceled" {
			return false, fmt.Errorf("execução incompatível com ordem local: %s", v.id)
		}
		if (v.side == 1 && t.Price > o.Price) || (v.side == 2 && t.Price < o.Price) {
			return false, fmt.Errorf("execução fora do limite")
		}
	}
	cost := t.Quantity * t.Price
	if a := l.Accounts[t.Buyer]; a != nil && a.Cash < cost {
		return false, fmt.Errorf("saldo local insuficiente")
	}
	if a := l.Accounts[t.Seller]; a != nil && a.Stock < t.Quantity {
		return false, fmt.Errorf("inventário local insuficiente")
	}
	if a := l.Accounts[t.Buyer]; a != nil {
		if a.Stock > math.MaxInt64-t.Quantity {
			return false, fmt.Errorf("overflow de inventário")
		}
	}
	if a := l.Accounts[t.Seller]; a != nil && t.Buyer != t.Seller && a.Cash > math.MaxInt64-cost {
		return false, fmt.Errorf("overflow de saldo")
	}
	if a := l.Accounts[t.Buyer]; a != nil {
		a.Cash -= cost
		a.Stock += t.Quantity
		a.Bought += t.Quantity
		l.Orders[t.BuyOrder].Remaining -= t.Quantity
	}
	if a := l.Accounts[t.Seller]; a != nil {
		a.Cash += cost
		a.Stock -= t.Quantity
		a.Sold += t.Quantity
		l.Orders[t.SellOrder].Remaining -= t.Quantity
	}
	l.Seen[t.ID] = t
	l.Trades = append(l.Trades, t)
	if !t.At.Before(l.LastMark) {
		l.Mark = t.Price
		l.LastMark = t.At
	}
	return true, nil
}
func (l *Ledger) SortedOrders() []*OpenOrder {
	ids := make([]string, 0, len(l.Orders))
	for id := range l.Orders {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*OpenOrder, 0, len(ids))
	for _, id := range ids {
		out = append(out, l.Orders[id])
	}
	return out
}

type Strategy struct {
	RNG                            *rand.Rand
	Reference, Spread, MaxQuantity int64
	MaxOpen                        int
}

func (s *Strategy) Decide(l *Ledger, user, ticker, id string, now time.Time) (Order, string) {
	if l.OpenCount(user) >= s.MaxOpen {
		return Order{}, "aguardar: limite de ordens abertas"
	}
	o := Order{ID: id, User: user, Ticker: ticker, Side: s.RNG.Intn(2) + 1, Price: s.Reference + s.RNG.Int63n(2*s.Spread+1) - s.Spread, Quantity: 1 + s.RNG.Int63n(s.MaxQuantity)}
	cash, stock := l.Available(user)
	max := stock
	if o.Side == 1 {
		max = cash / o.Price
	}
	if o.Quantity > max {
		o.Quantity = max
	}
	if o.Quantity <= 0 {
		return Order{}, "aguardar: recursos disponíveis insuficientes"
	}
	if err := l.Add(o, now); err != nil {
		return Order{}, "aguardar: " + err.Error()
	}
	return o, "sorteio de lado, preço e quantidade; sem previsão de mercado"
}
