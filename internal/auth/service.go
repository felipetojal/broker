// Package auth cuida do cadastro, do login e das sessões dos investidores.
package auth

import (
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

var (
	ErrInvalidCredentials = errors.New("usuário ou senha inválidos")
	ErrUserExists         = errors.New("nome de usuário indisponível")
	ErrInvalidUsername    = errors.New("usuário: use de 3 a 32 letras, números, _ ou -; prefixos random_ e load_ são reservados")
)

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)

// Limite de derivações simultâneas: o hash de senha é caro de propósito.
const maxConcurrentHashes = 4

// Config reúne a chave de assinatura e as regras de entrada no mercado.
type Config struct {
	Secret       []byte
	SessionTTL   time.Duration
	Tickers      []string
	InitialCash  int64 // centavos
	InitialStock int64 // ações de cada ativo
}

// Service implementa cadastro, login, validação e encerramento de sessões.
type Service struct {
	pool    *pgxpool.Pool
	users   *user.UserManager
	cfg     Config
	hashing chan struct{}

	dummyOnce sync.Once
	dummyHash string
}

// EnsureSchema cria as tabelas de autenticação, se ainda não existirem.
func EnsureSchema(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, schema)
	return err
}

// NewService valida a configuração; sem uma chave forte o motor não deve subir.
func NewService(pool *pgxpool.Pool, users *user.UserManager, cfg Config) (*Service, error) {
	if len(cfg.Secret) < MinSecretLength {
		return nil, fmt.Errorf("JWT_SECRET deve ter ao menos %d bytes", MinSecretLength)
	}
	if cfg.SessionTTL < time.Second || cfg.InitialCash < 0 || cfg.InitialStock < 0 {
		return nil, errors.New("duração de sessão ou capital inicial inválidos")
	}
	return &Service{pool: pool, users: users, cfg: cfg,
		hashing: make(chan struct{}, maxConcurrentHashes)}, nil
}

func (s *Service) acquireHashSlot(ctx context.Context) (func(), error) {
	select {
	case s.hashing <- struct{}{}:
		return func() { <-s.hashing }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func validNewUsername(name string) bool {
	lower := strings.ToLower(name)
	return usernamePattern.MatchString(name) &&
		!strings.HasPrefix(lower, "random_") && !strings.HasPrefix(lower, "load_")
}

// Register cria conta, carteira inicial e credencial na mesma transação e
// disponibiliza o investidor ao motor sem reinício.
func (s *Service) Register(ctx context.Context, username, password string) error {
	if !validNewUsername(username) {
		return ErrInvalidUsername
	}
	release, err := s.acquireHashSlot(ctx)
	if err != nil {
		return err
	}
	hash, err := HashPassword(password)
	release()
	if err != nil {
		return err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	tag, err := tx.Exec(ctx, `INSERT INTO users(id,saldo) VALUES($1,$2) ON CONFLICT(id) DO NOTHING`,
		username, s.cfg.InitialCash)
	if err != nil {
		return err
	}
	// Uma conta existente nunca é assumida por um novo cadastro.
	if tag.RowsAffected() != 1 {
		return ErrUserExists
	}
	inventory := make(map[string]int64, len(s.cfg.Tickers))
	for _, ticker := range s.cfg.Tickers {
		if _, err := tx.Exec(ctx, `INSERT INTO inventory(user_id,ticker,quantity) VALUES($1,$2,$3)`,
			username, ticker, s.cfg.InitialStock); err != nil {
			return err
		}
		inventory[ticker] = s.cfg.InitialStock
	}
	if _, err := tx.Exec(ctx, `INSERT INTO auth_credentials(user_id,password_hash) VALUES($1,$2)`,
		username, hash); err != nil {
		return err
	}
	// Se o resultado do commit for incerto, o recovery carrega a conta no
	// próximo início do motor.
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.users.AddUser(username, s.cfg.InitialCash, inventory)
	return nil
}

// Login confere a senha e abre uma sessão persistida.
func (s *Service) Login(ctx context.Context, username, password string) (string, Session, error) {
	if len(password) > MaxPasswordLength || len(username) > 64 {
		return "", Session{}, ErrInvalidCredentials
	}
	var stored string
	err := s.pool.QueryRow(ctx, `SELECT password_hash FROM auth_credentials WHERE user_id=$1`,
		username).Scan(&stored)
	known := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", Session{}, err
	}

	release, err := s.acquireHashSlot(ctx)
	if err != nil {
		return "", Session{}, err
	}
	defer release()
	if !known {
		// Mesmo custo para usuário inexistente, para não revelar quem existe.
		s.dummyOnce.Do(func() { s.dummyHash, _ = HashPassword(rand.Text()) })
		stored = s.dummyHash
	}
	ok, err := VerifyPassword(stored, password)
	if err != nil {
		return "", Session{}, err
	}
	if !known || !ok {
		return "", Session{}, ErrInvalidCredentials
	}

	session := Session{ID: rand.Text(), UserID: username,
		ExpiresAt: time.Now().Add(s.cfg.SessionTTL).UTC().Truncate(time.Second)}
	if _, err := s.pool.Exec(ctx, `INSERT INTO auth_sessions(id,user_id,expires_at) VALUES($1,$2,$3)`,
		session.ID, session.UserID, session.ExpiresAt); err != nil {
		return "", Session{}, err
	}
	token, err := signToken(s.cfg.Secret, session)
	if err != nil {
		return "", Session{}, err
	}
	return token, session, nil
}

// Authenticate aceita somente tokens íntegros de sessões ainda ativas.
func (s *Service) Authenticate(ctx context.Context, token string) (Session, error) {
	session, err := parseToken(s.cfg.Secret, token)
	if err != nil {
		return Session{}, err
	}
	active, err := s.Active(ctx, session)
	if err != nil {
		return Session{}, err
	}
	if !active {
		return Session{}, ErrInvalidToken
	}
	return session, nil
}

// Active informa se a sessão não foi encerrada nem expirou.
func (s *Service) Active(ctx context.Context, session Session) (bool, error) {
	var active bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM auth_sessions
		WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL AND expires_at > now())`,
		session.ID, session.UserID).Scan(&active)
	return active, err
}

// Logout revoga a sessão; o token deixa de valer mesmo antes de expirar.
func (s *Service) Logout(ctx context.Context, session Session) error {
	_, err := s.pool.Exec(ctx, `UPDATE auth_sessions SET revoked_at=now()
		WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL`, session.ID, session.UserID)
	return err
}
