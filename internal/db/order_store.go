package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/observability"
	"log"
	"sync"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// One store per motor. Serializes admission/cancel across tickers; the book
// calls RegistrarExecucao while it holds its own lock, never the reverse.
type OrderStore struct {
	pool     *pgxpool.Pool
	um       *user.UserManager
	ex       *engine.Exchange
	mu       sync.Mutex
	failures chan error
	stopped  error // guarded by mu for admission; fail only sends to channel.
	assets   map[string]bool
}

// SetAssets define os ativos que aceitam ordens novas. Sem essa chamada,
// nenhuma ordem é aceita. Cancelamentos não dependem da lista.
func (s *OrderStore) SetAssets(tickers []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.assets = make(map[string]bool, len(tickers))
	for _, ticker := range tickers {
		s.assets[ticker] = true
	}
}

func NewOrderStore(pool *pgxpool.Pool, um *user.UserManager) *OrderStore {
	return &OrderStore{pool: pool, um: um, failures: make(chan error, 1)}
}
func (s *OrderStore) Bind(ex *engine.Exchange) { s.ex = ex; ex.Lifecycle = s }
func (s *OrderStore) Errors() <-chan error     { return s.failures }
func (s *OrderStore) fail(err error) error {
	// Commit/transport uncertainty must stop the motor; recovery resolves it
	// from PostgreSQL, rather than releasing a possibly committed reservation.
	select {
	case s.failures <- err:
	default:
	}
	return err
}
func sqlRejected(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) || errors.Is(err, pgx.ErrNoRows) || pgconn.SafeToRetry(err)
}

func (s *OrderStore) Submit(o *engine.Order) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != nil {
		return s.stopped
	}
	// Toda a validação acontece antes de reservar saldo ou ativos.
	if err := engine.DefaultRules.ValidateOrder(o); err != nil {
		return err
	}
	if !s.assets[o.Ticker] {
		return fmt.Errorf("ativo não negociável: %q", o.Ticker)
	}
	if ready, ok := s.ex.Broadcaster.(interface{ Ready() bool }); ok && !ready.Ready() {
		return errors.New("RabbitMQ indisponível; tente novamente com outro ID")
	}
	o.CreateAt = time.Now().UTC()
	o.IsCanceled = false
	if err := s.um.LockerPreTrade(*o); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := s.pool.QueryRow(ctx, `INSERT INTO orders
        (id,id_user,ticker,price,quantity,order_side,is_canceled,created_at)
        VALUES($1,$2,$3,$4,$5,$6,FALSE,$7) RETURNING order_sequence`,
		o.Id, o.IdUser, o.Ticker, o.Price, o.Quantity, int16(o.OrderSide), o.CreateAt).Scan(&o.In)
	cancel()
	if err != nil {
		if !sqlRejected(err) {
			s.stopped = s.fail(fmt.Errorf("admissão com resultado incerto: %w", err))
			return s.stopped
		}
		if undo := s.um.EstornarMargem(o); undo != nil {
			s.stopped = s.fail(undo)
			return s.stopped
		}
		log.Printf("ordem %s não persistida: %v", o.Id, err)
		return errors.New("ordem não registrada; confira se o ID já foi usado")
	}
	observability.Order("admitted", o)
	// Once persisted, any RAM/matching failure is fatal. The order remains
	// recoverable; do not delete it or tell the client it was never accepted.
	if err := s.ex.ProcessOrder(o.Ticker, o); err != nil {
		s.stopped = s.fail(fmt.Errorf("matching interrompido; recuperar do banco: %w", err))
		return s.stopped
	}
	return nil
}

func (s *OrderStore) Cancel(o *engine.Order) (*engine.Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != nil {
		return nil, s.stopped
	}
	book, ok := s.ex.GetBook(o.Ticker)
	if !ok {
		return nil, errors.New("ordem não encontrada")
	}
	canceled, err := book.CancelDurable(o, func(actual *engine.Order) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tag, err := s.pool.Exec(ctx, `UPDATE orders SET quantity=0,is_canceled=TRUE
            WHERE id=$1 AND id_user=$2 AND ticker=$3 AND order_side=$4
            AND quantity=$5 AND is_canceled=FALSE`,
			actual.Id, actual.IdUser, actual.Ticker, int16(actual.OrderSide), actual.Quantity)
		if err != nil {
			if !sqlRejected(err) {
				s.stopped = s.fail(fmt.Errorf("cancelamento com resultado incerto: %w", err))
				return s.stopped
			}
			return err
		}
		if tag.RowsAffected() != 1 {
			s.stopped = s.fail(errors.New("cancelamento divergente entre livro e banco"))
			return s.stopped
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.um.EstornarMargem(canceled); err != nil {
		s.stopped = s.fail(err)
		return nil, err
	}
	book.AddEventCancel(engine.CancellEvent{
		OrderId:   canceled.Id,
		OrderSide: canceled.OrderSide,
		Ticker:    canceled.Ticker,
		Quantity:  canceled.Quantity,
		Price:     canceled.Price,
		CreateAt:  time.Now().UTC(),
	})

	observability.Order("canceled", canceled)
	return canceled, nil
}

// The journal and the remaining quantities commit before any RAM mutation or
// AMQP publish. On a crash, these exact TradeIDs will be replayed.
func (s *OrderStore) RegistrarExecucao(t engine.Trade) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return s.fail(err)
	}
	defer tx.Rollback(context.Background())
	payload, err := json.Marshal(t)
	if err != nil {
		return s.fail(err)
	}
	tag, err := tx.Exec(ctx, `INSERT INTO matching_outbox(trade_id,payload)
        VALUES($1,$2::jsonb) ON CONFLICT(trade_id) DO NOTHING`, t.IdTrade, string(payload))
	if err != nil {
		return s.fail(err)
	}
	if tag.RowsAffected() != 1 {
		return s.fail(errors.New("TradeID já presente no journal durante matching"))
	}
	for _, v := range []struct {
		id, user string
		side     engine.OrderSide
	}{
		{t.IdBuyOrder, t.IdBuy, engine.Buy}, {t.IdSellOrder, t.IdSell, engine.Sell},
	} {
		if err := execOne(ctx, tx, `UPDATE orders SET quantity=quantity-$1, filled_quantity=filled_quantity+$1
            WHERE id=$2 AND id_user=$3 AND ticker=$4 AND order_side=$5
            AND quantity >= $1 AND is_canceled=FALSE`,
			t.QuantitySell, v.id, v.user, t.Ticker, int16(v.side)); err != nil {
			return s.fail(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return s.fail(err)
	}
	observability.Trade("matched", t)
	if err := s.um.RegistrarExecucao(t); err != nil {
		return s.fail(err)
	}
	return nil
}

// Retain a dedicated connection: a second motor must not reconstruct and
// spend the same accounts concurrently. Loss of this session is fatal.
func AcquireMotorLease(ctx context.Context, url string) (*pgx.Conn, error) {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, err
	}
	var acquired bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(627102027)`).Scan(&acquired); err != nil {
		conn.Close(context.Background())
		return nil, err
	}
	if !acquired {
		conn.Close(context.Background())
		return nil, errors.New("MOTOR_ALREADY_RUNNING: banco já possui um motor ativo")
	}
	return conn, nil
}
