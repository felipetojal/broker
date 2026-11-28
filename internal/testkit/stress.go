package testkit

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
)

// Register adiciona uma rota somente de leitura no mux usado pelo main.go.
// As duas partes do snapshot são copiadas sob seus próprios locks. O runner
// aguarda convergência; não presume uma transação global entre livro e carteira.
func Register(um *user.UserManager, ex *engine.Exchange) {
	if os.Getenv("ENABLE_TEST_ROUTES") != "1" {
		return
	}
	http.HandleFunc("/test/state", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "GET obrigatório", http.StatusMethodNotAllowed)
			return
		}
		prefix, ticker := r.URL.Query().Get("prefix"), r.URL.Query().Get("ticker")
		if prefix == "" || ticker == "" || !strings.HasPrefix(prefix, "load_") {
			http.Error(w, "prefix load_* e ticker obrigatórios", http.StatusBadRequest)
			return
		}
		// Clona via JSON ainda sob o lock; Encode nunca acessa mapas vivos.
		um.RLock()
		accounts := make(map[string]*user.User)
		reserves := make(map[string]*user.Reserva)
		for id, u := range um.Users {
			if strings.HasPrefix(id, prefix) {
				accounts[id] = u
			}
		}
		for id, reserve := range um.Reservas {
			if reserve != nil && strings.HasPrefix(reserve.UserID, prefix) {
				reserves[id] = reserve
			}
		}
		accountJSON, err := json.Marshal(accounts)
		if err != nil {
			um.RUnlock()
			http.Error(w, err.Error(), 500)
			return
		}
		reserveJSON, err := json.Marshal(reserves)
		um.RUnlock()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		orders := ex.StressSnapshot(ticker)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(struct {
			Users    json.RawMessage      `json:"users"`
			Reserves json.RawMessage      `json:"reserves"`
			Orders   []engine.StressOrder `json:"orders"`
		}{accountJSON, reserveJSON, orders})
	})
}
