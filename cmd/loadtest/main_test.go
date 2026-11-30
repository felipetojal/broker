package main

import (
	"strings"
	"testing"
	"time"
)

func TestSummarize(t *testing.T) {
	values := make([]float64, 100)
	for i := range values {
		values[i] = float64(100 - i)
	}
	d := summarize(values)
	if d.Count != 100 || d.P50 != 50 || d.P95 != 95 || d.P99 != 99 || d.Max != 100 || d.Mean != 50.5 {
		t.Fatalf("%+v", d)
	}
	if summarize(nil) != (Distribution{}) || summarize([]float64{7}).P99 != 7 {
		t.Fatal("amostras vazias ou unitárias")
	}
}

func TestMetricsCountsOnce(t *testing.T) {
	start := time.Now()
	m := newMetrics()
	m.sent("b", start)
	m.sent("s", start.Add(100*time.Millisecond))
	m.sent("x", start)
	m.reply("b", true, "", start.Add(10*time.Millisecond))
	m.reply("b", true, "", start.Add(20*time.Millisecond))
	m.reply("s", false, "sem saldo", start.Add(110*time.Millisecond))
	m.reply("alheia", true, "", start)
	for range 3 {
		m.trade("t", "b", "s", start.Add(150*time.Millisecond))
	}
	m.trade("outro", "b", "alheia", start)
	r := m.result(Scenario{2, 1}, start, time.Second)
	if r.Accepted != 1 || r.Rejected != 1 || r.Unanswered != 1 || r.Trades != 1 || r.TradeLatency.Max != 50 || r.AcceptedPerSecond != 1 {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(markdown(Report{Results: []Result{r}}), "sem saldo") {
		t.Fatal("relatório sem o motivo da recusa")
	}
}

func TestParse(t *testing.T) {
	s, err := parseScenarios("5:2, 100:0.5")
	if err != nil || len(s) != 2 || s[1] != (Scenario{100, 0.5}) {
		t.Fatal(s, err)
	}
	for _, invalid := range []string{"", "5", "1:1", "5:0", "5:NaN", "a:1"} {
		if _, err := parseScenarios(invalid); err == nil {
			t.Errorf("%q aceito", invalid)
		}
	}
	for text, want := range map[string]float64{"12.5MiB / 7GiB": 12.5, "1.5GiB / 8GiB": 1536, "512KiB / 1GiB": 0.5} {
		if got, ok := parseMemory(text); !ok || got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}
