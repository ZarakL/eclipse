package hub

import (
	"log"
	"sync"
	"time"
)

// truncateLicenseKey safely truncates a license key for logging
func truncateLicenseKey(key string) string {
	if len(key) <= 12 {
		return key + "..."
	}
	return key[:12] + "..."
}

// ClientInfo represents client data for admin dashboard
type ClientInfo struct {
	LicenseKey  string    `json:"license_key"`
	MemberID    string    `json:"member_id"`
	HardwareID  string    `json:"hardware_id"`
	ConnectedAt time.Time `json:"connected_at"`
}

// AdminNotifier is an interface for notifying admin dashboard of client events
// Uses generic interface to avoid circular imports with admin package
type AdminNotifier interface {
	NotifyClientConnectedGeneric(licenseKey, memberID, hardwareID string, connectedAt time.Time)
	NotifyClientDisconnected(licenseKey string)
}

// Hub manages all connected WebSocket clients
type Hub struct {
	// Registered clients
	Clients map[*Client]bool

	// Track active licenses to enforce 1 client per license
	activeLicenses map[string]*Client

	// Channel for broadcasting messages to all clients
	Broadcast chan []byte

	// Register channel for new clients
	Register chan *Client

	// Unregister channel for disconnecting clients
	Unregister chan *Client

	// Admin notifier for dashboard updates
	adminNotifier AdminNotifier

	mu sync.RWMutex
}

// NewHub creates a new Hub instance
func NewHub() *Hub {
	return &Hub{
		Clients:        make(map[*Client]bool),
		activeLicenses: make(map[string]*Client),
		Broadcast:      make(chan []byte, 256),
		Register:       make(chan *Client),
		Unregister:     make(chan *Client),
	}
}

// Run starts the hub's main loop
func (h *Hub) Run() {
	for {
		select {
		case client := <-h.Register:
			h.mu.Lock()

			// Check if license is already active
			if existingClient, exists := h.activeLicenses[client.LicenseKey]; exists {
				// Disconnect existing client (allow new connection to take over)
				log.Printf("⚠️  License already connected, disconnecting old session (Key: %s)",
					truncateLicenseKey(client.LicenseKey))

				// Close old client's send channel and connection
				close(existingClient.Send)
				existingClient.Conn.Close()
				delete(h.Clients, existingClient)
			}

			// Register new client
			h.Clients[client] = true
			h.activeLicenses[client.LicenseKey] = client
			notifier := h.adminNotifier
			h.mu.Unlock()

			log.Printf("✅ Client connected (License: %s, Total: %d)",
				truncateLicenseKey(client.LicenseKey), len(h.Clients))

			// Notify admin dashboard
			if notifier != nil {
				notifier.NotifyClientConnectedGeneric(
					client.LicenseKey,
					client.MemberID,
					client.HardwareID,
					client.ConnectedAt,
				)
			}

		case client := <-h.Unregister:
			h.mu.Lock()
			if _, ok := h.Clients[client]; ok {
				delete(h.Clients, client)
				delete(h.activeLicenses, client.LicenseKey)
				close(client.Send)
				notifier := h.adminNotifier

				log.Printf("❌ Client disconnected (License: %s, Total: %d)",
					truncateLicenseKey(client.LicenseKey), len(h.Clients))
				h.mu.Unlock()

				// Notify admin dashboard
				if notifier != nil {
					notifier.NotifyClientDisconnected(client.LicenseKey)
				}
			} else {
				h.mu.Unlock()
			}

		case message := <-h.Broadcast:
			h.mu.RLock()
			for client := range h.Clients {
				select {
				case client.Send <- message:
				default:
					// Client buffer full, close connection
					close(client.Send)
					delete(h.Clients, client)
					delete(h.activeLicenses, client.LicenseKey)
				}
			}
			h.mu.RUnlock()
		}
	}
}

// GetClientCount returns the number of connected clients
func (h *Hub) GetClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.Clients)
}

// BroadcastMessage sends a message to all connected clients
func (h *Hub) BroadcastMessage(message []byte) {
	h.Broadcast <- message
}

// SetAdminNotifier sets the admin dashboard notifier
func (h *Hub) SetAdminNotifier(notifier AdminNotifier) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.adminNotifier = notifier
}

// GetClientList returns a list of all connected clients for admin dashboard
func (h *Hub) GetClientList() []ClientInfo {
	h.mu.RLock()
	defer h.mu.RUnlock()

	clients := make([]ClientInfo, 0, len(h.Clients))
	for client := range h.Clients {
		clients = append(clients, ClientInfo{
			LicenseKey:  client.LicenseKey,
			MemberID:    client.MemberID,
			HardwareID:  client.HardwareID,
			ConnectedAt: client.ConnectedAt,
		})
	}
	return clients
}
