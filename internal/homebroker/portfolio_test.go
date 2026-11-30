package homebroker

import "testing"

func TestCalculatePortfolio_Empty(t *testing.T) {
	got := CalculatePortfolio(100_000, 20_000, nil, nil, nil, nil)

	if got.TotalCash != 120_000 {
		t.Fatalf("TotalCash = %d, esperado 120000", got.TotalCash)
	}
	if got.TotalEquity != 120_000 {
		t.Fatalf("TotalEquity = %d, esperado 120000", got.TotalEquity)
	}
	if len(got.Positions) != 0 {
		t.Fatalf("Positions = %d, esperado 0", len(got.Positions))
	}
}

func TestCalculatePortfolio_AveragePriceAndPartialSell(t *testing.T) {
	holdings := map[string]Holding{
		"PETR4": {Available: 10, Reserved: 5},
	}
	trades := []TradeRecord{
		{Ticker: "PETR4", IsBuy: true, Quantity: 10, Price: 1000},
		{Ticker: "PETR4", IsBuy: true, Quantity: 10, Price: 1200}, // preço médio = 1100
		{Ticker: "PETR4", IsBuy: false, Quantity: 5, Price: 1300}, // lucro realizado = 5*(1300-1100) = 1000
	}
	marketPrices := map[string]int64{"PETR4": 1200}

	got := CalculatePortfolio(50_000, 0, holdings, trades, marketPrices, nil)

	if len(got.Positions) != 1 {
		t.Fatalf("esperado 1 posição, obteve %d", len(got.Positions))
	}
	p := got.Positions[0]
	if p.Quantity != 15 || p.AveragePrice != 1100 {
		t.Fatalf("Quantity=%d AveragePrice=%d, esperado 15 e 1100", p.Quantity, p.AveragePrice)
	}
	if p.MarketValue != 18_000 || p.UnrealizedPnL != 1500 {
		t.Fatalf("MarketValue=%d UnrealizedPnL=%d, esperado 18000 e 1500", p.MarketValue, p.UnrealizedPnL)
	}
	if got.RealizedPnL != 1000 || got.TotalPnL != 2500 {
		t.Fatalf("RealizedPnL=%d TotalPnL=%d, esperado 1000 e 2500", got.RealizedPnL, got.TotalPnL)
	}
	if got.TotalEquity != 68_000 {
		t.Fatalf("TotalEquity=%d, esperado 68000", got.TotalEquity)
	}
}

func TestCalculatePortfolio_ClosedPositionKeepsRealizedPnL(t *testing.T) {
	trades := []TradeRecord{
		{Ticker: "ITUB4", IsBuy: true, Quantity: 10, Price: 1000},
		{Ticker: "ITUB4", IsBuy: false, Quantity: 10, Price: 900}, // prejuízo realizado = -1000
	}

	got := CalculatePortfolio(99_000, 0, map[string]Holding{}, trades, nil, nil)

	if len(got.Positions) != 0 {
		t.Fatalf("esperado 0 posições abertas, obteve %d", len(got.Positions))
	}
	if got.RealizedPnL != -1000 || got.TotalPnL != -1000 {
		t.Fatalf("RealizedPnL=%d TotalPnL=%d, esperado -1000", got.RealizedPnL, got.TotalPnL)
	}
}

func TestCalculatePortfolio_EndowedPositionUsesReferencePrice(t *testing.T) {
	holdings := map[string]Holding{
		"VALE3": {Available: 80, Reserved: 20},
	}
	marketPrices := map[string]int64{"VALE3": 1050}
	referencePrices := map[string]int64{"VALE3": 1000}

	got := CalculatePortfolio(10_000, 5_000, holdings, nil, marketPrices, referencePrices)

	p := got.Positions[0]
	if p.AveragePrice != 1000 || p.UnrealizedPnL != 5000 || p.UnrealizedPnLPct != 5 {
		t.Fatalf("posição inesperada: %+v", p)
	}
	if got.TotalEquity != 120_000 {
		t.Fatalf("TotalEquity=%d, esperado 120000", got.TotalEquity)
	}
}