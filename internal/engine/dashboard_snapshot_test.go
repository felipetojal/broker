package engine

import (
	"container/heap"
	"sync"
	"testing"
)

func TestDashboardAggregatesActiveLevels(t *testing.T) {
	ex := NewExchange(nil, nil)
	b := NewOrderBook(nil, nil)
	ex.Books["PETR4"] = b
	entries := []*Order{
		{Id: "b1", OrderSide: Buy, Price: 100, Quantity: 3},
		{Id: "b2", OrderSide: Buy, Price: 100, Quantity: 4},
		{Id: "b3", OrderSide: Buy, Price: 99, Quantity: 2},
		{Id: "s1", OrderSide: Sell, Price: 103, Quantity: 5},
		{Id: "s2", OrderSide: Sell, Price: 104, Quantity: 8},
		{Id: "zero", OrderSide: Buy, Price: 120, Quantity: 0},
	}
	for _, o := range entries {
		b.Orders[o.Id] = o
	}
	heap.Push(&b.BuyPQ, &Order{Id: "canceled", OrderSide: Buy, Price: 200, Quantity: 50, IsCanceled: true})
	s, err := ex.DashboardSnapshot("PETR4", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !s.HasBook || len(s.Bids) != 1 || s.Bids[0].Quantity != 7 || s.Bids[0].Orders != 2 || *s.Bid != 100 || *s.Ask != 103 || *s.Spread != 3 || *s.MidPrice != 101.5 || !s.Truncated {
		t.Fatalf("bad snapshot: %+v", s)
	}
	s.Bids[0].Quantity = 999
	next, _ := ex.DashboardSnapshot("PETR4", 20)
	if next.Bids[0].Quantity != 7 {
		t.Fatal("snapshot aliases book state")
	}
}
func TestDashboardMissingSidesAndBook(t *testing.T) {
	ex := NewExchange(nil, nil)
	s, err := ex.DashboardSnapshot("EMPTY", 20)
	if err != nil || s.HasBook || s.Bids == nil || s.Asks == nil || s.Bid != nil || s.MidPrice != nil {
		t.Fatal(s, err)
	}
	b := NewOrderBook(nil, nil)
	ex.Books["PETR4"] = b
	b.Orders["b"] = &Order{Id: "b", OrderSide: Buy, Price: 100, Quantity: 2}
	s, err = ex.DashboardSnapshot("PETR4", 20)
	if err != nil || s.Bid == nil || s.Ask != nil || s.Spread != nil || s.MidPrice != nil {
		t.Fatal(s, err)
	}
}
func TestDashboardConcurrentSnapshotsAndMutation(t *testing.T) {
	ex := NewExchange(nil, nil)
	b := NewOrderBook(nil, nil)
	ex.Books["PETR4"] = b
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			b.mu.Lock()
			b.Orders["b"] = &Order{Id: "b", OrderSide: Buy, Price: 100, Quantity: int64(i + 1)}
			b.mu.Unlock()
		}
	}()
	for i := 0; i < 100; i++ {
		if _, err := ex.DashboardSnapshot("PETR4", 20); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
}
