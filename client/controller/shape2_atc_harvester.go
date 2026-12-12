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
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	"github.com/go-rod/stealth"
	"github.com/ysmood/gson"
)

// shape2ProductURLs is the pool of product pages to rotate through for ATC harvesting.
// These should be in-stock, low-value items that reliably have an "Add to cart" button.
var shape2ProductURLs = []string{
	"https://www.target.com/p/bcw-card-soft-sleeves-2-5-8-x-3-5-8-100-per-pack/-/A-1000909349",
	"https://www.target.com/p/nfl-optics-football-hobby-prefered-box-trading-cards/-/A-95081079",
	"https://www.target.com/p/one-piece-luffy-39-s-bento-panic-the-game/-/A-94886126",
	"https://www.target.com/p/pokemon-sv10-5-unova-victini-illustration-collection-2-pack/-/A-1004842288",
}

// Shape2ATCHarvester captures Shape headers from the Target Add-to-Cart flow.
// Uses OTP-identical stealth and intercepts the cart_items POST before it completes.
type Shape2ATCHarvester struct {
	mu           sync.Mutex
	running      bool
	cancel       context.CancelFunc
	browserPaths []string
	proxyAddrs   []string
	windowCount int
	tempDir     string

	cookieTTLSeconds    int
	maxCookies          int
	targetMonitor       int
	monitorBounds       []monitorBound
	cookiePool          cookies.CookiePoolInterface
	useRealFingerprints bool
	useMinimalStealth   bool
	shinobiMode         bool
	exeDir              string
}

// NewShape2ATCHarvester creates a new Shape 2 ATC harvester instance
func NewShape2ATCHarvester(browserPaths []string, proxyAddrs []string, windowCount int, tempDir string,
	cookieTTLSeconds, maxCookies, targetMonitor int,
	monitorBounds []monitorBound, cookiePool cookies.CookiePoolInterface,
	useRealFingerprints, useMinimalStealth, shinobiMode bool, exeDir string) *Shape2ATCHarvester {
	if windowCount <= 0 {
		windowCount = 1
	}
	if cookieTTLSeconds <= 0 {
		cookieTTLSeconds = 14400
	}
	return &Shape2ATCHarvester{
		browserPaths:        browserPaths,
		proxyAddrs:          proxyAddrs,
		windowCount:      windowCount,
		tempDir:          tempDir,
		cookieTTLSeconds:    cookieTTLSeconds,
		maxCookies:          maxCookies,
		targetMonitor:       targetMonitor,
		monitorBounds:       monitorBounds,
		cookiePool:          cookiePool,
		useRealFingerprints: useRealFingerprints,
		useMinimalStealth:   useMinimalStealth,
		shinobiMode:         shinobiMode,
		exeDir:              exeDir,
	}
}

func (sh *Shape2ATCHarvester) Start() error {
	sh.mu.Lock()
	defer sh.mu.Unlock()

	if sh.running {
		return fmt.Errorf("shape2 ATC harvester already running")
	}

	if err := os.MkdirAll(sh.tempDir, 0755); err != nil {
		return fmt.Errorf("failed to create temp dir: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	sh.cancel = cancel
	sh.running = true

	for i := 0; i < sh.windowCount; i++ {
		go sh.harvestLoop(ctx, i+1)
	}

	// Start background cleanup for rod browser profiles
	go sh.cleanupLoop(ctx)

	fmt.Printf("[Shape2 ATC] Started %d harvester window(s)\n", sh.windowCount)
	return nil
}

func (sh *Shape2ATCHarvester) Stop() {
	sh.mu.Lock()
	defer sh.mu.Unlock()

	if !sh.running {
		return
	}

	sh.cancel()
	sh.running = false
	fmt.Println("[Shape2 ATC] Stopped")

	// Final cleanup — remove all stale rod profiles
	go sh.cleanupRodProfiles(0)
}

func (sh *Shape2ATCHarvester) IsRunning() bool {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return sh.running
}

// cleanupLoop periodically removes stale rod browser profiles while the harvester is running.
// Runs every 2 minutes, deleting profiles older than 2 minutes (active browsers are newer).
func (sh *Shape2ATCHarvester) cleanupLoop(ctx context.Context) {
	// Initial cleanup after brief stabilization
	time.Sleep(10 * time.Second)
	sh.cleanupRodProfiles(2 * time.Minute)

	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sh.cleanupRodProfiles(2 * time.Minute)
		}
	}
}

// cleanupRodProfiles deletes rod user-data profiles older than maxAge.
// If maxAge is 0, deletes ALL profiles regardless of age.
func (sh *Shape2ATCHarvester) cleanupRodProfiles(maxAge time.Duration) {
	rodDir := filepath.Join(os.TempDir(), "rod", "user-data")
	entries, err := os.ReadDir(rodDir)
	if err != nil {
		return // directory doesn't exist yet, nothing to clean
	}

	now := time.Now()
	cleaned := 0
	skipped := 0

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		profilePath := filepath.Join(rodDir, entry.Name())

		if maxAge > 0 {
			info, err := entry.Info()
			if err != nil {
				skipped++
				continue
			}
			if now.Sub(info.ModTime()) < maxAge {
				continue // still fresh, likely in use
			}
		}

		if err := os.RemoveAll(profilePath); err != nil {
			// Likely locked by active browser — retry once after brief delay
			time.Sleep(500 * time.Millisecond)
			if err := os.RemoveAll(profilePath); err != nil {
				skipped++
				continue
			}
		}
		cleaned++
	}

	if cleaned > 0 || skipped > 0 {
		fmt.Printf("[Shape2 ATC] Cleanup: %d profiles deleted, %d skipped (locked)\n", cleaned, skipped)
	}
}

func (sh *Shape2ATCHarvester) harvestLoop(ctx context.Context, windowID int) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		// Pool-full check
		if sh.maxCookies > 0 && sh.cookiePool != nil {
			stats, err := sh.cookiePool.GetPoolStats()
			if err == nil && stats.Total >= sh.maxCookies {
				fmt.Printf("[Shape2 ATC #%d] Pool at capacity (%d/%d), waiting 30s...\n", windowID, stats.Total, sh.maxCookies)
				select {
				case <-time.After(30 * time.Second):
					continue
				case <-ctx.Done():
					return
				}
			}
		}

		hadError := false
		func() {
			defer func() {
				if r := recover(); r != nil {
					fmt.Printf("[Shape2 ATC #%d] Recovered from panic: %v\n", windowID, r)
					hadError = true
				}
			}()
			err := sh.doHarvest(ctx, windowID)
			if err != nil {
				fmt.Printf("[Shape2 ATC #%d] Harvest failed: %v\n", windowID, err)
				hadError = true
			}
		}()

		if hadError {
			// If stop was requested, exit immediately — don't backoff
			select {
			case <-ctx.Done():
				return
			default:
			}
			fmt.Printf("[Shape2 ATC #%d] Backing off 10s before retry...\n", windowID)
			select {
			case <-time.After(10 * time.Second):
			case <-ctx.Done():
				return
			}
		}

		select {
		case <-ctx.Done():
			return
		default:
		}
		fmt.Printf("[Shape2 ATC #%d] Starting next cycle...\n", windowID)
	}
}

// doHarvest performs a single ATC harvest cycle
func (sh *Shape2ATCHarvester) doHarvest(ctx context.Context, windowID int) error {
	// Pick browser + proxy (round-robin)
	browserPath := ""
	if len(sh.browserPaths) > 0 {
		browserPath = sh.browserPaths[(windowID-1)%len(sh.browserPaths)]
	}
	var proxyAddr string
	if len(sh.proxyAddrs) > 0 {
		proxyAddr = sh.proxyAddrs[rand.Intn(len(sh.proxyAddrs))]
	}

	// Pick random product URL
	productURL := shape2ProductURLs[rand.Intn(len(shape2ProductURLs))]
	fmt.Printf("[Shape2 ATC #%d] Product: %s\n", windowID, productURL[strings.LastIndex(productURL, "/")+1:])

	// === BROWSER LAUNCH (OTP-identical) ===
	fmt.Printf("[Shape2 ATC #%d] Launching browser...\n", windowID)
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

	// Monitor positioning (shinobi overrides to off-screen)
	if sh.shinobiMode {
		l = l.Set("window-position", "-32000,-32000")
		// Explicit size required — on headless Windows Server without an attached
		// display, omitting this leaves the viewport 0×0 and CDP Input events wedge.
		l = l.Set("window-size", "1280,800")
	} else if sh.targetMonitor > 0 && sh.targetMonitor <= len(sh.monitorBounds) {
		m := sh.monitorBounds[sh.targetMonitor-1]
		l = l.Set("window-position", fmt.Sprintf("%d,%d", m.X, m.Y))
		l = l.Set("window-size", fmt.Sprintf("%d,%d", m.Width, m.Height))
	} else if len(sh.monitorBounds) > 0 {
		idx := (windowID - 1) % len(sh.monitorBounds)
		m := sh.monitorBounds[idx]
		l = l.Set("window-position", fmt.Sprintf("%d,%d", m.X, m.Y))
		l = l.Set("window-size", fmt.Sprintf("%d,%d", m.Width, m.Height))
	}

	// Proxy setup via ProxyForwarder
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
				pf, pfErr := NewProxyForwarder(proxyHost, proxyPort, proxyUser, proxyPass)
				if pfErr != nil {
					return fmt.Errorf("proxy forwarder failed: %w", pfErr)
				}
				proxyForwarder = pf
				l = l.Proxy(pf.Addr())
			} else {
				l = l.Proxy(fmt.Sprintf("%s:%s", proxyHost, proxyPort))
			}
			fmt.Printf("[Shape2 ATC #%d] Proxy: %s:%s (auth: %v)\n", windowID, proxyHost, proxyPort, proxyUser != "")
		}
	}

	controlURL, err := l.Launch()
	if err != nil {
		return fmt.Errorf("launch failed: %w", err)
	}

	// Shinobi: hide browser windows immediately after launch
	var shinobiCancel context.CancelFunc
	if sh.shinobiMode && l.PID() > 0 {
		hideWindowsByPID(l.PID())
		var shinobiCtx context.Context
		shinobiCtx, shinobiCancel = context.WithCancel(ctx)
		go startShinobiWatcher(shinobiCtx, l.PID())
	}

	browser := rod.New().ControlURL(controlURL)
	if err := browser.Connect(); err != nil {
		if shinobiCancel != nil {
			shinobiCancel()
		}
		return fmt.Errorf("connect failed: %w", err)
	}
	defer func() {
		if shinobiCancel != nil {
			shinobiCancel()
		}
		fmt.Printf("[Shape2 ATC #%d] Closing browser...\n", windowID)
		done := make(chan struct{})
		go func() { browser.Close(); close(done) }()
		select {
		case <-done:
			fmt.Printf("[Shape2 ATC #%d] Browser closed cleanly\n", windowID)
		case <-time.After(10 * time.Second):
			fmt.Printf("[Shape2 ATC #%d] Browser close timed out, force killing\n", windowID)
		}
		if proxyForwarder != nil {
			proxyForwarder.Close()
		}
	}()

	// Check context cancellation early — if harvester was stopped during launch, exit now
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	page := stealth.MustPage(browser)
	defer page.Close()
	cleanupBrowserTabs(browser, page)

	// === STEALTH INJECTION (identical to OTP/login harvester) ===
	if sh.useMinimalStealth {
		fmt.Printf("[Shape2 ATC #%d] Minimal stealth mode\n", windowID)
	} else {
		var stealthScript string
		var selectedFP *RealFingerprint
		if sh.useRealFingerprints {
			if err := ensureFingerprintsLoaded(sh.exeDir); err == nil {
				selectedFP = getRandomRealFingerprint(windowID)
				if selectedFP != nil {
					stealthScript = buildRealFingerprintStealthScript(selectedFP)
					fmt.Printf("[Shape2 ATC #%d] Real fingerprint (UA: %.60s)\n", windowID, selectedFP.Navigator.UserAgent)
				}
			}
		}
		if stealthScript == "" {
			actualUA := page.MustEval(`() => navigator.userAgent`).String()
			var screenW, screenH, cores, mem int
			stealthScript, screenW, screenH, cores, mem = buildDefaultStealthScript(windowID, actualUA)
			fmt.Printf("[Shape2 ATC #%d] Default fingerprint (screen: %dx%d, cores: %d, mem: %d)\n",
				windowID, screenW, screenH, cores, mem)
		}
		page.MustEvalOnNewDocument(stealthScript)

		// Override HTTP Client Hints at CDP level so sec-ch-ua-* headers match the spoofed UA.
		// Without this, Chrome sends real OS/version in HTTP headers while JS API is overridden.
		if selectedFP != nil {
			chromeVer := extractChromeVersion(selectedFP.Navigator.UserAgent)
			chromeFullVer := extractChromeFullVersion(selectedFP.Navigator.UserAgent)
			uadPlatform := "Windows"
			uadArch := "x86"
			uadPlatVer := "15.0.0"
			if selectedFP.Navigator.Platform == "MacIntel" {
				uadPlatform = "macOS"
				uadArch = "arm"
				uadPlatVer = "14.5.0"
			} else if strings.Contains(selectedFP.Navigator.Platform, "Linux") {
				uadPlatform = "Linux"
				uadPlatVer = "6.1.0"
			}

			proto.EmulationSetUserAgentOverride{
				UserAgent:      selectedFP.Navigator.UserAgent,
				AcceptLanguage: "en-US,en;q=0.9",
				Platform:       selectedFP.Navigator.Platform,
				UserAgentMetadata: &proto.EmulationUserAgentMetadata{
					Brands: []*proto.EmulationUserAgentBrandVersion{
						{Brand: "Chromium", Version: chromeVer},
						{Brand: "Not/A)Brand", Version: "8"},
						{Brand: "Google Chrome", Version: chromeVer},
					},
					FullVersionList: []*proto.EmulationUserAgentBrandVersion{
						{Brand: "Chromium", Version: chromeFullVer},
						{Brand: "Not/A)Brand", Version: "8.0.0.0"},
						{Brand: "Google Chrome", Version: chromeFullVer},
					},
					Platform:        uadPlatform,
					PlatformVersion: uadPlatVer,
					Architecture:    uadArch,
					Model:           "",
					Mobile:          false,
					Bitness:         "64",
				},
			}.Call(page)
		}
	}

	proto.NetworkSetExtraHTTPHeaders{
		Headers: proto.NetworkHeaders{
			"Accept-Language": gson.New("en-US,en;q=0.9"),
		},
	}.Call(page)

	// === REQUEST INTERCEPTION ===
	// Block ALL shape-header-bearing endpoints from the start to prevent drainage.
	// Only capture from the ATC POST (cart_items).
	fmt.Printf("[Shape2 ATC #%d] Setting up request interceptor...\n", windowID)

	fingerprint := map[string]interface{}{
		"headers": map[string]interface{}{},
	}
	var capturedDeviceInfo map[string]interface{}
	var allCaptures []map[string]string
	var capturesMu sync.Mutex
	captured := make(chan bool, 10)
	var readyToCapture int32 // 0 = not armed, 1 = armed for ATC capture

	router := page.HijackRequests()

	// BLOCK gsp.target.com — always block, no phases needed for ATC flow
	// Shape JS still loads and generates headers, but we prevent them from being sent to gsp
	router.MustAdd("*gsp.target.com*", func(hijack *rod.Hijack) {
		reqURL := hijack.Request.URL().String()
		var shapeFound []string
		for key := range hijack.Request.Headers() {
			if strings.HasPrefix(strings.ToLower(key), "x-gyjwza5z-") {
				shapeFound = append(shapeFound, strings.ToLower(key))
			}
		}
		if len(shapeFound) > 0 {
			ep := reqURL[strings.LastIndex(reqURL, "/")+1:]
			fmt.Printf("[Shape2 ATC #%d] BLOCK gsp (shape detected): %s  headers=%v\n", windowID, ep, shapeFound)
		}
		hijack.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
	})

	// CAPTURE from carts.target.com when armed
	router.MustAdd("*carts.target.com*", func(hijack *rod.Hijack) {
		reqURL := hijack.Request.URL().String()

		// CORS preflight: must forward OPTIONS so browser sends the actual POST
		if hijack.Request.Method() == "OPTIONS" {
			hijack.ContinueRequest(&proto.FetchContinueRequest{})
			return
		}

		// Not armed yet — block to prevent accidental header drainage
		if atomic.LoadInt32(&readyToCapture) == 0 {
			fmt.Printf("[Shape2 ATC #%d] BLOCK carts (not armed): %s\n", windowID, reqURL[strings.LastIndex(reqURL, "/")+1:])
			hijack.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
			return
		}

		// Armed — harvest headers from the ATC POST
		fmt.Printf("[Shape2 ATC #%d] *** CAPTURED ATC request! ***\n", windowID)

		rawHeaders := hijack.Request.Headers()

		// Log all headers
		fmt.Printf("[Shape2 ATC #%d] === ATC HEADERS ===\n", windowID)
		for k, v := range rawHeaders {
			fmt.Printf("[Shape2 ATC #%d]   %s: %.80s\n", windowID, k, v.String())
		}

		headerSet := make(map[string]string)
		for key, jsonVal := range rawHeaders {
			keyLower := strings.ToLower(key)
			val := jsonVal.String()

			if strings.HasPrefix(keyLower, "x-gyjwza5z-") ||
				keyLower == "x-application-mouse-tool-key" ||
				matchesDynamicShapePattern(keyLower) {
				headerSet[keyLower] = val
				fmt.Printf("[Shape2 ATC #%d]    SHAPE: %s = %.60s\n", windowID, keyLower, val)
			}

			// Capture fingerprint headers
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

		// Capture device_info from request body
		capturesMu.Lock()
		if capturedDeviceInfo == nil {
			bodyStr := hijack.Request.Body()
			if bodyStr != "" {
				var bodyParsed map[string]interface{}
				if err := json.Unmarshal([]byte(bodyStr), &bodyParsed); err == nil {
					if di, ok := bodyParsed["device_info"].(map[string]interface{}); ok {
						capturedDeviceInfo = di
						fmt.Printf("[Shape2 ATC #%d] Captured device_info from ATC body\n", windowID)
					}
				}
			}
		}

		if len(headerSet) > 0 {
			allCaptures = append(allCaptures, headerSet)
			fmt.Printf("[Shape2 ATC #%d] Captured header set (%d shape headers)\n", windowID, len(headerSet))
		}
		capturesMu.Unlock()

		select {
		case captured <- true:
		default:
		}

		// BLOCK the ATC request — headers stay unspent
		fmt.Printf("[Shape2 ATC #%d] BLOCKING ATC request (headers preserved)\n", windowID)
		hijack.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
	})

	// BLOCK api.target.com — analytics carry shape headers
	router.MustAdd("*api.target.com*", func(hijack *rod.Hijack) {
		hijack.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
	})

	// BLOCK FullStory
	router.MustAdd("*fullstory*", func(hijack *rod.Hijack) {
		hijack.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
	})

	// ALLOW everything else (www.target.com, assets CDN, Shape JS)
	router.MustAdd("*", func(hijack *rod.Hijack) {
		var shapeFound []string
		for key := range hijack.Request.Headers() {
			if strings.HasPrefix(strings.ToLower(key), "x-gyjwza5z-") {
				shapeFound = append(shapeFound, strings.ToLower(key))
			}
		}
		if len(shapeFound) > 0 {
			reqURL := hijack.Request.URL().String()
			fmt.Printf("[Shape2 ATC #%d] PASS-THROUGH with SHAPE: %s  headers=%v\n", windowID, reqURL, shapeFound)
		}
		hijack.ContinueRequest(&proto.FetchContinueRequest{})
	})

	go router.Run()
	defer router.Stop()

	// === PROXY IP CHECK ===
	if proxyAddr != "" {
		fmt.Printf("[Shape2 ATC #%d] Checking proxy IP...\n", windowID)
		if navErr := page.Timeout(10 * time.Second).Navigate("https://api.ipify.org"); navErr == nil {
			page.Timeout(5 * time.Second).WaitStable(300 * time.Millisecond)
			if bodyEl, elErr := page.Timeout(5 * time.Second).Element("body"); elErr == nil {
				if ipText, txtErr := bodyEl.Text(); txtErr == nil {
					fmt.Printf("[Shape2 ATC #%d] Proxy IP: %s\n", windowID, strings.TrimSpace(ipText))
				}
			}
			time.Sleep(2 * time.Second)
		}
	}

	// === STEP 1: Navigate directly to product page ===
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	fmt.Printf("[Shape2 ATC #%d] Navigating to product page...\n", windowID)
	if err := page.Timeout(30 * time.Second).Navigate(productURL); err != nil {
		return fmt.Errorf("product page nav failed: %w", err)
	}
	if err := page.Timeout(15 * time.Second).WaitStable(300 * time.Millisecond); err != nil {
		fmt.Printf("[Shape2 ATC #%d] Product page stability wait (non-critical): %v\n", windowID, err)
	}
	time.Sleep(2 * time.Second)

	// Capture Client Hints via JS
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
		}
	}

	// === STEP 2: Human browsing ON the product page ===
	fmt.Printf("[Shape2 ATC #%d] Browsing product page...\n", windowID)
	warmupMouseMovement(page)

	// Scroll down to see product details
	page.Mouse.Scroll(0, 200+rand.Float64()*300, 5)
	humanDelay("long")

	// Scroll back up
	page.Mouse.Scroll(0, -(150+rand.Float64()*200), 4)
	humanDelay("medium")

	idleMouseDrift(page)

	// Maybe hover over image
	if imgEl, err := page.Timeout(3 * time.Second).Element(`[data-test="product-detail-image"]`); err == nil {
		humanClick(page, imgEl)
		humanDelay("short")
	}

	// === STEP 3: Search bar interaction (human behavior on product page) ===
	fmt.Printf("[Shape2 ATC #%d] Simulating search bar interaction...\n", windowID)
	searchTerms := []string{"pokemon cards", "trading cards", "collectibles", "board games", "card sleeves"}
	searchTerm := searchTerms[rand.Intn(len(searchTerms))]
	searchInput, searchErr := page.Timeout(5 * time.Second).Element(`#search`)
	if searchErr == nil {
		humanClick(page, searchInput)
		humanDelay("short")
		end := 3 + rand.Intn(max(1, len(searchTerm)-3))
		partial := searchTerm[:min(end, len(searchTerm))]
		humanType(page, searchInput, partial)
		humanDelay("long")
		page.Keyboard.Press(input.Escape)
		humanDelay("short")
		fmt.Printf("[Shape2 ATC #%d] Typed '%s' in search, then escaped\n", windowID, partial)
	}

	// Final scroll back to ATC area
	page.Mouse.Scroll(0, -(50+rand.Float64()*100), 3)
	idleMouseDrift(page)
	humanDelay("medium")

	// === STEP 4: ARM interceptor and click Add to Cart ===
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	fmt.Printf("[Shape2 ATC #%d] Arming ATC interceptor...\n", windowID)
	atomic.StoreInt32(&readyToCapture, 1)

	// Find Add to Cart button
	atcSelectors := []string{
		`[data-test="shipItButton"]`,
		`[data-test="addToCartButton"]`,
		`button[aria-label*="Add to cart"]`,
	}
	var atcBtn *rod.Element
	for _, sel := range atcSelectors {
		el, err := page.Timeout(3 * time.Second).Element(sel)
		if err == nil && el != nil {
			atcBtn = el
			fmt.Printf("[Shape2 ATC #%d] Found ATC button: %s\n", windowID, sel)
			break
		}
	}
	// Fallback: text match
	if atcBtn == nil {
		el, err := page.Timeout(5 * time.Second).ElementR("button", "(?i)add to cart")
		if err == nil && el != nil {
			atcBtn = el
			fmt.Printf("[Shape2 ATC #%d] Found ATC button via text match\n", windowID)
		}
	}
	if atcBtn == nil {
		return fmt.Errorf("could not find Add to Cart button on product page")
	}

	fmt.Printf("[Shape2 ATC #%d] Clicking Add to Cart...\n", windowID)
	if err := humanClick(page, atcBtn); err != nil {
		return fmt.Errorf("failed to click ATC button: %w", err)
	}

	// === STEP 5: Wait for capture ===
	fmt.Printf("[Shape2 ATC #%d] Waiting for ATC request capture...\n", windowID)
	select {
	case <-captured:
		capturesMu.Lock()
		count := len(allCaptures)
		capturesMu.Unlock()
		fmt.Printf("[Shape2 ATC #%d] Capture complete (%d header sets)\n", windowID, count)
	case <-time.After(30 * time.Second):
		return fmt.Errorf("timeout waiting for ATC request")
	case <-ctx.Done():
		return ctx.Err()
	}

	// === STEP 6: Extract cookies and write harvest file ===
	capturesMu.Lock()
	finalCaptures := make([]map[string]string, len(allCaptures))
	copy(finalCaptures, allCaptures)
	finalDeviceInfo := capturedDeviceInfo
	capturesMu.Unlock()

	if len(finalCaptures) == 0 {
		return fmt.Errorf("no Shape headers captured from ATC request")
	}

	primaryShapeHeaders := finalCaptures[0]

	// Extract browser cookies
	var browserCookies []map[string]interface{}
	cdpRes, err := proto.NetworkGetCookies{
		Urls: []string{
			"https://www.target.com",
			"https://gsp.target.com",
			"https://carts.target.com",
			"https://assets.targetimg1.com",
		},
	}.Call(page)
	if err != nil {
		fmt.Printf("[Shape2 ATC #%d] Failed to extract cookies: %v\n", windowID, err)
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
		fmt.Printf("[Shape2 ATC #%d] Extracted %d browser cookies\n", windowID, len(browserCookies))
	}

	// Write harvest file (same format as LoginHarvestData for file watcher compatibility)
	now := time.Now().UnixMilli()
	harvestID := fmt.Sprintf("shape2_h%d_%d", windowID, now)

	// Build proxy data struct (full host:port:user:pass for cookie pool binding)
	proxyUsed := "localhost"
	var proxyDataMap map[string]string
	if proxyAddr != "" {
		proxyParts := strings.SplitN(proxyAddr, ":", 4)
		if len(proxyParts) >= 2 {
			proxyUsed = proxyParts[0]
			proxyDataMap = map[string]string{
				"host": proxyParts[0],
				"port": proxyParts[1],
			}
			if len(proxyParts) == 4 {
				proxyDataMap["username"] = proxyParts[2]
				proxyDataMap["password"] = proxyParts[3]
			}
		}
	}

	harvest := LoginHarvestData{
		ID:          harvestID,
		ShapeData:   primaryShapeHeaders,
		HeaderSets:  finalCaptures,
		DeviceInfo:  finalDeviceInfo,
		Fingerprint: fingerprint,
		Proxy:       proxyDataMap, // Full proxy struct for cookie pool binding
		Cookies:     browserCookies,
		Browser:     "chrome",
	}
	harvest.Metadata.CreatedAt = now
	harvest.Metadata.ExpiresAt = now + int64(sh.cookieTTLSeconds)*1000
	harvest.Metadata.Source = "shape2-atc"
	harvest.Metadata.HarvesterID = windowID
	harvest.Metadata.ProxyUsed = proxyUsed
	harvest.Metadata.BrowserProfile = "chrome"

	data, err := json.MarshalIndent(harvest, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal harvest data: %w", err)
	}

	filePath := filepath.Join(sh.tempDir, harvestID+".json")
	if err := os.WriteFile(filePath, data, 0644); err != nil {
		return fmt.Errorf("failed to write harvest file: %w", err)
	}

	fmt.Printf("[Shape2 ATC #%d] ✓ Saved: %s.json (%d shape headers, %d cookies, device_info: %v)\n",
		windowID, harvestID, len(primaryShapeHeaders), len(browserCookies), finalDeviceInfo != nil)

	time.Sleep(5 * time.Second)
	return nil
}
