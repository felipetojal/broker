package engine

// StressOrder é uma cópia, sem ponteiros para o livro, para diagnóstico.
type StressOrder struct {
	ID       string `json:"id"`
	UserID   string `json:"user_id"`
	Ticker   string `json:"ticker"`
	Side     int8   `json:"side"`
	Price    int64  `json:"price"`
	Quantity int64  `json:"quantity"`
	Sequence int64  `json:"sequence"`
}

// StressSnapshot não altera o matching. Não retorna ordens canceladas/finalizadas.
func (ex *Exchange) StressSnapshot(ticker string) []StressOrder {
	ex.mu.RLock()
	book := ex.Books[ticker]
	ex.mu.RUnlock()
	result := make([]StressOrder, 0)
	if book == nil {
		return result
	}
	book.mu.Lock()
	defer book.mu.Unlock()
	// Lê as heaps para detectar também entradas duplicadas/órfãs do mapa Orders.
	appendOrder := func(o *Order) {
		if o == nil || o.IsCanceled || o.Quantity <= 0 {
			return
		}
		result = append(result, StressOrder{ID: o.Id, UserID: o.IdUser,
			Ticker: o.Ticker, Side: int8(o.OrderSide), Price: o.Price,
			Quantity: o.Quantity, Sequence: o.In})
	}
	for _, o := range book.BuyPQ.OrderPriorityQueue {
		appendOrder(o)
	}
	for _, o := range book.SellPQ.OrderPriorityQueue {
		appendOrder(o)
	}
	return result
}
