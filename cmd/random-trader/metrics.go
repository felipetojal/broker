package main

import (
	"math"
	"sort"
)

type accountResult struct {
	Agent          string  `json:"agent"`
	Strategy       string  `json:"strategy"`
	InitialEquity  float64 `json:"initial_equity"`
	Equity         float64 `json:"equity"`
	PnL            float64 `json:"pnl"`
	ReturnPct      float64 `json:"return_pct"`
	MaxDrawdownPct float64 `json:"max_drawdown_pct"`
	PassiveEquity  float64 `json:"passive_equity"`
	ExcessPnL      float64 `json:"excess_pnl"`
}
type groupResult struct {
	Strategy           string  `json:"strategy"`
	Agents             int     `json:"agents"`
	MeanReturnPct      float64 `json:"mean_return_pct"`
	ReturnStdDevPct    float64 `json:"return_std_dev_pct"`
	MeanPnL            float64 `json:"mean_pnl"`
	MeanExcessPnL      float64 `json:"mean_excess_pnl"`
	MeanMaxDrawdownPct float64 `json:"mean_max_drawdown_pct"`
	Bought             int64   `json:"bought"`
	Sold               int64   `json:"sold"`
	Accepted           int     `json:"accepted"`
	Rejected           int     `json:"rejected"`
	Canceled           int     `json:"canceled"`
}

func (r *report) computeResults(mark int64) {
	r.Results = nil
	r.Groups = nil
	groups := map[string]*groupResult{}
	returns := map[string][]float64{}
	for _, a := range r.Accounts {
		mode := a.Strategy
		if mode == "" {
			mode = "random"
		}
		initial := float64(a.InitialCash) + float64(a.InitialStock)*float64(r.Config.Reference)
		equity := float64(a.Cash) + float64(a.Stock)*float64(mark)
		passive := float64(a.InitialCash) + float64(a.InitialStock)*float64(mark)
		ret := 0.0
		if initial > 0 {
			ret = (equity - initial) / initial * 100
		}
		peak, dd := initial, 0.0
		for _, s := range r.Samples {
			if s.Agent != a.ID {
				continue
			}
			if s.Equity > peak {
				peak = s.Equity
			}
			if peak > 0 {
				dd = math.Max(dd, (peak-s.Equity)/peak*100)
			}
		}
		if equity > peak {
			peak = equity
		}
		if peak > 0 {
			dd = math.Max(dd, (peak-equity)/peak*100)
		}
		r.Results = append(r.Results, accountResult{a.ID, mode, initial, equity, equity - initial, ret, dd, passive, equity - passive})
		g := groups[mode]
		if g == nil {
			g = &groupResult{Strategy: mode}
			groups[mode] = g
		}
		g.Agents++
		g.MeanReturnPct += ret
		g.MeanPnL += equity - initial
		g.MeanExcessPnL += equity - passive
		g.MeanMaxDrawdownPct += dd
		g.Bought += a.Bought
		g.Sold += a.Sold
		g.Accepted += a.Accepted
		g.Rejected += a.Rejected
		g.Canceled += a.Canceled
		returns[mode] = append(returns[mode], ret)
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		g := groups[name]
		n := float64(g.Agents)
		g.MeanReturnPct /= n
		g.MeanPnL /= n
		g.MeanExcessPnL /= n
		g.MeanMaxDrawdownPct /= n
		if g.Agents > 1 {
			var sum float64
			for _, v := range returns[name] {
				sum += (v - g.MeanReturnPct) * (v - g.MeanReturnPct)
			}
			g.ReturnStdDevPct = math.Sqrt(sum / (n - 1))
		}
		r.Groups = append(r.Groups, *g)
	}
}
