package hub

import (
	"log"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	CheckOrigin:     func(r *http.Request) bool { return true },
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
}

// ServeWS handles WebSocket connections - NO AUTHENTICATION
// This server only broadcasts stock alerts, authentication is handled by Railway
func ServeWS(hub *Hub, w http.ResponseWriter, r *http.Request) {
	// Upgrade connection to WebSocket
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("WebSocket upgrade error: %v", err)
		return
	}

	// Send welcome message
	conn.WriteJSON(map[string]interface{}{
		"type":      "connected",
		"timestamp": time.Now(),
		"data": map[string]interface{}{
			"message": "Connected to Eclipse Stock Monitor",
			"purpose": "stock_alerts_only",
		},
	})

	// Create client (no license info needed for stock alerts)
	client := &Client{
		Hub:  hub,
		Conn: conn,
		Send: make(chan []byte, 256),
	}

	// Register with hub
	hub.Register <- client

	log.Printf("✅ Client connected (Total: %d)", hub.GetClientCount()+1)

	// Start client pumps
	go client.WritePump()
	go client.ReadPump()
}
