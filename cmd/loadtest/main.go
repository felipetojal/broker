// Command loadtest mede o motor com diferentes quantidades de usuários
// simultâneos (requisito R12) e gera um relatório em Markdown.
//
// Cada usuário é uma conta comum: cadastra-se, faz login, abre um WebSocket e
// envia ordens a uma taxa fixa, alternando compra e venda de uma ação ao mesmo
// preço, para que as ordens se casem.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type config struct {
	server, ticker, scenarios, out, password, pid string
	duration, drain                               time.Duration
	price                                         int64
}

// Scenario é uma combinação de usuários simultâneos e ordens por segundo de
// cada usuário.
type Scenario struct {
	Users int     `json:"users"`
	Rate  float64 `json:"rate_per_user"`
}

func parseScenarios(list string) ([]Scenario, error) {
	var result []Scenario
	for _, item := range strings.Split(list, ",") {
		users, rate, ok := strings.Cut(strings.TrimSpace(item), ":")
		u, err1 := strconv.Atoi(users)
		r, err2 := strconv.ParseFloat(rate, 64)
		if !ok || err1 != nil || err2 != nil || u < 2 || u > 1000 || !(r > 0 && r <= 1000) {
			return nil, fmt.Errorf("cenário inválido %q: use usuarios:ordens_por_segundo, com 2 a 1000 usuários", item)
		}
		result = append(result, Scenario{u, r})
	}
	return result, nil
}

type account struct {
	name, token string
}

type openOrder struct {
	ID       string `json:"id"`
	Ticker   string `json:"ticker"`
	Side     int    `json:"type"`
	Price    int64  `json:"price"`
	Quantity int64  `json:"quantity"`
	Pending  int64  `json:"pending_quantity"`
}

type snapshot struct {
	Cash      int64 `json:"cash"`
	Reserved  int64 `json:"reserved_cash"`
	Positions map[string]struct {
		Available int64 `json:"available"`
		Reserved  int64 `json:"reserved"`
	} `json:"positions"`
	Orders []openOrder `json:"orders"`
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

func postJSON(ctx context.Context, address string, body any) (int, []byte, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(data))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, raw, err
}

// retry repete operações de preparação, que podem falhar por sobrecarga
// momentânea do cálculo de senhas.
func retry(ctx context.Context, fn func() error) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if err = fn(); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 500 * time.Millisecond):
		}
	}
	return err
}

func createAccount(ctx context.Context, c config, name string) (account, error) {
	credentials := map[string]string{"username": name, "password": c.password}
	if err := retry(ctx, func() error {
		status, body, err := postJSON(ctx, c.server+"/register", credentials)
		if err == nil && status != http.StatusCreated && status != http.StatusConflict {
			err = fmt.Errorf("cadastro: HTTP %d %s", status, bytes.TrimSpace(body))
		}
		return err
	}); err != nil {
		return account{}, err
	}
	a := account{name: name}
	err := retry(ctx, func() error {
		status, body, err := postJSON(ctx, c.server+"/login", credentials)
		if err != nil {
			return err
		}
		var reply struct {
			Token string `json:"token"`
		}
		if status != http.StatusOK || json.Unmarshal(body, &reply) != nil || reply.Token == "" {
			return fmt.Errorf("login: HTTP %d", status)
		}
		a.token = reply.Token
		return nil
	})
	return a, err
}

func fetchSnapshot(ctx context.Context, c config, a account) (snapshot, error) {
	var s snapshot
	err := retry(ctx, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.server+"/session", nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+a.token)
		resp, err := httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("sessão: HTTP %d", resp.StatusCode)
		}
		s = snapshot{}
		return json.NewDecoder(resp.Body).Decode(&s)
	})
	return s, err
}

// parallel executa fn para cada índice com no máximo limit chamadas ao mesmo
// tempo e devolve o primeiro erro.
func parallel(n, limit int, fn func(int) error) error {
	var wg sync.WaitGroup
	var once sync.Once
	var first error
	slots := make(chan struct{}, limit)
	for i := range n {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			if err := fn(i); err != nil {
				once.Do(func() { first = err })
			}
		}()
	}
	wg.Wait()
	return first
}

func dial(ctx context.Context, c config, a account) (*websocket.Conn, error) {
	u, err := url.Parse(c.server)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path, u.RawQuery = "/ws", "token="+url.QueryEscape(a.token)
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("WebSocket de %s: %w", a.name, err)
	}
	return conn, nil
}

func order(id, ticker string, side int, price, quantity int64, cancel bool) []map[string]any {
	return []map[string]any{{"id": id, "ticker": ticker, "type": side, "price": price, "quantity": quantity, "cancel": cancel}}
}

func read(conn *websocket.Conn, m *metrics, done *sync.WaitGroup, closing <-chan struct{}) {
	defer done.Done()
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			select {
			case <-closing:
			default:
				m.disconnected(err)
			}
			return
		}
		now := time.Now()
		for _, line := range bytes.Split(raw, []byte{'\n'}) {
			var msg struct {
				Status    string `json:"status"`
				ID        string `json:"id"`
				Message   string `json:"message"`
				TradeID   string `json:"id_trade"`
				BuyOrder  string `json:"buy_order_id"`
				SellOrder string `json:"sell_order_id"`
			}
			if json.Unmarshal(line, &msg) != nil {
				continue
			}
			switch {
			case msg.TradeID != "":
				m.trade(msg.TradeID, msg.BuyOrder, msg.SellOrder, now)
			case msg.Status == "accepted" || msg.Status == "error":
				m.reply(msg.ID, msg.Status == "accepted", msg.Message, now)
			}
		}
	}
}

// send envia ordens à taxa pedida até o fim do cenário. Se o motor aplicar
// contrapressão, a escrita bloqueia e a taxa enviada cai.
func send(ctx context.Context, conn *websocket.Conn, c config, prefix string, user int, rate float64, m *metrics) {
	interval := time.Duration(float64(time.Second) / rate)
	// Defasa os usuários para não enviarem todos no mesmo instante.
	select {
	case <-ctx.Done():
		return
	case <-time.After(time.Duration(user*7919%1000) * interval / 1000):
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for n := 0; ; n++ {
		id := fmt.Sprintf("%s-%d-%d", prefix, user, n)
		m.sent(id, time.Now())
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := conn.WriteJSON(order(id, c.ticker, 1+(user+n)%2, c.price, 1, false)); err != nil {
			m.unsent(id, err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// cleanup cancela o que ficou no livro e espera as contas se estabilizarem.
func cleanup(ctx context.Context, c config, accounts []account) ([]snapshot, error) {
	deadline := time.Now().Add(c.drain)
	for {
		snapshots := make([]snapshot, len(accounts))
		if err := parallel(len(accounts), 8, func(i int) (err error) {
			snapshots[i], err = fetchSnapshot(ctx, c, accounts[i])
			return err
		}); err != nil {
			return nil, err
		}
		open := 0
		for _, s := range snapshots {
			open += len(s.Orders)
		}
		if open == 0 {
			return snapshots, nil
		}
		if time.Now().After(deadline) {
			return snapshots, fmt.Errorf("%d ordens continuam abertas ou pendentes", open)
		}
		if err := parallel(len(accounts), 8, func(i int) error {
			if len(snapshots[i].Orders) == 0 {
				return nil
			}
			conn, err := dial(ctx, c, accounts[i])
			if err != nil {
				return err
			}
			defer conn.Close()
			go func() {
				for {
					if _, _, err := conn.ReadMessage(); err != nil {
						return
					}
				}
			}()
			// Poucos cancelamentos por rodada; a próxima confere o restante.
			for n, o := range snapshots[i].Orders {
				if n == 200 {
					break
				}
				if o.Quantity == 0 {
					continue
				}
				if err := conn.WriteJSON(order(o.ID, o.Ticker, o.Side, o.Price, o.Quantity, true)); err != nil {
					return err
				}
			}
			time.Sleep(2 * time.Second)
			return nil
		}); err != nil {
			return nil, err
		}
		time.Sleep(time.Second)
	}
}

func totals(snapshots []snapshot, ticker string) (cash, stock, reserved int64) {
	for _, s := range snapshots {
		cash += s.Cash
		p := s.Positions[ticker]
		stock += p.Available + p.Reserved
		reserved += s.Reserved + p.Reserved
	}
	return cash, stock, reserved
}

func runScenario(ctx context.Context, c config, run string, index int, sc Scenario, accounts []account) (Result, error) {
	before, err := cleanup(ctx, c, accounts)
	if err != nil {
		return Result{}, err
	}
	cashBefore, stockBefore, _ := totals(before, c.ticker)

	m := newMetrics()
	conns := make([]*websocket.Conn, len(accounts))
	closing := make(chan struct{})
	var readers, senders sync.WaitGroup
	closeAll := sync.OnceFunc(func() {
		close(closing)
		for _, conn := range conns {
			if conn != nil {
				conn.Close()
			}
		}
		readers.Wait()
	})
	defer closeAll()
	connectStart := time.Now()
	if err := parallel(len(accounts), 20, func(i int) (err error) {
		conns[i], err = dial(ctx, c, accounts[i])
		if err == nil {
			readers.Add(1)
			go read(conns[i], m, &readers, closing)
		}
		return err
	}); err != nil {
		return Result{}, err
	}
	connectTime := time.Since(connectStart)

	sampler := startSampler(ctx, c.pid)
	start := time.Now()
	sendCtx, stopSending := context.WithTimeout(ctx, c.duration)
	defer stopSending()
	prefix := fmt.Sprintf("%s-%d", run, index)
	for i, conn := range conns {
		senders.Add(1)
		go func() {
			defer senders.Done()
			send(sendCtx, conn, c, prefix, i, sc.Rate, m)
		}()
	}
	senders.Wait()
	sendingTime := time.Since(start)

	// Escoamento: espera as respostas e que os negócios parem de chegar.
	deadline := time.Now().Add(c.drain)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if m.unanswered() == 0 && time.Since(m.lastActivity()) > 5*time.Second {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	usage := sampler.stop()
	closeAll()

	result := m.result(sc, start, sendingTime)
	result.ConnectMillis = connectTime.Milliseconds()
	result.Usage = usage
	after, err := cleanup(ctx, c, accounts)
	if err != nil {
		result.Check = "não conferido: " + err.Error()
		return result, nil
	}
	cashAfter, stockAfter, reserved := totals(after, c.ticker)
	if cashAfter == cashBefore && stockAfter == stockBefore && reserved == 0 {
		result.Check = "OK"
	} else {
		result.Check = fmt.Sprintf("DIVERGENTE: saldo %d→%d, ações %d→%d, reservado %d (outros participantes no ativo?)",
			cashBefore, cashAfter, stockBefore, stockAfter, reserved)
	}
	return result, nil
}

func run(ctx context.Context, c config) error {
	scenarios, err := parseScenarios(c.scenarios)
	if err != nil {
		return err
	}
	if c.duration < time.Second || c.price <= 0 || len(c.password) < 8 {
		return errors.New("use duration >= 1s, preço positivo e senha com 8 ou mais caracteres")
	}
	largest := 0
	for _, s := range scenarios {
		largest = max(largest, s.Users)
	}
	resp, err := httpClient.Get(c.server + "/")
	if err != nil {
		return fmt.Errorf("motor inacessível em %s (a aplicação está rodando?): %w", c.server, err)
	}
	resp.Body.Close()
	// Contas novas a cada execução: não dependem de resultados anteriores.
	runID := "c" + strconv.FormatInt(time.Now().Unix(), 36)
	log.Printf("Criando %d contas (prefixo carga-%s)...", largest, runID)
	accounts := make([]account, largest)
	if err := parallel(largest, 4, func(i int) (err error) {
		accounts[i], err = createAccount(ctx, c, fmt.Sprintf("carga-%s-%d", runID, i))
		return err
	}); err != nil {
		return fmt.Errorf("preparar contas: %w", err)
	}
	report := Report{Started: time.Now(), Server: c.server, Ticker: c.ticker, Duration: c.duration.String(), Environment: environment()}
	for i, sc := range scenarios {
		log.Printf("Cenário %d/%d: %d usuários, %g ordens/s cada, %s", i+1, len(scenarios), sc.Users, sc.Rate, c.duration)
		result, err := runScenario(ctx, c, runID, i, sc, accounts[:sc.Users])
		if err != nil {
			return fmt.Errorf("cenário %d: %w", i+1, err)
		}
		log.Printf("  enviadas=%d respondidas=%d aceitas/s=%.1f negócios=%d resposta p95=%.0fms negociação p95=%.0fms conferência=%s",
			result.Sent, result.Accepted+result.Rejected, result.AcceptedPerSecond, result.Trades,
			result.Response.P95, result.TradeLatency.P95, result.Check)
		report.Results = append(report.Results, result)
		// Grava a cada cenário: o que já foi medido não se perde.
		if err := write(c.out, report); err != nil {
			return err
		}
	}
	log.Printf("Relatório: %s", filepath.Join(c.out, reportName))
	return nil
}

func main() {
	var c config
	flag.StringVar(&c.server, "server", "http://localhost", "endereço do Nginx ou do motor")
	flag.StringVar(&c.ticker, "ticker", "PETR4", "ativo usado; evite outros participantes nele")
	flag.StringVar(&c.scenarios, "scenarios", "5:2,20:2,50:2,100:2,100:20", "lista usuarios:ordens_por_segundo")
	flag.DurationVar(&c.duration, "duration", 30*time.Second, "tempo de envio de cada cenário")
	flag.DurationVar(&c.drain, "drain", 90*time.Second, "tempo máximo para escoar as respostas")
	flag.Int64Var(&c.price, "price", 100, "preço das ordens, em centavos")
	flag.StringVar(&c.out, "out", "docs/carga", "pasta do relatório")
	flag.StringVar(&c.pid, "pid", "", "Linux, sem Docker: PID do motor para medir CPU e memória")
	flag.Parse()
	c.server = strings.TrimRight(c.server, "/")
	c.password = os.Getenv("AGENT_PASSWORD")
	if c.password == "" {
		c.password = "senha-de-carga"
	}
	if err := run(context.Background(), c); err != nil {
		log.Fatal(err)
	}
}
