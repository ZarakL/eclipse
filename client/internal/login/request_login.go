package login

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"

	"eclipse-gui/internal/checkout"
	"eclipse-gui/internal/proxy"
)

// ShapeGenerator produces Shape security headers for a given proxy and target URL.
// Implemented by internal/shape.SidecarGenerator; used as a CC replacement when the
// local sidecar is available.
// Returns the Shape headers map and a device_info map built from the sidecar's
// randomized browser fingerprint (may be nil if fingerprint was unavailable).
type ShapeGenerator interface {
	GetShape(ctx context.Context, proxyStr, targetURL string) (map[string]string, map[string]interface{}, error)
}

// seedableShapeGenerator is an optional extension of ShapeGenerator implemented
// by SidecarGenerator. When available, getShape uses GetShapeSeeded so that all
// Shape tokens in a login session share the same browser fingerprint (seed-fixed).
// This prevents Target from seeing inconsistent device fingerprints across preauth
// and credential_validations for the same session.
type seedableShapeGenerator interface {
	ShapeGenerator
	GetShapeSeeded(ctx context.Context, proxyStr, targetURL string, seed uint32) (map[string]string, map[string]interface{}, error)
}

// Request-based login flow via ClearCaptcha Shape API.
//
// This file implements the pure-HTTP equivalent of the browser OTP login
// (target_checkout_bot/eclipse-gui/eclipse-gui/controller/otp_browser.go).
// It is a Go port of test_otp_minimal.py (OTP, 4 CC calls) and
// test_password_login_minimal.py (password, 2 CC calls).
//
// The flow persists the same three fields the browser flow does so the
// downstream token-refresh path (source/cookie-farmer/refresh_token_with_cookies_file.js)
// still works: AuthCookies, AllCookies (full-metadata), DeviceFingerprint.

const (
	requestLoginReferer = "https://www.target.com/login?client_id=ecom-web-1.0.0&ui_namespace=ui-default&back_button_action=browser&keep_me_signed_in=true&kmsi_default=false&actions=create_session_signin&signin_amr=true"
	requestLoginUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36"

	// Step 0 URL — the original URL that successfully passes Steps 0-8.
	reqAuthCodesURL = GSPBaseURL + "/gsp/authentications/v1/auth_codes" +
		"?client_id=ecom-web-1.0.0&state=x&redirect_uri=https%3A%2F%2Fwww.target.com%2F" +
		"&assurance_level=M&ui_namespace=ui-default&back_button_action=browser" +
		"&keep_me_signed_in=true&kmsi_default=false&actions=create_session_signin&signin_amr=true"

	// Step 9 URL — short form that returns the 302 with ?code= in the Location header.
	reqAuthCodesURLShort = GSPBaseURL + "/gsp/authentications/v1/auth_codes?client_id=ecom-web-1.0.0"

	reqPreauthURL         = GSPBaseURL + "/gsp/authentications/v1/passwordless_preauthentications"
	reqUsernameURL        = GSPBaseURL + "/gsp/authentications/v1/username_validations?client_id=ecom-web-1.0.0&signin_amr=true"
	reqSecureCodesURL     = GSPBaseURL + "/gsp/authentications/v1/secure_codes_unidentified"
	reqSecureVerifyURL    = GSPBaseURL + "/gsp/authentications/v1/secure_code_verifications"
	reqSessionPreregURL   = GSPBaseURL + "/gsp/authentications/v1/session_passwordless_preregistrations"
	reqSkipPasswordlessURL = GSPBaseURL + "/gsp/authentications/v1/skip_passwordless_registrations"
	reqCredentialURL      = GSPBaseURL + "/gsp/authentications/v1/credential_validations?client_id=ecom-web-1.0.0"
	reqClientTokensURL    = GSPBaseURL + "/gsp/oauth_tokens/v2/client_tokens"
	// reqResetPasswordURL — used when secure_code_verifications returns
	// `{"actions":["reset_password"]}`. ClearCaptcha cannot generate Shape for
	// this URL directly (confirmed via cmd/test-otp-reset/probe.go — all
	// URL/method variants return "Calculation failed"). Target accepts Shape
	// computed for reqPreauthURL on this PUT, so VerifyOTP obtains Shape for
	// reqPreauthURL and sends it here.
	reqResetPasswordURL   = GSPBaseURL + "/gsp/authentications/v2/reset_password"
)

const (
	// maxShapeRetries is how many times we retry a Shape-protected step when
	// ClearCaptcha returns a profile that Target blocks (T83072242).
	// Each retry fetches fresh Shape headers from ClearCaptcha.
	// For Step 1 specifically, we also restart from Step 0 with a fresh session.
	maxShapeRetries = 10
)

// isShapeBlock returns true if the error string indicates a T83072242 Shape block.
func isShapeBlock(err error) bool {
	return err != nil && strings.Contains(err.Error(), "T83072242")
}

// isNetworkError returns true for transient network/timeout errors where the
// request likely never reached Target (or the response was lost). Callers use
// this to retry the POST with the SAME Shape headers — since Target never saw
// them, they're still valid and reusing them saves a ClearCaptcha API call.
func isNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "forcibly closed") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "EOF") ||
		strings.Contains(msg, "i/o timeout") ||
		strings.Contains(msg, "non 200 code") || // proxy CONNECT tunnel failure (e.g. 503)
		strings.Contains(msg, "SSLError") ||
		strings.Contains(msg, "connection refused")
}

// ErrPasswordNeedsOTP is returned by DoPasswordLogin when Target accepts the
// password but requires an email OTP as a second factor ("additional_factor_required"
// with amr=["email"]). The session is stashed in RequestLoginManager.sessions so
// the caller can pivot to the OTP auto-fetch / verify flow without restarting.
var ErrPasswordNeedsOTP = errors.New("password login requires email OTP as second factor")

// sendOTPCode runs the Step-5 CC+POST loop that triggers Target to email an
// OTP to the account. Used by both the pure OTP flow (RequestOTP) and the
// password-with-2FA pivot (DoPasswordLogin). maxShapeRetries on Shape blocks.
//
// Shape headers are reused across network-error retries so we don't burn
// a fresh ClearCaptcha call when Target never saw the previous payload.
// Only Shape-block responses (T83072242) invalidate the cached headers.
func sendOTPCode(ctx context.Context, sess *requestOTPSession, email string) error {
	var lastErr error
	var shape5 *checkout.ShapeAPIResult
	const maxStep5Blocks = 7
	blockCount := 0
	for attempt := 1; attempt <= maxShapeRetries; attempt++ {
		if attempt > 1 {
			if shape5 != nil {
				fmt.Printf("[Request Login]   Step 5 retry %d/%d — reusing same Shape headers (network retry)\n", attempt, maxShapeRetries)
			} else {
				fmt.Printf("[Request Login]   Step 5 retry %d/%d — fresh shape headers\n", attempt, maxShapeRetries)
			}
		}
		if shape5 == nil {
			fmt.Printf("[Request Login] Step 5 → shape for secure_codes_unidentified (attempt %d)\n", attempt)
			s, err := sess.getShape(reqSecureCodesURL)
			if err != nil {
				lastErr = fmt.Errorf("step 5 shape: %w", err)
				continue
			}
			shape5 = s
			// Keep device_info in sync with the sidecar fingerprint for this step.
			if len(shape5.DeviceInfo) > 0 {
				sess.deviceInfo = buildDeviceInfo(shape5.DeviceInfo)
			}
		}
		fmt.Printf("[Request Login] Step 5 → POST secure_codes_unidentified (expect 202) — sends OTP to inbox\n")
		_, err := sess.doJSONPOST(ctx, reqSecureCodesURL, map[string]interface{}{
			"flow":              "otp_signin",
			"email_id":          email,
			"keep_me_signed_in": true,
			"device_info":       sess.deviceInfo,
		}, shape5.ShapeHeaders, 202)
		if isShapeBlock(err) {
			blockCount++
			if blockCount >= maxStep5Blocks {
				return fmt.Errorf("step 5 secure_codes_unidentified: shape blocked %d times, giving up", blockCount)
			}
			fmt.Printf("[Request Login]   Shape BLOCKED (%d/%d) — rotating proxy...\n", blockCount, maxStep5Blocks)
			if rotErr := sess.rotateToRandomProxy(); rotErr != nil {
				fmt.Printf("[Request Login]   proxy rotation failed: %v — continuing with current proxy\n", rotErr)
			}
			shape5 = nil
			lastErr = err
			continue
		}
		if isNetworkError(err) {
			fmt.Printf("[Request Login]   Network error — retrying POST with SAME Shape headers (no new shape call): %v\n", err)
			lastErr = err
			continue
		}
		if err != nil {
			return fmt.Errorf("step 5 secure_codes_unidentified: %w", err)
		}
		return nil
	}
	return fmt.Errorf("step 5 secure_codes_unidentified failed after %d attempts: %w", maxShapeRetries, lastErr)
}

// RequestLoginResult holds the data that must be persisted onto a storage.Account
// after a successful request-based login. Field shapes match controller/manager.go:4855-4868.
type RequestLoginResult struct {
	AccessToken  string
	RefreshToken string
	IDToken      string
	VisitorID    string
	ExpiresIn    int
	AllCookies   []map[string]interface{} // full-metadata cookies from the whole flow
	DeviceInfo   map[string]interface{}   // from ClearCaptcha first call, stringified values

	// NewPassword is non-empty iff Target forced a password reset during
	// VerifyOTP (secure_code_verifications returned actions:["reset_password"]).
	// Callers MUST overwrite account.Password with this value — the old stored
	// password is now invalid at Target and subsequent password-based logins
	// will fail until the account record is updated.
	NewPassword string
}

// RequestLoginManager holds in-memory state for pending OTP sessions between
// the RequestOTP (steps 0-5) and VerifyOTP (steps 6-10) calls.
// maxConcurrentShapeCalls is the measured safe limit for simultaneous
// ClearCaptcha shape_cheap solves. Above this the API returns 500-Fail instantly.
const maxConcurrentShapeCalls = 6

type RequestLoginManager struct {
	mu        sync.Mutex
	sessions  map[string]*requestOTPSession
	shapeSem  chan struct{}    // token bucket — each CC call must hold one slot
	LoginPool *LoginShapePool // if non-nil, drain tokens instead of CC calls
}

// StatusFunc is an optional callback for reporting login progress to the UI.
type StatusFunc func(status string)

type requestOTPSession struct {
	ctx              context.Context // scoped to the login attempt — cancellation propagates to Shape HTTP calls
	email            string
	proxy            string
	proxies          []string // full proxy list — used for mid-session rotation on Shape block at steps 5/6
	apiKey           string
	state            int64 // unix-ms timestamp for OAuth state param
	client           tls_client.HttpClient
	cookieAcc        map[string]*fhttp.Cookie // accumulator keyed by domain+\x00+name
	cookieAccMu      sync.Mutex
	deviceInfo       map[string]interface{}
	createdAt        time.Time
	onStatus         StatusFunc           // optional UI status callback
	getActiveProxies func() []string      // returns proxies in use by other concurrent sessions
	shapeSem         chan struct{}         // shared across all sessions — caps concurrent CC calls
	// Pre-drained login shape tokens (nil when using CC). Drained once at the
	// start of RequestOTP and consumed across steps 1 (idx=0), 5 (idx=1), 6 (idx=2).
	loginTokens   []*LoginShapeToken
	loginTokenIdx int
	// shapeGen, when non-nil, generates headers via the local sidecar instead of CC.
	shapeGen  ShapeGenerator
	shapeSeed uint32 // fixed fingerprint seed for sidecar sessions; ensures consistent
	// device_info across preauth and credential_validations within one session.
}

// NewRequestLoginManager creates an empty manager.
func NewRequestLoginManager() *RequestLoginManager {
	sem := make(chan struct{}, maxConcurrentShapeCalls)
	for i := 0; i < maxConcurrentShapeCalls; i++ {
		sem <- struct{}{}
	}
	return &RequestLoginManager{
		sessions: make(map[string]*requestOTPSession),
		shapeSem: sem,
	}
}

// activeProxies returns the proxy currently in use by each live session.
func (m *RequestLoginManager) activeProxies() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]string, 0, len(m.sessions))
	for _, sess := range m.sessions {
		if sess.proxy != "" {
			result = append(result, sess.proxy)
		}
	}
	return result
}

// pickProxy returns a random proxy from the list.
func emitStatus(fn StatusFunc, status string) {
	if fn != nil {
		fn(status)
	}
}

// pickProxy selects a random proxy, skipping any in avoid if possible.
func pickProxy(proxies []string, avoid ...string) string {
	if len(avoid) == 0 {
		if len(proxies) == 1 {
			return proxies[0]
		}
		return proxies[rand.Intn(len(proxies))]
	}
	avoidSet := make(map[string]bool, len(avoid))
	for _, p := range avoid {
		avoidSet[p] = true
	}
	candidates := make([]string, 0, len(proxies))
	for _, p := range proxies {
		if !avoidSet[p] {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return proxies[rand.Intn(len(proxies))]
	}
	return candidates[rand.Intn(len(candidates))]
}

// pickDifferentProxy returns a random proxy from the list that is not current
// and not in the avoid set. Falls back gracefully if the list is exhausted.
func pickDifferentProxy(proxies []string, current string, avoid ...string) string {
	avoidSet := map[string]bool{current: true}
	for _, p := range avoid {
		avoidSet[p] = true
	}
	others := make([]string, 0, len(proxies))
	for _, p := range proxies {
		if !avoidSet[p] {
			others = append(others, p)
		}
	}
	if len(others) == 0 {
		return current
	}
	return others[rand.Intn(len(others))]
}

// DoPasswordLogin runs the password flow with retry logic on Shape-protected steps.
// accountID is used to stash the session if Target returns "additional_factor_required"
// after Step 2 — the caller can then resume via VerifyOTP once the email code arrives.
// gen, when non-nil, generates Shape headers via the local sidecar instead of CC.
func (m *RequestLoginManager) DoPasswordLogin(ctx context.Context, accountID, email, password string, proxies []string, apiKey string, gen ShapeGenerator, onStatus StatusFunc) (*RequestLoginResult, error) {
	mode := "CC"
	if m.LoginPool != nil {
		mode = "pool"
	} else if gen != nil {
		mode = "sidecar"
	}
	fmt.Printf("[Request Login] ═══ PASSWORD LOGIN START — %s (shape=%s) ═══\n", email, mode)
	fmt.Printf("[Request Login]   proxies: %d available, max retries: %d\n", len(proxies), maxShapeRetries)

	var sess *requestOTPSession
	var resp *fhttp.Response
	var lastPasswordErr error

	// OuterPassword restarts from Step 0 (fresh session+proxy) on any Shape block
	// at step 1 or step 2.
OuterPassword:
	for outerAttempt := 1; outerAttempt <= maxShapeRetries; outerAttempt++ {
		proxyStr := pickProxy(proxies, m.activeProxies()...)
		if outerAttempt > 1 {
			emitStatus(onStatus, fmt.Sprintf("restarting session (retry %d)...", outerAttempt))
			fmt.Printf("[Request Login]   Outer retry %d/%d — fresh session+proxy (Shape block at step 1 or 2)\n", outerAttempt, maxShapeRetries)
		} else if m.LoginPool == nil {
			emitStatus(onStatus, "getting shape...")
		}
		fmt.Printf("[Request Login]   using proxy: %s\n", maskProxy(proxyStr))
		var sessErr error
		sess, sessErr = newRequestSession(ctx, email, proxyStr, apiKey, gen != nil)
		if sessErr != nil {
			return nil, sessErr
		}
		sess.proxies = proxies
		sess.getActiveProxies = m.activeProxies
		sess.shapeSem = m.shapeSem
		sess.shapeGen = gen

		// Pool mode: drain 3 tokens upfront (preauth + credential_validations + secure_codes).
		// Falls back to ClearCaptcha for any step that exhausts the drained set.
		if m.LoginPool != nil {
			if outerAttempt == 1 {
				emitStatus(onStatus, "waiting for login shape token...")
			}
			fmt.Printf("[Request Login]   [Pool] draining 3 login shape tokens (outer attempt %d)...\n", outerAttempt)
			poolTokens, drainErr := m.LoginPool.DrainN(ctx, 3)
			if drainErr != nil {
				return nil, fmt.Errorf("login shape pool drain: %w", drainErr)
			}
			sess.loginTokens = poolTokens
			sess.loginTokenIdx = 0
			fmt.Printf("[Request Login]   [Pool] drained 3 tokens (pool remaining: %d)\n", m.LoginPool.Len())
			// Align session proxy with the proxy Camoufox used to harvest these tokens.
			if len(poolTokens) > 0 && poolTokens[0].ProxyFull != "" {
				if proxyURLStr, err := proxy.ConvertToHTTPFormat(poolTokens[0].ProxyFull); err == nil {
					_ = sess.client.SetProxy(proxyURLStr)
					sess.proxy = poolTokens[0].ProxyFull
					fmt.Printf("[Request Login]   [Pool] aligned to harvested proxy: %s\n", maskProxy(poolTokens[0].ProxyFull))
				}
			}
		}

		// Step 0: GET auth_codes (no Shape) — network errors restart outer loop with fresh proxy.
		fmt.Printf("[Request Login] Step 0 → GET auth_codes (attempt %d)\n", outerAttempt)
		if err := sess.doAuthCodesGET(ctx); err != nil {
			if isNetworkError(err) {
				fmt.Printf("[Request Login]   Step 0 network error — retrying with new proxy: %v\n", err)
				lastPasswordErr = fmt.Errorf("step 0 auth_codes: %w", err)
				continue OuterPassword
			}
			return nil, fmt.Errorf("step 0 auth_codes: %w", err)
		}

		// Step 1: POST preauth (Shape) — Shape block behaviour differs by mode:
		//   • CC/pool mode: restart full session from step 0 (token was burned).
		//   • Sidecar mode: cred_val can succeed even when preauth T83072242, so
		//     just log the block and fall through to step 2 with fresh deviceInfo.
		fmt.Printf("[Request Login] Step 1 → shape for preauth (attempt %d)\n", outerAttempt)
		shape1, ccErr1 := sess.getShape(reqPreauthURL)
		if ccErr1 != nil {
			lastPasswordErr = fmt.Errorf("step 1 shape: %w", ccErr1)
			continue OuterPassword
		}
		sess.deviceInfo = buildDeviceInfo(shape1.DeviceInfo)
		logDeviceInfo(sess.deviceInfo)
		fmt.Printf("[Request Login] Step 1 → POST preauth (expect 200)\n")
		_, postErr1 := sess.doJSONPOST(ctx, reqPreauthURL, map[string]interface{}{
			"device_info": sess.deviceInfo,
		}, shape1.ShapeHeaders, 200)
		if isShapeBlock(postErr1) {
			if gen != nil {
				// Sidecar mode: preauth T83072242 does NOT invalidate the session.
				// Proceed to step 2; a fresh cred_val shape token can still pass.
				fmt.Printf("[Request Login]   Step 1 Shape BLOCKED (sidecar mode) — continuing to step 2 with fresh token\n")
			} else {
				fmt.Printf("[Request Login]   Shape BLOCKED — retrying with new profile...\n")
				lastPasswordErr = postErr1
				continue OuterPassword
			}
		} else if postErr1 != nil {
			return nil, fmt.Errorf("step 1 preauth: %w", postErr1)
		} else {
			fmt.Printf("[Request Login]   *** Step 1 PASSED on attempt %d ***\n", outerAttempt)
		}

		// Step 2: POST credential_validations.
		// Shape block → restart full session from step 0 (continue OuterPassword).
		// Network error → reuse same Shape headers (no extra shape call).
		// Sidecar mode: retry inner loop on block; rotate proxy every 3 consecutive
		// blocks to escape flagged IPs; up to 15 inner attempts.
		var shape2 *checkout.ShapeAPIResult
		step2Limit := maxShapeRetries
		if gen != nil {
			step2Limit = 15
		}
		var consecutiveStep2Blocks int
		for step2Attempt := 1; step2Attempt <= step2Limit; step2Attempt++ {
			if step2Attempt > 1 {
				if shape2 != nil {
					fmt.Printf("[Request Login]   Step 2 retry %d/%d — reusing same Shape headers (network retry)\n", step2Attempt, step2Limit)
				} else {
					fmt.Printf("[Request Login]   Step 2 retry %d/%d — fresh shape headers\n", step2Attempt, step2Limit)
				}
			}
			emitStatus(onStatus, "validating credentials...")
			if shape2 == nil {
				fmt.Printf("[Request Login] Step 2 → shape for credential_validations (attempt %d)\n", step2Attempt)
				s, ccErr2 := sess.getShape(reqCredentialURL)
				if ccErr2 != nil {
					lastPasswordErr = fmt.Errorf("step 2 shape: %w", ccErr2)
					continue
				}
				shape2 = s
				// Sync device_info to match each new sidecar Shape token so the POST
				// body fingerprint stays consistent with the Shape headers.
				if gen != nil && len(shape2.DeviceInfo) > 0 {
					sess.deviceInfo = buildDeviceInfo(shape2.DeviceInfo)
				}
			}
			fmt.Printf("[Request Login] Step 2 → POST credential_validations (expect 202)\n")
			var postErr2 error
			resp, postErr2 = sess.doJSONPOST(ctx, reqCredentialURL, map[string]interface{}{
				"username":          email,
				"password":          password,
				"keep_me_signed_in": true,
				"device_info":       sess.deviceInfo,
			}, shape2.ShapeHeaders, 202)
			if isShapeBlock(postErr2) {
				if gen != nil {
					consecutiveStep2Blocks++
					fmt.Printf("[Request Login]   Step 2 Shape BLOCKED (sidecar mode) — fetching fresh token (retry %d/%d)\n", step2Attempt, step2Limit)
					if consecutiveStep2Blocks%3 == 0 {
						fmt.Printf("[Request Login]   %d consecutive blocks — rotating proxy\n", consecutiveStep2Blocks)
						if rotErr := sess.rotateToRandomProxy(); rotErr != nil {
							fmt.Printf("[Request Login]   proxy rotation failed: %v — continuing\n", rotErr)
						}
					}
					shape2 = nil
					lastPasswordErr = postErr2
					continue
				}
				fmt.Printf("[Request Login]   Shape BLOCKED at step 2 — restarting from step 0 with new proxy...\n")
				lastPasswordErr = postErr2
				continue OuterPassword
			}
			consecutiveStep2Blocks = 0
			if isNetworkError(postErr2) {
				fmt.Printf("[Request Login]   Network error — retrying POST with SAME Shape headers (no new shape call): %v\n", postErr2)
				lastPasswordErr = postErr2
				continue
			}
			if postErr2 != nil {
				return nil, fmt.Errorf("step 2 credential_validations: %w", postErr2)
			}
			lastPasswordErr = nil
			break OuterPassword
		}
		// Exhausted step 2 inner retries.
		if lastPasswordErr == nil {
			lastPasswordErr = fmt.Errorf("step 2 credential_validations exhausted %d attempts", step2Limit)
		}
		if gen != nil {
			// Sidecar: inner retries (with proxy rotation) all shape-blocked — escalate to
			// a completely fresh outer session with a new proxy.
			fmt.Printf("[Request Login]   Step 2 inner exhausted all %d sidecar retries — restarting outer session\n", step2Limit)
			continue OuterPassword
		}
		return nil, fmt.Errorf("step 2 credential_validations failed: %w", lastPasswordErr)
	}
	if lastPasswordErr != nil {
		return nil, fmt.Errorf("password login failed after %d session attempts: %w", maxShapeRetries, lastPasswordErr)
	}

	// Parse Step 2's 202 response body to determine the post-password state.
	// Target returns one of several action shapes:
	//   {"actions":["mobile_capture"], ...}           → session fully authenticated, continue to Step 3
	//   {"actions":["additional_factor_required"], "amr":["email"], ...} → 2FA required, pivot to OTP flow
	//   {"actions":[], ...} or no actions key          → treat as fully authenticated (legacy)
	var step2Body struct {
		Actions []string `json:"actions"`
		AMR     []string `json:"amr"`
	}
	rawStep2, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	_ = json.Unmarshal(rawStep2, &step2Body)

	// Detect 2FA pivot
	needsOTP := false
	for _, a := range step2Body.Actions {
		if a == "additional_factor_required" {
			needsOTP = true
			break
		}
	}
	if needsOTP {
		// Verify the second factor is email (we only support email auto-fetch).
		hasEmail := false
		for _, m := range step2Body.AMR {
			if m == "email" {
				hasEmail = true
				break
			}
		}
		if !hasEmail {
			return nil, fmt.Errorf("step 2 requires 2FA via unsupported method (amr=%v) — email OTP not available", step2Body.AMR)
		}

		fmt.Printf("[Request Login]   Password accepted — 2FA required (amr=email). Pivoting to OTP send...\n")
		emitStatus(onStatus, "password ok — sending 2FA OTP...")

		// Step 5: send the OTP email using the same path the OTP flow uses.
		if err := sendOTPCode(ctx, sess, email); err != nil {
			return nil, err
		}

		// Stash the session so VerifyOTP can pick it up when the code arrives.
		m.mu.Lock()
		delete(m.sessions, accountID)
		m.sessions[accountID] = sess
		m.mu.Unlock()

		emitStatus(onStatus, "waiting for code...")
		fmt.Printf("[Request Login] Password+2FA: OTP sent, session stashed for VerifyOTP\n")
		return nil, ErrPasswordNeedsOTP
	}

	// Sanity check: log any unknown actions so future Target additions are visible.
	for _, a := range step2Body.Actions {
		if a != "mobile_capture" && a != "additional_factor_required" {
			fmt.Printf("[Request Login]   ⚠️  Step 2 returned unknown action %q — proceeding as if authenticated\n", a)
		}
	}

	// Step 3 (password flow): capture authorization code from 302 Location
	fmt.Printf("[Request Login] Step 3 → GET auth_codes (capture code from 302)\n")
	authCode, err := sess.captureAuthCode(ctx)
	if err != nil {
		return nil, fmt.Errorf("step 3 capture code: %w", err)
	}

	// Step 4: exchange authorization code for ecom.med tokens
	fmt.Printf("[Request Login] Step 4 → POST client_tokens (grant_type=authorization_code)\n")
	resp, err = sess.exchangeAuthCode(ctx, authCode)
	if err != nil {
		return nil, fmt.Errorf("step 4 client_tokens: %w", err)
	}

	result, err := sess.buildResult(resp)
	if err != nil {
		return nil, err
	}
	logFinalResult(result)
	fmt.Printf("[Request Login] ═══ PASSWORD LOGIN COMPLETE ═══\n")
	return result, nil
}

// RequestOTP runs steps 0-2 of the OTP flow: auth_codes → username_validations → secure_codes.
// Preauth is skipped entirely — username_validations and secure_codes pass without it.
// Shape blocks at either step trigger proxy rotation rather than a full session restart.
func (m *RequestLoginManager) RequestOTP(ctx context.Context, accountID, email string, proxies []string, apiKey string, gen ShapeGenerator, onStatus StatusFunc) error {
	fmt.Printf("[Request Login] ═══ OTP LOGIN START — %s ═══\n", email)
	fmt.Printf("[Request Login]   proxies: %d available, max retries: %d\n", len(proxies), maxShapeRetries)

	proxyStr := pickProxy(proxies, m.activeProxies()...)
	fmt.Printf("[Request Login]   using proxy: %s\n", maskProxy(proxyStr))

	mode := "CC"
	if m.LoginPool != nil {
		mode = "pool"
	} else if gen != nil {
		mode = "sidecar"
	}
	emitStatus(onStatus, "getting shape ("+mode+")...")

	sess, sessErr := newRequestSession(ctx, email, proxyStr, apiKey, gen != nil)
	if sessErr != nil {
		return sessErr
	}
	sess.proxies = proxies
	sess.getActiveProxies = m.activeProxies
	sess.shapeSem = m.shapeSem
	sess.shapeGen = gen
	sess.deviceInfo = defaultDeviceInfo()
	logDeviceInfo(sess.deviceInfo)

	// Pool mode: drain 3 tokens upfront so getShape() consumes them instead of CC.
	// Steps 1/5 use tokens 0/1 here; step 6 (VerifyOTP) uses token 2 via the stashed session.
	if m.LoginPool != nil {
		emitStatus(onStatus, "waiting for login shape token...")
		fmt.Printf("[Request Login]   [Pool] draining 3 login shape tokens...\n")
		tokens, drainErr := m.LoginPool.DrainN(ctx, 3)
		if drainErr != nil {
			return fmt.Errorf("login shape pool drain: %w", drainErr)
		}
		sess.loginTokens = tokens
		sess.loginTokenIdx = 0
		fmt.Printf("[Request Login]   [Pool] drained 3 tokens (pool remaining: %d)\n", m.LoginPool.Len())
		// Align session proxy with the proxy Camoufox used to harvest these tokens
		// so Shape sees the same IP in both the token's fingerprint and this request.
		if len(tokens) > 0 && tokens[0].ProxyFull != "" {
			if proxyURLStr, err := proxy.ConvertToHTTPFormat(tokens[0].ProxyFull); err == nil {
				_ = sess.client.SetProxy(proxyURLStr)
				sess.proxy = tokens[0].ProxyFull
				fmt.Printf("[Request Login]   [Pool] aligned to harvested proxy: %s\n", maskProxy(tokens[0].ProxyFull))
			}
		}
	}

	// Step 0: GET auth_codes — seeds session cookies (accessToken, idToken, _pxhd, etc.)
	// Retry up to 3 times on proxy/network errors, rotating to a fresh proxy each time.
	const maxStep0Retries = 3
	for step0Attempt := 1; ; step0Attempt++ {
		fmt.Printf("[Request Login] Step 0 → GET auth_codes (attempt %d)\n", step0Attempt)
		err := sess.doAuthCodesGET(ctx)
		if err == nil {
			break
		}
		if isNetworkError(err) && step0Attempt < maxStep0Retries {
			fmt.Printf("[Request Login]   Step 0 network error — rotating proxy (attempt %d/%d): %v\n", step0Attempt, maxStep0Retries, err)
			_ = sess.rotateToRandomProxy()
			continue
		}
		return fmt.Errorf("step 0 auth_codes: %w", err)
	}

	// Step 1: POST username_validations — proxy rotate on Shape block, reuse headers on network error.
	var lastErr error
	var shape1 *checkout.ShapeAPIResult
	const maxUserValBlocks = 7
	blockCount := 0
	userValOK := false

	for attempt := 1; attempt <= maxShapeRetries; attempt++ {
		if attempt > 1 {
			if shape1 != nil {
				fmt.Printf("[Request Login]   Step 1 retry %d/%d — reusing same Shape headers (network retry)\n", attempt, maxShapeRetries)
			} else {
				fmt.Printf("[Request Login]   Step 1 retry %d/%d — fresh shape headers\n", attempt, maxShapeRetries)
			}
		}
		if shape1 == nil {
			fmt.Printf("[Request Login] Step 1 → shape for username_validations (attempt %d)\n", attempt)
			s, ccErr := sess.getShape(reqUsernameURL)
			if ccErr != nil {
				lastErr = fmt.Errorf("step 1 shape: %w", ccErr)
				if errors.Is(ccErr, context.Canceled) || errors.Is(ccErr, context.DeadlineExceeded) {
					break
				}
				continue
			}
			shape1 = s
			// Sync device_info to the sidecar fingerprint (or CC device_info)
			// so the POST body fingerprint matches the Shape token for this step.
			if len(shape1.DeviceInfo) > 0 {
				sess.deviceInfo = buildDeviceInfo(shape1.DeviceInfo)
			}
		}
		fmt.Printf("[Request Login] Step 1 → POST username_validations (expect 202)\n")
		_, postErr := sess.doJSONPOST(ctx, reqUsernameURL, map[string]interface{}{
			"username":    email,
			"device_info": sess.deviceInfo,
		}, shape1.ShapeHeaders, 202)
		if isShapeBlock(postErr) {
			blockCount++
			if blockCount >= maxUserValBlocks {
				return fmt.Errorf("step 1 username_validations: shape blocked %d times, giving up", blockCount)
			}
			fmt.Printf("[Request Login]   Shape BLOCKED (%d/%d) — rotating proxy...\n", blockCount, maxUserValBlocks)
			if rotErr := sess.rotateToRandomProxy(); rotErr != nil {
				fmt.Printf("[Request Login]   proxy rotation failed: %v — continuing with current proxy\n", rotErr)
			}
			shape1 = nil
			lastErr = postErr
			continue
		}
		if isNetworkError(postErr) {
			fmt.Printf("[Request Login]   Network error — rotating proxy, retrying POST with SAME Shape headers: %v\n", postErr)
			if rotErr := sess.rotateToRandomProxy(); rotErr != nil {
				fmt.Printf("[Request Login]   proxy rotation failed: %v — continuing with current proxy\n", rotErr)
			}
			lastErr = postErr
			continue
		}
		if postErr != nil {
			return fmt.Errorf("step 1 username_validations: %w", postErr)
		}
		userValOK = true
		break
	}

	if !userValOK {
		if lastErr != nil {
			return fmt.Errorf("step 1 username_validations failed after %d attempts: %w", maxShapeRetries, lastErr)
		}
		return fmt.Errorf("step 1 username_validations failed after %d attempts", maxShapeRetries)
	}

	emitStatus(onStatus, "sending OTP...")
	if err := sendOTPCode(ctx, sess, email); err != nil {
		return err
	}

	emitStatus(onStatus, "waiting for code...")
	fmt.Printf("[Request Login] OTP send complete — waiting for code via IMAP or manual entry\n")

	// Store session for VerifyOTP
	m.mu.Lock()
	delete(m.sessions, accountID)
	m.sessions[accountID] = sess
	m.mu.Unlock()

	return nil
}

// VerifyOTP runs steps 6-10 for a previously-stored OTP session.
func (m *RequestLoginManager) VerifyOTP(ctx context.Context, accountID, code string) (*RequestLoginResult, error) {
	fmt.Printf("[Request Login] ═══ VERIFY OTP START — account=%s code=%s ═══\n", accountID, code)
	m.mu.Lock()
	sess, ok := m.sessions[accountID]
	if ok {
		delete(m.sessions, accountID)
	}
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("no pending request-OTP session for this account")
	}

	// Step 6: POST secure_code_verifications (Shape CC) — retry only CC+POST
	// Shape block → nil shape6 so next iteration fetches fresh CC.
	// Network error → keep shape6 set so next iteration reuses it. The OTP
	// code (`code` param closed over from VerifyOTP's args) is unchanged
	// across retries — if the first POST never reached Target, the code is
	// still unconsumed and valid.
	var step6Err error
	var shape6 *checkout.ShapeAPIResult
	var step6RespBody []byte
	const maxStep6Blocks = 7
	step6BlockCount := 0
	for attempt := 1; attempt <= maxShapeRetries; attempt++ {
		if attempt > 1 {
			if shape6 != nil {
				fmt.Printf("[Request Login]   Step 6 retry %d/%d — reusing same Shape headers (network retry, same OTP code)\n", attempt, maxShapeRetries)
			} else {
				fmt.Printf("[Request Login]   Step 6 retry %d/%d — fresh shape headers\n", attempt, maxShapeRetries)
			}
		}
		if shape6 == nil {
			fmt.Printf("[Request Login] Step 6 → shape for secure_code_verifications (attempt %d)\n", attempt)
			s, err := sess.getShape(reqSecureVerifyURL)
			if err != nil {
				step6Err = fmt.Errorf("step 6 shape: %w", err)
				continue
			}
			shape6 = s
			if len(shape6.DeviceInfo) > 0 {
				sess.deviceInfo = buildDeviceInfo(shape6.DeviceInfo)
			}
		}
		fmt.Printf("[Request Login] Step 6 → POST secure_code_verifications (expect 200)\n")
		resp, err := sess.doJSONPOST(ctx, reqSecureVerifyURL, map[string]interface{}{
			"code":        code,
			"device_info": sess.deviceInfo,
		}, shape6.ShapeHeaders, 200)
		if isShapeBlock(err) {
			step6BlockCount++
			if step6BlockCount >= maxStep6Blocks {
				return nil, fmt.Errorf("step 6 secure_code_verifications: shape blocked %d times, giving up", step6BlockCount)
			}
			fmt.Printf("[Request Login]   Shape BLOCKED (%d/%d) — rotating proxy...\n", step6BlockCount, maxStep6Blocks)
			if rotErr := sess.rotateToRandomProxy(); rotErr != nil {
				fmt.Printf("[Request Login]   proxy rotation failed: %v — continuing with current proxy\n", rotErr)
			}
			shape6 = nil
			step6Err = err
			continue
		}
		if isNetworkError(err) {
			fmt.Printf("[Request Login]   Network error — retrying POST with SAME Shape headers (no new shape call): %v\n", err)
			step6Err = err
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("step 6 secure_code_verifications: %w", err)
		}
		// Drain body for action parsing below.
		if resp != nil {
			step6RespBody, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
		}
		step6Err = nil
		break
	}
	if step6Err != nil {
		return nil, fmt.Errorf("step 6 secure_code_verifications failed after %d attempts: %w", maxShapeRetries, step6Err)
	}

	// Step 6.5: reset_password branch — parse step 6 response for the `actions`
	// array. If Target demands a password reset (observed when an account has
	// been password-flagged server-side), issue a PUT /v2/reset_password
	// before continuing. ClearCaptcha cannot generate Shape for reset_password
	// itself; Target accepts Shape generated for /v1/passwordless_preauthentications
	// (verified empirically via cmd/test-otp-reset). Without this step, the
	// final GET auth_codes (step 9) returns no `code=` query param because
	// Target's auth state is stuck waiting for the reset.
	var newPassword string
	if len(step6RespBody) > 0 {
		var step6JSON struct {
			Actions []string `json:"actions"`
			Flow    string   `json:"flow"`
		}
		_ = json.Unmarshal(step6RespBody, &step6JSON)
		needsReset := false
		for _, a := range step6JSON.Actions {
			if a == "reset_password" {
				needsReset = true
				break
			}
		}
		if needsReset {
			fmt.Printf("[Request Login] Step 6.5 → reset_password REQUIRED (actions=%v flow=%s)\n", step6JSON.Actions, step6JSON.Flow)
			pw, err := doResetPassword(ctx, sess)
			if err != nil {
				return nil, fmt.Errorf("step 6.5 reset_password: %w", err)
			}
			newPassword = pw
			fmt.Printf("[Request Login] Step 6.5 ← reset_password OK (new password will be returned on RequestLoginResult.NewPassword)\n")
		}
	}

	// Step 7: POST session_passwordless_preregistrations (no Shape)
	fmt.Printf("[Request Login] Step 7 → POST session_passwordless_preregistrations (no Shape)\n")
	if _, err := sess.doJSONPOSTNoShape(ctx, reqSessionPreregURL, map[string]interface{}{}, 200); err != nil {
		return nil, fmt.Errorf("step 7 session_prereg: %w", err)
	}

	// Step 8: POST skip_passwordless_registrations (no Shape)
	fmt.Printf("[Request Login] Step 8 → POST skip_passwordless_registrations (no Shape)\n")
	if _, err := sess.doJSONPOSTNoShape(ctx, reqSkipPasswordlessURL, map[string]interface{}{}, 200); err != nil {
		return nil, fmt.Errorf("step 8 skip_passwordless: %w", err)
	}

	// Step 9: GET auth_codes — capture authorization code from 302 Location
	fmt.Printf("[Request Login] Step 9 → GET auth_codes (capture code from 302)\n")
	authCode, err := sess.captureAuthCode(ctx)
	if err != nil {
		return nil, fmt.Errorf("step 9 capture code: %w", err)
	}

	// Step 10: POST client_tokens — exchange authorization code for ecom.med tokens
	fmt.Printf("[Request Login] Step 10 → POST client_tokens (grant_type=authorization_code)\n")
	resp, err := sess.exchangeAuthCode(ctx, authCode)
	if err != nil {
		return nil, fmt.Errorf("step 10 client_tokens: %w", err)
	}

	result, err := sess.buildResult(resp)
	if err != nil {
		return nil, err
	}
	result.NewPassword = newPassword
	logFinalResult(result)
	fmt.Printf("[Request Login] ═══ VERIFY OTP COMPLETE ═══\n")
	return result, nil
}

// doResetPassword generates a random policy-compliant password and PUTs it to
// /v2/reset_password. Uses Shape headers computed for /v1/passwordless_preauthentications
// — see comment on reqResetPasswordURL for why. Retries on Shape-block with a
// fresh CC call (matching step 6's retry shape). Returns the new password so
// the caller can persist it onto the account record.
func doResetPassword(ctx context.Context, sess *requestOTPSession) (string, error) {
	password, err := generateResetPassword()
	if err != nil {
		return "", fmt.Errorf("generate password: %w", err)
	}
	body := map[string]interface{}{
		"device_info": sess.deviceInfo,
		"password":    password,
	}

	var lastErr error
	var shape *checkout.ShapeAPIResult
	for attempt := 1; attempt <= maxShapeRetries; attempt++ {
		if attempt > 1 {
			if shape != nil {
				fmt.Printf("[Request Login]   Step 6.5 retry %d/%d — reusing same Shape headers (network retry)\n", attempt, maxShapeRetries)
			} else {
				fmt.Printf("[Request Login]   Step 6.5 retry %d/%d — fresh shape headers\n", attempt, maxShapeRetries)
			}
		}
		if shape == nil {
			fmt.Printf("[Request Login] Step 6.5 → shape for passwordless_preauthentications (proxy for reset_password, attempt %d)\n", attempt)
			s, err := sess.getShape(reqPreauthURL)
			if err != nil {
				lastErr = fmt.Errorf("step 6.5 shape: %w", err)
				continue
			}
			shape = s
		}
		fmt.Printf("[Request Login] Step 6.5 → PUT reset_password (expect 202)\n")
		_, err := sess.doJSONPUT(ctx, reqResetPasswordURL, body, shape.ShapeHeaders, 202)
		if isShapeBlock(err) {
			fmt.Printf("[Request Login]   Step 6.5 Shape BLOCKED — fetching fresh shape headers next attempt...\n")
			shape = nil
			lastErr = err
			continue
		}
		if isNetworkError(err) {
			fmt.Printf("[Request Login]   Step 6.5 Network error — retrying PUT with SAME Shape headers: %v\n", err)
			lastErr = err
			continue
		}
		if err != nil {
			return "", err
		}
		return password, nil
	}
	return "", fmt.Errorf("reset_password failed after %d attempts: %w", maxShapeRetries, lastErr)
}

// generateResetPassword returns a 14-char password containing upper, lower,
// digit, and one of '!.@#'. Meets Target's password policy empirically; tweak
// if you see _ERR_INVALID_PASSWORD from the reset_password response.
// Excludes visually ambiguous characters (I, l, 1, 0, O).
func generateResetPassword() (string, error) {
	const (
		upper   = "ABCDEFGHJKLMNPQRSTUVWXYZ"
		lower   = "abcdefghijkmnpqrstuvwxyz"
		digits  = "23456789"
		special = "!.@#"
	)
	buf := make([]byte, 14)
	pools := []string{upper, lower, digits, special}
	// Guarantee one char from each class
	for i, pool := range pools {
		n, err := cryptoIntn(len(pool))
		if err != nil {
			return "", err
		}
		buf[i] = pool[n]
	}
	all := upper + lower + digits + special
	for i := len(pools); i < len(buf); i++ {
		n, err := cryptoIntn(len(all))
		if err != nil {
			return "", err
		}
		buf[i] = all[n]
	}
	// Shuffle so the guaranteed-class chars aren't all at the start
	for i := len(buf) - 1; i > 0; i-- {
		j, err := cryptoIntn(i + 1)
		if err != nil {
			return "", err
		}
		buf[i], buf[j] = buf[j], buf[i]
	}
	return string(buf), nil
}

func cryptoIntn(n int) (int, error) {
	if n <= 0 {
		return 0, nil
	}
	b := make([]byte, 4)
	if _, err := cryptorand.Read(b); err != nil {
		return 0, err
	}
	return int(uint32(b[0])|uint32(b[1])<<8|uint32(b[2])<<16|uint32(b[3])<<24) % n, nil
}

// CancelOTP drops a stored session for the given accountID.
func (m *RequestLoginManager) CancelOTP(accountID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[accountID]; !ok {
		return fmt.Errorf("no pending request-OTP session for this account")
	}
	delete(m.sessions, accountID)
	return nil
}

// ---------- session helpers ----------

func newRequestSession(ctx context.Context, email, proxyStr, apiKey string, useChrome bool) (*requestOTPSession, error) {
	jar := tls_client.NewCookieJar()

	now := time.Now()
	sess := &requestOTPSession{
		ctx:       ctx,
		email:     email,
		proxy:     proxyStr,
		apiKey:    apiKey,
		state:     now.UnixMilli(), // matches browser's state=<timestamp-ms>
		cookieAcc: make(map[string]*fhttp.Cookie),
		createdAt: now,
	}

	tlsProfile := profiles.ClientProfile(profiles.Firefox_147)
	if useChrome {
		// Sidecar generates Chrome 136 Shape headers — TLS fingerprint must match Chrome
		// or Shape immediately detects the browser identity mismatch and blocks (T83072242).
		tlsProfile = profiles.Chrome_133

		// Generate a fixed fingerprint seed for this session so all sidecar Shape
		// calls use the same GPU/screen/canvas. Preauth and credential_validations
		// must present the same device fingerprint or Target's backend flags the mismatch.
		var seedBuf [4]byte
		_, _ = cryptorand.Read(seedBuf[:])
		sess.shapeSeed = uint32(seedBuf[0]) | uint32(seedBuf[1])<<8 | uint32(seedBuf[2])<<16 | uint32(seedBuf[3])<<24
	}
	opts := []tls_client.HttpClientOption{
		tls_client.WithClientProfile(tlsProfile),
		tls_client.WithTimeoutSeconds(60),
		tls_client.WithCookieJar(jar),
		tls_client.WithInsecureSkipVerify(),
		tls_client.WithCustomRedirectFunc(func(req *fhttp.Request, via []*fhttp.Request) error {
			// Capture cookies from intermediate 3xx responses too — they carry
			// login-session, TealeafAkaSid, etc. that we need in AllCookies.
			if len(via) > 0 {
				last := via[len(via)-1].Response
				if last != nil {
					sess.recordCookies(last)
				}
			}
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			return nil
		}),
	}
	if proxyStr != "" && proxyStr != "localhost" {
		proxyURLStr, err := proxy.ConvertToHTTPFormat(proxyStr)
		if err != nil {
			return nil, fmt.Errorf("parse proxy: %w", err)
		}
		opts = append(opts, tls_client.WithProxyUrl(proxyURLStr))
	}
	tlsClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
	if err != nil {
		return nil, fmt.Errorf("build tls client: %w", err)
	}
	sess.client = tlsClient

	return sess, nil
}

// maxBusyRetries is how many times we retry when ClearCaptcha returns
// "Generator is busy" — this happens when multiple logins hit CC simultaneously.
const maxBusyRetries = 20

// rotateToRandomProxy picks a different proxy from s.proxies and rebuilds the
// session's HTTP transport to route through it. Used on mid-session Shape blocks
// at steps 5/6 where restarting from step 0 would waste a live OTP code.
func (s *requestOTPSession) rotateToRandomProxy() error {
	var avoid []string
	if s.getActiveProxies != nil {
		avoid = s.getActiveProxies()
	}
	newProxyStr := pickDifferentProxy(s.proxies, s.proxy, avoid...)
	s.proxy = newProxyStr

	if newProxyStr != "" && newProxyStr != "localhost" {
		proxyURLStr, err := proxy.ConvertToHTTPFormat(newProxyStr)
		if err == nil {
			_ = s.client.SetProxy(proxyURLStr)
		}
	} else {
		_ = s.client.SetProxy("")
	}

	fmt.Printf("[Request Login]   rotating to proxy: %s\n", maskProxy(newProxyStr))
	return nil
}

// getShape returns Shape headers for the given URL.
// When loginTokens are pre-drained (pool mode), they are consumed in order
// (idx 0→1→2 across steps 1/5/6) without calling ClearCaptcha.
// When no pool tokens remain, falls back to ClearCaptcha.
func (s *requestOTPSession) getShape(targetURL string) (*checkout.ShapeAPIResult, error) {
	endpoint := lastPathPart(targetURL)

	// Pool mode: consume the next pre-drained token.
	if len(s.loginTokens) > 0 && s.loginTokenIdx < len(s.loginTokens) {
		tok := s.loginTokens[s.loginTokenIdx]
		s.loginTokenIdx++
		// Keep session proxy aligned to each token's harvest proxy so Shape sees
		// the same IP that generated the fingerprint. Within a single batch all 3
		// tokens share the same proxy, so this is typically a no-op — it matters
		// if tokens from different batches ever get mixed in future.
		if tok.ProxyFull != "" && tok.ProxyFull != s.proxy {
			if proxyURLStr, err := proxy.ConvertToHTTPFormat(tok.ProxyFull); err == nil {
				_ = s.client.SetProxy(proxyURLStr)
				s.proxy = tok.ProxyFull
			}
		}
		fmt.Printf("[Request Login]   [Pool] %s — token %d/%d (worker=%d proxy=%s)\n",
			endpoint, s.loginTokenIdx, len(s.loginTokens), tok.WorkerID, maskProxy(tok.ProxyFull))
		result := &checkout.ShapeAPIResult{
			ShapeHeaders: tok.ShapeHeaders,
		}
		if tok.UserAgent != "" {
			result.BrowserHeaders = map[string]string{"user-agent": tok.UserAgent}
		}
		return result, nil
	}

	// Sidecar path: fetch bootstrap (cached, direct), call local shape service.
	// Use GetShapeSeeded when the generator supports it — fixed seed guarantees
	// the same GPU/screen/canvas fingerprint across all steps in this session.
	if s.shapeGen != nil {
		fmt.Printf("[Request Login]   [Sidecar] %s (seed=%d)…\n", endpoint, s.shapeSeed)
		var hdrs map[string]string
		var fpDI map[string]interface{}
		var err error
		if seeded, ok := s.shapeGen.(seedableShapeGenerator); ok && s.shapeSeed != 0 {
			hdrs, fpDI, err = seeded.GetShapeSeeded(s.ctx, s.proxy, targetURL, s.shapeSeed)
		} else {
			hdrs, fpDI, err = s.shapeGen.GetShape(s.ctx, s.proxy, targetURL)
		}
		if err != nil {
			fmt.Printf("[Request Login]   [Sidecar] %s FAILED: %v\n", endpoint, err)
			return nil, fmt.Errorf("sidecar shape: %w", err)
		}
		fmt.Printf("[Request Login]   [Sidecar] %s OK — %d headers\n", endpoint, len(hdrs))
		return &checkout.ShapeAPIResult{ShapeHeaders: hdrs, DeviceInfo: fpDI}, nil
	}

	// CC path: acquire semaphore slot, call ClearCaptcha.
	if s.shapeSem != nil {
		select {
		case <-s.shapeSem:
			defer func() { s.shapeSem <- struct{}{} }()
		case <-s.ctx.Done():
			return nil, s.ctx.Err()
		}
	}

	for busyAttempt := 1; busyAttempt <= maxBusyRetries; busyAttempt++ {
		start := time.Now()
		if busyAttempt == 1 {
			fmt.Printf("[Request Login]   [CC] %s …\n", endpoint)
		} else {
			fmt.Printf("[Request Login]   [CC] %s … (busy retry %d/%d)\n", endpoint, busyAttempt, maxBusyRetries)
		}

		result, err := checkout.GetShapeHeaders(s.ctx, checkout.ShapeAPIConfig{
			APIKey:     s.apiKey,
			UserAgent:  requestLoginUA,
			Timeout:    120,
			ProductURL: requestLoginReferer,
			RequestURL: targetURL,
			Title:      "Login: Target",
		}, s.proxy, 1) // only 1 attempt at CC level — we handle retries here
		elapsed := time.Since(start)

		if err != nil && strings.Contains(err.Error(), "Generator is busy") {
			fmt.Printf("[Request Login]   [CC] %s BUSY in %.1fs — waiting 2s before retry...\n", endpoint, elapsed.Seconds())
			time.Sleep(2 * time.Second)
			continue
		}
		if err != nil && strings.Contains(err.Error(), "shape API error: 500") {
			fmt.Printf("[Request Login]   [CC] %s OVERLOADED (500) in %.1fs — waiting 2s before retry...\n", endpoint, elapsed.Seconds())
			time.Sleep(2 * time.Second)
			continue
		}
		if err != nil {
			fmt.Printf("[Request Login]   [CC] %s FAILED in %.1fs: %v\n", endpoint, elapsed.Seconds(), err)
			return nil, err
		}
		fmt.Printf("[Request Login]   [CC] %s OK in %.1fs — %d shape headers\n",
			endpoint, elapsed.Seconds(), len(result.ShapeHeaders))
		return result, nil
	}
	return nil, fmt.Errorf("ClearCaptcha generator busy after %d retries for %s", maxBusyRetries, endpoint)
}

// syncCookiesToGSP copies www.target.com cookies into gsp.target.com in the TLS
// client's cookie jar. bogdanfinn's cookie jar does not automatically propagate
// Domain=target.com cookies to subdomains, so without this step the GSP API
// calls (preauth, credential_validations, etc.) are missing session cookies that
// the auth_codes redirect chain sets on www.target.com.
func (s *requestOTPSession) syncCookiesToGSP() {
	wwwURL, _ := url.Parse("https://www.target.com")
	gspURL, _ := url.Parse("https://gsp.target.com")
	cookies := s.client.GetCookies(wwwURL)
	if len(cookies) > 0 {
		s.client.SetCookies(gspURL, cookies)
		fmt.Printf("[Request Login]   synced %d www→gsp cookies (domain fix)\n", len(cookies))
	}
}

// doAuthCodesGET performs Step 0 — GET auth_codes with the full query string
// and redirect-following. Cookies set during intermediate hops are recorded.
func (s *requestOTPSession) doAuthCodesGET(ctx context.Context) error {
	req, err := fhttp.NewRequestWithContext(ctx, "GET", reqAuthCodesURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", requestLoginUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Referer", "https://www.target.com/")

	start := time.Now()
	resp, err := s.client.Do(req)
	if err != nil {
		fmt.Printf("[Request Login]   [HTTP] GET auth_codes NETWORK ERROR: %v\n", err)
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	s.recordCookies(resp)

	s.cookieAccMu.Lock()
	cookieCount := len(s.cookieAcc)
	s.cookieAccMu.Unlock()
	fmt.Printf("[Request Login]   [HTTP] GET auth_codes → %d in %.1fs (jar now has %d cookies)\n",
		resp.StatusCode, time.Since(start).Seconds(), cookieCount)

	// Copy any www.target.com cookies set during the redirect chain into
	// gsp.target.com so subsequent POSTs to GSP carry them.
	s.syncCookiesToGSP()
	return nil
}

// doAuthCodesShortGET performs Step 9 — GET auth_codes with the short query string.
// captureAuthCode performs Step 9 — GET auth_codes with the short query string,
// BLOCKS the 302 redirect, and extracts the authorization `code` from the
// Location header. This code is then exchanged at /client_tokens for ecom.med tokens.
func (s *requestOTPSession) captureAuthCode(ctx context.Context) (string, error) {
	s.client.SetFollowRedirect(false)
	defer s.client.SetFollowRedirect(true)

	req, err := fhttp.NewRequestWithContext(ctx, "GET", reqAuthCodesURLShort, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", requestLoginUA)
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Referer", requestLoginReferer)

	start := time.Now()
	resp, err := s.client.Do(req)
	if err != nil {
		fmt.Printf("[Request Login]   [HTTP] GET auth_codes (capture) NETWORK ERROR: %v\n", err)
		return "", err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	s.recordCookies(resp)

	elapsed := time.Since(start)
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		fmt.Printf("[Request Login]   [HTTP] GET auth_codes (capture) → %d in %.1fs (expected 302!)\n",
			resp.StatusCode, elapsed.Seconds())
		return "", fmt.Errorf("expected 302 from auth_codes, got %d", resp.StatusCode)
	}

	location := resp.Header.Get("Location")
	if location == "" {
		return "", fmt.Errorf("auth_codes returned %d but no Location header", resp.StatusCode)
	}

	u, err := url.Parse(location)
	if err != nil {
		return "", fmt.Errorf("parse Location %q: %w", location, err)
	}

	code := u.Query().Get("code")
	if code == "" {
		return "", fmt.Errorf("no `code` query param in Location: %s", location)
	}

	fmt.Printf("[Request Login]   [HTTP] GET auth_codes → %d in %.1fs, captured code=%s…\n",
		resp.StatusCode, elapsed.Seconds(), truncate(code, 12))
	return code, nil
}

// exchangeAuthCode performs Step 10 — POSTs to /client_tokens with the
// authorization code to upgrade the session from guest (sut=G, ecom.none)
// to registered (sut=R, ecom.med). No Shape headers required.
func (s *requestOTPSession) exchangeAuthCode(ctx context.Context, code string) (*fhttp.Response, error) {
	body := map[string]interface{}{
		"grant_type":        "authorization_code",
		"client_credential": map[string]string{"client_id": "ecom-web-1.0.0"},
		"merge":             "cart",
		"device_info":       s.deviceInfo,
		"code":              code,
	}
	jsonBody, _ := json.Marshal(body)

	req, err := fhttp.NewRequestWithContext(ctx, "POST", reqClientTokensURL, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Origin", "https://www.target.com")
	req.Header.Set("Referer", "https://www.target.com/")
	req.Header.Set("User-Agent", requestLoginUA)
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-site", "same-site")

	start := time.Now()
	resp, err := s.client.Do(req)
	if err != nil {
		fmt.Printf("[Request Login]   [HTTP] POST client_tokens NETWORK ERROR: %v\n", err)
		return nil, err
	}

	rawBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(rawBody))
	s.recordCookies(resp)

	setCookieCount := len(resp.Cookies())
	preview := sanitizeBody(string(rawBody))
	fmt.Printf("[Request Login]   [HTTP] POST client_tokens → %d in %.1fs (set-cookie=%d, body=%s)\n",
		resp.StatusCode, time.Since(start).Seconds(), setCookieCount, truncate(preview, 200))

	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		return resp, fmt.Errorf("client_tokens HTTP %d: %s", resp.StatusCode, truncate(string(rawBody), 500))
	}
	return resp, nil
}

// doJSONPOST performs a POST with Shape headers and enforces an expected status.
func (s *requestOTPSession) doJSONPOST(ctx context.Context, targetURL string, body map[string]interface{}, shape map[string]string, expectedStatus int) (*fhttp.Response, error) {
	return s.doRequestInternal(ctx, "POST", targetURL, body, shape, expectedStatus, true)
}

// doJSONPOSTNoShape performs a POST without Shape headers.
func (s *requestOTPSession) doJSONPOSTNoShape(ctx context.Context, targetURL string, body map[string]interface{}, expectedStatus int) (*fhttp.Response, error) {
	return s.doRequestInternal(ctx, "POST", targetURL, body, nil, expectedStatus, false)
}

// doJSONPUT performs a PUT with Shape headers and enforces an expected status.
// Used by the reset_password step (see reqResetPasswordURL).
func (s *requestOTPSession) doJSONPUT(ctx context.Context, targetURL string, body map[string]interface{}, shape map[string]string, expectedStatus int) (*fhttp.Response, error) {
	return s.doRequestInternal(ctx, "PUT", targetURL, body, shape, expectedStatus, true)
}

func (s *requestOTPSession) doRequestInternal(ctx context.Context, method, targetURL string, body map[string]interface{}, shape map[string]string, expectedStatus int, withShape bool) (*fhttp.Response, error) {
	endpoint := lastPathPart(targetURL)
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal body: %w", err)
	}

	req, err := fhttp.NewRequestWithContext(ctx, method, targetURL, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, err
	}
	h := buildRequestHeaders(shape, withShape)
	for k, v := range h {
		req.Header.Set(k, v)
	}

	start := time.Now()
	resp, err := s.client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		fmt.Printf("[Request Login]   [HTTP] %s %s NETWORK ERROR in %.1fs: %v\n", method, endpoint, elapsed.Seconds(), err)
		return nil, err
	}

	// Read + retain body so callers can parse; then put it back.
	rawBody, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read response: %w", readErr)
	}
	resp.Body = io.NopCloser(bytes.NewReader(rawBody))

	s.recordCookies(resp)

	// Count how many cookies this response carried so we know the jar is growing.
	setCookieCount := len(resp.Cookies())
	preview := sanitizeBody(string(rawBody))
	fmt.Printf("[Request Login]   [HTTP] %s %s → %d in %.1fs (set-cookie=%d, body=%s)\n",
		method, endpoint, resp.StatusCode, elapsed.Seconds(), setCookieCount, truncate(preview, 200))

	if resp.StatusCode != expectedStatus {
		return resp, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(rawBody), 500))
	}
	return resp, nil
}

// sanitizeBody strips access/refresh tokens from a body string for safe logging.
func sanitizeBody(body string) string {
	// Redact any long JWT-ish string
	jwtPattern := `"(access_token|refresh_token|id_token)":"[^"]{10,}"`
	re := regexp.MustCompile(jwtPattern)
	return re.ReplaceAllString(body, `"$1":"<redacted>"`)
}

// recordCookies merges full-metadata cookies from a response into the accumulator.
func (s *requestOTPSession) recordCookies(resp *fhttp.Response) {
	if resp == nil {
		return
	}
	s.cookieAccMu.Lock()
	defer s.cookieAccMu.Unlock()

	// Use the request URL's host as the cookie domain when Set-Cookie doesn't
	// specify one — matches browser behavior.
	defaultHost := ""
	if resp.Request != nil && resp.Request.URL != nil {
		defaultHost = resp.Request.URL.Host
	}

	for _, c := range resp.Cookies() {
		domain := c.Domain
		if domain == "" {
			domain = defaultHost
		}
		key := strings.ToLower(domain) + "\x00" + c.Name
		// Copy cookie so we're not holding a reference to the response's cookie.
		cc := *c
		if cc.Domain == "" {
			cc.Domain = domain
		}
		s.cookieAcc[key] = &cc
	}
}

// buildResult parses the final token_validations / credential_validations response
// into a RequestLoginResult and assembles AllCookies from the accumulator.
// buildResult parses the /client_tokens response body for the access_token
// and extracts refresh_token, id_token, visitorId from the cookie accumulator
// (client_tokens sets them via Set-Cookie, not in the JSON body).
func (s *requestOTPSession) buildResult(resp *fhttp.Response) (*RequestLoginResult, error) {
	rawBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	var body struct {
		AccessToken   string `json:"access_token"`
		AccessTokenID string `json:"access_token_id"`
		TransactionID string `json:"transaction_id"`
		ExpiresIn     int    `json:"expires_in"`
	}
	_ = json.Unmarshal(rawBody, &body)

	// refresh_token, id_token, visitorId come from Set-Cookie headers
	var refreshToken, idToken, visitorID string
	s.cookieAccMu.Lock()
	for _, c := range s.cookieAcc {
		switch c.Name {
		case "accessToken":
			if body.AccessToken == "" {
				body.AccessToken = c.Value
			}
		case "refreshToken":
			refreshToken = c.Value
		case "idToken":
			idToken = c.Value
		case "visitorId":
			visitorID = c.Value
		}
	}
	s.cookieAccMu.Unlock()

	if body.AccessToken == "" {
		return nil, fmt.Errorf("no access token in final response: %s", truncate(string(rawBody), 300))
	}
	if body.ExpiresIn == 0 {
		body.ExpiresIn = 14400
	}

	result := &RequestLoginResult{
		AccessToken:  body.AccessToken,
		RefreshToken: refreshToken,
		IDToken:      idToken,
		VisitorID:    visitorID,
		ExpiresIn:    body.ExpiresIn,
		AllCookies:   s.collectCookiesToSlice(),
		DeviceInfo:   s.deviceInfo,
	}
	return result, nil
}

// collectCookiesToSlice flattens the cookie accumulator into the same
// []map[string]interface{} shape the browser flow produces (otp_browser.go:938-947).
func (s *requestOTPSession) collectCookiesToSlice() []map[string]interface{} {
	s.cookieAccMu.Lock()
	defer s.cookieAccMu.Unlock()

	out := make([]map[string]interface{}, 0, len(s.cookieAcc))
	for _, c := range s.cookieAcc {
		exp := int64(0)
		if !c.Expires.IsZero() {
			exp = c.Expires.Unix()
		}
		out = append(out, map[string]interface{}{
			"name":     c.Name,
			"value":    c.Value,
			"domain":   c.Domain,
			"path":     c.Path,
			"expires":  exp,
			"httpOnly": c.HttpOnly,
			"secure":   c.Secure,
			"sameSite": sameSiteString(c.SameSite),
		})
	}
	return out
}

// ---------- shared helpers ----------

func sameSiteString(s fhttp.SameSite) string {
	switch s {
	case fhttp.SameSiteLaxMode:
		return "Lax"
	case fhttp.SameSiteStrictMode:
		return "Strict"
	case fhttp.SameSiteNoneMode:
		return "None"
	default:
		return ""
	}
}

// buildRequestHeaders mirrors headers_with_shape / headers_no_shape in test_otp_minimal.py.
func buildRequestHeaders(shape map[string]string, withShape bool) map[string]string {
	h := map[string]string{
		"Accept":             "application/json",
		"Accept-Language":    "en-US,en;q=0.9",
		"Content-Type":       "application/json",
		"Origin":             "https://www.target.com",
		"Referer":            requestLoginReferer,
		"User-Agent":         requestLoginUA,
		"sec-fetch-dest":     "empty",
		"sec-fetch-mode":     "cors",
		"sec-fetch-site":     "same-site",
	}
	if withShape {
		h["sec-ch-ua"] = `"Google Chrome";v="136", "Not:A-Brand";v="8", "Chromium";v="136"`
		h["sec-ch-ua-mobile"] = "?0"
		h["sec-ch-ua-platform"] = `"Windows"`
		for k, v := range shape {
			h[k] = v
		}
	}
	return h
}

// buildDeviceInfo takes the raw device_info map returned by ClearCaptcha and
// normalizes every value to a string, matching test_otp_minimal.py:build_device_info.
// Target's Shape backend rejects the request if any device_info value is not a string.
func buildDeviceInfo(raw map[string]interface{}) map[string]interface{} {
	if len(raw) == 0 {
		return defaultDeviceInfo()
	}
	out := make(map[string]interface{}, len(raw))
	for k, v := range raw {
		if v == nil {
			out[k] = "unknown"
			continue
		}
		switch vv := v.(type) {
		case string:
			out[k] = vv
		case bool:
			if vv {
				out[k] = "true"
			} else {
				out[k] = "false"
			}
		case float64:
			// JSON numbers decode as float64; emit without trailing .0 where possible
			if vv == float64(int64(vv)) {
				out[k] = fmt.Sprintf("%d", int64(vv))
			} else {
				out[k] = fmt.Sprintf("%v", vv)
			}
		case int:
			out[k] = fmt.Sprintf("%d", vv)
		case int64:
			out[k] = fmt.Sprintf("%d", vv)
		case []interface{}, map[string]interface{}:
			b, _ := json.Marshal(vv)
			out[k] = string(b)
		default:
			b, _ := json.Marshal(vv)
			out[k] = string(b)
		}
	}

	// Force US locale — ClearCaptcha randomizes its internal browser profile and
	// returns foreign locales like zh-TW / en-AU / uk-UA with timezone_offset=-480.
	// Target's Shape backend rejects non-US locales with T83072242 on
	// credential_validations / username_validations / secure_codes endpoints.
	// Mirrors test_otp_minimal.py:74-80.
	out["language"] = "en-US"
	out["navigator_languages"] = `["en-US","en"]`
	out["timezone_offset"] = "300"
	out["navigator_platform"] = "Win32"
	out["user_agent"] = requestLoginUA
	out["navigator_app_version"] = strings.TrimPrefix(requestLoginUA, "Mozilla/")

	return out
}

// defaultDeviceInfo mirrors the 48-field fallback in test_otp_minimal.py:66-94.
// Used only if ClearCaptcha's first call does not return a device_info block.
func defaultDeviceInfo() map[string]interface{} {
	uaHash := md5.Sum([]byte(requestLoginUA))
	return map[string]interface{}{
		"user_agent":                requestLoginUA,
		"language":                  "en-US",
		"canvas":                    hex.EncodeToString(uaHash[:]),
		"color_depth":               "24",
		"device_memory":             "8",
		"pixel_ratio":               "unknown",
		"hardware_concurrency":      "8",
		"resolution":                "[1920,1080]",
		"available_resolution":      "[1920,1032]",
		"timezone_offset":           "300",
		"session_storage":           "1",
		"local_storage":             "1",
		"indexed_db":                "1",
		"add_behavior":              "unknown",
		"open_database":             "unknown",
		"cpu_class":                 "unknown",
		"navigator_platform":        "Win32",
		"do_not_track":              "unknown",
		"regular_plugins":           `["PDF Viewer::Portable Document Format::application/pdf~pdf,text/pdf~pdf"]`,
		"adblock":                   "false",
		"has_lied_languages":        "false",
		"has_lied_resolution":       "false",
		"has_lied_os":               "false",
		"has_lied_browser":          "false",
		"touch_support":             "[0,false,false]",
		"js_fonts":                  `["Arial","Arial Black","Calibri","Courier New","Georgia","Segoe UI","Tahoma","Times New Roman","Verdana"]`,
		"navigator_vendor":          "Google Inc.",
		"navigator_webdriver":       "false",
		"navigator_app_name":        "Netscape",
		"navigator_app_code_name":   "Mozilla",
		"navigator_app_version":     strings.TrimPrefix(requestLoginUA, "Mozilla/"),
		"navigator_languages":       `["en-US","en"]`,
		"navigator_cookies_enabled": "true",
		"navigator_java_enabled":    "false",
		"visitor_id":                "unknown",
		"tealeaf_id":                "unknown",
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
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

// lastPathPart returns the last path segment of a URL (without query string),
// used for concise per-step logging like "preauth" or "credential_validations".
func lastPathPart(rawURL string) string {
	// Strip query string
	if i := strings.Index(rawURL, "?"); i != -1 {
		rawURL = rawURL[:i]
	}
	if i := strings.LastIndex(rawURL, "/"); i != -1 {
		return rawURL[i+1:]
	}
	return rawURL
}

// maskProxy returns ip:port with credentials stripped for safe logging.
func maskProxy(p string) string {
	parts := strings.Split(p, ":")
	if len(parts) >= 2 {
		return parts[0] + ":" + parts[1]
	}
	return p
}

// logDeviceInfo prints the locale-sensitive fields of the device_info map we're
// about to send to Target. These are the fields most likely to cause a session
// downgrade (sut=G / sco=ecom.none) if they don't match the US-Chrome surface.
func logDeviceInfo(di map[string]interface{}) {
	fmt.Printf("[Request Login]   device_info locale → language=%v, navigator_languages=%v, timezone_offset=%v, navigator_platform=%v\n",
		di["language"], di["navigator_languages"], di["timezone_offset"], di["navigator_platform"])
	fmt.Printf("[Request Login]   device_info identity → canvas=%v, webgl=%v, browser=%v %v, os=%v %v\n",
		truncateV(di["canvas"], 32), truncateV(di["webgl"], 32),
		di["browser_name"], di["browser_version"], di["os_name"], di["os_version"])
}

// logFinalResult prints the JWT claims we just extracted from the final
// token_validations response so the user can verify scope/sut at a glance.
func logFinalResult(r *RequestLoginResult) {
	claims := parseJWTClaims(r.AccessToken)
	fmt.Printf("[Request Login]   result → visitorId=%s, expires_in=%d, all_cookies=%d, device_fingerprint=%d\n",
		r.VisitorID, r.ExpiresIn, len(r.AllCookies), len(r.DeviceInfo))
	fmt.Printf("[Request Login]   access_token claims → sco=%s, sut=%s, sub=%s, exp=%d\n",
		claims.Scope, claims.SUT, claims.Sub, claims.Exp)
}

// parseJWTClaims does a best-effort decode of the JWT payload for logging.
type jwtClaims struct {
	Scope string `json:"sco"`
	SUT   string `json:"sut"`
	Sub   string `json:"sub"`
	Exp   int64  `json:"exp"`
}

func parseJWTClaims(token string) jwtClaims {
	var claims jwtClaims
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims
	}
	_ = json.Unmarshal(payload, &claims)
	return claims
}

func truncateV(v interface{}, max int) string {
	s := fmt.Sprintf("%v", v)
	return truncate(s, max)
}
