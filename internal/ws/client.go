package ws

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/gorilla/websocket"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 60 * time.Second
	pingPeriord    = (pongWait * 9) / 10
	maxMessageSize = 512
)

var (
	newline = []byte{'\n'}
	space   = []byte{' '}
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

type Client struct {
	hub    *Hub
	um     *user.UserManager
	conn   *websocket.Conn
	ex     *engine.Exchange
	send   chan []byte
	UserId string
}

func (c *Client) readPump() {
	defer func() {
		c.hub.unregister <- c
		c.conn.Close()
	}()

	c.conn.SetReadLimit(maxMessageSize)
	c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		c.conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})

	for {
		_, message, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				log.Printf("error: %v", err)
			}
			break
		}
		message = bytes.TrimSpace(bytes.Replace(message, newline, space, -1))
		var orders []engine.Order
		er := json.Unmarshal(message, &orders)
		if er != nil {
			log.Printf("Error: %v", er)
			break
		}

		for _, order := range orders {
			order.IdUser = c.UserId
			status, message := "accepted", "Ordem persistida."
			var err error
			if order.FlagCancelar {
				_, err = c.ex.CancelOrder(&order)
				status, message = "canceled", "Cancelamento persistido."
			} else {
				err = c.ex.SubmitOrder(&order)
			}
			if err != nil {
				status, message = "error", err.Error()
			}
			payload, _ := json.Marshal(map[string]string{"status": status, "id": order.Id, "ticker": order.Ticker, "message": message})
			c.send <- payload
		}
	}
}

func (c *Client) writePump() {
	ticker := time.NewTicker(pingPeriord)
	defer func() {
		ticker.Stop()
		c.conn.Close()
	}()

	for {
		select {
		case message, ok := <-c.send:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			w, err := c.conn.NextWriter(websocket.TextMessage)
			if err != nil {
				return
			}
			w.Write(message)

			n := len(c.send)
			for i := 0; i < n; i++ {
				w.Write(newline)
				w.Write(<-c.send)
			}

			if err := w.Close(); err != nil {
				return
			}

		case <-ticker.C:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func SeveWs(hub *Hub, ex *engine.Exchange, um *user.UserManager, w http.ResponseWriter, r *http.Request, usedID string) {
	conn, err := upgrader.Upgrade(w, r, nil)

	if err != nil {
		log.Println(err)
		return
	}

	client := &Client{
		hub:    hub,
		conn:   conn,
		ex:     ex,
		um:     um,
		send:   make(chan []byte, 256),
		UserId: usedID,
	}
	client.hub.register <- client

	go client.writePump()
	go client.readPump()
}
