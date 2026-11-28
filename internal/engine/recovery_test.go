package engine

import (
	"errors"
	"testing"
)

type forbiddenRegistrar struct{ called bool }

func (r *forbiddenRegistrar) RegistrarExecucao(Trade) error {
	r.called = true
	return errors.New("matching durante restore")
}

func TestRestoreBookDoesNotMatchBeforeReservations(t *testing.T) {
	r := &forbiddenRegistrar{}
	book := NewOrderBook(nil, r)
	for _, o := range []*Order{
		{Id: "buy", IdUser: "b", Ticker: "TEST", OrderSide: Buy, Price: 100, Quantity: 2, In: 10},
		{Id: "sell", IdUser: "s", Ticker: "TEST", OrderSide: Sell, Price: 90, Quantity: 2, In: 11},
	} {
		if err := book.RestoreOrder(o); err != nil {
			t.Fatal(err)
		}
	}
	if r.called || len(book.Trades) != 0 || len(book.Orders) != 2 {
		t.Fatal("restore executou matching")
	}
}
func TestCancelPersistenceFailureKeepsOrder(t *testing.T) {
	book := NewOrderBook(nil, &forbiddenRegistrar{})
	o := &Order{Id: "buy", IdUser: "b", Ticker: "TEST", OrderSide: Buy, Price: 100, Quantity: 2, In: 1}
	if err := book.RestoreOrder(o); err != nil {
		t.Fatal(err)
	}
	_, err := book.CancelDurable(o, func(*Order) error { return errors.New("banco indisponível") })
	if err == nil || o.IsCanceled || book.Orders[o.Id] != o {
		t.Fatal("cancelamento RAM antecipado")
	}
}
func TestRestoreBookPreservesFIFO(t *testing.T) {
	book := NewOrderBook(nil, &forbiddenRegistrar{})
	for _, o := range []*Order{
		{Id: "later", IdUser: "b", Ticker: "TEST", OrderSide: Buy, Price: 100, Quantity: 1, In: 20},
		{Id: "earlier", IdUser: "b", Ticker: "TEST", OrderSide: Buy, Price: 100, Quantity: 1, In: 10},
	} {
		if err := book.RestoreOrder(o); err != nil {
			t.Fatal(err)
		}
	}
	if book.BuyPQ.Top().Id != "earlier" || book.nextSequence != 20 {
		t.Fatal("FIFO/sequence perdida")
	}
}
