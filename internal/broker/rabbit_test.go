package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/db"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	amqp "github.com/rabbitmq/amqp091-go"
)

type brokerTestAck struct {
	kind              string
	tag               uint64
	multiple, requeue bool
}
type brokerTestAcknowledger struct{ events chan brokerTestAck }

func (a *brokerTestAcknowledger) Ack(tag uint64, multiple bool) error {
	a.events <- brokerTestAck{kind: "ack", tag: tag, multiple: multiple}
	return nil
}
func (a *brokerTestAcknowledger) Nack(tag uint64, multiple, requeue bool) error {
	a.events <- brokerTestAck{kind: "nack", tag: tag, multiple: multiple, requeue: requeue}
	return nil
}
func (a *brokerTestAcknowledger) Reject(tag uint64, requeue bool) error {
	a.events <- brokerTestAck{kind: "reject", tag: tag, requeue: requeue}
	return nil
}

type brokerTestHub struct{ messages chan []byte }

func (h *brokerTestHub) Send(body []byte) { h.messages <- bytes.Clone(body) }

type brokerTestSettler struct {
	mu      sync.Mutex
	seen    map[string]bool
	effects int
	err     error
}

func (u *brokerTestSettler) LiquidarTrade(t engine.Trade) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.err != nil {
		return u.err
	}
	if !u.seen[t.IdTrade] {
		u.seen[t.IdTrade] = true
		u.effects++
	}
	return nil
}
func brokerTestTrade() engine.Trade {
	return engine.Trade{IdTrade: "reconnect-trade", IdBuyOrder: "buy", IdSellOrder: "sell", IdBuy: "buyer", IdSell: "seller", Ticker: "PETR4", PriceBuy: 100, PriceSell: 90, QuantitySell: 4, TradeAt: time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)}
}
func brokerTestDelivery(t *testing.T, ack *brokerTestAcknowledger, tag uint64) amqp.Delivery {
	t.Helper()
	raw, err := json.Marshal(brokerTestTrade())
	if err != nil {
		t.Fatal(err)
	}
	return amqp.Delivery{Body: raw, Acknowledger: ack, DeliveryTag: tag}
}
func brokerTestRequest(t *testing.T, requests <-chan db.PersistRequest) db.PersistRequest {
	t.Helper()
	select {
	case r := <-requests:
		return r
	case <-time.After(time.Second):
		t.Fatal("trade não chegou ao worker")
		return db.PersistRequest{}
	}
}
func brokerTestEvent(t *testing.T, ack *brokerTestAcknowledger) brokerTestAck {
	t.Helper()
	select {
	case e := <-ack.events:
		return e
	case <-time.After(time.Second):
		t.Fatal("Ack/Nack não recebido")
		return brokerTestAck{}
	}
}
func brokerTestNoAck(t *testing.T, ack *brokerTestAcknowledger) {
	t.Helper()
	select {
	case e := <-ack.events:
		t.Fatalf("confirmação antecipada/inesperada: %+v", e)
	case <-time.After(20 * time.Millisecond):
	}
}
func brokerTestEnd(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(time.Second):
		t.Fatal("consumer não encerrou")
		return nil
	}
}

func TestBrokerAckOnlyAfterCommitResult(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mq := &RabbitMQ{ctx: ctx}
	ack := &brokerTestAcknowledger{events: make(chan brokerTestAck, 4)}
	hub := &brokerTestHub{messages: make(chan []byte, 4)}
	um := &brokerTestSettler{seen: map[string]bool{}}
	messages := make(chan amqp.Delivery, 4)
	requests := make(chan db.PersistRequest, 4)
	done := make(chan error, 1)
	go func() { done <- mq.consume(deliveryStream{messages: messages}, hub, requests, um) }()
	messages <- brokerTestDelivery(t, ack, 1)
	request := brokerTestRequest(t, requests)
	brokerTestNoAck(t, ack)
	request.Result <- db.PersistResult{TradeID: request.Trade.IdTrade}
	event := brokerTestEvent(t, ack)
	if event.kind != "ack" || event.tag != 1 || event.multiple {
		t.Fatalf("ACK incorreto: %+v", event)
	}
	select {
	case <-hub.messages:
	case <-time.After(time.Second):
		t.Fatal("broadcast não emitido após persistência")
	}
	cancel()
	_ = brokerTestEnd(t, done)
}

func TestBrokerRedeliveryAfterChannelLoss(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mq := &RabbitMQ{ctx: ctx}
	ack := &brokerTestAcknowledger{events: make(chan brokerTestAck, 4)}
	hub := &brokerTestHub{messages: make(chan []byte, 4)}
	um := &brokerTestSettler{seen: map[string]bool{}}
	requests := make(chan db.PersistRequest, 4)
	firstMessages := make(chan amqp.Delivery, 2)
	closed := make(chan *amqp.Error)
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- mq.consume(deliveryStream{messages: firstMessages, closed: closed}, hub, requests, um)
	}()
	firstMessages <- brokerTestDelivery(t, ack, 1)
	oldRequest := brokerTestRequest(t, requests)
	close(closed)
	if !errors.Is(brokerTestEnd(t, firstDone), errConsumerTransport) {
		t.Fatal("perda de canal não reconhecida")
	}
	brokerTestNoAck(t, ack)
	// Resposta tardia do worker não pode bloqueá-lo após o consumer desaparecer.
	sent := make(chan struct{})
	go func() { oldRequest.Result <- db.PersistResult{TradeID: oldRequest.Trade.IdTrade}; close(sent) }()
	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("resposta antiga bloqueou o worker")
	}
	secondMessages := make(chan amqp.Delivery, 2)
	secondDone := make(chan error, 1)
	go func() { secondDone <- mq.consume(deliveryStream{messages: secondMessages}, hub, requests, um) }()
	secondMessages <- brokerTestDelivery(t, ack, 2)
	newRequest := brokerTestRequest(t, requests)
	brokerTestNoAck(t, ack)
	newRequest.Result <- db.PersistResult{TradeID: newRequest.Trade.IdTrade}
	event := brokerTestEvent(t, ack)
	if event.kind != "ack" || event.tag != 2 {
		t.Fatalf("ACK da geração incorreta: %+v", event)
	}
	um.mu.Lock()
	effects := um.effects
	um.mu.Unlock()
	if effects != 1 {
		t.Fatalf("liquidação repetida: %d efeitos", effects)
	}
	cancel()
	_ = brokerTestEnd(t, secondDone)
}

func TestBrokerPersistenceErrorRemainsUnacked(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mq := &RabbitMQ{ctx: ctx}
	ack := &brokerTestAcknowledger{events: make(chan brokerTestAck, 4)}
	messages := make(chan amqp.Delivery, 2)
	requests := make(chan db.PersistRequest, 2)
	done := make(chan error, 1)
	go func() {
		done <- mq.consume(deliveryStream{messages: messages}, &brokerTestHub{messages: make(chan []byte, 2)}, requests, &brokerTestSettler{seen: map[string]bool{}})
	}()
	messages <- brokerTestDelivery(t, ack, 1)
	request := brokerTestRequest(t, requests)
	request.Result <- db.PersistResult{TradeID: request.Trade.IdTrade, Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}
	err := brokerTestEnd(t, done)
	if !retryConsumer(err) {
		t.Fatalf("erro de conexão ao DB não considerado transitório: %v", err)
	}
	brokerTestNoAck(t, ack)
}

func TestBrokerUnregisteredTradeIsTerminal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mq := &RabbitMQ{ctx: ctx}
	ack := &brokerTestAcknowledger{events: make(chan brokerTestAck, 4)}
	messages := make(chan amqp.Delivery, 2)
	done := make(chan error, 1)
	go func() {
		done <- mq.consume(deliveryStream{messages: messages}, &brokerTestHub{messages: make(chan []byte, 2)}, make(chan db.PersistRequest, 2), &brokerTestSettler{seen: map[string]bool{}, err: user.ErrTradeNotRegistered})
	}()
	messages <- brokerTestDelivery(t, ack, 1)
	err := brokerTestEnd(t, done)
	if retryConsumer(err) {
		t.Fatalf("recovery ausente foi tratado como simples falha de conexão: %v", err)
	}
	brokerTestNoAck(t, ack)
}

func TestBrokerInvalidJSONUsesDeadLetter(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mq := &RabbitMQ{ctx: ctx}
	ack := &brokerTestAcknowledger{events: make(chan brokerTestAck, 4)}
	messages := make(chan amqp.Delivery, 2)
	done := make(chan error, 1)
	go func() {
		done <- mq.consume(deliveryStream{messages: messages}, &brokerTestHub{messages: make(chan []byte, 2)}, make(chan db.PersistRequest, 2), &brokerTestSettler{seen: map[string]bool{}})
	}()
	messages <- amqp.Delivery{Body: []byte("{"), DeliveryTag: 3, Acknowledger: ack}
	event := brokerTestEvent(t, ack)
	if event.kind != "nack" || event.requeue || event.multiple {
		t.Fatalf("JSON inválido com confirmação incorreta: %+v", event)
	}
	cancel()
	_ = brokerTestEnd(t, done)
}
