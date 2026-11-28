package main

import (
	"fmt"
	"os"
	"testing"
	"time"

	rt "github.com/gabrielamb2k/Multiplayer-market-trading/internal/agents/randomtrader"
)

func zScoreTestQuote(at time.Time, bid, ask int64) MarketSample {
	quote := MarketSample{Available: true, ObservedAt: at, ReceivedAt: at}
	if bid > 0 {
		quote.Bid = &bid
	}
	if ask > 0 {
		quote.Ask = &ask
	}
	if bid > 0 && ask > 0 {
		mid := (float64(bid) + float64(ask)) / 2
		quote.MidPrice = &mid
	}
	return quote
}

func TestZScoreCrossingUsesOnlyPrevious60ConsecutiveSeconds(t *testing.T) {
	bot := newZScoreTrader("bot", 0)
	start := time.Unix(1000, 0)
	for i := 0; i < 60; i++ {
		bid := int64(99 + i%2*2)
		bot.observe(zScoreTestQuote(start.Add(time.Duration(i)*time.Second), bid, bid+2))
	}
	if bot.results.ValidZScores != 0 {
		t.Fatal("z-score during warm-up")
	}
	bot.observe(zScoreTestQuote(start.Add(60*time.Second), 100, 102))
	if bot.crossed || bot.results.ValidZScores != 1 {
		t.Fatal("first score cannot be a crossing")
	}
	bot.observe(zScoreTestQuote(start.Add(61*time.Second), 97, 99))
	if !bot.crossed {
		t.Fatal("missed downward crossing")
	}
	bot.observe(zScoreTestQuote(start.Add(62*time.Second), 97, 99))
	if bot.crossed {
		t.Fatal("staying below the threshold is not a new crossing")
	}
	bot.observe(zScoreTestQuote(start.Add(64*time.Second), 97, 99))
	if bot.previousValid || bot.crossed || len(bot.mids) != 1 {
		t.Fatal("missing second must reset warm-up")
	}
}

func TestZScorePositionFollowsTradeConfirmations(t *testing.T) {
	start := time.Now().UTC().Add(-4 * time.Second)
	bot := newZScoreTrader("bot", 0)
	l := rt.New([]*rt.Account{{ID: "bot", Cash: 1000}}, 100)
	r := &runner{
		zScores: []*zScoreTrader{bot}, ledger: l,
		strategies: map[string]rt.Decider{"bot": bot},
	}
	decide := func(offset time.Duration, id string, bid, ask int64, crossing bool) rt.Order {
		at := start.Add(offset)
		bot.observe(zScoreTestQuote(at, bid, ask))
		bot.crossed = crossing
		order, _ := bot.Decide(l, "bot", "PETR4", id, at)
		return order
	}
	buy := decide(0, "buy", 98, 100, true)
	if buy.Side != 1 || buy.Price != 100 || buy.Quantity != 1 {
		t.Fatalf("wrong buy order: %+v", buy)
	}
	if err := l.Status("bot", buy.ID, "accepted"); err != nil {
		t.Fatal(err)
	}
	if bot.results.OpenPosition != nil || decide(time.Second, "duplicate-buy", 98, 100, true).ID != "" {
		t.Fatal("acceptance opened a position or allowed a second entry")
	}
	buyTrade := rt.Trade{
		ID: "trade1", Buyer: "bot", Seller: "npc", BuyOrder: buy.ID, SellOrder: "npc-sell",
		Ticker: "PETR4", Quantity: 1, Price: 99, At: start,
	}
	if added, err := r.applyTrade(buyTrade); !added || err != nil {
		t.Fatalf("buy fill not applied: %t %v", added, err)
	}
	if added, err := r.applyTrade(buyTrade); added || err != nil {
		t.Fatalf("duplicate fill: %t %v", added, err)
	}
	if bot.results.OpenPosition == nil || bot.results.OpenPosition.BuyPrice != 99 ||
		bot.results.OpenPosition.BoughtAt.Before(start.Add(4*time.Second)) {
		t.Fatal("position did not use the executed purchase price")
	}
	readyOffset := bot.results.OpenPosition.BoughtAt.Sub(start) + zScoreHold
	if decide(readyOffset-time.Second, "too-early", 103, 105, true).ID != "" {
		t.Fatal("holding period started before the purchase was confirmed")
	}
	if decide(readyOffset, "no-bid", 0, 105, false).ID != "" {
		t.Fatal("sold without a bid")
	}
	sell := decide(readyOffset+1*time.Second, "sell", 103, 0, false)
	if sell.Side != 2 || sell.Price != 103 || sell.Quantity != 1 {
		t.Fatalf("wrong sell order: %+v", sell)
	}
	if err := l.Status("bot", sell.ID, "accepted"); err != nil {
		t.Fatal(err)
	}
	if decide(readyOffset+2*time.Second, "duplicate-sell", 104, 106, true).ID != "" || bot.results.OpenPosition == nil {
		t.Fatal("acceptance closed the position or allowed a new order")
	}
	if err := l.Status("bot", sell.ID, "canceled"); err != nil {
		t.Fatal(err)
	}
	if decide(readyOffset+3*time.Second, "unreconciled", 104, 106, false).ID != "" {
		t.Fatal("cancel response permitted a retry before reconciliation")
	}
	l.FinishCancel(sell.ID)
	retry := decide(readyOffset+4*time.Second, "retry-sell", 104, 106, false)
	if retry.Side != 2 || retry.Price != 104 {
		t.Fatalf("sell was not retried after confirmed cancel: %+v", retry)
	}
	sellTrade := rt.Trade{
		ID: "trade2", Buyer: "npc", Seller: "bot", BuyOrder: "npc-buy", SellOrder: retry.ID,
		Ticker: "PETR4", Quantity: 1, Price: 105, At: start.Add(18 * time.Second),
	}
	if added, err := r.applyTrade(sellTrade); !added || err != nil {
		t.Fatalf("sell fill not applied: %t %v", added, err)
	}
	if bot.results.OpenPosition != nil || len(bot.results.RoundTrips) != 1 || bot.results.RealizedPnL != 6 {
		t.Fatalf("unexpected result: %+v", bot.results)
	}
	if log := bot.results.CrossingLog; len(log) != 4 || log[0].Outcome != "closed" ||
		log[1].Outcome != "blocked_pending_entry" || log[2].Outcome != "blocked_position" ||
		log[3].Outcome != "blocked_position" {
		t.Fatalf("unexpected crossing outcomes: %+v", log)
	}
	if decide(readyOffset+5*time.Second, "next-buy", 98, 100, true).Side != 1 {
		t.Fatal("new crossing was ignored after the sell fill")
	}
}

func TestZScoreEntryOffsetAndTerminalCancellation(t *testing.T) {
	at := time.Now().UTC()
	bot := newZScoreTrader("bot", 22)
	ledger := rt.New([]*rt.Account{{ID: "bot", Cash: 100_000}}, 10_000)
	bot.observe(zScoreTestQuote(at, 9965, 9968))
	bot.crossed = true
	order, _ := bot.Decide(ledger, "bot", "PETR4", "buy", at)
	if order.Price != 9990 || order.Side != 1 || order.Quantity != 1 {
		t.Fatalf("unexpected entry order: %+v", order)
	}
	signal := bot.results.CrossingLog[0]
	if signal.Outcome != "entry_pending" || signal.BuyLimit != 9990 || *signal.Ask != 9968 {
		t.Fatalf("unexpected entry report: %+v", signal)
	}
	if err := ledger.Status("bot", order.ID, "accepted"); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Status("bot", order.ID, "canceled"); err != nil {
		t.Fatal(err)
	}
	bot.refreshPending(ledger)
	if signal.Outcome != "entry_pending" {
		t.Fatal("cancel reported before reconciliation")
	}
	ledger.FinishCancel(order.ID)
	bot.refreshPending(ledger)
	if signal.Outcome != "entry_canceled" || bot.results.OpenPosition != nil || bot.pending != "" {
		t.Fatalf("unfilled cancellation not reported: %+v", signal)
	}
}

func TestMixedZScoreConfiguresAndReportsTenAgentsPerStrategy(t *testing.T) {
	c := config{
		Strategy: "mixed", SignalStrategy: zScoreMode, Agents: 20, Ticker: "PETR4",
		Server: "http://127.0.0.1:8080", RunID: "mixed-test",
		Reference: 10_000, Seed: 2, Spread: 50, MaxQuantity: 10, MaxOpen: 4,
		Lookback: 5 * time.Second, MaxPriceAge: 10 * time.Second, ThresholdPct: 2, SignalQuantity: 3,
		Duration: 600 * time.Second, Interval: 200 * time.Millisecond, TTL: 3 * time.Second,
		Grace: 20 * time.Second, ZScoreEntryOffset: 22,
	}
	if err := validate(c); err != nil {
		t.Fatal(err)
	}
	r := &runner{
		cfg: c, dir: t.TempDir(), strategies: map[string]rt.Decider{},
		report: report{Config: c, Started: time.Now().UTC()},
	}
	var accounts []*rt.Account
	for i := 0; i < c.Agents; i++ {
		id := fmt.Sprintf("bot-%02d", i)
		r.ids = append(r.ids, id)
		accounts = append(accounts, &rt.Account{ID: id, Cash: 1_000_000, Stock: 100})
	}
	r.ledger = rt.New(accounts, c.Reference)
	if err := r.configureStrategies(); err != nil {
		t.Fatal(err)
	}
	if len(r.zScores) != 10 {
		t.Fatalf("got %d z-score agents, want 10", len(r.zScores))
	}
	for i, id := range r.ids {
		if i%2 == 0 {
			if _, ok := r.strategies[id].(*rt.Strategy); !ok {
				t.Fatalf("%s is not random", id)
			}
		} else if bot, ok := r.strategies[id].(*zScoreTrader); !ok || bot != r.zScores[i/2] {
			t.Fatalf("%s does not have its own z-score strategy", id)
		}
	}
	var err error
	r.history, err = os.CreateTemp(r.dir, "events")
	if err != nil {
		t.Fatal(err)
	}
	defer r.history.Close()
	at := time.Now().UTC()
	if err := r.decideZScores(zScoreTestQuote(at, 9999, 10001)); err != nil {
		t.Fatal(err)
	}
	if err := r.decideZScores(zScoreTestQuote(at.Add(time.Second), 9998, 10000)); err != nil {
		t.Fatal(err)
	}
	if r.report.DecisionCount != 20 || r.report.Events[0].Agent == r.report.Events[10].Agent {
		t.Fatal("snapshot rounds did not reach ten agents with rotated priority")
	}
	for _, bot := range r.zScores {
		if len(bot.mids) != 2 || bot.results.EntryOffset != 22 {
			t.Fatalf("snapshot or entry offset missing for %s", bot.results.Agent)
		}
	}

	buyer, other := r.zScores[0], r.zScores[1]
	for _, bot := range []*zScoreTrader{buyer, other} {
		bot.crossed = true
		order, _ := bot.Decide(r.ledger, bot.results.Agent, c.Ticker, bot.results.Agent+"-buy", at.Add(time.Second))
		if order.ID == "" {
			t.Fatal("expected distinct entry orders")
		}
	}
	trade := rt.Trade{
		ID: "fill", Buyer: buyer.results.Agent, Seller: "outside", BuyOrder: buyer.pending, SellOrder: "outside-sell",
		Ticker: c.Ticker, Quantity: 1, Price: 10_000, At: at.Add(time.Second),
	}
	if added, err := r.applyTrade(trade); !added || err != nil {
		t.Fatalf("fill not applied: %t %v", added, err)
	}
	if buyer.results.OpenPosition == nil || other.results.OpenPosition != nil || other.pending == "" {
		t.Fatal("fill was not routed exclusively to the buyer")
	}
	if err := r.save(); err != nil {
		t.Fatal(err)
	}
	if r.report.ZScore != nil || len(r.report.ZScoreAgents) != 10 || len(r.report.Groups) != 2 {
		t.Fatal("mixed report must include ten z-score agent records and two cohorts")
	}
	for _, group := range r.report.Groups {
		if group.Agents != 10 {
			t.Fatalf("unexpected cohort: %+v", group)
		}
	}
}
