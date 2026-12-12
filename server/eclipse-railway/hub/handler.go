package hub

import (
	"log"
	"net/http"
	"time"

	"eclipse-railway/auth"

	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
}

// ServeWS handles WebSocket connections with token-based authentication
// Token is provided via query parameter: /ws?token=xxx
// The token was issued after Whop validation via POST /api/validate
func ServeWS(hub *Hub, tokenMgr *auth.TokenManager, w http.ResponseWriter, r *http.Request) {
	// Get token from query parameter
	token := r.URL.Query().Get("token")
	if token == "" {
		log.Printf("❌ Missing token in WebSocket connection")
		http.Error(w, "Missing token", http.StatusUnauthorized)
		return
	}

	// Verify token (no API call - just signature verification)
	payload, err := tokenMgr.VerifyToken(token)
	if err != nil {
		log.Printf("❌ Invalid token: %v", err)
		http.Error(w, "Invalid or expired token", http.StatusUnauthorized)
		return
	}

	log.Printf("✅ Token verified for license: %s..., Member: %s",
		truncateLicenseKey(payload.LicenseKey), payload.MemberID)

	// Upgrade connection to WebSocket
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("WebSocket upgrade error: %v", err)
		return
	}

	// Send connection success message
	conn.WriteJSON(map[string]interface{}{
		"type":      "connected",
		"timestamp": time.Now(),
		"data": map[string]interface{}{
			"message":   "Connected to Railway backend",
			"member_id": payload.MemberID,
		},
	})

	// Create client with info from token
	client := &Client{
		Hub:         hub,
		Conn:        conn,
		Send:        make(chan []byte, 256),
		LicenseKey:  payload.LicenseKey,
		MemberID:    payload.MemberID,
		HardwareID:  payload.HardwareID,
		ConnectedAt: time.Now(),
	}

	// Register with hub
	hub.Register <- client

	// Start client pumps
	go client.WritePump()
	go client.ReadPump()
}
