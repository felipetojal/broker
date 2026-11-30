package homebroker

import (
	"math"
	"sort"
)

type Holding struct {
	Available int64 `json:"available"`
	Reserved  int64 `json:"reserved"`
}

type TradeRecord struct {
	Ticker   string
	IsBuy    bool
	Quantity int64
	Price    int64
}

type PositionSummary struct {
	Ticker           string  `json:"ticker"`
	Available        int64   `json:"available"`
	Reserved         int64   `json:"reserved"`
	Quantity         int64   `json:"quantity"`
	AveragePrice     int64   `json:"average_price"`
	MarketPrice      int64   `json:"market_price"`
	CostBasis        int64   `json:"cost_basis"`
	MarketValue      int64   `json:"market_value"`
	UnrealizedPnL    int64   `json:"unrealized_pnl"`
	UnrealizedPnLPct float64 `json:"unrealized_pnl_pct"`
	RealizedPnL      int64   `json:"realized_pnl"`
}

type PortfolioSummary struct {
	Cash             int64             `json:"cash"`
	ReservedCash     int64             `json:"reserved_cash"`
	TotalCash        int64             `json:"total_cash"`
	PositionsValue   int64             `json:"positions_value"`
	TotalEquity      int64             `json:"total_equity"`
	TotalCostBasis   int64             `json:"total_cost_basis"`
	UnrealizedPnL    int64             `json:"unrealized_pnl"`
	UnrealizedPnLPct float64           `json:"unrealized_pnl_pct"`
	RealizedPnL      int64             `json:"realized_pnl"`
	TotalPnL         int64             `json:"total_pnl"`
	Positions        []PositionSummary `json:"positions"`
}

type tickerLedger struct {
	qty         int64
	costBasis   int64
	realizedPnL int64
}

// CalculatePortfolio calcula patrimônio total, preço médio e lucro/prejuízo
func CalculatePortfolio(
	cash int64,
	reservedCash int64,
	holdings map[string]Holding,
	trades []TradeRecord,
	marketPrices map[string]int64,
	referencePrices map[string]int64,
) PortfolioSummary {
	ledgers := make(map[string]*tickerLedger)
	getLedger := func(ticker string) *tickerLedger {
		l, ok := ledgers[ticker]
		if !ok {
			l = &tickerLedger{}
			ledgers[ticker] = l
		}
		return l
	}

	for _, tr := range trades {
		if tr.Quantity <= 0 {
			continue
		}
		l := getLedger(tr.Ticker)
		if tr.IsBuy {
			l.qty += tr.Quantity
			l.costBasis += tr.Quantity * tr.Price
			continue
		}

		// realiza resultado proporcional ao preço médio ponderado.
		if l.qty >= tr.Quantity && l.qty > 0 {
			removedCost := divRound(l.costBasis*tr.Quantity, l.qty)
			l.realizedPnL += tr.Quantity*tr.Price - removedCost
			l.costBasis -= removedCost
			l.qty -= tr.Quantity
		} else {
			soldTracked := l.qty
			soldEndowed := tr.Quantity - soldTracked
			removedCost := l.costBasis
			if soldEndowed > 0 {
				fallback := fallbackPrice(tr.Ticker, referencePrices, marketPrices, tr.Price)
				removedCost += soldEndowed * fallback
			}
			l.realizedPnL += tr.Quantity*tr.Price - removedCost
			l.costBasis = 0
			l.qty = 0
		}
	}

	tickers := make([]string, 0, len(holdings))
	for ticker, h := range holdings {
		if h.Available+h.Reserved > 0 {
			tickers = append(tickers, ticker)
		}
	}
	sort.Strings(tickers)

	summary := PortfolioSummary{
		Cash:         cash,
		ReservedCash: reservedCash,
		TotalCash:    cash + reservedCash,
		Positions:    make([]PositionSummary, 0, len(tickers)),
	}

	// Inclui lucro/prejuízo realizado mesmo de ativos cuja posição foi zerada.
	for _, l := range ledgers {
		summary.RealizedPnL += l.realizedPnL
	}

	for _, ticker := range tickers {
		h := holdings[ticker]
		totalQty := h.Available + h.Reserved

		l := ledgers[ticker]
		var costBasis int64
		var realizedPnL int64
		if l != nil {
			realizedPnL = l.realizedPnL
			switch {
			case l.qty == totalQty:
				costBasis = l.costBasis
			case l.qty > totalQty && l.qty > 0:
				costBasis = divRound(l.costBasis*totalQty, l.qty)
			default:
				endowed := totalQty - l.qty
				fallback := fallbackPrice(ticker, referencePrices, marketPrices, 0)
				costBasis = l.costBasis + endowed*fallback
			}
		} else {
			fallback := fallbackPrice(ticker, referencePrices, marketPrices, 0)
			costBasis = totalQty * fallback
		}

		avgPrice := divRound(costBasis, totalQty)
		mktPrice := marketPrices[ticker]
		if mktPrice <= 0 {
			mktPrice = referencePrices[ticker]
		}
		if mktPrice <= 0 {
			mktPrice = avgPrice
		}

		mktValue := totalQty * mktPrice
		unrealized := mktValue - costBasis

		summary.Positions = append(summary.Positions, PositionSummary{
			Ticker:           ticker,
			Available:        h.Available,
			Reserved:         h.Reserved,
			Quantity:         totalQty,
			AveragePrice:     avgPrice,
			MarketPrice:      mktPrice,
			CostBasis:        costBasis,
			MarketValue:      mktValue,
			UnrealizedPnL:    unrealized,
			UnrealizedPnLPct: pct(unrealized, costBasis),
			RealizedPnL:      realizedPnL,
		})
		summary.PositionsValue += mktValue
		summary.TotalCostBasis += costBasis
		summary.UnrealizedPnL += unrealized
	}

	summary.TotalEquity = summary.TotalCash + summary.PositionsValue
	summary.UnrealizedPnLPct = pct(summary.UnrealizedPnL, summary.TotalCostBasis)
	summary.TotalPnL = summary.UnrealizedPnL + summary.RealizedPnL

	return summary
}

func fallbackPrice(ticker string, referencePrices, marketPrices map[string]int64, defaultPrice int64) int64 {
	if p := referencePrices[ticker]; p > 0 {
		return p
	}
	if p := marketPrices[ticker]; p > 0 {
		return p
	}
	return defaultPrice
}

func divRound(num, den int64) int64 {
	if den <= 0 {
		return 0
	}
	return int64(math.Round(float64(num) / float64(den)))
}

func pct(delta, base int64) float64 {
	if base <= 0 {
		return 0
	}
	return math.Round((float64(delta)/float64(base))*10000) / 100
}