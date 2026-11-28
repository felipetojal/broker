package main

import (
	"testing"
	"time"

	pa "github.com/gabrielamb2k/Multiplayer-market-trading/internal/agents/priceaction"
	rt "github.com/gabrielamb2k/Multiplayer-market-trading/internal/agents/randomtrader"
)

func TestComparisonMetricsAndPassiveBenchmark(t *testing.T) {
	r := report{Config: config{Reference: 100}, Accounts: []*rt.Account{
		{ID: "a", Strategy: "random", InitialCash: 1000, InitialStock: 10, Cash: 1100, Stock: 10},
		{ID: "b", Strategy: "reversion", InitialCash: 1000, InitialStock: 10, Cash: 900, Stock: 10},
	}, Samples: []sample{{Agent: "a", Equity: 2000}, {Agent: "a", Equity: 2200}, {Agent: "a", Equity: 1980}, {Agent: "a", Equity: 2100}}}
	r.computeResults(100)
	a := r.Results[0]
	if a.ReturnPct != 5 || a.MaxDrawdownPct != 10 || a.ExcessPnL != 100 || a.PassiveEquity != 2000 {
		t.Fatalf("métricas incorretas: %+v", a)
	}
	if len(r.Groups) != 2 || r.Groups[0].MeanReturnPct != 5 || r.Groups[1].MeanReturnPct != -5 {
		t.Fatalf("grupos incorretos: %+v", r.Groups)
	}
	r.computeResults(110)
	if r.Results[0].ExcessPnL != 100 {
		t.Fatal("alta passiva foi contada como resultado da estratégia")
	}
}

func TestOlderReceiptDoesNotRewindSharedSignal(t *testing.T) {
	now := time.Now()
	r := &runner{market: pa.NewMarket(100, now.Add(-2*time.Second), time.Second), ledger: rt.New([]*rt.Account{{ID: "bot", Cash: 1000, Stock: 100}}, 100)}
	newer := rt.Trade{ID: "new", BuyOrder: "buy-x", SellOrder: "sell-y", Buyer: "x", Seller: "y", Ticker: "T", Price: 110, Quantity: 1, At: time.Unix(20, 0)}
	older := rt.Trade{ID: "old", BuyOrder: "buy-u", SellOrder: "sell-v", Buyer: "u", Seller: "v", Ticker: "T", Price: 90, Quantity: 1, At: time.Unix(10, 0)}
	if _, err := r.applyTrade(newer); err != nil {
		t.Fatal(err)
	}
	if _, err := r.applyTrade(older); err != nil {
		t.Fatal(err)
	}
	strategy, err := pa.New(r.market, pa.Config{Mode: pa.Reversion, Lookback: time.Second, MaxPriceAge: time.Minute, ThresholdBPS: 200, Quantity: 1, PriceOffset: 1, MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	order, _ := strategy.Decide(r.ledger, "bot", "T", "signal", time.Now())
	if order.Side != 2 || strategy.DecisionInfo().Observed != 110 {
		t.Fatal("recibo antigo alterou o sinal atual")
	}
}
func TestMixedRequiresEqualWalletsAndAssignsBothStrategies(t *testing.T) {
	r := &runner{cfg: config{Strategy: "mixed", SignalStrategy: "reversion", Reference: 100, Spread: 5, Lookback: 5e9, Cooldown: 1e9, MaxPriceAge: 10e9, ThresholdPct: 2, SignalQuantity: 3, MaxQuantity: 5, MaxOpen: 4}, ids: []string{"a", "b", "c", "d"}, strategies: map[string]rt.Decider{}, ledger: rt.New([]*rt.Account{{ID: "a", Cash: 1000, Stock: 10}, {ID: "b", Cash: 1000, Stock: 10}, {ID: "c", Cash: 1000, Stock: 10}, {ID: "d", Cash: 1000, Stock: 10}}, 100)}
	if err := r.configureStrategies(); err != nil {
		t.Fatal(err)
	}
	if r.ledger.Accounts["a"].Strategy != "random" || r.ledger.Accounts["b"].Strategy != "reversion" {
		t.Fatal("estratégias não atribuídas")
	}
	r.ledger.Accounts["d"].InitialCash = 999
	if err := r.configureStrategies(); err == nil {
		t.Fatal("comparação com carteiras desiguais aceita")
	}
}
