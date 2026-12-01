package ws

import (
	"bytes"
	"encoding/json"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/observability"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/gorilla/websocket"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 60 * time.Second
	pingPeriord    = (pongWait * 9) / 10
	maxMessageSize = 4096

	// closeSessionEnded avisa o cliente de que precisa fazer login novamente.
	closeSessionEnded = 4001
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

// Session identifica o login que abriu a conexão. Nas rotas de teste, ID e
// ExpiresAt ficam vazios.
type Session struct {
	UserID    string
	ID        string
	ExpiresAt time.Time
	// StillActive é conferida após o registro no hub, para não aceitar uma
	// sessão encerrada durante o handshake.
	StillActive func() bool
	// Greeting monta a primeira mensagem, com o estado atual do investidor.
	Greeting func() ([]byte, error)
}

type Client struct {
	hub     *Hub
	um      *user.UserManager
	conn    *websocket.Conn
	ex      *engine.Exchange
	session Session
	// send nunca é fechado: o encerramento é sinalizado por done, o que evita
	// escrita em canal fechado.
	send        chan []byte
	done        chan struct{}
	closeOnce   sync.Once
	closeCode   int
	closeReason string
}

// close pode ser chamado por qualquer goroutine, mais de uma vez.
func (c *Client) close(code int, reason string) {
	c.closeOnce.Do(func() {
		c.closeCode, c.closeReason = code, reason
		close(c.done)
	})
}

func (c *Client) closed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// reply enfileira uma resposta, sem bloquear uma conexão já encerrada.
func (c *Client) reply(payload []byte) {
	select {
	case c.send <- payload:
	case <-c.done:
	}
}

func (c *Client) readPump() {
	if !c.session.ExpiresAt.IsZero() {
		expiry := time.AfterFunc(time.Until(c.session.ExpiresAt), func() {
			c.close(closeSessionEnded, "sessão expirada")
		})
		defer expiry.Stop()
	}
	defer func() {
		c.close(websocket.CloseNormalClosure, "")
		c.hub.unregister <- c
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
		c.conn.SetReadDeadline(time.Now().Add(pongWait))
		message = bytes.TrimSpace(bytes.Replace(message, newline, space, -1))
		var orders []engine.Order
		er := json.Unmarshal(message, &orders)
		if er != nil {
			// Mensagem malformada é recusada sem derrubar a conexão.
			payload, _ := json.Marshal(map[string]string{"status": "error",
				"message": "mensagem inválida: envie uma lista JSON de ordens com preço e quantidade inteiros"})
			c.reply(payload)
			continue
		}

		for _, order := range orders {
			// Nenhuma ordem é aceita depois de logout ou expiração.
			if c.closed() {
				return
			}
			order.IdUser = c.session.UserID
			status, message := "accepted", "Ordem persistida."
			var err error
			if order.FlagCancelar {
				observability.Order("cancel_requested", &order)
				_, err = c.ex.CancelOrder(&order)
				status, message = "canceled", "Cancelamento persistido."
			} else {
				observability.Order("received", &order)
				err = c.ex.SubmitOrder(&order)
			}
			if err != nil {
				observability.Order("request_error", &order)
				status, message = "error", err.Error()
			}
			payload, _ := json.Marshal(map[string]string{"status": status, "id": order.Id, "ticker": order.Ticker, "message": message})
			c.reply(payload)
		}
	}
}

func (c *Client) writePump() {
	ticker := time.NewTicker(pingPeriord)
	defer func() {
		ticker.Stop()
		c.close(websocket.CloseNormalClosure, "")
		c.conn.Close()
	}()

	for {
		select {
		case <-c.done:
			deadline := time.Now().Add(writeWait)
			_ = c.conn.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(c.closeCode, c.closeReason), deadline)
			return

		case message := <-c.send:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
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

// SeveWs promove a requisição já autenticada a uma conexão WebSocket.
func SeveWs(hub *Hub, ex *engine.Exchange, um *user.UserManager, w http.ResponseWriter, r *http.Request, session Session) {
	conn, err := upgrader.Upgrade(w, r, nil)

	if err != nil {
		log.Println(err)
		return
	}

	client := &Client{
		hub:     hub,
		conn:    conn,
		ex:      ex,
		um:      um,
		session: session,
		send:    make(chan []byte, 256),
		done:    make(chan struct{}),
	}
	client.hub.register <- client

	go client.writePump()
	if session.StillActive != nil && !session.StillActive() {
		client.close(closeSessionEnded, "sessão encerrada")
	}
	// Registrar antes de copiar o estado garante que nenhum evento se perca.
	if session.Greeting != nil {
		if greeting, err := session.Greeting(); err != nil {
			log.Printf("estado inicial de %s: %v", session.UserID, err)
		} else {
			client.reply(greeting)
		}
	}
	go client.readPump()
}
