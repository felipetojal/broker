package priceaction

import (
	"math"
	"testing"
	"time"

	rt "github.com/gabrielamb2k/Multiplayer-market-trading/internal/agents/randomtrader"
)

func agent(t *testing.T, mode string, threshold int64) (*Strategy, *Market, *rt.Ledger, time.Time) {
	t.Helper()
	start := time.Unix(100, 0)
	m := NewMarket(100, start, 5*time.Second)
	s, err := New(m, Config{Mode: mode, Lookback: 5 * time.Second, Cooldown: 2 * time.Second, MaxPriceAge: 10 * time.Second, ThresholdBPS: threshold, Quantity: 3, PriceOffset: 1, MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	l := rt.New([]*rt.Account{{ID: "bot", Cash: 10000, Stock: 100}}, 100)
	return s, m, l, start
}
func TestSignalDirectionsAtExactThreshold(t *testing.T) {
	for _, mode := range []string{Reversion, Momentum} {
		for _, price := range []int64{98, 102} {
			t.Run(mode+time.Unix(price, 0).String(), func(t *testing.T) {
				s, m, l, start := agent(t, mode, 200)
				now := start.Add(5 * time.Second)
				if err := m.Observe(now, price); err != nil {
					t.Fatal(err)
				}
				o, _ := s.Decide(l, "bot", "T", "o", now)
				want := 1
				if price > 100 {
					want = 2
				}
				if mode == Momentum {
					want = 3 - want
				}
				if o.Side != want || o.Quantity != 3 {
					t.Fatalf("ordem=%+v; lado esperado=%d", o, want)
				}
				wantPrice := price + 1
				if want == 2 {
					wantPrice = price - 1
				}
				if o.Price != wantPrice {
					t.Fatal("offset incorreto")
				}
			})
		}
	}
}
func TestNoTradingWithoutFreshDataAndBelowThreshold(t *testing.T) {
	s, m, l, start := agent(t, Reversion, 200)
	if o, _ := s.Decide(l, "bot", "T", "warm", start); o.ID != "" {
		t.Fatal("negociou sem janela")
	}
	if o, _ := s.Decide(l, "bot", "T", "no-trade", start.Add(5*time.Second)); o.ID != "" {
		t.Fatal("preço inicial virou sinal")
	}
	_ = m.Observe(start.Add(5*time.Second), 99)
	if o, _ := s.Decide(l, "bot", "T", "small", start.Add(5*time.Second)); o.ID != "" {
		t.Fatal("negociou abaixo do limiar")
	}
	_ = m.Observe(start.Add(6*time.Second), 95)
	if o, _ := s.Decide(l, "bot", "T", "stale", start.Add(17*time.Second)); o.ID != "" {
		t.Fatal("negociou com preço expirado")
	}
}
func TestCooldownAndSameObservationCannotBeReused(t *testing.T) {
	s, m, l, start := agent(t, Reversion, 200)
	now := start.Add(5 * time.Second)
	_ = m.Observe(now, 95)
	if o, _ := s.Decide(l, "bot", "T", "one", now); o.ID == "" {
		t.Fatal("sinal ausente")
	}
	_ = m.Observe(now.Add(time.Second), 94)
	if o, _ := s.Decide(l, "bot", "T", "cooldown", now.Add(time.Second)); o.ID != "" {
		t.Fatal("cooldown ignorado")
	}
	if o, _ := s.Decide(l, "bot", "T", "two", now.Add(2*time.Second)); o.ID == "" {
		t.Fatal("não retomou após cooldown")
	}
	if o, _ := s.Decide(l, "bot", "T", "same", now.Add(4*time.Second)); o.ID != "" {
		t.Fatal("reutilizou o mesmo trade como sinal")
	}
}
func TestWindowUsesPriceAtCutoffRatherThanFixedInitial(t *testing.T) {
	s, m, l, start := agent(t, Reversion, 200)
	_ = m.Observe(start.Add(time.Second), 120)
	_ = m.Observe(start.Add(6*time.Second), 118)
	// Drop from the initial 100 is actually an increase. The correct 5s
	// baseline is 120, and 118 is a drop of only 1.666...%, below 2%.
	if o, _ := s.Decide(l, "bot", "T", "window", start.Add(6*time.Second)); o.ID != "" {
		t.Fatal("referência temporal incorreta")
	}
	if s.DecisionInfo().Baseline != 120 {
		t.Fatal("não usou a última observação anterior ao corte")
	}
}
func TestLimitsAndOverflowDoNotMutateLedger(t *testing.T) {
	s, m, l, start := agent(t, Reversion, 200)
	now := start.Add(5 * time.Second)
	l.Accounts["bot"].Cash = 0
	_ = m.Observe(now, 90)
	if o, _ := s.Decide(l, "bot", "T", "no-cash", now); o.ID != "" || len(l.Orders) != 0 {
		t.Fatal("criou ordem sem saldo")
	}
	s2, m2, l2, start := agent(t, Momentum, 1)
	m2.points[0].price = math.MaxInt64 / 2
	_ = m2.Observe(start.Add(5*time.Second), math.MaxInt64)
	if o, _ := s2.Decide(l2, "bot", "T", "overflow", start.Add(5*time.Second)); o.ID != "" || len(l2.Orders) != 0 {
		t.Fatal("aceitou preço com overflow")
	}
}
