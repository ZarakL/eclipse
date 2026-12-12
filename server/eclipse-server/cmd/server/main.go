package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"eclipse-server/internal/hub"
	"eclipse-server/internal/redis"
)

const ServerVersion = "2.0.0"

// VersionInfo holds the latest version information for client updates
type VersionInfo struct {
	LatestVersion      string `json:"latest_version"`
	DownloadURLWindows string `json:"download_url_windows"`
	DownloadURLMacOS   string `json:"download_url_macos"`
	SHA512Windows      string `json:"sha512_windows,omitempty"`
	SHA512MacOS        string `json:"sha512_macos,omitempty"`
	Required           bool   `json:"required"`
	Changelog          string `json:"changelog"`
}

// versionStore thread-safe storage for version info
type versionStore struct {
	mu   sync.RWMutex
	info *VersionInfo
}

func (vs *versionStore) Get() *VersionInfo {
	vs.mu.RLock()
	defer vs.mu.RUnlock()
	return vs.info
}

func (vs *versionStore) Set(info *VersionInfo) {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	vs.info = info
}

func main() {
	log.Println("🚀 Eclipse Stock Monitor Server v" + ServerVersion)
	log.Println("📡 This server broadcasts stock alerts and version updates")

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	redisAddr := os.Getenv("REDIS_ADDR")
	if redisAddr == "" {
		redisAddr = "localhost:6379"
	}
	redisPassword := os.Getenv("REDIS_PASSWORD")

	adminToken := os.Getenv("ADMIN_TOKEN")
	if adminToken == "" {
		log.Println("⚠️  ADMIN_TOKEN not set — /admin/* endpoints will reject all requests")
	}

	// Initialize version store with defaults
	vs := &versionStore{
		info: &VersionInfo{
			LatestVersion: os.Getenv("ECLIPSE_VERSION"),
			Changelog:     "Current release",
		},
	}

	// Initialize WebSocket hub
	h := hub.NewHub()
	go h.Run()
	log.Println("✅ WebSocket hub started")

	// Initialize Redis subscriber
	ctx, cancelRedis := context.WithCancel(context.Background())
	defer cancelRedis()

	redisSub := redis.NewSubscriber(redisAddr, redisPassword, h)
	go redisSub.Start(ctx)
	log.Printf("✅ Redis subscriber started (addr: %s)", redisAddr)

	// Setup HTTP routes
	mux := http.NewServeMux()

	// WebSocket endpoint - NO AUTHENTICATION REQUIRED
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		hub.ServeWS(h, w, r)
	})

	// Health check endpoint
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":  "ok",
			"version": ServerVersion,
			"clients": h.GetClientCount(),
			"purpose": "stock_alerts_and_updates",
		})
	})

	// GET /api/version — returns current version info for update polling
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		info := vs.Get()
		if info == nil || info.LatestVersion == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			json.NewEncoder(w).Encode(map[string]string{
				"latest_version": "0.0.0",
				"changelog":      "No version information available",
			})
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(info)
	})

	// POST /admin/broadcast-update — push update notification to all clients
	mux.HandleFunc("/admin/broadcast-update", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// Validate admin token
		if adminToken == "" {
			http.Error(w, "Admin token not configured", http.StatusServiceUnavailable)
			return
		}
		token := r.Header.Get("X-Admin-Token")
		if token != adminToken {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}

		// Parse request body
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20)) // 1MB limit
		if err != nil {
			http.Error(w, "Failed to read body", http.StatusBadRequest)
			return
		}
		defer r.Body.Close()

		var updateReq struct {
			Version            string `json:"version"`
			Required           bool   `json:"required"`
			Changelog          string `json:"changelog"`
			DownloadURLWindows string `json:"download_url_windows"`
			DownloadURLMacOS   string `json:"download_url_macos"`
			SHA512Windows      string `json:"sha512_windows"`
			SHA512MacOS        string `json:"sha512_macos"`
		}
		if err := json.Unmarshal(body, &updateReq); err != nil {
			http.Error(w, "Invalid JSON", http.StatusBadRequest)
			return
		}

		if updateReq.Version == "" {
			http.Error(w, "version is required", http.StatusBadRequest)
			return
		}

		// Update persisted version info (for /api/version polling fallback)
		vs.Set(&VersionInfo{
			LatestVersion:      updateReq.Version,
			DownloadURLWindows: updateReq.DownloadURLWindows,
			DownloadURLMacOS:   updateReq.DownloadURLMacOS,
			SHA512Windows:      updateReq.SHA512Windows,
			SHA512MacOS:        updateReq.SHA512MacOS,
			Required:           updateReq.Required,
			Changelog:          updateReq.Changelog,
		})

		// Broadcast update notification to all connected WebSocket clients
		notification := map[string]interface{}{
			"type":      "update_notification",
			"timestamp": time.Now().UTC().Format(time.RFC3339),
			"data": map[string]interface{}{
				"version":              updateReq.Version,
				"required":             updateReq.Required,
				"changelog":            updateReq.Changelog,
				"download_url_windows": updateReq.DownloadURLWindows,
				"download_url_macos":   updateReq.DownloadURLMacOS,
				"sha512_windows":       updateReq.SHA512Windows,
			},
		}

		notificationJSON, err := json.Marshal(notification)
		if err != nil {
			http.Error(w, "Failed to marshal notification", http.StatusInternalServerError)
			return
		}

		h.Broadcast <- notificationJSON

		clientCount := h.GetClientCount()
		log.Printf("📢 Update notification broadcast: v%s to %d clients", updateReq.Version, clientCount)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":         "broadcast_sent",
			"version":        updateReq.Version,
			"clients_online": clientCount,
		})
	})

	// CORS middleware
	handler := corsMiddleware(mux)

	// Create HTTP server with timeouts
	server := &http.Server{
		Addr:         ":" + port,
		Handler:      handler,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Start server in goroutine
	go func() {
		log.Printf("🚀 Server listening on :%s", port)
		log.Printf("   WebSocket:  ws://localhost:%s/ws", port)
		log.Printf("   Health:     http://localhost:%s/health", port)
		log.Printf("   Version:    http://localhost:%s/api/version", port)
		log.Printf("   Broadcast:  http://localhost:%s/admin/broadcast-update", port)

		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("❌ Server error: %v", err)
		}
	}()

	// Wait for interrupt signal for graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("🛑 Shutting down server...")

	// Cancel Redis context
	cancelRedis()

	// Graceful shutdown with 5 second timeout
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()

	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("❌ Server forced to shutdown: %v", err)
	}

	log.Println("✅ Server stopped gracefully")
}

// corsMiddleware adds CORS headers
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Admin-Token")

		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		next.ServeHTTP(w, r)
	})
}
