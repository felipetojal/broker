package main

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	pa "github.com/gabrielamb2k/Multiplayer-market-trading/internal/agents/priceaction"
	rt "github.com/gabrielamb2k/Multiplayer-market-trading/internal/agents/randomtrader"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/auth"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type config struct {
	Strategy       string        `json:"strategy"`
	SignalStrategy string        `json:"signal_strategy"`
	Lookback       time.Duration `json:"lookback_ns"`
	Cooldown       time.Duration `json:"cooldown_ns"`
	MaxPriceAge    time.Duration `json:"max_price_age_ns"`
	ThresholdPct   float64       `json:"threshold_pct"`
	SignalQuantity int64         `json:"signal_quantity"`
	PriceOffset    int64         `json:"price_offset"`
	Server         string        `json:"server"`
	RunID          string        `json:"run_id"`
	Ticker         string        `json:"ticker"`
	Agents         int           `json:"agents"`
	Seed           int64         `json:"seed"`
	Reference      int64         `json:"reference"`
	Spread         int64         `json:"spread"`
	MaxQuantity    int64         `json:"max_quantity"`
	MaxOpen        int           `json:"max_open"`
	Duration       time.Duration `json:"duration_ns"`
	Interval       time.Duration `json:"interval_ns"`
	TTL            time.Duration `json:"ttl_ns"`
	Grace          time.Duration `json:"grace_ns"`
	Cash           int64         `json:"prepare_cash"`
	Stock          int64         `json:"prepare_stock"`
	dbURL, output  string
	password       string // AGENT_PASSWORD; nunca é gravada nos relatórios
	prepare        bool
	ifMissing      bool
	cancelOpen     bool

	ZScoreEntryOffset int64 `json:"zscore_entry_offset_centavos,omitempty"`
}
type event struct {
	Strategy string           `json:"strategy,omitempty"`
	Decision *rt.DecisionInfo `json:"decision,omitempty"`
	Time     time.Time        `json:"time"`
	Agent    string           `json:"agent,omitempty"`
	Kind     string           `json:"kind"`
	Reason   string           `json:"reason,omitempty"`
	OrderID  string           `json:"order_id,omitempty"`
	Order    *rt.Order        `json:"order,omitempty"`
	Trade    *rt.Trade        `json:"trade,omitempty"`
	Status   string           `json:"status,omitempty"`
}
type sample struct {
	Time           time.Time `json:"time"`
	Agent          string    `json:"agent"`
	Cash           int64     `json:"cash"`
	Stock          int64     `json:"stock"`
	AvailableCash  int64     `json:"available_cash"`
	AvailableStock int64     `json:"available_stock"`
	Mark           int64     `json:"mark"`
	Equity         float64   `json:"equity"`
	PnL            float64   `json:"pnl"`
}
type report struct {
	ZScore        *zScoreResults  `json:"zscore,omitempty"`
	Results       []accountResult `json:"results"`
	Groups        []groupResult   `json:"groups"`
	Config        config          `json:"config"`
	Started       time.Time       `json:"started"`
	Ended         time.Time       `json:"ended"`
	Status        string          `json:"status"`
	Error         string          `json:"error,omitempty"`
	Accounts      []*rt.Account   `json:"accounts"`
	Samples       []sample        `json:"samples"`
	Events        []event         `json:"events"`
	Trades        []rt.Trade      `json:"trades"`
	DecisionCount int             `json:"decision_count"`
	Skipped       int             `json:"skipped"`
	Recovered     int             `json:"trades_observed_via_db"`
	MarketSamples []MarketSample  `json:"market_samples"`

	ZScoreAgents []*zScoreResults `json:"zscore_agents,omitempty"`
}
type incoming struct {
	user string
	raw  []byte
	err  error
}
type runner struct {
	zScores     []*zScoreTrader
	zScoreRound int
	market      *pa.Market
	round       int
	cfg         config
	pool        *pgxpool.Pool
	ledger      *rt.Ledger
	ids         []string
	strategies  map[string]rt.Decider
	connections map[string]*websocket.Conn
	messages    chan incoming
	done        chan struct{}
	history     *os.File
	report      report
	seq         int
	nonce       string
	dir         string
}

type MarketSample struct {
	ObservedAt      time.Time `json:"observed_at"`
	ReceivedAt      time.Time `json:"received_at"`
	Ticker          string    `json:"ticker"`
	Bid             *int64    `json:"bid"`
	Ask             *int64    `json:"ask"`
	Spread          *int64    `json:"spread"`
	MidPrice        *float64  `json:"mid_price"`
	LastPrice       *int64    `json:"last_price"`
	Available       bool      `json:"available"`
	Reason          string    `json:"reason,omitempty"`
	CollectionError string    `json:"collection_error,omitempty"`
}

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
func run() error {
	var c config
	flag.StringVar(&c.Server, "server", "http://localhost", "HTTP do motor ou Nginx")
	flag.StringVar(&c.RunID, "run-id", "npc1", "identifica as contas; use o mesmo no prepare e na execução")
	flag.StringVar(&c.Ticker, "ticker", "PETR4", "um ativo por experimento")
	flag.IntVar(&c.Agents, "agents", 4, "número total de agentes (mixed: par e >=4)")
	flag.StringVar(&c.Strategy, "strategy", "random", "random, reversion, momentum, mixed ou zscore (um agente de reversão e os demais random)")
	flag.StringVar(&c.SignalStrategy, "signal", "reversion", "estratégia comparada com random no modo mixed: reversion, momentum ou zscore")
	flag.DurationVar(&c.Lookback, "lookback", 5*time.Second, "janela para medir a variação do preço")
	flag.Float64Var(&c.ThresholdPct, "threshold", 2, "variação mínima percentual; 2 significa 2 por cento")
	flag.DurationVar(&c.Cooldown, "cooldown", 5*time.Second, "pausa mínima entre envios do agente de preço")
	flag.DurationVar(&c.MaxPriceAge, "max-price-age", 10*time.Second, "idade máxima da última observação de trade")
	flag.Int64Var(&c.SignalQuantity, "signal-qty", 3, "quantidade do agente de preço, limitada por max-qty e recursos")
	flag.Int64Var(&c.PriceOffset, "price-offset", 1, "compra no observado+offset; venda no observado-offset")
	flag.Int64Var(&c.ZScoreEntryOffset, "zscore-entry-offset", 0, "centavos acima do ask permitidos no limite de compra do zscore")
	flag.Int64Var(&c.Seed, "seed", 1, "seed dos sorteios, sem garantia de resultados determinísticos")
	flag.Int64Var(&c.Reference, "price", 100, "preço de referência em unidades inteiras do motor")
	flag.Int64Var(&c.Spread, "spread", 5, "desvio absoluto: preços entre price-spread e price+spread")
	flag.Int64Var(&c.MaxQuantity, "max-qty", 5, "quantidade máxima por ordem")
	flag.IntVar(&c.MaxOpen, "max-open", 4, "limite de ordens abertas por agente")
	flag.DurationVar(&c.Duration, "duration", 30*time.Second, "tempo enviando novas ordens")
	flag.DurationVar(&c.Interval, "interval", time.Second, "intervalo entre decisões")
	flag.DurationVar(&c.TTL, "ttl", 5*time.Second, "idade para tentar cancelar uma ordem")
	flag.DurationVar(&c.Grace, "grace", 20*time.Second, "prazo adicional para cancelar e reconciliar")
	flag.Int64Var(&c.Cash, "cash", 1000000, "saldo inicial usado somente por -prepare")
	flag.Int64Var(&c.Stock, "stock", 100, "ações iniciais por agente usadas somente por -prepare")
	flag.StringVar(&c.dbURL, "db-url", env("DB_URL", "postgres://postgres:postgres@localhost:5433/Bolsa"), "PostgreSQL da aplicação; prefere DB_URL")
	flag.StringVar(&c.output, "out", "agent_runs", "pasta dos resultados")
	flag.BoolVar(&c.prepare, "prepare", false, "cria contas; exige motor parado; não redefine contas existentes")
	flag.BoolVar(&c.ifMissing, "if-missing", false, "com -prepare: cria só as contas que faltam")
	flag.BoolVar(&c.cancelOpen, "cancel-open", false, "antes de executar, cancela ordens abertas destas contas")
	flag.Lookup("db-url").DefValue = "DB_URL ou PostgreSQL local na porta 5433"
	flag.Parse()
	if err := validate(c); err != nil {
		return err
	}
	c.password = os.Getenv("AGENT_PASSWORD")
	if len(c.password) < auth.MinPasswordLength || len(c.password) > auth.MaxPasswordLength {
		return fmt.Errorf("defina AGENT_PASSWORD com %d a %d caracteres", auth.MinPasswordLength, auth.MaxPasswordLength)
	}
	c.ThresholdPct = math.Round(c.ThresholdPct*100) / 100
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	pool, err := pgxpool.New(ctx, c.dbURL)
	if err != nil {
		return errors.New("DB_URL inválida")
	}
	defer pool.Close()
	ping, stop := context.WithTimeout(ctx, 5*time.Second)
	err = pool.Ping(ping)
	stop()
	if err != nil {
		return errors.New("PostgreSQL indisponível; confira DB_URL e o Compose utilizado")
	}
	ids := make([]string, c.Agents)
	for i := range ids {
		ids[i] = fmt.Sprintf("random_%s_%02d", c.RunID, i)
	}
	if c.prepare {
		return prepare(ctx, pool, c, ids)
	}
	r := &runner{cfg: c, pool: pool, ids: ids, strategies: map[string]rt.Decider{}, connections: map[string]*websocket.Conn{}, messages: make(chan incoming, 4096), done: make(chan struct{})}
	defer func() {
		close(r.done)
		for _, conn := range r.connections {
			conn.Close()
		}
	}()
	// Cada login verifica a senha, o que leva uma fração de segundo.
	setup, stop := context.WithTimeout(ctx, 15*time.Second+time.Duration(c.Agents)*2*time.Second)
	defer stop()
	if c.cancelOpen {
		if err := r.cancelLeftovers(setup); err != nil {
			return err
		}
	}
	if err := r.load(setup); err != nil {
		return err
	}
	var token [6]byte
	if _, err := cryptorand.Read(token[:]); err != nil {
		return err
	}
	r.nonce = hex.EncodeToString(token[:])
	r.dir = filepath.Join(c.output, c.RunID+"_"+time.Now().UTC().Format("20060102T150405")+"_"+r.nonce)
	if err := os.MkdirAll(r.dir, 0700); err != nil {
		return err
	}
	r.history, err = os.OpenFile(filepath.Join(r.dir, "events.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer r.history.Close()
	r.report = report{Config: c, Started: time.Now().UTC(), Status: "INCOMPLETO"}
	if err := r.configureStrategies(); err != nil {
		r.report.Error = err.Error()
		_ = r.save()
		return err
	}
	for _, id := range ids {
		if err := r.connect(setup, id); err != nil {
			r.report.Error = err.Error()
			_ = r.save()
			return err
		}
	}
	log.Printf("Estratégia=%s agentes=%d ticker=%s duração=%s; resultados=%s", c.Strategy, len(ids), c.Ticker, c.Duration, r.dir)
	execErr := r.execute(ctx)
	if execErr != nil {
		r.report.Error = execErr.Error()
	} else {
		r.report.Status = "CONCLUIDO_E_RECONCILIADO"
	}
	if err := r.save(); err != nil {
		return fmt.Errorf("salvar relatório: %w", err)
	}
	log.Printf("%s | trades do ativo observados=%d | relatório=%s", r.report.Status, len(r.ledger.Trades), filepath.Join(r.dir, "report.html"))
	return execErr
}
func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func validate(c config) error {
	if c.ZScoreEntryOffset < 0 {
		return errors.New("zscore-entry-offset deve ser não negativo")
	}
	if c.Strategy != "random" && c.Strategy != "mixed" && c.Strategy != pa.Reversion && c.Strategy != pa.Momentum && c.Strategy != zScoreMode {
		return errors.New("strategy deve ser random, mixed, reversion, momentum ou zscore")
	}
	if c.Strategy == "mixed" && (c.Agents < 4 || c.Agents%2 != 0) {
		return errors.New("mixed exige número par de agentes, no mínimo 4")
	}
	if c.SignalStrategy != pa.Reversion && c.SignalStrategy != pa.Momentum && c.SignalStrategy != zScoreMode {
		return errors.New("signal deve ser reversion, momentum ou zscore")
	}
	if c.Lookback < time.Second || c.Lookback > time.Hour || c.Cooldown < 0 || c.MaxPriceAge <= 0 || c.SignalQuantity <= 0 || c.PriceOffset < 0 || math.IsNaN(c.ThresholdPct) || math.IsInf(c.ThresholdPct, 0) || c.ThresholdPct < 0.01 || c.ThresholdPct > 100 {
		return errors.New("parâmetros de sinal inválidos: threshold 0.01..100%, lookback 1s..1h e limites positivos")
	}

	if !regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`).MatchString(c.RunID) {
		return errors.New("run-id: use 1..40 letras, números, _ ou -")
	}
	u, err := url.Parse(c.Server)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return errors.New("server deve ser a origem HTTP, por exemplo http://localhost:8080")
	}
	if c.Ticker == "" || c.Agents < 2 || c.Agents > 100 || c.Reference <= 0 || c.Spread < 0 || c.Spread >= c.Reference || c.Spread > (math.MaxInt64-1)/2 || c.Reference > math.MaxInt64-c.Spread || c.MaxQuantity <= 0 || c.MaxQuantity > math.MaxInt64/(c.Reference+c.Spread) || c.MaxOpen < 1 || c.MaxOpen > 100 || c.Cash < 0 || c.Stock < 0 {
		return errors.New("configuração de contas, limites ou preços inválida")
	}
	if c.Duration <= 0 || c.Duration > 24*time.Hour || c.Interval < 100*time.Millisecond || c.TTL < c.Interval || c.Grace < 5*time.Second {
		return errors.New("use duration até 24h, interval >=100ms, ttl >=interval e grace >=5s")
	}
	if float64(c.Duration)/float64(c.Interval)*float64(c.Agents) > 100000 || c.Duration.Seconds()*4*float64(c.Agents) > 250000 {
		return errors.New("experimento muito grande para este relatório em memória; reduza duration/agents ou aumente interval")
	}
	return nil
}
func prepare(ctx context.Context, pool *pgxpool.Pool, c config, ids []string) error {
	ctx, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	if err := auth.EnsureSchema(ctx, pool); err != nil {
		return err
	}
	if c.ifMissing {
		// Sem nada a criar, não exige o motor parado.
		var existing int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE id=ANY($1::text[])`, ids).Scan(&existing); err != nil {
			return err
		}
		if existing == len(ids) {
			log.Printf("As %d contas já existem; nada a criar", existing)
			return nil
		}
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	var free bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(627102027)`).Scan(&free); err != nil {
		return err
	}
	if !free {
		return errors.New("pare o motor antes de -prepare: as contas precisam ser carregadas ao iniciar")
	}
	for _, id := range ids {
		tag, err := tx.Exec(ctx, `INSERT INTO users(id,saldo) VALUES($1,$2) ON CONFLICT(id) DO NOTHING`, id, c.Cash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			if c.ifMissing {
				continue
			}
			return fmt.Errorf("%s já existe: use outro run-id; nenhum saldo foi redefinido", id)
		}
		hash, err := auth.HashPassword(c.password)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO auth_credentials(user_id,password_hash) VALUES($1,$2)`, id, hash); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO inventory(user_id,ticker,quantity) VALUES($1,$2,$3)`, id, c.Ticker, c.Stock); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	log.Printf("%d contas criadas; inicie o motor com TICKERS incluindo %s e execute sem -prepare, mantendo run-id/agents/ticker", len(ids), c.Ticker)
	return nil
}
func (r *runner) load(ctx context.Context) error {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	var active int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM orders WHERE id_user=ANY($1::text[]) AND quantity>0 AND is_canceled=FALSE`, r.ids).Scan(&active); err != nil {
		return err
	}
	if active != 0 {
		return errors.New("contas têm ordens abertas; cancele-as antes de iniciar este runner")
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM matching_outbox WHERE settled=FALSE AND (payload->>'id_buy'=ANY($1::text[]) OR payload->>'id_sell'=ANY($1::text[]))`, r.ids).Scan(&active); err != nil {
		return err
	}
	if active != 0 {
		return errors.New("contas têm trades pendentes; aguarde a liquidação")
	}
	var accounts []*rt.Account
	for _, id := range r.ids {
		a := &rt.Account{ID: id}
		if err := tx.QueryRow(ctx, `SELECT u.saldo,COALESCE(i.quantity,0) FROM users u LEFT JOIN inventory i ON i.user_id=u.id AND i.ticker=$2 WHERE u.id=$1`, id, r.cfg.Ticker).Scan(&a.Cash, &a.Stock); err != nil {
			return fmt.Errorf("conta %s não encontrada; execute -prepare com o motor parado", id)
		}
		accounts = append(accounts, a)
	}
	r.ledger = rt.New(accounts, r.cfg.Reference)
	rows, err := tx.Query(ctx, `SELECT payload FROM trade_persistence_receipts WHERE payload->>'id_buy'=ANY($1::text[]) OR payload->>'id_sell'=ANY($1::text[])`, r.ids)
	if err != nil {
		return err
	}
	for rows.Next() {
		var b []byte
		var t rt.Trade
		if err := rows.Scan(&b); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(b, &t); err != nil {
			rows.Close()
			return err
		}
		r.ledger.Seen[t.ID] = t.Normalized()
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (r *runner) connect(ctx context.Context, id string) error {
	var last error
	for {
		if err := r.connectOnce(ctx, id); err == nil {
			return nil
		} else {
			last = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("motor não ficou disponível: %w", last)
		case <-time.After(300 * time.Millisecond):
		}
	}
}
func (r *runner) connectOnce(ctx context.Context, id string) error {
	u, _ := url.Parse(r.cfg.Server)
	u.Path = "/login"
	body, err := json.Marshal(map[string]string{"username": id, "password": r.cfg.password})
	if err != nil {
		return err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("login indisponível para %s", id)
	}
	var login struct {
		Token string `json:"token"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&login)
	resp.Body.Close()
	if resp.StatusCode != 200 || err != nil || login.Token == "" {
		return fmt.Errorf("login falhou para %s (HTTP %d)", id, resp.StatusCode)
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = "/ws"
	q := url.Values{}
	q.Set("token", login.Token)
	u.RawQuery = q.Encode()
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, reply, err := dialer.DialContext(ctx, u.String(), nil)
	if err != nil {
		code := 0
		if reply != nil {
			code = reply.StatusCode
			reply.Body.Close()
		}
		return fmt.Errorf("WebSocket falhou para %s (HTTP %d)", id, code)
	}
	conn.SetReadLimit(1 << 20)
	r.connections[id] = conn
	go func() {
		for {
			_, raw, err := conn.ReadMessage()
			select {
			case r.messages <- incoming{id, raw, err}:
			case <-r.done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return nil
}
func (r *runner) record(e event) error {
	if a := r.ledger.Accounts[e.Agent]; a != nil {
		e.Strategy = a.Strategy
	}
	e.Time = time.Now().UTC()
	r.report.Events = append(r.report.Events, e)
	return json.NewEncoder(r.history).Encode(e)
}
func (r *runner) send(o rt.Order) error {
	conn := r.connections[o.User]
	if conn == nil {
		return errors.New("conexão ausente")
	}
	if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if err := conn.WriteJSON([]rt.Order{o}); err != nil {
		return fmt.Errorf("envio incerto para %s; não reenviado automaticamente", o.User)
	}
	return nil
}
func (r *runner) receive(m incoming) error {
	if m.err != nil {
		return fmt.Errorf("conexão de %s foi encerrada; execução incompleta", m.user)
	}
	for _, b := range bytes.Split(m.raw, []byte{'\n'}) {
		if len(bytes.TrimSpace(b)) == 0 {
			continue
		}
		var status struct {
			Status  string `json:"status"`
			ID      string `json:"id"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(b, &status); err != nil {
			return errors.New("mensagem JSON inválida recebida")
		}
		if status.Status != "" {
			if err := r.ledger.Status(m.user, status.ID, status.Status); err != nil {
				return err
			}
			if err := r.record(event{Agent: m.user, Kind: "server_response", Status: status.Status, OrderID: status.ID, Reason: status.Message}); err != nil {
				return err
			}
			continue
		}
		var t rt.Trade
		if err := json.Unmarshal(b, &t); err != nil {
			return err
		}
		if t.Ticker != r.cfg.Ticker || t.ID == "" {
			continue
		}
		added, err := r.applyTrade(t)
		if err != nil {
			return err
		}
		if added {
			if err := r.record(event{Kind: "trade_ws", Trade: &t}); err != nil {
				return err
			}
		}
	}
	return nil
}
func (r *runner) decisions(now time.Time) error {
	// Rotate who sends first; both cohorts use the same already observed feed.
	offset := r.round % len(r.ids)
	r.round++
	for j := range r.ids {
		id := r.ids[(j+offset)%len(r.ids)]
		if _, usesSnapshots := r.strategies[id].(*zScoreTrader); usesSnapshots {
			continue
		}
		if err := r.decideAgent(id, now); err != nil {
			return err
		}
	}
	return nil
}

func (r *runner) decideZScores(s MarketSample) error {
	n := len(r.zScores)
	if n == 0 {
		return nil
	}
	offset := r.zScoreRound % n
	r.zScoreRound++
	for i := range r.zScores {
		bot := r.zScores[(offset+i)%n]
		bot.observe(s)
		if err := r.decideAgent(bot.results.Agent, time.Now()); err != nil {
			return err
		}
	}
	return nil
}

func (r *runner) decideAgent(id string, now time.Time) error {
	r.seq++
	r.report.DecisionCount++
	oid := fmt.Sprintf("rt-%s-%s-%d", r.cfg.RunID, r.nonce, r.seq)
	decider := r.strategies[id]
	o, reason := decider.Decide(r.ledger, id, r.cfg.Ticker, oid, now)
	e := event{Agent: id, Kind: "submit", Reason: reason, Order: &o}
	if details, ok := decider.(interface{ DecisionInfo() rt.DecisionInfo }); ok {
		info := details.DecisionInfo()
		e.Decision = &info
	}
	if o.ID == "" {
		r.report.Skipped++
		e.Kind = "wait"
		e.Order = nil
	}
	if err := r.record(e); err != nil {
		return err
	}
	if o.ID != "" {
		return r.send(o)
	}
	return nil
}
func (r *runner) cancelOrders(now time.Time, all bool) error {
	for _, o := range r.ledger.SortedOrders() {
		if o.Remaining <= 0 || o.State != "accepted" || o.Canceling || (!all && now.Sub(o.Sent) < r.cfg.TTL) || now.Sub(o.LastCancel) < time.Second {
			continue
		}
		copy := o.Order
		copy.Cancel = true
		o.Canceling = true
		o.LastCancel = now
		if err := r.record(event{Agent: o.User, Kind: "cancel", Order: &copy, Reason: "ordem antiga ou encerramento do experimento"}); err != nil {
			return err
		}
		if err := r.send(copy); err != nil {
			return err
		}
	}
	return nil
}
func (r *runner) snapshot() {
	now := time.Now().UTC()
	for _, id := range r.ids {
		a := r.ledger.Accounts[id]
		cash, stock := r.ledger.Available(id)
		mark := r.ledger.Mark
		equity := float64(a.Cash) + float64(a.Stock)*float64(mark)
		initial := float64(a.InitialCash) + float64(a.InitialStock)*float64(r.cfg.Reference)
		r.report.Samples = append(r.report.Samples, sample{now, id, a.Cash, a.Stock, cash, stock, mark, equity, equity - initial})
	}
}

// A consistent receipt snapshot handles fills committed before a cancellation
// response but broadcast later. Reading DB here is runner instrumentation;
// random strategy decisions never consult outbox/future information.
func (r *runner) reconcile(ctx context.Context, final bool) (bool, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.Background())
	rows, err := tx.Query(ctx, `SELECT payload FROM trade_persistence_receipts WHERE payload->>'id_buy'=ANY($1::text[]) OR payload->>'id_sell'=ANY($1::text[]) ORDER BY persisted_at,trade_id`, r.ids)
	if err != nil {
		return false, err
	}
	for rows.Next() {
		var b []byte
		var t rt.Trade
		if err := rows.Scan(&b); err != nil {
			rows.Close()
			return false, err
		}
		if err := json.Unmarshal(b, &t); err != nil {
			rows.Close()
			return false, err
		}
		if t.Ticker != r.cfg.Ticker {
			continue
		}
		added, err := r.applyTrade(t)
		if err != nil {
			rows.Close()
			return false, err
		}
		if added {
			r.report.Recovered++
			if err := r.record(event{Kind: "trade_db_receipt", Trade: &t, Reason: "recibo confirmado observado antes do broadcast"}); err != nil {
				rows.Close()
				return false, err
			}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false, err
	}
	for _, o := range r.ledger.SortedOrders() {
		if o.State != "cancel_wait" {
			continue
		}
		var pending int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM matching_outbox WHERE settled=FALSE AND (payload->>'buy_order_id'=$1 OR payload->>'sell_order_id'=$1 OR payload->>'buy_sell_id'=$1)`, o.ID).Scan(&pending); err != nil {
			return false, err
		}
		if pending == 0 {
			r.ledger.FinishCancel(o.ID)
		}
	}
	ready := true
	if final {
		var pending, open int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM matching_outbox WHERE settled=FALSE AND (payload->>'id_buy'=ANY($1::text[]) OR payload->>'id_sell'=ANY($1::text[]))`, r.ids).Scan(&pending); err != nil {
			return false, err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM orders WHERE id_user=ANY($1::text[]) AND quantity>0 AND is_canceled=FALSE`, r.ids).Scan(&open); err != nil {
			return false, err
		}
		ready = pending == 0 && open == 0
		for _, id := range r.ids {
			var cash, stock int64
			if err := tx.QueryRow(ctx, `SELECT u.saldo,COALESCE(i.quantity,0) FROM users u LEFT JOIN inventory i ON i.user_id=u.id AND i.ticker=$2 WHERE u.id=$1`, id, r.cfg.Ticker).Scan(&cash, &stock); err != nil {
				return false, err
			}
			a := r.ledger.Accounts[id]
			if a.Cash != cash || a.Stock != stock || r.ledger.OpenCount(id) != 0 {
				ready = false
			}
		}
	}
	return ready, tx.Commit(ctx)
}
func (r *runner) execute(ctx context.Context) error {
	// Only the z-score strategy consumes this feed for trading.
	// Keep collecting during the cancellation/reconciliation grace after Ctrl+C.
	marketCtx, marketCancel := context.WithCancel(context.Background())
	marketSamples, marketDone := r.collectMarket(marketCtx)
	defer func(samples <-chan MarketSample) {
		marketCancel()
		<-marketDone
		for s := range samples {
			r.report.MarketSamples = append(r.report.MarketSamples, s)
		}
	}(marketSamples)
	end := time.NewTimer(r.cfg.Duration)
	defer end.Stop()
	decide := time.NewTicker(r.cfg.Interval)
	defer decide.Stop()
	pulse := time.NewTicker(250 * time.Millisecond)
	defer pulse.Stop()
	syncDB := time.NewTicker(time.Second)
	defer syncDB.Stop()
	r.snapshot()
	running := true
	var failure error
	var graceEnd time.Time
	signalDone := ctx.Done()
	stopTrading := func(err error) {
		if running {
			running = false
			failure = err
			graceEnd = time.Now().Add(r.cfg.Grace)
			log.Print("Encerrando decisões; cancelando ordens e conferindo o banco...")
		}
	}
	for {
		select {
		case <-signalDone:
			signalDone = nil
			if running {
				stopTrading(nil)
			} // First interrupt requests orderly stop.
		case <-end.C:
			stopTrading(nil)
		case s, ok := <-marketSamples:
			if !ok {
				marketSamples = nil
			} else {
				r.report.MarketSamples = append(r.report.MarketSamples, s)
				if s.CollectionError != "" && len(r.report.MarketSamples) == 1 {
					log.Printf("Métricas indisponíveis: %s; consulte /market/metrics", s.CollectionError)
				}
				if running {
					if err := r.decideZScores(s); err != nil {
						stopTrading(err)
					}
				}
			}
		case m := <-r.messages:
			if err := r.receive(m); err != nil {
				stopTrading(err)
				if failure == nil {
					failure = err
				}
			}
		case <-decide.C:
			if running {
				if err := r.decisions(time.Now()); err != nil {
					stopTrading(err)
				}
			}
		case now := <-pulse.C:
			if err := r.cancelOrders(now, !running); err != nil {
				stopTrading(err)
				if failure == nil {
					failure = err
				}
			}
			r.snapshot()
			if !running && now.After(graceEnd) {
				if failure != nil {
					return failure
				}
				return errors.New("prazo de reconciliação expirou; podem existir ordens/trades pendentes: confira o relatório")
			}
		case <-syncDB.C:
			check, stop := context.WithTimeout(context.Background(), 3*time.Second)
			ready, err := r.reconcile(check, !running)
			stop()
			if err != nil {
				stopTrading(fmt.Errorf("reconciliação falhou: %w", err))
			} else if !running && ready {
				r.snapshot()
				return failure
			}
		}
	}
}
func (r *runner) save() error {
	r.report.Ended = time.Now().UTC()
	r.report.Accounts = nil
	for _, id := range r.ids {
		r.report.Accounts = append(r.report.Accounts, r.ledger.Accounts[id])
	}
	r.report.Trades = r.ledger.Trades
	r.report.ZScoreAgents = nil
	for _, bot := range r.zScores {
		bot.refreshPending(r.ledger)
		if len(r.zScores) == 1 {
			r.report.ZScore = &bot.results
		} else {
			r.report.ZScoreAgents = append(r.report.ZScoreAgents, &bot.results)
		}
	}
	r.report.computeResults(r.ledger.Mark)
	if err := r.history.Sync(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r.report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(r.dir, "report.json"), data, 0600); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(r.dir, "portfolio.csv"))
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	_ = w.Write([]string{"time", "agent", "cash_total", "stock_total", "cash_available", "stock_available", "mark", "equity", "pnl"})
	for _, s := range r.report.Samples {
		_ = w.Write([]string{s.Time.Format(time.RFC3339Nano), s.Agent, strconv.FormatInt(s.Cash, 10), strconv.FormatInt(s.Stock, 10), strconv.FormatInt(s.AvailableCash, 10), strconv.FormatInt(s.AvailableStock, 10), strconv.FormatInt(s.Mark, 10), strconv.FormatFloat(s.Equity, 'f', 2, 64), strconv.FormatFloat(s.PnL, 'f', 2, 64)})
	}
	w.Flush()
	err = w.Error()
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := r.saveDecisions(); err != nil {
		return err
	}
	if err := r.saveComparison(); err != nil {
		return err
	}
	if err := r.saveMarket(); err != nil {
		return err
	}
	return writeHTML(filepath.Join(r.dir, "report.html"), r.report)
}

func (r *runner) saveComparison() error {
	f, err := os.Create(filepath.Join(r.dir, "comparison.csv"))
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	_ = w.Write([]string{"agent", "strategy", "initial_equity", "final_equity", "pnl", "return_pct", "max_drawdown_pct", "passive_equity", "excess_pnl"})
	n := func(x float64) string { return strconv.FormatFloat(x, 'f', 6, 64) }
	for _, a := range r.report.Results {
		_ = w.Write([]string{a.Agent, a.Strategy, n(a.InitialEquity), n(a.Equity), n(a.PnL), n(a.ReturnPct), n(a.MaxDrawdownPct), n(a.PassiveEquity), n(a.ExcessPnL)})
	}
	w.Flush()
	err = w.Error()
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func (r *runner) saveDecisions() error {
	f, err := os.Create(filepath.Join(r.dir, "decisions.csv"))
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	_ = w.Write([]string{"time", "agent", "kind", "status", "order_id", "side", "price", "quantity", "reason", "trade_id", "strategy", "baseline_price", "observed_price", "change_pct", "threshold_pct", "signal", "window_ready"})
	for _, e := range r.report.Events {
		id, side, price, qty, tid := e.OrderID, "", "", "", ""
		if o := e.Order; o != nil {
			id = o.ID
			side = strconv.Itoa(o.Side)
			price = strconv.FormatInt(o.Price, 10)
			qty = strconv.FormatInt(o.Quantity, 10)
		}
		if tr := e.Trade; tr != nil {
			tid = tr.ID
			price = strconv.FormatInt(tr.Price, 10)
			qty = strconv.FormatInt(tr.Quantity, 10)
		}
		base, observed, change, threshold, signal := "", "", "", "", ""
		ready := ""
		if d := e.Decision; d != nil {
			ready = strconv.FormatBool(d.WindowReady)
			base = strconv.FormatInt(d.Baseline, 10)
			observed = strconv.FormatInt(d.Observed, 10)
			change = strconv.FormatFloat(d.ChangePct, 'f', 4, 64)
			threshold = strconv.FormatFloat(d.ThresholdPct, 'f', 2, 64)
			signal = d.Signal
		}
		_ = w.Write([]string{e.Time.Format(time.RFC3339Nano), e.Agent, e.Kind, e.Status, id, side, price, qty, e.Reason, tid, e.Strategy, base, observed, change, threshold, signal, ready})
	}
	w.Flush()
	err = w.Error()
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func (r *runner) configureStrategies() error {
	r.market = pa.NewMarket(r.cfg.Reference, r.report.Started, r.cfg.Lookback)
	if r.cfg.Strategy == "mixed" {
		first := r.ledger.Accounts[r.ids[0]]
		for _, id := range r.ids {
			a := r.ledger.Accounts[id]
			if a.InitialCash != first.InitialCash || a.InitialStock != first.InitialStock {
				return errors.New("comparação mixed exige saldo e inventário iniciais iguais; prepare contas com um run-id novo")
			}
		}
	}
	for i, id := range r.ids {
		a := r.ledger.Accounts[id]
		if a.InitialCash == 0 && a.InitialStock == 0 {
			return fmt.Errorf("conta %s sem patrimônio inicial", id)
		}
		mode := r.cfg.Strategy
		if mode == "mixed" {
			mode = "random"
			if i%2 == 1 {
				mode = r.cfg.SignalStrategy
			}
		} else if mode == zScoreMode && i < len(r.ids)-1 {
			mode = "random"
		}
		a.Strategy = mode
		if mode == zScoreMode {
			bot := newZScoreTrader(id, r.cfg.ZScoreEntryOffset)
			r.zScores = append(r.zScores, bot)
			r.strategies[id] = bot
		} else if mode == "random" {
			r.strategies[id] = &rt.Strategy{RNG: rand.New(rand.NewSource(r.cfg.Seed + int64(i)*1000003)), Reference: r.cfg.Reference, Spread: r.cfg.Spread, MaxQuantity: r.cfg.MaxQuantity, MaxOpen: r.cfg.MaxOpen}
		} else {
			qty := r.cfg.SignalQuantity
			if qty > r.cfg.MaxQuantity {
				qty = r.cfg.MaxQuantity
			}
			strategy, err := pa.New(r.market, pa.Config{Mode: mode, Lookback: r.cfg.Lookback, Cooldown: r.cfg.Cooldown, MaxPriceAge: r.cfg.MaxPriceAge, ThresholdBPS: int64(math.Round(r.cfg.ThresholdPct * 100)), Quantity: qty, PriceOffset: r.cfg.PriceOffset, MaxOpen: r.cfg.MaxOpen})
			if err != nil {
				return err
			}
			r.strategies[id] = strategy
		}
	}
	return nil
}

// All agents receive the same observed market information. Reading an older
// receipt may update accounting, but cannot rewind the shared price history.
func (r *runner) applyTrade(t rt.Trade) (bool, error) {
	previous := r.ledger.LastMark
	added, err := r.ledger.Apply(t)
	if err != nil {
		return false, err
	}
	if !added {
		return false, nil
	}
	now := time.Now().UTC()
	if len(r.zScores) > 0 {
		trade := t.Normalized()
		if bot, ok := r.strategies[trade.Buyer].(*zScoreTrader); ok {
			bot.confirm(trade, now)
		}
		if bot, ok := r.strategies[trade.Seller].(*zScoreTrader); ok {
			bot.confirm(trade, now)
		}
	}
	if r.market != nil && !t.At.Before(previous) {
		if err := r.market.Observe(now, t.Price); err != nil {
			return false, err
		}
	}
	return added, nil
}

// collectMarket owns HTTP only; the runner event loop owns report mutation.
// A single request at a time bounds load even if the endpoint is slow.
func (r *runner) collectMarket(ctx context.Context) (<-chan MarketSample, <-chan struct{}) {
	samples := make(chan MarketSample, 1)
	done := make(chan struct{})
	server, ticker := r.cfg.Server, r.cfg.Ticker
	go func() {
		defer close(done)
		defer close(samples)
		client := &http.Client{Timeout: 2 * time.Second}
		defer client.CloseIdleConnections()
		timer := time.NewTicker(time.Second)
		defer timer.Stop()
		for {
			s := fetchMarket(ctx, client, server, ticker)
			if ctx.Err() != nil {
				return
			}
			select {
			case samples <- s:
			case <-ctx.Done():
				return
			}
			select {
			case <-timer.C:
			case <-ctx.Done():
				return
			}
		}
	}()
	return samples, done
}

// fetchMarket accepts the envelope returned by /market/metrics. The inner
// metric fields may use Go names (HasBid) or JSON tags (has_bid).
// Nil fields stay absent; reference prices are never substituted for quotes.
func fetchMarket(ctx context.Context, client *http.Client, server, ticker string) (s MarketSample) {
	s.Ticker = ticker
	defer func() { s.ReceivedAt = time.Now().UTC() }()
	fail := func(reason string) MarketSample {
		return MarketSample{Ticker: ticker, CollectionError: reason}
	}
	u, err := url.Parse(server)
	if err != nil {
		return fail("URL do servidor inválida")
	}
	u.Path, u.RawPath = "/market/metrics", ""
	q := url.Values{}
	q.Set("ticker", ticker)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fail("Não foi possível criar a consulta de métricas")
	}
	resp, err := client.Do(req)
	if err != nil {
		return fail("Consulta de métricas falhou ou excedeu o timeout")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Sprintf("/market/metrics retornou HTTP %d", resp.StatusCode))
	}
	var envelope struct {
		Ticker     string          `json:"ticker"`
		ObservedAt time.Time       `json:"observed_at"`
		Available  *bool           `json:"available"`
		Reason     string          `json:"reason"`
		Metrics    json.RawMessage `json:"metrics"`
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	if err := dec.Decode(&envelope); err != nil {
		return fail("Resposta de métricas não é um JSON válido")
	}
	if envelope.Available == nil || envelope.Ticker != ticker {
		return fail("Contrato de métricas inválido: confira available e ticker")
	}
	s.ObservedAt = envelope.ObservedAt
	if !*envelope.Available {
		s.Reason = envelope.Reason
		if s.Reason == "" {
			s.Reason = "Snapshot indisponível"
		}
		return s
	}
	if s.ObservedAt.IsZero() {
		return fail("Snapshot sem observed_at")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(envelope.Metrics, &fields); err != nil || fields == nil {
		return fail("Snapshot sem objeto metrics válido")
	}
	normalized := make(map[string]json.RawMessage, len(fields))
	for k, v := range fields {
		normalized[strings.ToLower(strings.ReplaceAll(k, "_", ""))] = v
	}
	b, err := json.Marshal(normalized)
	if err != nil {
		return fail("Não foi possível interpretar metrics")
	}
	var m struct {
		HasBid, HasAsk, HasLastPrice *bool
		Bid, Ask, LastPrice          *int64
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return fail("Campos de métricas inválidos")
	}
	present := func(flag *bool, price *int64) bool {
		return price != nil && *price > 0 && (flag == nil || *flag)
	}
	if (m.HasBid != nil && *m.HasBid && !present(m.HasBid, m.Bid)) ||
		(m.HasAsk != nil && *m.HasAsk && !present(m.HasAsk, m.Ask)) ||
		(m.HasLastPrice != nil && *m.HasLastPrice && !present(m.HasLastPrice, m.LastPrice)) {
		return fail("Indicador de presença sem preço positivo correspondente")
	}
	if present(m.HasBid, m.Bid) {
		s.Bid = m.Bid
	}
	if present(m.HasAsk, m.Ask) {
		s.Ask = m.Ask
	}
	if present(m.HasLastPrice, m.LastPrice) {
		s.LastPrice = m.LastPrice
	}
	if s.Bid != nil && s.Ask != nil {
		if *s.Ask < *s.Bid {
			return fail("Snapshot com livro cruzado: ask menor que bid")
		}
		spread := *s.Ask - *s.Bid
		mid := float64(*s.Ask)/2 + float64(*s.Bid)/2
		s.Spread, s.MidPrice = &spread, &mid
	}
	s.Available = true
	return s
}

func (r *runner) saveMarket() error {
	f, err := os.Create(filepath.Join(r.dir, "market.csv"))
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	stamp := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Format(time.RFC3339Nano)
	}
	integer := func(p *int64) string {
		if p == nil {
			return ""
		}
		return strconv.FormatInt(*p, 10)
	}
	decimal := func(p *float64) string {
		if p == nil {
			return ""
		}
		return strconv.FormatFloat(*p, 'f', -1, 64)
	}
	_ = w.Write([]string{"observed_at", "received_at", "ticker", "available", "bid", "ask", "spread", "mid_price", "last_price", "reason", "collection_error"})
	for _, s := range r.report.MarketSamples {
		_ = w.Write([]string{stamp(s.ObservedAt), stamp(s.ReceivedAt), s.Ticker, strconv.FormatBool(s.Available), integer(s.Bid), integer(s.Ask), integer(s.Spread), decimal(s.MidPrice), integer(s.LastPrice), s.Reason, s.CollectionError})
	}
	w.Flush()
	writeErr := w.Error()
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}
