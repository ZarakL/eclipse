package login

import "time"

// AccountCookies represents all authentication cookies for a Target account
type AccountCookies struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	IDToken      string    `json:"id_token"`
	VisitorID    string    `json:"visitor_id"`
	ExpiresAt    time.Time `json:"expires_at"` // When accessToken expires
	CreatedAt    time.Time `json:"created_at"` // When login was performed
}

// DeviceInfo represents consistent device fingerprint for an account
type DeviceInfo struct {
	UserAgent          string            `json:"user_agent"`
	Canvas             string            `json:"canvas"`
	ColorDepth         string            `json:"color_depth"`
	DeviceMemory       string            `json:"device_memory"`
	HardwareConcurrency string           `json:"hardware_concurrency"`
	Resolution         string            `json:"resolution"`
	TimezoneOffset     string            `json:"timezone_offset"`
	JSFonts            []string          `json:"js_fonts"`
	Platform           string            `json:"platform"`
	Language           string            `json:"language"`
	CustomFields       map[string]string `json:"custom_fields"` // For any additional fields
}

// ShapeHeaders represents the Shape Security headers needed for login
type ShapeHeaders struct {
	ApplicationMouseToolKey string            `json:"x-application-mouse-tool-key"`
	GyjwzA                  string            `json:"x-gyjwza5z-a"`
	GyjwzA0                 string            `json:"x-gyjwza5z-a0"` // Additional variant required by Target
	GyjwzB                  string            `json:"x-gyjwza5z-b"`
	GyjwzC                  string            `json:"x-gyjwza5z-c"`
	GyjwzD                  string            `json:"x-gyjwza5z-d"`
	GyjwzF                  string            `json:"x-gyjwza5z-f"`
	GyjwzZ                  string            `json:"x-gyjwza5z-z"`
	ExtraHeaders            map[string]string `json:"extra_headers"` // For a1, a2, a3, etc. split variants
	HarvestedAt             time.Time         `json:"harvested_at"`
}

// LoginRequest represents credentials for login
type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// LoginResponse represents the result of a login attempt
type LoginResponse struct {
	Success      bool           `json:"success"`
	Cookies      AccountCookies `json:"cookies,omitempty"`
	DeviceInfo   DeviceInfo     `json:"device_info,omitempty"`
	ErrorMessage string         `json:"error_message,omitempty"`
}

// SessionValidation represents session check result
type SessionValidation struct {
	Valid        bool      `json:"valid"`
	NeedsRefresh bool      `json:"needs_refresh"`
	ExpiresAt    time.Time `json:"expires_at"`
	ErrorMessage string    `json:"error_message,omitempty"`
}
