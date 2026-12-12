package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"

	"eclipse-gui/internal/models"
)

// AuthManager handles Target authentication
type AuthManager struct {
	client      *Client
	sessionInfo *models.SessionInfo
	logger      *zap.Logger
}

// NewAuthManager creates a new authentication manager
func NewAuthManager(client *Client, logger *zap.Logger) *AuthManager {
	return &AuthManager{
		client: client,
		sessionInfo: &models.SessionInfo{
			IsLoggedIn: false,
		},
		logger: logger,
	}
}

// LoginWithCredentials authenticates with Target using email and password
func (a *AuthManager) LoginWithCredentials(ctx context.Context, email, password string) error {
	a.logger.Info("Attempting to login to Target account", zap.String("email", email))

	// Step 1: Get login page to extract necessary tokens/cookies
	loginPageURL := fmt.Sprintf("%s/account/login", a.client.config.BaseURL)
	
	headers := map[string]string{
		"Referer": a.client.config.BaseURL,
	}

	response, body, err := a.client.executeRequest(ctx, "GET", loginPageURL, nil, headers)
	if err != nil {
		return fmt.Errorf("failed to get login page: %w", err)
	}

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("login page returned status %d", response.StatusCode)
	}

	// Extract CSRF token from login page
	csrfToken, err := a.extractCSRFToken(string(body))
	if err != nil {
		a.logger.Warn("Could not extract CSRF token from login page", zap.Error(err))
		// Continue without CSRF token - some implementations may not require it
	}

	// Step 2: Perform the actual login
	return a.performLogin(ctx, email, password, csrfToken)
}

// performLogin executes the login request
func (a *AuthManager) performLogin(ctx context.Context, email, password, csrfToken string) error {
	// Target OAuth login endpoint
	authURL := fmt.Sprintf("%s%s", a.client.config.APIBaseURL, AuthPath)

	// Prepare login request
	authRequest := models.AuthRequest{
		Email:     email,
		Password:  password,
		ClientID:  "ecom-web-1.0.0", // Target's web client ID
		GrantType: "password",
	}

	// Try JSON authentication first
	err := a.tryJSONAuth(ctx, authURL, authRequest, csrfToken)
	if err == nil {
		return nil
	}

	a.logger.Debug("JSON auth failed, trying form-based auth", zap.Error(err))

	// Fallback to form-based authentication
	return a.tryFormAuth(ctx, email, password, csrfToken)
}

// tryJSONAuth attempts JSON-based authentication
func (a *AuthManager) tryJSONAuth(ctx context.Context, authURL string, authRequest models.AuthRequest, csrfToken string) error {
	requestBody, err := json.Marshal(authRequest)
	if err != nil {
		return fmt.Errorf("failed to marshal auth request: %w", err)
	}

	headers := map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
		"Referer":      fmt.Sprintf("%s/account/login", a.client.config.BaseURL),
		"Origin":       a.client.config.BaseURL,
	}

	if csrfToken != "" {
		headers["X-CSRF-Token"] = csrfToken
	}

	response, body, err := a.client.executeRequest(ctx, "POST", authURL, requestBody, headers)
	if err != nil {
		return fmt.Errorf("auth request failed: %w", err)
	}

	return a.processAuthResponse(response, body)
}

// tryFormAuth attempts form-based authentication
func (a *AuthManager) tryFormAuth(ctx context.Context, email, password, csrfToken string) error {
	// Use Target's actual login form endpoint
	loginURL := fmt.Sprintf("%s/account/login", a.client.config.BaseURL)

	// Prepare form data
	formData := url.Values{
		"username": {email},
		"password": {password},
	}

	if csrfToken != "" {
		formData.Set("authenticity_token", csrfToken)
	}

	requestBody := []byte(formData.Encode())

	headers := map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Accept":       "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Referer":      loginURL,
		"Origin":       a.client.config.BaseURL,
	}

	response, body, err := a.client.executeRequest(ctx, "POST", loginURL, requestBody, headers)
	if err != nil {
		return fmt.Errorf("form auth request failed: %w", err)
	}

	// Check if login was successful
	return a.validateFormAuthResponse(response, body)
}

// processAuthResponse processes the JSON authentication response
func (a *AuthManager) processAuthResponse(response *http.Response, body []byte) error {
	if response.StatusCode == http.StatusUnauthorized {
		return models.ErrInvalidCredentials
	}

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("authentication failed with status %d: %s", response.StatusCode, string(body))
	}

	var authResp models.AuthResponse
	if err := json.Unmarshal(body, &authResp); err != nil {
		return fmt.Errorf("failed to parse auth response: %w", err)
	}

	// Update session information
	a.sessionInfo.UpdateFromAuthResponse(&authResp)

	// Update client session data
	a.client.sessionData.VisitorID = authResp.VisitorID
	a.client.sessionData.SessionID = authResp.GuestID // Use guest ID as session ID

	a.logger.Info("Successfully authenticated with Target",
		zap.String("user_id", authResp.UserID),
		zap.String("visitor_id", authResp.VisitorID),
		zap.Int("expires_in", authResp.ExpiresIn))

	return nil
}

// validateFormAuthResponse validates form-based authentication response
func (a *AuthManager) validateFormAuthResponse(response *http.Response, body []byte) error {
	// Check for common error indicators in the response
	bodyStr := string(body)
	
	if strings.Contains(bodyStr, "error") || strings.Contains(bodyStr, "invalid") {
		return models.ErrInvalidCredentials
	}

	// Check for successful login indicators
	if response.StatusCode == http.StatusFound || response.StatusCode == http.StatusSeeOther {
		// Check redirect location
		location := response.Header.Get("Location")
		if strings.Contains(location, "account") || strings.Contains(location, "profile") {
			// Successful login - extract session info from cookies
			return a.extractSessionFromCookies(response)
		}
	}

	if response.StatusCode == http.StatusOK {
		// Check if we're still on login page (indicates failure) or redirected to account page
		if strings.Contains(bodyStr, "sign in") || strings.Contains(bodyStr, "login") {
			return models.ErrInvalidCredentials
		}
		
		// Extract session info and mark as logged in
		a.sessionInfo.IsLoggedIn = true
		a.sessionInfo.LastRefresh = time.Now()
		a.sessionInfo.TokenExpiresAt = time.Now().Add(24 * time.Hour) // Assume 24 hour session
		
		return nil
	}

	return fmt.Errorf("unexpected response status: %d", response.StatusCode)
}

// extractSessionFromCookies extracts session information from response cookies
func (a *AuthManager) extractSessionFromCookies(response *http.Response) error {
	// Extract session cookies
	cookies := response.Header["Set-Cookie"]
	
	for _, cookie := range cookies {
		if strings.Contains(cookie, "session") || strings.Contains(cookie, "auth") {
			// Extract session ID or token from cookie
			parts := strings.Split(cookie, ";")[0]
			if keyValue := strings.Split(parts, "="); len(keyValue) == 2 {
				switch {
				case strings.Contains(keyValue[0], "session"):
					a.sessionInfo.SessionID = keyValue[1]
				case strings.Contains(keyValue[0], "visitor"):
					a.sessionInfo.VisitorID = keyValue[1]
					a.client.sessionData.VisitorID = keyValue[1]
				}
			}
		}
	}

	a.sessionInfo.IsLoggedIn = true
	a.sessionInfo.LastRefresh = time.Now()
	a.sessionInfo.TokenExpiresAt = time.Now().Add(24 * time.Hour) // Assume 24 hour session

	a.logger.Info("Successfully extracted session from cookies",
		zap.String("session_id", a.sessionInfo.SessionID),
		zap.String("visitor_id", a.sessionInfo.VisitorID))

	return nil
}

// extractCSRFToken extracts CSRF token from HTML response
func (a *AuthManager) extractCSRFToken(html string) (string, error) {
	// Look for common CSRF token patterns
	patterns := []string{
		`<input[^>]*name="authenticity_token"[^>]*value="([^"]*)"`,
		`<meta[^>]*name="csrf-token"[^>]*content="([^"]*)"`,
		`<input[^>]*name="_token"[^>]*value="([^"]*)"`,
		`"csrfToken":"([^"]*)"`,
	}

	for _, pattern := range patterns {
		if token := extractWithRegex(html, pattern); token != "" {
			return token, nil
		}
	}

	return "", fmt.Errorf("CSRF token not found in HTML")
}

// RefreshToken has been deprecated - use login module for authentication
// This function is kept for backward compatibility but now uses the new login system
func (a *AuthManager) RefreshToken(ctx context.Context) error {
	a.logger.Warn("RefreshToken is deprecated - please use the login module directly")
	return fmt.Errorf("RefreshToken is deprecated - use login module (bot-core/internal/login) for proper cookie-based authentication")
}

// IsAuthenticated checks if the user is currently authenticated
func (a *AuthManager) IsAuthenticated() bool {
	return a.sessionInfo.IsLoggedIn && !a.sessionInfo.IsTokenExpired()
}

// GetSessionInfo returns the current session information
func (a *AuthManager) GetSessionInfo() *models.SessionInfo {
	return a.sessionInfo
}

// GetAuthHeaders returns headers needed for authenticated requests
func (a *AuthManager) GetAuthHeaders() map[string]string {
	headers := make(map[string]string)

	if a.sessionInfo.AccessToken != "" {
		headers["Authorization"] = fmt.Sprintf("Bearer %s", a.sessionInfo.AccessToken)
	}

	if a.sessionInfo.VisitorID != "" {
		headers["X-Visitor-Id"] = a.sessionInfo.VisitorID
	}

	if a.sessionInfo.SessionID != "" {
		headers["X-Session-Id"] = a.sessionInfo.SessionID
	}

	return headers
}

// ValidateSession validates the current session
func (a *AuthManager) ValidateSession(ctx context.Context) error {
	if !a.IsAuthenticated() {
		return models.ErrSessionExpired
	}

	// Try to make a simple authenticated request to validate session
	profileURL := fmt.Sprintf("%s%s", a.client.config.APIBaseURL, ProfilePath)
	
	authHeaders := a.GetAuthHeaders()
	
	response, _, err := a.client.executeRequest(ctx, "GET", profileURL, nil, authHeaders)
	if err != nil {
		return fmt.Errorf("session validation request failed: %w", err)
	}

	if response.StatusCode == http.StatusUnauthorized {
		a.sessionInfo.IsLoggedIn = false
		return models.ErrSessionExpired
	}

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("session validation failed with status %d", response.StatusCode)
	}

	return nil
}

// Logout logs out the user and clears session
func (a *AuthManager) Logout(ctx context.Context) error {
	if !a.sessionInfo.IsLoggedIn {
		return nil
	}

	a.logger.Info("Logging out from Target account")

	// Try to make logout request (optional)
	logoutURL := fmt.Sprintf("%s/account/logout", a.client.config.BaseURL)
	
	headers := a.GetAuthHeaders()
	headers["Referer"] = fmt.Sprintf("%s/account", a.client.config.BaseURL)

	_, _, err := a.client.executeRequest(ctx, "POST", logoutURL, nil, headers)
	if err != nil {
		a.logger.Warn("Logout request failed, clearing session anyway", zap.Error(err))
	}

	// Clear session information
	a.sessionInfo = &models.SessionInfo{
		IsLoggedIn: false,
	}

	// Clear client session data
	a.client.sessionData.VisitorID = ""
	a.client.sessionData.SessionID = ""

	a.logger.Info("Successfully logged out from Target account")
	return nil
}

// extractWithRegex helper function to extract text using regex pattern
func extractWithRegex(text, pattern string) string {
	// This is a simplified implementation
	// In a real implementation, you would use the regexp package
	
	// For now, return empty string
	// The actual implementation would need proper regex matching
	return ""
}