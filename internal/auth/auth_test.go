package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var testSecret = []byte(strings.Repeat("s", MinSecretLength))

func TestPasswordHash(t *testing.T) {
	first, err := HashPassword("senha-correta")
	if err != nil {
		t.Fatal(err)
	}
	second, err := HashPassword("senha-correta")
	if err != nil {
		t.Fatal(err)
	}
	if first == second || strings.Contains(first, "senha-correta") {
		t.Fatal("hash deve usar salt e não conter a senha")
	}
	for password, want := range map[string]bool{"senha-correta": true, "senha-errada!": false} {
		got, err := VerifyPassword(first, password)
		if err != nil || got != want {
			t.Fatalf("verificação de %q: %v %v", password, got, err)
		}
	}
	if _, err := HashPassword("curta"); !errors.Is(err, ErrPasswordLength) {
		t.Fatal("senha curta aceita")
	}
}

func TestTokenValidation(t *testing.T) {
	session := Session{ID: "s1", UserID: "alice", ExpiresAt: time.Now().Add(time.Hour)}
	valid, err := signToken(testSecret, session)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseToken(testSecret, valid)
	if err != nil || got.UserID != "alice" || got.ID != "s1" {
		t.Fatalf("token válido recusado: %+v %v", got, err)
	}
	expired, _ := signToken(testSecret, Session{ID: "s1", UserID: "alice", ExpiresAt: time.Now().Add(-time.Minute)})
	forged, _ := signToken([]byte("Chave"), session)
	unsigned, _ := jwt.NewWithClaims(jwt.SigningMethodNone,
		jwt.MapClaims{"sub": "alice", "sid": "s1", "iss": issuer}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	noExpiry, _ := jwt.NewWithClaims(jwt.SigningMethodHS256,
		jwt.MapClaims{"sub": "alice", "sid": "s1", "iss": issuer}).SignedString(testSecret)
	for name, token := range map[string]string{
		"expirado": expired, "chave antiga": forged, "sem assinatura": unsigned,
		"sem validade": noExpiry, "lixo": "abc",
	} {
		if _, err := parseToken(testSecret, token); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("token %s aceito", name)
		}
	}
}

func TestServiceRequiresStrongSecret(t *testing.T) {
	_, err := NewService(nil, &user.UserManager{}, Config{Secret: []byte("Chave"), SessionTTL: time.Hour})
	if err == nil {
		t.Fatal("chave fraca aceita")
	}
}

// Integração: cada execução usa um esquema próprio no PostgreSQL informado.
func TestRegisterLoginLogout(t *testing.T) {
	url := os.Getenv("RECOVERY_TEST_DB_URL")
	if url == "" {
		t.Skip("RECOVERY_TEST_DB_URL não informado; integração PostgreSQL não executada")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	schemaName := fmt.Sprintf("auth_test_%d", time.Now().UnixNano())
	cfg.ConnConfig.RuntimeParams["search_path"] = schemaName
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DROP SCHEMA "+schemaName+" CASCADE")
	if _, err := pool.Exec(ctx, `CREATE TABLE users(id TEXT PRIMARY KEY,saldo BIGINT NOT NULL);
		CREATE TABLE inventory(user_id TEXT NOT NULL,ticker TEXT NOT NULL,quantity BIGINT NOT NULL,PRIMARY KEY(user_id,ticker));
		INSERT INTO users VALUES('antigo',5)`); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	um := &user.UserManager{Users: map[string]*user.User{}}
	service, err := NewService(pool, um, Config{Secret: testSecret, SessionTTL: time.Hour,
		Tickers: []string{"PETR4"}, InitialCash: 1000, InitialStock: 7})
	if err != nil {
		t.Fatal(err)
	}

	if err := service.Register(ctx, "alice", "senha-correta"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "antigo"} {
		if err := service.Register(ctx, name, "outra-senha"); !errors.Is(err, ErrUserExists) {
			t.Errorf("conta %s sobrescrita: %v", name, err)
		}
	}
	if err := service.Register(ctx, "random_x_00", "senha-correta"); !errors.Is(err, ErrInvalidUsername) {
		t.Error("prefixo reservado aceito")
	}
	state, err := um.Snapshot("alice")
	if err != nil || state.Cash != 1000 || state.Positions["PETR4"].Available != 7 {
		t.Fatalf("conta não disponível em memória: %+v %v", state, err)
	}
	for _, c := range [][2]string{{"alice", "senha-errada"}, {"ninguem", "senha-correta"}, {"antigo", "senha-correta"}} {
		if _, _, err := service.Login(ctx, c[0], c[1]); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("login indevido de %s: %v", c[0], err)
		}
	}
	token, _, err := service.Login(ctx, "alice", "senha-correta")
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := service.Login(ctx, "alice", "senha-correta")
	if err != nil {
		t.Fatal(err)
	}
	session, err := service.Authenticate(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Logout(ctx, session); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, token); !errors.Is(err, ErrInvalidToken) {
		t.Error("token aceito após logout")
	}
	if _, err := service.Authenticate(ctx, other); err != nil {
		t.Error("logout encerrou outra sessão:", err)
	}
}
