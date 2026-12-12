package handlers

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"

	"eclipse-railway/hub"
)

// BroadcastRequest is the request body for POST /admin/broadcast-update
type BroadcastRequest struct {
	Version            string `json:"version"`
	Required           bool   `json:"required"`
	Changelog          string `json:"changelog"`
	DownloadURLWindows string `json:"download_url_windows,omitempty"`
	DownloadURLMacOS   string `json:"download_url_macos,omitempty"`
	SHA512Windows      string `json:"sha512_windows,omitempty"`
	SHA512MacOS        string `json:"sha512_macos,omitempty"`
}

// BroadcastHandler handles admin broadcast requests
type BroadcastHandler struct {
	hub          *hub.Hub
	adminToken   string
	OnBroadcast  func(req *BroadcastRequest) // Called after successful broadcast to persist data
}

// NewBroadcastHandler creates a new broadcast handler
func NewBroadcastHandler(h *hub.Hub) *BroadcastHandler {
	return &BroadcastHandler{
		hub:        h,
		adminToken: os.Getenv("ADMIN_TOKEN"),
	}
}

// Handle processes the broadcast request
func (h *BroadcastHandler) Handle(w http.ResponseWriter, r *http.Request) {
	// Only allow POST
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Verify admin token
	token := r.Header.Get("X-Admin-Token")
	if token == "" || token != h.adminToken {
		log.Printf("❌ Unauthorized broadcast attempt")
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
		return
	}

	// Parse request body
	var req BroadcastRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "invalid request body"})
		return
	}

	// Validate required fields
	if req.Version == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "version is required"})
		return
	}

	// Create update notification message
	updateMsg := map[string]interface{}{
		"type":      "update_notification",
		"timestamp": time.Now(),
		"data": map[string]interface{}{
			"version":              req.Version,
			"required":             req.Required,
			"changelog":            req.Changelog,
			"download_url_windows": req.DownloadURLWindows,
			"download_url_macos":   req.DownloadURLMacOS,
			"sha512_windows":       req.SHA512Windows,
			"sha512_macos":         req.SHA512MacOS,
		},
	}

	msgJSON, err := json.Marshal(updateMsg)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": "failed to create message"})
		return
	}

	// Get client count before broadcast
	clientCount := h.hub.GetClientCount()

	// Broadcast to all connected clients
	h.hub.BroadcastMessage(msgJSON)

	log.Printf("📢 Update broadcast: v%s to %d clients (required: %v)",
		req.Version, clientCount, req.Required)

	// Notify main to persist the broadcast data for /api/version polling
	if h.OnBroadcast != nil {
		h.OnBroadcast(&req)
	}

	// Send success response
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":   "broadcasted",
		"version":  req.Version,
		"clients":  clientCount,
		"required": req.Required,
	})
}
