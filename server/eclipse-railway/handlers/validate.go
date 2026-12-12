package handlers

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"

	"eclipse-railway/admin"
	"eclipse-railway/auth"
)

// ValidateRequest is the request body for POST /api/validate
type ValidateRequest struct {
	LicenseKey string `json:"license_key"`
	HardwareID string `json:"hardware_id"`
	IsSavedKey bool   `json:"is_saved_key"`
}

// ValidateResponse is the response for POST /api/validate
type ValidateResponse struct {
	Valid         bool                   `json:"valid"`
	Status        string                 `json:"status"`
	StatusCode    int                    `json:"status_code"`
	MemberID      string                 `json:"member_id,omitempty"`
	Message       string                 `json:"message"`
	Token         string                 `json:"token,omitempty"`
	TokenExpiry   int64                  `json:"token_expires_at,omitempty"`
	Modules       map[string]bool        `json:"modules,omitempty"`
	APIConfig     map[string]interface{} `json:"api_config,omitempty"`
}

// ValidateHandler handles license validation requests
type ValidateHandler struct {
	whopMgr              *auth.WhopAuthManager
	tokenMgr             *auth.TokenManager
	gatsbieAPIKey        string
	featureFlags         *admin.FeatureFlagManager
	ShapeAPICookieLimit  int // Server-controlled pool limit for API cookies
}

// NewValidateHandler creates a new validate handler
func NewValidateHandler(whopMgr *auth.WhopAuthManager, tokenMgr *auth.TokenManager, gatsbieAPIKey string, featureFlags *admin.FeatureFlagManager) *ValidateHandler {
	return &ValidateHandler{
		whopMgr:              whopMgr,
		tokenMgr:             tokenMgr,
		gatsbieAPIKey:        gatsbieAPIKey,
		featureFlags:         featureFlags,
		ShapeAPICookieLimit:  50, // default, can be updated by admin dashboard
	}
}

// Handle processes the validation request
func (h *ValidateHandler) Handle(w http.ResponseWriter, r *http.Request) {
	// Only allow POST
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Parse request body
	var req ValidateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.sendError(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	// Validate required fields
	if req.LicenseKey == "" {
		h.sendError(w, "license_key is required", http.StatusBadRequest)
		return
	}
	if req.HardwareID == "" {
		h.sendError(w, "hardware_id is required", http.StatusBadRequest)
		return
	}

	// Log the validation attempt
	log.Printf("[Validate] License: %s..., HWID: %s..., is_saved_key: %v",
		truncate(req.LicenseKey, 12), truncate(req.HardwareID, 8), req.IsSavedKey)

	// Step 1: Check license (read-only)
	checkStatus, err := h.whopMgr.CheckLicense(req.LicenseKey, req.HardwareID)
	if err != nil {
		log.Printf("[Validate] CheckLicense error: %v", err)
		h.sendError(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	// Log the check result
	log.Printf("[Validate] CheckLicense result: status=%s, code=%d, valid=%v",
		checkStatus.Status, checkStatus.StatusCode, checkStatus.Valid)

	// Step 2: Handle reset detection
	if checkStatus.StatusCode == 400 && checkStatus.Status == "reset_required" {
		if req.IsSavedKey {
			// Saved key + empty metadata = RESET DETECTED
			log.Printf("[Validate] License reset detected (saved key with empty metadata)")
			h.sendResponse(w, ValidateResponse{
				Valid:      false,
				Status:     "reset_required",
				StatusCode: 400,
				Message:    "License was reset. Please re-enter your license key.",
			})
			return
		}

		// User just entered key + empty metadata = FIRST ACTIVATION
		log.Printf("[Validate] First activation - binding license to hardware")
		bindStatus, err := h.whopMgr.BindLicense(req.LicenseKey, req.HardwareID)
		if err != nil {
			log.Printf("[Validate] BindLicense error: %v", err)
			h.sendError(w, "Failed to bind license", http.StatusInternalServerError)
			return
		}
		checkStatus = bindStatus // Use bind result
	}

	// Step 3: Handle all failure cases
	if !checkStatus.Valid {
		log.Printf("[Validate] License validation failed: %s", checkStatus.Message)
		h.sendResponse(w, ValidateResponse{
			Valid:      false,
			Status:     checkStatus.Status,
			StatusCode: checkStatus.StatusCode,
			Message:    checkStatus.Message,
		})
		return
	}

	// Step 4: Success - generate token
	token, expiry, err := h.tokenMgr.GenerateToken(req.LicenseKey, checkStatus.MemberID, req.HardwareID)
	if err != nil {
		log.Printf("[Validate] Token generation error: %v", err)
		h.sendError(w, "Failed to generate token", http.StatusInternalServerError)
		return
	}

	log.Printf("[Validate] License validated successfully: %s", checkStatus.MemberID)

	// Get module permissions from feature flags (or use defaults if not set)
	modules := map[string]bool{
		"monitor":       true,
		"api_harvester": true,
	}
	if h.featureFlags != nil {
		modules = h.featureFlags.GetAllFlags()
	}

	// Build response
	response := ValidateResponse{
		Valid:       true,
		Status:      checkStatus.Status,
		StatusCode:  200,
		MemberID:    checkStatus.MemberID,
		Message:     "License valid",
		Token:       token,
		TokenExpiry: expiry,
		Modules:     modules,
	}

	// Add API config if available
	if h.gatsbieAPIKey != "" {
		cookieLimit := h.ShapeAPICookieLimit
		if cookieLimit <= 0 {
			cookieLimit = 50 // default
		}
		response.APIConfig = map[string]interface{}{
			"gatsbie_api_key":        h.gatsbieAPIKey,
			"gatsbie_enabled":        true,
			"shape_api_cookie_limit": cookieLimit,
		}
	}

	h.sendResponse(w, response)
}

// sendResponse sends a JSON response
func (h *ValidateHandler) sendResponse(w http.ResponseWriter, resp ValidateResponse) {
	w.Header().Set("Content-Type", "application/json")

	// Set appropriate HTTP status code based on response
	if !resp.Valid {
		switch resp.StatusCode {
		case 400:
			w.WriteHeader(http.StatusBadRequest)
		case 403:
			w.WriteHeader(http.StatusForbidden)
		case 404:
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}

	json.NewEncoder(w).Encode(resp)
}

// sendError sends an error response
func (h *ValidateHandler) sendError(w http.ResponseWriter, message string, statusCode int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	json.NewEncoder(w).Encode(ValidateResponse{
		Valid:      false,
		Status:     "error",
		StatusCode: statusCode,
		Message:    message,
	})
}

// truncate safely truncates a string for logging
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return fmt.Sprintf("%s...", s[:maxLen])
}
