package login

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	GSPBaseURL           = "https://gsp.target.com"
	SessionValidationURL = GSPBaseURL + "/gsp/oauth_validations/v3/token_validations"
)

// SessionValidator handles token refresh and validation
type SessionValidator struct {
	client *http.Client
}

// NewSessionValidator creates a new session validator
func NewSessionValidator() *SessionValidator {
	client := &http.Client{Timeout: 30 * time.Second}
	return &SessionValidator{
		client: client,
	}
}

// ValidateSession checks if session is valid and if token needs refresh
func (s *SessionValidator) ValidateSession(ctx context.Context, cookies *AccountCookies) (*SessionValidation, error) {
	// Parse accessToken JWT to check expiration
	expiresAt, err := s.parseAccessTokenExpiry(cookies.AccessToken)
	if err != nil {
		return &SessionValidation{
			Valid:        false,
			NeedsRefresh: true,
			ErrorMessage: fmt.Sprintf("Failed to parse access token: %v", err),
		}, nil
	}

	now := time.Now()
	timeUntilExpiry := expiresAt.Sub(now)

	// If token expires in less than 30 minutes, need refresh
	// IMPORTANT: /token_validations only works with valid tokens, so we must
	// refresh BEFORE expiration, not after. 30 min buffer ensures this.
	needsRefresh := timeUntilExpiry < 30*time.Minute

	return &SessionValidation{
		Valid:        expiresAt.After(now),
		NeedsRefresh: needsRefresh,
		ExpiresAt:    expiresAt,
	}, nil
}

// RefreshAccessToken refreshes the access token using refresh token cookie
func (s *SessionValidator) RefreshAccessToken(ctx context.Context, cookies *AccountCookies) (*AccountCookies, error) {
	// Build cookie header with refreshToken
	cookieHeader := s.buildCookieHeader(cookies)

	// Create POST request with empty JSON body
	emptyBody := strings.NewReader("{}")
	req, err := http.NewRequestWithContext(ctx, "POST", SessionValidationURL, emptyBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create session validation request: %w", err)
	}

	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", cookieHeader)

	response, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("session validation request failed: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != 200 && response.StatusCode != 201 {
		return nil, fmt.Errorf("session validation failed: HTTP %d", response.StatusCode)
	}

	// Parse JSON response body (new endpoint returns JSON)
	var responseBody struct {
		AccessToken   string `json:"access_token"`
		AccessTokenID string `json:"access_token_id"`
		TransactionID string `json:"transaction_id"`
	}

	bodyBytes, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	// Try to parse JSON response
	var newAccessToken string
	if err := json.Unmarshal(bodyBytes, &responseBody); err == nil && responseBody.AccessToken != "" {
		// Got token from JSON body (preferred method)
		newAccessToken = responseBody.AccessToken
	} else {
		// Fallback: Try Set-Cookie headers
		newCookies := s.parseResponseCookies(response)
		if accessToken, ok := newCookies["accessToken"]; ok {
			newAccessToken = accessToken
		}
	}

	// Update cookies with new accessToken if we got one
	if newAccessToken != "" {
		updatedCookies := *cookies
		updatedCookies.AccessToken = newAccessToken

		// Update expiry time
		expiresAt, err := s.parseAccessTokenExpiry(newAccessToken)
		if err == nil {
			updatedCookies.ExpiresAt = expiresAt
		}

		// MONITORING: Log sut field to verify checkout status is preserved
		sutStatus := s.extractSutFromToken(newAccessToken)
		fmt.Printf("   🔍 [TOKEN REFRESH] sut=%s (status=%s)\n",
			sutStatus,
			map[string]string{"R": "Registered ✅", "G": "Guest ❌"}[sutStatus])

		return &updatedCookies, nil
	}

	// If no new accessToken in response, session validation didn't refresh
	// This might mean the refreshToken is still valid and no refresh was needed
	return cookies, nil
}

// extractSutFromToken extracts the sut (Session User Type) field from JWT
func (s *SessionValidator) extractSutFromToken(accessToken string) string {
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return "unknown"
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "unknown"
	}

	var claims map[string]interface{}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "unknown"
	}

	if sut, ok := claims["sut"].(string); ok {
		return sut
	}
	return "unknown"
}

// parseAccessTokenExpiry extracts expiration time from JWT access token
func (s *SessionValidator) parseAccessTokenExpiry(accessToken string) (time.Time, error) {
	// JWT format: header.payload.signature
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return time.Time{}, fmt.Errorf("invalid JWT format")
	}

	// Decode payload (second part)
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to decode JWT payload: %w", err)
	}

	// Parse JSON payload
	var claims map[string]interface{}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return time.Time{}, fmt.Errorf("failed to parse JWT claims: %w", err)
	}

	// Extract exp claim (Unix timestamp)
	exp, ok := claims["exp"].(float64)
	if !ok {
		return time.Time{}, fmt.Errorf("exp claim not found or invalid")
	}

	return time.Unix(int64(exp), 0), nil
}

// buildCookieHeader builds Cookie header from AccountCookies
func (s *SessionValidator) buildCookieHeader(cookies *AccountCookies) string {
	var parts []string

	if cookies.AccessToken != "" {
		parts = append(parts, fmt.Sprintf("accessToken=%s", cookies.AccessToken))
	}
	if cookies.RefreshToken != "" {
		parts = append(parts, fmt.Sprintf("refreshToken=%s", cookies.RefreshToken))
	}
	if cookies.IDToken != "" {
		parts = append(parts, fmt.Sprintf("idToken=%s", cookies.IDToken))
	}
	if cookies.VisitorID != "" {
		parts = append(parts, fmt.Sprintf("visitorId=%s", cookies.VisitorID))
	}

	return strings.Join(parts, "; ")
}

// parseResponseCookies extracts cookies from http.Response
func (s *SessionValidator) parseResponseCookies(response *http.Response) map[string]string {
	cookies := make(map[string]string)

	for _, cookie := range response.Cookies() {
		switch cookie.Name {
		case "accessToken", "refreshToken", "idToken", "visitorId":
			cookies[cookie.Name] = cookie.Value
		}
	}

	return cookies
}

// parseSetCookieHeaders extracts cookies from Set-Cookie headers
func (s *SessionValidator) parseSetCookieHeaders(headers map[string]string) map[string]string {
	cookies := make(map[string]string)

	// Check for Set-Cookie header
	setCookieHeader, ok := headers["Set-Cookie"]
	if !ok {
		setCookieHeader, ok = headers["set-cookie"]
	}

	if !ok {
		return cookies
	}

	// Handle single string (CycleTLS v1.0.26+ returns map[string]string)
	var setCookies []string
	// Split by newline if multiple Set-Cookie headers are concatenated
	if strings.Contains(setCookieHeader, "\n") {
		setCookies = strings.Split(setCookieHeader, "\n")
	} else {
		setCookies = []string{setCookieHeader}
	}

	// Parse each Set-Cookie header
	for _, cookie := range setCookies {
		s.parseSingleCookie(cookie, cookies)
	}

	return cookies
}

// parseSingleCookie parses a single Set-Cookie header value
func (s *SessionValidator) parseSingleCookie(cookieStr string, result map[string]string) {
	// Format: name=value; attributes...
	parts := strings.Split(cookieStr, ";")
	if len(parts) == 0 {
		return
	}

	// Extract name=value
	nameValue := strings.TrimSpace(parts[0])
	idx := strings.Index(nameValue, "=")
	if idx == -1 {
		return
	}

	name := nameValue[:idx]
	value := nameValue[idx+1:]

	// Store known authentication cookies
	switch name {
	case "accessToken", "refreshToken", "idToken", "visitorId":
		result[name] = value
	}
}

// Close closes the CycleTLS client
func (s *SessionValidator) Close() {
	// CycleTLS doesn't have explicit close, but we can clean up if needed
}
