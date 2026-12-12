package login

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"

	"eclipse-gui/internal/cookies"
	"eclipse-gui/internal/logger"
	"eclipse-gui/internal/proxy"
)

const (
	GSPAPIKey = "YOUR_API_KEY_HERE"

	AuthCodesURL           = GSPBaseURL + "/gsp/authentications/v1/auth_codes"
	PasswordlessPreauthURL = GSPBaseURL + "/gsp/authentications/v1/passwordless_preauthentications"
	UsernameValidationOTP  = GSPBaseURL + "/gsp/authentications/v1/username_validations?client_id=ecom-web-1.0.0&signin_amr=true"
	SecureCodesURL         = GSPBaseURL + "/gsp/authentications/v1/secure_codes_unidentified"
	SecureCodeVerifyURL    = GSPBaseURL + "/gsp/authentications/v1/secure_code_verifications"
	SessionPreregURL       = GSPBaseURL + "/gsp/authentications/v1/session_passwordless_preregistrations"
	SkipPasswordlessURL    = GSPBaseURL + "/gsp/authentications/v1/skip_passwordless_registrations"
	TokenValidationOTP     = GSPBaseURL + "/gsp/oauth_validations/v3/token_validations"
)

// OTPLoginManager handles the OTP-based login flow
type OTPLoginManager struct {
	pendingSessions map[string]*pendingOTPSession
	mu              sync.Mutex
}

type pendingOTPSession struct {
	client             tls_client.HttpClient
	deviceInfo         *DeviceInfo
	shapeHeaders       map[string]string
	headerSets         []map[string]string
	fingerprint        *cookies.FingerprintData
	capturedDeviceInfo map[string]interface{}
	cookieID           string
	email              string
	visitorID          string
	tealeafID          string
	userAgent          string
	devicePayload      map[string]interface{}
	createdAt          time.Time
}

// OTPLoginResult contains the authentication data from a successful OTP login
type OTPLoginResult struct {
	AccessToken  string
	RefreshToken string
	IDToken      string
	VisitorID    string
	ExpiresAt    time.Time
	DeviceInfo   map[string]interface{}
	AllCookies   []map[string]interface{}
	ShapeHeaders map[string]string
	CookieID     string // cookie bank cookie ID used for this login
}

// NewOTPLoginManager creates a new OTP login manager
func NewOTPLoginManager() *OTPLoginManager {
	return &OTPLoginManager{
		pendingSessions: make(map[string]*pendingOTPSession),
	}
}

// selectChromeProfile picks the closest tls-client Chrome profile for the given UA.
// This ensures the TLS fingerprint is consistent with the claimed browser version.
var chromeVersionRe = regexp.MustCompile(`Chrome/(\d+)`)

func selectChromeProfile(userAgent string) profiles.ClientProfile {
	m := chromeVersionRe.FindStringSubmatch(userAgent)
	if len(m) < 2 {
		return profiles.Chrome_133
	}
	ver, _ := strconv.Atoi(m[1])
	switch {
	case ver <= 103:
		return profiles.Chrome_103
	case ver <= 104:
		return profiles.Chrome_104
	case ver <= 105:
		return profiles.Chrome_105
	case ver <= 106:
		return profiles.Chrome_106
	case ver <= 107:
		return profiles.Chrome_107
	case ver <= 108:
		return profiles.Chrome_108
	case ver <= 109:
		return profiles.Chrome_109
	case ver <= 110:
		return profiles.Chrome_110
	case ver <= 111:
		return profiles.Chrome_111
	case ver <= 114:
		return profiles.Chrome_112
	case ver <= 117:
		return profiles.Chrome_117
	case ver <= 120:
		return profiles.Chrome_120
	case ver <= 124:
		return profiles.Chrome_124
	default:
		return profiles.Chrome_133
	}
}

// createTLSClient creates a tls-client with a Chrome TLS fingerprint matching the UA
func createTLSClient(proxyAddr string, userAgent string) (tls_client.HttpClient, error) {
	jar := tls_client.NewCookieJar()
	profile := selectChromeProfile(userAgent)

	options := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(30),
		tls_client.WithClientProfile(profile),
		tls_client.WithCookieJar(jar),
		// Follow redirects — needed for auth_codes 302
	}

	if proxyAddr != "" {
		proxyURLStr, err := proxy.ConvertToHTTPFormat(proxyAddr)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy format: %w", err)
		}
		options = append(options, tls_client.WithProxyUrl(proxyURLStr))
	}

	client, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), options...)
	if err != nil {
		return nil, fmt.Errorf("failed to create TLS client: %w", err)
	}

	fmt.Printf("[OTP] Using TLS profile for Chrome/%d UA\n", func() int {
		m := chromeVersionRe.FindStringSubmatch(userAgent)
		if len(m) < 2 {
			return 133
		}
		v, _ := strconv.Atoi(m[1])
		return v
	}())

	return client, nil
}

// RequestOTP initiates the OTP flow (Phase 1: steps 1-4)
// shapeHeaders: primary headers; headerSets: per-step unique headers; capturedDeviceInfo: browser's real device fingerprint
func (m *OTPLoginManager) RequestOTP(email string, shapeHeaders map[string]string, headerSets []map[string]string, cookieID string, proxyAddr string, fingerprint *cookies.FingerprintData, browserCookies []cookies.CookieItem, capturedDeviceInfo map[string]interface{}) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Debug: log proxy, cookieID, shape header info
	maskedProxy := "none"
	if proxyAddr != "" {
		maskedProxy = proxy.MaskProxy(proxyAddr)
	}
	fmt.Printf("[OTP] Proxy: %s | CookieID: %s | Shape headers: %d | Header sets: %d | Device info captured: %v\n",
		maskedProxy, cookieID, len(shapeHeaders), len(headerSets), capturedDeviceInfo != nil)
	for k, v := range shapeHeaders {
		preview := v
		if len(preview) > 60 {
			preview = preview[:60] + "..."
		}
		fmt.Printf("[OTP]   [SHAPE] %s = %s\n", k, preview)
	}

	// File logger: session start with full context
	logger.OTPLogSessionStart(email, cookieID, maskedProxy, len(shapeHeaders), len(headerSets), fingerprint != nil)
	logger.OTPLogShapeHeaders("initial", shapeHeaders)

	// Generate device fingerprint (used as fallback)
	fpGen := NewDeviceFingerprintGenerator(email)
	deviceInfo := fpGen.Generate()

	visitorID := GenerateVisitorID()
	tealeafID := generateTealeafID()

	// Use fingerprint UA early so TLS profile matches
	userAgent := deviceInfo.UserAgent
	if fingerprint != nil && fingerprint.UserAgent != "" {
		userAgent = fingerprint.UserAgent
	}

	// Create TLS client with Chrome fingerprint matching the UA
	client, err := createTLSClient(proxyAddr, userAgent)
	if err != nil {
		return fmt.Errorf("failed to create TLS client with proxy: %w", err)
	}

	// Load harvester cookies FIRST — they contain PX (_pxvid, _px3), Shape (3YCzT93n),
	// and analytics cookies that the server expects. auth_codes (Step -1) will overwrite
	// only the auth tokens (accessToken, refreshToken, idToken, login-session) with fresh ones.
	// Non-auth cookies survive → complete cookie set matching a real browser.
	if len(browserCookies) > 0 {
		targetURL, _ := url.Parse("https://www.target.com")
		gspURL, _ := url.Parse("https://gsp.target.com")
		var fhttpCookies []*fhttp.Cookie
		for _, bc := range browserCookies {
			fhttpCookies = append(fhttpCookies, &fhttp.Cookie{
				Name:     bc.Name,
				Value:    bc.Value,
				Domain:   bc.Domain,
				Path:     bc.Path,
				HttpOnly: bc.HttpOnly,
				Secure:   bc.Secure,
			})
		}
		client.SetCookies(targetURL, fhttpCookies)
		client.SetCookies(gspURL, fhttpCookies)
		fmt.Printf("[OTP] Loaded %d harvester cookies (PX + Shape + analytics). auth_codes will refresh auth tokens.\n", len(fhttpCookies))
		logger.OTPLog("Loaded %d harvester cookies into jar", len(fhttpCookies))
	}

	if fingerprint != nil && fingerprint.UserAgent != "" {
		fmt.Printf("[OTP] Using fingerprint User-Agent: %s\n", userAgent)
		logger.OTPLog("Using fingerprint User-Agent: %s", userAgent)
	}

	// Build device_info payload: prefer captured (matches shape headers) over generated
	var devicePayload map[string]interface{}
	if capturedDeviceInfo != nil && len(capturedDeviceInfo) > 0 {
		devicePayload = make(map[string]interface{})
		for k, v := range capturedDeviceInfo {
			devicePayload[k] = v
		}
		// Override visitor_id and tealeaf_id with fresh values
		devicePayload["visitor_id"] = visitorID
		devicePayload["tealeaf_id"] = tealeafID

		// Fix platform/UA consistency (stealth script may have set wrong platform)
		if strings.Contains(userAgent, "Macintosh") {
			devicePayload["navigator_platform"] = "MacIntel"
		} else if strings.Contains(userAgent, "Linux") {
			devicePayload["navigator_platform"] = "Linux x86_64"
		} else {
			devicePayload["navigator_platform"] = "Win32"
		}
		devicePayload["has_lied_os"] = "false"
		devicePayload["has_lied_browser"] = "false"

		// Fix language to match navigator_languages (HAR shows "en-US")
		if lang, ok := devicePayload["language"].(string); ok && lang == "en" {
			devicePayload["language"] = "en-US"
		}

		// Fix available_resolution if same as resolution (add taskbar offset)
		if res, ok := devicePayload["resolution"].(string); ok {
			if avail, ok2 := devicePayload["available_resolution"].(string); ok2 && avail == res {
				parts := strings.Split(strings.Trim(res, "[]"), ",")
				if len(parts) == 2 {
					if h, err := strconv.Atoi(parts[1]); err == nil {
						offset := 48
						if strings.Contains(userAgent, "Macintosh") {
							offset = 25
						}
						devicePayload["available_resolution"] = fmt.Sprintf("[%s,%d]", parts[0], h-offset)
					}
				}
			}
		}

		fmt.Printf("[OTP] Using captured device_info (canvas: %v, platform: %v)\n", capturedDeviceInfo["canvas"], devicePayload["navigator_platform"])
		logger.OTPLog("Using captured device_info (canvas: %v, platform: %v)", capturedDeviceInfo["canvas"], devicePayload["navigator_platform"])
	} else {
		devicePayload = buildDeviceInfoPayload(&deviceInfo, visitorID, tealeafID, userAgent)
		fmt.Printf("[OTP] Using generated device_info (no captured available)\n")
		logger.OTPLog("Using generated device_info (no captured available)")
	}

	// Sync harvester cookies to gsp.target.com domain so preauthentications can access them.
	// NOTE: We intentionally skip auth_codes and session_validations here.
	// The harvester already completed them — its login-session has a valid OAuth context.
	// Re-running them would create a NEW server-side session, invalidating the
	// Shape headers which are bound to the harvester's session.
	syncResponseCookiesToGSP(client)

	// Step 1: Passwordless preauthentication (Shape + x-api-key, no -a0 per HAR)
	fmt.Printf("[OTP] Step 1: Passwordless preauthentication\n")
	logger.OTPLog("Step 1: Passwordless preauthentication")
	step1Shape := m.getHeadersForStep(0, headerSets, shapeHeaders)
	step1ShapeNoA0 := make(map[string]string)
	for k, v := range step1Shape {
		if k != "x-gyjwza5z-a0" {
			step1ShapeNoA0[k] = v
		}
	}
	fmt.Printf("[OTP] Using header set 0 for step 1 (omitting -a0)\n")
	logger.OTPLogShapeHeaders("step1:passwordless_preauth (set 0, no -a0)", step1ShapeNoA0)
	step1Body := map[string]interface{}{
		"device_info": devicePayload,
	}
	if err := m.doRequest("step1:passwordless_preauth", client, "POST", PasswordlessPreauthURL, step1Body,
		buildHeaders(step1ShapeNoA0, userAgent, true, true, fingerprint), 200); err != nil {
		return fmt.Errorf("step 1 (passwordless preauth) failed: %w", err)
	}
	syncResponseCookiesToGSP(client)

	// Step 1.5: Passwordless preauth with login_id (all 7 headers, returns 400 = expected)
	fmt.Printf("[OTP] Step 1.5: Passwordless preauthentication with login_id\n")
	logger.OTPLog("Step 1.5: Passwordless preauthentication with login_id")
	step1_5Shape := m.getHeadersForStep(1, headerSets, shapeHeaders)
	fmt.Printf("[OTP] Using header set 1 for step 1.5\n")
	logger.OTPLogShapeHeaders("step1.5:passwordless_preauth_login_id (set 1)", step1_5Shape)
	step1_5Body := map[string]interface{}{
		"device_info": devicePayload,
		"login_id":    email,
	}
	_ = m.doRequest("step1.5:passwordless_preauth_login_id", client, "POST", PasswordlessPreauthURL, step1_5Body,
		buildHeaders(step1_5Shape, userAgent, true, true, fingerprint), 400)
	syncResponseCookiesToGSP(client)

	// Step 2: Username validation (Shape + x-api-key per HAR)
	fmt.Printf("[OTP] Step 2: Username validation\n")
	logger.OTPLog("Step 2: Username validation")
	step2Shape := m.getHeadersForStep(2, headerSets, shapeHeaders)
	fmt.Printf("[OTP] Using header set 2 for step 2\n")
	logger.OTPLogShapeHeaders("step2:username_validation (set 2)", step2Shape)
	step2Body := map[string]interface{}{
		"username":    email,
		"device_info": devicePayload,
	}
	if err := m.doRequest("step2:username_validation", client, "POST", UsernameValidationOTP, step2Body,
		buildHeaders(step2Shape, userAgent, true, true, fingerprint), 202); err != nil {
		return fmt.Errorf("step 2 (username validation) failed: %w", err)
	}
	syncResponseCookiesToGSP(client)

	// Step 3: Passwordless preauthentication again (Shape + x-api-key)
	fmt.Printf("[OTP] Step 3: Passwordless preauthentication (repeat)\n")
	logger.OTPLog("Step 3: Passwordless preauthentication (repeat)")
	step3Shape := m.getHeadersForStep(3, headerSets, shapeHeaders)
	fmt.Printf("[OTP] Using header set 3 for step 3\n")
	logger.OTPLogShapeHeaders("step3:passwordless_preauth_repeat (set 3)", step3Shape)
	step3Body := map[string]interface{}{
		"device_info": devicePayload,
	}
	if err := m.doRequest("step3:passwordless_preauth_repeat", client, "POST", PasswordlessPreauthURL, step3Body,
		buildHeaders(step3Shape, userAgent, true, true, fingerprint), 200); err != nil {
		return fmt.Errorf("step 3 (passwordless preauth 2) failed: %w", err)
	}
	syncResponseCookiesToGSP(client)

	// Step 4: Send OTP code (Shape + x-api-key per HAR)
	fmt.Printf("[OTP] Step 4: Send OTP code to %s\n", email)
	logger.OTPLog("Step 4: Send OTP code to %s", email)
	step4Shape := m.getHeadersForStep(4, headerSets, shapeHeaders)
	fmt.Printf("[OTP] Using header set 4 for step 4\n")
	logger.OTPLogShapeHeaders("step4:send_otp (set 4)", step4Shape)
	step4Body := map[string]interface{}{
		"flow":              "otp_signin",
		"email_id":          email,
		"keep_me_signed_in": true,
		"device_info":       devicePayload,
	}
	if err := m.doRequest("step4:send_otp", client, "POST", SecureCodesURL, step4Body,
		buildHeaders(step4Shape, userAgent, true, true, fingerprint), 202); err != nil {
		return fmt.Errorf("step 4 (send OTP) failed: %w", err)
	}
	syncResponseCookiesToGSP(client)

	// Store pending session
	m.pendingSessions[email] = &pendingOTPSession{
		client:             client,
		deviceInfo:         &deviceInfo,
		shapeHeaders:       shapeHeaders,
		headerSets:         headerSets,
		fingerprint:        fingerprint,
		capturedDeviceInfo: capturedDeviceInfo,
		cookieID:           cookieID,
		email:              email,
		visitorID:          visitorID,
		tealeafID:          tealeafID,
		userAgent:          userAgent,
		devicePayload:      devicePayload,
		createdAt:          time.Now(),
	}

	fmt.Printf("[OTP] OTP code sent to %s\n", email)
	logger.OTPLog("OTP code sent to %s — waiting for verification", email)
	return nil
}

// getHeadersForStep returns the appropriate header set for a given OTP step.
// Each set has unique per-request headers (-a, -b, -a0) but shared session-constant (-c, -d, -f, -z).
func (m *OTPLoginManager) getHeadersForStep(step int, headerSets []map[string]string, fallback map[string]string) map[string]string {
	if step < len(headerSets) {
		return headerSets[step]
	}
	if len(headerSets) > 0 {
		return headerSets[len(headerSets)-1]
	}
	return fallback
}

// VerifyOTP verifies the OTP code and completes login (Phase 2: steps 5-8)
func (m *OTPLoginManager) VerifyOTP(email string, code string) (*OTPLoginResult, error) {
	m.mu.Lock()
	session, ok := m.pendingSessions[email]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("no pending OTP session for %s - request OTP first", email)
	}
	// Remove from pending (will be cleaned up regardless of outcome)
	delete(m.pendingSessions, email)
	m.mu.Unlock()

	// Check session age (10 minute max)
	if time.Since(session.createdAt) > 10*time.Minute {
		return nil, fmt.Errorf("OTP session expired - request a new code")
	}

	client := session.client
	devicePayload := session.devicePayload
	if devicePayload == nil {
		// Fallback if devicePayload wasn't stored (shouldn't happen)
		devicePayload = buildDeviceInfoPayload(session.deviceInfo, session.visitorID, session.tealeafID, session.userAgent)
	}

	// Step 5: Verify OTP code (Shape + x-api-key per HAR)
	logger.OTPLog("Step 5: Verify OTP code for %s", email)
	step5Shape := m.getHeadersForStep(5, session.headerSets, session.shapeHeaders)
	fmt.Printf("[OTP] Using header set 5 for step 5 (verify OTP)\n")
	logger.OTPLogShapeHeaders("step5:verify_otp (set 5)", step5Shape)
	step5Body := map[string]interface{}{
		"code":        code,
		"device_info": devicePayload,
	}
	if err := m.doRequest("step5:verify_otp", client, "POST", SecureCodeVerifyURL, step5Body,
		buildHeaders(step5Shape, session.userAgent, true, true, session.fingerprint), 200); err != nil {
		return nil, fmt.Errorf("step 5 (verify OTP) failed: %w", err)
	}
	syncResponseCookiesToGSP(client)

	// Step 6: Session passwordless preregistration (Shape + x-api-key per HAR)
	logger.OTPLog("Step 6: Session passwordless preregistration")
	step6Shape := m.getHeadersForStep(6, session.headerSets, session.shapeHeaders)
	fmt.Printf("[OTP] Using header set 6 for step 6 (session prereg)\n")
	logger.OTPLogShapeHeaders("step6:session_prereg (set 6)", step6Shape)
	step6Body := map[string]interface{}{}
	step6Headers := buildHeaders(step6Shape, session.userAgent, true, true, session.fingerprint)
	if err := m.doRequest("step6:session_prereg", client, "POST", SessionPreregURL, step6Body,
		step6Headers, 200); err != nil {
		return nil, fmt.Errorf("step 6 (session preregistration) failed: %w", err)
	}
	syncResponseCookiesToGSP(client)

	// Step 7: Skip passwordless registration (Shape + x-api-key per HAR)
	logger.OTPLog("Step 7: Skip passwordless registration")
	step7Shape := m.getHeadersForStep(7, session.headerSets, session.shapeHeaders)
	fmt.Printf("[OTP] Using header set 7 for step 7 (skip passwordless)\n")
	logger.OTPLogShapeHeaders("step7:skip_passwordless (set 7)", step7Shape)
	step7Body := map[string]interface{}{}
	step7Headers := buildHeaders(step7Shape, session.userAgent, true, true, session.fingerprint)
	if err := m.doRequest("step7:skip_passwordless", client, "POST", SkipPasswordlessURL, step7Body,
		step7Headers, 200); err != nil {
		return nil, fmt.Errorf("step 7 (skip passwordless) failed: %w", err)
	}
	syncResponseCookiesToGSP(client)

	// Step 7.5: OAuth completion (second auth_codes)
	// HAR: GET auth_codes → 302, redirect to www.target.com/?code=...&status=success
	fmt.Printf("[OTP] Step 7.5: OAuth completion (auth_codes redirect)\n")
	logger.OTPLog("Step 7.5: OAuth completion (auth_codes redirect)")
	authCodesParams := url.Values{
		"client_id": {"ecom-web-1.0.0"},
	}
	authCodesFullURL := AuthCodesURL + "?" + authCodesParams.Encode()
	authHeaders := buildHeaders(nil, session.userAgent, false, false, session.fingerprint)
	_ = m.doRequest("step7.5:oauth_completion", client, "GET", authCodesFullURL, nil, authHeaders, 200)
	syncResponseCookiesToGSP(client)

	// Step 8: Token validation (mouse-tool-key per HAR)
	logger.OTPLog("Step 8: Token validation")
	step8Body := map[string]interface{}{}
	step8Headers := buildHeaders(nil, session.userAgent, false, false, session.fingerprint)
	if mouseKey, ok := session.shapeHeaders["x-application-mouse-tool-key"]; ok {
		step8Headers["x-application-mouse-tool-key"] = mouseKey
	}
	step8Start := time.Now()
	resp, err := m.doRequestWithResponse("step8:token_validation", client, "POST", TokenValidationOTP, step8Body,
		step8Headers)
	if err != nil {
		return nil, fmt.Errorf("step 8 (token validation) failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read token response: %w", err)
	}

	// File logger: response for step 8
	step8RespHeaders := make(map[string][]string)
	for k, v := range resp.Header {
		step8RespHeaders[k] = v
	}
	logger.OTPLogResponse("step8:token_validation", resp.StatusCode, step8RespHeaders, body, time.Since(step8Start))

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("token validation failed: HTTP %d - %s", resp.StatusCode, string(body))
	}

	// Extract auth tokens from Set-Cookie headers
	authCookies := make(map[string]string)
	for _, cookie := range resp.Cookies() {
		switch cookie.Name {
		case "accessToken", "refreshToken", "idToken", "visitorId":
			authCookies[cookie.Name] = cookie.Value
		}
	}

	// Also check response body for access_token
	var tokenResp map[string]interface{}
	if err := json.Unmarshal(body, &tokenResp); err == nil {
		if at, ok := tokenResp["access_token"].(string); ok && authCookies["accessToken"] == "" {
			authCookies["accessToken"] = at
		}
	}

	if authCookies["accessToken"] == "" {
		return nil, fmt.Errorf("no accessToken in response - login may have failed")
	}

	// Parse JWT expiry
	validator := NewSessionValidator()
	expiresAt, _ := validator.parseAccessTokenExpiry(authCookies["accessToken"])

	// Use visitor ID from cookies if available, otherwise use our generated one
	resultVisitorID := authCookies["visitorId"]
	if resultVisitorID == "" {
		resultVisitorID = session.visitorID
	}

	// Collect all cookies from the response
	allCookies := extractAllCookiesFromResponse(resp)

	result := &OTPLoginResult{
		AccessToken:  authCookies["accessToken"],
		RefreshToken: authCookies["refreshToken"],
		IDToken:      authCookies["idToken"],
		VisitorID:    resultVisitorID,
		ExpiresAt:    expiresAt,
		DeviceInfo:   buildDeviceInfoPayload(session.deviceInfo, session.visitorID, session.tealeafID, session.userAgent),
		AllCookies:   allCookies,
		ShapeHeaders: session.shapeHeaders,
		CookieID:     session.cookieID,
	}

	fmt.Printf("[OTP] Login successful for %s\n", email)
	logger.OTPLog("Login successful for %s (accessToken present, visitorID: %s)", email, resultVisitorID)
	return result, nil
}

// doRequest performs an HTTP request with expected status code validation
func (m *OTPLoginManager) doRequest(step string, client tls_client.HttpClient, method, urlStr string, body interface{}, headers map[string]string, expectedStatus int) error {
	requestStart := time.Now()
	resp, err := m.doRequestWithResponse(step, client, method, urlStr, body, headers)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	duration := time.Since(requestStart)

	// Debug: log response
	fmt.Printf("[OTP]   << HTTP %d\n", resp.StatusCode)
	for k, vals := range resp.Header {
		fmt.Printf("[OTP]     %s: %s\n", k, strings.Join(vals, ", "))
	}
	bodyPreview := string(respBody)
	if len(bodyPreview) > 500 {
		bodyPreview = bodyPreview[:500] + "..."
	}
	fmt.Printf("[OTP]     Body: %s\n", bodyPreview)

	// File logger: full response dump (no truncation)
	respHeaders := make(map[string][]string)
	for k, v := range resp.Header {
		respHeaders[k] = v
	}
	logger.OTPLogResponse(step, resp.StatusCode, respHeaders, respBody, duration)

	if resp.StatusCode != expectedStatus {
		preview := string(respBody)
		if len(preview) > 300 {
			preview = preview[:300]
		}
		return fmt.Errorf("HTTP %d (expected %d): %s", resp.StatusCode, expectedStatus, preview)
	}
	return nil
}

// doRequestWithResponse performs an HTTP request and returns the response
func (m *OTPLoginManager) doRequestWithResponse(step string, client tls_client.HttpClient, method, urlStr string, body interface{}, headers map[string]string) (*fhttp.Response, error) {
	var bodyReader io.Reader
	var bodyBytes []byte
	if body != nil {
		var err error
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(bodyBytes)
	}

	req, err := fhttp.NewRequest(method, urlStr, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	for key, value := range headers {
		req.Header.Set(key, value)
	}

	// HTTP/2 header ordering: Chrome sends headers in alphabetical order.
	// Shape validates header order as part of browser fingerprinting.
	var headerKeys []string
	for k := range req.Header {
		lk := strings.ToLower(k)
		if lk == strings.ToLower(fhttp.HeaderOrderKey) || lk == strings.ToLower(fhttp.PHeaderOrderKey) {
			continue
		}
		headerKeys = append(headerKeys, lk)
	}
	sort.Strings(headerKeys)
	req.Header[fhttp.HeaderOrderKey] = headerKeys

	// HTTP/2 pseudo-header order (Chrome standard)
	req.Header[fhttp.PHeaderOrderKey] = []string{
		":method",
		":authority",
		":scheme",
		":path",
	}

	// Debug: log request details
	fmt.Printf("[OTP]   >> %s %s\n", method, urlStr)
	for k, v := range headers {
		tag := ""
		kLower := strings.ToLower(k)
		if strings.Contains(kLower, "shape") || strings.HasPrefix(kLower, "x-te-") || strings.HasPrefix(kLower, "__") {
			tag = " [SHAPE]"
		}
		preview := v
		if len(preview) > 80 {
			preview = preview[:80] + "..."
		}
		fmt.Printf("[OTP]     %s: %s%s\n", k, preview, tag)
	}
	if len(bodyBytes) > 0 {
		payloadPreview := string(bodyBytes)
		if len(payloadPreview) > 300 {
			payloadPreview = payloadPreview[:300] + "..."
		}
		fmt.Printf("[OTP]     Body: %s\n", payloadPreview)
	}

	// File logger: full request dump with wire-order headers
	logger.OTPLogRequest(step, method, urlStr, headers, headerKeys, bodyBytes)

	// Log cookies being sent (debug)
	reqURL, _ := url.Parse(urlStr)
	jarCookies := client.GetCookies(reqURL)
	var cookieNames []string
	for _, c := range jarCookies {
		cookieNames = append(cookieNames, c.Name)
	}
	logger.OTPLog("%s — sending %d cookies: %s", step, len(jarCookies), strings.Join(cookieNames, ", "))

	resp, err := client.Do(req)
	if err != nil {
		logger.OTPLog("%s request failed: %v", step, err)
		return nil, fmt.Errorf("request failed: %w", err)
	}

	return resp, nil
}

// CancelPendingSession removes a pending OTP session
func (m *OTPLoginManager) CancelPendingSession(email string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.pendingSessions, email)
}

// formatJSFonts converts a []string to a JSON array string like ["Arial","Arial Black",...]
func formatJSFonts(fonts []string) string {
	data, err := json.Marshal(fonts)
	if err != nil {
		return `["Arial","Arial Black","Calibri","Cambria","Comic Sans MS","Courier","Courier New","Georgia","Helvetica","Impact","Lucida Console","Lucida Sans Unicode","Microsoft Sans Serif","Palatino Linotype","Segoe UI","Tahoma","Times New Roman","Trebuchet MS","Verdana"]`
	}
	return string(data)
}

// buildDeviceInfoPayload builds the full device_info payload matching HAR format
// userAgent is the resolved UA (from fingerprint or fallback) to use in the payload
func buildDeviceInfoPayload(di *DeviceInfo, visitorID, tealeafID string, userAgent string) map[string]interface{} {
	resolution := di.Resolution
	availableResolution := resolution
	// Subtract taskbar height so available_resolution differs from resolution (matches real browsers)
	parts := strings.Split(strings.Trim(resolution, "[]"), ",")
	if len(parts) == 2 {
		if h, err := strconv.Atoi(parts[1]); err == nil {
			taskbar := 48
			if strings.Contains(userAgent, "Macintosh") {
				taskbar = 25
			}
			availableResolution = fmt.Sprintf("[%s,%d]", parts[0], h-taskbar)
		}
	}

	// navigatorPlatform is NOT "Unknown" — it's "Win32" or "MacIntel" in all HARs
	navigatorPlatform := "Win32"
	if strings.Contains(userAgent, "Macintosh") {
		navigatorPlatform = "MacIntel"
	}

	payload := map[string]interface{}{
		"user_agent":                userAgent,
		"language":                  di.Language,
		"canvas":                    di.Canvas,
		"color_depth":               di.ColorDepth,
		"device_memory":             di.DeviceMemory,
		"pixel_ratio":               "unknown",
		"hardware_concurrency":      di.HardwareConcurrency,
		"resolution":                resolution,
		"available_resolution":      availableResolution,
		"timezone_offset":           di.TimezoneOffset,
		"session_storage":           "1",
		"local_storage":             "1",
		"indexed_db":                "1",
		"add_behavior":              "unknown",
		"open_database":             "unknown",
		"cpu_class":                 "unknown",
		"navigator_platform":        navigatorPlatform,
		"do_not_track":              "unknown",
		"regular_plugins":           `["PDF Viewer::Portable Document Format::application/pdf~pdf,text/pdf~pdf","Chrome PDF Viewer::Portable Document Format::application/pdf~pdf,text/pdf~pdf","Chromium PDF Viewer::Portable Document Format::application/pdf~pdf,text/pdf~pdf","Microsoft Edge PDF Viewer::Portable Document Format::application/pdf~pdf,text/pdf~pdf","WebKit built-in PDF::Portable Document Format::application/pdf~pdf,text/pdf~pdf"]`,
		"adblock":                   "false",
		"has_lied_languages":        "false",
		"has_lied_resolution":       "false",
		"has_lied_os":               "false",
		"has_lied_browser":          "false",
		"touch_support":             "[0,false,false]",
		"js_fonts":                  formatJSFonts(di.JSFonts),
		"navigator_vendor":          "Google Inc.",
		"navigator_webdriver":       "false",
		"navigator_app_name":        "Netscape",
		"navigator_app_code_name":   "Mozilla",
		"navigator_app_version":     strings.TrimPrefix(userAgent, "Mozilla/"),
		"navigator_languages":       `["en-US"]`,
		"navigator_cookies_enabled": "true",
		"navigator_java_enabled":    "false",
		"visitor_id":                visitorID,
		"tealeaf_id":                tealeafID,
		"webgl":                     "unknown",
		"webgl_vendor":              "unknown",
		"browser_name":              "Unknown",
		"browser_version":           "Unknown",
		"cpu_architecture":          "Unknown",
		"device_vendor":             "Unknown",
		"device_model":              "Unknown",
		"device_type":               "Unknown",
		"engine_name":               "Unknown",
		"engine_version":            "Unknown",
		"os_name":                   "Unknown",
		"os_version":                "Unknown",
	}

	return payload
}

// deriveSecChUa generates sec-ch-ua from the Chrome version in the UA string.
func deriveSecChUa(userAgent string) string {
	m := chromeVersionRe.FindStringSubmatch(userAgent)
	if len(m) < 2 {
		return `"Not A(Brand";v="8", "Chromium";v="133", "Google Chrome";v="133"`
	}
	ver := m[1]
	return fmt.Sprintf(`"Not A(Brand";v="8", "Chromium";v="%s", "Google Chrome";v="%s"`, ver, ver)
}

// deriveSecChUaPlatform generates sec-ch-ua-platform from the UA string.
func deriveSecChUaPlatform(userAgent string) string {
	switch {
	case strings.Contains(userAgent, "Macintosh"):
		return `"macOS"`
	case strings.Contains(userAgent, "Linux"):
		return `"Linux"`
	default:
		return `"Windows"`
	}
}

// buildHeaders constructs request headers with optional Shape and API key
// Uses fingerprint data (from cookie bank) for sec-ch-ua headers when available,
// falling back to values derived from the User-Agent string for consistency.
func buildHeaders(shapeHeaders map[string]string, userAgent string, includeAPIKey bool, includeShape bool, fingerprint *cookies.FingerprintData) map[string]string {
	// Try fingerprint headers first (exact from browser)
	secChUa := ""
	secChUaMobile := ""
	secChUaPlatform := ""

	if fingerprint != nil && fingerprint.Headers != nil {
		secChUa = fingerprint.Headers["sec-ch-ua"]
		secChUaMobile = fingerprint.Headers["sec-ch-ua-mobile"]
		secChUaPlatform = fingerprint.Headers["sec-ch-ua-platform"]
	}

	// Derive from UA if fingerprint headers are empty
	if secChUa == "" {
		secChUa = deriveSecChUa(userAgent)
	}
	if secChUaMobile == "" {
		secChUaMobile = "?0"
	}
	if secChUaPlatform == "" {
		secChUaPlatform = deriveSecChUaPlatform(userAgent)
	}

	headers := map[string]string{
		"User-Agent":         userAgent,
		"Accept":             "application/json",
		"Accept-Language":    "en-US,en;q=0.9",
		"Accept-Encoding":   "gzip, deflate, br, zstd",
		"Content-Type":      "application/json",
		"Origin":            "https://www.target.com",
		"priority":          "u=1, i",
		"Referer":           "https://www.target.com/login?client_id=ecom-web-1.0.0&ui_namespace=ui-default&back_button_action=browser&keep_me_signed_in=true&kmsi_default=false&actions=create_session_request_username&signin_amr=true",
		"sec-ch-ua":         secChUa,
		"sec-ch-ua-mobile":  secChUaMobile,
		"sec-ch-ua-platform": secChUaPlatform,
		"sec-fetch-dest":    "empty",
		"sec-fetch-mode":    "cors",
		"sec-fetch-site":    "same-site",
	}

	if includeAPIKey {
		headers["x-api-key"] = GSPAPIKey
	}

	if includeShape && shapeHeaders != nil {
		for key, value := range shapeHeaders {
			headers[key] = value
		}
	}

	return headers
}

// generateTealeafID generates a 32-character random alphanumeric string
func generateTealeafID() string {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_"
	b := make([]byte, 32)
	randomBytes := make([]byte, 32)
	rand.Read(randomBytes)
	for i := range b {
		b[i] = charset[int(randomBytes[i])%len(charset)]
	}
	return string(b)
}

// syncResponseCookiesToGSP copies cookies from www.target.com to gsp.target.com in the jar.
// Responses set Domain=target.com (no leading dot) which the tls-client jar may not match
// for gsp.target.com requests. This ensures login-session and other cookies are forwarded.
func syncResponseCookiesToGSP(client tls_client.HttpClient) {
	targetURL, _ := url.Parse("https://www.target.com")
	gspURL, _ := url.Parse("https://gsp.target.com")
	cookies := client.GetCookies(targetURL)
	if len(cookies) > 0 {
		client.SetCookies(gspURL, cookies)
		var names []string
		for _, c := range cookies {
			names = append(names, c.Name)
		}
		logger.OTPLog("Synced %d cookies to gsp.target.com: %s", len(cookies), strings.Join(names, ", "))
	}
}

// extractAllCookiesFromResponse collects cookies from the response for storage
func extractAllCookiesFromResponse(lastResp *fhttp.Response) []map[string]interface{} {
	var result []map[string]interface{}

	// Extract from the final response Set-Cookie headers
	for _, cookie := range lastResp.Cookies() {
		entry := map[string]interface{}{
			"name":     cookie.Name,
			"value":    cookie.Value,
			"domain":   cookie.Domain,
			"path":     cookie.Path,
			"httpOnly": cookie.HttpOnly,
			"secure":   cookie.Secure,
		}
		if !cookie.Expires.IsZero() {
			entry["expires"] = cookie.Expires.Unix()
		}
		result = append(result, entry)
	}

	return result
}
