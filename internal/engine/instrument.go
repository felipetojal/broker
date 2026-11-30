package engine

import (
	"errors"
	"fmt"
	"regexp"
)

// Limites por ordem. O produto preço x quantidade cabe em int64.
const (
	MaxPrice    int64 = 1_000_000_000
	MaxQuantity int64 = 1_000_000_000
)

var orderIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// ValidateOrder confere os campos de uma ordem nova, antes de qualquer reserva
// de saldo ou de ativos.
func (r InstrumentRules) ValidateOrder(o *Order) error {
	if o == nil {
		return errors.New("ordem nula")
	}
	if !orderIDPattern.MatchString(o.Id) {
		return errors.New("ID da ordem inválido: use 1 a 128 letras, números, ponto, _ ou -")
	}
	if o.OrderSide != Buy && o.OrderSide != Sell {
		return errors.New("tipo de ordem inválido: use 1 (compra) ou 2 (venda)")
	}
	return r.Validade(o.Price, o.Quantity)
}

type InstrumentRules struct {
	TickSize int64
	LoteSize int64
}

var DefaultRules = InstrumentRules {
	TickSize: 1,
	LoteSize: 1,
}

func(r InstrumentRules) Validade(price, quantity int64) error {
	if r.TickSize <= 0 || r.LoteSize <= 0 {
		return errors.New("configuracao de ticks ou lote invalida")
	}

	if price <= 0 || price > MaxPrice {
		return fmt.Errorf("preço deve estar entre 1 e %d centavos", MaxPrice)
	}

	if quantity <= 0 || quantity > MaxQuantity {
		return fmt.Errorf("quantidade deve estar entre 1 e %d", MaxQuantity)
	}

	if price%r.TickSize != 0{
		return fmt.Errorf("preco deve ser multiplo de: %d", r.TickSize)
	}

	if quantity%r.LoteSize != 0 {
		return fmt.Errorf("quantidade deve ser multiplo de %d", r.LoteSize)
	}

	return nil
}
