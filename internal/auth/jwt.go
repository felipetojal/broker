package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var SecretKey = []byte("Chave")

func ValidateToken(tokenString string) (string, error) {
	token, err := jwt.Parse(
		tokenString, 
		func(token *jwt.Token) (interface{}, error){
			if _,ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
				return nil, errors.New("metodo de assinatura invalido")
			}
			return SecretKey, nil
		})

		if err != nil || !token.Valid {
			return "", errors.New("token invalido ou expirado")
		}

		claims, ok := token.Claims.(jwt.MapClaims)
		if !ok {
			return "", errors.New("payload invalido")
		}

		userID, ok := claims["user_id"].(string)
		if !ok {
			return "", errors.New("user_id ausente no token")
		}

		return userID, nil
}

func GenerateToken(userID string) (string, error) {
	claims := jwt.MapClaims{
		"user_id" : userID,
		"exp" : time.Now().Add(time.Hour * 24).Unix(),
		"iat" : time.Now().Unix(),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)

	return token.SignedString(SecretKey)
}
