package engine

import (
	"strings"
	"testing"
)

type acceptAll struct{}

func (acceptAll) RegistrarExecucao(Trade) error { return nil }

func order(id string, side OrderSide, price, quantity int64) *Order {
	return &Order{Id: id, IdUser: id, Ticker: "TEST", OrderSide: side, Price: price, Quantity: quantity}
}

func add(t *testing.T, b *OrderBook, orders ...*Order) {
	t.Helper()
	for _, o := range orders {
		if err := b.AddOrder(o); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTradeUsesRestingOrderPrice(t *testing.T) {
	for _, tc := range []struct {
		name            string
		first, second   *Order
		price, buyLimit int64
	}{
		{"venda chega depois", order("b", Buy, 105, 1), order("s", Sell, 100, 1), 105, 105},
		{"compra chega depois", order("s", Sell, 100, 1), order("b", Buy, 105, 1), 100, 105},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := NewOrderBook(nil, acceptAll{})
			add(t, b, tc.first, tc.second)
			if len(b.Trades) != 1 || b.Trades[0].PriceSell != tc.price || b.Trades[0].PriceBuy != tc.buyLimit {
				t.Fatalf("negócio incorreto: %+v", b.Trades)
			}
		})
	}
}

// Uma ordem que varre o livro executa a cada nível pelo preço de quem esperava,
// respeitando preço, depois tempo, e deixa o restante aberto.
func TestSweepFollowsPriceThenTime(t *testing.T) {
	b := NewOrderBook(nil, acceptAll{})
	add(t, b,
		order("s103", Sell, 103, 2), order("s102a", Sell, 102, 2), order("s102b", Sell, 102, 2),
		order("s105", Sell, 105, 2), order("buy", Buy, 103, 7))
	var got []string
	for _, tr := range b.Trades {
		got = append(got, tr.IdSellOrder)
		if tr.PriceSell != map[string]int64{"s102a": 102, "s102b": 102, "s103": 103}[tr.IdSellOrder] {
			t.Fatalf("preço incorreto: %+v", tr)
		}
	}
	if strings.Join(got, ",") != "s102a,s102b,s103" {
		t.Fatalf("prioridade incorreta: %v", got)
	}
	if rest := b.Orders["buy"]; rest == nil || rest.Quantity != 1 {
		t.Fatal("restante da compra deveria ficar no livro")
	}
}

func TestCancelRemovesFromQueue(t *testing.T) {
	b := NewOrderBook(nil, acceptAll{})
	add(t, b, order("a", Buy, 100, 1), order("b", Buy, 99, 1), order("c", Buy, 98, 1), order("d", Sell, 200, 1))
	if _, err := b.CancelDurable(order("b", Buy, 99, 1), func(*Order) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if b.CancellOrder(order("d", Sell, 200, 1)) == nil {
		t.Fatal("venda não cancelada")
	}
	if b.BuyPQ.Len() != 2 || b.SellPQ.Len() != 0 {
		t.Fatalf("filas com ordens canceladas: %d %d", b.BuyPQ.Len(), b.SellPQ.Len())
	}
	add(t, b, order("sell", Sell, 98, 2))
	if len(b.Trades) != 2 || b.Trades[0].IdBuyOrder != "a" || b.Trades[1].IdBuyOrder != "c" {
		t.Fatalf("matching incorreto após cancelamento: %+v", b.Trades)
	}
}

func TestValidateOrder(t *testing.T) {
	if err := DefaultRules.ValidateOrder(order("ok-1", Buy, MaxPrice, MaxQuantity)); err != nil {
		t.Fatal(err)
	}
	for name, o := range map[string]*Order{
		"nula": nil, "sem id": order("", Buy, 1, 1), "id com espaço": order("a b", Buy, 1, 1),
		"id longo": order(strings.Repeat("x", 129), Buy, 1, 1), "lado": order("a", 3, 1, 1),
		"preço zero": order("a", Buy, 0, 1), "preço alto": order("a", Buy, MaxPrice+1, 1),
		"quantidade negativa": order("a", Sell, 1, -1), "quantidade alta": order("a", Sell, 1, MaxQuantity+1),
	} {
		if DefaultRules.ValidateOrder(o) == nil {
			t.Errorf("%s: deveria ser recusada", name)
		}
	}
}
