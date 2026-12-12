package auth

import (
	"bytes"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"time"

	"github.com/denisbrodbeck/machineid"
)

type WhopAuthManager struct {
	apiKey     string
	httpClient *http.Client
}

type LicenseStatus struct {
	Valid      bool      `json:"valid"`
	Status     string    `json:"status"`
	StatusCode int       `json:"status_code"`
	ExpiresAt  time.Time `json:"expires_at"`
	MemberID   string    `json:"member_id"`
	Message    string    `json:"message"`
}

func NewWhopAuthManager(apiKey string) *WhopAuthManager {
	return &WhopAuthManager{
		apiKey: apiKey,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// GetHardwareID generates a unique hardware ID for this PC
func GetHardwareID() (string, error) {
	// Get machine ID (based on CPU + BIOS)
	machineID, err := machineid.ID()
	if err != nil {
		return "", fmt.Errorf("failed to get machine ID: %w", err)
	}

	// Add platform info for additional uniqueness
	platform := runtime.GOOS + "-" + runtime.GOARCH

	// Create hash
	hash := md5.Sum([]byte(machineID + platform))
	return fmt.Sprintf("%x", hash), nil
}

// CheckLicense performs read-only validation without binding metadata
// Uses GET endpoint to retrieve current membership state without modifications
func (w *WhopAuthManager) CheckLicense(licenseKey string, hardwareID string) (*LicenseStatus, error) {
	url := fmt.Sprintf("https://api.whop.com/api/v2/memberships/%s", licenseKey)

	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", w.apiKey))

	resp, err := w.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	switch resp.StatusCode {
	case 200:
		var membership struct {
			ID       string                 `json:"id"`
			Status   string                 `json:"status"`
			Valid    bool                   `json:"valid"`
			Metadata map[string]interface{} `json:"metadata"`
		}

		if err := json.Unmarshal(body, &membership); err != nil {
			return nil, fmt.Errorf("failed to parse response: %w", err)
		}

		if !membership.Valid {
			return &LicenseStatus{
				Valid:      false,
				Status:     membership.Status,
				StatusCode: 403,
				Message:    fmt.Sprintf("License invalid: %s", membership.Status),
			}, nil
		}

		// Check if metadata exists
		responseHWID, ok := membership.Metadata["hardware_id"].(string)

		// Log metadata state for debugging
		if len(membership.Metadata) == 0 {
			fmt.Printf("[CheckLicense] Metadata is empty: %v\n", membership.Metadata)
		} else {
			fmt.Printf("[CheckLicense] Metadata: %v, hardware_id extracted: ok=%v, value=%q\n",
				membership.Metadata, ok, responseHWID)
		}

		if !ok || responseHWID == "" {
			// Empty metadata = reset or first time
			return &LicenseStatus{
				Valid:      false,
				Status:     "reset_required",
				StatusCode: 400,
				Message:    "License was reset. Please re-enter your license key.",
			}, nil
		}

		// Compare HWIDs
		if responseHWID != hardwareID {
			return &LicenseStatus{
				Valid:      false,
				Status:     "metadata_mismatch",
				StatusCode: 400,
				Message:    "License already activated on another PC. Reset from Whop account to move.",
			}, nil
		}

		// Success - license valid for this PC
		return &LicenseStatus{
			Valid:      true,
			Status:     membership.Status,
			StatusCode: 200,
			MemberID:   membership.ID,
			Message:    "License valid",
		}, nil

	case 403:
		return &LicenseStatus{
			Valid:      false,
			Status:     "expired",
			StatusCode: 403,
			Message:    "Subscription expired or cancelled",
		}, nil

	case 404:
		return &LicenseStatus{
			Valid:      false,
			Status:     "invalid",
			StatusCode: 404,
			Message:    "Invalid license key",
		}, nil

	default:
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}
}

// BindLicense validates and binds hardware ID to license (writes metadata)
// Uses POST endpoint to bind HWID when user activates a license
func (w *WhopAuthManager) BindLicense(licenseKey string, hardwareID string) (*LicenseStatus, error) {
	url := fmt.Sprintf("https://api.whop.com/api/v2/memberships/%s/validate_license", licenseKey)

	// Request body with metadata
	reqBody := map[string]interface{}{
		"metadata": map[string]string{
			"hardware_id": hardwareID,
		},
	}

	jsonData, _ := json.Marshal(reqBody)
	req, _ := http.NewRequest("POST", url, bytes.NewBuffer(jsonData))
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", w.apiKey))
	req.Header.Set("Content-Type", "application/json")

	resp, err := w.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	// Read response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	// Handle responses based on status code
	switch resp.StatusCode {
	case 201:
		// SUCCESS: Parse Membership response
		var membership struct {
			ID       string                 `json:"id"`
			Status   string                 `json:"status"`
			Valid    bool                   `json:"valid"`
			Metadata map[string]interface{} `json:"metadata"`
			// Add other fields as needed (expires_at, etc.)
		}

		if err := json.Unmarshal(body, &membership); err != nil {
			return nil, fmt.Errorf("failed to parse response: %w", err)
		}

		// Check if membership is actually valid
		if !membership.Valid {
			return &LicenseStatus{
				Valid:      false,
				Status:     membership.Status,
				StatusCode: 403,
				Message:    fmt.Sprintf("License invalid: %s", membership.Status),
			}, nil
		}

		// Extract hardware_id from response metadata
		responseHWID, ok := membership.Metadata["hardware_id"].(string)

		// Log what Whop returned after binding
		fmt.Printf("[BindLicense] Response metadata: %v, hardware_id: ok=%v, value=%q\n",
			membership.Metadata, ok, responseHWID)

		if !ok || responseHWID == "" {
			// Metadata missing or empty (shouldn't happen after Whop processes request)
			return &LicenseStatus{
				Valid:      false,
				Status:     "metadata_missing",
				StatusCode: 500,
				Message:    "Metadata missing from Whop response",
			}, nil
		}

		// Compare response HWID with our HWID
		if responseHWID != hardwareID {
			// MISMATCH: License bound to different PC
			fmt.Printf("[BindLicense] MISMATCH: sent=%q, received=%q\n", hardwareID, responseHWID)
			return &LicenseStatus{
				Valid:      false,
				Status:     "metadata_mismatch",
				StatusCode: 400,
				Message:    "License already activated on another PC. Reset from Whop account to move.",
			}, nil
		}

		// MATCH: License valid (covers both first bind and re-validation)
		fmt.Printf("[BindLicense] SUCCESS: License bound to hardware_id=%s\n", hardwareID)
		return &LicenseStatus{
			Valid:      true,
			Status:     membership.Status,
			StatusCode: 200,
			MemberID:   membership.ID,
			Message:    "License valid",
		}, nil

	case 400:
		// Bad request (malformed data)
		return &LicenseStatus{
			Valid:      false,
			Status:     "bad_request",
			StatusCode: 400,
			Message:    "Invalid request format",
		}, nil

	case 403:
		// Subscription expired/cancelled
		return &LicenseStatus{
			Valid:      false,
			Status:     "expired",
			StatusCode: 403,
			Message:    "Subscription expired or cancelled",
		}, nil

	case 404:
		// Invalid license key
		return &LicenseStatus{
			Valid:      false,
			Status:     "invalid",
			StatusCode: 404,
			Message:    "Invalid license key",
		}, nil

	default:
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}
}
