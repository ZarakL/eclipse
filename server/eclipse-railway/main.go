package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"eclipse-railway/admin"
	"eclipse-railway/auth"
	"eclipse-railway/handlers"
	"eclipse-railway/hub"

	"github.com/rs/cors"
)

var (
	latestUpdate   *handlers.BroadcastRequest
	latestUpdateMu sync.RWMutex
)

const ServerVersion = "1.1.0"

func main() {
	// Load environment variables
	whopAPIKey := os.Getenv("WHOP_API_KEY")
	if whopAPIKey == "" {
		log.Fatal("WHOP_API_KEY environment variable is required")
	}

	tokenSecret := os.Getenv("TOKEN_SECRET")
	if tokenSecret == "" {
		log.Fatal("TOKEN_SECRET environment variable is required")
	}

	adminToken := os.Getenv("ADMIN_TOKEN")
	if adminToken == "" {
		log.Println("⚠️  ADMIN_TOKEN not set - broadcast endpoint will be disabled")
	}

	gatsbieAPIKey := os.Getenv("GATSBIE_API_KEY")

	githubToken := os.Getenv("GITHUB_TOKEN")
	if githubToken == "" {
		log.Println("WARNING: GITHUB_TOKEN not set - download proxy will not work")
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// Initialize auth managers
	whopMgr := auth.NewWhopAuthManager(whopAPIKey)
	tokenMgr := auth.NewTokenManager(tokenSecret)

	// Initialize feature flag manager
	featureFlags := admin.NewFeatureFlagManager()

	// Initialize admin WebSocket hub
	adminWSHub := admin.NewAdminWSHub()
	go adminWSHub.Run()

	// Initialize WebSocket hub
	wsHub := hub.NewHub()
	wsHub.SetAdminNotifier(adminWSHub) // Connect admin notifications
	go wsHub.Run()
	log.Println("✅ WebSocket hub started")

	// Create feature toggle handler (broadcasts to clients via wsHub)
	featureToggleHandler := &FeatureToggleHandler{hub: wsHub}

	// Initialize handlers
	validateHandler := handlers.NewValidateHandler(whopMgr, tokenMgr, gatsbieAPIKey, featureFlags)
	broadcastHandler := handlers.NewBroadcastHandler(wsHub)
	broadcastHandler.OnBroadcast = func(req *handlers.BroadcastRequest) {
		latestUpdateMu.Lock()
		latestUpdate = req
		latestUpdateMu.Unlock()
		log.Printf("📌 Persisted update info: v%s for /api/version polling", req.Version)
	}

	// Initialize admin dashboard handler (if admin token is set)
	var dashboardHandler *admin.DashboardHandler
	if adminToken != "" {
		clientListAdapter := &HubClientListAdapter{hub: wsHub}
		dashboardHandler = admin.NewDashboardHandler(
			adminToken,
			featureFlags,
			clientListAdapter,
			featureToggleHandler,
			adminWSHub,
		)

		// Wire config updates to persist on the validate handler
		dashboardHandler.SetConfigUpdater(func(key string, value interface{}) {
			if key == "shape_api_cookie_limit" {
				if limit, ok := value.(float64); ok {
					validateHandler.ShapeAPICookieLimit = int(limit)
					log.Printf("[Config] Shape API cookie limit set to %d", int(limit))
				}
			}
		})
	}

	// Setup routes
	mux := http.NewServeMux()

	// Health check endpoint
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":   "healthy",
			"version":  ServerVersion,
			"time":     time.Now().UTC().Format(time.RFC3339),
			"clients":  wsHub.GetClientCount(),
		})
	})

	// Version endpoint - returns latest broadcast update info for polling clients
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		latestUpdateMu.RLock()
		update := latestUpdate
		latestUpdateMu.RUnlock()

		resp := map[string]interface{}{
			"server_version": ServerVersion,
			"api_version":    "v1",
		}

		if update != nil {
			resp["latest_version"] = update.Version
			resp["download_url_windows"] = update.DownloadURLWindows
			resp["download_url_macos"] = update.DownloadURLMacOS
			resp["sha512_windows"] = update.SHA512Windows
			resp["sha512_macos"] = update.SHA512MacOS
			resp["required"] = update.Required
			resp["changelog"] = update.Changelog
		}

		json.NewEncoder(w).Encode(resp)
	})

	// License validation endpoint (HTTP POST)
	mux.HandleFunc("/api/validate", validateHandler.Handle)

	// WebSocket endpoint for client connections
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		hub.ServeWS(wsHub, tokenMgr, w, r)
	})

	// Download proxy for private GitHub release assets
	downloadHandler := handlers.NewDownloadHandler(githubToken, "ZarakL", "target-bot")
	mux.HandleFunc("/api/releases/download", downloadHandler.Handle)

	// Admin broadcast endpoint (called by GitHub Actions)
	mux.HandleFunc("/admin/broadcast-update", broadcastHandler.Handle)

	// Admin dashboard endpoints (if admin token is set)
	if dashboardHandler != nil {
		mux.HandleFunc("/admin", dashboardHandler.ServeDashboard)
		mux.HandleFunc("/admin/ws", dashboardHandler.ServeAdminWS)
		mux.HandleFunc("/admin/api/clients", dashboardHandler.ServeClients)
		mux.HandleFunc("/admin/api/feature", dashboardHandler.ServeFeatureToggle)
		mux.HandleFunc("/admin/api/config", dashboardHandler.ServeConfigUpdate)
		log.Println("✅ Admin dashboard enabled")
	}

	// Setup CORS
	corsHandler := cors.New(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST", "OPTIONS"},
		AllowedHeaders:   []string{"Content-Type", "Authorization", "X-Admin-Token"},
		AllowCredentials: true,
		MaxAge:           300,
	})

	// Create server
	server := &http.Server{
		Addr:         ":" + port,
		Handler:      corsHandler.Handler(mux),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	fmt.Printf("Eclipse Railway API Server v%s\n", ServerVersion)
	fmt.Printf("Starting server on port %s...\n", port)
	fmt.Printf("  POST /api/validate     - License validation\n")
	fmt.Printf("  WSS  /ws               - WebSocket connections\n")
	fmt.Printf("  POST /admin/broadcast-update - Update broadcasts\n")
	fmt.Printf("  GET  /api/releases/download - Download proxy\n")
	fmt.Printf("  GET  /health           - Health check\n")
	if dashboardHandler != nil {
		fmt.Printf("  GET  /admin            - Admin dashboard\n")
		fmt.Printf("  WSS  /admin/ws         - Admin WebSocket\n")
		fmt.Printf("  GET  /admin/api/clients- Client list\n")
		fmt.Printf("  POST /admin/api/feature- Toggle feature\n")
	}

	if err := server.ListenAndServe(); err != nil {
		log.Fatalf("Server failed to start: %v", err)
	}
}

// FeatureToggleHandler broadcasts feature updates to all connected clients
type FeatureToggleHandler struct {
	hub *hub.Hub
}

// BroadcastFeatureUpdate sends a feature_update message to all connected clients
func (h *FeatureToggleHandler) BroadcastFeatureUpdate(feature string, enabled bool) {
	msg := map[string]interface{}{
		"type":      "feature_update",
		"timestamp": time.Now(),
		"data": map[string]interface{}{
			"feature": feature,
			"enabled": enabled,
		},
	}
	jsonData, _ := json.Marshal(msg)
	h.hub.BroadcastMessage(jsonData)
	log.Printf("📢 Broadcast feature update: %s = %v", feature, enabled)
}

// BroadcastConfigUpdate sends a config_update message to all connected clients
func (h *FeatureToggleHandler) BroadcastConfigUpdate(key string, value interface{}) {
	msg := map[string]interface{}{
		"type":      "config_update",
		"timestamp": time.Now(),
		"data": map[string]interface{}{
			key: value,
		},
	}
	jsonData, _ := json.Marshal(msg)
	h.hub.BroadcastMessage(jsonData)
	log.Printf("📢 Broadcast config update: %s = %v", key, value)
}

// HubClientListAdapter adapts hub.Hub to admin.ClientListProvider interface
type HubClientListAdapter struct {
	hub *hub.Hub
}

// GetClientList returns the list of connected clients
func (a *HubClientListAdapter) GetClientList() []admin.ClientInfo {
	hubClients := a.hub.GetClientList()
	clients := make([]admin.ClientInfo, len(hubClients))
	for i, c := range hubClients {
		clients[i] = admin.ClientInfo{
			LicenseKey:  c.LicenseKey,
			MemberID:    c.MemberID,
			HardwareID:  c.HardwareID,
			ConnectedAt: c.ConnectedAt,
		}
	}
	return clients
}

// GetClientCount returns the number of connected clients
func (a *HubClientListAdapter) GetClientCount() int {
	return a.hub.GetClientCount()
}
