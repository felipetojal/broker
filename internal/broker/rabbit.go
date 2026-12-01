package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/observability"
	"io"
	"log"
	"math"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/db"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/ws"
	"github.com/jackc/pgx/v5/pgconn"
	amqp091 "github.com/rabbitmq/amqp091-go"
)

const tradeExchange = "bolsa_exchange"
const consumerPrefetch = 100

var (
	ErrBrokerClosed       = errors.New("RabbitMQ encerrado")
	ErrConsumerNotStarted = errors.New("consumidor ainda não iniciado")
	ErrUnroutableTrade    = errors.New("publicação sem fila de destino")
	errConsumerTransport  = errors.New("transporte do consumidor interrompido")
)

type rabbitSession struct {
	conn             *amqp091.Connection
	publisher        *amqp091.Channel
	transport        net.Conn
	returned         <-chan amqp091.Return
	connectionClosed <-chan *amqp091.Error
	publisherClosed  <-chan *amqp091.Error
	abortOnce        sync.Once
}

func (s *rabbitSession) abort() { s.abortOnce.Do(func() { _ = s.transport.Close() }) }

type consumerConfig struct {
	hub      *ws.Hub
	requests chan db.PersistRequest
	users    *user.UserManager
	queue    string
	tickers  []string
}

type RabbitMQ struct {
	mu             sync.Mutex
	session        *rabbitSession
	activeConsumer *rabbitSession
	changed        chan struct{}
	config         *consumerConfig
	fatal          error
	closed         bool
	address        string
	ctx            context.Context
	cancel         context.CancelFunc
	publishGate    chan struct{}
	failures       chan error
}

// Evita que uma escrita no socket fique bloqueada indefinidamente. O contexto
// do Publish da biblioteca não interrompe uma escrita já em andamento.
type boundedWriteConn struct{ net.Conn }

func (c *boundedWriteConn) Write(p []byte) (int, error) {
	if err := c.Conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

func dialRabbitSession(address string) (*rabbitSession, error) {
	var transport net.Conn
	conn, err := amqp091.DialConfig(address, amqp091.Config{
		Heartbeat: 10 * time.Second,
		Dial: func(network, addr string) (net.Conn, error) {
			raw, err := amqp091.DefaultDial(5*time.Second)(network, addr)
			if err != nil {
				return nil, err
			}
			transport = &boundedWriteConn{Conn: raw}
			return transport, nil
		},
	})
	if err != nil {
		if transport != nil {
			_ = transport.Close()
		}
		return nil, err
	}
	s := &rabbitSession{conn: conn, transport: transport}
	s.connectionClosed = conn.NotifyClose(make(chan *amqp091.Error, 1))
	ch, err := conn.Channel()
	if err != nil {
		s.abort()
		return nil, err
	}
	s.publisher = ch
	s.publisherClosed = ch.NotifyClose(make(chan *amqp091.Error, 1))
	s.returned = ch.NotifyReturn(make(chan amqp091.Return, 1))
	if err := ch.ExchangeDeclare(tradeExchange, "direct", true, false, false, false, nil); err != nil {
		s.abort()
		return nil, err
	}
	if err := ch.Confirm(false); err != nil {
		s.abort()
		return nil, err
	}
	return s, nil
}

func NewRabbitMQ() *RabbitMQ {
	address := addressFromEnv()
	session, err := dialRabbitSession(address)
	if err != nil {
		panic(fmt.Errorf("conectar RabbitMQ: %w", err))
	}
	ctx, cancel := context.WithCancel(context.Background())
	mq := &RabbitMQ{session: session, changed: make(chan struct{}), address: address,
		ctx: ctx, cancel: cancel, publishGate: make(chan struct{}, 1), failures: make(chan error, 1)}
	go mq.connectionLoop(session)
	return mq
}

// Chamado apenas sob mq.mu. Esperas usam uma cópia do canal antes de liberar o lock.
func (mq *RabbitMQ) signalLocked() { close(mq.changed); mq.changed = make(chan struct{}) }
func (mq *RabbitMQ) statusLocked() error {
	if mq.fatal != nil {
		return mq.fatal
	}
	if mq.closed || mq.ctx.Err() != nil {
		return ErrBrokerClosed
	}
	return nil
}
func (mq *RabbitMQ) fail(err error) {
	mq.mu.Lock()
	if mq.fatal != nil || mq.closed {
		mq.mu.Unlock()
		return
	}
	mq.fatal = err
	s := mq.session
	mq.activeConsumer = nil
	mq.signalLocked()
	mq.mu.Unlock()
	log.Printf("RabbitMQ suspenso por falha de processamento/configuração: %v", err)
	select {
	case mq.failures <- err:
	default:
	}
	mq.cancel()
	if s != nil {
		s.abort()
	}
}

// Errors sinaliza uma falha terminal. Falhas transitórias são reconectadas e
// registradas no log; não são enviadas por esse canal.
func (mq *RabbitMQ) Errors() <-chan error  { return mq.failures }
func (mq *RabbitMQ) Done() <-chan struct{} { return mq.ctx.Done() }
func (mq *RabbitMQ) Err() error            { mq.mu.Lock(); defer mq.mu.Unlock(); return mq.statusLocked() }
func (mq *RabbitMQ) Ready() bool {
	mq.mu.Lock()
	defer mq.mu.Unlock()
	return mq.statusLocked() == nil && mq.config != nil && mq.session != nil && mq.activeConsumer == mq.session &&
		!mq.session.conn.IsClosed() && !mq.session.publisher.IsClosed()
}
func (mq *RabbitMQ) WaitReady(ctx context.Context) error {
	_, err := mq.waitSession(ctx, true)
	return err
}

func (mq *RabbitMQ) waitSession(ctx context.Context, needConsumer bool) (*rabbitSession, error) {
	for {
		mq.mu.Lock()
		if err := mq.statusLocked(); err != nil {
			mq.mu.Unlock()
			return nil, err
		}
		if needConsumer && mq.config == nil {
			mq.mu.Unlock()
			return nil, ErrConsumerNotStarted
		}
		s, changed := mq.session, mq.changed
		ready := s != nil && !s.conn.IsClosed() && !s.publisher.IsClosed()
		if ready && (!needConsumer || mq.activeConsumer == s) {
			mq.mu.Unlock()
			return s, nil
		}
		mq.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-mq.ctx.Done():
			return nil, mq.Err()
		case <-changed:
		}
	}
}
func pauseRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func nextRetry(delay time.Duration) time.Duration {
	delay *= 2
	if delay > 5*time.Second {
		return 5 * time.Second
	}
	return delay
}
func permanentAMQP(err error) bool {
	var protocol *amqp091.Error
	if !errors.As(err, &protocol) {
		return false
	}
	// 405 (exclusive consumer ocupado) pode ser uma sessão antiga aguardando
	// expiração no broker; é tentado novamente, em vez de assumir recuperação.
	switch protocol.Code {
	case 403, 404, 406, 530:
		return true
	}
	return false
}

func (mq *RabbitMQ) connectionLoop(current *rabbitSession) {
	defer func() {
		mq.mu.Lock()
		mq.session = nil
		mq.activeConsumer = nil
		mq.signalLocked()
		mq.mu.Unlock()
		current.abort()
	}()
	for {
		var reason error
		select {
		case <-mq.ctx.Done():
			return
		case err, ok := <-current.connectionClosed:
			if ok && err != nil {
				reason = err
			} else {
				reason = errors.New("conexão fechada")
			}
		case err, ok := <-current.publisherClosed:
			if ok && err != nil {
				reason = err
			} else {
				reason = errors.New("canal do publisher fechado")
			}
		}
		mq.mu.Lock()
		if mq.session == current {
			mq.session = nil
			mq.activeConsumer = nil
			mq.signalLocked()
		}
		mq.mu.Unlock()
		current.abort()
		if mq.ctx.Err() != nil {
			return
		}
		if permanentAMQP(reason) {
			mq.fail(reason)
			return
		}
		log.Printf("RabbitMQ indisponível; reconectando: %v", reason)
		delay := 250 * time.Millisecond
		for {
			if !pauseRetry(mq.ctx, delay) {
				return
			}
			replacement, err := dialRabbitSession(mq.address)
			if err != nil {
				if permanentAMQP(err) {
					mq.fail(err)
					return
				}
				log.Printf("Reconexão RabbitMQ falhou: %v", err)
				delay = nextRetry(delay)
				continue
			}
			mq.mu.Lock()
			if mq.statusLocked() != nil {
				mq.mu.Unlock()
				replacement.abort()
				return
			}
			mq.session = replacement
			mq.activeConsumer = nil
			mq.signalLocked()
			mq.mu.Unlock()
			current = replacement
			log.Print("Conexão RabbitMQ restaurada; publisher confirms reativados")
			break
		}
	}
}

// Compatibilidade com engine.Broadcaster. Em falha de transporte, mantém a
// publicação em andamento e tenta novamente com o MESMO ID até reconectar.
// Isso não é outbox durável: um crash do processo ainda exige recovery próprio.
func (mq *RabbitMQ) Send(msg []byte) {
	if err := mq.Publish(mq.ctx, msg); err != nil {
		log.Printf("Publicação não concluída: %v", err)
		if mq.ctx.Err() == nil {
			mq.fail(fmt.Errorf("publicar execução: %w", err))
		}
	}
}
func (mq *RabbitMQ) Publish(ctx context.Context, msg []byte) error {
	body := bytes.Clone(msg)
	var t engine.Trade
	if err := json.Unmarshal(body, &t); err != nil {
		return err
	}
	if err := validateTrade(t); err != nil {
		return err
	}
	select {
	case mq.publishGate <- struct{}{}:
		defer func() { <-mq.publishGate }()
	case <-ctx.Done():
		return ctx.Err()
	case <-mq.ctx.Done():
		return mq.Err()
	}
	delay := 250 * time.Millisecond
	for {
		// Publicar só depois de restaurar também o consumer e os bindings.
		s, err := mq.waitSession(ctx, true)
		if err != nil {
			return err
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = publishAttempt(attemptCtx, s, t, body)
		cancel()
		if err == nil {
			observability.Trade("published", t)
			return nil
		}
		if errors.Is(err, ErrUnroutableTrade) || permanentAMQP(err) {
			return err
		}
		// Timeout pode significar que o broker aceitou e o confirm se perdeu.
		// Aborta esta geração para nunca usar delivery tags/returns de outro envio.
		s.abort()
		if ctx.Err() != nil {
			return fmt.Errorf("resultado da publicação pode ser incerto: %w", ctx.Err())
		}
		if mq.ctx.Err() != nil {
			return mq.Err()
		}
		log.Printf("Reenviando trade %s após reconexão (mesmo TradeID): %v", t.IdTrade, err)
		if !pauseRetry(ctx, delay) {
			return ctx.Err()
		}
		delay = nextRetry(delay)
	}
}
func publishAttempt(ctx context.Context, s *rabbitSession, t engine.Trade, body []byte) error {
	confirmation, err := s.publisher.PublishWithDeferredConfirmWithContext(ctx, tradeExchange, t.Ticker, true, false,
		amqp091.Publishing{ContentType: "application/json", DeliveryMode: amqp091.Persistent, MessageId: t.IdTrade, Body: body})
	if err != nil {
		return err
	}
	if confirmation == nil {
		return errors.New("publisher confirms desabilitados")
	}
	acked, err := confirmation.WaitContext(ctx)
	if err != nil {
		return err
	}
	if !acked {
		return errors.New("publicação não confirmada pelo broker")
	}
	select {
	case returned, ok := <-s.returned:
		if !ok {
			return errors.New("canal de retornos encerrado")
		}
		return fmt.Errorf("%w: %d %s", ErrUnroutableTrade, returned.ReplyCode, returned.ReplyText)
	default:
		return nil
	}
}

func (mq *RabbitMQ) StartConsumer(h *ws.Hub, requests chan db.PersistRequest, um *user.UserManager, tickerEnv string) error {
	if h == nil || requests == nil || um == nil {
		return errors.New("consumer exige hub, UserManager e canal")
	}
	cfg := &consumerConfig{hub: h, requests: requests, users: um, queue: os.Getenv("TRADE_QUEUE")}
	if cfg.queue == "" {
		cfg.queue = "bolsa_trades_settlement"
	}
	for _, ticker := range strings.Split(tickerEnv, ",") {
		if ticker = strings.TrimSpace(ticker); ticker != "" {
			cfg.tickers = append(cfg.tickers, ticker)
		}
	}
	if len(cfg.tickers) == 0 {
		return errors.New("nenhum ticker configurado")
	}
	mq.mu.Lock()
	if err := mq.statusLocked(); err != nil {
		mq.mu.Unlock()
		return err
	}
	if mq.config != nil {
		mq.mu.Unlock()
		return errors.New("consumer já iniciado")
	}
	mq.config = cfg
	mq.signalLocked()
	mq.mu.Unlock()
	go mq.consumerLoop(cfg)
	ctx, cancel := context.WithTimeout(mq.ctx, 15*time.Second)
	defer cancel()
	if err := mq.WaitReady(ctx); err != nil {
		mq.fail(fmt.Errorf("iniciar consumer: %w", err))
		return err
	}
	return nil
}

type deliveryStream struct {
	messages <-chan amqp091.Delivery
	closed   <-chan *amqp091.Error
	canceled <-chan string
}

func openConsumer(s *rabbitSession, cfg *consumerConfig) (*amqp091.Channel, deliveryStream, error) {
	ch, err := s.conn.Channel()
	if err != nil {
		return nil, deliveryStream{}, err
	}
	stream := deliveryStream{closed: ch.NotifyClose(make(chan *amqp091.Error, 1)), canceled: ch.NotifyCancel(make(chan string, 1))}
	fail := func(err error) (*amqp091.Channel, deliveryStream, error) {
		closeConsumerChannel(s, ch)
		return nil, deliveryStream{}, err
	}
	dlx := cfg.queue + ".dlx"
	if err := ch.ExchangeDeclare(tradeExchange, "direct", true, false, false, false, nil); err != nil {
		return fail(err)
	}
	if err := ch.ExchangeDeclare(dlx, "fanout", true, false, false, false, nil); err != nil {
		return fail(err)
	}
	dlq, err := ch.QueueDeclare(cfg.queue+".failed", true, false, false, false, nil)
	if err != nil {
		return fail(err)
	}
	if err := ch.QueueBind(dlq.Name, "", dlx, false, nil); err != nil {
		return fail(err)
	}
	q, err := ch.QueueDeclare(cfg.queue, true, false, false, false, amqp091.Table{"x-dead-letter-exchange": dlx})
	if err != nil {
		return fail(err)
	}
	for _, ticker := range cfg.tickers {
		if err := ch.QueueBind(q.Name, ticker, tradeExchange, false, nil); err != nil {
			return fail(err)
		}
	}
	if err := ch.Qos(consumerPrefetch, 0, false); err != nil {
		return fail(err)
	}
	stream.messages, err = ch.Consume(q.Name, "", false, true, false, false, nil)
	if err != nil {
		return fail(err)
	}
	return ch, stream, nil
}
func closeConsumerChannel(s *rabbitSession, ch *amqp091.Channel) {
	done := make(chan struct{})
	go func() { _ = ch.Close(); close(done) }()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		s.abort()
	}
}
func (mq *RabbitMQ) markConsumer(s *rabbitSession, active bool) {
	mq.mu.Lock()
	defer mq.mu.Unlock()
	if active && mq.session == s && mq.statusLocked() == nil {
		mq.activeConsumer = s
		mq.signalLocked()
	}
	if !active && mq.activeConsumer == s {
		mq.activeConsumer = nil
		mq.signalLocked()
	}
}
func (mq *RabbitMQ) consumerLoop(cfg *consumerConfig) {
	delay := 250 * time.Millisecond
	for {
		s, err := mq.waitSession(mq.ctx, false)
		if err != nil {
			return
		}
		ch, stream, err := openConsumer(s, cfg)
		if err == nil {
			mq.markConsumer(s, true)
			log.Printf("Consumer ativo/restaurado: fila=%s", cfg.queue)
			delay = 250 * time.Millisecond
			err = mq.consume(stream, cfg.hub, cfg.requests, cfg.users)
			mq.markConsumer(s, false)
			closeConsumerChannel(s, ch)
		}
		if mq.ctx.Err() != nil {
			return
		}
		if !retryConsumer(err) {
			mq.fail(fmt.Errorf("consumer suspenso sem descartar entregas: %w", err))
			return
		}
		log.Printf("Consumer interrompido; restaurando canal, bindings e prefetch: %v", err)
		if !pauseRetry(mq.ctx, delay) {
			return
		}
		delay = nextRetry(delay)
	}
}

type tradeSettler interface{ LiquidarTrade(engine.Trade) error }
type tradeBroadcaster interface{ Send([]byte) }
type pendingTrade struct{ deliveries []amqp091.Delivery }

// Apenas falhas de transporte/DB transitórias são repetidas automaticamente.
// Uma execução sem registro ou uma violação de regra requer intervenção/recovery.
func retryConsumer(err error) bool {
	if err == nil {
		return true
	}
	if permanentAMQP(err) {
		return false
	}
	if errors.Is(err, errConsumerTransport) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var protocol *amqp091.Error
	if errors.As(err, &protocol) {
		return true
	}
	var database *pgconn.PgError
	if errors.As(err, &database) {
		return strings.HasPrefix(database.Code, "08") || database.Code == "40001" || database.Code == "40P01" || database.Code == "57P01" || database.Code == "57P02" || database.Code == "57P03"
	}
	var network net.Error
	return errors.As(err, &network)
}
func (mq *RabbitMQ) consume(stream deliveryStream, h tradeBroadcaster, requests chan db.PersistRequest, um tradeSettler) error {
	// Um stream aceita no máximo prefetch entregas. Após desconectar, as respostas
	// antigas ainda cabem aqui: o worker não fica bloqueado por um consumer extinto.
	results := make(chan db.PersistResult, consumerPrefetch)
	pending := make(map[string]*pendingTrade)
	reject := func(msg amqp091.Delivery, err error) error {
		log.Printf("Mensagem enviada para fila de falhas: %v", err)
		if err := msg.Nack(false, false); err != nil {
			return fmt.Errorf("%w: Nack: %v", errConsumerTransport, err)
		}
		return nil
	}
	for {
		select {
		case <-mq.ctx.Done():
			return mq.Err()
		case <-stream.closed:
			return errConsumerTransport
		case <-stream.canceled:
			return fmt.Errorf("%w: consumidor cancelado pelo broker", errConsumerTransport)
		case result := <-results:
			p := pending[result.TradeID]
			if p == nil {
				return fmt.Errorf("resposta de persistência inesperada: %s", result.TradeID)
			}
			if result.Err != nil {
				return fmt.Errorf("persistir %s: %w", result.TradeID, result.Err)
			}
			for _, msg := range p.deliveries {
				if err := msg.Ack(false); err != nil {
					return fmt.Errorf("%w: ACK: %v", errConsumerTransport, err)
				}
			}
			delete(pending, result.TradeID)
			h.Send(p.deliveries[0].Body)
		case msg, ok := <-stream.messages:
			if !ok {
				return errConsumerTransport
			}
			var t engine.Trade
			if err := json.Unmarshal(msg.Body, &t); err != nil {
				if err := reject(msg, err); err != nil {
					return err
				}
				continue
			}
			if err := validateTrade(t); err != nil {
				if err := reject(msg, err); err != nil {
					return err
				}
				continue
			}
			// A idempotência está no UserManager, sob o mesmo lock da liquidação.
			// Vale tanto para duplicatas no mesmo stream quanto para reentrega após queda.
			if err := um.LiquidarTrade(t); err != nil {
				if errors.Is(err, user.ErrTradeIDConflict) {
					if err := reject(msg, err); err != nil {
						return err
					}
					continue
				}
				return fmt.Errorf("liquidar %s: %w", t.IdTrade, err)
			}
			if p := pending[t.IdTrade]; p != nil {
				p.deliveries = append(p.deliveries, msg)
				continue
			}
			pending[t.IdTrade] = &pendingTrade{deliveries: []amqp091.Delivery{msg}}
			select {
			case requests <- db.PersistRequest{Trade: t, Result: results}:
			case <-stream.closed:
				return errConsumerTransport
			case <-stream.canceled:
				return errConsumerTransport
			case <-mq.ctx.Done():
				return mq.Err()
			}
		}
	}
}

func validateTrade(t engine.Trade) error {
	if t.IdTrade == "" || t.IdBuyOrder == "" || t.IdSellOrder == "" || t.IdBuyOrder == t.IdSellOrder ||
		t.IdBuy == "" || t.IdSell == "" || t.Ticker == "" || t.TradeAt.IsZero() ||
		t.PriceSell <= 0 || t.PriceBuy < t.PriceSell || t.QuantitySell <= 0 {
		return errors.New("campos obrigatórios/preço/quantidade inválidos")
	}
	if t.QuantitySell > math.MaxInt64/t.PriceBuy {
		return errors.New("overflow no custo reservado")
	}
	return nil
}

// Fecha o transporte para desbloquear imediatamente RPCs/escritas em andamento.
// Entregas sem ACK continuam sob responsabilidade do broker.
func (mq *RabbitMQ) Close() error {
	mq.mu.Lock()
	if mq.closed {
		mq.mu.Unlock()
		return nil
	}
	mq.closed = true
	s := mq.session
	mq.activeConsumer = nil
	mq.signalLocked()
	mq.mu.Unlock()
	mq.cancel()
	if s != nil {
		s.abort()
	}
	return nil
}

// Probe confere se o RabbitMQ de RABBITMQ_URL aceita conexões. Usado antes de
// NewRabbitMQ para esperar o broker na inicialização.
func Probe(context.Context) error {
	session, err := dialRabbitSession(addressFromEnv())
	if err != nil {
		return err
	}
	session.abort()
	return nil
}

func addressFromEnv() string {
	if address := os.Getenv("RABBITMQ_URL"); address != "" {
		return address
	}
	return "amqp://guest:guest@localhost:5672/"
}
