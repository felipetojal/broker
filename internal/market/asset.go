// Package market mantém o catálogo de ativos virtuais negociáveis e os dados
// públicos de cada um.
package market

import (
	"fmt"
	"regexp"
	"strings"
)

// DefaultReferencePrice é o preço inicial, em centavos, de um ativo novo. A
// variação é calculada em relação a ele.
const DefaultReferencePrice = 100

type Asset struct {
	Ticker         string `json:"ticker"`
	Name           string `json:"name"`
	ReferencePrice int64  `json:"reference_price"`
}

var tickerPattern = regexp.MustCompile(`^[A-Z0-9]{1,12}$`)

// Empresas virtuais; um ticker fora desta lista usa o próprio código como nome.
var names = map[string]string{
	"PETR4": "Petrobras PN (virtual)",
	"PRIO3": "PRIO ON (virtual)",
	"ITUB4": "Itaú Unibanco PN (virtual)",
	"BBDC4": "Bradesco PN (virtual)",
	"VALE3": "Vale ON (virtual)",
}

// ParseTickers interpreta a lista separada por vírgulas da variável TICKERS,
// sem repetições. Falha se estiver vazia ou tiver um código inválido.
func ParseTickers(list string) ([]string, error) {
	var tickers []string
	seen := map[string]bool{}
	for _, ticker := range strings.Split(list, ",") {
		ticker = strings.ToUpper(strings.TrimSpace(ticker))
		if ticker == "" || seen[ticker] {
			continue
		}
		if !tickerPattern.MatchString(ticker) {
			return nil, fmt.Errorf("ticker inválido: %q (use 1 a 12 letras ou números)", ticker)
		}
		seen[ticker] = true
		tickers = append(tickers, ticker)
	}
	if len(tickers) == 0 {
		return nil, fmt.Errorf("nenhum ativo configurado")
	}
	return tickers, nil
}

func newAsset(ticker string, price int64) Asset {
	name := names[ticker]
	if name == "" {
		name = ticker
	}
	return Asset{Ticker: ticker, Name: name, ReferencePrice: price}
}
