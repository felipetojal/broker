package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rt "github.com/gabrielamb2k/Multiplayer-market-trading/internal/agents/randomtrader"
	"github.com/gorilla/websocket"
)

func TestClientUsesLoginJWTAndArrayOrderContract(t *testing.T) {
	got := make(chan rt.Order, 1)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/login" {
			var body map[string]string
			if req.Method != http.MethodPost || req.URL.RawQuery != "" ||
				json.NewDecoder(req.Body).Decode(&body) != nil ||
				body["username"] != "bot" || body["password"] != "senha-de-teste" {
				t.Error("login deve enviar identidade e senha no corpo")
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"token":"test-token"}`))
			return
		}
		if req.URL.Path != "/ws" || req.URL.Query().Get("token") != "test-token" {
			http.Error(w, "token", 401)
			return
		}
		conn, err := upgrader.Upgrade(w, req, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var orders []rt.Order
		if err := conn.ReadJSON(&orders); err != nil {
			return
		}
		if len(orders) == 1 {
			got <- orders[0]
		}
		_ = conn.WriteJSON(map[string]string{"status": "accepted", "id": "o1"})
	}))
	defer server.Close()
	f, err := os.CreateTemp(t.TempDir(), "history")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := &runner{cfg: config{Server: server.URL, password: "senha-de-teste"}, connections: map[string]*websocket.Conn{}, messages: make(chan incoming, 10), done: make(chan struct{}), history: f, ledger: rt.New([]*rt.Account{{ID: "bot", Cash: 1000}}, 100)}
	defer close(r.done)
	defer func() {
		for _, conn := range r.connections {
			conn.Close()
		}
	}()
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	if err := r.connect(ctx, "bot"); err != nil {
		t.Fatal(err)
	}
	order := rt.Order{ID: "o1", User: "bot", Ticker: "T", Price: 100, Quantity: 2, Side: 1}
	if err := r.ledger.Add(order, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.send(order); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-got:
		if o != order {
			t.Fatal("contrato alterado")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case msg := <-r.messages:
		if err := r.receive(msg); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if r.ledger.Accounts["bot"].Accepted != 1 {
		t.Fatal("aceitação não registrada")
	}
}
func TestHTMLReportIsStandaloneAndEscapesScriptValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.html")
	if err := writeHTML(path, report{Error: "</script><script>alert(1)</script>"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "</script><script>alert") || !strings.Contains(string(b), "<svg") {
		t.Fatal("HTML inválido/injeção de script")
	}
}
