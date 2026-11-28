package user

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
)

func fixture(t *testing.T) (*UserManager, engine.Order, engine.Order) {
	t.Helper()
	um := &UserManager{Users: map[string]*User{
		"buyer":  {Id: "buyer", Saldo: 2000, Inventory: map[string]int64{}, InventoryCativo: map[string]int64{}},
		"seller": {Id: "seller", Inventory: map[string]int64{"PETR4": 10}, InventoryCativo: map[string]int64{}},
	}, Reservas: map[string]*Reserva{}}
	b := engine.Order{Id: "buy", IdUser: "buyer", Ticker: "PETR4", Price: 100, Quantity: 10, OrderSide: engine.Buy, CreateAt: time.Now()}
	s := engine.Order{Id: "sell", IdUser: "seller", Ticker: "PETR4", Price: 90, Quantity: 10, OrderSide: engine.Sell, CreateAt: time.Now()}
	return um, b, s
}
func reserveBoth(t *testing.T, um *UserManager, b, s engine.Order) {
	t.Helper()
	if err := um.LockerPreTrade(b); err != nil {
		t.Fatal(err)
	}
	if err := um.LockerPreTrade(s); err != nil {
		t.Fatal(err)
	}
}
func execution(t *testing.T, id string, q int64) engine.Trade {
	t.Helper()
	// JSON segue o contrato, sem depender dos nomes Go dos campos de IDs.
	raw := fmt.Sprintf(`{"id_trade":%q,"buy_order_id":"buy","sell_order_id":"sell","buy_sell_id":"sell","id_buy":"buyer","id_sell":"seller","ticker":"PETR4","price":90,"quantity":%d,"buyer_price":100,"TradeAt":"2026-10-27T12:00:00Z"}`, id, q)
	var trade engine.Trade
	if err := json.Unmarshal([]byte(raw), &trade); err != nil {
		t.Fatal(err)
	}
	return trade
}
func dump(t *testing.T, um *UserManager) string {
	t.Helper()
	um.RLock()
	defer um.RUnlock()
	raw, err := json.Marshal(struct {
		Users    map[string]*User
		Reserves map[string]*Reserva
	}{um.Users, um.Reservas})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
func unchanged(t *testing.T, um *UserManager, f func() error) {
	t.Helper()
	before := dump(t, um)
	func() {
		defer func() {
			if p := recover(); p != nil {
				t.Errorf("operação causou panic: %v", p)
			}
		}()
		_ = f()
	}()
	if after := dump(t, um); after != before {
		t.Fatalf("operação inválida/repetida alterou estado\nantes: %s\ndepois: %s", before, after)
	}
}
func requireRejected(t *testing.T, um *UserManager, f func() error) {
	t.Helper()
	unchanged(t, um, func() error {
		err := f()
		if err == nil {
			t.Error("operação inválida aceita")
		}
		return err
	})
}
func finalPartial(t *testing.T, um *UserManager) {
	t.Helper()
	b, s := um.Users["buyer"], um.Users["seller"]
	if b.Saldo != 1640 || b.SaldoCativo != 0 || b.Inventory["PETR4"] != 4 || b.InventoryCativo["PETR4"] != 0 || s.Saldo != 360 || s.SaldoCativo != 0 || s.Inventory["PETR4"] != 6 || s.InventoryCativo["PETR4"] != 0 || len(um.Reservas) != 0 {
		t.Fatalf("resultado parcial/cancelado incorreto: %s", dump(t, um))
	}
}
func TestConsistencyPartialSettlementThenCancel(t *testing.T) {
	um, b, s := fixture(t)
	reserveBoth(t, um, b, s)
	tr := execution(t, "partial", 4)
	if err := um.RegistrarExecucao(tr); err != nil {
		t.Fatal(err)
	}
	if um.Reservas[b.Id].OpenQuantity != 6 || um.Reservas[b.Id].PendingQuantity != 4 || um.Users[b.IdUser].SaldoCativo != 1000 {
		t.Fatal("registro não preservou recursos/quantidades")
	}
	if err := um.LiquidarTrade(tr); err != nil {
		t.Fatal(err)
	}
	if err := um.EstornarMargem(&b); err != nil {
		t.Fatal(err)
	}
	if err := um.EstornarMargem(&s); err != nil {
		t.Fatal(err)
	}
	finalPartial(t, um)
}
func TestConsistencyCancelBeforeSettlement(t *testing.T) {
	um, b, s := fixture(t)
	reserveBoth(t, um, b, s)
	tr := execution(t, "pending", 4)
	if err := um.RegistrarExecucao(tr); err != nil {
		t.Fatal(err)
	}
	if err := um.EstornarMargem(&b); err != nil {
		t.Fatal(err)
	}
	if err := um.EstornarMargem(&s); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{b.Id, s.Id} {
		r := um.Reservas[id]
		if r == nil || r.OpenQuantity != 0 || r.PendingQuantity != 4 {
			t.Fatalf("reserva pendente removida/liberada: %s", dump(t, um))
		}
	}
	if err := um.LiquidarTrade(tr); err != nil {
		t.Fatal(err)
	}
	finalPartial(t, um)
}
func TestConsistencyFullSettlement(t *testing.T) {
	um, b, s := fixture(t)
	reserveBoth(t, um, b, s)
	tr := execution(t, "full", 10)
	if err := um.RegistrarExecucao(tr); err != nil {
		t.Fatal(err)
	}
	if err := um.LiquidarTrade(tr); err != nil {
		t.Fatal(err)
	}
	if um.Users["buyer"].Saldo != 1100 || um.Users["buyer"].SaldoCativo != 0 || um.Users["buyer"].Inventory["PETR4"] != 10 || um.Users["seller"].Saldo != 900 || um.Users["seller"].InventoryCativo["PETR4"] != 0 || len(um.Reservas) != 0 {
		t.Fatal(dump(t, um))
	}
}
func TestConsistencyDuplicateRegistration(t *testing.T) {
	um, b, s := fixture(t)
	reserveBoth(t, um, b, s)
	tr := execution(t, "duplicate", 2)
	if err := um.RegistrarExecucao(tr); err != nil {
		t.Fatal(err)
	}
	unchanged(t, um, func() error { return um.RegistrarExecucao(tr) })
}
func TestConsistencyDuplicateSettlementMustNotConsumeOtherTrade(t *testing.T) {
	um, b, s := fixture(t)
	reserveBoth(t, um, b, s)
	a, z := execution(t, "A", 2), execution(t, "B", 3)
	if err := um.RegistrarExecucao(a); err != nil {
		t.Fatal(err)
	}
	if err := um.RegistrarExecucao(z); err != nil {
		t.Fatal(err)
	}
	if err := um.LiquidarTrade(a); err != nil {
		t.Fatal(err)
	}
	unchanged(t, um, func() error { return um.LiquidarTrade(a) })
	if err := um.LiquidarTrade(z); err != nil {
		t.Fatalf("duplicata comprometeu a outra execução: %v", err)
	}
}
func TestConsistencyConflictingTradeID(t *testing.T) {
	um, b, s := fixture(t)
	reserveBoth(t, um, b, s)
	if err := um.RegistrarExecucao(execution(t, "same-id", 2)); err != nil {
		t.Fatal(err)
	}
	requireRejected(t, um, func() error { return um.RegistrarExecucao(execution(t, "same-id", 3)) })
}
func TestConsistencyCancelTwice(t *testing.T) {
	um, b, _ := fixture(t)
	if err := um.LockerPreTrade(b); err != nil {
		t.Fatal(err)
	}
	if err := um.EstornarMargem(&b); err != nil {
		t.Fatal(err)
	}
	unchanged(t, um, func() error { return um.EstornarMargem(&b) })
	if um.Users[b.IdUser].Saldo != 2000 || um.Users[b.IdUser].SaldoCativo != 0 || len(um.Reservas) != 0 {
		t.Fatal(dump(t, um))
	}
}
func TestConsistencyCancelIdentityAndNil(t *testing.T) {
	for _, name := range []string{"nil", "user", "ticker", "side"} {
		t.Run(name, func(t *testing.T) {
			um, b, _ := fixture(t)
			if err := um.LockerPreTrade(b); err != nil {
				t.Fatal(err)
			}
			wrong := b
			switch name {
			case "nil":
				requireRejected(t, um, func() error { return um.EstornarMargem(nil) })
				return
			case "user":
				wrong.IdUser = "seller"
			case "ticker":
				wrong.Ticker = "OTHER"
			case "side":
				wrong.OrderSide = engine.Sell
			}
			requireRejected(t, um, func() error { return um.EstornarMargem(&wrong) })
		})
	}
}
func TestConsistencyInvalidOrders(t *testing.T) {
	for _, name := range []string{"zero_qty", "negative_qty", "zero_price", "negative_price", "side", "id", "ticker", "cash", "stock", "overflow"} {
		t.Run(name, func(t *testing.T) {
			um, b, s := fixture(t)
			o := b
			switch name {
			case "zero_qty":
				o.Quantity = 0
			case "negative_qty":
				o.Quantity = -1
			case "zero_price":
				o.Price = 0
			case "negative_price":
				o.Price = -1
			case "side":
				o.OrderSide = 3
			case "id":
				o.Id = ""
			case "ticker":
				o.Ticker = ""
			case "cash":
				o.Quantity = 21
			case "stock":
				o = s
				o.Quantity = 11
			case "overflow":
				o.Price = 4
				o.Quantity = 4611686018427387905
			}
			requireRejected(t, um, func() error { return um.LockerPreTrade(o) })
		})
	}
}
func TestConsistencyRegistrationRejectsWithoutPartialMutation(t *testing.T) {
	for _, name := range []string{"quantity", "price", "user", "ticker"} {
		t.Run(name, func(t *testing.T) {
			um, b, s := fixture(t)
			reserveBoth(t, um, b, s)
			tr := execution(t, "invalid", 4)
			switch name {
			case "quantity":
				tr.QuantitySell = 11
			case "price":
				tr.PriceSell = 101
			case "user":
				tr.IdBuy = "seller"
			case "ticker":
				tr.Ticker = "OTHER"
			}
			requireRejected(t, um, func() error { return um.RegistrarExecucao(tr) })
		})
	}
}
func TestConsistencyConcurrentCancelAndSettlement(t *testing.T) {
	for i := 0; i < 100; i++ {
		um, b, s := fixture(t)
		reserveBoth(t, um, b, s)
		tr := execution(t, fmt.Sprint("race-", i), 4)
		if err := um.RegistrarExecucao(tr); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		errs := make(chan error, 3)
		var wg sync.WaitGroup
		for _, f := range []func() error{func() error { return um.EstornarMargem(&b) }, func() error { return um.EstornarMargem(&s) }, func() error { return um.LiquidarTrade(tr) }} {
			wg.Add(1)
			go func(f func() error) { defer wg.Done(); <-start; errs <- f() }(f)
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("iteração %d: %v", i, err)
			}
		}
		finalPartial(t, um)
	}
}
