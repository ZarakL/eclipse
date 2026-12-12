package worker

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	neturl "net/url"
	"sort"
	"strings"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"

	"eclipse-gui/internal/checkout"
	"eclipse-gui/internal/cookies"
	"eclipse-gui/internal/logger"
	"eclipse-gui/internal/proxy"
	"eclipse-gui/internal/storage"
	"eclipse-gui/internal/validator"
	"eclipse-gui/internal/webhook"
)

// ErrATCOnlyComplete is returned by ExecuteCheckout when task.TaskType == "atc_only"
// and all ATC requests have succeeded. It signals the retry wrapper and manager
// that the task completed intentionally (not a failure) so they do not retry or
// treat it as an error.
var ErrATCOnlyComplete = errors.New("atc_only_complete")

// ErrOOSAbort is returned when the item being checked out goes out of stock
// for 10+ continuous seconds mid-flow. The manager treats this as a clean
// return to waiting â€” no error badge, no cart clear, ready for the next ping.
var ErrOOSAbort = errors.New("oos_abort")

const (
	API_KEY = "YOUR_API_KEY_HERE"

	// Post-order address redirect API keys
	postPurchaseAPIKey = "YOUR_API_KEY_HERE" // used by post_order_addresses endpoints
	guestAddressAPIKey = "YOUR_API_KEY_HERE" // used by guest_addresses endpoint

	// maxProxyErrorRetries caps how many fresh proxies we try before giving up
	// when transport-layer failures (EOF, context deadline, conn reset, etc.)
	// keep firing on the same checkout stage. 5 means we'll burn through 5
	// distinct proxies in ~50s worst case before failing the stage.
	maxProxyErrorRetries = 5

	// proxyHangTimeout is the per-request HTTP client timeout. A request that
	// fails to receive headers in this window is treated as a proxy hang and
	// triggers proxy rotation under maxProxyErrorRetries. Sized from observed
	// successful response p95 (5.6s on PRE_CHECKOUT, all other stages well under)
	// in the production checkout logs, with ~2x headroom.
	proxyHangTimeout = 10 * time.Second

	// retryUnlimited is the loop bound used when a retry limit is 0 (unlimited).
	// ~1 billion iterations; in practice the loop exits on task stop, OOS abort,
	// success, or a non-retriable error long before this is reached.
	retryUnlimited = 1 << 30
)

// fmtRetryLimit formats a retry limit for log output, showing "inf" when unlimited.
func fmtRetryLimit(n int) string {
	if n >= retryUnlimited {
		return "inf"
	}
	return fmt.Sprintf("%d", n)
}

// OrderStatusResponse represents the response from order status API
type OrderStatusResponse struct {
	ExternalOrderNumber string      `json:"external_order_number"`
	OMSOrderKey         string      `json:"oms_order_key"`
	FraudStatus         string      `json:"fraud_status"`
	PlacedDate          string      `json:"placed_date"`
	OrderLines          []OrderLine `json:"order_lines"`
}

// OrderLine represents an order line item with fulfillment details
type OrderLine struct {
	TCIN            string          `json:"tcin"`
	FulfillmentSpec FulfillmentSpec `json:"fulfillment_spec"`
}

// FulfillmentSpec contains order fulfillment and cancellation information
type FulfillmentSpec struct {
	Status FulfillmentStatus `json:"status"`
}

// FulfillmentStatus contains detailed status and cancellation reasons
type FulfillmentStatus struct {
	Code                        string `json:"code"`
	Key                         string `json:"key"`
	Date                        string `json:"date"`
	CancelReasonCode            string `json:"cancel_reason_code"`
	CancelReasonCodeDescription string `json:"cancel_reason_code_description"`
	CancelReasonText            string `json:"cancel_reason_text"`
}

// CheckoutWorker handles instant checkout execution
type CheckoutWorker struct {
	client          *http.Client
	webhookSender   *webhook.Sender
	cookiePool      cookies.CookiePoolInterface
	proxyManager    *proxy.ProxyManager
	currentProxy    string
	currentCookie   *cookies.Cookie
	lastStatusCode  int
	settings        *storage.BotSettings
	serverClient    interface {
		GetShapeAPIKey() (string, bool)
		GetTMXSolverURL() (string, bool)
		IsAPIAvailable() bool
		IsModuleEnabled(string) bool
	}
	excludedCookies map[string]bool
	// taskProxyList is the task's attached proxy group expanded into "host:port:user:pass"
	// strings. Empty = localhost (direct). Set by the caller via SetTaskProxyList
	// before calling ExecuteCheckoutWithRetry.
	taskProxyList    []string
	// rateLimitProxies is the proxy list used for 429 proxy switching.
	// Loaded from task.RateLimitProxyGroupID; falls back to taskProxyList if unset.
	rateLimitProxies []string
	lastReferenceID  string // set after each successful order placement; read by test_and_cancel
	currentTask      *storage.Task  // set at checkout start; read by clearCartTLS for address pinning
	currentEmail     string         // account email, set alongside currentTask for use in low-level helpers
	currentSKU       string         // set before ATC; used for product-page Referer
	stageReferer     string         // per-stage Referer override; empty = derive from currentSKU

	// Per-task TLS client: non-nil when TMXFingerprintVariation is enabled.
	// Routes ALL requests (ATC, pre_checkout, CVV, clearCart, etc.) through a
	// bogdanfinn TLS client that presents a consistent Chrome JA3/JA4 fingerprint
	// with the task proxy baked in â€” no direct-IP leaks from bare http.Transport.
	taskTLSClient   tls_client.HttpClient
	taskFingerprint *tmxProfile // TLS+UA profile picked per task (Chrome or Firefox depending on cookie source)
	isShape3Cookie  bool        // true when current cookie is from the Shape 3 Camoufox harvester

	// Product metadata extracted from cart_items during pre-checkout; used for webhooks.
	// Avoids the nil-MonitorConfig problem on plain checkout tasks and adds no extra API calls.
	webhookProductName string
	webhookImageURL    string

	// profileLoader lets attemptAddressRedirect look up profiles by ID at checkout time.
	// Set by the manager via SetProfileLoader before ExecuteCheckoutWithRetry.
	profileLoader func(id string) (*storage.Profile, error)

	// statusCallback is called at each checkout stage to update the task's badge in the GUI.
	// Set by the manager via SetStatusCallback before ExecuteCheckoutWithRetry.
	statusCallback func(colorKey, text string)

	// oosAbortCh is closed by the manager when the item this worker is checking out
	// goes out of stock for 10+ continuous seconds. All retry loops poll this and
	// return ErrOOSAbort immediately so the task returns to waiting cleanly.
	oosAbortCh <-chan struct{}

	// sim is set when ATC retry simulation is active. nil = simulation disabled.
	// Injects synthetic DCO/shape-block errors at the top of doWithDCORetryTLS
	// to exercise the retry logic without burning real cookies.
	sim *ATCSim
}

// NewCheckoutWorker creates a new checkout worker
func NewCheckoutWorker(dataDir string, webhookURL string, cookiePool cookies.CookiePoolInterface, proxyManager *proxy.ProxyManager, settings *storage.BotSettings, serverClient interface {
	GetShapeAPIKey() (string, bool)
	GetTMXSolverURL() (string, bool)
	IsAPIAvailable() bool
	IsModuleEnabled(string) bool
}) *CheckoutWorker {
	if err := logger.InitLogger(dataDir); err != nil {
		fmt.Printf("[CheckoutWorker] Logger init failed: %v\n", err)
	}

	return &CheckoutWorker{
		client:          &http.Client{Timeout: proxyHangTimeout},
		webhookSender:   webhook.NewSender(webhookURL),
		cookiePool:      cookiePool,
		proxyManager:    proxyManager,
		settings:        settings,
		serverClient:    serverClient,
		excludedCookies: make(map[string]bool),
	}
}

// SetSimConfig attaches a simulation interceptor to this worker.
// Call before ExecuteCheckoutWithRetry. nil config or config.Enabled=false = no-op.
func (cw *CheckoutWorker) SetSimConfig(config *ATCSimConfig) {
	if config != nil {
		cw.sim = newATCSim(config)
	}
}

// SetTaskProxyList configures the proxy rotation list for this worker's task.
// Empty list = task runs on localhost (direct). Called by the manager right
// after resolving task.ProxyGroupID, before ExecuteCheckoutWithRetry.
func (cw *CheckoutWorker) SetTaskProxyList(proxies []string) {
	cw.taskProxyList = proxies
}

// SetRateLimitProxies sets the proxy list used exclusively for 429 proxy
// switching via retryOn429. Falls back to taskProxyList when empty.
// Called by the manager after resolving task.RateLimitProxyGroupID.
func (cw *CheckoutWorker) SetRateLimitProxies(proxies []string) {
	cw.rateLimitProxies = proxies
}

// SetStatusCallback registers a callback that is invoked at each checkout stage to
// update the task's status badge in the GUI (colorKey: "amber"/"green"/"red"/"gray").
func (cw *CheckoutWorker) SetStatusCallback(fn func(colorKey, text string)) {
	cw.statusCallback = fn
}

// setBadge fires the status callback if one is registered. No-op otherwise.
func (cw *CheckoutWorker) setBadge(colorKey, text string) {
	if cw.statusCallback != nil {
		cw.statusCallback(colorKey, text)
	}
}

// SetProfileLoader registers the function used to load profiles by ID at checkout time.
// Required for the address redirect feature (ChangeAddressOnSubmit).
func (cw *CheckoutWorker) SetProfileLoader(loader func(id string) (*storage.Profile, error)) {
	cw.profileLoader = loader
}

// SetOOSAbortCh registers the channel that is closed when the item goes OOS for 10+ seconds.
func (cw *CheckoutWorker) SetOOSAbortCh(ch <-chan struct{}) {
	cw.oosAbortCh = ch
}

// isOOSAborted returns true if the OOS abort signal has been triggered.
// Reading from a nil channel in select never fires, so this is safe when unset.
func (cw *CheckoutWorker) isOOSAborted() bool {
	if cw.oosAbortCh == nil {
		return false
	}
	select {
	case <-cw.oosAbortCh:
		return true
	default:
		return false
	}
}

// InitTaskTLSClient picks a random Chrome TLS fingerprint and builds a
// bogdanfinn HttpClient that tunnels ALL task requests through the task proxy.
// Called once per checkout worker lifetime (one per alert processed).
// Picks a random Chrome TLS profile and locks the proxy for the full session.
func (cw *CheckoutWorker) InitTaskTLSClient(proxyAddr string) {

	fp := pickTMXProfile()
	cw.taskFingerprint = &fp

	opts := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(int(proxyHangTimeout.Seconds())),
		tls_client.WithClientProfile(fp.TLSProfile),
		tls_client.WithNotFollowRedirects(),
	}
	if proxyAddr != "" {
		proxyURLStr, err := proxy.ConvertToHTTPFormat(proxyAddr)
		if err == nil {
			opts = append(opts, tls_client.WithProxyUrl(proxyURLStr))
		}
	}

	tlsClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
	if err != nil {
		fmt.Printf("âš ï¸  [TLS] Failed to init task TLS client: %v â€” falling back to Go http.Transport\n", err)
		cw.taskTLSClient = nil
		cw.taskFingerprint = nil
		return
	}

	cw.taskTLSClient = tlsClient
	cw.currentProxy = proxyAddr // sync so PreloadCart and any pre-ExecuteCheckoutWithRetry calls see the right proxy
	uaShort := fp.UserAgent
	if len(uaShort) > 60 {
		uaShort = uaShort[:60] + "..."
	}
	fmt.Printf("ðŸ”’ [TLS-ON] Task TLS client active â€” profile: %s | platform: %s | proxy: %s\n",
		uaShort, fp.Platform, proxy.MaskProxy(proxyAddr))
	fmt.Printf("   sec-ch-ua: %s\n", fp.SecChUa)
}

// setTaskTLSProxy updates the proxy on the active TLS client after a rotation.
// No-op when taskTLSClient is nil (TLS-OFF path).
func (cw *CheckoutWorker) setTaskTLSProxy(newProxy string) {
	if cw.taskTLSClient == nil {
		return
	}
	if newProxy == "" {
		cw.taskTLSClient.SetProxy("")
		return
	}
	proxyURLStr, err := proxy.ConvertToHTTPFormat(newProxy)
	if err == nil {
		cw.taskTLSClient.SetProxy(proxyURLStr)
	}
}

// readBodySnippet reads up to 200 bytes from r for logging, drains the rest.
// Caller is responsible for closing r after this call.
func readBodySnippet(r io.Reader) string {
	if r == nil {
		return ""
	}
	buf := make([]byte, 200)
	n, _ := r.Read(buf)
	io.Copy(io.Discard, r)
	return string(buf[:n])
}

// doWithDCORetryTLS is the TLS-path equivalent of doWithDCORetry.
// Uses cw.taskTLSClient.Do(req) instead of http.Client.Do.
// Retries on 429 up to N times (task.RateLimitRetryPerProxy, default 100),
// then surfaces "DCO rate limited" so retryOn429 at the call site can rotate proxy.
func (cw *CheckoutWorker) doWithDCORetryTLS(req *fhttp.Request, bodyBytes []byte, label string) (*fhttp.Response, error) {
	// Simulation intercept: if sim mode is active, inject a synthetic error
	// (DCO exhaustion or AUTH_DENIED shape block) based on the call sequence.
	// nil check is safe — intercept() is a no-op on a nil receiver.
	if synErr := cw.sim.intercept(cw.currentEmail, label); synErr != nil {
		return nil, synErr
	}

	N := 100
	if cw.currentTask != nil {
		if cw.currentTask.RateLimitRetryPerProxy == 0 {
			N = retryUnlimited
		} else if cw.currentTask.RateLimitRetryPerProxy > 0 {
			N = cw.currentTask.RateLimitRetryPerProxy
		}
	}

	for attempt := 1; ; attempt++ {
		if bodyBytes != nil && attempt > 1 {
			req.Body = io.NopCloser(bytes.NewBuffer(bodyBytes))
			req.ContentLength = int64(len(bodyBytes))
		}

		resp, err := cw.taskTLSClient.Do(req)
		if err != nil {
			return nil, err
		}

		cw.lastStatusCode = resp.StatusCode
		if resp.StatusCode != 429 {
			return resp, nil
		}

		snippet := readBodySnippet(resp.Body)
		resp.Body.Close()

		if attempt == 1 {
			// Parse and log the actual Target error key/code on the first 429 of each
			// DCO cycle. Subsequent retries on the same proxy produce the same body
			// so logging once is enough and avoids flooding the checkout log.
			var parsed struct {
				ErrorKey  string `json:"errorKey"`
				ErrorCode string `json:"errorCode"`
			}
			if jsonErr := json.Unmarshal([]byte(snippet), &parsed); jsonErr != nil || parsed.ErrorKey == "" {
				parsed.ErrorKey = strings.TrimSpace(snippet)
			}
			logger.LogRateLimit429(cw.currentEmail, label, cw.currentProxy, parsed.ErrorKey, parsed.ErrorCode)
		}

		fmt.Printf("[429][%s] attempt %d/%d | proxy: %s | body: %s\n",
			label, attempt, N, cw.currentProxy, snippet)

		if attempt >= N {
			return nil, fmt.Errorf("DCO rate limited after %d attempts on %s", N, label)
		}
	}
}

// makeRequestTLS is the TLS-path implementation of makeRequest.
// Uses fhttp.NewRequest + cw.taskTLSClient.Do so every request carries the
// same Chrome JA3/JA4 fingerprint and goes through the task proxy â€” no bare
// Go http.Transport, no direct-IP leaks.
func (cw *CheckoutWorker) makeRequestTLS(method, url string, rawBody []byte, account *storage.Account, shapeHeaders map[string]string, cookie *cookies.Cookie) ([]byte, error) {
	var reqBody io.Reader
	if rawBody != nil {
		reqBody = bytes.NewBuffer(rawBody)
	}

	req, err := fhttp.NewRequest(method, url, reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create TLS request: %w", err)
	}

	// Standard headers â€” identical to makeRequest non-TLS path
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://www.target.com")
	if cw.stageReferer != "" {
		req.Header.Set("Referer", cw.stageReferer)
	} else if cw.currentSKU != "" {
		req.Header.Set("Referer", fmt.Sprintf("https://www.target.com/p/-/A-%s", cw.currentSKU))
	} else {
		req.Header.Set("Referer", "https://www.target.com/")
	}

	// sec-ch-ua headers: Chrome only. Firefox (shape3-atc cookies) has no UA Client
	// Hints â€” SecChUa == "" is the sentinel that means "skip these headers."
	if cw.taskFingerprint.SecChUa != "" {
		req.Header.Set("sec-ch-ua", cw.taskFingerprint.SecChUa)
		req.Header.Set("sec-ch-ua-mobile", "?0")
		req.Header.Set("sec-ch-ua-platform", `"`+cw.taskFingerprint.Platform+`"`)
	}
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-site", "same-site")
	req.Header.Set("x-application-name", "web")
	req.Header.Set("priority", "u=1, i")

	// UA from task fingerprint â€” always matches TLS JA3/JA4 profile
	req.Header.Set("User-Agent", cw.taskFingerprint.UserAgent)

	// Shape-owned cookie overlay (same logic as non-TLS path)
	var shapeOverlay map[string]string
	if cookie != nil && len(cookie.Cookies) > 0 {
		shapeOverlay = make(map[string]string, len(shapeOwnedCookieNames))
		for _, item := range cookie.Cookies {
			if shapeOwnedCookieNames[item.Name] && item.Value != "" {
				shapeOverlay[item.Name] = item.Value
			}
		}
	}

	var cookieHeader string
	if len(shapeOverlay) > 0 {
		cookieHeader = account.BuildCookieHeaderWithOverlay(shapeOverlay)
		fmt.Printf("   ðŸª [TLS] Cookie: account+pool overlay (overlay_keys=%d: %v)\n",
			len(shapeOverlay), mapKeys(shapeOverlay))
	} else {
		cookieHeader = account.BuildFullCookieHeader()
		fmt.Printf("   ðŸª [TLS] Cookie: account-only (no overlay)\n")
	}
	req.Header.Set("Cookie", cookieHeader)

	// Shape security headers (skip UA â€” already set from fingerprint)
	for key, value := range shapeHeaders {
		if key == "User-Agent" {
			continue
		}
		keyLower := strings.ToLower(key)
		if strings.HasPrefix(keyLower, "sec-fetch-") || strings.HasPrefix(keyLower, "sec-ch-") {
			continue
		}
		req.Header.Set(key, value)
	}

	// Update proxy on TLS client to current rotation position
	cw.setTaskTLSProxy(cw.currentProxy)

	fmt.Printf("   ðŸ”’ [TLS-ON] %s %s | proxy: %s | UA: %s...\n",
		method, req.URL.Path, proxy.MaskProxy(cw.currentProxy), cw.taskFingerprint.UserAgent[:min(50, len(cw.taskFingerprint.UserAgent))])

	// Log request details
	cw.logRequestDetails("API Request [TLS]", method, url, http.Header(req.Header), rawBody, cookie, shapeHeaders)

	dcoLabel := method + " " + req.URL.Path
	startTime := time.Now()
	resp, err := cw.doWithDCORetryTLS(req, rawBody, dcoLabel)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	duration := time.Since(startTime)
	defer resp.Body.Close()

	cw.lastStatusCode = resp.StatusCode
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	cw.logResponseDetails(resp.StatusCode, http.Header(resp.Header), body, duration)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if isShapeBlock(nil, body) {
			return nil, fmt.Errorf("AUTH_DENIED (Status %d): %s", resp.StatusCode, string(body))
		}
		if resp.StatusCode >= 400 {
			var errorResponse struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Alerts  []struct {
					Code    string `json:"code"`
					Message string `json:"message"`
					Action  string `json:"action"`
				} `json:"alerts"`
			}
			if err := json.Unmarshal(body, &errorResponse); err == nil && errorResponse.Code != "" {
				alertParts := ""
				for _, alert := range errorResponse.Alerts {
					if alert.Code != "" {
						alertParts += " [" + alert.Code + "]"
					}
					if alert.Action != "" {
						alertParts += " [action:" + alert.Action + "]"
					}
					if alert.Message != "" {
						alertParts += " " + alert.Message
					}
				}
				return nil, fmt.Errorf("%s: %s%s (Status %d)", errorResponse.Code, errorResponse.Message, alertParts, resp.StatusCode)
			}
		}
		return nil, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	return body, nil
}

// pickProxyForAttempt returns the proxy at position `attempt % len(list)`.
// Returns "" when the task has no proxy list (localhost/direct). Rotation
// wraps indefinitely â€” never errors from exhaustion.
func (cw *CheckoutWorker) pickProxyForAttempt(attempt int) string {
	if len(cw.taskProxyList) == 0 {
		return ""
	}
	if attempt < 0 {
		attempt = 0
	}
	return cw.taskProxyList[attempt%len(cw.taskProxyList)]
}

// hasTaskProxyGroup returns true when a proxy group is attached to this worker's task.
func (cw *CheckoutWorker) hasTaskProxyGroup() bool {
	return len(cw.taskProxyList) > 0
}

// getShapeHeadersForCheckout pulls a fresh Shape header SET from the pool.
// Priority: (1) ClearCaptcha API cookies, (2) browser-harvested cookies,
// (3) on-demand ClearCaptcha API call if the module is enabled.
//
// IMPORTANT: This function NEVER falls back to the previous in-flight header
// set (`redisHeaders`) or to `account.ShapeHeaders`. If the pool is empty and
// the on-demand API is unavailable, it returns an error. Callers must abort
// the ATC/retry loop â€” every ATC request needs an unused, fresh full set.
// Mixing or reusing sets produces `T83072242 _ERR_AUTH_DENIED`.
//
// The `redisHeaders` parameter is accepted for signature compatibility but
// intentionally unused (previous behavior was to echo it back as a
// "redis-fallback", which masked every pool-empty condition with a guaranteed
// 401). A follow-up should remove the parameter entirely.
func (cw *CheckoutWorker) getShapeHeadersForCheckout(account *storage.Account, task *storage.Task, redisHeaders map[string]string, sku string) (map[string]string, string, error) {
	_ = redisHeaders // deliberately unused â€” see doc comment above

	// 1. Try API cookies from pool first
	if cw.cookiePool != nil {
		cookie, err := cw.cookiePool.GetBestCookieBySource("shape-api")
		if err == nil && cookie != nil {
			if headers := cw.extractHeadersFromCookie(cookie); headers != nil {
				cw.currentCookie = cookie
				cw.updateProfileForCookie(cookie)
				account.ShapeHeaders = headers
				account.ShapeHeadersSource = "shape-api-pool"
				fmt.Printf("[%s] Shape cookie from pool (API, cookie %s, age: %s)\n",
					account.Email, cookie.ID[:min(8, len(cookie.ID))], cookie.GetAge().Truncate(time.Second))
				return headers, "shape-api-pool", nil
			}
		}

		// 2. Try any cookie from pool (browser-harvested, may be shape2-atc or shape3-atc)
		cookie, err = cw.cookiePool.GetBestCookie()
		if err == nil && cookie != nil {
			if headers := cw.extractHeadersFromCookie(cookie); headers != nil {
				cw.currentCookie = cookie
				cw.updateProfileForCookie(cookie)
				account.ShapeHeaders = headers
				account.ShapeHeadersSource = "cookie-pool"
				fmt.Printf("[%s] Shape cookie from pool (browser, cookie %s, source: %s, age: %s)\n",
					account.Email, cookie.ID[:min(8, len(cookie.ID))], cookie.Metadata.Source, cookie.GetAge().Truncate(time.Second))
				return headers, "cookie-pool", nil
			}
		}
	}

	// 3. Pool exhausted â€” try on-demand API if module enabled (live check)
	if cw.serverClient != nil && cw.serverClient.IsModuleEnabled("api_harvester") {
		apiKey, ok := cw.serverClient.GetShapeAPIKey()
		if ok && apiKey != "" {
			fmt.Printf("[%s] Pool exhausted, on-demand API call...\n", account.Email)

			// Bounded context for the fallback Shape fetch. Full worker-ctx propagation
			// through ExecuteCheckout is a follow-up; this narrow scope (90s cap) at
			// least lets the HTTP call be cut short by its own deadline if the proxy hangs.
			shapeCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()

			config := checkout.ShapeAPIConfig{
				APIKey:     apiKey,
				UserAgent:  task.UserAgent,
				Timeout:    30,
				ProductURL: fmt.Sprintf("https://www.target.com/p/A-%s", sku),
				Title:      "Target : Expect More. Pay Less.",
			}

			result, err := checkout.GetShapeHeaders(shapeCtx, config, cw.currentProxy, 2)
			if err == nil {
				account.ShapeHeaders = result.ShapeHeaders
				account.ShapeHeadersSource = "shape-api-ondemand"
				cw.currentCookie = nil // on-demand result has no pool cookie backing
				return result.ShapeHeaders, "shape-api-ondemand", nil
			}
			fmt.Printf("[%s] On-demand API failed: %v\n", account.Email, err)
		}
	}

	// 4. Pool empty + on-demand unavailable/failed. Hold and poll the pool for a
	// short window before giving up â€” during heavy waves the pool transiently
	// drains because tasks consume cookies faster than harvesters deposit, but a
	// fresh deposit usually lands within a few seconds. Mirrors the pattern in
	// waitForFreshCookie. Pool reads only â€” do NOT re-hit on-demand on a tight
	// cadence (it already tried once above and failure was structural).
	if cw.cookiePool != nil {
		const poolWaitTotal = 10 * time.Second
		const poolPollInterval = 200 * time.Millisecond
		deadline := time.Now().Add(poolWaitTotal)
		fmt.Printf("[%s] Pool exhausted, holding up to %s for fresh deposit...\n", account.Email, poolWaitTotal)

		for time.Now().Before(deadline) {
			time.Sleep(poolPollInterval)

			// Try shape-api source first (preferred), then any cookie.
			cookie, err := cw.cookiePool.GetBestCookieBySource("shape-api")
			if err == nil && cookie != nil {
				if headers := cw.extractHeadersFromCookie(cookie); headers != nil {
					cw.currentCookie = cookie
					cw.updateProfileForCookie(cookie)
					account.ShapeHeaders = headers
					account.ShapeHeadersSource = "shape-api-pool"
					fmt.Printf("[%s] Pool refilled after %s wait (API, cookie %s)\n",
						account.Email, time.Since(deadline.Add(-poolWaitTotal)).Truncate(100*time.Millisecond),
						cookie.ID[:min(8, len(cookie.ID))])
					return headers, "shape-api-pool", nil
				}
			}

			cookie, err = cw.cookiePool.GetBestCookie()
			if err == nil && cookie != nil {
				if headers := cw.extractHeadersFromCookie(cookie); headers != nil {
					cw.currentCookie = cookie
					cw.updateProfileForCookie(cookie)
					account.ShapeHeaders = headers
					account.ShapeHeadersSource = "cookie-pool"
					fmt.Printf("[%s] Pool refilled after %s wait (browser, cookie %s, source: %s)\n",
						account.Email, time.Since(deadline.Add(-poolWaitTotal)).Truncate(100*time.Millisecond),
						cookie.ID[:min(8, len(cookie.ID))], cookie.Metadata.Source)
					return headers, "cookie-pool", nil
				}
			}
		}

		fmt.Printf("[%s] Pool exhaustion timeout (waited %s, no deposit)\n", account.Email, poolWaitTotal)
	}

	// 5. Pool stayed empty + on-demand unavailable. NO fallback â€” abort the retry.
	return nil, "", fmt.Errorf("pool exhausted and on-demand API unavailable â€” no fresh Shape set")
}

// ApplyFirefoxTLS switches the task TLS client to Firefox_135 for shape3-atc cookies.
// Called by the manager right after InitTaskTLSClient when the initial pool cookie
// is shape3-atc, so the very first ATC request presents Firefox JA4 + Firefox UA.
func (cw *CheckoutWorker) ApplyFirefoxTLS(proxyAddr string) {
	cw.taskFingerprint = &ffShape3Profile
	cw.isShape3Cookie = true

	opts := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(int(proxyHangTimeout.Seconds())),
		tls_client.WithClientProfile(ffShape3Profile.TLSProfile),
		tls_client.WithNotFollowRedirects(),
	}
	if proxyAddr != "" {
		if proxyURLStr, err := proxy.ConvertToHTTPFormat(proxyAddr); err == nil {
			opts = append(opts, tls_client.WithProxyUrl(proxyURLStr))
		}
	}
	if newClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...); err == nil {
		cw.taskTLSClient = newClient
		fmt.Printf("   ðŸ¦Š [TLS] Firefox_135 applied for shape3-atc initial cookie\n")
	} else {
		fmt.Printf("   âš ï¸  [TLS] Firefox_135 init failed: %v â€” falling back to Chrome\n", err)
	}
}

// updateProfileForCookie switches the task TLS profile based on the cookie source.
// Shape 3 cookies (Camoufox Firefox 135) require Firefox_135 TLS + Firefox UA.
// All other sources (shape-api, shape2-atc) keep the Chrome profile set at task init.
func (cw *CheckoutWorker) updateProfileForCookie(cookie *cookies.Cookie) {
	if cookie == nil {
		return
	}
	isShape3 := cookie.Metadata.Source == "shape3-atc"
	cw.isShape3Cookie = isShape3

	if isShape3 {
		cw.taskFingerprint = &ffShape3Profile
		// Rebuild the TLS client with Firefox_135 profile to ensure JA4 matches.
		if cw.taskTLSClient != nil {
			opts := []tls_client.HttpClientOption{
				tls_client.WithTimeoutSeconds(int(proxyHangTimeout.Seconds())),
				tls_client.WithClientProfile(ffShape3Profile.TLSProfile),
				tls_client.WithNotFollowRedirects(),
			}
			if cw.currentProxy != "" {
				if proxyURLStr, err := proxy.ConvertToHTTPFormat(cw.currentProxy); err == nil {
					opts = append(opts, tls_client.WithProxyUrl(proxyURLStr))
				}
			}
			if newClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...); err == nil {
				cw.taskTLSClient = newClient
				fmt.Printf("   ðŸ¦Š [TLS] Switched to Firefox_135 profile for shape3-atc cookie %s\n",
					cookie.ID[:min(8, len(cookie.ID))])
			}
		}
	} else if cw.isShape3Cookie {
		// Switching BACK from Firefox to Chrome (next cookie is not shape3).
		// Re-init with a fresh Chrome profile.
		fp := pickTMXProfile()
		cw.taskFingerprint = &fp
		cw.isShape3Cookie = false
		if cw.taskTLSClient != nil {
			opts := []tls_client.HttpClientOption{
				tls_client.WithTimeoutSeconds(int(proxyHangTimeout.Seconds())),
				tls_client.WithClientProfile(fp.TLSProfile),
				tls_client.WithNotFollowRedirects(),
			}
			if cw.currentProxy != "" {
				if proxyURLStr, err := proxy.ConvertToHTTPFormat(cw.currentProxy); err == nil {
					opts = append(opts, tls_client.WithProxyUrl(proxyURLStr))
				}
			}
			if newClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...); err == nil {
				cw.taskTLSClient = newClient
			}
		}
	}
}

// extractHeadersFromCookie converts cookie.ShapeData to map[string]string.
func (cw *CheckoutWorker) extractHeadersFromCookie(cookie *cookies.Cookie) map[string]string {
	if cookie.ShapeData == nil || len(cookie.ShapeData) == 0 {
		return nil
	}
	headers := make(map[string]string, len(cookie.ShapeData))
	for k, v := range cookie.ShapeData {
		if strVal, ok := v.(string); ok {
			headers[k] = strVal
		}
	}
	if len(headers) == 0 {
		return nil
	}
	return headers
}

// ExecuteCheckout executes the complete checkout sequence for a product.
// `shapeSource` is the harvester origin tag of `shapeHeaders` (e.g. "shape-api"
// from ClearCaptcha, "shape2-atc" from the browser harvester). It flows into
// addToCart for the per-attempt provenance log.
func (cw *CheckoutWorker) ExecuteCheckout(account *storage.Account, profile *storage.Profile, task *storage.Task, skus []string, productNames []string, productURLs []string, quantities []int, cookieID string, shapeHeaders map[string]string, shapeSource string) error {
	// Validate input arrays
	if len(skus) != len(quantities) || len(skus) != len(productNames) || len(skus) != len(productURLs) {
		return fmt.Errorf("input array length mismatch (skus: %d, quantities: %d, productNames: %d, productURLs: %d)",
			len(skus), len(quantities), len(productNames), len(productURLs))
	}

	// Read fast_mode flag from task
	useFastMode := task.FastMode

	// Log which mode we're using
	if useFastMode {
		fmt.Printf("âš¡ [%s] Using Fast Mode (Buy Now flow)\n", account.Email)
	} else {
		fmt.Printf("ðŸ¢ [%s] Normal checkout flow\n", account.Email)
	}

	// Use task-specific quantity if set (overrides alert quantity)
	if task.Quantity > 0 {
		fmt.Printf("ðŸ”¢ [%s] Using task-specific quantity: %d (overriding alert quantities)\n",
			account.Email, task.Quantity)
		for i := range quantities {
			quantities[i] = task.Quantity
		}
	}

	// ðŸ• TIMING INFRASTRUCTURE: Track operation durations for performance analysis
	checkoutStartTime := time.Now()
	var shapeHeadersTime, proxySetupTime, atcTime, preCheckoutTime, cvvTime, finalCheckoutTime time.Duration
	fmt.Printf("[%s] ðŸ• Checkout initiated at %s\n", account.Email, checkoutStartTime.Format("15:04:05.000"))

	// Determine if this is multi-cart
	isMultiCart := len(skus) > 1

	// Create display strings for logging (combine all SKUs/products if multi-cart)
	var skuDisplay, productDisplay string
	if isMultiCart {
		skuDisplay = strings.Join(skus, " + ")
		productDisplay = strings.Join(productNames, " + ")
	} else {
		skuDisplay = skus[0]
		productDisplay = productNames[0]
	}

	// Use pre-assigned proxy (assigned at task start from the task's proxy group,
	// or empty string for localhost/direct).
	proxySetupStart := time.Now()
	var proxyAddr string
	var maskedProxy string
	cw.currentProxy = task.AssignedProxy
	proxyAddr = task.AssignedProxy
	if proxyAddr == "" {
		maskedProxy = "localhost"
		fmt.Printf("ðŸŒ [%s] Using localhost (direct, no proxy group attached)\n", account.Email)
	} else {
		maskedProxy = proxy.MaskProxy(proxyAddr)
		fmt.Printf("ðŸŒ [%s] Using task proxy: %s\n", account.Email, maskedProxy)
	}
	proxySetupTime = time.Since(proxySetupStart)
	fmt.Printf("[%s] âœ… Proxy ready (took %s)\n", account.Email, proxySetupTime)

	// Proxy release: only relevant for the legacy ProxyManager path, which no
	// longer feeds this function. When the task has a proxy group (or runs on
	// localhost), there's nothing to release â€” rotation is stateless.
	defer func() {
		if proxyAddr == "" || cw.hasTaskProxyGroup() {
			return // no-op for localhost or task-group path
		}
		putOnCooldown := (cw.lastStatusCode == 401 || cw.lastStatusCode == 429)
		if err := cw.proxyManager.ReleaseProxy(proxyAddr, putOnCooldown); err != nil {
			fmt.Printf("âš ï¸  [%s] Failed to release proxy: %v\n", account.Email, err)
		}
		if putOnCooldown {
			fmt.Printf("â„ï¸  [%s] Proxy %s put on cooldown (status: %d)\n",
				account.Email, maskedProxy, cw.lastStatusCode)
		} else {
			fmt.Printf("âœ… [%s] Proxy %s released (available immediately)\n",
				account.Email, maskedProxy)
		}
	}()

	// Store task + cookie for fingerprint/address consistency across all functions
	cw.currentTask = task
	cw.currentEmail = account.Email
	if cw.cookiePool != nil && cookieID != "" {
		if cookie, err := cw.cookiePool.GetCookieById(cookieID); err == nil && cookie != nil {
			cw.currentCookie = cookie
		}
	}

	// Log attempt start (show all SKUs if multi-cart)
	if isMultiCart {
		skuDisplay := strings.Join(skus, " + ")
		productDisplay := strings.Join(productNames, " + ")
		logger.LogAttemptStart(account.Email, skuDisplay, productDisplay, cw.currentProxy)
	} else {
		logger.LogAttemptStart(account.Email, skus[0], productNames[0], cw.currentProxy)
	}

	// Get Shape headers (wait for Shape API in concurrent mode, or use pre-fetched headers)
	shapeHeadersStart := time.Now()
	var finalHeaders map[string]string
	var source string

	if shapeHeaders != nil {
		finalHeaders = shapeHeaders
		source = shapeSource
		if source == "" {
			source = "cookie-pool"
		}
		shapeHeadersTime = time.Since(shapeHeadersStart)
		fmt.Printf("[%s] Using Shape headers from pool (%d headers, source=%s)\n", account.Email, len(shapeHeaders), source)
	} else {
		return fmt.Errorf("no shape headers available")
	}

	// Safe string slicing for user-agent display
	uaDisplay := task.UserAgent
	if len(uaDisplay) > 50 {
		uaDisplay = uaDisplay[:50] + "..."
	}

	fmt.Printf("ðŸ” [%s] Using Shape headers from: %s (Proxy: %s, UA: %s)\n",
		account.Email, source, cw.currentProxy, uaDisplay)

	// Use finalHeaders for all subsequent requests
	shapeHeaders = finalHeaders

	// Outer inventory retry loop â€” restarts entire checkout flow on OOS
	outerInventoryRetries := 0

	for { // inventory retry loop â€” broken by success or max retries

	// Step 1: Add all items to cart sequentially
	if isMultiCart {
		fmt.Printf("ðŸ›’ [%s] MULTI-CART MODE: Adding %d items to cart sequentially...\n", account.Email, len(skus))
	}

	// ðŸ• TIMING: ATC (Add-to-Cart) phase
	atcStart := time.Now()
	var err error
	for i, sku := range skus {
		cw.currentSKU = sku
		quantity := quantities[i]
		productName := productNames[i]

		if isMultiCart {
			cw.setBadge("amber", fmt.Sprintf("Adding to Cart %d/%d", i+1, len(skus)))
			fmt.Printf("ðŸ›’ [%s] [Task: %s] Adding item %d/%d: %d x SKU %s to cart...\n",
				account.Email, task.ID, i+1, len(skus), quantity, sku)
		} else {
			cw.setBadge("amber", "Adding to Cart")
			fmt.Printf("ðŸ›’ [%s] [Task: %s] Adding %d x SKU %s to cart...\n", account.Email, task.ID, quantity, sku)
		}

		err = cw.retryOn429("ATC_"+sku, account, func() error {
			var e error
			_, finalHeaders, e = cw.addToCart(account, task, sku, quantity, cookieID, shapeHeaders, source)
			return e
		})
		if err != nil {
			// ATC failed after retries - clear cart and fail
			if isMultiCart {
				fmt.Printf("âŒ [%s] ATC failed for SKU %s (item %d/%d): %v\n",
					account.Email, sku, i+1, len(skus), err)
				fmt.Printf("ðŸ—‘ï¸  [%s] Clearing cart due to partial ATC failure...\n", account.Email)
				clearErr := cw.clearCart(account, shapeHeaders)
				if clearErr != nil {
					fmt.Printf("   âš ï¸  [%s] Cart clearing failed: %v\n", account.Email, clearErr)
					fmt.Printf("   â„¹ï¸  [%s] Cart will be cleared at next task start (defensive behavior)\n", account.Email)
				} else {
					fmt.Printf("   âœ… [%s] Cart cleared successfully\n", account.Email)
				}

				// Calculate total quantity for webhook
				totalQty := 0
				for _, qty := range quantities {
					totalQty += qty
				}

				skuDisplay := strings.Join(skus, " + ")
				logger.LogAttemptEnd(account.Email, skuDisplay, "FAILED", "",
					fmt.Sprintf("Multi-cart ATC failed on item %d/%d: %v", i+1, len(skus), err))
				browserProfile := ""
				if cw.currentCookie != nil {
					browserProfile = cw.currentCookie.Metadata.BrowserProfile
				}
				cw.webhookSender.SendATCFailure(account.Email, skuDisplay, strings.Join(productNames, " + "), err.Error(), totalQty, browserProfile)
				return fmt.Errorf("multi-cart ATC failed on item %d/%d (SKU %s): %w", i+1, len(skus), sku, err)
			} else {
				logger.LogAttemptEnd(account.Email, sku, "FAILED", "", fmt.Sprintf("ATC Failed: %v", err))
				browserProfile := ""
				if cw.currentCookie != nil {
					browserProfile = cw.currentCookie.Metadata.BrowserProfile
				}
				cw.webhookSender.SendATCFailure(account.Email, sku, productName, err.Error(), quantity, browserProfile)
				return fmt.Errorf("add to cart failed: %w", err)
			}
		}

		// Update shapeHeaders with the latest successful headers
		shapeHeaders = finalHeaders

		if isMultiCart {
			fmt.Printf("âœ… [%s] Item %d/%d added to cart (SKU: %s, qty: %d)\n",
				account.Email, i+1, len(skus), sku, quantity)
		} else {
			fmt.Printf("âœ… [%s] Item added to cart (qty: %d)\n", account.Email, quantity)
		}

	}
	atcTime = time.Since(atcStart)
	cw.currentSKU = ""
	cw.stageReferer = "https://www.target.com/cart"
	fmt.Printf("[%s] âœ… [1/3] ATC completed (took %s)\n", account.Email, atcTime)

	// Stop on ATC mode: stop here â€” do not proceed to pre-checkout or final checkout.
	if task.StopOnATC {
		fmt.Printf("ðŸ›’ [%s] [STOP ON ATC] Cart added â€” stopping before checkout\n", account.Email)
		return ErrATCOnlyComplete
	}

	// Step 1.5: Validate cart contents (multi-cart only)
	if isMultiCart {
		fmt.Printf("ðŸ” [%s] Validating multi-cart contents (%d SKUs)...\n", account.Email, len(skus))
		if err := cw.retryOn429("VALIDATE_MULTI_CART", account, func() error {
			return cw.validateMultiCart(account, task, skus, quantities, shapeHeaders)
		}); err != nil {
			fmt.Printf("âŒ [%s] Cart validation failed: %v\n", account.Email, err)
			fmt.Printf("ðŸ—‘ï¸  [%s] Clearing cart due to validation failure...\n", account.Email)
			clearErr := cw.clearCart(account, shapeHeaders)
			if clearErr != nil {
				fmt.Printf("   âš ï¸  [%s] Cart clearing failed: %v\n", account.Email, clearErr)
				fmt.Printf("   â„¹ï¸  [%s] Cart will be cleared at next task start (defensive behavior)\n", account.Email)
			} else {
				fmt.Printf("   âœ… [%s] Cart cleared successfully\n", account.Email)
			}

			// Calculate total quantity for webhook
			totalQty := 0
			for _, qty := range quantities {
				totalQty += qty
			}

			skuDisplay := strings.Join(skus, " + ")
			logger.LogAttemptEnd(account.Email, skuDisplay, "FAILED", "",
				fmt.Sprintf("Cart validation failed: %v", err))
			cw.webhookSender.SendCheckoutFailure(account.Email, skus[0], productDisplay,
				"Cart Validation", err.Error(), totalQty, profile.Name, cw.productImageURL(skus[0]), proxyHost(cw.currentProxy))
			return fmt.Errorf("cart validation failed: %w", err)
		}
		fmt.Printf("âœ… [%s] Cart validated successfully - all %d items present with correct quantities\n",
			account.Email, len(skus))
	}

	// Step 2: Pre-Checkout (required by Target - always run)
	cw.stageReferer = "https://www.target.com/checkout/start"
	var cartID, paymentInstructionID, tmxReferenceID string // Declare outside for scope
	preCheckoutStart := time.Now()
	cw.setBadge("amber", "Pre-Checkout")
	fmt.Printf("ðŸ”„ [%s] Running pre-checkout...\n", account.Email)
	err = cw.retryOn429("PRE_CHECKOUT", account, func() error {
		var e error
		cartID, paymentInstructionID, tmxReferenceID, e = cw.preCheckout(account, task, cookieID, shapeHeaders)
		return e
	})
	if err != nil {
		// Cart drift detected at Pre-Checkout (e.g., Target wiped the cart between
		// ATC success and Pre-Checkout â€” item moved to SFL, inventory aggregator
		// said no, etc.). Recovery is the same as Final Checkout cart drift:
		// clearCart â†’ re-ATC â†’ re-PreCheckout â†’ re-CVV â†’ re-Final, capped at 3.
		if isCartLost(err.Error()) {
			outerInventoryRetries++
			const maxFullFlowRetries = 3
			if outerInventoryRetries <= maxFullFlowRetries {
				fmt.Printf("ðŸ“¦ [%s] Cart drift on PRE_CHECKOUT â€” retry %d/%d, clearing cart + restarting from ATC...\n",
					account.Email, outerInventoryRetries, maxFullFlowRetries)
				cw.clearCart(account, shapeHeaders)
				freshHeaders, source, freshErr := cw.getShapeHeadersForCheckout(account, task, shapeHeaders, skuDisplay)
				if freshErr == nil {
					shapeHeaders = freshHeaders
					if cw.currentCookie != nil {
						cookieID = cw.currentCookie.ID
					}
					fmt.Printf("   [%s] Fresh Shape pulled for restart (source: %s)\n", account.Email, source)
				}
				time.Sleep(100 * time.Millisecond)
				continue // restart entire checkout flow
			}
			logger.LogAttemptEnd(account.Email, skuDisplay, "INVENTORY_UNAVAILABLE", "",
				fmt.Sprintf("Cart drift at Pre-Checkout (after %d full-flow retries)", outerInventoryRetries))
			fmt.Printf("ðŸ“¦ [%s] Returning to waiting after %d full-flow retries (Pre-Checkout cart drift)\n",
				account.Email, outerInventoryRetries)
			return fmt.Errorf("inventory unavailable (Pre-Checkout cart drift): %w", err)
		}

		// Calculate total quantity for webhook
		totalQty := 0
		for _, qty := range quantities {
			totalQty += qty
		}

		logger.LogAttemptEnd(account.Email, skuDisplay, "FAILED", "", fmt.Sprintf("Pre-Checkout Failed: %v", err))
		cw.webhookSender.SendCheckoutFailure(account.Email, skus[0], productDisplay, "Pre-Checkout", err.Error(), totalQty, profile.Name, cw.productImageURL(skus[0]), proxyHost(cw.currentProxy))
		return fmt.Errorf("pre-checkout failed: %w", err)
	}
	preCheckoutTime = time.Since(preCheckoutStart)
	fmt.Printf("[%s] âœ… [2/3] Pre-Checkout completed (took %s)\n", account.Email, preCheckoutTime)

	// Refresh productDisplay from name extracted during pre-checkout (local monitor sends no titles).
	if cw.webhookProductName != "" && !isMultiCart && productNames[0] == "" {
		productNames[0] = cw.webhookProductName
		productDisplay = cw.webhookProductName
	}
	fmt.Printf("âœ… [%s] Cart ID: %s, Payment Instruction ID: %s\n", account.Email, cartID[:16]+"...", paymentInstructionID[:16]+"...")

	// Step 2.5: Fire TMX fraud session concurrently while CVV runs.
	// Target's backend queries TMX using cart.reference_id as the session_id at
	// order submission time. We must register a session under that ID with the
	// same IP before the final checkout POST arrives.
	// Snapshot the proxy NOW â€” after any DCO rotations that happened during
	// preCheckout, cw.currentProxy holds the winning IP we need TMX bound to.
	tmxProxy := cw.currentProxy
	tmxDone := make(chan error, 1)
	if tmxReferenceID != "" {
		go func() {
			tmxDone <- cw.solveTMX(tmxReferenceID, tmxProxy, account.Email)
		}()
	} else {
		// No reference_id â€” close the channel immediately so the wait below returns
		close(tmxDone)
	}

	// Step 3: Submit CVV (conditionally skipped in Fast Mode)
	cw.stageReferer = "https://www.target.com/checkout"
	if task.FastMode {
		// Fast Mode: Skip CVV submission only
		fmt.Printf("âš¡ [%s] Fast Mode: Skipping CVV submission\n", account.Email)
		cvvTime = 0
	} else {
		// Normal Mode: Submit CVV
		cvvStart := time.Now()
		cw.setBadge("amber", "Submitting CVV")
		fmt.Printf("ðŸ” [%s] Submitting CVV...\n", account.Email)
		if err := cw.retryOn429("SUBMIT_CVV", account, func() error {
			return cw.submitCVV(account, profile, cookieID, cartID, paymentInstructionID, shapeHeaders)
		}); err != nil {
			// Calculate total quantity for webhook
			totalQty := 0
			for _, qty := range quantities {
				totalQty += qty
			}

			logger.LogAttemptEnd(account.Email, skuDisplay, "FAILED", "", fmt.Sprintf("CVV Submission Failed: %v", err))
			cw.webhookSender.SendCheckoutFailure(account.Email, skus[0], productDisplay, "CVV Submission", err.Error(), totalQty, profile.Name, cw.productImageURL(skus[0]), proxyHost(cw.currentProxy))
			return fmt.Errorf("CVV submission failed: %w", err)
		}
		cvvTime = time.Since(cvvStart)
		fmt.Printf("[%s] âœ… CVV submitted (took %s)\n", account.Email, cvvTime)
	}

	// Wait for TMX solve to finish before final checkout.
	// TMX is soft-fail: if the solver is unavailable or times out we log a warning
	// and proceed â€” a missing session is still better than an aborted order.
	select {
	case tmxErr, ok := <-tmxDone:
		if ok && tmxErr != nil {
			fmt.Printf("âš ï¸  [%s] TMX solve warning (proceeding): %v\n", account.Email, tmxErr)
		}
	case <-time.After(25 * time.Second):
		fmt.Printf("âš ï¸  [%s] TMX solve timed out after 25s â€” proceeding with final checkout\n", account.Email)
	}

	// Step 4: Final Checkout â€” 429 handled by retryOn429 (N retries Ã— K proxy switches).
	finalCheckoutStart := time.Now()
	cw.setBadge("amber", "Placing Order")
	fmt.Printf("ðŸš€ [%s] Submitting final checkout...\n", account.Email)
	var orderID, referenceID, total, cartState string
	err = cw.retryOn429("FINAL_CHECKOUT", account, func() error {
		var e error
		orderID, referenceID, total, cartState, e = cw.finalCheckoutWithRetry(account, profile, task, cookieID, cartID, paymentInstructionID, shapeHeaders, skuDisplay, productDisplay)
		return e
	})
	if err != nil {
		// Check if payment was declined â€” stop the task, don't retry
		if strings.Contains(err.Error(), "payment_declined") {
			logger.LogAttemptEnd(account.Email, skuDisplay, "FAILED", "", "Payment Declined")
			fmt.Printf("ðŸ’³ [%s] Payment declined - task stopped\n", account.Email)
			return fmt.Errorf("payment_declined: %w", err)
		}

		// Check if this is cart drift / inventory error â€” retry full ATCâ†’Preâ†’CVVâ†’Final
		// cycle up to 3 times. Cart drift = Target wiped/invalidated the cart mid-flow
		// (item moved to SFL, cart comparison failure, reservation failure, etc.).
		// Recovery requires a fresh ATC because the existing cart is gone server-side.
		if isCartLost(err.Error()) {
			outerInventoryRetries++
			const maxFullFlowRetries = 3
			if outerInventoryRetries <= maxFullFlowRetries {
				fmt.Printf("ðŸ“¦ [%s] Cart drift retry %d/%d â€” clearing cart + restarting from ATC...\n",
					account.Email, outerInventoryRetries, maxFullFlowRetries)
				cw.clearCart(account, shapeHeaders)
				// Pull fresh Shape cookies for the new ATC attempt
				freshHeaders, source, freshErr := cw.getShapeHeadersForCheckout(account, task, shapeHeaders, skuDisplay)
				if freshErr == nil {
					shapeHeaders = freshHeaders
					if cw.currentCookie != nil {
						cookieID = cw.currentCookie.ID
					}
					fmt.Printf("   [%s] Fresh Shape pulled for restart (source: %s)\n", account.Email, source)
				}
				time.Sleep(100 * time.Millisecond)
				continue // restart entire checkout flow
			}
			logger.LogAttemptEnd(account.Email, skuDisplay, "INVENTORY_UNAVAILABLE", "",
				fmt.Sprintf("Cart drift / OOS (after %d full-flow retries)", outerInventoryRetries))
			fmt.Printf("ðŸ“¦ [%s] Returning to waiting after %d full-flow retries\n", account.Email, outerInventoryRetries)
			return fmt.Errorf("inventory unavailable (424): %w", err)
		}

		// Check if Shape blocked after max retries (API mode)
		if strings.Contains(err.Error(), "shape_blocked_max_retries") {
			logger.LogAttemptEnd(account.Email, skuDisplay, "SHAPE_BLOCKED", "", "AUTH_DENIED after max retries")
			fmt.Printf("ðŸ›¡ï¸ [%s] Returning to waiting (Shape blocked after max retries)\n", account.Email)
			return fmt.Errorf("shape_blocked_max_retries: %w", err)
		}

		// Calculate total quantity for webhook
		totalQty := 0
		for _, qty := range quantities {
			totalQty += qty
		}

		logger.LogAttemptEnd(account.Email, skuDisplay, "FAILED", "", fmt.Sprintf("Final Checkout Failed: %v", err))
		cw.webhookSender.SendCheckoutFailure(account.Email, skus[0], productDisplay, "Final Checkout", err.Error(), totalQty, profile.Name, cw.productImageURL(skus[0]), proxyHost(cw.currentProxy))
		return fmt.Errorf("final checkout failed: %w", err)
	}
	finalCheckoutTime = time.Since(finalCheckoutStart)
	fmt.Printf("[%s] âœ… [3/3] Final Checkout completed (took %s)\n", account.Email, finalCheckoutTime)

	fmt.Printf("âœ… [%s] ORDER PLACED! Order ID: %s, Reference ID: %s, Total: %s\n", account.Email, orderID, referenceID, total)
	cw.lastReferenceID = referenceID

	// Wait for Target's backend to process fraud checks and inventory validation
	// Target's order processing is asynchronous - cancellations appear 2-5 seconds after checkout
	cw.setBadge("amber", "Verifying Order")
	fmt.Printf("â³ [%s] Waiting 5 seconds for order validation...\n", account.Email)
	time.Sleep(5 * time.Second)

	// Step 5: Verify Order Status (detect instant cancellations)
	fmt.Printf("ðŸ” [%s] Verifying order status...\n", account.Email)
	orderStatus, err := cw.checkOrderStatus(account, referenceID, shapeHeaders)
	if err != nil {
		// If we can't verify status, assume success (checkout API already succeeded)
		fmt.Printf("âš ï¸  [%s] Could not verify order status: %v\n", account.Email, err)
		fmt.Printf("   Assuming success based on checkout response (cart_state: %s)\n", cartState)

		// Calculate total quantity for webhook
		totalQty := 0
		for _, qty := range quantities {
			totalQty += qty
		}

		cw.setBadge("green", "Checkout Success")
		cw.webhookSender.SendCheckoutSuccess(account.Email, skus[0], productDisplay, referenceID, totalQty, profile.Name, cw.productImageURL(skus[0]), proxyHost(cw.currentProxy), total)
		cw.runAddressRedirect(account, task, referenceID, cartID)
		return nil
	}

	// DEBUG: Dump full order status response for inspection (optional - comment out when not needed)
	// fullResponseJSON, _ := json.MarshalIndent(orderStatus, "", "  ")
	// fmt.Printf("ðŸ“‹ [%s] Full Order Status Response:\n%s\n", account.Email, string(fullResponseJSON))

	// Check for cancellation or fraud issues - ALWAYS check OrderLines first for detailed reasons
	var cancelReason string
	var cancelReasonFormatted string
	isCancelled := false

	if len(orderStatus.OrderLines) > 0 {
		lineStatus := orderStatus.OrderLines[0].FulfillmentSpec.Status

		// Check if order was cancelled
		if lineStatus.Key == "STAT_CANCELED" {
			isCancelled = true

			// Extract all cancellation reason fields
			reasonCode := lineStatus.CancelReasonCode
			reasonDesc := lineStatus.CancelReasonCodeDescription
			reasonText := lineStatus.CancelReasonText

			// Format for webhook: "ITEM_DEMAND | Item Demand | [details]"
			if reasonCode != "" || reasonDesc != "" || reasonText != "" {
				cancelReason = fmt.Sprintf("%s | %s | %s", reasonCode, reasonDesc, reasonText)
			} else {
				cancelReason = "Unknown cancellation reason"
			}

			// Format for console output
			cancelReasonFormatted = fmt.Sprintf("Reason Code: %s\n   Description: %s\n   Details: %s",
				reasonCode, reasonDesc, reasonText)
		}
	}

	// Now check fraud status - combine with cancellation details if available
	if orderStatus.FraudStatus == "FAILED" {
		// Calculate total quantity for webhook
		totalQty := 0
		for _, qty := range quantities {
			totalQty += qty
		}

		if isCancelled && cancelReason != "" {
			// Fraud failed AND we have detailed cancellation reason
			fmt.Printf("âŒ [%s] ORDER CANCELLED (Fraud)!\n", account.Email)
			fmt.Printf("   %s\n", cancelReasonFormatted)
			fmt.Printf("   Note: Order was placed successfully - cancellation is outside bot's control\n")
			logger.LogAttemptEnd(account.Email, skuDisplay, "CANCELLED", orderID, cancelReason)
			cw.webhookSender.SendCheckoutFailure(account.Email, skus[0], productDisplay, "Cancelled", cancelReason, totalQty, profile.Name, cw.productImageURL(skus[0]), proxyHost(cw.currentProxy))
		} else {
			// Fraud failed but no detailed cancellation info
			fmt.Printf("âŒ [%s] ORDER FAILED FRAUD CHECK!\n", account.Email)
			fmt.Printf("   Note: Order was placed successfully - fraud check is outside bot's control\n")
			logger.LogAttemptEnd(account.Email, skuDisplay, "FAILED", orderID, "Fraud check failed")
			cw.webhookSender.SendCheckoutFailure(account.Email, skus[0], productDisplay, "Fraud Check", "Fraud check failed", totalQty, profile.Name, cw.productImageURL(skus[0]), proxyHost(cw.currentProxy))
		}

		// Clear cart before stopping or returning to waiting
		fmt.Printf("   ðŸ—‘ï¸  [%s] [Phase: POST_CHECKOUT] Clearing cart after fraud cancellation...\n", account.Email)
		clearErr := cw.clearCart(account, shapeHeaders)
		if clearErr != nil {
			fmt.Printf("   âš ï¸  [%s] Cart clearing failed: %v\n", account.Email, clearErr)
			fmt.Printf("   â„¹ï¸  [%s] Cart will be cleared at next task start (defensive behavior)\n", account.Email)
		} else {
			fmt.Printf("   âœ… [%s] Cart cleared successfully\n", account.Email)
		}

		// Check if user wants to stop task after successful checkout
		if task.StopAfterSuccess {
			fmt.Printf("   ðŸ›‘ [%s] Stopping task (StopAfterSuccess enabled, order was placed)\n", account.Email)
			logger.LogAttemptEnd(account.Email, skuDisplay, "SUCCESS_STOP", orderID, "Fraud cancelled - stopping task (StopAfterSuccess=true)")
			fraudReason := cancelReason
			if fraudReason == "" {
				fraudReason = "Fraud Check"
			}
			return fmt.Errorf("order_placed_but_cancelled: %s", fraudReason)
		} else {
			fmt.Printf("   â†©ï¸  [%s] Returning to waiting (StopAfterSuccess disabled)\n", account.Email)
			return fmt.Errorf("order_placed_but_cancelled: fraud cancellation after placement")
		}
	}

	// Check if cancelled but fraud status was not FAILED
	if isCancelled {
		// Calculate total quantity for webhook
		totalQty := 0
		for _, qty := range quantities {
			totalQty += qty
		}

		fmt.Printf("âŒ [%s] ORDER CANCELLED!\n", account.Email)
		fmt.Printf("   %s\n", cancelReasonFormatted)
		fmt.Printf("   Note: Order was placed successfully - cancellation is outside bot's control\n")
		logger.LogAttemptEnd(account.Email, skuDisplay, "CANCELLED", orderID, cancelReason)
		cw.webhookSender.SendCheckoutFailure(account.Email, skus[0], productDisplay, "Cancelled", cancelReason, totalQty, profile.Name, cw.productImageURL(skus[0]), proxyHost(cw.currentProxy))

		// Clear cart before stopping or returning to waiting
		fmt.Printf("   ðŸ—‘ï¸  [%s] [Phase: POST_CHECKOUT] Clearing cart after cancellation...\n", account.Email)
		clearErr := cw.clearCart(account, shapeHeaders)
		if clearErr != nil {
			fmt.Printf("   âš ï¸  [%s] Cart clearing failed: %v\n", account.Email, clearErr)
			fmt.Printf("   â„¹ï¸  [%s] Cart will be cleared at next task start (defensive behavior)\n", account.Email)
		} else {
			fmt.Printf("   âœ… [%s] Cart cleared successfully\n", account.Email)
		}

		// Check if user wants to stop task after successful checkout
		if task.StopAfterSuccess {
			fmt.Printf("   ðŸ›‘ [%s] Stopping task (StopAfterSuccess enabled, order was placed)\n", account.Email)
			logger.LogAttemptEnd(account.Email, skuDisplay, "SUCCESS_STOP", orderID, fmt.Sprintf("Order cancelled (%s) - stopping task (StopAfterSuccess=true)", cancelReason))
			return fmt.Errorf("order_placed_but_cancelled: %s", cancelReason)
		} else {
			fmt.Printf("   â†©ï¸  [%s] Returning to waiting (StopAfterSuccess disabled)\n", account.Email)
			return fmt.Errorf("order_placed_but_cancelled: %s", cancelReason)
		}
	}

	// Order is confirmed - send success webhook
	if len(orderStatus.OrderLines) > 0 {
		fmt.Printf("âœ… [%s] ORDER CONFIRMED! (Status: %s)\n", account.Email, orderStatus.OrderLines[0].FulfillmentSpec.Status.Key)
	} else {
		fmt.Printf("âœ… [%s] ORDER CONFIRMED!\n", account.Email)
	}

	// Calculate total quantity for webhook
	totalQty := 0
	for _, qty := range quantities {
		totalQty += qty
	}

	cw.setBadge("green", "Checkout Success")
	logger.LogAttemptEnd(account.Email, skuDisplay, "SUCCESS", orderID, "")
	cw.webhookSender.SendCheckoutSuccess(account.Email, skus[0], productDisplay, referenceID, totalQty, profile.Name, cw.productImageURL(skus[0]), proxyHost(cw.currentProxy), total)
	cw.runAddressRedirect(account, task, referenceID, cartID)

	// ðŸ• TIMING SUMMARY: Performance breakdown
	totalCheckoutTime := time.Since(checkoutStartTime)
	fmt.Printf("\n")
	fmt.Printf("â±ï¸  [%s] â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•\n", account.Email)
	fmt.Printf("â±ï¸  [%s] TIMING BREAKDOWN:\n", account.Email)
	fmt.Printf("â±ï¸  [%s] â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•\n", account.Email)
	if task.FastMode {
		fmt.Printf("âš¡ [%s] Fast Mode Active: CVV submission was skipped\n", account.Email)
		fmt.Printf("â±ï¸  [%s] â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•\n", account.Email)
	}
	fmt.Printf("â±ï¸  [%s]   Proxy Setup:       %8s  (%5.1f%%)\n", account.Email, proxySetupTime, float64(proxySetupTime)/float64(totalCheckoutTime)*100)
	fmt.Printf("â±ï¸  [%s]   Shape Headers:     %8s  (%5.1f%%)\n", account.Email, shapeHeadersTime, float64(shapeHeadersTime)/float64(totalCheckoutTime)*100)
	fmt.Printf("â±ï¸  [%s]   Add-to-Cart:       %8s  (%5.1f%%)\n", account.Email, atcTime, float64(atcTime)/float64(totalCheckoutTime)*100)
	fmt.Printf("â±ï¸  [%s]   Pre-Checkout:      %8s  (%5.1f%%)\n", account.Email, preCheckoutTime, float64(preCheckoutTime)/float64(totalCheckoutTime)*100)
	fmt.Printf("â±ï¸  [%s]   CVV Submission:    %8s  (%5.1f%%)\n", account.Email, cvvTime, float64(cvvTime)/float64(totalCheckoutTime)*100)
	fmt.Printf("â±ï¸  [%s]   Final Checkout:    %8s  (%5.1f%%)\n", account.Email, finalCheckoutTime, float64(finalCheckoutTime)/float64(totalCheckoutTime)*100)
	fmt.Printf("â±ï¸  [%s] â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€\n", account.Email)
	fmt.Printf("â±ï¸  [%s]   TOTAL:             %8s\n", account.Email, totalCheckoutTime)
	fmt.Printf("â±ï¸  [%s] â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•â•\n", account.Email)
	fmt.Printf("\n")

	return nil

	} // end inventory retry loop â€” should not reach here (all paths return)
}

// ExecuteCheckoutWithRetry runs a single checkout attempt and returns the result.
// All retry logic for shape blocks and 429s lives inside ExecuteCheckout and its
// sub-functions (addToCart, retryOn429, etc.). This wrapper exists so the manager
// call site stays unchanged.
func (cw *CheckoutWorker) ExecuteCheckoutWithRetry(account *storage.Account, profile *storage.Profile, task *storage.Task, skus []string, productNames []string, productURLs []string, quantities []int, cookieID string, shapeHeaders map[string]string, shapeSource string) error {
	fmt.Printf("ðŸŽ¯ [%s] [Task: %s] Starting checkout\n", account.Email, task.ID)
	return cw.ExecuteCheckout(account, profile, task, skus, productNames, productURLs, quantities, cookieID, shapeHeaders, shapeSource)
}

// min returns the minimum of two integers
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// addToCart adds item to cart with 3-retry logic using fresh cookies per attempt
// Returns: finalCookieID, finalShapeHeaders, error
//
// TODO: Add MAX_PURCHASE_LIMIT_EXCEEDED detection and task stopping:
// - When this error is detected in response, return special error type
// - Caller should stop the task (update status to "stopped", persist to JSON)
// - This prevents wasted retries when accounts hit their purchase limits
func (cw *CheckoutWorker) addToCart(account *storage.Account, task *storage.Task, sku string, quantity int, cookieID string, shapeHeaders map[string]string, shapeSource string) (string, map[string]string, error) {
	url := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart_items?field_groups=CART%%2CCART_ITEMS%%2CSUMMARY&key=%s", API_KEY)

	cartItemFields := map[string]interface{}{
		"tcin":            sku,
		"quantity":        quantity,
		"item_channel_id": "10",
	}
	if task.PreloadShippingAddressID != "" {
		cartItemFields["fulfillment"] = map[string]interface{}{
			"fulfillment_type": "SHIPPING",
			"address_id":       task.PreloadShippingAddressID,
		}
	}
	payload := map[string]interface{}{
		"cart_type":        "REGULAR",
		"cart_item":        cartItemFields,
		"channel_id":       "10",
		"shopping_context": "DIGITAL",
	}

	// Conditionally add fast mode (Buy Now flow)
	if task.FastMode {
		payload["cart_subchannel"] = "BUYNOW"
	}

	currentCookieID := cookieID
	currentHeaders := shapeHeaders
	currentSource := shapeSource // provenance tag; updated on every fresh pull
	if currentSource == "" {
		currentSource = "unknown"
	}
	var actualAttempts int // real count of ATC requests sent (not the ceiling constant)

	// Retry config â€” both values are task-configurable so the user can tune them
	// per task from the GUI. Fallback defaults match the previous hardcoded values.
	// 0 = unlimited: loop until task stop, OOS abort, success, or non-retriable error.
	shapeBlockMaxRetries := 5 // proxy rotations on shape block
	if task != nil {
		if task.ShapeBlockMaxRetries == 0 {
			shapeBlockMaxRetries = retryUnlimited
		} else if task.ShapeBlockMaxRetries > 0 {
			shapeBlockMaxRetries = task.ShapeBlockMaxRetries
		}
	}
	rateLimitRetryPerProxy := 500 // DCO/429 instant retries per proxy
	if task != nil {
		if task.RateLimitRetryPerProxy == 0 {
			rateLimitRetryPerProxy = retryUnlimited
		} else if task.RateLimitRetryPerProxy > 0 {
			rateLimitRetryPerProxy = task.RateLimitRetryPerProxy
		}
	}
	inventoryRetryCount := 0 // tracks OOS retries at ATC level (max 2)
	proxyErrorCount := 0     // tracks transport-layer failures (max maxProxyErrorRetries)
	attempt := 0             // running ATC attempt counter (safe with unlimited loop bounds)
	totalDCOBreaks := 0      // outer loop iterations caused by DCO/429 exhaustion
	totalShapeBreaks := 0    // outer loop iterations caused by Shape 401 rejection

	const dcoWarmupSKU = "81125509"
	dcoWarmupDone := false
	dcoWarmupCartItemID := ""
	dcoWarmupTrigger := 3 // insert warm-up after this many consecutive 429s
	dcoConsecutive429 := 0

	dcoWarmupATC := func() {
		if dcoWarmupDone {
			return
		}
		dcoWarmupDone = true
		fmt.Printf("   [%s] DCO warm-up: carting SKU %s to break rate limit...\n", account.Email, dcoWarmupSKU)
		warmupCartItem := map[string]interface{}{
			"tcin":            dcoWarmupSKU,
			"quantity":        1,
			"item_channel_id": "10",
		}
		if task.PreloadShippingAddressID != "" {
			warmupCartItem["fulfillment"] = map[string]interface{}{
				"fulfillment_type": "SHIPPING",
				"address_id":       task.PreloadShippingAddressID,
			}
		}
		warmupPayload := map[string]interface{}{
			"cart_type":        "REGULAR",
			"cart_item":        warmupCartItem,
			"channel_id":       "10",
			"shopping_context": "DIGITAL",
		}
		oldSKU := cw.currentSKU
		cw.currentSKU = dcoWarmupSKU
		var warmupCookie *cookies.Cookie
		if cw.cookiePool != nil && currentCookieID != "" {
			warmupCookie, _ = cw.cookiePool.GetCookieById(currentCookieID)
		}
		body, err := cw.makeRequest("POST", url, warmupPayload, account, currentHeaders, warmupCookie)
		cw.currentSKU = oldSKU
		if err != nil {
			fmt.Printf("   [%s] DCO warm-up ATC failed: %v\n", account.Email, err)
			return
		}
		var warmupResult struct {
			CartItemID string `json:"cart_item_id"`
		}
		if json.Unmarshal(body, &warmupResult) == nil && warmupResult.CartItemID != "" {
			dcoWarmupCartItemID = warmupResult.CartItemID
			fmt.Printf("   [%s] DCO warm-up SUCCESS: cart_item_id=%s\n", account.Email, dcoWarmupCartItemID)
		} else {
			fmt.Printf("   [%s] DCO warm-up ATC returned but no cart_item_id\n", account.Email)
		}
	}

	removeDCOWarmup := func() {
		if dcoWarmupCartItemID == "" {
			return
		}
		fmt.Printf("   [%s] Removing DCO warm-up item %s from cart...\n", account.Email, dcoWarmupSKU)
		delURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart_items/%s?cart_type=REGULAR&field_groups=CART%%2CCART_ITEMS%%2CSUMMARY&key=%s",
			dcoWarmupCartItemID, API_KEY)
		var delCookie *cookies.Cookie
		if cw.cookiePool != nil && currentCookieID != "" {
			delCookie, _ = cw.cookiePool.GetCookieById(currentCookieID)
		}
		cw.stageReferer = "https://www.target.com/cart"
		_, delErr := cw.makeRequest("DELETE", delURL, nil, account, currentHeaders, delCookie)
		if delErr != nil {
			fmt.Printf("   [%s] DCO warm-up removal failed: %v\n", account.Email, delErr)
		} else {
			fmt.Printf("   [%s] DCO warm-up item removed from cart\n", account.Email)
		}
		dcoWarmupCartItemID = ""
	}

	for proxyAttempt := 1; proxyAttempt <= shapeBlockMaxRetries; proxyAttempt++ {
		if cw.isOOSAborted() {
			removeDCOWarmup()
			return "", nil, ErrOOSAbort
		}
		// Get cookie object for proxy persistence
		var cookie *cookies.Cookie
		if cw.cookiePool != nil && currentCookieID != "" {
			cookie, _ = cw.cookiePool.GetCookieById(currentCookieID)
			if cookie != nil {
				cw.currentCookie = cookie
			}
		}

		// Tracks whether the inner loop broke because Shape rejected (401) vs DCO
		// exhaustion (429). Only a Shape rejection warrants pulling a fresh cookie â€”
		// 429s never reach Target's Shape system so the token is still unconsumed.
		shapeBlockBreak := false

		for retryOnProxy := 1; retryOnProxy <= rateLimitRetryPerProxy; retryOnProxy++ {
			attempt++

			// Emit the Shape source/provenance marker into the checkout_attempts log
			// BEFORE the ATC request fires, so we can always trace which harvester
			// this attempt's set came from â€” even if the request hangs or crashes.
			// Source is tracked explicitly (currentSource) rather than re-fetched from
			// the cookie pool, because a Shape-block may have already deleted the
			// cookie by the time we emit this line on a subsequent retry.
			poolActive, poolTotal := 0, 0
			if cw.cookiePool != nil {
				if stats, serr := cw.cookiePool.GetPoolStats(); serr == nil && stats != nil {
					poolActive = stats.Active
					poolTotal = stats.Total
				}
			}
			// Compute overlay keys for the log â€” shows at a glance whether this
			// ATC will send pool-matched Shape session cookies or fall back to
			// account.AllCookies (login-origin, mismatched).
			overlayKeys := shapeOverlayKeys(cookie)
			logger.LogShapeSource(account.Email, currentSource, currentCookieID,
				poolActive, poolTotal,
				logger.BuildSetSig(currentHeaders),
				overlayKeys,
				proxyAttempt, shapeBlockMaxRetries)

			// Log ATC request
			logger.LogATCRequest(account.Email, sku, cw.currentProxy, payload, currentHeaders)

			// DEBUG: Log cookie source and JWT diagnostics
			jwtDiag := validator.FormatJWTDiagnostics(account.AuthCookies.AccessToken)
			fmt.Printf("   [%s] ATC attempt %d (proxy %d/%s, retry %d/%s)\n",
				account.Email, attempt, proxyAttempt, fmtRetryLimit(shapeBlockMaxRetries), retryOnProxy, fmtRetryLimit(rateLimitRetryPerProxy))
			fmt.Printf("   [ATC-DIAG] JWT: %s\n", jwtDiag)

			logger.LogDebugCookies(account.Email, "ATC - Using cookies from account.AuthCookies", map[string]string{
				"accessToken":  account.AuthCookies.AccessToken,
				"refreshToken": account.AuthCookies.RefreshToken,
				"idToken":      account.AuthCookies.IDToken,
				"visitorId":    account.AuthCookies.VisitorID,
			})
			logger.LogDebugCookies(account.Email, fmt.Sprintf("ATC-JWT-DIAG: %s", jwtDiag), nil)

			// Make request
			actualAttempts++
			startTime := time.Now()
			body, err := cw.makeRequest("POST", url, payload, account, currentHeaders, cookie)
			duration := time.Since(startTime)

			// Log ATC response â€” use the real status code from makeRequest's
			// response (or 0 if no HTTP response was received, e.g. transport
			// failure). The logger renders 0 as "NO_RESPONSE" so EOFs and
			// context deadlines are distinguishable from real Target 5xx.
			if err == nil {
				logger.LogATCResponse(account.Email, sku, cw.currentProxy, cw.lastStatusCode, string(body), duration, true)
			} else {
				logger.LogATCResponse(account.Email, sku, cw.currentProxy, cw.lastStatusCode, err.Error(), duration, false)
			}

			// === SUCCESS ===
			if err == nil {
				removeDCOWarmup()
				// Delete cookie after successful use
				if cw.cookiePool != nil && currentCookieID != "" {
					_ = cw.cookiePool.DeleteCookie(currentCookieID)
					cookieDisplay := currentCookieID
					if len(currentCookieID) >= 8 {
						cookieDisplay = currentCookieID[:8]
					}
					fmt.Printf("   [%s] Deleted cookie %s after successful ATC\n", account.Email, cookieDisplay)
				}
				if attempt > 1 {
					fmt.Printf("   [%s] ATC succeeded on attempt %d\n", account.Email, attempt)
				}
				return currentCookieID, currentHeaders, nil
			}

			errMsg := err.Error()

			// === CLASSIFY ERROR ===
			isRateLimited := strings.Contains(errMsg, "429") ||
				strings.Contains(errMsg, "DCO_RATE_LIMITED") ||
				strings.Contains(errMsg, "DCO") ||
				strings.Contains(errMsg, "RATE_LIMIT") ||
				strings.Contains(errMsg, "FAST_SELLING_ITEM") ||
				strings.Contains(errMsg, "EC_PLATFORM_RATE_LIMITED")
			isShapeBlock := strings.Contains(errMsg, "AUTH_DENIED") ||
				strings.Contains(errMsg, "_ERR_AUTH_DENIED") ||
				strings.Contains(errMsg, "SHAPE_BLOCK")
			isInventoryError := strings.Contains(errMsg, "status 424") ||
				strings.Contains(errMsg, "INVENTORY_UNAVAILABLE") ||
				strings.Contains(errMsg, "OUT_OF_STOCK")
			isCartLimitExceeded := strings.Contains(errMsg, "MAX_PURCHASE_LIMIT_EXCEEDED")
			isServerError := strings.Contains(errMsg, "500") ||
				strings.Contains(errMsg, "503") ||
				strings.Contains(errMsg, "EC_PLATFORM_UNAVAILABLE_ERROR") ||
				strings.Contains(errMsg, "PLATFORM_UNAVAILABLE")

			// === INVENTORY ERROR â€” retry up to 2x with fresh Shape, then bubble up ===
			if isInventoryError {
				inventoryRetryCount++
				if inventoryRetryCount <= 2 {
					fmt.Printf("   [%s] OOS retry %d/2 â€” pulling new Shape + retrying ATC...\n", account.Email, inventoryRetryCount)
					// ATC consumes Shape headers â€” need fresh ones for retry.
					// If pool is empty, abort the ATC instead of replaying the stale set:
					// a reused set against Target would just 401 with T83072242.
					freshHeaders, source, freshErr := cw.getShapeHeadersForCheckout(account, task, currentHeaders, sku)
					if freshErr != nil {
						fmt.Printf("   [%s] No fresh Shape available for OOS retry: %v â€” aborting ATC\n", account.Email, freshErr)
						removeDCOWarmup()
						return "", nil, fmt.Errorf("pool_empty_on_retry: %w", freshErr)
					}
					currentHeaders = freshHeaders
					currentSource = source
					if cw.currentCookie != nil {
						currentCookieID = cw.currentCookie.ID
					} else {
						currentCookieID = "" // on-demand result has no pool cookie
					}
					fmt.Printf("   [%s] Fresh Shape cookie pulled for ATC OOS retry (source: %s)\n", account.Email, source)
					time.Sleep(500 * time.Millisecond)
					continue
				}
				fmt.Printf("   [%s] OUT_OF_STOCK after %d ATC retries\n", account.Email, inventoryRetryCount)
				fmt.Printf("   [%s] [Phase: ATC] Clearing cart...\n", account.Email)
				cw.clearCart(account, currentHeaders)
				return "", nil, fmt.Errorf("inventory_unavailable: product out of stock")
			}

			// === CART LIMIT â€” clear cart and retry ===
			if isCartLimitExceeded {
				fmt.Printf("   [%s] MAX_PURCHASE_LIMIT_EXCEEDED - clearing cart and retrying\n", account.Email)
				logger.LogATCResponse(account.Email, sku, cw.currentProxy, 0,
					fmt.Sprintf("MAX_PURCHASE_LIMIT_EXCEEDED (Attempt: %d)", attempt), 0, false)
				cw.clearCart(account, currentHeaders)
				time.Sleep(500 * time.Millisecond)
				continue // retry on same proxy
			}

			// === DCO RATE LIMITED / 429 ===
			if isRateLimited {
				dcoConsecutive429++
				if !dcoWarmupDone && dcoConsecutive429 >= dcoWarmupTrigger {
					dcoWarmupATC()
				}
				// If DCO exhausted 500 retries internally, break to rotate proxy
				if strings.Contains(errMsg, "DCO rate limited") {
					fmt.Printf("   [%s] DCO exhausted on ATC â€” switching proxy\n", account.Email)
					break // â†’ outer loop rotates proxy
				}
				// Raw 429 â€” instant retry on same proxy
				if retryOnProxy%50 == 0 {
					fmt.Printf("   [%s] RATE LIMITED (proxy retry %d/%d) - spamming...\n",
						account.Email, retryOnProxy, rateLimitRetryPerProxy)
				}
				continue // instant retry, no delay
			}

			// === SERVER ERROR (500/503) â€” retry on same proxy ===
			if isServerError {
				fmt.Printf("   [%s] Server error (attempt %d) - retrying same proxy...\n", account.Email, attempt)
				time.Sleep(500 * time.Millisecond)
				continue // retry on same proxy
			}

			// === SHAPE BLOCK (AUTH_DENIED) â€” burn cookie, break to rotate proxy ===
			if isShapeBlock {
				// Delete the burned cookie
				if cw.cookiePool != nil && currentCookieID != "" {
					cookieDisplay := currentCookieID
					if len(currentCookieID) >= 8 {
						cookieDisplay = currentCookieID[:8]
					}
					_ = cw.cookiePool.DeleteCookie(currentCookieID)
					fmt.Printf("   [%s] Shape block - deleted burned cookie %s\n", account.Email, cookieDisplay)
				}

				if task.ForcePing {
					removeDCOWarmup()
					return "", nil, fmt.Errorf("AUTH_DENIED (force ping - no retry)")
				}

				fmt.Printf("   [%s] AUTH_DENIED on proxy attempt %d/%d - rotating proxy+cookie...\n",
					account.Email, proxyAttempt, shapeBlockMaxRetries)
				shapeBlockBreak = true
				break // break inner loop to rotate proxy in outer loop
			}

			// === PROXY ERROR (EOF, context deadline, conn reset, etc.) ===
			// Network-layer failure: request never reached Target's Edge.
			// Same Shape headers, same cookie â€” just rotate to a fresh proxy and retry.
			if isProxyError(err) {
				proxyErrorCount++
				if proxyErrorCount > maxProxyErrorRetries {
					fmt.Printf("âŒ [%s] ATC proxy error budget exhausted (%d/%d) â€” failing task\n",
						account.Email, proxyErrorCount, maxProxyErrorRetries)
					removeDCOWarmup()
					return "", nil, fmt.Errorf("ATC failed: proxy errors exhausted: %w", err)
				}
				fmt.Printf("ðŸŒ [%s] ATC proxy error %d/%d (%v) â€” rotating proxy, keeping Shape\n",
					account.Email, proxyErrorCount, maxProxyErrorRetries, err)
				cw.rotateProxyForRetry(account, attempt+proxyErrorCount, "proxy_error_atc")
				continue
			}

			// === NON-RETRIABLE ERROR â€” fail immediately ===
			fmt.Printf("   [%s] ATC failed (non-retriable): %v\n", account.Email, err)
			removeDCOWarmup()
				return "", nil, fmt.Errorf("ATC failed: %w", err)

		} // end retryOnProxy loop

		// If we broke out of inner loop due to Shape block, rotate proxy + get fresh cookie
		if proxyAttempt >= shapeBlockMaxRetries {
			break // all proxy attempts exhausted
		}

		// --- ROTATE PROXY ---
		// When the task has a proxy group attached, rotate within it using the
		// outer proxyAttempt counter. When not, stay on localhost (direct).
		if cw.hasTaskProxyGroup() {
			nextProxy := cw.pickProxyForAttempt(proxyAttempt)
			fmt.Printf("   [%s] Rotating task proxy (ATC attempt %d): %s\n",
				account.Email, proxyAttempt, proxy.MaskProxy(nextProxy))
			cw.currentProxy = nextProxy
			cw.setTaskTLSProxy(nextProxy)
		} else {
			// Localhost task or legacy path â€” stay direct.
			cw.currentProxy = ""
			cw.setTaskTLSProxy("")
			fmt.Printf("   [%s] Retrying on localhost (direct)\n", account.Email)
		}

		// --- GET FRESH SHAPE HEADERS only when Shape actually rejected (401). ---
		// On DCO exhaustion (429s), the token never reached Target's Shape system
		// so it is still unconsumed â€” carry it forward to the next proxy unchanged.
		if shapeBlockBreak {
			totalShapeBreaks++
			freshHeaders, source, err := cw.getShapeHeadersForCheckout(account, task, currentHeaders, sku)
			if err != nil {
				fmt.Printf("   [%s] No fresh headers available: %v\n", account.Email, err)
				removeDCOWarmup()
				return "", nil, fmt.Errorf("ATC failed: %w", err)
			}
			currentHeaders = freshHeaders
			currentSource = source

			// Update cookie ID if we got a cookie from pool. The cookie's own harvest
			// proxy is ignored for routing under the task-proxy-group flow â€” we keep
			// `cw.currentProxy` bound to the rotated task proxy set above.
			if cw.currentCookie != nil {
				currentCookieID = cw.currentCookie.ID
			} else {
				currentCookieID = "" // on-demand API result has no pool cookie
			}
			fmt.Printf("   [%s] Retrying with fresh headers from %s (%d headers)\n",
				account.Email, source, len(currentHeaders))
		} else {
			totalDCOBreaks++
			fmt.Printf("   [%s] DCO exhausted â€” rotating proxy, keeping Shape token (not consumed by 429)\n",
				account.Email)
		}

		if task != nil && task.FastMode {
			fmt.Printf("   [%s] Fast Mode: instant retry\n", account.Email)
		} else {
			time.Sleep(1 * time.Second)
		}
	} // end proxyAttempt loop

	// Retry budget exhausted — report what actually caused the exits.
	var exitMsg string
	switch {
	case totalShapeBreaks > 0 && totalDCOBreaks > 0:
		exitMsg = fmt.Sprintf("max_retries_exhausted: %d DCO proxy rotations + %d shape block retries", totalDCOBreaks, totalShapeBreaks)
	case totalShapeBreaks > 0:
		exitMsg = fmt.Sprintf("shape_blocked_max_retries: exhausted %d shape block retries", totalShapeBreaks)
	default:
		exitMsg = fmt.Sprintf("dco_rate_limited: exhausted %d DCO proxy rotations", totalDCOBreaks)
	}
	fmt.Printf("   [%s] ATC retries exhausted (%d proxy rotations, %d actual requests) — DCO exits: %d, shape block exits: %d\n",
		account.Email, shapeBlockMaxRetries, actualAttempts, totalDCOBreaks, totalShapeBreaks)
	cw.clearCart(account, currentHeaders)
	return "", nil, fmt.Errorf("%s", exitMsg)
}

// preCheckout runs pre-checkout to get cart_id, payment_instruction_id, and reference_id
func (cw *CheckoutWorker) preCheckout(account *storage.Account, task *storage.Task, cookieID string, shapeHeaders map[string]string) (string, string, string, error) {
	// Conditional field groups based on Fast Mode
	var fieldGroups string
	if task.FastMode {
		// Fast Mode: Ultra-minimal fields only (Phase 2A optimization)
		// REVERT: Original was "ADDRESSES,CART,CART_ITEMS,PAYMENT_INSTRUCTIONS,SUMMARY"
		fieldGroups = "PAYMENT_INSTRUCTIONS,SUMMARY"
		fmt.Printf("âš¡ [%s] Fast Mode: Using Phase 2A optimized field groups for pre-checkout\n", account.Email)
	} else {
		// Normal Mode: Optimized fields (removed DELIVERY_WINDOWS, FINANCE_PROVIDERS, PICKUP_INSTRUCTIONS, PROMOTION_CODES)
		// REVERT TO ORIGINAL IF ISSUES: "ADDRESSES,CART,CART_ITEMS,DELIVERY_WINDOWS,FINANCE_PROVIDERS,PAYMENT_INSTRUCTIONS,PICKUP_INSTRUCTIONS,PROMOTION_CODES,SUMMARY"
		fieldGroups = "ADDRESSES,CART,CART_ITEMS,PAYMENT_INSTRUCTIONS,SUMMARY"
	}

	url := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/pre_checkout?cart_type=REGULAR&field_groups=%s&key=%s", fieldGroups, API_KEY)

	payload := map[string]interface{}{
		"cart_type":  "REGULAR",
		"channel_id": "10",
	}

	// Conditionally add fast mode (Buy Now flow)
	if task.FastMode {
		payload["cart_subchannel"] = "BUYNOW"
	}

	// Use billing address ID for selected_profile_address_id so that Target
	// resolves a fresh cart-level address snapshot rather than a potentially
	// stale copy baked into an old cart session. The billing address is
	// freshly-created by the validator on each run where it was missing, so it
	// has no stale cart snapshot. Fall back to shipping address ID if not set.
	cartAddrID := task.PreloadBillingAddressID
	if cartAddrID == "" {
		cartAddrID = task.PreloadShippingAddressID
	}
	if cartAddrID != "" {
		payload["selected_profile_address_id"] = cartAddrID
	}

	// Get cookie object for proxy persistence
	var cookie *cookies.Cookie
	if cw.cookiePool != nil && cookieID != "" {
		cookie, _ = cw.cookiePool.GetCookieById(cookieID)
		if cookie != nil {
			cw.currentCookie = cookie // Keep global in sync for fingerprint consistency
		}
	}

	// Log pre-checkout request
	logger.LogCheckoutRequest(account.Email, "PRE_CHECKOUT", cw.currentProxy, payload, shapeHeaders)

	// DEBUG: Log cookie source
	fmt.Printf("   ðŸª [PRE-CHECKOUT] Using cookies from account.AuthCookies\n")

	// Also log to file
	logger.LogDebugCookies(account.Email, "PRE-CHECKOUT - Using cookies from account.AuthCookies", map[string]string{
		"accessToken":  account.AuthCookies.AccessToken,
		"refreshToken": account.AuthCookies.RefreshToken,
		"idToken":      account.AuthCookies.IDToken,
		"visitorId":    account.AuthCookies.VisitorID,
	})

	// Make request (with transport-layer proxy rotation: EOF, context deadline,
	// conn reset, etc. trigger up to maxProxyErrorRetries proxy swaps with same
	// Shape. App-level errors pass through to existing classification below.)
	startTime := time.Now()
	respData, err := cw.makeRequestWithProxyRetry("POST", url, payload, account, shapeHeaders, cookie, "PRE_CHECKOUT")
	duration := time.Since(startTime)

	// Log pre-checkout response â€” cw.lastStatusCode is the real HTTP status
	// (or 0 = NO_RESPONSE for transport failures).
	if err != nil {
		logger.LogCheckoutResponse(account.Email, "PRE_CHECKOUT", cw.currentProxy, cw.lastStatusCode, err.Error(), duration, false)
		return "", "", "", err
	}
	logger.LogCheckoutResponse(account.Email, "PRE_CHECKOUT", cw.currentProxy, cw.lastStatusCode, string(respData), duration, true)

	// Parse response to extract cart_id, payment_instruction_id, and reference_id
	var result map[string]interface{}
	if err := json.Unmarshal(respData, &result); err != nil {
		return "", "", "", fmt.Errorf("failed to parse pre-checkout response: %w", err)
	}

	// Extract cart_id
	cartID, ok := result["cart_id"].(string)
	if !ok || cartID == "" {
		return "", "", "", fmt.Errorf("cart_id not found in response")
	}

	// Check for INVENTORY_NOT_AVAILABLE alert (item went out of stock during checkout)
	if alerts, ok := result["alerts"].([]interface{}); ok && len(alerts) > 0 {
		for _, alertInterface := range alerts {
			if alert, ok := alertInterface.(map[string]interface{}); ok {
				if code, ok := alert["code"].(string); ok && code == "INVENTORY_NOT_AVAILABLE" {
					// Extract item description if available
					itemDesc := "Unknown item"
					if metadata, ok := alert["metadata"].(map[string]interface{}); ok {
						if desc, ok := metadata["item_description"].(string); ok {
							itemDesc = desc
						} else if tcin, ok := metadata["tcin"].(string); ok {
							itemDesc = "TCIN: " + tcin
						}
					}
					return "", "", "", fmt.Errorf("item out of stock during checkout: %s", itemDesc)
				}
			}
		}
	}

	// Check for empty cart (items_quantity == 0)
	if summary, ok := result["summary"].(map[string]interface{}); ok {
		if itemsQty, ok := summary["items_quantity"].(float64); ok && itemsQty == 0 {
			return "", "", "", fmt.Errorf("cart is empty (items_quantity = 0) - item likely moved to save for later")
		}
	}

	// Extract payment_instruction_id from array
	paymentInstructions, ok := result["payment_instructions"].([]interface{})
	if !ok || len(paymentInstructions) == 0 {
		return "", "", "", fmt.Errorf("payment_instructions not found in response")
	}

	firstInstruction, ok := paymentInstructions[0].(map[string]interface{})
	if !ok {
		return "", "", "", fmt.Errorf("invalid payment_instruction format")
	}

	paymentInstructionID, ok := firstInstruction["payment_instruction_id"].(string)
	if !ok || paymentInstructionID == "" {
		return "", "", "", fmt.Errorf("payment_instruction_id not found in response")
	}

	// Extract reference_id â€” this is the TMX session identifier Target's backend
	// uses to query the fraud score at submission time.
	// Target's checkout JS: cartReferenceNumber = cart.reference_id
	referenceID, _ := result["reference_id"].(string)
	if referenceID == "" {
		referenceID, _ = result["referenceId"].(string)
	}
	// Most likely path: nested under the cart object (matches Target's JS source)
	if referenceID == "" {
		if cart, ok := result["cart"].(map[string]interface{}); ok {
			referenceID, _ = cart["reference_id"].(string)
			if referenceID == "" {
				referenceID, _ = cart["referenceId"].(string)
			}
		}
	}
	if referenceID == "" {
		if orders, ok := result["orders"].([]interface{}); ok && len(orders) > 0 {
			if order, ok := orders[0].(map[string]interface{}); ok {
				referenceID, _ = order["reference_id"].(string)
			}
		}
	}
	if referenceID == "" {
		if order, ok := result["order"].(map[string]interface{}); ok {
			referenceID, _ = order["reference_id"].(string)
		}
	}
	// Last resort: cart_id is Target's primary cart UUID and may serve as the
	// TMX session identifier when reference_id is not separately present.
	if referenceID == "" && cartID != "" {
		referenceID = cartID
		fmt.Printf("âš ï¸  [%s] reference_id not in pre-checkout response â€” using cart_id as TMX session ID\n", account.Email)
	}

	// Extract product name/image from cart_items and store on the worker for webhook use.
	// This fires on every pre-checkout with no extra API calls â€” the data is already in the response.
	if cartItems, ok := result["cart_items"].([]interface{}); ok && len(cartItems) > 0 {
		if item, ok := cartItems[0].(map[string]interface{}); ok {
			if attrs, ok := item["item_attributes"].(map[string]interface{}); ok {
				if name, _ := attrs["description"].(string); name != "" && cw.webhookProductName == "" {
					cw.webhookProductName = name
				}
				if img, _ := attrs["image_path"].(string); img != "" && cw.webhookImageURL == "" {
					cw.webhookImageURL = img
				}
			}
		}
	}

	return cartID, paymentInstructionID, referenceID, nil
}

// solveTMX registers a ThreatMetrix fraud session for the given reference_id.
// Target's fraud backend queries TMX at order submission using cart.reference_id
// as the session identifier. The session must be seeded from the same IP that
// will be used on final checkout (proxy).
//
// Priority:
//  1. External solver (post04/tmx-solver-golang) when TMXSolverURL is configured â€”
//     fires full fingerprint payloads using pre-harvested browser profiles.
//  2. Inline fallback â€” fires the 4 session-binding requests directly from the
//     client process using the task proxy. Zero external dependencies; runs
//     concurrently inside the checkout worker itself. Suitable for testing and
//     for production when scale makes a centralized solver unnecessary.
func (cw *CheckoutWorker) solveTMX(referenceID, proxy, email string) error {
	// Resolve external solver URL and API key
	solverURL := ""
	solverAPIKey := ""
	if cw.serverClient != nil {
		if u, ok := cw.serverClient.GetTMXSolverURL(); ok {
			solverURL = u
		}
	}
	if solverURL == "" && cw.settings != nil {
		solverURL = cw.settings.TMXSolverURL
	}
	if cw.settings != nil && cw.settings.TMXSolverAPIKey != "" {
		solverAPIKey = cw.settings.TMXSolverAPIKey
	}

	// No external solver configured â€” use inline session registration
	if solverURL == "" {
		return cw.solveTMXInline(referenceID, proxy, email)
	}

	payload := map[string]interface{}{
		"apiKey": solverAPIKey,
		"proxy":  proxy,
		"site":   "target",
		"uuid":   referenceID,
		"url":    "https://www.target.com/checkout",
	}
	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("TMX: marshal: %w", err)
	}

	client := &http.Client{Timeout: 25 * time.Second}
	solveURL := strings.TrimSuffix(solverURL, "/") + "/api/get-cookies"

	tmxStart := time.Now()
	resp, err := client.Post(solveURL, "application/json", bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("TMX: request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("TMX: read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("TMX: solver HTTP %d: %s", resp.StatusCode, string(body))
	}

	fmt.Printf("âœ… [%s] TMX session registered via solver (ref: %s..., took %s)\n",
		email, referenceID[:min(8, len(referenceID))], time.Since(tmxStart))
	return nil
}

// solveTMXInline fires the minimum TMX session-binding requests directly to
// img9.target.com using the task proxy. No external solver, MongoDB, or
// fingerprint database required. Runs entirely inside the checkout worker
// process â€” each client handles its own session, no shared bottleneck.
//
// Fires concurrently:
//   - tags.js       â€” primary session registration (binds session to IP)
//   - clear.png?m=1 â€” CSS beacon
//   - clear.png?m=2 â€” img beacon
//   - clear.png      â€” CORS XHR (Accept header carries org_id/sessionID)
func (cw *CheckoutWorker) solveTMXInline(referenceID, proxyAddr, email string) error {
	const (
		tmxBase  = "https://img9.target.com/fp"
		tmxOrgID = "9p00aymw"
	)

	type reqSpec struct {
		url    string
		accept string
	}
	reqs := []reqSpec{
		{fmt.Sprintf("%s/tags.js?org_id=%s&session_id=%s", tmxBase, tmxOrgID, referenceID), ""},
		{fmt.Sprintf("%s/clear.png?org_id=%s&m=1&session_id=%s", tmxBase, tmxOrgID, referenceID), ""},
		{fmt.Sprintf("%s/clear.png?org_id=%s&m=2&session_id=%s", tmxBase, tmxOrgID, referenceID), ""},
		{fmt.Sprintf("%s/clear.png", tmxBase), fmt.Sprintf("*/*, %s/%s", tmxOrgID, referenceID)},
	}

	tmxStart := time.Now()

	{
		var fp tmxProfile
		if cw.taskFingerprint != nil {
			fp = *cw.taskFingerprint
		} else {
			fp = pickTMXProfile()
		}

		// Snapshot proxy to avoid a race with setTaskTLSProxy mid-flight.
		proxySnapshot := proxyAddr

		tlsOptions := []tls_client.HttpClientOption{
			tls_client.WithTimeoutSeconds(15),
			tls_client.WithClientProfile(fp.TLSProfile),
			tls_client.WithNotFollowRedirects(),
		}
		if proxySnapshot != "" {
			proxyURLStr, err := proxy.ConvertToHTTPFormat(proxySnapshot)
			if err == nil {
				tlsOptions = append(tlsOptions, tls_client.WithProxyUrl(proxyURLStr))
			}
		}
		tlsClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), tlsOptions...)
		if err != nil {
			// Fall through to standard path on init failure
			goto standardTMX
		}

		var wg sync.WaitGroup
		for _, r := range reqs {
			wg.Add(1)
			go func(r reqSpec) {
				defer wg.Done()
				req, err := fhttp.NewRequest("GET", r.url, nil)
				if err != nil {
					return
				}
				req.Header.Set("User-Agent", fp.UserAgent)
				req.Header.Set("Referer", "https://www.target.com/checkout")
				req.Header.Set("Origin", "https://www.target.com")
				if r.accept != "" {
					req.Header.Set("Accept", r.accept)
				} else {
					req.Header.Set("Accept", "*/*")
				}
				resp, err := tlsClient.Do(req)
				if err != nil {
					return
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}(r)
		}
		wg.Wait()

		fmt.Printf("ðŸ”’ [%s] TMX registered via task fingerprint (consistent with checkout session) â€” fp: %s..., ref: %s..., took %s\n",
			email, fp.UserAgent[:min(40, len(fp.UserAgent))], referenceID[:min(8, len(referenceID))], time.Since(tmxStart))
		return nil
	}

standardTMX:
	// Standard path (unchanged): Go http.Transport + hardcoded Chrome/136 UA.
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: false},
	}
	if proxyAddr != "" {
		parts := strings.SplitN(proxyAddr, ":", 4)
		if len(parts) == 4 {
			proxyURL, err := neturl.Parse(fmt.Sprintf("http://%s:%s@%s:%s",
				parts[2], parts[3], parts[0], parts[1]))
			if err == nil {
				transport.Proxy = http.ProxyURL(proxyURL)
			}
		}
	}
	tmxClient := &http.Client{Transport: transport, Timeout: 15 * time.Second}

	var wg sync.WaitGroup
	for _, r := range reqs {
		wg.Add(1)
		go func(r reqSpec) {
			defer wg.Done()
			req, err := http.NewRequest("GET", r.url, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36")
			req.Header.Set("Referer", "https://www.target.com/checkout")
			req.Header.Set("Origin", "https://www.target.com")
			if r.accept != "" {
				req.Header.Set("Accept", r.accept)
			} else {
				req.Header.Set("Accept", "*/*")
			}
			resp, err := tmxClient.Do(req)
			if err != nil {
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}(r)
	}
	wg.Wait()

	fmt.Printf("âœ… [%s] TMX session registered inline (ref: %s..., took %s)\n",
		email, referenceID[:min(8, len(referenceID))], time.Since(tmxStart))
	return nil
}

// submitCVV submits CVV to payment instruction
func (cw *CheckoutWorker) submitCVV(account *storage.Account, profile *storage.Profile, cookieID, cartID, paymentInstructionID string, shapeHeaders map[string]string) error {
	url := fmt.Sprintf("https://carts.target.com/checkout_payments/v1/payment_instructions/%s?key=%s", paymentInstructionID, API_KEY)

	// Redact CVV in logs (show only last 3 digits)
	redactedPayload := map[string]interface{}{
		"card_details": map[string]interface{}{
			"cvv": "***" + profile.CardInfo.CVV[len(profile.CardInfo.CVV)-1:],
		},
		"cart_id":      cartID,
		"payment_type": "CARD",
		"wallet_mode":  "NONE",
	}

	payload := map[string]interface{}{
		"card_details": map[string]interface{}{
			"cvv": profile.CardInfo.CVV,
		},
		"cart_id":      cartID,
		"payment_type": "CARD",
		"wallet_mode":  "NONE",
	}

	// Get cookie object for proxy persistence
	var cookie *cookies.Cookie
	if cw.cookiePool != nil && cookieID != "" {
		cookie, _ = cw.cookiePool.GetCookieById(cookieID)
		if cookie != nil {
			cw.currentCookie = cookie // Keep global in sync for fingerprint consistency
		}
	}

	// Log CVV request (with redacted CVV)
	logger.LogCheckoutRequest(account.Email, "CVV_SUBMIT", cw.currentProxy, redactedPayload, shapeHeaders)

	// Make request (with transport-layer proxy rotation: EOF, context deadline,
	// conn reset, etc. trigger up to maxProxyErrorRetries proxy swaps with same
	// Shape. CVV PUT is idempotent, safe to replay on a different proxy.)
	startTime := time.Now()
	respData, err := cw.makeRequestWithProxyRetry("PUT", url, payload, account, shapeHeaders, cookie, "CVV_SUBMIT")
	duration := time.Since(startTime)

	// Log CVV response â€” cw.lastStatusCode is the real HTTP status
	// (or 0 = NO_RESPONSE for transport failures).
	if err != nil {
		logger.LogCheckoutResponse(account.Email, "CVV_SUBMIT", cw.currentProxy, cw.lastStatusCode, err.Error(), duration, false)
		return err
	}
	logger.LogCheckoutResponse(account.Email, "CVV_SUBMIT", cw.currentProxy, cw.lastStatusCode, string(respData), duration, true)

	return nil
}

// finalCheckout submits final checkout and returns orderID, referenceID, total, cartState, and error
func (cw *CheckoutWorker) finalCheckout(account *storage.Account, task *storage.Task, cookieID string, shapeHeaders map[string]string) (string, string, string, string, error) {
	// Conditional field groups based on Fast Mode
	var fieldGroups string
	if task.FastMode {
		// Fast Mode: Ultra-minimal fields only (Phase 2A optimization)
		// REVERT: Original was "CART,PAYMENT_INSTRUCTIONS,SUMMARY"
		fieldGroups = "PAYMENT_INSTRUCTIONS,SUMMARY"
		fmt.Printf("âš¡ [%s] Fast Mode: Using Phase 2A optimized field groups for final checkout\n", account.Email)
	} else {
		// Normal Mode: All fields (maintain existing behavior)
		fieldGroups = "ADDRESSES,CART,CART_ITEMS,PAYMENT_INSTRUCTIONS,PICKUP_INSTRUCTIONS,PROMOTION_CODES,SUMMARY"
	}

	url := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/checkout?cart_type=REGULAR&field_groups=%s&key=%s", fieldGroups, API_KEY)

	payload := map[string]interface{}{
		"cart_type":  "REGULAR",
		"channel_id": "10",
	}

	// Conditionally add fast mode (Buy Now flow)
	if task.FastMode {
		payload["cart_subchannel"] = "BUYNOW"
	}

	// Get cookie object for proxy persistence
	var cookie *cookies.Cookie
	if cw.cookiePool != nil && cookieID != "" {
		cookie, _ = cw.cookiePool.GetCookieById(cookieID)
		if cookie != nil {
			cw.currentCookie = cookie // Keep global in sync for fingerprint consistency
		}
	}

	// Log final checkout request
	logger.LogCheckoutRequest(account.Email, "FINAL_CHECKOUT", cw.currentProxy, payload, shapeHeaders)

	// Make request
	startTime := time.Now()
	respData, err := cw.makeRequest("POST", url, payload, account, shapeHeaders, cookie)
	duration := time.Since(startTime)

	// Enhanced error logging for Fast Mode debugging
	if err != nil {
		errorMsg := err.Error()
		if task.FastMode {
			errorMsg = fmt.Sprintf("[FAST MODE - Skipped CVV] %s", errorMsg)
		}
		// Use the real status code from makeRequest's response, or 0 (rendered
		// as NO_RESPONSE) for transport-layer failures. No more silent default
		// to 500 that conflated network errors with real server errors.
		logger.LogCheckoutResponse(account.Email, "FINAL_CHECKOUT", cw.currentProxy, cw.lastStatusCode, errorMsg, duration, false)
		return "", "", "", "", fmt.Errorf("%s", errorMsg)
	}

	// Log success with Fast Mode indicator if applicable
	successMsg := string(respData)
	if task.FastMode {
		// Prepend indicator for log file analysis
		logger.LogCheckoutResponse(account.Email, "FINAL_CHECKOUT", cw.currentProxy, cw.lastStatusCode, "[FAST MODE] "+successMsg, duration, true)
	} else {
		logger.LogCheckoutResponse(account.Email, "FINAL_CHECKOUT", cw.currentProxy, cw.lastStatusCode, successMsg, duration, true)
	}

	// Parse response to check status and log errors with full body
	var statusCheck map[string]interface{}
	if err := json.Unmarshal(respData, &statusCheck); err == nil {
		// Check if response contains error indicators
		if errorMsg, hasError := statusCheck["error"].(string); hasError {
			fullError := fmt.Sprintf("Target API Error: %s", errorMsg)
			if task.FastMode {
				fullError = fmt.Sprintf("[FAST MODE - Skipped CVV] %s | Full Response: %s", fullError, string(respData))
			}
			return "", "", "", "", fmt.Errorf("%s", fullError)
		}

		// Check for validation errors
		if errors, hasErrors := statusCheck["errors"].([]interface{}); hasErrors && len(errors) > 0 {
			fullError := fmt.Sprintf("Target API Validation Errors: %v", errors)
			if task.FastMode {
				fullError = fmt.Sprintf("[FAST MODE - Skipped CVV] %s | Full Response: %s", fullError, string(respData))
			}
			return "", "", "", "", fmt.Errorf("%s", fullError)
		}
	}

	// Parse response to extract order_id, reference_id, total, and cart_state
	var result map[string]interface{}
	if err := json.Unmarshal(respData, &result); err != nil {
		return "", "", "", "", fmt.Errorf("failed to parse checkout response: %w", err)
	}

	// Extract order_id with comprehensive fallback logic (matches target_test_full_checkout.go)
	orderID := ""

	// Try root level first
	if oid, ok := result["order_id"].(string); ok {
		orderID = oid
	} else if oid, ok := result["orderId"].(string); ok {
		orderID = oid
	} else if cartID, ok := result["cart_id"].(string); ok {
		// Sometimes order_id is the same as cart_id (common fallback)
		orderID = cartID
	} else if orderNum, ok := result["order_number"].(string); ok {
		orderID = orderNum
	}

	// Extract reference_id separately (used for order status checks)
	referenceID := ""
	if refID, ok := result["reference_id"].(string); ok {
		referenceID = refID
	} else if refID, ok := result["referenceId"].(string); ok {
		referenceID = refID
	}

	// If still not found, check nested structures for both orderID and referenceID
	if orderID == "" || referenceID == "" {
		// Check orders array (plural)
		if orders, ok := result["orders"].([]interface{}); ok && len(orders) > 0 {
			if order, ok := orders[0].(map[string]interface{}); ok {
				if orderID == "" {
					if oid, ok := order["order_id"].(string); ok {
						orderID = oid
					}
				}
				if referenceID == "" {
					if refID, ok := order["reference_id"].(string); ok {
						referenceID = refID
					}
				}
			}
		} else if order, ok := result["order"].(map[string]interface{}); ok {
			// Check singular order object
			if orderID == "" {
				if oid, ok := order["order_id"].(string); ok {
					orderID = oid
				}
			}
			if referenceID == "" {
				if refID, ok := order["reference_id"].(string); ok {
					referenceID = refID
				}
			}
		}
	}

	// If referenceID still not found, use orderID as fallback
	if referenceID == "" {
		referenceID = orderID
	}

	if orderID == "" {
		return "", "", "", "", fmt.Errorf("order_id not found in response (tried all known fields)")
	}

	// Extract total â€” Target nests summary inside orders[0] for the checkout response.
	total := "N/A"
	extractTotal := func(summary map[string]interface{}) string {
		if t, ok := summary["grand_total"].(float64); ok {
			return fmt.Sprintf("$%.2f", t)
		}
		if t, ok := summary["total"].(float64); ok {
			return fmt.Sprintf("$%.2f", t)
		}
		return ""
	}
	if summary, ok := result["summary"].(map[string]interface{}); ok {
		if v := extractTotal(summary); v != "" {
			total = v
		}
	}
	if total == "N/A" {
		if orders, ok := result["orders"].([]interface{}); ok && len(orders) > 0 {
			if order, ok := orders[0].(map[string]interface{}); ok {
				if summary, ok := order["summary"].(map[string]interface{}); ok {
					if v := extractTotal(summary); v != "" {
						total = v
					}
				}
			}
		}
	}

	// Extract cart_state (indicates if order was cancelled immediately)
	cartState := "UNKNOWN"
	if state, ok := result["cart_state"].(string); ok {
		cartState = state
	}

	return orderID, referenceID, total, cartState, nil
}

// finalCheckoutWithRetry handles the complete checkout retry logic for 429 rate limits
// When item is already carted, we retry only checkout steps (PRE_CHECKOUT â†’ CVV â†’ FINAL)
func (cw *CheckoutWorker) finalCheckoutWithRetry(
	account *storage.Account,
	profile *storage.Profile,
	task *storage.Task,
	cookieID string,
	initialCartID string,
	initialPaymentInstructionID string,
	shapeHeaders map[string]string,
	sku string,
	productName string,
) (string, string, string, string, error) {
	// 429/DCO rate limiting is handled by retryOn429 at the ExecuteCheckout call site.
	// This function handles all other non-429 errors: payment decline, cart drift,
	// proxy transport errors, and server errors.
	const maxServerErrorRetries = 10
	proxyErrorCount := 0

	fmt.Printf("ðŸ›ï¸  [%s] [Task: %s] Placing order (proxy: %s)\n",
		account.Email, task.ID, proxy.MaskProxy(cw.currentProxy))

	for attempt := 1; attempt <= maxServerErrorRetries; attempt++ {
		if attempt > 1 {
			fmt.Printf("ðŸ” [%s] Final checkout server-error retry %d/%d\n",
				account.Email, attempt, maxServerErrorRetries)
		}

		orderID, referenceID, total, cartState, err := cw.finalCheckout(account, task, cookieID, shapeHeaders)
		if err == nil {
			fmt.Printf("âœ… [%s] Order placed! Order ID: %s\n", account.Email, orderID)
			return orderID, referenceID, total, cartState, nil
		}

		errMsg := err.Error()

		// Payment declined â€” clear cart and fail immediately
		if strings.Contains(errMsg, "PAYMENT_DECLINED") {
			fmt.Printf("âŒ [%s] Payment declined â€” clearing cart\n", account.Email)
			clearErr := cw.clearCart(account, shapeHeaders)
			if clearErr != nil {
				fmt.Printf("   âš ï¸  [%s] Cart clear failed: %v\n", account.Email, clearErr)
			}
			return "", "", "", "", fmt.Errorf("payment_declined: %w", err)
		}

		// Cart drift / OOS â€” clear cart and bubble up for outer re-ATC cycle
		if isCartLost(errMsg) {
			fmt.Printf("ðŸ›’ [%s] Cart drift on FINAL_CHECKOUT â€” clearing cart for re-ATC\n", account.Email)
			clearErr := cw.clearCart(account, shapeHeaders)
			if clearErr != nil {
				fmt.Printf("   âš ï¸  [%s] Cart clear failed: %v\n", account.Email, clearErr)
			}
			return "", "", "", "", fmt.Errorf("inventory_unavailable: %w", err)
		}

		// DCO rate limited â€” let retryOn429 at the call site handle proxy switching
		if isDCOExhausted(err) {
			return "", "", "", "", err
		}

		// Proxy transport error â€” rotate and retry
		if isProxyError(err) {
			proxyErrorCount++
			if proxyErrorCount > maxProxyErrorRetries {
				return "", "", "", "", fmt.Errorf("final checkout proxy errors exhausted (%d retries): %w",
					maxProxyErrorRetries, err)
			}
			fmt.Printf("ðŸŒ [%s] Final checkout proxy error %d/%d (%v) â€” rotating proxy\n",
				account.Email, proxyErrorCount, maxProxyErrorRetries, err)
			cw.rotateProxyForRetry(account, proxyErrorCount, "proxy_error_final")
			continue
		}

		// Server error (500/503) â€” retry with same proxy
		isServerError := strings.Contains(errMsg, "500") ||
			strings.Contains(errMsg, "503") ||
			strings.Contains(errMsg, "EC_PLATFORM_UNAVAILABLE_ERROR") ||
			strings.Contains(errMsg, "PLATFORM_UNAVAILABLE")
		if isServerError {
			fmt.Printf("ðŸ”§ [%s] Server error on FINAL_CHECKOUT (attempt %d/%d)\n",
				account.Email, attempt, maxServerErrorRetries)
			if attempt == maxServerErrorRetries {
				return "", "", "", "", fmt.Errorf("final checkout server errors exhausted: %w", err)
			}
			continue
		}

		// Any other error â€” fail immediately
		return "", "", "", "", err
	}

	return "", "", "", "", fmt.Errorf("final checkout exhausted all %d attempts", maxServerErrorRetries)
}

// checkOrderStatus verifies order status and detects instant cancellations
func (cw *CheckoutWorker) checkOrderStatus(account *storage.Account, orderID string, shapeHeaders map[string]string) (*OrderStatusResponse, error) {
	url := fmt.Sprintf("https://api.target.com/guest_order_aggregations/v1/%s?key=%s", orderID, API_KEY)

	// TLS path â€” use task fingerprint + proxy for consistency
	if cw.taskTLSClient != nil && cw.taskFingerprint != nil {
		fmt.Printf("   ðŸ”’ [TLS-ON] checkOrderStatus via bogdanfinn\n")
		cw.setTaskTLSProxy(cw.currentProxy)
		req, err := fhttp.NewRequest("GET", url, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to create TLS order status request: %w", err)
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		req.Header.Set("Origin", "https://www.target.com")
		req.Header.Set("Referer", "https://www.target.com/")
		if cw.taskFingerprint.SecChUa != "" {
			req.Header.Set("sec-ch-ua", cw.taskFingerprint.SecChUa)
			req.Header.Set("sec-ch-ua-mobile", "?0")
			req.Header.Set("sec-ch-ua-platform", `"`+cw.taskFingerprint.Platform+`"`)
		}
		req.Header.Set("sec-fetch-dest", "empty")
		req.Header.Set("sec-fetch-mode", "cors")
		req.Header.Set("sec-fetch-site", "same-site")
		req.Header.Set("x-application-name", "web")
		req.Header.Set("User-Agent", cw.taskFingerprint.UserAgent)
		req.Header.Set("Cookie", account.BuildFullCookieHeader())
		for key, value := range shapeHeaders {
			req.Header.Set(key, value)
		}
		logger.LogCheckoutRequest(account.Email, "ORDER_STATUS [TLS]", cw.currentProxy, nil, shapeHeaders)
		startTime := time.Now()
		resp, err := cw.doWithDCORetryTLS(req, nil, "ORDER_STATUS_TLS")
		duration := time.Since(startTime)
		if err != nil {
			logger.LogCheckoutResponse(account.Email, "ORDER_STATUS", cw.currentProxy, 0, err.Error(), duration, false)
			return nil, fmt.Errorf("request failed (TLS): %w", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, fmt.Errorf("failed to read response (TLS): %w", err)
		}
		logger.LogCheckoutResponse(account.Email, "ORDER_STATUS", cw.currentProxy, resp.StatusCode, string(body), duration, resp.StatusCode >= 200 && resp.StatusCode < 300)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
		}
		var orderStatus OrderStatusResponse
		if err := json.Unmarshal(body, &orderStatus); err != nil {
			return nil, fmt.Errorf("failed to parse order status (TLS): %w", err)
		}
		return &orderStatus, nil
	}

	fmt.Printf("   ðŸ”“ [TLS-OFF] checkOrderStatus via Go http\n")

	// Standard path (TLS-OFF)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Set standard headers (matching HAR file to avoid Shape blocks)
	req.Header.Set("Accept", "application/json")
	// Accept-Encoding removed - Go handles compression automatically
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Origin", "https://www.target.com")
	req.Header.Set("Referer", "https://www.target.com/")

	// Use fingerprint sec-ch-ua headers if available, otherwise fall back to defaults
	osSecChUa := `"Chromium";v="131", "Not_A Brand";v="24"`
	osSecChUaMobile := "?0"
	osSecChUaPlatform := `"Windows"`

	if cw.currentCookie != nil && cw.currentCookie.HasFingerprint() && cw.currentCookie.Fingerprint.Headers != nil {
		if val, ok := cw.currentCookie.Fingerprint.Headers["sec-ch-ua"]; ok && val != "" {
			osSecChUa = val
		}
		if val, ok := cw.currentCookie.Fingerprint.Headers["sec-ch-ua-mobile"]; ok && val != "" {
			osSecChUaMobile = val
		}
		if val, ok := cw.currentCookie.Fingerprint.Headers["sec-ch-ua-platform"]; ok && val != "" {
			osSecChUaPlatform = val
		}
	}

	req.Header.Set("sec-ch-ua", osSecChUa)
	req.Header.Set("sec-ch-ua-mobile", osSecChUaMobile)
	req.Header.Set("sec-ch-ua-platform", osSecChUaPlatform)
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-site", "same-site")
	req.Header.Set("x-application-name", "web")

	// Use User-Agent from fingerprint or Shape headers or fallback to Chrome 131
	userAgent := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	if cw.currentCookie != nil && cw.currentCookie.HasFingerprint() && cw.currentCookie.Fingerprint.UserAgent != "" {
		userAgent = cw.currentCookie.Fingerprint.UserAgent
	} else if ua, exists := shapeHeaders["User-Agent"]; exists && ua != "" {
		userAgent = ua
	}
	req.Header.Set("User-Agent", userAgent)

	// Set authentication cookies â€” use full browser cookies (30+) with auth overrides
	req.Header.Set("Cookie", account.BuildFullCookieHeader())

	// Set Shape Security headers
	for key, value := range shapeHeaders {
		req.Header.Set(key, value)
	}

	// Log order status request
	logger.LogCheckoutRequest(account.Email, "ORDER_STATUS", cw.currentProxy, nil, shapeHeaders)

	// Make request with DCO retry
	startTime := time.Now()
	resp, err := cw.doWithDCORetry(cw.client, req, nil, "ORDER_STATUS")
	duration := time.Since(startTime)

	if err != nil {
		// Transport-layer failure (no HTTP response received). Log as 0 â†’
		// renders as NO_RESPONSE.
		logger.LogCheckoutResponse(account.Email, "ORDER_STATUS", cw.currentProxy, 0, err.Error(), duration, false)
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	// Read response
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	// Log order status response
	logger.LogCheckoutResponse(account.Email, "ORDER_STATUS", cw.currentProxy, resp.StatusCode, string(body), duration, resp.StatusCode >= 200 && resp.StatusCode < 300)

	// Check status code
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Try to parse error code from response body for better error classification.
		// Surfaces `action` (e.g. ITEM_MOVED_TO_SFL) and `message` so cart-drift
		// detection in isCartLost can match all signals Target sends, not just
		// alert codes.
		if resp.StatusCode >= 400 {
			var errorResponse struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Alerts  []struct {
					Code    string `json:"code"`
					Message string `json:"message"`
					Action  string `json:"action"`
				} `json:"alerts"`
			}
			if err := json.Unmarshal(body, &errorResponse); err == nil && errorResponse.Code != "" {
				// Include nested alert codes + actions + message snippet so callers
				// can classify accurately (cart drift, item moved to SFL, etc.).
				alertParts := ""
				for _, alert := range errorResponse.Alerts {
					if alert.Code != "" {
						alertParts += " [" + alert.Code + "]"
					}
					if alert.Action != "" {
						alertParts += " [action:" + alert.Action + "]"
					}
					if alert.Message != "" {
						alertParts += " " + alert.Message
					}
				}
				return nil, fmt.Errorf("%s: %s%s (Status %d)", errorResponse.Code, errorResponse.Message, alertParts, resp.StatusCode)
			}
		}

		// Fallback to generic error
		return nil, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	// Parse order status response
	var orderStatus OrderStatusResponse
	if err := json.Unmarshal(body, &orderStatus); err != nil {
		return nil, fmt.Errorf("failed to parse order status: %w", err)
	}

	return &orderStatus, nil
}

// PostOrdersResponse is the response from GET post_orders/v1/{orderNumber}
type PostOrdersResponse struct {
	Packages []struct {
		OrderLines []struct {
			OrderLineID string  `json:"order_line_id"`
			OrderLineKey string  `json:"order_line_key"`
			OriginalQty  float64 `json:"original_quantity"`
		} `json:"order_lines"`
	} `json:"packages"`
}

// cancelOrder cancels a confirmed order via the post_order_support API.
// Used exclusively by the test_and_cancel task type. No Shape tokens required.
func (cw *CheckoutWorker) cancelOrder(account *storage.Account, orderNumber string) error {
	// Derive UA from task fingerprint when TLS is on, else from cookie
	ua := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	if cw.taskTLSClient != nil && cw.taskFingerprint != nil {
		ua = cw.taskFingerprint.UserAgent
		fmt.Printf("   ðŸ”’ [TLS-ON] cancelOrder via bogdanfinn+proxy\n")
		cw.setTaskTLSProxy(cw.currentProxy)
	} else if cw.currentCookie != nil && cw.currentCookie.HasFingerprint() && cw.currentCookie.Fingerprint.UserAgent != "" {
		ua = cw.currentCookie.Fingerprint.UserAgent
		fmt.Printf("   ðŸ”“ [TLS-OFF] cancelOrder via Go http\n")
	}

	doGet := func(url string, referer string) ([]byte, int, error) {
		if cw.taskTLSClient != nil && cw.taskFingerprint != nil {
			req, err := fhttp.NewRequest("GET", url, nil)
			if err != nil {
				return nil, 0, err
			}
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Accept-Language", "en-US,en;q=0.9")
			req.Header.Set("Origin", "https://www.target.com")
			req.Header.Set("Referer", referer)
			req.Header.Set("User-Agent", ua)
			req.Header.Set("x-api-key", API_KEY)
			req.Header.Set("Cookie", account.BuildFullCookieHeader())
			resp, err := cw.taskTLSClient.Do(req)
			if err != nil {
				return nil, 0, err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return b, resp.StatusCode, nil
		}
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		req.Header.Set("Origin", "https://www.target.com")
		req.Header.Set("Referer", referer)
		req.Header.Set("User-Agent", ua)
		req.Header.Set("x-api-key", API_KEY)
		req.Header.Set("Cookie", account.BuildFullCookieHeader())
		resp, err := cw.client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return b, resp.StatusCode, nil
	}

	doPost := func(url string, referer string, body []byte) ([]byte, int, error) {
		if cw.taskTLSClient != nil && cw.taskFingerprint != nil {
			req, err := fhttp.NewRequest("POST", url, bytes.NewReader(body))
			if err != nil {
				return nil, 0, err
			}
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept-Language", "en-US,en;q=0.9")
			req.Header.Set("Origin", "https://www.target.com")
			req.Header.Set("Referer", referer)
			req.Header.Set("User-Agent", ua)
			req.Header.Set("x-api-key", API_KEY)
			req.Header.Set("Cookie", account.BuildFullCookieHeader())
			resp, err := cw.taskTLSClient.Do(req)
			if err != nil {
				return nil, 0, err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return b, resp.StatusCode, nil
		}
		req, err := http.NewRequest("POST", url, bytes.NewReader(body))
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		req.Header.Set("Origin", "https://www.target.com")
		req.Header.Set("Referer", referer)
		req.Header.Set("User-Agent", ua)
		req.Header.Set("x-api-key", API_KEY)
		req.Header.Set("Cookie", account.BuildFullCookieHeader())
		resp, err := cw.client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return b, resp.StatusCode, nil
	}

	// Step 1: fetch order lines to get order_line_id and order_line_key
	getURL := fmt.Sprintf("https://api.target.com/post_orders/v1/%s?key=%s", orderNumber, API_KEY)
	getBody, getStatus, err := doGet(getURL, fmt.Sprintf("https://www.target.com/orders/%s", orderNumber))
	if err != nil {
		return fmt.Errorf("get order lines: %w", err)
	}
	getResp := struct{ StatusCode int }{getStatus}
	_ = getResp
	if getStatus != 200 {
		preview := string(getBody)
		if len(preview) > 200 {
			preview = preview[:200]
		}
		return fmt.Errorf("order lines returned %d: %s", getStatus, preview)
	}

	// Stub variables to satisfy the removed http.Response path below
	getReq := struct{}{}
	_ = getReq

	var orderData PostOrdersResponse
	if err := json.Unmarshal(getBody, &orderData); err != nil {
		return fmt.Errorf("parse order lines: %w", err)
	}

	type lineEntry struct{ id, key string }
	var lines []lineEntry
	for _, pkg := range orderData.Packages {
		for _, ol := range pkg.OrderLines {
			if ol.OrderLineID != "" && ol.OrderLineKey != "" {
				lines = append(lines, lineEntry{id: ol.OrderLineID, key: ol.OrderLineKey})
			}
		}
	}
	if len(lines) == 0 {
		return fmt.Errorf("no cancellable order lines found")
	}

	// Step 2: submit cancellation
	type cancelLine struct {
		OrderLineID       string `json:"order_line_id"`
		OrderLineKey      string `json:"order_line_key"`
		RequestedQuantity string `json:"requested_quantity"`
		ReasonCode        string `json:"reason_code"`
		Comments          string `json:"comments"`
	}
	type cancelPayload struct {
		OrderLines []cancelLine `json:"order_lines"`
	}

	var cancelLines []cancelLine
	for _, l := range lines {
		cancelLines = append(cancelLines, cancelLine{
			OrderLineID:       l.id,
			OrderLineKey:      l.key,
			RequestedQuantity: "1",
			ReasonCode:        "GUEST_CANCEL",
			Comments:          "No longer want the item",
		})
	}
	payloadBytes, err := json.Marshal(cancelPayload{OrderLines: cancelLines})
	if err != nil {
		return fmt.Errorf("marshal cancel payload: %w", err)
	}

	cancelURL := fmt.Sprintf("https://api.target.com/post_order_support/v1/orders/%s/cancellations?key=%s", orderNumber, API_KEY)
	cancelRespBody, cancelStatus, err := doPost(cancelURL, fmt.Sprintf("https://www.target.com/orders/%s", orderNumber), payloadBytes)
	if err != nil {
		return fmt.Errorf("post cancellation: %w", err)
	}
	if cancelStatus != 201 {
		preview := string(cancelRespBody)
		if len(preview) > 200 {
			preview = preview[:200]
		}
		return fmt.Errorf("cancellation returned %d: %s", cancelStatus, preview)
	}
	return nil
}


// LastReferenceID returns the reference ID captured from the most recent successful order placement.
func (cw *CheckoutWorker) LastReferenceID() string {
	return cw.lastReferenceID
}

// CancelOrder is the exported wrapper used by the task runner after a test_and_cancel checkout.
func (cw *CheckoutWorker) CancelOrder(account *storage.Account, orderNumber string) error {
	return cw.cancelOrder(account, orderNumber)
}

// SendCancelledWebhook fires the order-cancelled Discord notification.
// Called by the task runner in manager.go after CancelOrder succeeds.
func (cw *CheckoutWorker) SendCancelledWebhook(accountEmail, orderID, skuDisplay, productDisplay, profileName string, quantity int, imageURL string) {
	if err := cw.webhookSender.SendOrderCancelled(accountEmail, orderID, skuDisplay, productDisplay, quantity, profileName, imageURL, proxyHost(cw.currentProxy)); err != nil {
		fmt.Printf("âš ï¸  [%s] Failed to send cancel webhook: %v\n", accountEmail, err)
	}
}

// proxyHost extracts the IP/hostname from a "host:port:user:pass" proxy string.
func proxyHost(proxy string) string {
	if proxy == "" {
		return "localhost"
	}
	if i := strings.Index(proxy, ":"); i > 0 {
		return proxy[:i]
	}
	return proxy
}

// productImageURL returns the image URL for a SKU from the current task's product infos.
func (cw *CheckoutWorker) productImageURL(sku string) string {
	if cw.webhookImageURL != "" {
		return cw.webhookImageURL
	}
	if cw.currentTask == nil || cw.currentTask.MonitorConfig == nil || cw.currentTask.MonitorConfig.ProductInfos == nil {
		return ""
	}
	info := cw.currentTask.MonitorConfig.ProductInfos[sku]
	return info.ImageURL
}

// logRequestDetails logs comprehensive request information for debugging
func (cw *CheckoutWorker) logRequestDetails(requestType string, method, url string, headers http.Header, body []byte, cookie *cookies.Cookie, shapeHeaders map[string]string) {
	fmt.Println("\n" + strings.Repeat("=", 80))
	fmt.Printf("ðŸ” CHECKOUT REQUEST: %s\n", requestType)
	fmt.Println(strings.Repeat("=", 80) + "\n")

	// Request line
	fmt.Printf("Method: %s\n", method)
	fmt.Printf("URL:    %s\n\n", url)

	// Group headers by category
	shapeHeadersFound := make(map[string]string)
	standardHeaders := make(map[string]string)

	for key, values := range headers {
		value := strings.Join(values, ", ")
		lowerKey := strings.ToLower(key)
		if strings.HasPrefix(lowerKey, "x-gyjwza5z-") {
			shapeHeadersFound[key] = value
		} else {
			standardHeaders[key] = value
		}
	}

	// Log Shape headers first (most important)
	fmt.Println("[Shape Security Headers]")
	fmt.Println(strings.Repeat("-", 80))
	if len(shapeHeadersFound) > 0 {
		for key, value := range shapeHeadersFound {
			displayValue := value
			if len(value) > 100 {
				displayValue = value[:100] + "... (truncated)"
			}
			fmt.Printf("  %-20s: %s\n", key, displayValue)
		}
	} else {
		fmt.Println("  âš ï¸  NO SHAPE HEADERS FOUND!")
	}
	fmt.Println()

	// Log standard headers
	fmt.Println("[Standard Headers]")
	fmt.Println(strings.Repeat("-", 80))
	for key, value := range standardHeaders {
		displayValue := value
		// Redact sensitive data
		if strings.ToLower(key) == "cookie" {
			if len(value) > 50 {
				displayValue = value[:50] + "... [REDACTED]"
			}
		} else if len(value) > 200 {
			displayValue = value[:200] + "... (truncated)"
		}
		fmt.Printf("  %-20s: %s\n", key, displayValue)
	}
	fmt.Println()

	// Cookie info
	if cookie != nil {
		fmt.Println("[Cookie Pool Info]")
		fmt.Println(strings.Repeat("-", 80))
		fmt.Printf("  Cookie ID:     %s\n", cookie.ID)
		fmt.Printf("  Age:           %s\n", cookie.GetAge())
		// Calculate TTL remaining
		ttlRemaining := time.Duration(cookie.Metadata.ExpiresAt-time.Now().UnixMilli()) * time.Millisecond
		fmt.Printf("  TTL Remaining: %s\n", ttlRemaining)
		fmt.Printf("  Usage Count:   %d\n", cookie.Metadata.UsageCount)
		if cookie.HasProxy() {
			fmt.Printf("  Proxy:         %s\n", cookie.GetProxyURL())
		} else {
			fmt.Println("  Proxy:         None")
		}
		if cookie.Metadata.BrowserProfile != "" {
			fmt.Printf("  Browser:       %s\n", cookie.Metadata.BrowserProfile)
		}
		fmt.Println()
	}

	// Request body
	if body != nil && len(body) > 0 {
		fmt.Println("Request Body:")
		fmt.Println(strings.Repeat("-", 80))
		// Try to pretty print JSON
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, body, "", "  "); err == nil {
			fmt.Println(prettyJSON.String())
		} else {
			// Not JSON, print raw
			bodyStr := string(body)
			if len(bodyStr) > 1000 {
				fmt.Println(bodyStr[:1000] + "\n... (truncated)")
			} else {
				fmt.Println(bodyStr)
			}
		}
		fmt.Println()
	} else {
		fmt.Println("Request Body: (empty)\n")
	}

	fmt.Println(strings.Repeat("=", 80))

	// Also write to file
	logger.LogDetailedRequest(requestType, method, url, headers, body, cookie, shapeHeaders)
}

// logResponseDetails logs comprehensive response information for debugging
func (cw *CheckoutWorker) logResponseDetails(statusCode int, headers http.Header, body []byte, duration time.Duration) {
	fmt.Println("\n" + strings.Repeat("=", 80))
	fmt.Println("ðŸ“¥ RESPONSE")
	fmt.Println(strings.Repeat("=", 80) + "\n")

	fmt.Printf("Status:        %d\n", statusCode)
	fmt.Printf("Response Time: %s\n\n", duration)

	// Response headers
	if len(headers) > 0 {
		fmt.Println("Response Headers:")
		fmt.Println(strings.Repeat("-", 80))
		for key, values := range headers {
			value := strings.Join(values, ", ")
			if len(value) > 200 {
				value = value[:200] + "... (truncated)"
			}
			fmt.Printf("  %-20s: %s\n", key, value)
		}
		fmt.Println()
	}

	// Response body
	if body != nil && len(body) > 0 {
		fmt.Println("Response Body:")
		fmt.Println(strings.Repeat("-", 80))
		// Try to pretty print JSON
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, body, "", "  "); err == nil {
			fmt.Println(prettyJSON.String())
		} else {
			// Not JSON, print raw
			bodyStr := string(body)
			if len(bodyStr) > 1000 {
				fmt.Println(bodyStr[:1000] + "\n... (truncated)")
			} else {
				fmt.Println(bodyStr)
			}
		}
		fmt.Println()
	}

	fmt.Println(strings.Repeat("=", 80) + "\n")

	// Also write to file
	logger.LogDetailedResponse(statusCode, headers, body, duration)
}

// safeTruncate returns the first maxLen characters of a string
func safeTruncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

// safeSuffix returns the last maxLen characters of a string
func safeSuffix(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[len(s)-maxLen:]
}

// mapKeys returns a sorted slice of keys for logging â€” stable output for grep-friendly logs.
func mapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// shapeOwnedCookieNames is the allowlist of server-set Shape / bot-detection
// session cookies. When a pool cookie carries matching values for these keys
// in its Cookies[] slice, those values override whatever AllCookies has (which
// is login-origin and bound to a different Shape session seed). Keeping this
// list in one place so makeRequest's overlay and the ATC log agree on what
// counts as "Shape-owned".
var shapeOwnedCookieNames = map[string]bool{
	"3YCzT93n":      true, // Shape session cookie (paired with X-Gyjwza5z-C)
	"TealeafAkaSid": true, // IBM Tealeaf session
	"ak_bmsc":       true, // Akamai Bot Manager
	"bm_sv":         true, // Akamai Bot Manager
	"bm_sz":         true, // Akamai Bot Manager
	"_abck":         true, // Akamai Bot Manager sensor
}

// shapeOverlayKeys returns a comma-joined list of Shape-owned cookie names
// present in the pool cookie's Cookies[] slice â€” i.e. the keys that will be
// overlaid onto the Cookie header when this pool cookie is used. Returns "-"
// when the overlay won't apply (nil cookie, empty Cookies[], or a pool cookie
// that only carries non-Shape entries like the ClearCaptcha-API case).
func shapeOverlayKeys(cookie *cookies.Cookie) string {
	if cookie == nil || len(cookie.Cookies) == 0 {
		return "-"
	}
	var names []string
	for _, item := range cookie.Cookies {
		if shapeOwnedCookieNames[item.Name] && item.Value != "" {
			names = append(names, item.Name)
		}
	}
	if len(names) == 0 {
		return "-"
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// isProxyError returns true when err is a transport-layer failure: the request
// never reached Target's Edge, so Shape headers and account state are unburned.
// Safe to retry on a different proxy with the same Shape set.
//
// Distinct from:
//   - Shape blocks (Target's Edge actively rejected & burned the Shape token; 401)
//   - Rate limits (Target accepted Shape but throttled the IP; 429)
//   - Server errors (Target's app tier returned 5xx)
func isProxyError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "EOF"),
		strings.Contains(msg, "context deadline exceeded"),
		strings.Contains(msg, "request canceled"),
		strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "connection reset"),
		strings.Contains(msg, "no such host"),
		strings.Contains(msg, "i/o timeout"),
		strings.Contains(msg, "broken pipe"),
		strings.Contains(msg, "TLS handshake timeout"),
		strings.Contains(msg, "proxyconnect"),
		strings.Contains(msg, "Bad Gateway"),
		strings.Contains(msg, "Gateway Timeout"):
		return true
	}
	return false
}

// isDCOExhausted returns true when doWithDCORetry surfaces "DCO rate limited".
func isDCOExhausted(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "DCO rate limited")
}

// retryOn429 wraps a checkout step fn with 429 rate-limit proxy-switching.
// Triggers a proxy switch on either DCO exhaustion (NÃ—429 on current proxy)
// or a proxy transport error (timeout, EOF, conn reset) â€” both mean the
// current proxy is unusable and we should try the next one. Rotates randomly
// from cw.rateLimitProxies (falls back to cw.taskProxyList) up to K times.
// The proxy that recovers persists as cw.currentProxy for subsequent stages.
// All other errors (Shape block, app error, OOS) pass through immediately.
func (cw *CheckoutWorker) retryOn429(label string, account *storage.Account, fn func() error) error {
	err := fn()
	if err == nil || (!isDCOExhausted(err) && !isProxyError(err)) {
		return err
	}

	K := 3
	N := 100
	if cw.currentTask != nil {
		if cw.currentTask.RateLimitProxySwitches == 0 {
			K = retryUnlimited
		} else if cw.currentTask.RateLimitProxySwitches > 0 {
			K = cw.currentTask.RateLimitProxySwitches
		}
		if cw.currentTask.RateLimitRetryPerProxy == 0 {
			N = retryUnlimited
		} else if cw.currentTask.RateLimitRetryPerProxy > 0 {
			N = cw.currentTask.RateLimitRetryPerProxy
		}
	}

	proxyList := cw.rateLimitProxies
	if len(proxyList) == 0 {
		proxyList = cw.taskProxyList
	}

	cw.setBadge("amber", "Rate Limited")
	for switchNum := 1; switchNum <= K; switchNum++ {
		if cw.isOOSAborted() {
			return ErrOOSAbort
		}
		var newProxy string
		if len(proxyList) > 0 {
			newProxy = proxyList[rand.Intn(len(proxyList))]
		}
		oldProxy := cw.currentProxy
		cw.currentProxy = newProxy
		cw.setTaskTLSProxy(newProxy)
		cw.setBadge("gray", "Rotating Proxy")
		logger.LogProxyRotation(account.Email, oldProxy, newProxy, "429_rate_limit")
				fmt.Printf("[429][%s] switch %d/%s -> proxy: %s (N=%s per proxy)\n",
					label, switchNum, fmtRetryLimit(K), proxy.MaskProxy(newProxy), fmtRetryLimit(N))

		err = fn()
		if err == nil {
			fmt.Printf("[429][%s] switch %d/%s recovered on proxy: %s\n",
				label, switchNum, fmtRetryLimit(K), proxy.MaskProxy(newProxy))
			return nil
		}
		if !isDCOExhausted(err) && !isProxyError(err) {
			return err
		}
		if isProxyError(err) {
			fmt.Printf("[429][%s] switch %d/%s proxy timeout/error on proxy: %s â€” %v\n",
				label, switchNum, fmtRetryLimit(K), proxy.MaskProxy(newProxy), err)
		} else {
			fmt.Printf("[429][%s] switch %d/%s exhausted %s retries on proxy: %s\n",
				label, switchNum, fmtRetryLimit(K), fmtRetryLimit(N), proxy.MaskProxy(newProxy))
		}
	}

	return fmt.Errorf("429 exhausted %s switches x %s retries on %s: %w", fmtRetryLimit(K), fmtRetryLimit(N), label, err)
}

// isCartLost returns true when an error from finalCheckout (or preCheckout)
// indicates Target has wiped or invalidated the cart mid-flow â€” meaning a
// re-ATC â†’ re-PreCheckout â†’ re-CVV â†’ re-Final cycle is the right recovery,
// not retrying the same request against the now-empty cart.
//
// The classifier matches alert codes (parsed by makeRequest), top-level codes,
// alert messages, and the action field (after the makeRequest parser upgrade).
// Empirically observed in production checkout logs:
//   - 17/18 cart-drift responses pair CART_COMPARISION_FAILURE_ERROR with
//     INVENTORY_NOT_AVAILABLE + ITEM_MOVED_TO_SFL
//   - 1/18 fires CART_COMPARISION_FAILURE_ERROR alone (cart already empty)
//   - Separate path: RESERVATION_FAILURE + ITEM_MOVED_TO_SFL with no
//     CART_COMPARISION (Target's INVENTORY_RESERVATIONS integration)
func isCartLost(errMsg string) bool {
	switch {
	case strings.Contains(errMsg, "CART_COMPARISION_FAILURE_ERROR"), // Target's typo, not COMPARISON
		strings.Contains(errMsg, "INVENTORY_NOT_AVAILABLE"),  // Final Checkout cart-drift signal
		strings.Contains(errMsg, "INVENTORY_UNAVAILABLE"),    // ATC OOS / Final OOS
		strings.Contains(errMsg, "EMPTY_CART_FOR_ORDER_SUBMIT"),
		strings.Contains(errMsg, "RESERVATION_FAILURE"),
		strings.Contains(errMsg, "OUT_OF_STOCK"),
		strings.Contains(errMsg, "ITEM_MOVED_TO_SFL"),       // alert.action â€” surfaced after makeRequest upgrade
		strings.Contains(errMsg, "Item moved to save for later"),
		strings.Contains(errMsg, "cart is empty (items_quantity = 0)"): // preCheckout's existing detection
		return true
	}
	return false
}

// rotateProxyForRetry swaps cw.currentProxy to the next entry in the task's
// proxy group. No-op for localhost-mode tasks. Logs the rotation so it shows
// up in checkout_attempts.log next to the request that triggered it.
func (cw *CheckoutWorker) rotateProxyForRetry(account *storage.Account, attemptCounter int, reason string) {
	if !cw.hasTaskProxyGroup() {
		return
	}
	old := cw.currentProxy
	next := cw.pickProxyForAttempt(attemptCounter)
	cw.currentProxy = next
	cw.setTaskTLSProxy(next)
	logger.LogProxyRotation(account.Email, old, next, reason)
	fmt.Printf("ðŸŒ [%s] Proxy rotation (proxy_error): %s â†’ %s\n",
		account.Email, proxy.MaskProxy(old), proxy.MaskProxy(next))
}

// makeRequestWithProxyRetry wraps makeRequest with transport-layer proxy retry.
// On a proxy transport error (EOF, context deadline, conn reset, etc.) it
// rotates cw.currentProxy and retries up to maxProxyErrorRetries times with
// the same Shape headers and cookie. DCO exhaustion (429) is NOT handled here â€”
// retryOn429 at the ExecuteCheckout call site owns proxy switching for 429s.
// Other errors (Shape block, app errors) are returned immediately.
func (cw *CheckoutWorker) makeRequestWithProxyRetry(
	method, url string,
	payload interface{},
	account *storage.Account,
	shapeHeaders map[string]string,
	cookie *cookies.Cookie,
	stageLabel string,
) ([]byte, error) {
	var lastErr error
	for attempt := 1; attempt <= maxProxyErrorRetries+1; attempt++ {
		body, err := cw.makeRequest(method, url, payload, account, shapeHeaders, cookie)
		if err == nil {
			return body, nil
		}
		// Transport failures warrant a fresh proxy. DCO exhaustion is no longer
		// handled here â€” retryOn429 at the checkout-step level handles proxy
		// switching for 429s so we never double-rotate.
		if !isProxyError(err) {
			return nil, err
		}
		retryReason := "proxy_error"
		lastErr = err
		if attempt > maxProxyErrorRetries {
			return nil, fmt.Errorf("%s %s budget exhausted (%d retries): %w",
				stageLabel, retryReason, maxProxyErrorRetries, err)
		}
		fmt.Printf("ðŸŒ [%s] %s %s %d/%d (%v) â€” rotating proxy, keeping Shape\n",
			account.Email, stageLabel, retryReason, attempt, maxProxyErrorRetries, err)
		cw.rotateProxyForRetry(account, attempt, retryReason+"_"+stageLabel)
	}
	return nil, fmt.Errorf("%s proxy retry exited unexpectedly: %w", stageLabel, lastErr)
}

// doWithDCORetry wraps an HTTP request with universal 429/DCO_RATE_LIMITED retry logic.
// Retries on 429 up to N times (task.RateLimitRetryPerProxy, default 100), then
// surfaces "DCO rate limited" so retryOn429 at the call site can rotate proxy.
func (cw *CheckoutWorker) doWithDCORetry(client *http.Client, req *http.Request, bodyBytes []byte, label string) (*http.Response, error) {
	N := 100
	if cw.currentTask != nil {
		if cw.currentTask.RateLimitRetryPerProxy == 0 {
			N = retryUnlimited
		} else if cw.currentTask.RateLimitRetryPerProxy > 0 {
			N = cw.currentTask.RateLimitRetryPerProxy
		}
	}

	for attempt := 1; ; attempt++ {
		if bodyBytes != nil && attempt > 1 {
			req.Body = io.NopCloser(bytes.NewBuffer(bodyBytes))
			req.ContentLength = int64(len(bodyBytes))
		}

		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}

		// Track status so DCO-exhausted errors log as 429 instead of NO_RESPONSE.
		cw.lastStatusCode = resp.StatusCode

		if resp.StatusCode != 429 {
			return resp, nil
		}

		snippet := readBodySnippet(resp.Body)
		resp.Body.Close()

		fmt.Printf("[429][%s] attempt %d/%d | proxy: %s | body: %s\n",
			label, attempt, N, cw.currentProxy, snippet)

		if attempt >= N {
			return nil, fmt.Errorf("DCO rate limited after %d attempts on %s", N, label)
		}
	}
}

// makeRequest makes an HTTP request with authentication and Shape headers.
// When cw.taskTLSClient is non-nil (TMXFingerprintVariation ON), all requests
// are routed through makeRequestTLS which uses bogdanfinn JA3 spoofing with
// the task proxy baked in â€” no bare Go http.Transport, no direct-IP leaks.
func (cw *CheckoutWorker) makeRequest(method, url string, payload interface{}, account *storage.Account, shapeHeaders map[string]string, cookie *cookies.Cookie) ([]byte, error) {
	cw.lastStatusCode = 0

	var rawBody []byte
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal payload: %w", err)
		}
		rawBody = data
	}

	// TLS path: bogdanfinn client with Chrome JA3 + proxy tunnel
	if cw.taskTLSClient != nil && cw.taskFingerprint != nil {
		return cw.makeRequestTLS(method, url, rawBody, account, shapeHeaders, cookie)
	}

	// Standard path (TLS-OFF): Go http.Transport (existing behavior)
	fmt.Printf("   ðŸ”“ [TLS-OFF] %s %s | proxy: %s\n", method, url, proxy.MaskProxy(cw.currentProxy))

	var reqBody io.Reader
	if rawBody != nil {
		reqBody = bytes.NewBuffer(rawBody)
	}

	req, err := http.NewRequest(method, url, reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Set standard headers (matching HAR file successful requests to avoid Shape blocks)
	req.Header.Set("Accept", "application/json")
	// Accept-Encoding removed - Go handles compression automatically
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://www.target.com")
	if cw.stageReferer != "" {
		req.Header.Set("Referer", cw.stageReferer)
	} else if cw.currentSKU != "" {
		req.Header.Set("Referer", fmt.Sprintf("https://www.target.com/p/-/A-%s", cw.currentSKU))
	} else {
		req.Header.Set("Referer", "https://www.target.com/")
	}

	// sec-ch-ua headers: Chrome only. Firefox (shape3-atc cookies) has no UA Client
	// Hints. Detect Firefox by checking if the cookie fingerprint has a sec-ch-ua
	// header; if not, skip these entirely to avoid mismatched browser identity.
	isChrome := true
	if cookie != nil && cookie.HasFingerprint() {
		if cookie.Fingerprint.Headers == nil {
			isChrome = false
		} else if _, ok := cookie.Fingerprint.Headers["sec-ch-ua"]; !ok {
			isChrome = false
		} else if cookie.Fingerprint.Headers["sec-ch-ua"] == "" {
			isChrome = false
		}
	}
	if isChrome {
		secChUa := `"Chromium";v="131", "Not_A Brand";v="24"`
		secChUaMobile := "?0"
		secChUaPlatform := `"Windows"`
		if cookie != nil && cookie.HasFingerprint() && cookie.Fingerprint.Headers != nil {
			if val, ok := cookie.Fingerprint.Headers["sec-ch-ua"]; ok && val != "" {
				secChUa = val
			}
			if val, ok := cookie.Fingerprint.Headers["sec-ch-ua-mobile"]; ok && val != "" {
				secChUaMobile = val
			}
			if val, ok := cookie.Fingerprint.Headers["sec-ch-ua-platform"]; ok && val != "" {
				secChUaPlatform = val
			}
		}
		req.Header.Set("sec-ch-ua", secChUa)
		req.Header.Set("sec-ch-ua-mobile", secChUaMobile)
		req.Header.Set("sec-ch-ua-platform", secChUaPlatform)
	}
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-site", "same-site")
	req.Header.Set("x-application-name", "web")
	req.Header.Set("priority", "u=1, i")

	// Use fingerprint User-Agent if available, otherwise fall back to generic Chrome 131
	userAgent := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	if cookie != nil && cookie.HasFingerprint() && cookie.Fingerprint.UserAgent != "" {
		userAgent = cookie.Fingerprint.UserAgent
	}

	req.Header.Set("User-Agent", userAgent)

	// Apply additional fingerprint headers if available (for consistency with Shape headers)
	if cookie != nil && cookie.HasFingerprint() && cookie.Fingerprint.Headers != nil {
		for key, value := range cookie.Fingerprint.Headers {
			// Skip headers we already set explicitly or that Go handles automatically
			if key == "Accept-Encoding" || key == "Content-Type" || key == "Origin" ||
			   key == "Referer" || key == "User-Agent" || key == "Accept" {
				continue
			}

			// Skip Sec-Fetch-* and Sec-Ch-* headers (context-specific, not fingerprint data).
			// Harvester captures these from same-origin navigation (www->www) but the bot
			// makes cross-subdomain requests (www->carts), so the captured values are wrong context.
			keyLower := strings.ToLower(key)
			if strings.HasPrefix(keyLower, "sec-fetch-") || strings.HasPrefix(keyLower, "sec-ch-") {
				continue
			}

			// Apply other fingerprint headers (e.g., Accept-Language may vary per fingerprint)
			if value != "" {
				req.Header.Set(key, value)
			}
		}
	}

	// Build the Cookie header. If the pool cookie carries matching Shape
	// session cookies (browser-harvested cookies do; ClearCaptcha-API cookies
	// do not â€” their Cookies[] is always empty), overlay those onto the
	// account's AllCookies so the Shape session cookies (`3YCzT93n`, etc.)
	// sent to Target actually match the `X-Gyjwza5z-C/D` seed headers we're
	// sending. Without this, Shape cross-validates a login-origin session
	// cookie against a pool-origin seed and rejects with T83072242.
	var shapeOverlay map[string]string
	if cookie != nil && len(cookie.Cookies) > 0 {
		shapeOverlay = make(map[string]string, len(shapeOwnedCookieNames))
		for _, item := range cookie.Cookies {
			if shapeOwnedCookieNames[item.Name] && item.Value != "" {
				shapeOverlay[item.Name] = item.Value
			}
		}
	}

	var cookieHeader string
	if len(shapeOverlay) > 0 {
		cookieHeader = account.BuildCookieHeaderWithOverlay(shapeOverlay)
		fmt.Printf("   ðŸª [DEBUG] Cookie header: account+pool overlay (overlay_keys=%d: %v)\n",
			len(shapeOverlay), mapKeys(shapeOverlay))
	} else {
		cookieHeader = account.BuildFullCookieHeader()
		fmt.Printf("   ðŸª [DEBUG] Cookie header: account-only (no overlay â€” API-harvested or empty Cookies[])\n")
	}
	req.Header.Set("Cookie", cookieHeader)

	// DEBUG: Log cookie details (truncated for security)
	fmt.Printf("   ðŸª [DEBUG] Cookies being sent (all_cookies=%d):\n", len(account.AllCookies))
	fmt.Printf("      accessToken:  %s...%s\n",
		safeTruncate(account.AuthCookies.AccessToken, 20),
		safeSuffix(account.AuthCookies.AccessToken, 20))
	fmt.Printf("      refreshToken: %s...%s\n",
		safeTruncate(account.AuthCookies.RefreshToken, 20),
		safeSuffix(account.AuthCookies.RefreshToken, 20))
	fmt.Printf("      idToken:      %s...%s\n",
		safeTruncate(account.AuthCookies.IDToken, 20),
		safeSuffix(account.AuthCookies.IDToken, 20))
	fmt.Printf("      visitorId:    %s\n", account.AuthCookies.VisitorID)
	fmt.Printf("      [REQ-DIAG] %s %s | JWT: %s\n", method, url, validator.FormatJWTDiagnostics(account.AuthCookies.AccessToken))

	// Set Shape Security headers (skip User-Agent to preserve fingerprint consistency)
	for key, value := range shapeHeaders {
		// Skip User-Agent - we already set it from fingerprint above
		// This prevents empty User-Agent from ShapeData from overwriting our good value
		if key == "User-Agent" {
			continue
		}

		// Skip Sec-Fetch-* and Sec-Ch-* headers (context-specific, not Shape data) - case-insensitive
		// Harvester captures these from same-origin navigation (www->www)
		// But bot makes cross-subdomain requests (www->carts), so context differs
		keyLower := strings.ToLower(key)
		if strings.HasPrefix(keyLower, "sec-fetch-") || strings.HasPrefix(keyLower, "sec-ch-") {
			fmt.Printf("   â­ï¸  [Shape] Skipping context header: %s\n", key)
			continue
		}

		req.Header.Set(key, value)
	}

	// Create HTTP client with proxy from proxy manager
	client := cw.client // Default client
	if cw.currentProxy != "" {
		// Convert proxy format: "ip:port:user:pass" -> "http://user:pass@ip:port"
		proxyURLStr, err := proxy.ConvertToHTTPFormat(cw.currentProxy)
		if err != nil {
			fmt.Printf("   âš ï¸  Invalid proxy format: %v\n", err)
		} else {
			proxyURL, err := neturl.Parse(proxyURLStr)
			if err == nil {
				transport := &http.Transport{
					Proxy: http.ProxyURL(proxyURL),
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: false,
					},
				}
				client = &http.Client{
					Timeout:   proxyHangTimeout,
					Transport: transport,
				}
				fmt.Printf("   ðŸŒ Using proxy: %s\n", proxyURL.Host)
			}
		}
	}

	// Log request details before sending
	cw.logRequestDetails("API Request [Go-HTTP]", method, url, req.Header, rawBody, cookie, shapeHeaders)

	// Determine label for DCO retry logging
	dcoLabel := method + " " + req.URL.Path

	// Make request with universal DCO retry (N retries on 429, default 100)
	startTime := time.Now()
	resp, err := cw.doWithDCORetry(client, req, rawBody, dcoLabel)
	duration := time.Since(startTime)

	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	// Track status code for proxy cooldown decisions (401/429 trigger cooldown)
	cw.lastStatusCode = resp.StatusCode

	// Read response
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	// Log response details
	cw.logResponseDetails(resp.StatusCode, resp.Header, body, duration)

	// Check status code
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Check if Shape block (AUTH_DENIED)
		if isShapeBlock(resp, body) {
			// Return full Target API error for debugging
			return nil, fmt.Errorf("AUTH_DENIED (Status %d): %s", resp.StatusCode, string(body))
		}

		// Try to parse error code from response body for better error classification.
		// Surfaces `action` (e.g. ITEM_MOVED_TO_SFL) and `message` so cart-drift
		// detection in isCartLost can match all signals Target sends, not just
		// alert codes.
		if resp.StatusCode >= 400 {
			var errorResponse struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Alerts  []struct {
					Code    string `json:"code"`
					Message string `json:"message"`
					Action  string `json:"action"`
				} `json:"alerts"`
			}
			if err := json.Unmarshal(body, &errorResponse); err == nil && errorResponse.Code != "" {
				// Include nested alert codes + actions + message snippet so callers
				// can classify accurately (cart drift, item moved to SFL, etc.).
				alertParts := ""
				for _, alert := range errorResponse.Alerts {
					if alert.Code != "" {
						alertParts += " [" + alert.Code + "]"
					}
					if alert.Action != "" {
						alertParts += " [action:" + alert.Action + "]"
					}
					if alert.Message != "" {
						alertParts += " " + alert.Message
					}
				}
				return nil, fmt.Errorf("%s: %s%s (Status %d)", errorResponse.Code, errorResponse.Message, alertParts, resp.StatusCode)
			}
		}

		// Fallback to generic error
		return nil, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	return body, nil
}

// isShapeBlock checks if response indicates AUTH_DENIED error
func isShapeBlock(resp *http.Response, body []byte) bool {
	bodyStr := string(body)
	// Only check for AUTH_DENIED errors (conservative detection)
	if contains(bodyStr, "AUTH_DENIED") || contains(bodyStr, "_ERR_AUTH_DENIED") {
		return true
	}

	return false
}

// clearCartTLS is the TLS-path implementation of clearCart.
// Uses fhttp.NewRequest + cw.taskTLSClient so cart management requests carry
// the same Chrome JA3 fingerprint and go through the task proxy â€” no direct-IP leak.
func (cw *CheckoutWorker) clearCartTLS(account *storage.Account, shapeHeaders map[string]string) error {
	// Update proxy on TLS client before any requests
	cw.setTaskTLSProxy(cw.currentProxy)

	// Step 1: GET lite_carts
	getURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/lite_carts?cart_type=REGULAR&key=%s&client_feature=header", API_KEY)
	getReq, err := fhttp.NewRequest("GET", getURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create TLS GET cart request: %w", err)
	}
	getReq.Header.Set("Accept", "application/json")
	getReq.Header.Set("Accept-Language", "en-US,en;q=0.9")
	getReq.Header.Set("Origin", "https://www.target.com")
	getReq.Header.Set("Referer", "https://www.target.com/cart")
	if cw.taskFingerprint.SecChUa != "" {
		getReq.Header.Set("sec-ch-ua", cw.taskFingerprint.SecChUa)
		getReq.Header.Set("sec-ch-ua-mobile", "?0")
		getReq.Header.Set("sec-ch-ua-platform", `"`+cw.taskFingerprint.Platform+`"`)
	}
	getReq.Header.Set("sec-fetch-dest", "empty")
	getReq.Header.Set("sec-fetch-mode", "cors")
	getReq.Header.Set("sec-fetch-site", "same-site")
	getReq.Header.Set("x-application-name", "web")
	getReq.Header.Set("priority", "u=1, i")
	getReq.Header.Set("User-Agent", cw.taskFingerprint.UserAgent)
	getReq.Header.Set("Cookie", account.BuildFullCookieHeader())

	getResp, err := cw.doWithDCORetryTLS(getReq, nil, "CLEAR_CART_GET_TLS")
	if err != nil {
		return fmt.Errorf("failed to GET cart (TLS): %w", err)
	}
	defer getResp.Body.Close()

	if getResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(getResp.Body)
		if getResp.StatusCode == 404 {
			fmt.Printf("   â„¹ï¸  [TLS] [%s] No cart found (empty)\n", account.Email)
			return nil
		}
		return fmt.Errorf("GET cart (TLS) returned status %d: %s", getResp.StatusCode, string(body))
	}

	body, err := io.ReadAll(getResp.Body)
	if err != nil {
		return fmt.Errorf("failed to read cart response (TLS): %w", err)
	}

	var cartResponse struct {
		CartItems []struct {
			CartItemID string `json:"cart_item_id"`
			TCIN       string `json:"tcin"`
			Quantity   int    `json:"quantity"`
		} `json:"cart_items"`
	}
	if err := json.Unmarshal(body, &cartResponse); err != nil {
		return fmt.Errorf("failed to parse cart response (TLS): %w", err)
	}

	// deleteCartSessionTLS attempts DELETE /cart and returns true if the session
	// was destroyed (200/204/404). Returns false on 401 (wrong TLS context).
	deleteCartSessionTLS := func() bool {
		cartSessDelURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart?cart_type=REGULAR&key=%s", API_KEY)
		cartSessDelReq, _ := fhttp.NewRequest("DELETE", cartSessDelURL, nil)
		cartSessDelReq.Header.Set("Accept", "application/json")
		cartSessDelReq.Header.Set("Accept-Language", "en-US,en;q=0.9")
		cartSessDelReq.Header.Set("Content-Type", "application/json")
		cartSessDelReq.Header.Set("Origin", "https://www.target.com")
		cartSessDelReq.Header.Set("Referer", "https://www.target.com/cart")
		if cw.taskFingerprint.SecChUa != "" {
			cartSessDelReq.Header.Set("sec-ch-ua", cw.taskFingerprint.SecChUa)
			cartSessDelReq.Header.Set("sec-ch-ua-mobile", "?0")
			cartSessDelReq.Header.Set("sec-ch-ua-platform", `"`+cw.taskFingerprint.Platform+`"`)
		}
		cartSessDelReq.Header.Set("sec-fetch-dest", "empty")
		cartSessDelReq.Header.Set("sec-fetch-mode", "cors")
		cartSessDelReq.Header.Set("sec-fetch-site", "same-site")
		cartSessDelReq.Header.Set("x-application-name", "web")
		cartSessDelReq.Header.Set("priority", "u=1, i")
		cartSessDelReq.Header.Set("User-Agent", cw.taskFingerprint.UserAgent)
		for k, v := range shapeHeaders {
			cartSessDelReq.Header.Set(k, v)
		}
		cartSessDelReq.Header.Set("Cookie", account.BuildFullCookieHeader())
		cartSessDelResp, err := cw.doWithDCORetryTLS(cartSessDelReq, nil, "CLEAR_CART_SESSION_DELETE")
		if err != nil {
			fmt.Printf("   âš ï¸  [TLS] [%s] Cart session DELETE failed: %v\n", account.Email, err)
			return false
		}
		sesBody, _ := io.ReadAll(cartSessDelResp.Body)
		cartSessDelResp.Body.Close()
		if cartSessDelResp.StatusCode == 200 || cartSessDelResp.StatusCode == 204 || cartSessDelResp.StatusCode == 404 {
			fmt.Printf("   âœ… [TLS] [%s] Cart session deleted (%d) â€” next ATC will create fresh cart\n", account.Email, cartSessDelResp.StatusCode)
			return true
		}
		bodyStr := string(sesBody)
		if len(bodyStr) > 150 {
			bodyStr = bodyStr[:150]
		}
		fmt.Printf("   â„¹ï¸  [TLS] [%s] Cart session DELETE â†’ %d: %s\n", account.Email, cartSessDelResp.StatusCode, bodyStr)
		return false
	}

	// adoptSessionTLS performs a dummy ATC via the Chrome-TLS client with the
	// task's current shipping address pinned. This has two effects:
	//   1. The cart session is touched by the Chrome TLS fingerprint, so a
	//      subsequent DELETE /cart (same TLS context) is accepted by Target's GSP.
	//   2. The correct address is baked into the session, clearing the stale PI.
	// Returns the cart_item_id of the dummy item so the caller can delete it.
	adoptSessionTLS := func() string {
		if cw.currentTask == nil || cw.currentTask.PreloadShippingAddressID == "" {
			return ""
		}
		addrID := cw.currentTask.PreloadShippingAddressID
		const dummySKU = "84081853"
		atcPayload := map[string]interface{}{
			"cart_type": "REGULAR",
			"cart_item": map[string]interface{}{
				"tcin":            dummySKU,
				"quantity":        1,
				"item_channel_id": "10",
				"fulfillment": map[string]interface{}{
					"fulfillment_type": "SHIPPING",
					"address_id":       addrID,
				},
			},
			"channel_id":       "10",
			"shopping_context": "DIGITAL",
		}
		atcBody, _ := json.Marshal(atcPayload)
		atcURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart_items?field_groups=CART%%2CCART_ITEMS%%2CSUMMARY&key=%s", API_KEY)
		atcReq, _ := fhttp.NewRequest("POST", atcURL, bytes.NewBuffer(atcBody))
		atcReq.Header.Set("Accept", "application/json")
		atcReq.Header.Set("Accept-Language", "en-US,en;q=0.9")
		atcReq.Header.Set("Content-Type", "application/json")
		atcReq.Header.Set("Origin", "https://www.target.com")
		atcReq.Header.Set("Referer", fmt.Sprintf("https://www.target.com/p/-/A-%s", dummySKU))
		if cw.taskFingerprint.SecChUa != "" {
			atcReq.Header.Set("sec-ch-ua", cw.taskFingerprint.SecChUa)
			atcReq.Header.Set("sec-ch-ua-mobile", "?0")
			atcReq.Header.Set("sec-ch-ua-platform", `"`+cw.taskFingerprint.Platform+`"`)
		}
		atcReq.Header.Set("sec-fetch-dest", "empty")
		atcReq.Header.Set("sec-fetch-mode", "cors")
		atcReq.Header.Set("sec-fetch-site", "same-site")
		atcReq.Header.Set("x-application-name", "web")
		atcReq.Header.Set("priority", "u=1, i")
		atcReq.Header.Set("User-Agent", cw.taskFingerprint.UserAgent)
		for k, v := range shapeHeaders {
			atcReq.Header.Set(k, v)
		}
		atcReq.Header.Set("Cookie", account.BuildFullCookieHeader())
		atcResp, err := cw.doWithDCORetryTLS(atcReq, atcBody, "CLEAR_CART_ADOPT_ATC")
		if err != nil {
			fmt.Printf("   âš ï¸  [TLS] [%s] Adopt-session ATC failed: %v\n", account.Email, err)
			return ""
		}
		atcRespBody, _ := io.ReadAll(atcResp.Body)
		atcResp.Body.Close()
		if atcResp.StatusCode != 200 && atcResp.StatusCode != 201 {
			fmt.Printf("   âš ï¸  [TLS] [%s] Adopt-session ATC â†’ %d\n", account.Email, atcResp.StatusCode)
			return ""
		}
		// ATC response returns the item at the top level, not inside a cart_items array
		var atcResult struct {
			CartItemID string `json:"cart_item_id"`
			TCIN       string `json:"tcin"`
		}
		if err := json.Unmarshal(atcRespBody, &atcResult); err != nil || atcResult.CartItemID == "" {
			fmt.Printf("   âš ï¸  [TLS] [%s] Adopt-session ATC: could not parse cart_item_id\n", account.Email)
			return ""
		}
		fmt.Printf("   âœ… [TLS] [%s] Session adopted into Chrome TLS + address pinned (%s)\n", account.Email, addrID)
		return atcResult.CartItemID
	}

	// deleteDummyItemTLS removes the dummy item by cart_item_id.
	// Returns true if the item was deleted (200/204/404), false otherwise.
	deleteDummyItemTLS := func(cartItemID string) bool {
		if cartItemID == "" {
			return false
		}
		delURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart_items/%s?cart_type=REGULAR&field_groups=ADDRESSES%%2CCART%%2CCART_ITEMS%%2CFINANCE_PROVIDERS%%2CPROMOTION_CODES%%2CSUMMARY&key=%s",
			cartItemID, API_KEY)
		delReq, _ := fhttp.NewRequest("DELETE", delURL, nil)
		delReq.Header.Set("Accept", "application/json")
		delReq.Header.Set("Accept-Language", "en-US,en;q=0.9")
		delReq.Header.Set("Content-Type", "application/json")
		delReq.Header.Set("Origin", "https://www.target.com")
		delReq.Header.Set("Referer", "https://www.target.com/cart")
		if cw.taskFingerprint.SecChUa != "" {
			delReq.Header.Set("sec-ch-ua", cw.taskFingerprint.SecChUa)
			delReq.Header.Set("sec-ch-ua-mobile", "?0")
			delReq.Header.Set("sec-ch-ua-platform", `"`+cw.taskFingerprint.Platform+`"`)
		}
		delReq.Header.Set("sec-fetch-dest", "empty")
		delReq.Header.Set("sec-fetch-mode", "cors")
		delReq.Header.Set("sec-fetch-site", "same-site")
		delReq.Header.Set("x-application-name", "web")
		delReq.Header.Set("priority", "u=1, i")
		delReq.Header.Set("User-Agent", cw.taskFingerprint.UserAgent)
		for k, v := range shapeHeaders {
			delReq.Header.Set(k, v)
		}
		delReq.Header.Set("Cookie", account.BuildFullCookieHeader())
		delResp, err := cw.doWithDCORetryTLS(delReq, nil, "CLEAR_CART_ADOPT_DELETE")
		if err != nil {
			fmt.Printf("   âš ï¸  [TLS] [%s] Dummy item DELETE failed: %v\n", account.Email, err)
			return false
		}
		io.Copy(io.Discard, delResp.Body)
		delResp.Body.Close()
		if delResp.StatusCode == 200 || delResp.StatusCode == 204 || delResp.StatusCode == 404 {
			fmt.Printf("   âœ… [TLS] [%s] Dummy item removed (%d)\n", account.Email, delResp.StatusCode)
			return true
		}
		fmt.Printf("   âš ï¸  [TLS] [%s] Dummy item DELETE returned %d â€” item may still be in cart\n", account.Email, delResp.StatusCode)
		return false
	}

	// adoptAndRetryDelete: called when the first session DELETE returns 401.
	// Adopts the session into Chrome TLS by doing a dummy ATC with the correct address,
	// then immediately retries the session DELETE (which destroys the whole session including
	// the dummy item atomically). Only falls back to individual dummy DELETE if session
	// DELETE still fails after adoption.
	adoptAndRetryDelete := func() {
		dummyID := adoptSessionTLS()
		// Session DELETE should now succeed since the session is Chrome-TLS owned.
		// If it does, the entire session (+ dummy item) is destroyed atomically.
		if !deleteCartSessionTLS() {
			// Still failing â€” individually remove the dummy so it doesn't end up in the order.
			if !deleteDummyItemTLS(dummyID) && dummyID != "" {
				fmt.Printf("   ðŸš¨ [TLS] [%s] WARN: dummy item %s could not be removed â€” checkout may include it\n", account.Email, dummyID)
			}
		}
	}

	if len(cartResponse.CartItems) == 0 {
		fmt.Printf("   âœ… [TLS] [%s] Cart is empty\n", account.Email)
		if !deleteCartSessionTLS() {
			adoptAndRetryDelete()
		}
		return nil
	}

	fmt.Printf("   ðŸ—‘ï¸  [TLS] [%s] Found %d item(s) in cart, removing via proxy...\n", account.Email, len(cartResponse.CartItems))

	// Step 2: DELETE each cart item
	for i, item := range cartResponse.CartItems {
		deleteURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart_items/%s?cart_type=REGULAR&field_groups=ADDRESSES%%2CCART%%2CCART_ITEMS%%2CFINANCE_PROVIDERS%%2CPROMOTION_CODES%%2CSUMMARY&key=%s",
			item.CartItemID, API_KEY)

		const maxDeleteRetries = 10
		deleteSuccess := false

		for attempt := 1; attempt <= maxDeleteRetries; attempt++ {
			deleteReq, err := fhttp.NewRequest("DELETE", deleteURL, nil)
			if err != nil {
				break
			}
			deleteReq.Header.Set("Accept", "application/json")
			deleteReq.Header.Set("Accept-Language", "en-US,en;q=0.9")
			deleteReq.Header.Set("Content-Type", "application/json")
			deleteReq.Header.Set("Origin", "https://www.target.com")
			deleteReq.Header.Set("Referer", "https://www.target.com/cart")
			deleteReq.Header.Set("sec-ch-ua", cw.taskFingerprint.SecChUa)
			deleteReq.Header.Set("sec-ch-ua-mobile", "?0")
			deleteReq.Header.Set("sec-ch-ua-platform", `"`+cw.taskFingerprint.Platform+`"`)
			deleteReq.Header.Set("sec-fetch-dest", "empty")
			deleteReq.Header.Set("sec-fetch-mode", "cors")
			deleteReq.Header.Set("sec-fetch-site", "same-site")
			deleteReq.Header.Set("x-application-name", "web")
			deleteReq.Header.Set("User-Agent", cw.taskFingerprint.UserAgent)
			deleteReq.Header.Set("Cookie", account.BuildFullCookieHeader())
			// Apply Shape headers if available
			for k, v := range shapeHeaders {
				deleteReq.Header.Set(k, v)
			}

			deleteResp, err := cw.doWithDCORetryTLS(deleteReq, nil, fmt.Sprintf("CLEAR_CART_DELETE_TLS_%s", item.TCIN))
			if err != nil {
				if attempt < maxDeleteRetries {
					time.Sleep(2 * time.Second)
					continue
				}
				break
			}

			if deleteResp.StatusCode == http.StatusOK || deleteResp.StatusCode == 404 {
				io.Copy(io.Discard, deleteResp.Body)
				deleteResp.Body.Close()
				deleteSuccess = true
				fmt.Printf("   âœ… [TLS] [%s] Removed item %d/%d (TCIN: %s)\n", account.Email, i+1, len(cartResponse.CartItems), item.TCIN)
				break
			}
			delBody, _ := io.ReadAll(deleteResp.Body)
			deleteResp.Body.Close()
			fmt.Printf("   âš ï¸  [TLS] [%s] DELETE item %d failed (attempt %d/%d) - status %d: %s\n",
				account.Email, i+1, attempt, maxDeleteRetries, deleteResp.StatusCode, string(delBody))
			if attempt < maxDeleteRetries {
				time.Sleep(2 * time.Second)
			}
		}

		if !deleteSuccess {
			return fmt.Errorf("failed to delete cart item %d (TCIN: %s) after %d attempts", i+1, item.TCIN, maxDeleteRetries)
		}
	}

	fmt.Printf("   âœ… [TLS] [%s] Cart cleared via proxy (%d items removed)\n", account.Email, len(cartResponse.CartItems))
	if !deleteCartSessionTLS() {
		adoptAndRetryDelete()
	}
	return nil
}

// clearCart removes all items from the cart using the lite_carts endpoint.
// Routes through bogdanfinn TLS client when TMXFingerprintVariation is ON (no direct-IP leak).
// Falls back to a direct bare http.Client when OFF.
// DELETE retries: 10 attempts per item, 2s delay between each.
func (cw *CheckoutWorker) clearCart(account *storage.Account, shapeHeaders map[string]string) error {
	if cw.taskTLSClient != nil && cw.taskFingerprint != nil {
		fmt.Printf("   ðŸ”’ [TLS-ON] clearCart via bogdanfinn+proxy (no direct IP leak) proxy=%s\n",
			proxy.MaskProxy(cw.currentProxy))
		return cw.clearCartTLS(account, shapeHeaders)
	}
	fmt.Printf("   ðŸ”“ [TLS-OFF] clearCart via direct Go http (no proxy â€” direct IP exposed)\n")

	// Standard path: fresh direct client (no proxy)
	directClient := &http.Client{Timeout: 30 * time.Second}

	// Step 1: GET current cart via lite_carts (no Shape headers needed)
	getURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/lite_carts?cart_type=REGULAR&key=%s&client_feature=header", API_KEY)

	req, err := http.NewRequest("GET", getURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create GET cart request: %w", err)
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Origin", "https://www.target.com")
	req.Header.Set("Referer", "https://www.target.com/cart")
	req.Header.Set("sec-ch-ua-mobile", "?0")
	req.Header.Set("sec-ch-ua-platform", `"Windows"`)
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-site", "same-site")
	req.Header.Set("x-application-name", "web")
	req.Header.Set("Cookie", account.BuildFullCookieHeader())

	// GET with DCO retry (handles 429 rate limits)
	resp, err := cw.doWithDCORetry(directClient, req, nil, "CLEAR_CART_GET")
	if err != nil {
		return fmt.Errorf("failed to GET cart: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == 404 {
			fmt.Printf("   â„¹ï¸  [%s] No cart found (empty)\n", account.Email)
			return nil
		}
		return fmt.Errorf("GET cart returned status %d: %s", resp.StatusCode, string(body))
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read cart response: %w", err)
	}

	var cartResponse struct {
		CartItems []struct {
			CartItemID string `json:"cart_item_id"`
			TCIN       string `json:"tcin"`
			Quantity   int    `json:"quantity"`
		} `json:"cart_items"`
	}

	if err := json.Unmarshal(body, &cartResponse); err != nil {
		return fmt.Errorf("failed to parse cart response: %w", err)
	}

	deleteCartSession := func() {
		cartSessDelURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart?cart_type=REGULAR&key=%s", API_KEY)
		cartSessDelReq, err := http.NewRequest("DELETE", cartSessDelURL, nil)
		if err != nil {
			return
		}
		cartSessDelReq.Header.Set("Accept", "application/json")
		cartSessDelReq.Header.Set("Accept-Language", "en-US,en;q=0.9")
		cartSessDelReq.Header.Set("Content-Type", "application/json")
		cartSessDelReq.Header.Set("Origin", "https://www.target.com")
		cartSessDelReq.Header.Set("Referer", "https://www.target.com/cart")
		cartSessDelReq.Header.Set("sec-ch-ua-mobile", "?0")
		cartSessDelReq.Header.Set("sec-ch-ua-platform", `"Windows"`)
		cartSessDelReq.Header.Set("sec-fetch-dest", "empty")
		cartSessDelReq.Header.Set("sec-fetch-mode", "cors")
		cartSessDelReq.Header.Set("sec-fetch-site", "same-site")
		cartSessDelReq.Header.Set("x-application-name", "web")
		if account.ShapeHeaders != nil {
			for k, v := range account.ShapeHeaders {
				cartSessDelReq.Header.Set(k, v)
			}
		}
		for k, v := range shapeHeaders {
			cartSessDelReq.Header.Set(k, v)
		}
		cartSessDelReq.Header.Set("Cookie", account.BuildFullCookieHeader())
		cartSessDelResp, err := cw.doWithDCORetry(directClient, cartSessDelReq, nil, "CLEAR_CART_SESSION_DELETE")
		if err != nil {
			fmt.Printf("   âš ï¸  [%s] Cart session DELETE failed: %v\n", account.Email, err)
			return
		}
		sesBody, _ := io.ReadAll(cartSessDelResp.Body)
		cartSessDelResp.Body.Close()
		if cartSessDelResp.StatusCode == 200 || cartSessDelResp.StatusCode == 204 || cartSessDelResp.StatusCode == 404 {
			fmt.Printf("   âœ… [%s] Cart session deleted (%d) â€” next ATC will create fresh cart\n", account.Email, cartSessDelResp.StatusCode)
		} else {
			bodyStr := string(sesBody)
			if len(bodyStr) > 150 {
				bodyStr = bodyStr[:150]
			}
			fmt.Printf("   â„¹ï¸  [%s] Cart session DELETE â†’ %d: %s\n", account.Email, cartSessDelResp.StatusCode, bodyStr)
		}
	}

	if len(cartResponse.CartItems) == 0 {
		fmt.Printf("   âœ… [%s] Cart is empty\n", account.Email)
		deleteCartSession()
		return nil
	}

	fmt.Printf("   ðŸ—‘ï¸  [%s] Found %d item(s) in cart, removing...\n", account.Email, len(cartResponse.CartItems))

	// Step 2: DELETE each cart item (10 retries per item, 2s delay)
	for i, item := range cartResponse.CartItems {
		deleteURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart_items/%s?cart_type=REGULAR&field_groups=ADDRESSES%%2CCART%%2CCART_ITEMS%%2CFINANCE_PROVIDERS%%2CPROMOTION_CODES%%2CSUMMARY&key=%s",
			item.CartItemID, API_KEY)

		const maxDeleteRetries = 10
		deleteSuccess := false

		for attempt := 1; attempt <= maxDeleteRetries; attempt++ {
			deleteReq, err := http.NewRequest("DELETE", deleteURL, nil)
			if err != nil {
				fmt.Printf("   âš ï¸  [%s] Failed to create DELETE request for item %d: %v\n", account.Email, i+1, err)
				break
			}

			deleteReq.Header.Set("Accept", "application/json")
			deleteReq.Header.Set("Accept-Language", "en-US,en;q=0.9")
			deleteReq.Header.Set("Content-Type", "application/json")
			deleteReq.Header.Set("Origin", "https://www.target.com")
			deleteReq.Header.Set("Referer", "https://www.target.com/cart")
			deleteReq.Header.Set("sec-ch-ua-mobile", "?0")
			deleteReq.Header.Set("sec-ch-ua-platform", `"Windows"`)
			deleteReq.Header.Set("sec-fetch-dest", "empty")
			deleteReq.Header.Set("sec-fetch-mode", "cors")
			deleteReq.Header.Set("sec-fetch-site", "same-site")
			deleteReq.Header.Set("x-application-name", "web")

			// Apply Shape Security headers if available
			if account.ShapeHeaders != nil {
				for k, v := range account.ShapeHeaders {
					deleteReq.Header.Set(k, v)
				}
			}

			deleteReq.Header.Set("Cookie", account.BuildFullCookieHeader())

			// DELETE with DCO retry (handles 429 rate limits)
			deleteResp, err := cw.doWithDCORetry(directClient, deleteReq, nil, fmt.Sprintf("CLEAR_CART_DELETE_%s", item.TCIN))
			if err != nil {
				fmt.Printf("   âš ï¸  [%s] DELETE item %d failed (attempt %d/%d): %v\n", account.Email, i+1, attempt, maxDeleteRetries, err)
				if attempt < maxDeleteRetries {
					time.Sleep(2 * time.Second)
					continue
				}
				break
			}

			if deleteResp.StatusCode == http.StatusOK {
				deleteResp.Body.Close()
				deleteSuccess = true
				fmt.Printf("   âœ… [%s] Removed item %d/%d (TCIN: %s, Qty: %d)\n", account.Email, i+1, len(cartResponse.CartItems), item.TCIN, item.Quantity)
				break
			} else if deleteResp.StatusCode == 404 {
				deleteResp.Body.Close()
				deleteSuccess = true
				fmt.Printf("   âœ… [%s] Item %d/%d already removed (404)\n", account.Email, i+1, len(cartResponse.CartItems))
				break
			} else {
				deleteBody, _ := io.ReadAll(deleteResp.Body)
				deleteResp.Body.Close()
				fmt.Printf("   âš ï¸  [%s] DELETE item %d failed (attempt %d/%d) - status %d: %s\n", account.Email, i+1, attempt, maxDeleteRetries, deleteResp.StatusCode, string(deleteBody))
				if attempt < maxDeleteRetries {
					time.Sleep(2 * time.Second)
					continue
				}
			}
		}

		if !deleteSuccess {
			return fmt.Errorf("failed to delete cart item %d (TCIN: %s) after %d attempts", i+1, item.TCIN, maxDeleteRetries)
		}
	}

	fmt.Printf("   âœ… [%s] Cart cleared successfully (%d items removed)\n", account.Email, len(cartResponse.CartItems))
	deleteCartSession()
	return nil
}

// PreloadCart runs the Shikari preload cycle (clear items â†’ ATC dummy â†’ pre_checkout â†’
// DELETE PI â†’ DELETE dummy) using the task's TLS client when TMXFingerprintVariation is
// enabled, so the warm-up session shares the same fingerprint + proxy as actual checkout.
// Soft-fails on ATC/pre_checkout errors (non-fatal); returns error only for item-clear failures.
func (cw *CheckoutWorker) PreloadCart(account *storage.Account, shippingAddressID string, logFn func(string, ...interface{})) error {
	const dummySKU = "84081853"

	if cw.taskTLSClient != nil && cw.taskFingerprint != nil {
		logFn("   ðŸ”’ [TLS-ON] PreloadCart via bogdanfinn+proxy â€” proxy: %s | fp: %s...",
			proxy.MaskProxy(cw.currentProxy), cw.taskFingerprint.UserAgent[:min(40, len(cw.taskFingerprint.UserAgent))])
		cw.setTaskTLSProxy(cw.currentProxy)

		tlsDo := func(req *fhttp.Request) (*fhttp.Response, []byte, error) {
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Accept-Language", "en-US,en;q=0.9")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", cw.taskFingerprint.UserAgent)
			if cw.taskFingerprint.SecChUa != "" {
				req.Header.Set("sec-ch-ua", cw.taskFingerprint.SecChUa)
				req.Header.Set("sec-ch-ua-mobile", "?0")
				req.Header.Set("sec-ch-ua-platform", `"`+cw.taskFingerprint.Platform+`"`)
			}
			req.Header.Set("sec-fetch-dest", "empty")
			req.Header.Set("sec-fetch-mode", "cors")
			req.Header.Set("sec-fetch-site", "same-site")
			req.Header.Set("x-application-name", "web")
			req.Header.Set("Origin", "https://www.target.com")
			req.Header.Set("Referer", "https://www.target.com/cart")
			req.Header.Set("Cookie", account.BuildFullCookieHeader())

			resp, err := cw.taskTLSClient.Do(req)
			if err != nil {
				return nil, nil, err
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			return resp, body, nil
		}

		// Step 1: GET lite_carts, clear stale items
		getReq, _ := fhttp.NewRequest("GET",
			fmt.Sprintf("https://carts.target.com/web_checkouts/v1/lite_carts?cart_type=REGULAR&key=%s&client_feature=header", API_KEY),
			nil)
		getResp, getBody, err := tlsDo(getReq)
		if err != nil {
			return fmt.Errorf("PreloadCart GET cart failed: %w", err)
		}
		if getResp.StatusCode == http.StatusOK {
			var cartResp struct {
				CartItems []struct {
					CartItemID string `json:"cart_item_id"`
					TCIN       string `json:"tcin"`
				} `json:"cart_items"`
			}
			if json.Unmarshal(getBody, &cartResp) == nil && len(cartResp.CartItems) > 0 {
				logFn("   ðŸ—‘ï¸  [%s] PreloadCart: clearing %d stale item(s)...", account.Email, len(cartResp.CartItems))
				for i, item := range cartResp.CartItems {
					delURL := fmt.Sprintf(
						"https://carts.target.com/web_checkouts/v1/cart_items/%s?cart_type=REGULAR&field_groups=ADDRESSES%%2CCART%%2CCART_ITEMS%%2CFINANCE_PROVIDERS%%2CPROMOTION_CODES%%2CSUMMARY&key=%s",
						item.CartItemID, API_KEY)
					for attempt := 1; attempt <= 5; attempt++ {
						delReq, _ := fhttp.NewRequest("DELETE", delURL, nil)
						delResp, _, err2 := tlsDo(delReq)
						if err2 != nil {
							if attempt < 5 {
								time.Sleep(2 * time.Second)
								continue
							}
							return fmt.Errorf("PreloadCart DELETE item %d (TCIN %s) failed: %w", i+1, item.TCIN, err2)
						}
						if delResp.StatusCode == http.StatusOK || delResp.StatusCode == 404 {
							logFn("   âœ… [%s] PreloadCart: removed item %d (TCIN %s)", account.Email, i+1, item.TCIN)
							break
						}
						if attempt < 5 {
							time.Sleep(2 * time.Second)
						}
					}
				}
			}
		}

		// Step 2: ATC dummy SKU â€” include shippingAddressID in fulfillment when available
		// so Target writes the current profile address into the cart session's fulfillment
		// node, overwriting any stale address from a previous session.
		logFn("   ðŸ”„ [%s] PreloadCart: ATC dummy SKU...", account.Email)
		cartItemFields := map[string]interface{}{
			"tcin": dummySKU, "quantity": 1, "item_channel_id": "10",
		}
		if shippingAddressID != "" {
			cartItemFields["fulfillment"] = map[string]interface{}{
				"fulfillment_type": "SHIPPING",
				"address_id":       shippingAddressID,
			}
			logFn("   ðŸ“ [%s] PreloadCart: pinning fulfillment to address %s", account.Email, shippingAddressID)
		}
		atcPayload, _ := json.Marshal(map[string]interface{}{
			"cart_type": "REGULAR", "channel_id": "10", "shopping_context": "DIGITAL",
			"cart_item": cartItemFields,
		})
		atcURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart_items?field_groups=CART%%2CCART_ITEMS%%2CSUMMARY&key=%s", API_KEY)
		var atcBody []byte
		atcOK := false
		for attempt := 1; attempt <= 3; attempt++ {
			atcReq, _ := fhttp.NewRequest("POST", atcURL, io.NopCloser(bytes.NewReader(atcPayload)))
			atcReq.ContentLength = int64(len(atcPayload))
			resp, body, reqErr := tlsDo(atcReq)
			if reqErr == nil && resp != nil && resp.StatusCode == 201 {
				atcBody = body
				atcOK = true
				break
			}
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			if attempt < 3 {
				logFn("   âš ï¸  [%s] PreloadCart ATC attempt %d/3 status %d â€” retrying...", account.Email, attempt, status)
				time.Sleep(500 * time.Millisecond)
			} else {
				logFn("   âš ï¸  [%s] PreloadCart ATC failed after 3 attempts (status %d) â€” skipping PI reset (non-fatal)", account.Email, status)
			}
		}
		if !atcOK {
			return nil
		}
		var atcResult struct {
			CartID     string `json:"cart_id"`
			CartItemID string `json:"cart_item_id"`
		}
		json.Unmarshal(atcBody, &atcResult)
		logFn("   âœ… [%s] PreloadCart: ATC dummy ok", account.Email)

		// Step 3: pre_checkout â†’ surface stale PIs
		logFn("   ðŸ”„ [%s] PreloadCart: pre_checkout...", account.Email)
		prePayload, _ := json.Marshal(map[string]interface{}{"cart_type": "REGULAR", "channel_id": "10"})
		preReq, _ := fhttp.NewRequest("POST",
			fmt.Sprintf("https://carts.target.com/web_checkouts/v1/pre_checkout?cart_type=REGULAR&field_groups=PAYMENT_INSTRUCTIONS&key=%s", API_KEY),
			io.NopCloser(bytes.NewReader(prePayload)))
		preReq.ContentLength = int64(len(prePayload))
		preResp, preBody, err := tlsDo(preReq)
		if err == nil && preResp.StatusCode == 201 {
			var preResult struct {
				PaymentInstructions []struct {
					PaymentInstructionID string `json:"payment_instruction_id"`
					CardType             string `json:"card_type"`
					CardNumber           string `json:"card_number"`
				} `json:"payment_instructions"`
			}
			if json.Unmarshal(preBody, &preResult) == nil && len(preResult.PaymentInstructions) > 0 {
				logFn("   ðŸ—‘ï¸  [%s] PreloadCart: deleting %d stale PI(s)...", account.Email, len(preResult.PaymentInstructions))
				for _, pi := range preResult.PaymentInstructions {
					piDelURL := fmt.Sprintf(
						"https://carts.target.com/checkout_payments/v1/payment_instructions/%s?cart_id=%s&key=%s",
						pi.PaymentInstructionID, atcResult.CartID, API_KEY)
					for attempt := 1; attempt <= 3; attempt++ {
						piReq, _ := fhttp.NewRequest("DELETE", piDelURL, nil)
						piResp, _, err2 := tlsDo(piReq)
						if err2 == nil && (piResp.StatusCode == 204 || piResp.StatusCode == http.StatusOK || piResp.StatusCode == 404) {
							logFn("   âœ… [%s] PreloadCart: PI cleared (%s %s)", account.Email, pi.CardType, pi.CardNumber)
							break
						}
						if attempt < 3 {
							time.Sleep(500 * time.Millisecond)
						}
					}
				}
			} else {
				logFn("   âœ… [%s] PreloadCart: no stale PIs", account.Email)
			}
		}

		// Step 4: DELETE dummy item
		if atcResult.CartItemID != "" {
			dummyDelURL := fmt.Sprintf(
				"https://carts.target.com/web_checkouts/v1/cart_items/%s?cart_type=REGULAR&field_groups=ADDRESSES%%2CCART%%2CCART_ITEMS%%2CFINANCE_PROVIDERS%%2CPROMOTION_CODES%%2CSUMMARY&key=%s",
				atcResult.CartItemID, API_KEY)
			dummyReq, _ := fhttp.NewRequest("DELETE", dummyDelURL, nil)
			tlsDo(dummyReq)
			logFn("   âœ… [%s] PreloadCart (TLS) complete", account.Email)
		}
		return nil
	}

	// Standard path (TLS-OFF): bare http.Client, no proxy â€” mirrors clearCartAtTaskStart
	logFn("   ðŸ”“ [TLS-OFF] PreloadCart via Go http (no proxy)")
	stdClient := &http.Client{Timeout: 30 * time.Second}

	setHdr := func(req *http.Request) {
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://www.target.com")
		req.Header.Set("Referer", "https://www.target.com/cart")
		req.Header.Set("sec-ch-ua-mobile", "?0")
		req.Header.Set("sec-ch-ua-platform", `"Windows"`)
		req.Header.Set("sec-fetch-dest", "empty")
		req.Header.Set("sec-fetch-mode", "cors")
		req.Header.Set("sec-fetch-site", "same-site")
		req.Header.Set("x-application-name", "web")
		req.Header.Set("Cookie", account.BuildFullCookieHeader())
	}

	getReq2, err := http.NewRequest("GET",
		fmt.Sprintf("https://carts.target.com/web_checkouts/v1/lite_carts?cart_type=REGULAR&key=%s&client_feature=header", API_KEY),
		nil)
	if err != nil {
		return fmt.Errorf("PreloadCart GET cart failed: %w", err)
	}
	setHdr(getReq2)
	getResp2, err := stdClient.Do(getReq2)
	if err != nil {
		return fmt.Errorf("PreloadCart GET cart failed: %w", err)
	}
	getBody2, _ := io.ReadAll(getResp2.Body)
	getResp2.Body.Close()

	if getResp2.StatusCode == http.StatusOK {
		var cartResp struct {
			CartItems []struct {
				CartItemID string `json:"cart_item_id"`
				TCIN       string `json:"tcin"`
			} `json:"cart_items"`
		}
		if json.Unmarshal(getBody2, &cartResp) == nil && len(cartResp.CartItems) > 0 {
			logFn("   ðŸ—‘ï¸  [%s] PreloadCart: clearing %d stale item(s)...", account.Email, len(cartResp.CartItems))
			for i, item := range cartResp.CartItems {
				delURL := fmt.Sprintf(
					"https://carts.target.com/web_checkouts/v1/cart_items/%s?cart_type=REGULAR&field_groups=ADDRESSES%%2CCART%%2CCART_ITEMS%%2CFINANCE_PROVIDERS%%2CPROMOTION_CODES%%2CSUMMARY&key=%s",
					item.CartItemID, API_KEY)
				for attempt := 1; attempt <= 5; attempt++ {
					delReq, _ := http.NewRequest("DELETE", delURL, nil)
					setHdr(delReq)
					delResp, err2 := stdClient.Do(delReq)
					if err2 != nil {
						if attempt < 5 {
							time.Sleep(2 * time.Second)
							continue
						}
						return fmt.Errorf("PreloadCart DELETE item %d (TCIN %s) failed: %w", i+1, item.TCIN, err2)
					}
					io.Copy(io.Discard, delResp.Body)
					delResp.Body.Close()
					if delResp.StatusCode == http.StatusOK || delResp.StatusCode == 404 {
						logFn("   âœ… [%s] PreloadCart: removed item %d (TCIN %s)", account.Email, i+1, item.TCIN)
						break
					}
					if attempt < 5 {
						time.Sleep(2 * time.Second)
					}
				}
			}
		}
	}

	cartItemFields2 := map[string]interface{}{
		"tcin": dummySKU, "quantity": 1, "item_channel_id": "10",
	}
	if shippingAddressID != "" {
		cartItemFields2["fulfillment"] = map[string]interface{}{
			"fulfillment_type": "SHIPPING",
			"address_id":       shippingAddressID,
		}
	}
	atcPayload2, _ := json.Marshal(map[string]interface{}{
		"cart_type": "REGULAR", "channel_id": "10", "shopping_context": "DIGITAL",
		"cart_item": cartItemFields2,
	})
	stdATCURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart_items?field_groups=CART%%2CCART_ITEMS%%2CSUMMARY&key=%s", API_KEY)
	var atcBody2 []byte
	stdATCOK := false
	for attempt := 1; attempt <= 3; attempt++ {
		atcReq2, _ := http.NewRequest("POST", stdATCURL, bytes.NewReader(atcPayload2))
		setHdr(atcReq2)
		resp2, doErr := stdClient.Do(atcReq2)
		if doErr == nil && resp2.StatusCode == 201 {
			atcBody2, _ = io.ReadAll(resp2.Body)
			resp2.Body.Close()
			stdATCOK = true
			break
		}
		status2 := 0
		if resp2 != nil {
			status2 = resp2.StatusCode
			io.Copy(io.Discard, resp2.Body)
			resp2.Body.Close()
		}
		if attempt < 3 {
			logFn("   âš ï¸  [%s] PreloadCart ATC attempt %d/3 status %d â€” retrying...", account.Email, attempt, status2)
			time.Sleep(500 * time.Millisecond)
		} else {
			logFn("   âš ï¸  [%s] PreloadCart ATC failed after 3 attempts (status %d) â€” skipping PI reset (non-fatal)", account.Email, status2)
		}
	}
	if !stdATCOK {
		return nil
	}
	var atcResult2 struct {
		CartID     string `json:"cart_id"`
		CartItemID string `json:"cart_item_id"`
	}
	json.Unmarshal(atcBody2, &atcResult2)

	prePayload2, _ := json.Marshal(map[string]interface{}{"cart_type": "REGULAR", "channel_id": "10"})
	preReq2, _ := http.NewRequest("POST",
		fmt.Sprintf("https://carts.target.com/web_checkouts/v1/pre_checkout?cart_type=REGULAR&field_groups=PAYMENT_INSTRUCTIONS&key=%s", API_KEY),
		bytes.NewReader(prePayload2))
	setHdr(preReq2)
	preResp2, err := stdClient.Do(preReq2)
	if err == nil {
		preBody2, _ := io.ReadAll(preResp2.Body)
		preResp2.Body.Close()
		var preResult2 struct {
			PaymentInstructions []struct {
				PaymentInstructionID string `json:"payment_instruction_id"`
				CardType             string `json:"card_type"`
				CardNumber           string `json:"card_number"`
			} `json:"payment_instructions"`
		}
		if json.Unmarshal(preBody2, &preResult2) == nil && len(preResult2.PaymentInstructions) > 0 {
			for _, pi := range preResult2.PaymentInstructions {
				piDelURL := fmt.Sprintf(
					"https://carts.target.com/checkout_payments/v1/payment_instructions/%s?cart_id=%s&key=%s",
					pi.PaymentInstructionID, atcResult2.CartID, API_KEY)
				for attempt := 1; attempt <= 3; attempt++ {
					piReq2, _ := http.NewRequest("DELETE", piDelURL, nil)
					setHdr(piReq2)
					piResp2, err2 := stdClient.Do(piReq2)
					if err2 == nil {
						io.Copy(io.Discard, piResp2.Body)
						piResp2.Body.Close()
						if piResp2.StatusCode == 204 || piResp2.StatusCode == http.StatusOK || piResp2.StatusCode == 404 {
							logFn("   âœ… [%s] PreloadCart: PI cleared (%s %s)", account.Email, pi.CardType, pi.CardNumber)
							break
						}
					}
					if attempt < 3 {
						time.Sleep(500 * time.Millisecond)
					}
				}
			}
		}
	}

	if atcResult2.CartItemID != "" {
		dummyDelURL2 := fmt.Sprintf(
			"https://carts.target.com/web_checkouts/v1/cart_items/%s?cart_type=REGULAR&field_groups=ADDRESSES%%2CCART%%2CCART_ITEMS%%2CFINANCE_PROVIDERS%%2CPROMOTION_CODES%%2CSUMMARY&key=%s",
			atcResult2.CartItemID, API_KEY)
		dummyReq2, _ := http.NewRequest("DELETE", dummyDelURL2, nil)
		setHdr(dummyReq2)
		dummyResp2, err2 := stdClient.Do(dummyReq2)
		if err2 == nil {
			io.Copy(io.Discard, dummyResp2.Body)
			dummyResp2.Body.Close()
		}
	}
	logFn("   âœ… [%s] PreloadCart (TLS-OFF) complete", account.Email)
	return nil
}

// validateMultiCart verifies that all expected SKUs with correct quantities are in cart
func (cw *CheckoutWorker) validateMultiCart(
	account *storage.Account,
	task *storage.Task,
	expectedSKUs []string,
	expectedQuantities []int,
	shapeHeaders map[string]string,
) error {
	const maxRetries = 5 // 429 handled by doWithDCORetry wrapper; this covers transient 401/403/405
	var lastErr error

	for attempt := 1; attempt <= maxRetries; attempt++ {
		if attempt > 1 {
			fmt.Printf("   ðŸ”„ [%s] Cart validation retry attempt %d/%d\n", account.Email, attempt, maxRetries)
		}

		// Build GET URL using cart_views endpoint (Target returns 405 for GET on cart_items)
		getURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart_views?cart_type=REGULAR&field_groups=CART%%2CCART_ITEMS%%2CSUMMARY&key=%s", API_KEY)

		// Determine sec-ch-ua values (task fingerprint takes priority, then cookie fingerprint, then defaults)
		valSecChUa := `"Chromium";v="131", "Not_A Brand";v="24"`
		valSecChUaMobile := "?0"
		valSecChUaPlatform := `"Windows"`
		valUA := ""

		if cw.taskFingerprint != nil {
			valSecChUa = cw.taskFingerprint.SecChUa
			valSecChUaPlatform = `"` + cw.taskFingerprint.Platform + `"`
			valUA = cw.taskFingerprint.UserAgent
		} else if cw.currentCookie != nil && cw.currentCookie.HasFingerprint() && cw.currentCookie.Fingerprint.Headers != nil {
			if val, ok := cw.currentCookie.Fingerprint.Headers["sec-ch-ua"]; ok && val != "" {
				valSecChUa = val
			}
			if val, ok := cw.currentCookie.Fingerprint.Headers["sec-ch-ua-mobile"]; ok && val != "" {
				valSecChUaMobile = val
			}
			if val, ok := cw.currentCookie.Fingerprint.Headers["sec-ch-ua-platform"]; ok && val != "" {
				valSecChUaPlatform = val
			}
		}

		// TLS path: use bogdanfinn client with Chrome JA3 + proxy tunnel
		if cw.taskTLSClient != nil && cw.taskFingerprint != nil {
			fmt.Printf("   ðŸ”’ [TLS-ON] validateMultiCart via bogdanfinn+proxy | proxy: %s\n", proxy.MaskProxy(cw.currentProxy))
			cw.setTaskTLSProxy(cw.currentProxy)
			tlsReq, err := fhttp.NewRequest("GET", getURL, nil)
			if err != nil {
				lastErr = fmt.Errorf("failed to create TLS GET request: %w", err)
				continue
			}
			tlsReq.Header.Set("Accept", "application/json")
			tlsReq.Header.Set("Accept-Language", "en-US,en;q=0.9")
			tlsReq.Header.Set("Content-Type", "application/json")
			tlsReq.Header.Set("Origin", "https://www.target.com")
			tlsReq.Header.Set("Referer", "https://www.target.com/cart")
			tlsReq.Header.Set("User-Agent", valUA)
			tlsReq.Header.Set("sec-ch-ua", valSecChUa)
			tlsReq.Header.Set("sec-ch-ua-mobile", valSecChUaMobile)
			tlsReq.Header.Set("sec-ch-ua-platform", valSecChUaPlatform)
			tlsReq.Header.Set("sec-fetch-dest", "empty")
			tlsReq.Header.Set("sec-fetch-mode", "cors")
			tlsReq.Header.Set("sec-fetch-site", "same-site")
			tlsReq.Header.Set("x-application-name", "web")
			for k, v := range shapeHeaders {
				tlsReq.Header.Set(k, v)
			}
			tlsReq.Header.Set("Cookie", account.BuildFullCookieHeader())

			resp, err := cw.doWithDCORetryTLS(tlsReq, nil, "VALIDATE_MULTI_CART_TLS")
			if err != nil {
				fmt.Printf("âŒ [%s] Cart GET (TLS) request failed (attempt %d/%d): %v\n", account.Email, attempt, maxRetries, err)
				lastErr = fmt.Errorf("cart GET request failed: %w", err)
				continue
			}
			bodyBytes, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				fmt.Printf("âŒ [%s] Failed to read cart response: %v\n", account.Email, err)
				lastErr = fmt.Errorf("failed to read cart response: %w", err)
				continue
			}
			if resp.StatusCode != 200 {
				fmt.Printf("âŒ [%s] Cart GET (TLS) failed with status %d (attempt %d/%d): %s\n", account.Email, resp.StatusCode, attempt, maxRetries, string(bodyBytes))
				lastErr = fmt.Errorf("cart GET returned status %d: %s", resp.StatusCode, string(bodyBytes))
				if resp.StatusCode == 405 || resp.StatusCode == 401 || resp.StatusCode == 403 {
					if attempt < maxRetries {
						time.Sleep(500 * time.Millisecond)
						continue
					}
				}
				return lastErr
			}

			var cartResponse struct {
				CartItems []struct {
					CartItemID string `json:"cart_item_id"`
					TCIN       string `json:"tcin"`
					Quantity   int    `json:"quantity"`
				} `json:"cart_items"`
			}
			if err := json.Unmarshal(bodyBytes, &cartResponse); err != nil {
				fmt.Printf("âŒ [%s] Failed to parse cart response: %v\n", account.Email, err)
				lastErr = fmt.Errorf("failed to parse cart response: %w", err)
				continue
			}
			expectedItems := make(map[string]int)
			for i, sku := range expectedSKUs {
				expectedItems[sku] = expectedQuantities[i]
			}
			actualItems := make(map[string]int)
			for _, item := range cartResponse.CartItems {
				actualItems[item.TCIN] += item.Quantity
			}
			var validationErrors []string
			for sku, expectedQty := range expectedItems {
				actualQty, exists := actualItems[sku]
				if !exists {
					validationErrors = append(validationErrors, fmt.Sprintf("SKU %s missing (expected qty: %d)", sku, expectedQty))
				} else if actualQty != expectedQty {
					validationErrors = append(validationErrors, fmt.Sprintf("SKU %s qty mismatch (expected: %d, actual: %d)", sku, expectedQty, actualQty))
				}
			}
			if len(actualItems) > len(expectedItems) {
				validationErrors = append(validationErrors, fmt.Sprintf("cart has unexpected items (expected %d SKUs, found %d)", len(expectedItems), len(actualItems)))
			}
			if len(validationErrors) > 0 {
				fmt.Printf("âŒ [%s] Cart validation errors (attempt %d/%d): %v\n", account.Email, attempt, maxRetries, validationErrors)
				lastErr = fmt.Errorf("cart validation failed: %v", validationErrors)
				if attempt < maxRetries {
					continue
				}
				return lastErr
			}
			fmt.Printf("âœ… [%s] Cart validation succeeded (TLS) - found %d items\n", account.Email, len(cartResponse.CartItems))
			return nil
		}

		// Standard path (TLS-OFF)
		fmt.Printf("   ðŸ”“ [TLS-OFF] validateMultiCart via Go http\n")
		req, err := http.NewRequest("GET", getURL, nil)
		if err != nil {
			lastErr = fmt.Errorf("failed to create GET request: %w", err)
			continue
		}

		// Set standard headers
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://www.target.com")
		req.Header.Set("Referer", "https://www.target.com/cart")

		req.Header.Set("sec-ch-ua", valSecChUa)
		req.Header.Set("sec-ch-ua-mobile", valSecChUaMobile)
		req.Header.Set("sec-ch-ua-platform", valSecChUaPlatform)
		req.Header.Set("sec-fetch-dest", "empty")
		req.Header.Set("sec-fetch-mode", "cors")
		req.Header.Set("sec-fetch-site", "same-site")
		req.Header.Set("x-application-name", "web")
		// Do NOT set User-Agent - use Go's default (same as clearCart)

		// Apply Shape Security headers
		for k, v := range shapeHeaders {
			req.Header.Set(k, v)
		}

		// Set authentication cookies â€” use full browser cookies (30+) with auth overrides
		req.Header.Set("Cookie", account.BuildFullCookieHeader())

		// Execute GET request with DCO retry (429 handled by wrapper â€” spams up to 500 times)
		resp, err := cw.doWithDCORetry(cw.client, req, nil, "VALIDATE_MULTI_CART")
		if err != nil {
			fmt.Printf("âŒ [%s] Cart GET request failed (attempt %d/%d): %v\n", account.Email, attempt, maxRetries, err)
			lastErr = fmt.Errorf("cart GET request failed: %w", err)
			continue
		}
		defer resp.Body.Close()

		// Read response body
		bodyBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			fmt.Printf("âŒ [%s] Failed to read cart response: %v\n", account.Email, err)
			lastErr = fmt.Errorf("failed to read cart response: %w", err)
			continue
		}

		// Check status code (429 already handled by doWithDCORetry)
		if resp.StatusCode != 200 {
			fmt.Printf("âŒ [%s] Cart GET failed with status %d (attempt %d/%d)\n", account.Email, resp.StatusCode, attempt, maxRetries)
			fmt.Printf("   Response body: %s\n", string(bodyBytes))

			// Special handling for 405 errors
			if resp.StatusCode == 405 {
				fmt.Printf("   âš ï¸  405 Method Not Allowed - proxy mismatch or API issue\n")
				fmt.Printf("   Proxy used: %s\n", task.AssignedProxy)
			}

			lastErr = fmt.Errorf("cart GET returned status %d: %s", resp.StatusCode, string(bodyBytes))

			// For 405/401/403 errors, retry might help (transient issues)
			if resp.StatusCode == 405 || resp.StatusCode == 401 || resp.StatusCode == 403 {
				if attempt < maxRetries {
					time.Sleep(500 * time.Millisecond)
					continue // Retry
				}
			}

			// For other non-retryable errors, fail immediately
			return lastErr
		}

		// Parse cart response
		var cartResponse struct {
			CartItems []struct {
				CartItemID string `json:"cart_item_id"`
				TCIN       string `json:"tcin"`
				Quantity   int    `json:"quantity"`
			} `json:"cart_items"`
		}

		if err := json.Unmarshal(bodyBytes, &cartResponse); err != nil {
			fmt.Printf("âŒ [%s] Failed to parse cart response: %v\n", account.Email, err)
			lastErr = fmt.Errorf("failed to parse cart response: %w", err)
			continue
		}

		// Build expected items map
		expectedItems := make(map[string]int) // TCIN â†’ expected quantity
		for i, sku := range expectedSKUs {
			expectedItems[sku] = expectedQuantities[i]
		}

		// Build actual items map
		actualItems := make(map[string]int) // TCIN â†’ actual quantity
		for _, item := range cartResponse.CartItems {
			actualItems[item.TCIN] += item.Quantity
		}

		// Validate: Check all expected items present with correct quantities
		var validationErrors []string
		for sku, expectedQty := range expectedItems {
			actualQty, exists := actualItems[sku]
			if !exists {
				validationErrors = append(validationErrors, fmt.Sprintf("SKU %s missing (expected qty: %d)", sku, expectedQty))
			} else if actualQty != expectedQty {
				validationErrors = append(validationErrors, fmt.Sprintf("SKU %s qty mismatch (expected: %d, actual: %d)", sku, expectedQty, actualQty))
			}
		}

		// Check for unexpected items
		if len(actualItems) > len(expectedItems) {
			validationErrors = append(validationErrors, fmt.Sprintf("cart has unexpected items (expected %d SKUs, found %d)", len(expectedItems), len(actualItems)))
		}

		// If validation errors found, retry might help (ATC could still be processing)
		if len(validationErrors) > 0 {
			fmt.Printf("âŒ [%s] Cart validation errors (attempt %d/%d):\n", account.Email, attempt, maxRetries)
			for _, errMsg := range validationErrors {
				fmt.Printf("   - %s\n", errMsg)
			}
			lastErr = fmt.Errorf("cart validation failed: %v", validationErrors)

			// Retry on validation errors (maybe ATC is still processing)
			if attempt < maxRetries {
				continue
			}
			return lastErr
		}

		// Success!
		fmt.Printf("âœ… [%s] Cart validation succeeded - found %d items in cart\n", account.Email, len(cartResponse.CartItems))
		return nil
	}

	// All retries exhausted
	return fmt.Errorf("cart validation failed after %d attempts: %w", maxRetries, lastErr)
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > len(substr) && findSubstring(s, substr))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// ─── Post-Order Address Redirect ───────────────────────────────────────────

// runAddressRedirect is called at both checkout success points when task.ChangeAddressOnSubmit is set.
// It updates the badge to "Redirecting Addy", attempts the redirect, then sets a final badge and sends a webhook.
func (cw *CheckoutWorker) runAddressRedirect(account *storage.Account, task *storage.Task, orderNumber, cartID string) {
	if !task.ChangeAddressOnSubmit || task.MasterAddressProfileID == "" {
		return
	}
	logger.LogEvent("[%s] Starting address redirect for order %s → profile %s", account.Email, orderNumber, task.MasterAddressProfileID)
	cw.setBadge("amber", "Redirecting Addy")

	masterProfileName := task.MasterAddressProfileID // fallback if profile load fails
	newAddress := ""

	err := cw.attemptAddressRedirect(account, task, orderNumber, cartID, &masterProfileName, &newAddress)
	if err != nil {
		logger.LogEvent("[%s] Address redirect FAILED: %v", account.Email, err)
		cw.setBadge("red", "Redirect Failed")
		cw.webhookSender.SendAddressChangeFailed(account.Email, orderNumber, masterProfileName, err.Error())
		return
	}

	logger.LogEvent("[%s] Address redirect SUCCESS", account.Email)
	cw.setBadge("green", "Addy Changed")
	cw.webhookSender.SendAddressChangeSuccess(account.Email, orderNumber, masterProfileName, newAddress)
}

// attemptAddressRedirect executes the 4-step post-order address change flow.
// Fills masterProfileName and newAddress with human-readable values for webhook/badge use.
func (cw *CheckoutWorker) attemptAddressRedirect(
	account *storage.Account,
	task *storage.Task,
	orderNumber, cartID string,
	masterProfileName, newAddress *string,
) error {
	if cw.profileLoader == nil {
		return fmt.Errorf("profileLoader not configured")
	}

	// Load master address profile fresh at checkout time so address updates take effect immediately.
	masterProfile, err := cw.profileLoader(task.MasterAddressProfileID)
	if err != nil {
		return fmt.Errorf("load master profile: %w", err)
	}
	*masterProfileName = masterProfile.Name
	addr := masterProfile.ShippingAddress
	*newAddress = fmt.Sprintf("%s %s, %s %s %s", addr.FirstName, addr.LastName, addr.AddressLine1, addr.City, addr.State)
	logger.LogEvent("[%s] Redirect target: %s", account.Email, *newAddress)

	// Step 1: Create address in Target's system and get address_id.
	addressID, err := cw.createRedirectAddress(account, addr)
	if err != nil {
		return fmt.Errorf("create address: %w", err)
	}
	logger.LogEvent("[%s] Created redirect address ID: %s", account.Email, addressID)

	// Step 2: Initiate address change (associates new address with order).
	if err := cw.initiateAddressChange(account, orderNumber, addressID); err != nil {
		return fmt.Errorf("initiate: %w", err)
	}
	logger.LogEvent("[%s] Address change initiated", account.Email)

	// Step 3: Confirm address change (commits it with cart_id).
	if err := cw.confirmAddressChange(account, orderNumber, cartID); err != nil {
		return fmt.Errorf("confirm: %w", err)
	}
	logger.LogEvent("[%s] Address change confirmed (204)", account.Email)

	// Step 4: Verify — GET post_orders to dump response for debugging; best-effort.
	cw.verifyAddressChanged(account, orderNumber)

	return nil
}

// createRedirectAddress POSTs to guest_addresses to register the master address in Target's system.
// Returns the address_id needed for subsequent initiate/confirm calls.
// Retries with skip_address_validation=true on 409 conflict (USPS validation failure).
func (cw *CheckoutWorker) createRedirectAddress(account *storage.Account, addr storage.ShippingAddress) (string, error) {
	url := "https://api.target.com/guest_addresses/v1/addresses"

	for _, skipValidation := range []bool{false, true} {
		body := map[string]interface{}{
			"address_line1":           addr.AddressLine1,
			"address_line2":           addr.AddressLine2,
			"city":                    addr.City,
			"zip_code":                addr.ZipCode,
			"state":                   addr.State,
			"country":                 "US",
			"default_address":         false,
			"delivery_instructions":   "",
			"first_name":              addr.FirstName,
			"last_name":               addr.LastName,
			"phone_number":            addr.PhoneNumber,
			"address_type":            "S",
			"drop_off_location":       "",
			"building_name":           "",
			"security_code":           "",
			"call_box":                "",
			"address_category":        "",
			"skip_address_validation": skipValidation,
		}
		data, err := json.Marshal(body)
		if err != nil {
			return "", err
		}

		req, err := http.NewRequest("POST", url, bytes.NewBuffer(data))
		if err != nil {
			return "", err
		}
		cw.setRedirectHeaders(req, guestAddressAPIKey, "https://www.target.com/account/settings/addresses/new")
		req.Header.Set("Cookie", account.BuildFullCookieHeader())

		resp, err := cw.client.Do(req)
		if err != nil {
			return "", fmt.Errorf("create address request: %w", err)
		}
		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		logger.LogEvent("[%s] [redirect] createAddress skip=%v status=%d body=%s", account.Email, skipValidation, resp.StatusCode, truncate(string(respBody), 500))

		if resp.StatusCode == 201 {
			var result map[string]interface{}
			if err := json.Unmarshal(respBody, &result); err != nil {
				return "", fmt.Errorf("parse create address response: %w", err)
			}
			// Response nests the address under "address": {"address_id": "..."}
			if addrObj, ok := result["address"].(map[string]interface{}); ok {
				if id, ok := addrObj["address_id"].(string); ok && id != "" {
					return id, nil
				}
			}
			// Fallback: top-level id / address_id
			if id, ok := result["id"].(string); ok && id != "" {
				return id, nil
			}
			if id, ok := result["address_id"].(string); ok && id != "" {
				return id, nil
			}
			return "", fmt.Errorf("address_id not found in 201 response: %s", truncate(string(respBody), 200))
		}
		if resp.StatusCode == 409 && !skipValidation {
			logger.LogEvent("[%s] [redirect] createAddress 409 conflict, retrying with skip_address_validation=true", account.Email)
			continue
		}
		return "", fmt.Errorf("create address returned %d: %s", resp.StatusCode, truncate(string(respBody), 200))
	}
	return "", fmt.Errorf("create address: all retries exhausted")
}

// initiateAddressChange POSTs to post_order_addresses/.../initiate to associate the new address with the order.
func (cw *CheckoutWorker) initiateAddressChange(account *storage.Account, orderNumber, addressID string) error {
	url := fmt.Sprintf("https://api.target.com/post_order_addresses/v1/orders/%s/address/initiate", orderNumber)
	referer := fmt.Sprintf("https://www.target.com/orders/%s/edit-address", orderNumber)

	body, _ := json.Marshal(map[string]string{"address_id": addressID})
	req, err := http.NewRequest("POST", url, bytes.NewBuffer(body))
	if err != nil {
		return err
	}
	cw.setRedirectHeaders(req, postPurchaseAPIKey, referer)
	req.Header.Set("Cookie", account.BuildFullCookieHeader())

	resp, err := cw.client.Do(req)
	if err != nil {
		return fmt.Errorf("initiate request: %w", err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	logger.LogEvent("[%s] [redirect] initiateAddressChange status=%d body=%s", account.Email, resp.StatusCode, truncate(string(respBody), 500))

	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		return fmt.Errorf("initiate returned %d: %s", resp.StatusCode, truncate(string(respBody), 200))
	}
	return nil
}

// confirmAddressChange PUTs to post_order_addresses/.../confirm to commit the address change.
// 204 No Content is the expected success response.
func (cw *CheckoutWorker) confirmAddressChange(account *storage.Account, orderNumber, cartID string) error {
	url := fmt.Sprintf("https://api.target.com/post_order_addresses/v1/orders/%s/address/confirm", orderNumber)
	referer := fmt.Sprintf("https://www.target.com/orders/%s/edit-address", orderNumber)

	body, _ := json.Marshal(map[string]string{"cart_id": cartID})
	req, err := http.NewRequest("PUT", url, bytes.NewBuffer(body))
	if err != nil {
		return err
	}
	cw.setRedirectHeaders(req, postPurchaseAPIKey, referer)
	req.Header.Set("Cookie", account.BuildFullCookieHeader())

	resp, err := cw.client.Do(req)
	if err != nil {
		return fmt.Errorf("confirm request: %w", err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	logger.LogEvent("[%s] [redirect] confirmAddressChange status=%d body=%s", account.Email, resp.StatusCode, truncate(string(respBody), 500))

	// 204 = No Content = success
	if resp.StatusCode != 200 && resp.StatusCode != 201 && resp.StatusCode != 204 {
		return fmt.Errorf("confirm returned %d: %s", resp.StatusCode, truncate(string(respBody), 200))
	}
	return nil
}

// verifyAddressChanged GETs post_orders to confirm the address updated; dumps response for debugging.
func (cw *CheckoutWorker) verifyAddressChanged(account *storage.Account, orderNumber string) {
	url := fmt.Sprintf("https://api.target.com/post_orders/v1/%s?key=%s", orderNumber, postPurchaseAPIKey)
	referer := fmt.Sprintf("https://www.target.com/orders/%s", orderNumber)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		logger.LogEvent("[%s] [redirect] verifyAddressChanged: create request error: %v", account.Email, err)
		return
	}
	cw.setRedirectHeaders(req, postPurchaseAPIKey, referer)
	req.Header.Set("Cookie", account.BuildFullCookieHeader())

	resp, err := cw.client.Do(req)
	if err != nil {
		logger.LogEvent("[%s] [redirect] verifyAddressChanged: request error: %v", account.Email, err)
		return
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	logger.LogEvent("[%s] [redirect] verifyAddressChanged status=%d body=%s", account.Email, resp.StatusCode, truncate(string(respBody), 1000))
}

// setRedirectHeaders sets the standard browser headers for post-order address redirect API calls.
// These endpoints don't require Shape headers — just standard browser headers + API key.
func (cw *CheckoutWorker) setRedirectHeaders(req *http.Request, apiKey, referer string) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://www.target.com")
	req.Header.Set("Referer", referer)
	req.Header.Set("sec-ch-ua", `"Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"`)
	req.Header.Set("sec-ch-ua-mobile", "?0")
	req.Header.Set("sec-ch-ua-platform", `"Windows"`)
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-site", "same-site")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("x-api-key", apiKey)
}

// truncate caps a string at n bytes for log output.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}


