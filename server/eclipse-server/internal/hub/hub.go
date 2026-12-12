package hub

import (
	"log"
	"sync"
)

type Hub struct {
	// All connected clients
	Clients map[*Client]bool

	// Channel for broadcasting messages to all clients
	Broadcast chan []byte

	// Register channel for new clients
	Register chan *Client

	// Unregister channel for disconnecting clients
	Unregister chan *Client

	mu sync.RWMutex
}

func NewHub() *Hub {
	return &Hub{
		Clients:    make(map[*Client]bool),
		Broadcast:  make(chan []byte, 256),
		Register:   make(chan *Client),
		Unregister: make(chan *Client),
	}
}

func (h *Hub) Run() {
	for {
		select {
		case client := <-h.Register:
			h.mu.Lock()
			h.Clients[client] = true
			clientCount := len(h.Clients)
			h.mu.Unlock()

			log.Printf("✅ Client registered (Total: %d)", clientCount)

		case client := <-h.Unregister:
			h.mu.Lock()
			if _, ok := h.Clients[client]; ok {
				delete(h.Clients, client)
				close(client.Send)
				log.Printf("❌ Client disconnected (Total: %d)", len(h.Clients))
			}
			h.mu.Unlock()

		case message := <-h.Broadcast:
			h.mu.RLock()
			var deadClients []*Client
			for client := range h.Clients {
				select {
				case client.Send <- message:
				default:
					deadClients = append(deadClients, client)
				}
			}
			h.mu.RUnlock()

			if len(deadClients) > 0 {
				h.mu.Lock()
				for _, client := range deadClients {
					if _, ok := h.Clients[client]; ok {
						close(client.Send)
						delete(h.Clients, client)
					}
				}
				h.mu.Unlock()
			}
		}
	}
}

// GetClientCount returns the number of connected clients
func (h *Hub) GetClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.Clients)
}
