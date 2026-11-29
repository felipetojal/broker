package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	MinPasswordLength = 8
	MaxPasswordLength = 128

	hashScheme     = "pbkdf2-sha256"
	hashIterations = 600_000
	maxIterations  = 5_000_000
	saltLength     = 16
	keyLength      = 32
)

// ErrPasswordLength indica senha fora dos limites aceitos.
var ErrPasswordLength = fmt.Errorf("a senha deve ter de %d a %d caracteres", MinPasswordLength, MaxPasswordLength)

// HashPassword deriva a senha com PBKDF2-SHA256 e salt aleatório.
// Formato armazenado: esquema$iterações$salt$chave (base64).
func HashPassword(password string) (string, error) {
	if len(password) < MinPasswordLength || len(password) > MaxPasswordLength {
		return "", ErrPasswordLength
	}
	salt := make([]byte, saltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, hashIterations, keyLength)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("%s$%d$%s$%s", hashScheme, hashIterations,
		enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// VerifyPassword compara a senha com o hash armazenado em tempo constante.
func VerifyPassword(stored, password string) (bool, error) {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != hashScheme {
		return false, errors.New("formato de hash desconhecido")
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < 1 || iterations > maxIterations {
		return false, errors.New("número de iterações inválido")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false, err
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(want) != keyLength {
		return false, errors.New("chave armazenada inválida")
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iterations, len(want))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
