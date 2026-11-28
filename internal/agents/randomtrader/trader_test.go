package randomtrader

import (
	"math/rand"
	"testing"
	"time"
)

func fixture(t *testing.T) (*Ledger, Trade) {
	t.Helper()
	l := New([]*Account{{ID: "b", Cash: 1000, Stock: 0}, {ID: "s", Cash: 1000, Stock: 10}}, 100)
	for _, o := range []Order{{ID: "buy", User: "b", Ticker: "T", Price: 100, Quantity: 5, Side: 1}, {ID: "sell", User: "s", Ticker: "T", Price: 90, Quantity: 5, Side: 2}} {
		if err := l.Add(o, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := l.Status(o.User, o.ID, "accepted"); err != nil {
			t.Fatal(err)
		}
	}
	return l, Trade{ID: "t1", BuyOrder: "buy", SellOrder: "sell", Buyer: "b", Seller: "s", Ticker: "T", Price: 90, BuyerPrice: 100, Quantity: 2}
}
func TestPartialTradePriceImprovementAndDedup(t *testing.T) {
	l, tr := fixture(t)
	added, err := l.Apply(tr)
	if err != nil || !added {
		t.Fatal(err)
	}
	cash, stock := l.Available("b")
	if cash != 520 || stock != 2 {
		t.Fatalf("disponível=%d,%d", cash, stock)
	}
	if l.Accounts["b"].Cash+l.Accounts["s"].Cash != 2000 || l.Accounts["b"].Stock+l.Accounts["s"].Stock != 10 {
		t.Fatal("conservação violada")
	}
	added, err = l.Apply(tr)
	if err != nil || added {
		t.Fatal("broadcast por múltiplas conexões duplicou trade")
	}
	tr.Price = 91
	if _, err := l.Apply(tr); err == nil {
		t.Fatal("payload conflitante aceito")
	}
}
func TestCancelBeforeFillBroadcastKeepsFundsUntilReconciliation(t *testing.T) {
	l, tr := fixture(t)
	l.Orders["buy"].Canceling = true
	if err := l.Status("b", "buy", "canceled"); err != nil {
		t.Fatal(err)
	}
	cash, _ := l.Available("b")
	if cash != 500 {
		t.Fatal("reserva liberada antes dos fills atrasados")
	}
	if _, err := l.Apply(tr); err != nil {
		t.Fatal(err)
	}
	l.FinishCancel("buy")
	cash, _ = l.Available("b")
	if cash != 820 || l.OpenCount("b") != 0 {
		t.Fatal("cancelamento reconciliado incorreto")
	}
	if added, err := l.Apply(tr); err != nil || added {
		t.Fatal("broadcast tardio depois do recibo duplicou efeitos")
	}
}
func TestCancelFailureDoesNotReleaseResources(t *testing.T) {
	l, _ := fixture(t)
	l.Orders["buy"].Canceling = true
	if err := l.Status("b", "buy", "error"); err != nil {
		t.Fatal(err)
	}
	cash, _ := l.Available("b")
	if cash != 500 || l.Orders["buy"].Remaining != 5 {
		t.Fatal("cancelamento rejeitado liberou fundos")
	}
}
func TestRejectedSubmissionAndNoSelfCross(t *testing.T) {
	l, _ := fixture(t)
	err := l.Add(Order{ID: "self", User: "s", Ticker: "T", Price: 95, Quantity: 1, Side: 1}, time.Now())
	if err == nil {
		t.Fatal("self-cross aceito")
	}
	l2 := New([]*Account{{ID: "b", Cash: 1000}}, 100)
	if err := l2.Add(Order{ID: "r", User: "b", Ticker: "T", Price: 100, Quantity: 2, Side: 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := l2.Status("b", "r", "error"); err != nil {
		t.Fatal(err)
	}
	cash, _ := l2.Available("b")
	if cash != 1000 || l2.Accounts["b"].Rejected != 1 {
		t.Fatal("rejeição não estornou modelo local")
	}
}
func TestInvalidTradeDoesNotPartiallyMutateLedger(t *testing.T) {
	l, tr := fixture(t)
	tr.Quantity = 6
	if _, err := l.Apply(tr); err == nil {
		t.Fatal("trade acima da reserva aceito")
	}
	if l.Accounts["b"].Cash != 1000 || l.Orders["buy"].Remaining != 5 || len(l.Trades) != 0 {
		t.Fatal("falha aplicou efeitos parciais")
	}
}
func TestRandomStrategyRespectsBudgetAndOpenLimit(t *testing.T) {
	l := New([]*Account{{ID: "bot", Cash: 250, Stock: 3}}, 100)
	strategy := Strategy{RNG: rand.New(rand.NewSource(1)), Reference: 100, Spread: 5, MaxQuantity: 5, MaxOpen: 4}
	for i := 0; i < 100; i++ {
		strategy.Decide(l, "bot", "T", time.Unix(int64(i), 0).String(), time.Now())
		cash, stock := l.Available("bot")
		if cash < 0 || stock < 0 || l.OpenCount("bot") > 4 {
			t.Fatal("limites violados")
		}
	}
}

func TestOlderReceiptDoesNotMoveMarketMarkBackwards(t *testing.T) {
	l, tr := fixture(t)
	newer := Trade{ID: "external", BuyOrder: "xb", SellOrder: "xs", Buyer: "x", Seller: "y", Ticker: "T", Price: 110, Quantity: 1, At: time.Unix(20, 0)}
	if _, err := l.Apply(newer); err != nil {
		t.Fatal(err)
	}
	tr.At = time.Unix(10, 0)
	if _, err := l.Apply(tr); err != nil {
		t.Fatal(err)
	}
	if l.Mark != 110 {
		t.Fatal("recibo antigo regrediu o preço de avaliação")
	}
}
