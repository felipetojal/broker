package ws

import "github.com/gorilla/websocket"

// Hub distribui eventos aos clientes conectados. O mapa de clientes pertence
// exclusivamente à goroutine de Run.
type Hub struct {
	clients    map[*Client]bool
	broadcast  chan []byte
	register   chan *Client
	unregister chan *Client
	disconnect chan string
}

func (h *Hub) Send(message []byte) {
	h.broadcast <- message
}

// DisconnectSession fecha todas as conexões abertas por uma sessão encerrada.
func (h *Hub) DisconnectSession(sessionID string) {
	h.disconnect <- sessionID
}

func NewHub() *Hub {
	return &Hub{
		clients:    make(map[*Client]bool),
		broadcast:  make(chan []byte),
		register:   make(chan *Client),
		unregister: make(chan *Client),
		disconnect: make(chan string),
	}
}

func (h *Hub) Run() {
	for {
		select {
		case client := <-h.register:
			h.clients[client] = true

		case client := <-h.unregister:
			delete(h.clients, client)

		case sessionID := <-h.disconnect:
			for client := range h.clients {
				if sessionID != "" && client.session.ID == sessionID {
					client.close(closeSessionEnded, "sessão encerrada")
					delete(h.clients, client)
				}
			}

		case message := <-h.broadcast:
			for client := range h.clients {
				select {
				case client.send <- message:
				default:
					// Cliente lento: é desconectado e pode reconectar.
					client.close(websocket.ClosePolicyViolation, "cliente lento")
					delete(h.clients, client)
				}
			}
		}
	}
}
