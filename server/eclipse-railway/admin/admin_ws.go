package admin

import (
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	writeWait  = 10 * time.Second
	pongWait   = 60 * time.Second
	pingPeriod = 54 * time.Second
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin: func(r *http.Request) bool {
		return true // Allow all origins for admin dashboard
	},
}

// AdminWSMessage represents a message sent to admin WebSocket clients
type AdminWSMessage struct {
	Type string      `json:"type"`
	Data interface{} `json:"data"`
}

// ClientInfo represents a connected client for admin display
type ClientInfo struct {
	LicenseKey  string    `json:"license_key"`
	MemberID    string    `json:"member_id"`
	HardwareID  string    `json:"hardware_id"`
	ConnectedAt time.Time `json:"connected_at"`
}

// AdminWSHub manages admin WebSocket connections
type AdminWSHub struct {
	clients    map[*websocket.Conn]bool
	broadcast  chan []byte
	register   chan *websocket.Conn
	unregister chan *websocket.Conn
	mu         sync.RWMutex
}

// NewAdminWSHub creates a new admin WebSocket hub
func NewAdminWSHub() *AdminWSHub {
	return &AdminWSHub{
		clients:    make(map[*websocket.Conn]bool),
		broadcast:  make(chan []byte, 256),
		register:   make(chan *websocket.Conn),
		unregister: make(chan *websocket.Conn),
	}
}

// Run starts the admin hub's main loop
func (h *AdminWSHub) Run() {
	for {
		select {
		case conn := <-h.register:
			h.mu.Lock()
			h.clients[conn] = true
			h.mu.Unlock()
			log.Printf("[AdminWS] Admin connected (Total: %d)", len(h.clients))

		case conn := <-h.unregister:
			h.mu.Lock()
			if _, ok := h.clients[conn]; ok {
				delete(h.clients, conn)
				conn.Close()
			}
			h.mu.Unlock()
			log.Printf("[AdminWS] Admin disconnected (Total: %d)", len(h.clients))

		case message := <-h.broadcast:
			h.mu.RLock()
			for conn := range h.clients {
				conn.SetWriteDeadline(time.Now().Add(writeWait))
				if err := conn.WriteMessage(websocket.TextMessage, message); err != nil {
					conn.Close()
					delete(h.clients, conn)
				}
			}
			h.mu.RUnlock()
		}
	}
}

// BroadcastMessage sends a message to all admin WebSocket clients
func (h *AdminWSHub) BroadcastMessage(msgType string, data interface{}) {
	msg := AdminWSMessage{
		Type: msgType,
		Data: data,
	}
	jsonData, err := json.Marshal(msg)
	if err != nil {
		log.Printf("[AdminWS] Failed to marshal message: %v", err)
		return
	}

	select {
	case h.broadcast <- jsonData:
	default:
		log.Printf("[AdminWS] Broadcast channel full, dropping message")
	}
}

// NotifyClientConnectedGeneric notifies admin when a client connects
// Uses generic parameters to avoid circular imports with hub package
func (h *AdminWSHub) NotifyClientConnectedGeneric(licenseKey, memberID, hardwareID string, connectedAt time.Time) {
	h.BroadcastMessage("client_connected", ClientInfo{
		LicenseKey:  licenseKey,
		MemberID:    memberID,
		HardwareID:  hardwareID,
		ConnectedAt: connectedAt,
	})
}

// NotifyClientDisconnected notifies admin when a client disconnects
func (h *AdminWSHub) NotifyClientDisconnected(licenseKey string) {
	h.BroadcastMessage("client_disconnected", map[string]string{
		"license_key": licenseKey,
	})
}

// ServeAdminWS handles WebSocket upgrade for admin connections
func (h *AdminWSHub) ServeAdminWS(w http.ResponseWriter, r *http.Request, adminToken string) {
	// Validate admin token
	token := r.URL.Query().Get("token")
	if token == "" || token != adminToken {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[AdminWS] Upgrade failed: %v", err)
		return
	}

	h.register <- conn

	// Handle connection lifecycle
	go h.readPump(conn)
	go h.writePump(conn)
}

// readPump pumps messages from the WebSocket connection
func (h *AdminWSHub) readPump(conn *websocket.Conn) {
	defer func() {
		h.unregister <- conn
	}()

	conn.SetReadLimit(512)
	conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})

	for {
		_, _, err := conn.ReadMessage()
		if err != nil {
			break
		}
		// Admin WS is mostly one-way (server -> admin), but we can add commands here later
	}
}

// writePump sends pings to keep the connection alive
func (h *AdminWSHub) writePump(conn *websocket.Conn) {
	ticker := time.NewTicker(pingPeriod)
	defer ticker.Stop()

	for {
		<-ticker.C
		conn.SetWriteDeadline(time.Now().Add(writeWait))
		if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
			return
		}
	}
}

// HasClients returns true if there are connected admin clients
func (h *AdminWSHub) HasClients() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients) > 0
}
