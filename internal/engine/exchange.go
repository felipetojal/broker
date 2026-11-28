package engine

import (
	"errors"
	"sync"
	"time"

)

type Broadcaster interface {
	Send(message []byte)
}

// Copies only; the durable cancellation path rechecks ownership/quantity
// under the book lock before writing PostgreSQL.
func (ex *Exchange) ExpiredOrders(before time.Time) []Order {
	ex.mu.RLock()
	defer ex.mu.RUnlock()
	var expired []Order
	for _, book := range ex.Books {
		book.mu.Lock()
		for _, o := range book.Orders {
			if !o.IsCanceled && o.Quantity > 0 && !o.CreateAt.After(before) {
				expired = append(expired, *o)
			}
		}
		book.mu.Unlock()
	}
	return expired
}

type OrderLifecycle interface {
	Submit(*Order) error
	Cancel(*Order) (*Order, error)
}

type Exchange struct {
	Lifecycle   OrderLifecycle
	Books       map[string]*OrderBook
	mu          sync.RWMutex
	Broadcaster Broadcaster
	Registrar   ExecutionRegistrar
}

func NewExchange(b Broadcaster, r ExecutionRegistrar) *Exchange {
	return &Exchange{
		Books:       make(map[string]*OrderBook),
		Broadcaster: b,
		Registrar:   r,
	}
}

func (ex *Exchange) ProcessOrder(ticker string, ord *Order) error {
	ex.mu.RLock()
	book, exists := ex.Books[ticker]
	ex.mu.RUnlock()

	if !exists {
		ex.mu.Lock()
		book, exists = ex.Books[ticker]
		if !exists {
			book = NewOrderBook(ex.Broadcaster, ex.Registrar)
			ex.Books[ticker] = book
		}
		ex.mu.Unlock()
	}
	return book.AddOrder(ord)
}

func (ex *Exchange) GetBook(ticker string) (*OrderBook, bool) {
	ex.mu.RLock()
	defer ex.mu.RUnlock()
	b, ok := ex.Books[ticker]
	return b, ok
}
func (ex *Exchange) SubmitOrder(o *Order) error {
	if ex.Lifecycle == nil {
		return errors.New("persistência de ordens não configurada")
	}
	return ex.Lifecycle.Submit(o)
}
func (ex *Exchange) CancelOrder(o *Order) (*Order, error) {
	if ex.Lifecycle == nil {
		return nil, errors.New("persistência de ordens não configurada")
	}
	return ex.Lifecycle.Cancel(o)
}

// Startup only. Never execute while reservations are still being rebuilt.
func (ex *Exchange) RestoreOrder(o *Order) error {
	b, ok := ex.Books[o.Ticker]
	if !ok {
		b = NewOrderBook(ex.Broadcaster, ex.Registrar)
		ex.Books[o.Ticker] = b
	}
	return b.RestoreOrder(o)
}
