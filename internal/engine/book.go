package engine

import (
	"container/heap"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"sync"
	"time"

)

type Clock interface {
	Now() time.Time
}

type ExecutionRegistrar interface {
	RegistrarExecucao(t Trade) error
}


type OrderBook struct {
	SellPQ       SellPriorityQueue
	BuyPQ        BuyPriorityQueue
	Orders       map[string]*Order
	Trades       []Trade
	Metricas     Metricas
	cancelEvents []CancellEvent
	orderStats   map[string]*AdmitedQuantity
	registrar    ExecutionRegistrar
	broadcaster  Broadcaster
	nextSequence int64
	mu           sync.Mutex
}

func NewOrderBook(b Broadcaster, r ExecutionRegistrar) *OrderBook {
	ob := &OrderBook{
		SellPQ:      SellPriorityQueue{OrderPriorityQueue: make(OrderPriorityQueue, 0)},
		BuyPQ:       BuyPriorityQueue{OrderPriorityQueue: make(OrderPriorityQueue, 0)},
		Orders:      make(map[string]*Order),
		orderStats:  make(map[string]*AdmitedQuantity),
		broadcaster: b,
		registrar:   r,
	}

	heap.Init(&ob.BuyPQ)
	heap.Init(&ob.SellPQ)
	return ob
}

func (ob *OrderBook) AddOrder(ord *Order) error {
	ob.mu.Lock()
	defer ob.mu.Unlock()

	if ord == nil {
		return fmt.Errorf("ordem nula")
	}

	if _, exists := ob.orderStats[ord.Id]; exists {
		return fmt.Errorf("ordem já registrada nas estatísticas")
	}
	if _, exists := ob.Orders[ord.Id]; exists {
		return fmt.Errorf("ordem já presente no livro")
	}

	stats := &AdmitedQuantity{
		IdUser:            ord.IdUser,
		OrderId:           ord.Id,
		Ticker:            ord.Ticker,
		OrderSide:         ord.OrderSide,
		AdmittedAt:        ord.CreateAt,
		QuantidadeInicial: ord.Quantity,
	}

	ob.orderStats[ord.Id] = stats
	ob.Orders[ord.Id] = ord

	if ord.In <= ob.nextSequence {
		ob.nextSequence++
		ord.In = ob.nextSequence
	} else {
		ob.nextSequence = ord.In
	}

	if ord.OrderSide == Buy {
		heap.Push(&ob.BuyPQ, ord)
	} else if ord.OrderSide == Sell {
		heap.Push(&ob.SellPQ, ord)
	}

	if err := ob.Match(); err != nil {
		return err
	}

	stats.QuantidadeInserida = ord.Quantity
	return nil
}

func (ob *OrderBook) CancellOrder(ord *Order) *Order {
	ob.mu.Lock()
	defer ob.mu.Unlock()

	o, exists := ob.Orders[ord.Id]

	if !exists || o.IsCanceled || o.Quantity <= 0 || o.IdUser != ord.IdUser {
		return nil
	}

	o.IsCanceled = true
	delete(ob.Orders, o.Id)
	ob.removeFromQueue(o)
	canceled := *o
	return &canceled
}

// Retira da fila de prioridade uma ordem cancelada, em qualquer posição.
// Chamado somente sob o lock do livro.
func (ob *OrderBook) removeFromQueue(o *Order) {
	var queue heap.Interface = &ob.BuyPQ
	orders := ob.BuyPQ.OrderPriorityQueue
	if o.OrderSide == Sell {
		queue, orders = &ob.SellPQ, ob.SellPQ.OrderPriorityQueue
	}
	if i := o.Index; i >= 0 && i < len(orders) && orders[i] == o {
		heap.Remove(queue, i)
	}
}

func (ob *OrderBook) broadcastTrade(t Trade) {
	if ob.broadcaster == nil {
		return
	}
	b, err := json.Marshal(t)
	if err != nil {
		fmt.Println(err)
		panic(err)
	}
	if ob.broadcaster != nil {
		ob.broadcaster.Send(b)
	}

}

// CreateTrade executa ao preço da ordem que já estava no livro (a de menor
// sequência). Quem chega depois recebe esse preço, nunca pior que o seu limite.
// PriceSell é o preço da execução; PriceBuy, o limite do comprador, usado para
// liberar a reserva.
func CreateTrade(topBuy *Order, topSell *Order, quantity int64) Trade {
	price := topSell.Price
	if topBuy.In < topSell.In {
		price = topBuy.Price
	}
	return Trade{
		IdTrade:      rand.Text(),
		IdBuyOrder:   topBuy.Id,
		IdSellOrder:  topSell.Id,
		IdBuy:        topBuy.IdUser,
		IdSell:       topSell.IdUser,
		PriceSell:    price,
		QuantitySell: quantity,
		PriceBuy:     topBuy.Price,
		Ticker:       topSell.Ticker,
		TradeAt:      time.Now(),
	}
}

func VerificarTrade(t Trade, ob *OrderBook) error {
	return ob.registrar.RegistrarExecucao(t)
}

func (ob *OrderBook) Match() error {
	for ob.BuyPQ.Len() > 0 && ob.SellPQ.Len() > 0 {
		topBuy := ob.BuyPQ.Top()
		if topBuy.IsCanceled {
			heap.Pop(&ob.BuyPQ)
			delete(ob.Orders, topBuy.Id)
			continue
		}

		topSell := ob.SellPQ.Top()
		if topSell.IsCanceled {
			heap.Pop(&ob.SellPQ)
			delete(ob.Orders, topSell.Id)
			continue
		}

		if topBuy.Price < topSell.Price {
			break
		}

		q := min(topBuy.Quantity, topSell.Quantity)
		t := CreateTrade(topBuy, topSell, q)

		if err := ob.registrar.RegistrarExecucao(t); err != nil {
			return err
		}

		if stats := ob.orderStats[topBuy.Id]; stats != nil {
			stats.QuantidadeExecutada += q
		}

		if stats := ob.orderStats[topSell.Id]; stats != nil {
			stats.QuantidadeExecutada += q
		}

		topBuy.Quantity -= q
		topSell.Quantity -= q

		if topBuy.Quantity == 0 {
			heap.Pop(&ob.BuyPQ)
			delete(ob.Orders, topBuy.Id)
		}

		if topSell.Quantity == 0 {
			heap.Pop(&ob.SellPQ)
			delete(ob.Orders, topSell.Id)
		}

		ob.Trades = append(ob.Trades, t)
		ob.broadcastTrade(t)
	}

	return nil
}

// before runs under the book lock, BEFORE changing the order in RAM.
func (ob *OrderBook) CancelDurable(ord *Order, before func(*Order) error) (*Order, error) {
	ob.mu.Lock()
	defer ob.mu.Unlock()
	o := ob.Orders[ord.Id]
	if o == nil || o.IsCanceled || o.Quantity <= 0 || o.IdUser != ord.IdUser || o.Ticker != ord.Ticker {
		return nil, fmt.Errorf("ordem não encontrada, finalizada ou pertence a outro usuário")
	}
	if err := before(o); err != nil {
		return nil, err
	}
	o.IsCanceled = true
	delete(ob.Orders, o.Id)
	ob.removeFromQueue(o)
	copy := *o
	return &copy, nil
}
func (ob *OrderBook) RestoreOrder(o *Order) error {
	ob.mu.Lock()
	defer ob.mu.Unlock()
	if o == nil || o.Quantity <= 0 || o.IsCanceled || ob.Orders[o.Id] != nil {
		return fmt.Errorf("ordem inválida/duplicada no recovery")
	}
	if o.OrderSide != Buy && o.OrderSide != Sell {
		return fmt.Errorf("lado inválido no recovery")
	}
	ob.Orders[o.Id] = o
	if o.In > ob.nextSequence {
		ob.nextSequence = o.In
	}
	if o.OrderSide == Buy {
		heap.Push(&ob.BuyPQ, o)
	} else {
		heap.Push(&ob.SellPQ, o)
	}
	return nil
}

// GetMetricas reads active orders without mutating the priority queues.
// A missing side is a valid book state: check HasBid/HasAsk before using
// Spread or MidPrice. LastPrice is the last match recorded in this book.
func (ob *OrderBook) GetMetricas() (Metricas, error) {
	ob.mu.Lock()
	defer ob.mu.Unlock()

	var m Metricas
	for _, ord := range ob.Orders {
		if ord == nil || ord.IsCanceled || ord.Quantity <= 0 || ord.Price <= 0 {
			continue
		}
		switch ord.OrderSide {
		case Buy:
			if !m.HasBid || ord.Price > m.Bid {
				m.Bid = ord.Price
				m.HasBid = true
			}
		case Sell:
			if !m.HasAsk || ord.Price < m.Ask {
				m.Ask = ord.Price
				m.HasAsk = true
			}
		}
	}

	if m.HasBid && m.HasAsk {
		m.Spread = m.Ask - m.Bid
		m.MidPrice = float64(m.Ask)/2 + float64(m.Bid)/2
	}

	if len(ob.Trades) > 0 {
		m.LastPrice = ob.Trades[len(ob.Trades)-1].PriceSell
		m.HasLastPrice = m.LastPrice > 0
	}

	return m, nil
}

func (ob *OrderBook) AddEventCancel(event CancellEvent) {
	ob.mu.Lock()
	defer ob.mu.Unlock()

	stats := ob.orderStats[event.OrderId]

	if stats != nil {
		if stats.QuantidadeCancelada > 0 {
			return
		}
		stats.QuantidadeCancelada = event.Quantity
	}

	ob.cancelEvents = append(ob.cancelEvents, event)
}

func (ob *OrderBook) GetOrderStats() []AdmitedQuantity {
	ob.mu.Lock()
	defer ob.mu.Unlock()

	result := make([]AdmitedQuantity, 0, len(ob.orderStats))

	for _, stats := range ob.orderStats {
		result = append(result, *stats)
	}

	return result
}


func (ob *OrderBook) ResumeMatching() error {
	ob.mu.Lock()
	defer ob.mu.Unlock()
	return ob.Match()
}

func (ob *OrderBook) ExportData() BookExport {
	ob.mu.Lock()
	defer ob.mu.Unlock()

	stats := make([]AdmitedQuantity, 0, len(ob.orderStats))
	for _, value := range ob.orderStats {
		stats = append(stats, *value)
	}

	cancels := make([]CancellEvent, len(ob.cancelEvents))
	copy(cancels, ob.cancelEvents)

	trades := make([]Trade, len(ob.Trades))
	copy(trades, ob.Trades)

	return BookExport{
		ExportedAt:   time.Now().UTC(),
		OrderStats:   stats,
		CancelEvents: cancels,
		Trades:       trades,
	}
}
