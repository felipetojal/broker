package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/marketview"
	"log"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/auth"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/broker"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/db"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/testkit"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/ws"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	fmt.Println("🚀 Iniciando Motor de Ordens em Memória...")

	dbUrl := os.Getenv("DB_URL")

	if dbUrl == "" {
		dbUrl = "postgres://postgres:postgres@localhost:5432/Bolsa"
	}

	pool, err := pgxpool.New(context.Background(), dbUrl)

	if err != nil {
		log.Fatalf("Falha ao conectar ao postgres: %v\n", err)
	}

	if err := pool.Ping(context.Background()); err != nil {
		log.Fatalf("Erro bando de dados: %v", err)
	}

	defer pool.Close()

	tradeChan := make(chan db.PersistRequest, 100)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	bootCtx, bootCancel := context.WithTimeout(ctx, 30*time.Second)
	defer bootCancel()
	lease, err := db.AcquireMotorLease(bootCtx, dbUrl)
	if err != nil {
		log.Fatal(err)
	}
	defer lease.Close(context.Background())
	go func() {
		timer := time.NewTicker(time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				pingCtx, stop := context.WithTimeout(ctx, 2*time.Second)
				err := lease.Ping(pingCtx)
				stop()
				if err != nil && ctx.Err() == nil {
					log.Fatalf("sessão exclusiva perdida; reinicie após recuperar PostgreSQL: %v", err)
				}
			}
		}
	}()
	if err := db.EnsureDurableSchema(bootCtx, pool); err != nil {
		log.Fatal(err)
	}
	worker := db.NewBatchWorker(pool, 100)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		if err := worker.StartBatchProcessor(ctx, tradeChan); err != nil {
			log.Printf("worker: %v", err)
		}
	}()
	rabbit := broker.NewRabbitMQ()
	defer rabbit.Close()
	go func() {
		<-rabbit.Done()
		if err := rabbit.Err(); err != nil && !errors.Is(err, broker.ErrBrokerClosed) {
			log.Fatalf("RabbitMQ: %v", err)
		}
	}()
	hub := ws.NewHub()
	go hub.Run()
	um := &user.UserManager{Users: make(map[string]*user.User)}
	store := db.NewOrderStore(pool, um)
	ex := engine.NewExchange(rabbit, store)

	marketview.Register(http.DefaultServeMux, ex, pool)

	store.Bind(ex)
	go func() {
		if err := <-store.Errors(); err != nil {
			log.Fatalf("motor interrompido para preservar recovery: %v", err)
		}
	}()
	pending, err := db.Recover(bootCtx, pool, um, ex)
	if err != nil {
		log.Fatalf("recovery abortado: %v", err)
	}

	ativos := os.Getenv("TICKERS")
	if ativos == "" {
		ativos = "PETR4"
	}
	log.Printf("Motor configurado para os ativos: %s", ativos)

	if err := rabbit.StartConsumer(hub, tradeChan, um, ativos); err != nil {
		log.Fatalf("nao foi possivel iniciar o consumer: %v", err)
	}

	for _, t := range pending {
		payload, err := json.Marshal(t)
		if err != nil {
			log.Fatal(err)
		}
		if err := rabbit.Publish(bootCtx, payload); err != nil {
			log.Fatalf("republicar journal: %v", err)
		}
	}
	if err := db.ResumeMatching(ex); err != nil {
		log.Fatalf("retomar matching: %v", err)
	}
	// HTTP is exposed only after the durable pending work converges.
	for {
		var count int64
		if err := pool.QueryRow(bootCtx, "SELECT count(*) FROM matching_outbox WHERE settled=FALSE").Scan(&count); err != nil {
			log.Fatal(err)
		}
		if count == 0 {
			break
		}
		select {
		case <-bootCtx.Done():
			log.Fatal("recovery não convergiu: ", bootCtx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	log.Printf("Recovery concluído: %d execuções pendentes republicadas", len(pending))

	// Expiration uses the same persisted cancel/refund as an HTTP client.
	go func() {
		timer := time.NewTicker(time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-timer.C:
				for _, o := range ex.ExpiredOrders(now.Add(-30 * time.Minute)) {
					_, _ = store.Cancel(&o)
				}
			}
		}
	}()

	// Rota sem JWT para as contas criadas pelo stress_matching.go.
	// Habilite explicitamente: ENABLE_TEST_ROUTES=1 go run -race main.go
	if os.Getenv("ENABLE_TEST_ROUTES") == "1" {
		marketview.RegisterExport(http.DefaultServeMux, ex)
		http.HandleFunc("/ws-test", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				http.Error(w, "Metodo nao permitido", http.StatusMethodNotAllowed)
				return
			}

			userID := r.URL.Query().Get("user_id")
			if userID == "" {
				http.Error(w, "Informe user_id", http.StatusBadRequest)
				return
			}
			if !strings.HasPrefix(userID, "load_buyer_") &&
				!strings.HasPrefix(userID, "load_seller_") {
				http.Error(w, "Rota reservada para contas load_buyer_* e load_seller_*", http.StatusForbidden)
				return
			}

			// O usuário deve ter sido carregado do banco pelo LoadState.
			um.Lock()
			account, exists := um.Users[userID]
			um.Unlock()
			if !exists || account == nil {
				http.Error(w, "Usuario nao carregado: execute -prepare e reinicie o motor", http.StatusNotFound)
				return
			}

			ws.SeveWs(hub, ex, um, w, r, userID)
		})
		log.Println("Rota de teste sem JWT habilitada: /ws-test?user_id=load_buyer_0")
	}

	testkit.Register(um, ex)

	// Configuração do WebSocket
	http.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		tokenStr := r.URL.Query().Get("token")
		userID, err := auth.ValidateToken(tokenStr)
		if err != nil {
			http.Error(w, "Nao autorizado: token invalido", http.StatusUnauthorized)
			return
		}
		ws.SeveWs(hub, ex, um, w, r, userID)
	})

	http.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		userID := r.URL.Query().Get("user_id")

		if userID == "" {
			userID = "trader_anonimo"
		}

		tokenString, err := auth.GenerateToken(userID)
		if err != nil {
			http.Error(w, "Falha ao gerar o token de acesso", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		fmt.Fprintf(w, `{"token" : "%s"}`, tokenString)
	})

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		<-sigChan
		log.Println("Encerrando; ordens e journal permanecem no PostgreSQL.")
		_ = rabbit.Close()
		cancel()
		select {
		case <-workerDone:
		case <-time.After(12 * time.Second):
			log.Println("worker pendente; será retomado pelo recovery")
		}
		os.Exit(0)
	}()

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}

		http.ServeFile(w, r, "index.html")
	})

	http.HandleFunc("/market/metrics", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "Método não permitido", http.StatusMethodNotAllowed)
			return
		}

		ticker := strings.TrimSpace(r.URL.Query().Get("ticker"))
		if ticker == "" {
			http.Error(w, "Informe o parâmetro ticker", http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")

		// Um livro pode ainda não existir antes da primeira ordem.
		book, exists := ex.GetBook(ticker)
		if !exists {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ticker":    ticker,
				"available": false,
				"metrics":   nil,
				"reason":    "Livro ainda não criado",
			})
			return
		}

		metricas, err := book.GetMetricas()
		observedAt := time.Now().UTC()

		if err != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ticker":      ticker,
				"observed_at": observedAt,
				"available":   false,
				"metrics":     nil,
				"reason":      err.Error(),
			})
			return
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"ticker":      ticker,
			"observed_at": observedAt,
			"available":   true,
			"metrics":     metricas,
		})
	})

	http.HandleFunc("/dashboard", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "Método não permitido", http.StatusMethodNotAllowed)
			return
		}

		http.ServeFile(w, r, "dashboard_bolsa.html")
	})

	log.Println("🌍 Servidor WebSocket rodando em http://localhost:8080/ws")
	listenAddr := os.Getenv("HTTP_ADDR")
	if listenAddr == "" {
		listenAddr = ":8080"
	}
	err = http.ListenAndServe(listenAddr, nil)
	if err != nil {
		log.Fatal("Erro ao iniciar o servidor: ", err)
	}
}
