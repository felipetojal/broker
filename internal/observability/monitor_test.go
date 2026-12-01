package observability

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
)

func snapshot(t *testing.T) map[string]float64 {
	t.Helper()
	w := httptest.NewRecorder()
	Metrics(w, httptest.NewRequest("GET", "/metrics", nil))
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Result())
	}
	var values map[string]float64
	if err := json.Unmarshal(w.Body.Bytes(), &values); err != nil {
		t.Fatal(err)
	}
	return values
}

func TestTraceCorrelationAndMetrics(t *testing.T) {
	var buf bytes.Buffer
	original := logger
	logger = slog.New(slog.NewJSONHandler(&buf, nil))
	t.Cleanup(func() { logger = original })
	before := snapshot(t)
	order := &engine.Order{Id: "order-1", IdUser: "private-user", Ticker: "PETR4"}
	trade := engine.Trade{IdTrade: "trade-1", IdBuyOrder: order.Id, IdSellOrder: "order-2", Ticker: order.Ticker, QuantitySell: 1}
	Order("received", order)
	Order("admitted", order)
	Trade("matched", trade)
	Trade("published", trade)
	Trade("settlement_confirmed", trade)
	Trade("settlement_confirmed", trade) // redelivery
	Order("canceled", order)
	after := snapshot(t)
	for _, key := range []string{"orders_admitted_total", "orders_canceled_total", "trades_matched_total"} {
		if after[key]-before[key] != 1 {
			t.Errorf("%s delta = %v", key, after[key]-before[key])
		}
	}
	for _, key := range []string{"heap_objects_bytes", "goroutines", "uptime_seconds"} {
		if after[key] <= 0 {
			t.Errorf("%s = %v", key, after[key])
		}
	}
	if _, ok := after["gc_cycles_total"]; !ok {
		t.Error("missing GC metric")
	}
	if bytes.Contains(buf.Bytes(), []byte(order.IdUser)) {
		t.Fatal("user identity in trace")
	}
	dec := json.NewDecoder(&buf)
	for _, stage := range []string{"received", "admitted", "matched", "published", "settlement_confirmed", "settlement_confirmed", "canceled"} {
		var event map[string]any
		if err := dec.Decode(&event); err != nil {
			t.Fatal(err)
		}
		if event["stage"] != stage || event["time"] == nil || event["ticker"] != order.Ticker {
			t.Fatal(event)
		}
		switch stage {
		case "received", "admitted", "canceled":
			if event["order_id"] != order.Id {
				t.Fatal(event)
			}
		default:
			if event["buy_order_id"] != order.Id || event["sell_order_id"] != trade.IdSellOrder || event["trade_id"] != trade.IdTrade {
				t.Fatal(event)
			}
		}
	}
}

func TestMetricsMethod(t *testing.T) {
	w := httptest.NewRecorder()
	Metrics(w, httptest.NewRequest("POST", "/metrics", nil))
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET" {
		t.Fatal(w.Result())
	}
}

func TestPrometheusExposition(t *testing.T) {
	w := httptest.NewRecorder()
	Metrics(w, httptest.NewRequest("GET", "/metrics/prometheus", nil))
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatal(w.Result())
	}
	body := w.Body.String()
	for key := range snapshot(t) {
		name := "broker_" + key
		kind := "gauge"
		if strings.HasSuffix(key, "_total") {
			kind = "counter"
		}
		if !strings.Contains(body, "# TYPE "+name+" "+kind+"\n") {
			t.Errorf("missing type for %s", name)
		}
		_, tail, ok := strings.Cut(body, "\n"+name+" ")
		value, _, terminated := strings.Cut(tail, "\n")
		if _, err := strconv.ParseFloat(value, 64); !ok || !terminated || err != nil {
			t.Errorf("invalid sample for %s", name)
		}
	}
}
