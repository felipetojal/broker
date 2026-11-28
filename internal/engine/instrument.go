package engine

import (
	"errors"
	"fmt"
)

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

	if price <= 0 || quantity <= 0 {
		return errors.New("preco ou quantidade invalido")
	}

	if price%r.TickSize != 0{
		return fmt.Errorf("preco deve ser multiplo de: %d", r.TickSize)
	}

	if quantity%r.LoteSize != 0 {
		return fmt.Errorf("quantidade deve ser multiplo de %d", r.LoteSize)
	}

	return nil
}
