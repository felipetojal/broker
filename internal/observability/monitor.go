// Package observability reports motor activity without retaining individual orders.
package observability

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime/metrics"
	"sync/atomic"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
)

var logger = slog.New(slog.NewJSONHandler(os.Stderr, nil))
var started = time.Now()
var admitted, canceled, matched atomic.Uint64

func Order(stage string, o *engine.Order) {
	if stage == "admitted" {
		admitted.Add(1)
	}
	if stage == "canceled" {
		canceled.Add(1)
	}
	logger.Info("order_trace", "stage", stage, "order_id", o.Id, "ticker", o.Ticker)
}

func Trade(stage string, t engine.Trade) {
	if stage == "matched" {
		matched.Add(1)
	}
	logger.Info("order_trace", "stage", stage, "trade_id", t.IdTrade,
		"buy_order_id", t.IdBuyOrder, "sell_order_id", t.IdSellOrder,
		"ticker", t.Ticker, "quantity", t.QuantitySell)
}

type sample struct {
	name, kind, help string
	value            any
}

func snapshotMetrics() []sample {
	samples := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/sched/goroutines:goroutines"},
		{Name: "/gc/cycles/total:gc-cycles"},
	}
	metrics.Read(samples)
	return []sample{
		{"uptime_seconds", "gauge", "Seconds since motor startup.", time.Since(started).Seconds()},
		{"heap_objects_bytes", "gauge", "Memory occupied by Go heap objects in bytes.", samples[0].Value.Uint64()},
		{"goroutines", "gauge", "Current number of goroutines.", samples[1].Value.Uint64()},
		{"gc_cycles_total", "counter", "Completed garbage collection cycles.", samples[2].Value.Uint64()},
		{"orders_admitted_total", "counter", "Orders admitted by the motor.", admitted.Load()},
		{"orders_canceled_total", "counter", "Orders canceled, including expirations.", canceled.Load()},
		{"trades_matched_total", "counter", "Trades committed by the matching engine.", matched.Load()},
	}
}

func Metrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "Método não permitido", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	samples := snapshotMetrics()
	if r.URL.Path == "/metrics/prometheus" {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		for _, s := range samples {
			name := "broker_" + s.name
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n%s %v\n", name, s.help, name, s.kind, name, s.value)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	values := make(map[string]any, len(samples))
	for _, s := range samples {
		values[s.name] = s.value
	}
	_ = json.NewEncoder(w).Encode(values)
}
