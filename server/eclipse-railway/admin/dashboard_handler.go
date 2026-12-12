package admin

import (
	"embed"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
)

//go:embed templates/*.html
var templateFS embed.FS

// ClientListProvider is an interface for getting connected clients
type ClientListProvider interface {
	GetClientList() []ClientInfo
	GetClientCount() int
}

// FeatureToggleHandler is an interface for broadcasting feature and config changes
type FeatureToggleHandler interface {
	BroadcastFeatureUpdate(feature string, enabled bool)
	BroadcastConfigUpdate(key string, value interface{})
}

// ConfigUpdater is called when a config value changes via admin dashboard
type ConfigUpdater func(key string, value interface{})

// DashboardHandler handles admin dashboard requests
type DashboardHandler struct {
	adminToken     string
	featureFlags   *FeatureFlagManager
	clientProvider ClientListProvider
	toggleHandler  FeatureToggleHandler
	adminWSHub     *AdminWSHub
	onConfigUpdate ConfigUpdater // called to persist config changes
}

// NewDashboardHandler creates a new dashboard handler
func NewDashboardHandler(
	adminToken string,
	featureFlags *FeatureFlagManager,
	clientProvider ClientListProvider,
	toggleHandler FeatureToggleHandler,
	adminWSHub *AdminWSHub,
) *DashboardHandler {
	return &DashboardHandler{
		adminToken:     adminToken,
		featureFlags:   featureFlags,
		clientProvider: clientProvider,
		toggleHandler:  toggleHandler,
		adminWSHub:     adminWSHub,
	}
}

// SetConfigUpdater sets the callback for config changes
func (h *DashboardHandler) SetConfigUpdater(fn ConfigUpdater) {
	h.onConfigUpdate = fn
}

// validateToken checks if the request has a valid admin token
func (h *DashboardHandler) validateToken(r *http.Request) bool {
	// Check URL query param first (for dashboard access)
	token := r.URL.Query().Get("token")
	if token == h.adminToken {
		return true
	}

	// Check header (for API calls)
	token = r.Header.Get("X-Admin-Token")
	return token == h.adminToken
}

// ServeDashboard serves the admin dashboard HTML
func (h *DashboardHandler) ServeDashboard(w http.ResponseWriter, r *http.Request) {
	if !h.validateToken(r) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	tmpl, err := template.ParseFS(templateFS, "templates/dashboard.html")
	if err != nil {
		log.Printf("[Admin] Failed to parse template: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	data := map[string]interface{}{
		"Token": h.adminToken,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.Execute(w, data); err != nil {
		log.Printf("[Admin] Failed to execute template: %v", err)
	}
}

// ServeClients returns the list of connected clients
func (h *DashboardHandler) ServeClients(w http.ResponseWriter, r *http.Request) {
	if !h.validateToken(r) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	clients := h.clientProvider.GetClientList()
	flags := h.featureFlags.GetAllFlags()

	response := map[string]interface{}{
		"clients":  clients,
		"features": flags,
		"count":    len(clients),
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// FeatureToggleRequest is the request body for toggling a feature
type FeatureToggleRequest struct {
	Feature string `json:"feature"`
	Enabled bool   `json:"enabled"`
}

// ServeFeatureToggle handles feature toggle requests
func (h *DashboardHandler) ServeFeatureToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if !h.validateToken(r) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	var req FeatureToggleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	// Validate feature name
	validFeatures := map[string]bool{
		"monitor":       true,
		"api_harvester": true,
	}
	if !validFeatures[req.Feature] {
		http.Error(w, "Invalid feature name", http.StatusBadRequest)
		return
	}

	// Update feature flag
	h.featureFlags.SetEnabled(req.Feature, req.Enabled)

	// Broadcast to all connected clients
	if h.toggleHandler != nil {
		h.toggleHandler.BroadcastFeatureUpdate(req.Feature, req.Enabled)
	}

	// Notify admin WebSocket clients
	if h.adminWSHub != nil {
		h.adminWSHub.BroadcastMessage("feature_toggled", map[string]interface{}{
			"feature": req.Feature,
			"enabled": req.Enabled,
		})
	}

	log.Printf("[Admin] Feature '%s' toggled to: %v", req.Feature, req.Enabled)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"feature": req.Feature,
		"enabled": req.Enabled,
	})
}

// ConfigUpdateRequest is the request body for config value updates
type ConfigUpdateRequest struct {
	Key   string      `json:"key"`
	Value interface{} `json:"value"`
}

// ServeConfigUpdate handles config value updates from admin dashboard
func (h *DashboardHandler) ServeConfigUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if !h.validateToken(r) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	var req ConfigUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	// Validate config key
	validKeys := map[string]bool{
		"shape_api_cookie_limit": true,
	}
	if !validKeys[req.Key] {
		http.Error(w, "Invalid config key", http.StatusBadRequest)
		return
	}

	// Apply config update locally
	if h.onConfigUpdate != nil {
		h.onConfigUpdate(req.Key, req.Value)
	}

	// Broadcast to all connected clients
	if h.toggleHandler != nil {
		h.toggleHandler.BroadcastConfigUpdate(req.Key, req.Value)
	}

	// Notify admin WebSocket clients
	if h.adminWSHub != nil {
		h.adminWSHub.BroadcastMessage("config_updated", map[string]interface{}{
			"key":   req.Key,
			"value": req.Value,
		})
	}

	log.Printf("[Admin] Config '%s' updated to: %v", req.Key, req.Value)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"key":     req.Key,
		"value":   req.Value,
	})
}

// ServeAdminWS handles admin WebSocket connections
func (h *DashboardHandler) ServeAdminWS(w http.ResponseWriter, r *http.Request) {
	h.adminWSHub.ServeAdminWS(w, r, h.adminToken)
}
