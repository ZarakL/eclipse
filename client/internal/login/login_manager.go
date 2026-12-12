package login

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	UsernameValidationURL   = GSPBaseURL + "/gsp/authentications/v1/username_validations"
	CredentialValidationURL = GSPBaseURL + "/gsp/authentications/v1/credential_validations"
	TokenValidationURL      = GSPBaseURL + "/gsp/oauth_validations/v3/token_validations"

	// Redis key templates
	AccountCookiesKey    = "account:%s:cookies"
	AccountDeviceInfoKey = "account:%s:device_info"
	AccountExpiresAtKey  = "account:%s:expires_at"
	ShapeLoginKey        = "shape:login:%s"
)

// LoginManager handles complete login flow
type LoginManager struct {
	client         *http.Client
	validator      *SessionValidator
	shapeHarvester ShapeHarvester // Interface for Shape header farming
}

// ShapeHarvester interface for farming Shape headers
type ShapeHarvester interface {
	HarvestLoginHeaders(ctx context.Context) (*ShapeHeaders, error)
}

// NewLoginManager creates a new login manager
func NewLoginManager(shapeHarvester ShapeHarvester) *LoginManager {
	return &LoginManager{
		client:         &http.Client{Timeout: 30 * time.Second},
		validator:      NewSessionValidator(),
		shapeHarvester: shapeHarvester,
	}
}

// Login performs complete login flow
func (lm *LoginManager) Login(ctx context.Context, req *LoginRequest) (*LoginResponse, error) {
	// 1. Check if account already exists in Redis
	existing, err := lm.LoadAccountCookies(ctx, req.Email)
	if err == nil && existing != nil {
		// Validate existing session
		validation, err := lm.validator.ValidateSession(ctx, existing)
		if err == nil && validation.Valid && !validation.NeedsRefresh {
			// Session still valid, return existing
			deviceInfo, _ := lm.LoadDeviceInfo(ctx, req.Email)
			return &LoginResponse{
				Success:    true,
				Cookies:    *existing,
				DeviceInfo: deviceInfo,
			}, nil
		}
	}

	// 2. Generate device fingerprint (consistent per email)
	fingerprintGen := NewDeviceFingerprintGenerator(req.Email)
	deviceInfo := fingerprintGen.Generate()
	deviceInfo.CustomFields["visitor_id"] = GenerateVisitorID()

	// 3. Harvest Shape headers
	shapeHeaders, err := lm.shapeHarvester.HarvestLoginHeaders(ctx)
	if err != nil {
		return &LoginResponse{
			Success:      false,
			ErrorMessage: fmt.Sprintf("Failed to harvest Shape headers: %v", err),
		}, err
	}

	// 4. Username validation
	if err := lm.validateUsername(ctx, req.Email, shapeHeaders, &deviceInfo); err != nil {
		return &LoginResponse{
			Success:      false,
			ErrorMessage: fmt.Sprintf("Username validation failed: %v", err),
		}, err
	}

	// 5. Credential validation
	if err := lm.validateCredentials(ctx, req, shapeHeaders, &deviceInfo); err != nil {
		return &LoginResponse{
			Success:      false,
			ErrorMessage: fmt.Sprintf("Credential validation failed: %v", err),
		}, err
	}

	// 6. Token validation (final step - gets tokens)
	cookies, err := lm.validateToken(ctx, req.Email, &deviceInfo)
	if err != nil {
		return &LoginResponse{
			Success:      false,
			ErrorMessage: fmt.Sprintf("Token validation failed: %v", err),
		}, err
	}

	// 7. Save to Redis
	if err := lm.SaveAccountCookies(ctx, req.Email, cookies); err != nil {
		return &LoginResponse{
			Success:      false,
			ErrorMessage: fmt.Sprintf("Failed to save cookies: %v", err),
		}, err
	}

	if err := lm.SaveDeviceInfo(ctx, req.Email, &deviceInfo); err != nil {
		return &LoginResponse{
			Success:      false,
			ErrorMessage: fmt.Sprintf("Failed to save device info: %v", err),
		}, err
	}

	return &LoginResponse{
		Success:    true,
		Cookies:    *cookies,
		DeviceInfo: deviceInfo,
	}, nil
}

// validateUsername performs username validation (step 1)
func (lm *LoginManager) validateUsername(ctx context.Context, email string, shapeHeaders *ShapeHeaders, deviceInfo *DeviceInfo) error {
	fmt.Println("\n================================================================================")
	fmt.Println("🔐 STEP 1: USERNAME VALIDATION")
	fmt.Println("================================================================================")
	fmt.Printf("📧 Email: %s\n", email)

	payload := map[string]interface{}{
		"username":    email,
		"device_info": deviceInfo.ToJSONMap(),
	}

	payloadBytes, _ := json.Marshal(payload)

	headers := lm.buildShapeHeaders(shapeHeaders, deviceInfo)
	headers["Content-Type"] = "application/json"

	fmt.Println("\n📋 Shape Headers Being Sent:")
	for k, v := range headers {
		if strings.HasPrefix(k, "x-") {
			fmt.Printf("   %s: %s\n", k, v[:min(50, len(v))])
		}
	}

	fmt.Printf("\n🌐 URL: %s\n", UsernameValidationURL+"?client_id=ecom-web-1.0.0&signin_amr=true")
	fmt.Println("📤 Sending request...")

	req, err := http.NewRequestWithContext(ctx, "POST", UsernameValidationURL+"?client_id=ecom-web-1.0.0&signin_amr=true", bytes.NewReader(payloadBytes))
	if err != nil {
		fmt.Printf("❌ Request Creation Error: %v\n", err)
		return fmt.Errorf("failed to create username validation request: %w", err)
	}

	for key, value := range headers {
		req.Header.Set(key, value)
	}

	response, err := lm.client.Do(req)
	if err != nil {
		fmt.Printf("❌ Request Error: %v\n", err)
		return fmt.Errorf("username validation request failed: %w", err)
	}
	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		fmt.Printf("❌ Failed to read response body: %v\n", err)
		return fmt.Errorf("failed to read response body: %w", err)
	}

	fmt.Printf("📥 Response Status: HTTP %d\n", response.StatusCode)
	if response.StatusCode != 202 {
		fmt.Printf("❌ Expected 202, got %d\n", response.StatusCode)
		bodyPreview := string(body)
		if len(bodyPreview) > 500 {
			bodyPreview = bodyPreview[:500]
		}
		fmt.Printf("📄 Response Body: %s\n", bodyPreview)
		return fmt.Errorf("username validation failed: HTTP %d", response.StatusCode)
	}

	fmt.Println("✅ Username validation successful!")
	fmt.Println("================================================================================\n")
	return nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// validateCredentials performs credential validation (step 2)
func (lm *LoginManager) validateCredentials(ctx context.Context, req *LoginRequest, shapeHeaders *ShapeHeaders, deviceInfo *DeviceInfo) error {
	payload := map[string]interface{}{
		"username":    req.Email,
		"password":    req.Password,
		"device_info": deviceInfo.ToJSONMap(),
	}

	payloadBytes, _ := json.Marshal(payload)

	headers := lm.buildShapeHeaders(shapeHeaders, deviceInfo)
	headers["Content-Type"] = "application/json"

	httpReq, err := http.NewRequestWithContext(ctx, "POST", CredentialValidationURL+"?client_id=ecom-web-1.0.0", bytes.NewReader(payloadBytes))
	if err != nil {
		return fmt.Errorf("failed to create credential validation request: %w", err)
	}

	for key, value := range headers {
		httpReq.Header.Set(key, value)
	}

	response, err := lm.client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("credential validation request failed: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != 202 {
		body, _ := io.ReadAll(response.Body)
		return fmt.Errorf("credential validation failed: HTTP %d - %s", response.StatusCode, string(body))
	}

	return nil
}

// validateToken performs token validation (step 3 - gets tokens)
func (lm *LoginManager) validateToken(ctx context.Context, email string, deviceInfo *DeviceInfo) (*AccountCookies, error) {
	// This endpoint doesn't require Shape headers
	headers := map[string]string{
		"User-Agent":      deviceInfo.UserAgent,
		"Accept":          "application/json",
		"Accept-Language": "en-US,en;q=0.9",
		"Content-Type":    "application/json",
	}

	req, err := http.NewRequestWithContext(ctx, "POST", TokenValidationURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create token validation request: %w", err)
	}

	for key, value := range headers {
		req.Header.Set(key, value)
	}

	response, err := lm.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("token validation request failed: %w", err)
	}
	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	if response.StatusCode != 200 {
		return nil, fmt.Errorf("token validation failed: HTTP %d - %s", response.StatusCode, string(body))
	}

	// Parse response body for access_token
	var tokenResponse map[string]interface{}
	if err := json.Unmarshal(body, &tokenResponse); err != nil {
		return nil, fmt.Errorf("failed to parse token response: %w", err)
	}

	// Parse Set-Cookie headers for cookies
	setCookies := lm.parseResponseCookies(response)

	// Build AccountCookies
	cookies := &AccountCookies{
		AccessToken:  setCookies["accessToken"],
		RefreshToken: setCookies["refreshToken"],
		IDToken:      setCookies["idToken"],
		VisitorID:    setCookies["visitorId"],
		CreatedAt:    time.Now(),
	}

	// If accessToken not in cookies, check response body
	if cookies.AccessToken == "" {
		if accessToken, ok := tokenResponse["access_token"].(string); ok {
			cookies.AccessToken = accessToken
		}
	}

	// Parse expiry from accessToken
	if cookies.AccessToken != "" {
		expiresAt, err := lm.validator.parseAccessTokenExpiry(cookies.AccessToken)
		if err == nil {
			cookies.ExpiresAt = expiresAt
		}
	}

	return cookies, nil
}

// buildShapeHeaders builds headers with Shape Security headers
func (lm *LoginManager) buildShapeHeaders(shapeHeaders *ShapeHeaders, deviceInfo *DeviceInfo) map[string]string {
	headers := map[string]string{
		"User-Agent":                   deviceInfo.UserAgent,
		"Accept":                       "application/json",
		"Accept-Language":              "en-US,en;q=0.9",
		"Accept-Encoding":              "gzip, deflate, br",
		"Referer":                      "https://www.target.com/login?client_id=ecom-web-1.0.0&ui_namespace=ui-default&back_button_action=browser&keep_me_signed_in=true&kmsi_default=false&actions=create_session_request_username&signin_amr=true",
		"Origin":                       "https://www.target.com",
		"Content-Type":                 "application/json",
		"sec-ch-ua":                    `"Google Chrome";v="120", "Not?A_Brand";v="8", "Chromium";v="120"`,
		"sec-ch-ua-mobile":             "?0",
		"sec-ch-ua-platform":           `"Windows"`,
		"sec-fetch-dest":               "empty",
		"sec-fetch-mode":               "cors",
		"sec-fetch-site":               "same-site",
		"x-application-mouse-tool-key": shapeHeaders.ApplicationMouseToolKey,
		"x-gyjwza5z-a":                 shapeHeaders.GyjwzA,
		"x-gyjwza5z-a0":                shapeHeaders.GyjwzA0, // Required a0 variant
		"x-gyjwza5z-b":                 shapeHeaders.GyjwzB,
		"x-gyjwza5z-c":                 shapeHeaders.GyjwzC,
		"x-gyjwza5z-d":                 shapeHeaders.GyjwzD,
		"x-gyjwza5z-f":                 shapeHeaders.GyjwzF,
		"x-gyjwza5z-z":                 shapeHeaders.GyjwzZ,
	}

	// Add any extra headers (a1, a2, a3, etc. split variants)
	for key, value := range shapeHeaders.ExtraHeaders {
		headers[key] = value
	}

	return headers
}

// parseResponseCookies extracts cookies from http.Response
func (lm *LoginManager) parseResponseCookies(response *http.Response) map[string]string {
	cookies := make(map[string]string)

	for _, cookie := range response.Cookies() {
		switch cookie.Name {
		case "accessToken", "refreshToken", "idToken", "visitorId":
			cookies[cookie.Name] = cookie.Value
		}
	}

	return cookies
}

// parseSetCookieHeaders extracts cookies from response headers
func (lm *LoginManager) parseSetCookieHeaders(headers map[string]string) map[string]string {
	cookies := make(map[string]string)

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

	// Parse each cookie
	for _, cookie := range setCookies {
		lm.parseSingleCookie(cookie, cookies)
	}

	return cookies
}

// parseSingleCookie parses a single Set-Cookie header
func (lm *LoginManager) parseSingleCookie(cookieStr string, result map[string]string) {
	// Same implementation as in session_validator.go
	parts := strings.Split(cookieStr, ";")
	if len(parts) == 0 {
		return
	}

	nameValue := strings.TrimSpace(parts[0])
	idx := strings.Index(nameValue, "=")
	if idx == -1 {
		return
	}

	name := nameValue[:idx]
	value := nameValue[idx+1:]

	switch name {
	case "accessToken", "refreshToken", "idToken", "visitorId":
		result[name] = value
	}
}

// SaveAccountCookies is deprecated - use AccountStorage instead
func (lm *LoginManager) SaveAccountCookies(ctx context.Context, email string, cookies *AccountCookies) error {
	return fmt.Errorf("deprecated: use AccountStorage.SaveAccount() instead")
}

// LoadAccountCookies is deprecated - use AccountStorage instead
func (lm *LoginManager) LoadAccountCookies(ctx context.Context, email string) (*AccountCookies, error) {
	return nil, fmt.Errorf("deprecated: use AccountStorage.LoadAccount() instead")
}

// SaveDeviceInfo is deprecated - use AccountStorage instead
func (lm *LoginManager) SaveDeviceInfo(ctx context.Context, email string, deviceInfo *DeviceInfo) error {
	return fmt.Errorf("deprecated: use AccountStorage.SaveAccount() instead")
}

// LoadDeviceInfo is deprecated - use AccountStorage instead
func (lm *LoginManager) LoadDeviceInfo(ctx context.Context, email string) (DeviceInfo, error) {
	return DeviceInfo{}, fmt.Errorf("deprecated: use AccountStorage.LoadAccount() instead")
}

// RefreshIfNeeded checks and refreshes token if needed
func (lm *LoginManager) RefreshIfNeeded(ctx context.Context, email string) (*AccountCookies, error) {
	cookies, err := lm.LoadAccountCookies(ctx, email)
	if err != nil {
		return nil, fmt.Errorf("failed to load cookies: %w", err)
	}

	// Validate session
	validation, err := lm.validator.ValidateSession(ctx, cookies)
	if err != nil {
		return nil, fmt.Errorf("failed to validate session: %w", err)
	}

	if !validation.Valid || validation.NeedsRefresh {
		// Refresh token
		newCookies, err := lm.validator.RefreshAccessToken(ctx, cookies)
		if err != nil {
			return nil, fmt.Errorf("failed to refresh token: %w", err)
		}

		// Save updated cookies
		if err := lm.SaveAccountCookies(ctx, email, newCookies); err != nil {
			return nil, fmt.Errorf("failed to save refreshed cookies: %w", err)
		}

		return newCookies, nil
	}

	return cookies, nil
}
