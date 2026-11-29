package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	issuer = "bolsa-motor"
	// MinSecretLength é o tamanho mínimo, em bytes, da chave HMAC.
	MinSecretLength = 32
)

// ErrInvalidToken é devolvido para qualquer token recusado, sem detalhar o motivo.
var ErrInvalidToken = errors.New("token inválido ou expirado")

type claims struct {
	SessionID string `json:"sid"`
	jwt.RegisteredClaims
}

// Session identifica um login ativo de um investidor.
type Session struct {
	ID        string
	UserID    string
	ExpiresAt time.Time
}

func signToken(secret []byte, s Session) (string, error) {
	c := claims{
		SessionID: s.ID,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Subject:   s.UserID,
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(s.ExpiresAt),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(secret)
}

// parseToken confere assinatura, algoritmo, emissor e validade. A revogação
// da sessão é conferida separadamente no banco.
func parseToken(secret []byte, token string) (Session, error) {
	var c claims
	_, err := jwt.ParseWithClaims(token, &c,
		func(*jwt.Token) (any, error) { return secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithExpirationRequired(),
	)
	if err != nil || c.Subject == "" || c.SessionID == "" {
		return Session{}, ErrInvalidToken
	}
	return Session{ID: c.SessionID, UserID: c.Subject, ExpiresAt: c.ExpiresAt.Time}, nil
}
