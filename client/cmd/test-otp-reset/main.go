// Command test-otp-reset reproduces the production OTP login flow end-to-end
// and adds handling for the "reset_password" action that Target returns from
// secure_code_verifications for some accounts. This is a standalone diagnostic
// tool — it does NOT share state with the running Eclipse GUI and does NOT
// persist changes to account files. The new password it generates (or the one
// supplied via --new-password) is printed to stdout so you can manually roll
// it into the account record if the flow completes successfully.
//
// Usage:
//
//	go run ./cmd/test-otp-reset --email YOUR_INBOX2@gmail.com
//	go run ./cmd/test-otp-reset --email account@example.com --new-password "Custom.1"
//
// The script resolves the account's proxy_group_id from its storage file and
// picks one random proxy from that group, mirroring what production does.
// ClearCaptcha key is read from 2cap.txt in the repo root (same as production);
// override with --cc-key.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	mrand "math/rand"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"eclipse-gui/internal/checkout"
	"eclipse-gui/internal/imap"
	"eclipse-gui/internal/proxy"
	"eclipse-gui/internal/storage"
)

const (
	gspBase = "https://gsp.target.com"

	authCodesFullURL = gspBase + "/gsp/authentications/v1/auth_codes" +
		"?client_id=ecom-web-1.0.0&state=x&redirect_uri=https%3A%2F%2Fwww.target.com%2F" +
		"&assurance_level=M&ui_namespace=ui-default&back_button_action=browser" +
		"&keep_me_signed_in=true&kmsi_default=false&actions=create_session_signin&signin_amr=true"
	authCodesShortURL   = gspBase + "/gsp/authentications/v1/auth_codes?client_id=ecom-web-1.0.0"
	preauthURL          = gspBase + "/gsp/authentications/v1/passwordless_preauthentications"
	usernameURL         = gspBase + "/gsp/authentications/v1/username_validations?client_id=ecom-web-1.0.0&signin_amr=true"
	secureCodesURL      = gspBase + "/gsp/authentications/v1/secure_codes_unidentified"
	secureVerifyURL     = gspBase + "/gsp/authentications/v1/secure_code_verifications"
	resetPasswordURL    = gspBase + "/gsp/authentications/v2/reset_password" // NEW endpoint we want to test
	sessionPreregURL    = gspBase + "/gsp/authentications/v1/session_passwordless_preregistrations"
	skipPasswordlessURL = gspBase + "/gsp/authentications/v1/skip_passwordless_registrations"
	clientTokensURL     = gspBase + "/gsp/oauth_tokens/v2/client_tokens"

	referer = "https://www.target.com/login?client_id=ecom-web-1.0.0&ui_namespace=ui-default&back_button_action=browser&keep_me_signed_in=true&kmsi_default=false&actions=create_session_signin&signin_amr=true"
	ua      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/135.0.0.0 Safari/537.36"

	maxShapeRetries = 10
	maxBusyRetries  = 20
)

func main() {
	var (
		email        = flag.String("email", "", "account email (required)")
		dataDir      = flag.String("data-dir", "", "path to eclipse-gui data dir (default: auto-detect)")
		ccKeyFlag    = flag.String("cc-key", "", "ClearCaptcha API key (default: read from 2cap.txt)")
		proxyFlag    = flag.String("proxy", "", "override proxy (ip:port[:user:pass] or 'localhost'); default: random proxy from account's group")
		newPassword  = flag.String("new-password", "", "password to set if reset is required (default: random)")
		otpTimeout   = flag.Duration("otp-timeout", 5*time.Minute, "max wait for OTP via IMAP")
		imapInterval = flag.Duration("imap-interval", 5*time.Second, "IMAP poll interval")
	)
	flag.Parse()

	if *email == "" {
		fmt.Fprintln(os.Stderr, "--email is required")
		flag.Usage()
		os.Exit(2)
	}

	// Resolve default paths
	guiRoot, err := findGUIRoot(*dataDir)
	if err != nil {
		fatal(err)
	}
	resolvedDataDir := filepath.Join(guiRoot, "data")
	log("GUI root: %s", guiRoot)
	log("data dir: %s", resolvedDataDir)

	// Load CC key
	ccKey := *ccKeyFlag
	if ccKey == "" {
		ccKey, err = readCCKey(guiRoot)
		if err != nil {
			fatal(fmt.Errorf("read CC key: %w", err))
		}
	}
	log("CC key loaded (len=%d, prefix=%s…)", len(ccKey), safePrefix(ccKey, 8))

	// Load account
	acctStorage, err := storage.NewAccountStorage(guiRoot)
	if err != nil {
		fatal(fmt.Errorf("account storage: %w", err))
	}
	account, err := acctStorage.LoadAccountByEmail(*email)
	if err != nil {
		fatal(fmt.Errorf("load account: %w", err))
	}
	log("account id=%s email=%s login_proxy=%s", account.ID, account.Email, account.LoginProxy)

	// Resolve proxy
	proxyStr := *proxyFlag
	if proxyStr == "" {
		proxyStr, err = pickProxyFromAccount(guiRoot, account)
		if err != nil {
			fatal(fmt.Errorf("pick proxy from account group: %w", err))
		}
	}
	log("proxy: %s", maskProxy(proxyStr))

	// IMAP
	imapStorage, err := storage.NewIMAPConfigStorage(guiRoot)
	if err != nil {
		fatal(fmt.Errorf("imap storage: %w", err))
	}
	searcher := imap.NewIMAPSearcher(imapStorage)

	// Password (for reset branch)
	password := *newPassword
	if password == "" {
		password = generatePassword()
	}
	log("new password (will use IF reset_password action fires): %s", password)

	// Context with Ctrl+C
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if err := runFlow(ctx, *email, proxyStr, ccKey, password, searcher, *otpTimeout, *imapInterval); err != nil {
		fmt.Fprintf(os.Stderr, "\n❌ FAILED: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("\n✅ SUCCESS — OTP login flow (with reset_password branch if applicable) completed.")
	fmt.Printf("   If reset_password ran, the new password is: %s\n", password)
	fmt.Println("   (NOT saved to the account file. Save it manually if you want to keep the account alive.)")
}

// ---------- main flow ----------

type flowState struct {
	client     *http.Client
	ctx        context.Context
	ccKey      string
	proxy      string
	deviceInfo map[string]interface{}
	email      string
}

func runFlow(ctx context.Context, email, proxyStr, ccKey, password string, searcher *imap.IMAPSearcher, otpTimeout, imapInterval time.Duration) error {
	// Cookie jar
	jar, _ := cookiejar.New(nil)
	transport := &http.Transport{}
	if proxyStr != "" && proxyStr != "localhost" {
		phttp, err := proxy.ConvertToHTTPFormat(proxyStr)
		if err != nil {
			return fmt.Errorf("parse proxy: %w", err)
		}
		pu, err := url.Parse(phttp)
		if err != nil {
			return fmt.Errorf("parse proxy url: %w", err)
		}
		transport.Proxy = http.ProxyURL(pu)
	}
	client := &http.Client{
		Transport: transport,
		Jar:       jar,
		Timeout:   60 * time.Second,
	}

	st := &flowState{
		client: client,
		ctx:    ctx,
		ccKey:  ccKey,
		proxy:  proxyStr,
		email:  email,
	}

	// Step 0: GET auth_codes
	log("Step 0 → GET auth_codes")
	if err := st.getAuthCodes(); err != nil {
		return fmt.Errorf("step 0: %w", err)
	}

	// Step 1: Shape + POST preauth (expect 200) — also populates device_info
	log("Step 1 → CC + POST passwordless_preauthentications")
	if err := st.shapePostRetry("preauth", preauthURL, func(shape map[string]string) (map[string]interface{}, int) {
		return map[string]interface{}{"device_info": st.deviceInfo}, 200
	}, true); err != nil {
		return fmt.Errorf("step 1: %w", err)
	}

	// Step 2: Shape + POST username_validations (expect 202)
	log("Step 2 → CC + POST username_validations")
	if err := st.shapePostRetry("username_validations", usernameURL, func(shape map[string]string) (map[string]interface{}, int) {
		return map[string]interface{}{
			"username":    email,
			"device_info": st.deviceInfo,
		}, 202
	}, false); err != nil {
		return fmt.Errorf("step 2: %w", err)
	}

	// Step 3: Shape + POST secure_codes_unidentified (expect 202) — sends OTP email
	log("Step 3 → CC + POST secure_codes_unidentified (sends OTP)")
	if err := st.shapePostRetry("secure_codes_unidentified", secureCodesURL, func(shape map[string]string) (map[string]interface{}, int) {
		return map[string]interface{}{
			"flow":              "otp_signin",
			"email_id":          email,
			"keep_me_signed_in": true,
			"device_info":       st.deviceInfo,
		}, 202
	}, false); err != nil {
		return fmt.Errorf("step 3: %w", err)
	}

	// Step 4: poll IMAP for OTP code
	log("Step 4 → polling IMAP for OTP code (timeout=%s, interval=%s)", otpTimeout, imapInterval)
	otpCtx, otpCancel := context.WithTimeout(ctx, otpTimeout)
	defer otpCancel()
	code, err := searcher.PollForOTPCode(otpCtx, email, imapInterval)
	if err != nil {
		return fmt.Errorf("IMAP poll: %w", err)
	}
	log("Step 4 ← got OTP code %s", code)

	// Step 5: Shape + POST secure_code_verifications (expect 200). Parse response.
	// Also remember the Shape set used — we'll reuse it for the reset_password PUT
	// since CC can't generate Shape for that endpoint.
	log("Step 5 → CC + POST secure_code_verifications (parsing response)")
	var step5Shape map[string]string
	verifyResp, err := st.shapePostWithBodyCapture("secure_code_verifications", secureVerifyURL, func(shape map[string]string) (map[string]interface{}, int) {
		return map[string]interface{}{
			"code":        code,
			"device_info": st.deviceInfo,
		}, 200
	}, &step5Shape)
	if err != nil {
		return fmt.Errorf("step 5: %w", err)
	}
	log("Step 5 ← response body: %s", truncate(string(verifyResp), 400))

	// Parse actions
	var verifyJSON struct {
		Actions []string `json:"actions"`
		Flow    string   `json:"flow"`
	}
	_ = json.Unmarshal(verifyResp, &verifyJSON)
	log("Step 5 ← actions=%v flow=%s", verifyJSON.Actions, verifyJSON.Flow)

	needsReset := false
	for _, a := range verifyJSON.Actions {
		if a == "reset_password" {
			needsReset = true
			break
		}
	}

	// Step 5.5: NEW — reset_password if required.
	//
	// CC cannot generate Shape for the reset_password endpoint directly
	// (see probe.go — all URL/method combos return "Calculation failed").
	// So we try several fallback Shape-sourcing strategies in sequence:
	//   A. No Shape headers
	//   B. Shape generated for /v1/passwordless_preauthentications (the "login" endpoint)
	//   C. Shape reused from step 5 (/v1/secure_code_verifications)
	// We continue after the first attempt that returns 202.
	if needsReset {
		log("Step 5.5 → reset_password REQUIRED")
		body := map[string]interface{}{
			"device_info": st.deviceInfo,
			"password":    password,
		}

		attempts := []struct {
			label string
			fn    func() (map[string]string, error)
		}{
			{"A: no Shape headers", func() (map[string]string, error) { return nil, nil }},
			{"B: Shape from /v1/passwordless_preauthentications (login endpoint, fresh CC call)", func() (map[string]string, error) {
				log("  Step 5.5-B → calling CC with target URL=passwordless_preauthentications")
				res, err := st.getShape(preauthURL)
				if err != nil {
					return nil, err
				}
				return res.ShapeHeaders, nil
			}},
			{"C: Shape reused from step 5 (secure_code_verifications)", func() (map[string]string, error) { return step5Shape, nil }},
		}

		var lastErr error
		success := false
		for i, a := range attempts {
			log("Step 5.5 attempt %d/%d → %s", i+1, len(attempts), a.label)
			shape, shapeErr := a.fn()
			if shapeErr != nil {
				log("  attempt %d: could not obtain shape: %v", i+1, shapeErr)
				lastErr = shapeErr
				continue
			}
			// doJSON treats shape==nil as no Shape headers (buildReqHeaders skips the shape block).
			_, err := st.doJSON("PUT", "reset_password", resetPasswordURL, body, shape, 202)
			if err == nil {
				log("Step 5.5 ← reset_password OK (202) via attempt %d (%s)", i+1, a.label)
				success = true
				break
			}
			log("  attempt %d failed: %v", i+1, err)
			lastErr = err
			time.Sleep(1 * time.Second)
		}
		if !success {
			return fmt.Errorf("step 5.5 reset_password: all %d shape-sourcing attempts failed (last: %v)", len(attempts), lastErr)
		}
	} else {
		log("Step 5.5 → reset_password NOT required (actions=%v) — standard path", verifyJSON.Actions)
	}

	// Step 6: POST session_passwordless_preregistrations (no shape, expect 200)
	log("Step 6 → POST session_passwordless_preregistrations (no Shape)")
	if _, err := st.doPOST("session_prereg", sessionPreregURL, map[string]interface{}{}, nil, 200); err != nil {
		return fmt.Errorf("step 6: %w", err)
	}

	// Step 7: POST skip_passwordless_registrations (no shape, expect 200)
	log("Step 7 → POST skip_passwordless_registrations (no Shape)")
	if _, err := st.doPOST("skip_passwordless", skipPasswordlessURL, map[string]interface{}{}, nil, 200); err != nil {
		return fmt.Errorf("step 7: %w", err)
	}

	// Step 8: GET auth_codes short — capture `code` from 302 Location
	log("Step 8 → GET auth_codes (short) — expect 302 with code= in Location")
	authCode, err := st.captureAuthCode()
	if err != nil {
		return fmt.Errorf("step 8 capture code: %w", err)
	}
	log("Step 8 ← captured auth code %s…", safePrefix(authCode, 16))

	// Step 9: POST client_tokens — expect 200/201 with access_token
	log("Step 9 → POST client_tokens (grant_type=authorization_code)")
	tokens, err := st.exchangeAuthCode(authCode)
	if err != nil {
		return fmt.Errorf("step 9 client_tokens: %w", err)
	}
	log("Step 9 ← accessToken present, len=%d, expires_in=%d", len(tokens.AccessToken), tokens.ExpiresIn)
	if tokens.AccessToken == "" {
		return fmt.Errorf("client_tokens returned no access_token")
	}

	return nil
}

// ---------- HTTP helpers ----------

func (s *flowState) getAuthCodes() error {
	req, _ := http.NewRequestWithContext(s.ctx, "GET", authCodesFullURL, nil)
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Referer", "https://www.target.com/")

	start := time.Now()
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	log("  auth_codes → %d in %.1fs", resp.StatusCode, time.Since(start).Seconds())
	return nil
}

// shapePostRetry does: CC call → POST with Shape. On Shape-block (T83072242),
// fetches fresh Shape and retries. If firstCall, also populates s.deviceInfo
// from the CC response.
func (s *flowState) shapePostRetry(name, targetURL string, buildBody func(map[string]string) (map[string]interface{}, int), firstCall bool) error {
	var lastErr error
	for attempt := 1; attempt <= maxShapeRetries; attempt++ {
		shape, err := s.getShape(targetURL)
		if err != nil {
			lastErr = fmt.Errorf("CC: %w", err)
			continue
		}
		if firstCall && s.deviceInfo == nil {
			s.deviceInfo = buildDeviceInfo(shape.DeviceInfo)
		}
		body, expect := buildBody(shape.ShapeHeaders)
		_, err = s.doPOST(name, targetURL, body, shape.ShapeHeaders, expect)
		if err == nil {
			return nil
		}
		if isShapeBlock(err) {
			log("  %s Shape BLOCKED — retrying with fresh CC (attempt %d/%d)", name, attempt, maxShapeRetries)
			lastErr = err
			continue
		}
		return err
	}
	return fmt.Errorf("%s failed after %d attempts: %w", name, maxShapeRetries, lastErr)
}

// shapePostWithBody is like shapePostRetry but returns the response body.
func (s *flowState) shapePostWithBody(name, targetURL string, buildBody func(map[string]string) (map[string]interface{}, int)) ([]byte, error) {
	var lastErr error
	for attempt := 1; attempt <= maxShapeRetries; attempt++ {
		shape, err := s.getShape(targetURL)
		if err != nil {
			lastErr = fmt.Errorf("CC: %w", err)
			continue
		}
		body, expect := buildBody(shape.ShapeHeaders)
		respBody, err := s.doPOST(name, targetURL, body, shape.ShapeHeaders, expect)
		if err == nil {
			return respBody, nil
		}
		if isShapeBlock(err) {
			log("  %s Shape BLOCKED — retrying with fresh CC (attempt %d/%d)", name, attempt, maxShapeRetries)
			lastErr = err
			continue
		}
		return nil, err
	}
	return nil, fmt.Errorf("%s failed after %d attempts: %w", name, maxShapeRetries, lastErr)
}

// shapePostWithBodyCapture is shapePostWithBody but also stores the Shape set
// that eventually succeeded into *captureShape. Used to reuse step 5's Shape
// for the reset_password PUT (CC can't generate Shape for that endpoint).
func (s *flowState) shapePostWithBodyCapture(name, targetURL string, buildBody func(map[string]string) (map[string]interface{}, int), captureShape *map[string]string) ([]byte, error) {
	var lastErr error
	for attempt := 1; attempt <= maxShapeRetries; attempt++ {
		shape, err := s.getShape(targetURL)
		if err != nil {
			lastErr = fmt.Errorf("CC: %w", err)
			continue
		}
		body, expect := buildBody(shape.ShapeHeaders)
		respBody, err := s.doPOST(name, targetURL, body, shape.ShapeHeaders, expect)
		if err == nil {
			if captureShape != nil {
				// Copy so caller mutations don't affect internal state
				out := make(map[string]string, len(shape.ShapeHeaders))
				for k, v := range shape.ShapeHeaders {
					out[k] = v
				}
				*captureShape = out
			}
			return respBody, nil
		}
		if isShapeBlock(err) {
			log("  %s Shape BLOCKED — retrying with fresh CC (attempt %d/%d)", name, attempt, maxShapeRetries)
			lastErr = err
			continue
		}
		return nil, err
	}
	return nil, fmt.Errorf("%s failed after %d attempts: %w", name, maxShapeRetries, lastErr)
}

// shapePutRetry — like shapePostRetry but for PUT.
// Uses getShapeMethod("PUT") so CC is told the target method, since the stock
// checkout.GetShapeHeaders hardcodes "POST" in the payload.
func (s *flowState) shapePutRetry(name, targetURL string, body map[string]interface{}, expectedStatus int) error {
	var lastErr error
	for attempt := 1; attempt <= maxShapeRetries; attempt++ {
		shape, err := s.getShapeMethod(targetURL, "PUT")
		if err != nil {
			lastErr = fmt.Errorf("CC: %w", err)
			continue
		}
		_, err = s.doJSON("PUT", name, targetURL, body, shape.ShapeHeaders, expectedStatus)
		if err == nil {
			return nil
		}
		if isShapeBlock(err) {
			log("  %s Shape BLOCKED — retrying with fresh CC (attempt %d/%d)", name, attempt, maxShapeRetries)
			lastErr = err
			continue
		}
		return err
	}
	return fmt.Errorf("%s failed after %d attempts: %w", name, maxShapeRetries, lastErr)
}

func (s *flowState) doPOST(name, targetURL string, body map[string]interface{}, shape map[string]string, expectedStatus int) ([]byte, error) {
	return s.doJSON("POST", name, targetURL, body, shape, expectedStatus)
}

func (s *flowState) doJSON(method, name, targetURL string, body map[string]interface{}, shape map[string]string, expectedStatus int) ([]byte, error) {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(s.ctx, method, targetURL, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, err
	}
	for k, v := range buildReqHeaders(shape, shape != nil) {
		req.Header.Set(k, v)
	}
	start := time.Now()
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("network: %w", err)
	}
	defer resp.Body.Close()
	rawBody, _ := io.ReadAll(resp.Body)
	log("  %s %s → %d in %.1fs (body=%s)", method, name, resp.StatusCode, time.Since(start).Seconds(), truncate(string(rawBody), 160))
	if resp.StatusCode != expectedStatus {
		return rawBody, fmt.Errorf("HTTP %d (expected %d): %s", resp.StatusCode, expectedStatus, truncate(string(rawBody), 400))
	}
	return rawBody, nil
}

func (s *flowState) captureAuthCode() (string, error) {
	// New client that does NOT follow redirects, so we can read the Location header.
	noRedir := &http.Client{
		Transport:     s.client.Transport,
		Jar:           s.client.Jar,
		Timeout:       30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, _ := http.NewRequestWithContext(s.ctx, "GET", authCodesShortURL, nil)
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Referer", referer)

	start := time.Now()
	resp, err := noRedir.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	log("  auth_codes (short) → %d in %.1fs", resp.StatusCode, time.Since(start).Seconds())
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return "", fmt.Errorf("expected 302, got %d", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("no Location header on %d", resp.StatusCode)
	}
	u, err := url.Parse(loc)
	if err != nil {
		return "", fmt.Errorf("parse Location %q: %w", loc, err)
	}
	code := u.Query().Get("code")
	if code == "" {
		return "", fmt.Errorf("no 'code' query param in Location: %s", loc)
	}
	return code, nil
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
}

func (s *flowState) exchangeAuthCode(code string) (*tokenResponse, error) {
	body := map[string]interface{}{
		"grant_type":        "authorization_code",
		"client_credential": map[string]string{"client_id": "ecom-web-1.0.0"},
		"merge":             "cart",
		"device_info":       s.deviceInfo,
		"code":              code,
	}
	jsonBody, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(s.ctx, "POST", clientTokensURL, bytes.NewReader(jsonBody))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Origin", "https://www.target.com")
	req.Header.Set("Referer", "https://www.target.com/")
	req.Header.Set("User-Agent", ua)
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-site", "same-site")

	start := time.Now()
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	log("  client_tokens → %d in %.1fs", resp.StatusCode, time.Since(start).Seconds())
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		return nil, fmt.Errorf("client_tokens HTTP %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}
	var out tokenResponse
	_ = json.Unmarshal(raw, &out)
	// Fallback: token can be in cookies
	if out.AccessToken == "" {
		for _, c := range resp.Cookies() {
			if c.Name == "accessToken" {
				out.AccessToken = c.Value
				break
			}
		}
	}
	return &out, nil
}

// ---------- Shape / CC ----------

// getShape wraps checkout.GetShapeHeaders with busy-retry.
func (s *flowState) getShape(targetURL string) (*checkout.ShapeAPIResult, error) {
	endpoint := lastPathPart(targetURL)
	for busy := 1; busy <= maxBusyRetries; busy++ {
		start := time.Now()
		result, err := checkout.GetShapeHeaders(s.ctx, checkout.ShapeAPIConfig{
			APIKey:     s.ccKey,
			UserAgent:  ua,
			Timeout:    120,
			ProductURL: referer,
			RequestURL: targetURL,
			Title:      "Login: Target",
		}, s.proxy, 1)
		elapsed := time.Since(start)
		if err != nil && strings.Contains(err.Error(), "Generator is busy") {
			log("  [CC] %s BUSY in %.1fs — sleeping 2s (busy retry %d/%d)", endpoint, elapsed.Seconds(), busy, maxBusyRetries)
			time.Sleep(2 * time.Second)
			continue
		}
		if err != nil && strings.Contains(err.Error(), "Calculation failed") {
			log("  [CC] %s CALC FAILED in %.1fs — sleeping 2s (calc retry %d/%d)", endpoint, elapsed.Seconds(), busy, maxBusyRetries)
			time.Sleep(2 * time.Second)
			continue
		}
		if err != nil {
			return nil, err
		}
		log("  [CC] %s OK in %.1fs — %d shape headers, device_info=%d fields", endpoint, elapsed.Seconds(), len(result.ShapeHeaders), len(result.DeviceInfo))
		return result, nil
	}
	return nil, fmt.Errorf("CC generator busy for %s after %d retries", endpoint, maxBusyRetries)
}

// getShapeMethod is a direct ClearCaptcha call with a configurable method.
// The stock checkout.GetShapeHeaders hardcodes Method:"POST" — for the
// reset_password endpoint (PUT) we need Method:"PUT" so CC's engine calculates
// the correct challenge. Uses the same JSON schema CC expects (clearCaptchaRequest).
// Returns only the parsed shape headers (device_info is reused from step 1).
// Retries transient "busy" / "calc failed" errors with short backoff.
func (s *flowState) getShapeMethod(targetURL, method string) (*checkout.ShapeAPIResult, error) {
	endpoint := lastPathPart(targetURL)
	for busy := 1; busy <= maxBusyRetries; busy++ {
		start := time.Now()
		result, err := s.callCCDirect(targetURL, method)
		elapsed := time.Since(start)
		if err != nil && strings.Contains(err.Error(), "Generator is busy") {
			log("  [CC-direct] %s (method=%s) BUSY in %.1fs — sleeping 2s (retry %d/%d)", endpoint, method, elapsed.Seconds(), busy, maxBusyRetries)
			time.Sleep(2 * time.Second)
			continue
		}
		if err != nil && strings.Contains(err.Error(), "Calculation failed") {
			log("  [CC-direct] %s (method=%s) CALC FAILED in %.1fs — sleeping 2s (retry %d/%d)", endpoint, method, elapsed.Seconds(), busy, maxBusyRetries)
			time.Sleep(2 * time.Second)
			continue
		}
		if err != nil {
			return nil, err
		}
		log("  [CC-direct] %s (method=%s) OK in %.1fs — %d shape headers", endpoint, method, elapsed.Seconds(), len(result.ShapeHeaders))
		return result, nil
	}
	return nil, fmt.Errorf("CC-direct %s (method=%s) failed after %d retries", endpoint, method, maxBusyRetries)
}

// callCCDirect posts a shape_cheap request with an arbitrary method in the payload.
func (s *flowState) callCCDirect(targetURL, method string) (*checkout.ShapeAPIResult, error) {
	// shape_cheap uses user:pass@host:port
	ccProxy := s.proxy
	if parts := strings.SplitN(s.proxy, ":", 4); len(parts) == 4 {
		ccProxy = parts[2] + ":" + parts[3] + "@" + parts[0] + ":" + parts[1]
	}

	payload := map[string]interface{}{
		"token":      s.ccKey,
		"uri":        referer,
		"jsurl":      "https://assets.targetimg1.com/ssx/ssx.mod.js?async",
		"proxy":      ccProxy,
		"title":      "Login: Target",
		"user_agent": ua,
		"payload": map[string]string{
			"url":    targetURL,
			"method": method,
		},
	}
	jsonBody, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(s.ctx, "POST", "http://api.clearcaptcha.com/captcha/shape_cheap", bytes.NewReader(jsonBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 125 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Code int                    `json:"code"`
		Msg  string                 `json:"msg"`
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("parse: %w (body=%s)", err, truncate(string(raw), 300))
	}
	if parsed.Code != 200 {
		return nil, fmt.Errorf("shape API error: %d - %s", parsed.Code, parsed.Msg)
	}

	shapeHeaders := make(map[string]string)
	for k, v := range parsed.Data {
		sv, ok := v.(string)
		if !ok {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(k), "x-") {
			k = "x-" + k
		}
		shapeHeaders[k] = sv
	}
	if len(shapeHeaders) == 0 {
		return nil, fmt.Errorf("no shape headers in response (body=%s)", truncate(string(raw), 300))
	}
	return &checkout.ShapeAPIResult{ShapeHeaders: shapeHeaders}, nil
}

// ---------- small helpers ----------

func buildReqHeaders(shape map[string]string, withShape bool) map[string]string {
	h := map[string]string{
		"Accept":          "application/json",
		"Accept-Language": "en-US,en;q=0.9",
		"Content-Type":    "application/json",
		"Origin":          "https://www.target.com",
		"Referer":         referer,
		"User-Agent":      ua,
		"sec-fetch-dest":  "empty",
		"sec-fetch-mode":  "cors",
		"sec-fetch-site":  "same-site",
	}
	if withShape {
		h["sec-ch-ua"] = `"Google Chrome";v="135", "Not-A.Brand";v="8", "Chromium";v="135"`
		h["sec-ch-ua-mobile"] = "?0"
		h["sec-ch-ua-platform"] = `"Windows"`
		for k, v := range shape {
			h[k] = v
		}
	}
	return h
}

// buildDeviceInfo mirrors internal/login.buildDeviceInfo — stringify every
// value, force US locale, put our UA back in.
func buildDeviceInfo(raw map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(raw)+8)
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
			if vv == float64(int64(vv)) {
				out[k] = fmt.Sprintf("%d", int64(vv))
			} else {
				out[k] = fmt.Sprintf("%v", vv)
			}
		case []interface{}, map[string]interface{}:
			b, _ := json.Marshal(vv)
			out[k] = string(b)
		default:
			b, _ := json.Marshal(vv)
			out[k] = string(b)
		}
	}
	out["language"] = "en-US"
	out["navigator_languages"] = `["en-US","en"]`
	out["timezone_offset"] = "300"
	out["navigator_platform"] = "Win32"
	out["user_agent"] = ua
	out["navigator_app_version"] = strings.TrimPrefix(ua, "Mozilla/")
	return out
}

func isShapeBlock(err error) bool {
	return err != nil && strings.Contains(err.Error(), "T83072242")
}

func lastPathPart(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	parts := strings.Split(strings.TrimRight(u.Path, "/"), "/")
	return parts[len(parts)-1]
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func safePrefix(s string, n int) string {
	if len(s) < n {
		return s
	}
	return s[:n]
}

func maskProxy(p string) string {
	if p == "" || p == "localhost" {
		return "localhost (direct)"
	}
	parts := strings.Split(p, ":")
	if len(parts) >= 2 {
		return parts[0] + ":" + parts[1] + " (masked auth)"
	}
	return p
}

// ---------- path/key resolution ----------

func findGUIRoot(override string) (string, error) {
	if override != "" {
		// If user pointed at data/, step up
		abs, _ := filepath.Abs(override)
		if filepath.Base(abs) == "data" {
			return filepath.Dir(abs), nil
		}
		return abs, nil
	}
	// Default: walk up from cwd looking for wails.json
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := cwd
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "wails.json")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	// Last-ditch: hardcoded location
	fallback := `C:\Users\zarak\Desktop\automatecookies\target_checkout_bot\eclipse-gui\eclipse-gui`
	if _, err := os.Stat(filepath.Join(fallback, "wails.json")); err == nil {
		return fallback, nil
	}
	return "", fmt.Errorf("could not find GUI root (wails.json); pass --data-dir")
}

func readCCKey(guiRoot string) (string, error) {
	// Look in several likely places
	candidates := []string{
		filepath.Join(guiRoot, "2cap.txt"),
		filepath.Join(guiRoot, "..", "2cap.txt"),
		filepath.Join(guiRoot, "..", "..", "2cap.txt"),
		filepath.Join(guiRoot, "..", "..", "..", "2cap.txt"),
	}
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err == nil {
			key := strings.TrimSpace(string(data))
			if key != "" {
				return key, nil
			}
		}
	}
	return "", fmt.Errorf("2cap.txt not found (looked in: %v); pass --cc-key", candidates)
}

func pickProxyFromAccount(guiRoot string, account *storage.Account) (string, error) {
	lp := account.LoginProxy
	if lp == "" || lp == "localhost" {
		return "localhost", nil
	}
	if !strings.HasPrefix(lp, "group:") {
		return lp, nil
	}
	groupID := strings.TrimPrefix(lp, "group:")
	// Load proxy group directly from disk (no storage manager API needed)
	path := filepath.Join(guiRoot, "data", "proxy_groups", groupID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read proxy_group file %s: %w", path, err)
	}
	var group struct {
		Name    string `json:"name"`
		Proxies []struct {
			Host     string `json:"host"`
			Port     int    `json:"port"`
			Username string `json:"username"`
			Password string `json:"password"`
		} `json:"proxies"`
	}
	if err := json.Unmarshal(data, &group); err != nil {
		return "", fmt.Errorf("parse proxy_group: %w", err)
	}
	if len(group.Proxies) == 0 {
		return "", fmt.Errorf("proxy group %q is empty", group.Name)
	}
	p := group.Proxies[mrand.Intn(len(group.Proxies))]
	log("proxy group %q has %d proxies — picked %s:%d", group.Name, len(group.Proxies), p.Host, p.Port)
	if p.Username != "" {
		return fmt.Sprintf("%s:%d:%s:%s", p.Host, p.Port, p.Username, p.Password), nil
	}
	return fmt.Sprintf("%s:%d", p.Host, p.Port), nil
}

// generatePassword generates a password that should satisfy Target's policy:
// upper + lower + digit + special, minimum 10 chars. Using 14 chars total.
func generatePassword() string {
	const (
		upper   = "ABCDEFGHJKLMNPQRSTUVWXYZ"
		lower   = "abcdefghijkmnpqrstuvwxyz"
		digits  = "23456789"
		special = "!.@#"
	)
	buf := make([]byte, 14)
	pools := []string{upper, lower, digits, special}
	// Guarantee one of each class
	for i, pool := range pools {
		buf[i] = pool[secureIntn(len(pool))]
	}
	all := upper + lower + digits + special
	for i := len(pools); i < len(buf); i++ {
		buf[i] = all[secureIntn(len(all))]
	}
	// shuffle
	for i := len(buf) - 1; i > 0; i-- {
		j := secureIntn(i + 1)
		buf[i], buf[j] = buf[j], buf[i]
	}
	return string(buf)
}

func secureIntn(n int) int {
	if n <= 0 {
		return 0
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return int(uint32(b[0])|uint32(b[1])<<8|uint32(b[2])<<16|uint32(b[3])<<24) % n
}

// ---------- logging ----------

func log(format string, args ...interface{}) {
	fmt.Printf("[test-otp-reset] "+format+"\n", args...)
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
	os.Exit(1)
}
