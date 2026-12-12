package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"eclipse-gui/internal/cookies"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	"github.com/go-rod/stealth"
	"github.com/ysmood/gson"
)

// monitorBound holds pre-resolved monitor coordinates (avoids importing screen pkg here)
type monitorBound struct {
	X, Y, Width, Height int32
}

// LoginHarvester captures Shape headers from the Target login page's authentication context.
// Unlike the ATC harvester (which captures from cart_items), this captures from
// passwordless_preauthentications — including x-application-mouse-tool-key.
type LoginHarvester struct {
	mu           sync.Mutex
	running      bool
	cancel       context.CancelFunc
	browserPaths []string
	proxyAddrs   []string // host:port:user:pass format
	windowCount  int
	tempDir      string // Where to write login_h*.json files
	harvesterID  int

	// GUI harvester settings
	cookieTTLSeconds        int
	maxCookies              int
	targetMonitor           int
	monitorBounds           []monitorBound
	cookiePool              cookies.CookiePoolInterface // for pool size check
	useRealFingerprints     bool
	useMinimalStealth       bool
	exeDir                  string // for fingerprint data path
}

// LoginHarvestData is the JSON structure written to login_h*.json files
type LoginHarvestData struct {
	ID          string                   `json:"id"`
	ShapeData   map[string]string        `json:"shapeData"`
	HeaderSets  []map[string]string      `json:"headerSets"`  // Multiple shape header sets (per-request A/B differ)
	DeviceInfo  map[string]interface{}   `json:"deviceInfo"`  // Captured device_info from request body
	Fingerprint map[string]interface{}   `json:"fingerprint"`
	Proxy       interface{}              `json:"proxy"`
	Cookies     []map[string]interface{} `json:"cookies"` // Browser cookies for session replay
	Metadata    struct {
		CreatedAt      int64  `json:"createdAt"`
		ExpiresAt      int64  `json:"expiresAt"`
		Source         string `json:"source"`
		HarvesterID    int    `json:"harvesterID"`
		ProxyUsed      string `json:"proxyUsed"`
		BrowserProfile string `json:"browserProfile"`
	} `json:"metadata"`
	Browser string `json:"browser"`
}

// matchesDynamicShapePattern detects shape headers by suffix pattern.
// Shape headers follow x-{obfuscated-prefix}-{suffix} where suffix is a known value.
// This handles prefix rotation without code changes.
func matchesDynamicShapePattern(header string) bool {
	if !strings.HasPrefix(header, "x-") {
		return false
	}
	suffixes := []string{"-a0", "-a", "-b", "-c", "-d", "-f", "-z"}
	for _, s := range suffixes {
		if strings.HasSuffix(header, s) && len(header) > len("x-")+len(s) {
			return true
		}
	}
	return false
}

// generateRandomEmail returns a random email like user@example.com for the login form
func generateRandomEmail() string {
	num := rand.Intn(90000) + 10000
	return fmt.Sprintf("user%d@gmail.com", num)
}

// randomizeFingerprint returns per-window varied fingerprint values to avoid identical shape headers
func randomizeFingerprint(windowID int) (screenW, screenH, cores, mem int) {
	resolutions := [][2]int{{1920, 1080}, {2560, 1440}, {1536, 864}, {1440, 900}, {1366, 768}}
	coreOpts := []int{4, 8, 12, 16}
	memOpts := []int{4, 8, 16}
	r := rand.New(rand.NewSource(int64(windowID) + time.Now().UnixNano()))
	res := resolutions[r.Intn(len(resolutions))]
	return res[0], res[1], coreOpts[r.Intn(len(coreOpts))], memOpts[r.Intn(len(memOpts))]
}

// NewLoginHarvester creates a new login harvester instance
func NewLoginHarvester(browserPaths []string, proxyAddrs []string, windowCount int, tempDir string,
	cookieTTLSeconds, maxCookies, targetMonitor int,
	monitorBounds []monitorBound, cookiePool cookies.CookiePoolInterface,
	useRealFingerprints, useMinimalStealth bool, exeDir string) *LoginHarvester {
	if windowCount <= 0 {
		windowCount = 1
	}
	if cookieTTLSeconds <= 0 {
		cookieTTLSeconds = 14400 // default 4 hours
	}
	return &LoginHarvester{
		browserPaths:        browserPaths,
		proxyAddrs:          proxyAddrs,
		windowCount:         windowCount,
		tempDir:             tempDir,
		harvesterID:         1,
		cookieTTLSeconds:    cookieTTLSeconds,
		maxCookies:          maxCookies,
		targetMonitor:       targetMonitor,
		monitorBounds:       monitorBounds,
		cookiePool:          cookiePool,
		useRealFingerprints: useRealFingerprints,
		useMinimalStealth:   useMinimalStealth,
		exeDir:              exeDir,
	}
}

// Start begins the login harvester loop
func (lh *LoginHarvester) Start() error {
	lh.mu.Lock()
	defer lh.mu.Unlock()

	if lh.running {
		return fmt.Errorf("login harvester already running")
	}

	// Ensure temp directory exists
	if err := os.MkdirAll(lh.tempDir, 0755); err != nil {
		return fmt.Errorf("failed to create temp dir: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	lh.cancel = cancel
	lh.running = true

	for i := 0; i < lh.windowCount; i++ {
		go lh.harvestLoop(ctx, i+1)
	}

	fmt.Printf("[LoginHarvester] Started %d harvester window(s)\n", lh.windowCount)
	return nil
}

// Stop stops the login harvester
func (lh *LoginHarvester) Stop() {
	lh.mu.Lock()
	defer lh.mu.Unlock()

	if !lh.running {
		return
	}

	lh.cancel()
	lh.running = false
	fmt.Println("[LoginHarvester] Stopped")
}

// IsRunning returns whether the harvester is active
func (lh *LoginHarvester) IsRunning() bool {
	lh.mu.Lock()
	defer lh.mu.Unlock()
	return lh.running
}

// harvestLoop is the main loop for a single harvester window
func (lh *LoginHarvester) harvestLoop(ctx context.Context, windowID int) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		// Pool-full check: wait instead of spinning browsers when at capacity
		if lh.maxCookies > 0 && lh.cookiePool != nil {
			stats, err := lh.cookiePool.GetPoolStats()
			if err == nil && stats.Total >= lh.maxCookies {
				fmt.Printf("[LoginHarvester #%d] Pool at capacity (%d/%d), waiting 30s...\n", windowID, stats.Total, lh.maxCookies)
				select {
				case <-time.After(30 * time.Second):
					continue
				case <-ctx.Done():
					return
				}
			}
		}

		// Recover from panics (Rod browser.Close() can panic)
		func() {
			defer func() {
				if r := recover(); r != nil {
					fmt.Printf("[LoginHarvester #%d] Recovered from panic: %v\n", windowID, r)
				}
			}()
			err := lh.doHarvest(ctx, windowID)
			if err != nil {
				fmt.Printf("[LoginHarvester #%d] Harvest failed: %v\n", windowID, err)
			}
		}()

		fmt.Printf("[LoginHarvester #%d] Starting next cycle...\n", windowID)
	}
}

// doHarvest performs a single login page harvest cycle
func (lh *LoginHarvester) doHarvest(ctx context.Context, windowID int) error {
	// Pick a browser path (round-robin)
	browserPath := ""
	if len(lh.browserPaths) > 0 {
		browserPath = lh.browserPaths[(windowID-1)%len(lh.browserPaths)]
	}

	// Pick a proxy (round-robin, optional)
	var proxyAddr string
	if len(lh.proxyAddrs) > 0 {
		proxyAddr = lh.proxyAddrs[(windowID-1)%len(lh.proxyAddrs)]
	}

	// Configure launcher
	fmt.Printf("[LoginHarvester #%d] Launching browser...\n", windowID)
	l := launcher.New().
		Leakless(false).
		Headless(false).
		Set("disable-blink-features", "AutomationControlled").
		Set("disable-dev-shm-usage").
		Set("no-sandbox").
		Set("disable-setuid-sandbox").
		Delete("enable-automation").
		Set("disable-infobars").
		Set("disable-background-timer-throttling").
		Set("disable-backgrounding-occluded-windows").
		Set("disable-renderer-backgrounding").
		Set("lang", "en-US").
		Set("dns-prefetch-disable")

	if browserPath != "" {
		l = l.Bin(browserPath)
	}

	// Monitor positioning
	if lh.targetMonitor > 0 && lh.targetMonitor <= len(lh.monitorBounds) {
		m := lh.monitorBounds[lh.targetMonitor-1]
		l = l.Set("window-position", fmt.Sprintf("%d,%d", m.X, m.Y))
		l = l.Set("window-size", fmt.Sprintf("%d,%d", m.Width, m.Height))
	} else if len(lh.monitorBounds) > 0 {
		// Auto (0): distribute windows across monitors
		idx := (windowID - 1) % len(lh.monitorBounds)
		m := lh.monitorBounds[idx]
		l = l.Set("window-position", fmt.Sprintf("%d,%d", m.X, m.Y))
		l = l.Set("window-size", fmt.Sprintf("%d,%d", m.Width, m.Height))
	}

	var proxyForwarder *ProxyForwarder
	if proxyAddr != "" {
		proxyParts := strings.SplitN(proxyAddr, ":", 4)
		if len(proxyParts) >= 2 {
			proxyHost := proxyParts[0]
			proxyPort := proxyParts[1]
			var proxyUser, proxyPass string
			if len(proxyParts) == 4 {
				proxyUser = proxyParts[2]
				proxyPass = proxyParts[3]
			}
			if proxyUser != "" {
				// Auth proxy: start local forwarder that adds Proxy-Authorization
				pf, pfErr := NewProxyForwarder(proxyHost, proxyPort, proxyUser, proxyPass)
				if pfErr != nil {
					return fmt.Errorf("failed to start proxy forwarder: %w", pfErr)
				}
				proxyForwarder = pf
				l = l.Proxy(pf.Addr())
			} else {
				// Non-auth proxy: Chrome handles it directly
				l = l.Proxy(fmt.Sprintf("%s:%s", proxyHost, proxyPort))
			}
			fmt.Printf("[LoginHarvester #%d] Configured proxy: %s:%s (auth: %v)\n", windowID, proxyHost, proxyPort, proxyUser != "")
		}
	}

	controlURL, err := l.Launch()
	if err != nil {
		return fmt.Errorf("failed to launch browser: %w", err)
	}

	browser := rod.New().ControlURL(controlURL)
	if err := browser.Connect(); err != nil {
		return fmt.Errorf("failed to connect to browser: %w", err)
	}
	defer func() {
		done := make(chan struct{})
		go func() {
			browser.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			fmt.Printf("[LoginHarvester #%d] Browser close timed out, force killing\n", windowID)
		}
		if proxyForwarder != nil {
			proxyForwarder.Close()
		}
	}()

	// Create stealth page and clean up any extra tabs (Aloha welcome, etc.)
	fmt.Printf("[LoginHarvester #%d] Created stealth page\n", windowID)
	page := stealth.MustPage(browser)
	defer page.Close()
	cleanupBrowserTabs(browser, page)

	// Inject stealth fingerprint overrides BEFORE any navigation
	// Shape JS (ssx.mod.js), FingerprintJS, and smudge.js will fingerprint the browser
	// environment. We ensure it looks like a real non-automated Chrome with per-window variation.
	if lh.useMinimalStealth {
		fmt.Printf("[LoginHarvester #%d] Minimal stealth mode — skipping custom fingerprint overrides\n", windowID)
	} else {
		var stealthScript string
		if lh.useRealFingerprints {
			if err := ensureFingerprintsLoaded(lh.exeDir); err == nil {
				fp := getRandomRealFingerprint(windowID)
				if fp != nil {
					stealthScript = buildRealFingerprintStealthScript(fp)
					fmt.Printf("[LoginHarvester #%d] Using real fingerprint (UA: %.60s, GPU: %.40s)\n",
						windowID, fp.Navigator.UserAgent, fp.GPU.Renderer)
				}
			} else {
				fmt.Printf("[LoginHarvester #%d] Failed to load real fingerprints: %v, falling back to default\n", windowID, err)
			}
		}
		if stealthScript == "" {
			// Derive platform/version from browser's actual UA to avoid has_lied_os mismatch
			actualUA := page.MustEval(`() => navigator.userAgent`).String()
			var screenW, screenH, cores, mem int
			stealthScript, screenW, screenH, cores, mem = buildDefaultStealthScript(windowID, actualUA)
			fmt.Printf("[LoginHarvester #%d] Using default fingerprint (screen: %dx%d, cores: %d, mem: %d)\n",
				windowID, screenW, screenH, cores, mem)
		}

		page.MustEvalOnNewDocument(stealthScript)
		fmt.Printf("[LoginHarvester #%d] Injected stealth JS via EvalOnNewDocument\n", windowID)
	}

	// Set Accept-Language header at CDP level to match navigator.languages
	proto.NetworkSetExtraHTTPHeaders{
		Headers: proto.NetworkHeaders{
			"Accept-Language": gson.New("en-US,en;q=0.9"),
		},
	}.Call(page)

	// Set up request hijacking
	// BLOCK gsp.target.com from the very start — shape-header-bearing API requests never reach Target
	// BLOCK api.target.com — analytics/firefly carry shape headers too
	// BLOCK FullStory — reduces tracking noise
	// ALLOW everything else: www.target.com HTML/JS/CSS, assets.targetimg1.com CDN (Shape JS, FingerprintJS, smudge.js)
	fmt.Printf("[LoginHarvester #%d] Setting up request interceptor (blocking gsp/api from start)...\n", windowID)

	fingerprint := make(map[string]interface{})

	var capturedDeviceInfo map[string]interface{}
	var allCaptures []map[string]string
	var capturesMu sync.Mutex
	captured := make(chan bool, 10)
	var readyToCapture int32  // 0 = not armed, 1 = capturing
	var loginFormLoaded int32 // 0 = allow gsp through (auth_codes redirect), 1 = block gsp

	router := page.HijackRequests()

	// gsp.target.com — 2-phase blocking:
	// Phase 0 (loginFormLoaded=0): ALLOW all gsp requests (auth_codes OAuth redirect needed for login form)
	// Phase 1 (loginFormLoaded=1): BLOCK gsp (except session_validations which has no Shape headers)
	// Phase 2 (readyToCapture=1): BLOCK + capture preauthentications headers
	router.MustAdd("*gsp.target.com*", func(hijack *rod.Hijack) {
		reqURL := hijack.Request.URL().String()

		// detectShapeHeaders checks raw CDP headers for Shape header presence.
		detectShapeHeaders := func() []string {
			var found []string
			for key := range hijack.Request.Headers() {
				keyLower := strings.ToLower(key)
				if strings.HasPrefix(keyLower, "x-gyjwza5z-") {
					found = append(found, keyLower)
				}
			}
			return found
		}

		// Phase 0: allow ALL gsp requests. Shape headers haven't been generated yet
		// (no user interaction), so nothing is "burned." ssx.mod.js needs gsp access
		// to initialize and set the 3YCzT93n Shape cookie.
		if atomic.LoadInt32(&loginFormLoaded) == 0 {
			shapeFound := detectShapeHeaders()
			action := "ALLOW"
			if len(shapeFound) > 0 {
				action = "⚠ ALLOW (SHAPE DETECTED!)"
			}
			fmt.Printf("[LoginHarvester #%d] Phase 0 %s: %s  shape=%v\n", windowID, action,
				reqURL[strings.LastIndex(reqURL, "/")+1:], shapeFound)
			hijack.ContinueRequest(&proto.FetchContinueRequest{})
			return
		}

		// Phase 1+: capture shape headers from preauthentications requests when armed
		if atomic.LoadInt32(&readyToCapture) >= 1 &&
			strings.Contains(reqURL, "passwordless_preauthentications") {

			fmt.Printf("[LoginHarvester #%d] Captured passwordless_preauthentications! method=%s\n", windowID, hijack.Request.Method())

			// CORS preflight: forward OPTIONS to gsp.target.com so the browser
			// gets CORS approval and sends the actual POST with shape headers
			if hijack.Request.Method() == "OPTIONS" {
				fmt.Printf("[LoginHarvester #%d] CORS preflight for preauthentications — forwarding\n", windowID)
				hijack.ContinueRequest(&proto.FetchContinueRequest{})
				return
			}

			// Diagnostic: dump ALL raw CDP headers before matching
			rawHeaders := hijack.Request.Headers()
			fmt.Printf("[LoginHarvester #%d] === ALL HEADERS on preauthentications ===\n", windowID)
			for k, v := range rawHeaders {
				fmt.Printf("[LoginHarvester #%d]   %s: %.80s\n", windowID, k, v.String())
			}
			fmt.Printf("[LoginHarvester #%d] === END HEADERS ===\n", windowID)

			// Use raw CDP headers (proto.NetworkHeaders) instead of hijack.Request.Req().Header
			// to avoid any http.Header parsing/normalization edge cases
			headerSet := make(map[string]string)
			for key, jsonVal := range rawHeaders {
				keyLower := strings.ToLower(key)
				val := jsonVal.String()

				// Capture Shape headers — hardcoded prefix + dynamic detection
				if strings.HasPrefix(keyLower, "x-gyjwza5z-") ||
					keyLower == "x-application-mouse-tool-key" ||
					matchesDynamicShapePattern(keyLower) {
					headerSet[keyLower] = val
					fmt.Printf("[LoginHarvester #%d]    SHAPE: %s = %.60s\n", windowID, keyLower, val)
				}

				// Capture fingerprint headers (only on first capture)
				switch keyLower {
				case "user-agent":
					fingerprint["user_agent"] = val
				case "sec-ch-ua":
					if headers, ok := fingerprint["headers"].(map[string]interface{}); ok {
						headers["sec-ch-ua"] = val
					} else {
						fingerprint["headers"] = map[string]interface{}{"sec-ch-ua": val}
					}
				case "sec-ch-ua-mobile":
					if headers, ok := fingerprint["headers"].(map[string]interface{}); ok {
						headers["sec-ch-ua-mobile"] = val
					} else {
						fingerprint["headers"] = map[string]interface{}{"sec-ch-ua-mobile": val}
					}
				case "sec-ch-ua-platform":
					if headers, ok := fingerprint["headers"].(map[string]interface{}); ok {
						headers["sec-ch-ua-platform"] = val
					} else {
						fingerprint["headers"] = map[string]interface{}{"sec-ch-ua-platform": val}
					}
				}
			}

			// Capture device_info from request body (first time only)
			capturesMu.Lock()
			if capturedDeviceInfo == nil {
				bodyStr := hijack.Request.Body()
				if bodyStr != "" {
					var bodyParsed map[string]interface{}
					if err := json.Unmarshal([]byte(bodyStr), &bodyParsed); err == nil {
						if di, ok := bodyParsed["device_info"].(map[string]interface{}); ok {
							capturedDeviceInfo = di
							fmt.Printf("[LoginHarvester #%d] Captured device_info (canvas: %v)\n",
								windowID, di["canvas"])
						}
					}
				}
			}

			if len(headerSet) > 0 {
				allCaptures = append(allCaptures, headerSet)
				fmt.Printf("[LoginHarvester #%d] Captured set %d/8\n", windowID, len(allCaptures))
			}
			capturesMu.Unlock()

			// Signal each capture
			select {
			case captured <- true:
			default:
			}
		} else if strings.Contains(reqURL, "gsp.target.com") {
			// session_validations carries NO Shape headers (only x-application-mouse-tool-key).
			// The auth server requires it to validate the OAuth session before preauthentications.
			// Blocking it causes 401 _ERR_AUTH_DENIED on subsequent preauthentications.
			if strings.Contains(reqURL, "session_validations") {
				shapeFound := detectShapeHeaders()
				if len(shapeFound) > 0 {
					fmt.Printf("[LoginHarvester #%d] ⚠ session_validations has UNEXPECTED Shape headers: %v — BLOCKING\n", windowID, shapeFound)
					hijack.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
					return
				}
				fmt.Printf("[LoginHarvester #%d] ALLOW session_validations (confirmed no Shape headers)\n", windowID)
				hijack.ContinueRequest(&proto.FetchContinueRequest{})
				return
			}

			phase := "Phase 1"
			if atomic.LoadInt32(&readyToCapture) >= 1 {
				phase = "Phase 2"
			}
			shapeFound := detectShapeHeaders()
			fmt.Printf("[LoginHarvester #%d] %s BLOCK: %s  shape=%v\n", windowID, phase,
				reqURL[strings.LastIndex(reqURL, "/")+1:], shapeFound)
		}

		hijack.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
	})

	// BLOCK api.target.com — analytics/firefly carry shape headers
	router.MustAdd("*api.target.com*", func(hijack *rod.Hijack) {
		var shapeFound []string
		for key := range hijack.Request.Headers() {
			if strings.HasPrefix(strings.ToLower(key), "x-gyjwza5z-") {
				shapeFound = append(shapeFound, strings.ToLower(key))
			}
		}
		if len(shapeFound) > 0 {
			reqURL := hijack.Request.URL().String()
			fmt.Printf("[LoginHarvester #%d] BLOCK api.target.com (Shape detected): %s  shape=%v\n",
				windowID, reqURL[strings.LastIndex(reqURL, "/")+1:], shapeFound)
		}
		hijack.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
	})

	// BLOCK FullStory session recording
	router.MustAdd("*fullstory*", func(hijack *rod.Hijack) {
		hijack.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
	})

	// ALLOW everything else: www.target.com, assets.targetimg1.com CDN
	// This includes Shape JS (ssx.mod.js), FingerprintJS, smudge.js — all needed for header generation
	router.MustAdd("*", func(hijack *rod.Hijack) {
		var shapeFound []string
		for key := range hijack.Request.Headers() {
			if strings.HasPrefix(strings.ToLower(key), "x-gyjwza5z-") {
				shapeFound = append(shapeFound, strings.ToLower(key))
			}
		}
		if len(shapeFound) > 0 {
			reqURL := hijack.Request.URL().String()
			fmt.Printf("[LoginHarvester #%d] ⚠ PASS-THROUGH with SHAPE HEADERS: %s  shape=%v\n",
				windowID, reqURL, shapeFound)
		}
		if atomic.LoadInt32(&readyToCapture) >= 1 {
			reqURL := hijack.Request.URL().String()
			// Only log non-asset requests to reduce noise
			if !strings.Contains(reqURL, ".js") && !strings.Contains(reqURL, ".css") &&
				!strings.Contains(reqURL, ".png") && !strings.Contains(reqURL, ".jpg") &&
				!strings.Contains(reqURL, ".woff") && !strings.Contains(reqURL, ".svg") {
				fmt.Printf("[LoginHarvester #%d] PASS-THROUGH: %s\n", windowID, reqURL)
			}
		}
		hijack.ContinueRequest(&proto.FetchContinueRequest{})
	})

	go router.Run()
	defer router.Stop()

	// If proxy is configured, briefly visit an IP-check site so the user can verify
	if proxyAddr != "" {
		fmt.Printf("[LoginHarvester #%d] Checking proxy IP...\n", windowID)
		if navErr := page.Timeout(10 * time.Second).Navigate("https://api.ipify.org"); navErr == nil {
			page.Timeout(5 * time.Second).WaitStable(300 * time.Millisecond)
			ipText, _ := page.MustElement("body").Text()
			fmt.Printf("[LoginHarvester #%d] Proxy IP: %s\n", windowID, strings.TrimSpace(ipText))
			time.Sleep(3 * time.Second)
		} else {
			fmt.Printf("[LoginHarvester #%d] IP check failed (non-critical): %v\n", windowID, navErr)
		}
	}

	// Step 1: Navigate to Target homepage
	fmt.Printf("[LoginHarvester #%d] Navigating to Target homepage...\n", windowID)
	err = page.Timeout(30 * time.Second).Navigate("https://www.target.com")
	if err != nil {
		return fmt.Errorf("homepage navigation failed: %w", err)
	}

	// Step 2: Wait for page to stabilize and Shape scripts to load
	fmt.Printf("[LoginHarvester #%d] Waiting for page to stabilize...\n", windowID)
	if err := page.Timeout(15 * time.Second).WaitStable(300 * time.Millisecond); err != nil {
		fmt.Printf("[LoginHarvester #%d] Page stability wait failed (non-critical): %v\n", windowID, err)
	}
	time.Sleep(2 * time.Second)

	// Verify stealth script effectiveness — log key fingerprint values
	stealthCheck := page.MustEval(`() => {
		return JSON.stringify({
			webdriver: navigator.webdriver,
			platform: navigator.platform,
			vendor: navigator.vendor,
			hardwareConcurrency: navigator.hardwareConcurrency,
			deviceMemory: navigator.deviceMemory,
			maxTouchPoints: navigator.maxTouchPoints,
			languages: navigator.languages,
			hasChrome: !!window.chrome,
			hasChromeRuntime: !!(window.chrome && window.chrome.runtime),
			batteryAPI: typeof navigator.getBattery,
			rtcPeerConn: typeof window.RTCPeerConnection,
			performanceNowPrecision: (function() {
				var v = performance.now();
				return String(v).split('.').length > 1 ? String(v).split('.')[1].length : 0;
			})()
		});
	}`).String()
	fmt.Printf("[LoginHarvester #%d] Stealth check: %s\n", windowID, stealthCheck)

	// Capture Client Hints via JS (now on target.com where EvalOnNewDocument overrides are active)
	uaDataResult := page.MustEval(`() => {
		if (navigator.userAgentData && navigator.userAgentData.brands) {
			const brands = navigator.userAgentData.brands.map(b => '"' + b.brand + '";v="' + b.version + '"').join(', ');
			const mobile = navigator.userAgentData.mobile ? '?1' : '?0';
			const platform = '"' + (navigator.userAgentData.platform || 'Unknown') + '"';
			return JSON.stringify({brands: brands, mobile: mobile, platform: platform});
		}
		return '';
	}`)
	if uaDataStr := uaDataResult.String(); uaDataStr != "" {
		var uaData struct {
			Brands   string `json:"brands"`
			Mobile   string `json:"mobile"`
			Platform string `json:"platform"`
		}
		if json.Unmarshal([]byte(uaDataStr), &uaData) == nil {
			fingerprint["headers"] = map[string]interface{}{
				"sec-ch-ua":          uaData.Brands,
				"sec-ch-ua-mobile":   uaData.Mobile,
				"sec-ch-ua-platform": uaData.Platform,
			}
			fmt.Printf("[LoginHarvester #%d] Captured Client Hints via JS: %s / %s\n",
				windowID, uaData.Brands, uaData.Platform)
		}
	}

	// Warmup mouse movement before any interaction
	warmupMouseMovement(page)
	preInteractionScroll(page)

	// Step 3: Find and click the sign-in button
	fmt.Printf("[LoginHarvester #%d] Looking for sign-in button...\n", windowID)
	signInSelectors := []string{
		`[data-test="@web/AccountLink"]`,
		`#account`,
		`a[href*="/account"]`,
	}
	var signInBtn *rod.Element
	for _, sel := range signInSelectors {
		el, err := page.Timeout(3 * time.Second).Element(sel)
		if err == nil && el != nil {
			signInBtn = el
			fmt.Printf("[LoginHarvester #%d]    Found sign-in button via: %s\n", windowID, sel)
			break
		}
	}
	// Fallback: find by text content
	if signInBtn == nil {
		el, err := page.Timeout(3 * time.Second).ElementR("button, a", "(?i)sign in")
		if err == nil && el != nil {
			signInBtn = el
			fmt.Printf("[LoginHarvester #%d]    Found sign-in button via text match\n", windowID)
		}
	}
	if signInBtn == nil {
		return fmt.Errorf("could not find sign-in button on homepage")
	}

	fmt.Printf("[LoginHarvester #%d] Clicking sign-in button...\n", windowID)
	if err := humanClick(page, signInBtn); err != nil {
		return fmt.Errorf("failed to click sign-in button: %w", err)
	}
	humanDelay("medium")

	// Wait for flyout to render
	time.Sleep(2 * time.Second)

	fmt.Printf("[LoginHarvester #%d] Clicking sign-in link in flyout...\n", windowID)

	// Flyout-specific selectors (different from the top-level account icon)
	flyoutSelectors := []string{
		`[data-test="accountNav-signIn"]`,
		`a[href*="/account/sign-in"]`,
		`a[href*="/login"]`,
	}
	var flyoutSignIn *rod.Element
	for _, sel := range flyoutSelectors {
		el, err := page.Timeout(5 * time.Second).Element(sel)
		if err == nil && el != nil {
			flyoutSignIn = el
			fmt.Printf("[LoginHarvester #%d]    Found flyout sign-in via: %s\n", windowID, sel)
			break
		}
	}
	// Text fallback — match "Sign in" text (not the account icon)
	if flyoutSignIn == nil {
		el, err := page.Timeout(5 * time.Second).ElementR("a, button, span", `(?i)^sign\s*in$`)
		if err == nil && el != nil {
			flyoutSignIn = el
			fmt.Printf("[LoginHarvester #%d]    Found flyout sign-in via text match\n", windowID)
		}
	}
	if flyoutSignIn != nil {
		if err := humanClick(page, flyoutSignIn); err != nil {
			fmt.Printf("[LoginHarvester #%d] Flyout sign-in click failed: %v, trying direct nav\n", windowID, err)
			page.Timeout(15 * time.Second).Navigate("https://www.target.com/login")
		}
		humanDelay("short")
	} else {
		fmt.Printf("[LoginHarvester #%d] No flyout sign-in found, navigating directly\n", windowID)
		page.Timeout(15 * time.Second).Navigate("https://www.target.com/login")
	}

	// Step 4: Wait for login form to load
	fmt.Printf("[LoginHarvester #%d] Waiting for login form...\n", windowID)
	if err := page.Timeout(15 * time.Second).WaitStable(300 * time.Millisecond); err != nil {
		fmt.Printf("[LoginHarvester #%d] Login form stability wait failed (non-critical): %v\n", windowID, err)
	}

	// Step 5: Find email input field
	emailInput, err := page.Timeout(10 * time.Second).Element("#username")
	if err != nil {
		return fmt.Errorf("could not find email input (#username): %w", err)
	}

	// Login form loaded — enable gsp blocking (auth_codes redirect is done)
	atomic.StoreInt32(&loginFormLoaded, 1)
	fmt.Printf("[LoginHarvester #%d] Login form loaded — gsp blocking enabled\n", windowID)

	// Step 6: Type random email with human-like keystrokes
	randomEmail := generateRandomEmail()
	fmt.Printf("[LoginHarvester #%d] Typing random email: %s\n", windowID, randomEmail)
	humanDelay("medium")
	humanType(page, emailInput, randomEmail)

	// Step 7: Find and click "Continue" button
	fmt.Printf("[LoginHarvester #%d] Clicking Continue button...\n", windowID)
	var continueBtn *rod.Element
	continueBtn, err = page.Timeout(5 * time.Second).Element(`button[type="submit"]`)
	if err != nil {
		continueBtn, err = page.Timeout(3 * time.Second).ElementR("button", "(?i)continue")
		if err != nil {
			return fmt.Errorf("could not find Continue button: %w", err)
		}
	}
	// Arm the interceptor — next preauthentications request will be captured & blocked
	atomic.StoreInt32(&readyToCapture, 1)

	humanDelay("short")
	if err := humanClick(page, continueBtn); err != nil {
		return fmt.Errorf("failed to click Continue button: %w", err)
	}

	// Step 8: Wait for first capture
	select {
	case <-captured:
		capturesMu.Lock()
		count := len(allCaptures)
		capturesMu.Unlock()
		fmt.Printf("[LoginHarvester #%d] First capture done (%d sets so far)\n", windowID, count)
	case <-time.After(30 * time.Second):
		return fmt.Errorf("timeout waiting for passwordless_preauthentications request")
	case <-ctx.Done():
		return ctx.Err()
	}

	// Step 9: Multi-header capture — re-submit form to get additional A/B pairs
	// Each submission generates a new preauthentications request with fresh per-request headers
	const targetCaptures = 8 // One per OTP step that needs shape headers (1, 1.5, 2, 3, 4, 5, 6, 7)
	for i := 1; i < targetCaptures; i++ {
		capturesMu.Lock()
		have := len(allCaptures)
		capturesMu.Unlock()
		if have >= targetCaptures {
			break
		}

		time.Sleep(500 * time.Millisecond)

		// Re-type a new random email and re-submit via JS
		page.MustEval(`() => {
			var input = document.querySelector('#username');
			if (input) {
				input.value = '';
				input.dispatchEvent(new Event('input', {bubbles: true}));
				input.value = 'user' + Math.floor(Math.random()*90000+10000) + '@gmail.com';
				input.dispatchEvent(new Event('input', {bubbles: true}));
			}
			var btn = document.querySelector('button[type="submit"]');
			if (btn) btn.click();
		}`)

		// Wait for next capture
		select {
		case <-captured:
			capturesMu.Lock()
			count := len(allCaptures)
			capturesMu.Unlock()
			fmt.Printf("[LoginHarvester #%d] Captured set %d/%d\n", windowID, count, targetCaptures)
		case <-time.After(5 * time.Second):
			fmt.Printf("[LoginHarvester #%d] Timeout on capture %d, moving on with %d sets\n", windowID, i+1, len(allCaptures))
			break
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	capturesMu.Lock()
	finalCaptures := make([]map[string]string, len(allCaptures))
	copy(finalCaptures, allCaptures)
	finalDeviceInfo := capturedDeviceInfo
	capturesMu.Unlock()

	if len(finalCaptures) == 0 {
		return fmt.Errorf("no Shape headers captured")
	}

	fmt.Printf("[LoginHarvester #%d] Captured %d header sets total\n", windowID, len(finalCaptures))

	// Use the first capture as the primary ShapeData (backwards compat)
	primaryShapeHeaders := finalCaptures[0]

	// Extract browser cookies via CDP for session continuity
	var browserCookies []map[string]interface{}
	cdpRes, err := proto.NetworkGetCookies{
		Urls: []string{
			"https://www.target.com",
			"https://gsp.target.com",
			"https://assets.targetimg1.com",
		},
	}.Call(page)
	if err != nil {
		fmt.Printf("[LoginHarvester #%d] Failed to extract cookies: %v\n", windowID, err)
	} else {
		for _, c := range cdpRes.Cookies {
			browserCookies = append(browserCookies, map[string]interface{}{
				"name":     c.Name,
				"value":    c.Value,
				"domain":   c.Domain,
				"path":     c.Path,
				"expires":  int64(c.Expires),
				"httpOnly": c.HTTPOnly,
				"secure":   c.Secure,
				"sameSite": string(c.SameSite),
			})
		}
		fmt.Printf("[LoginHarvester #%d] Extracted %d browser cookies\n", windowID, len(browserCookies))
	}

	// Write harvest file
	now := time.Now().UnixMilli()
	harvestID := fmt.Sprintf("login_h%d_%d", windowID, now)

	proxyUsed := "localhost"
	if proxyAddr != "" {
		parts := strings.SplitN(proxyAddr, ":", 2)
		if len(parts) > 0 {
			proxyUsed = parts[0]
		}
	}

	harvest := LoginHarvestData{
		ID:          harvestID,
		ShapeData:   primaryShapeHeaders,
		HeaderSets:  finalCaptures,
		DeviceInfo:  finalDeviceInfo,
		Fingerprint: fingerprint,
		Cookies:     browserCookies,
		Browser:     "chrome",
	}
	harvest.Metadata.CreatedAt = now
	harvest.Metadata.ExpiresAt = now + int64(lh.cookieTTLSeconds)*1000
	harvest.Metadata.Source = "login-harvester"
	harvest.Metadata.HarvesterID = windowID
	harvest.Metadata.ProxyUsed = proxyUsed
	harvest.Metadata.BrowserProfile = "chrome"

	data, err := json.MarshalIndent(harvest, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal harvest data: %w", err)
	}

	filePath := filepath.Join(lh.tempDir, harvestID+".json")
	if err := os.WriteFile(filePath, data, 0644); err != nil {
		return fmt.Errorf("failed to write harvest file: %w", err)
	}

	fmt.Printf("[LoginHarvester #%d] Saved to: %s.json (%d header sets, device_info: %v)\n",
		windowID, harvestID, len(finalCaptures), finalDeviceInfo != nil)

	// Brief cooldown before closing browser
	time.Sleep(5 * time.Second)

	return nil
}
