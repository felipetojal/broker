package market

import (
	"reflect"
	"testing"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
)

func TestParseTickers(t *testing.T) {
	got, err := ParseTickers(" petr4, PRIO3,,PETR4 ")
	if err != nil || !reflect.DeepEqual(got, []string{"PETR4", "PRIO3"}) {
		t.Fatalf("%v %v", got, err)
	}
	for _, invalid := range []string{"", " , ", "PETR4,A B", "ABCDEFGHIJKLM", "PE/TR"} {
		if _, err := ParseTickers(invalid); err == nil {
			t.Errorf("%q deveria ser recusado", invalid)
		}
	}
}

func TestQuote(t *testing.T) {
	a := Asset{Ticker: "PETR4", ReferencePrice: 100}
	empty := quote(a, tradeStats{}, engine.Metricas{})
	if empty.LastPrice != nil || empty.ChangePct != nil || empty.Bid != nil || empty.Ask != nil {
		t.Fatal("ativo sem negócios não deve ter preço, variação ou ofertas")
	}
	q := quote(a, tradeStats{LastPrice: 95, Volume: 7, Trades: 2}, engine.Metricas{HasBid: true, Bid: 94})
	if *q.LastPrice != 95 || *q.Change != -5 || *q.ChangePct != -5 || q.Volume != 7 || *q.Bid != 94 || q.Ask != nil {
		t.Fatalf("cotação incorreta: %+v", q)
	}
}
