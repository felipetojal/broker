package engine

import "time"

type OrderSide int8
const (
	Buy OrderSide = 1
	Sell OrderSide = 2
)

type Order struct {
	Id string `json:"id"`
	OrderSide `json:"type"`
	Price int64 `json:"price"`
	Quantity int64 `json:"quantity"`
	FlagCancelar bool `json:"cancel"`
	In int64
	CreateAt time.Time
	Index int
	IsCanceled bool
	IdUser string `json:"id_user"`
	Ticker string `json:"ticker"`
}


type Trade struct {
	IdTrade string `json:"id_trade"`
	IdBuyOrder string `json:"buy_order_id"`
	IdSellOrder string `json:"sell_order_id"`
	IdBuy string `json:"id_buy"`
	IdSell string `json:"id_sell"`
	Ticker string `json:"ticker"`
	PriceSell int64 `json:"price"`
	QuantitySell int64 `json:"quantity"`
	PriceBuy int64 `json:"buyer_price"`
	TradeAt time.Time
}

type Metricas struct {
	HasBid       bool    `json:"has_bid"`
	HasAsk       bool    `json:"has_ask"`
	HasLastPrice bool    `json:"has_last_price"`
	Bid          int64   `json:"bid"`
	Ask          int64   `json:"ask"`
	Spread       int64   `json:"spread"`
	MidPrice     float64 `json:"mid_price"`
	LastPrice    int64   `json:"last_price"`
}


type CancellEvent struct {
	OrderId   string    `json:"id"`
	OrderSide OrderSide `json:"type"`
	Ticker    string    `json:"ticker"`
	Quantity  int64     `json:"quantity"`
	Price     int64     `json:"price"`
	CreateAt  time.Time `json:"created_at"`
}

type AdmitedQuantity struct {
	IdUser             string    `json:"id_user"`
	OrderId            string    `json:"id"`
	Ticker             string    `json:"ticker"`
	OrderSide          OrderSide `json:"side"`
	AdmittedAt         time.Time `json:"admitted_at"`
	QuantidadeInicial  int64     `json:"start_quantity"`
	QuantidadeExecutada int64    `json:"executed_quantity"`
	QuantidadeInserida int64     `json:"insert_quantity"`
	QuantidadeCancelada int64    `json:"cancel_quantity"`
}


type BookExport struct {
	ExportedAt   time.Time         `json:"exported_at"`
	OrderStats   []AdmitedQuantity `json:"order_stats"`
	CancelEvents []CancellEvent    `json:"cancel_events"`
	Trades       []Trade           `json:"trades"`
}
