package controller

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	"github.com/go-rod/stealth"
	"github.com/ysmood/gson"
)

// browserScanResult holds the scraped results from browserscan.net.
type browserScanResult struct {
	Score      int
	ScoreText  string
	Deductions []string
	Details    map[string]string
	RawError   string
}

// stealthTestResult holds the outcome of a single stealth check.
type stealthTestResult struct {
	Page     string
	Check    string
	Expected string
	Actual   string
	Pass     bool
}

// RunStealthTestSuite launches a browser with the same stealth patches used in OTP/login flows,
// then programmatically runs checks against each leak surface and reports pass/fail.
// Returns the number of failures and any launch error.
func RunStealthTestSuite(browserPath, proxyAddr string, useRealFingerprints, useMinimalStealth bool, exeDir string, runBrowserScan bool) (failCount int, err error) {
	fmt.Println("=== Eclipse Stealth Test Suite ===")
	fmt.Println()

	l := launcher.New().
		Leakless(false).
		Headless(false).
		Set("disable-blink-features", "AutomationControlled").
		Set("disable-dev-shm-usage").
		Set("no-sandbox").
		Set("disable-setuid-sandbox").
		Delete("enable-automation").
		Delete("no-startup-window").
		Set("disable-infobars").
		Set("disable-background-timer-throttling").
		Set("disable-backgrounding-occluded-windows").
		Set("disable-renderer-backgrounding").
		Set("lang", "en-US").
		Set("dns-prefetch-disable")

	if browserPath != "" {
		l = l.Bin(browserPath)
	}

	var proxyForwarder *ProxyForwarder
	if proxyAddr != "" {
		parts := strings.SplitN(proxyAddr, ":", 4)
		if len(parts) >= 2 {
			proxyHost := parts[0]
			proxyPort := parts[1]
			var proxyUser, proxyPass string
			if len(parts) == 4 {
				proxyUser = parts[2]
				proxyPass = parts[3]
			}
			if proxyUser != "" {
				pf, pfErr := NewProxyForwarder(proxyHost, proxyPort, proxyUser, proxyPass)
				if pfErr != nil {
					return 0, fmt.Errorf("failed to start proxy forwarder: %w", pfErr)
				}
				proxyForwarder = pf
				l = l.Proxy(pf.Addr())
			} else {
				l = l.Proxy(fmt.Sprintf("%s:%s", proxyHost, proxyPort))
			}
			fmt.Printf("[StealthTest] Configured proxy: %s:%s (auth: %v)\n", proxyHost, proxyPort, proxyUser != "")
		}
	}

	controlURL, launchErr := l.Launch()
	if launchErr != nil {
		if proxyForwarder != nil {
			proxyForwarder.Close()
		}
		return 0, fmt.Errorf("failed to launch browser: %w", launchErr)
	}

	browser := rod.New().ControlURL(controlURL)
	if connErr := browser.Connect(); connErr != nil {
		browser.Close()
		if proxyForwarder != nil {
			proxyForwarder.Close()
		}
		return 0, fmt.Errorf("failed to connect to browser: %w", connErr)
	}
	defer func() {
		browser.Close()
		if proxyForwarder != nil {
			proxyForwarder.Close()
		}
	}()

	// Create stealth page and clean up extra tabs
	page := stealth.MustPage(browser)
	cleanupBrowserTabs(browser, page)

	// Build stealth script (same logic as otp_browser.go / login_harvester.go)
	if useMinimalStealth {
		fmt.Println("[StealthTest] Minimal stealth mode — skipping custom fingerprint overrides")
	} else {
		var stealthScript string
		var fpScreenW, fpScreenH int
		if useRealFingerprints {
			if fpErr := ensureFingerprintsLoaded(exeDir); fpErr != nil {
				fmt.Printf("[StealthTest] Failed to load real fingerprints: %v, falling back to default\n", fpErr)
			}
			fp := getRandomRealFingerprint(rand.Intn(100000))
			if fp != nil {
				stealthScript = buildRealFingerprintStealthScript(fp)
				fpScreenW = fp.Screen.Width
				fpScreenH = fp.Screen.Height
				fmt.Printf("[StealthTest] Using real fingerprint (UA: %.60s, GPU: %.40s)\n",
					fp.Navigator.UserAgent, fp.GPU.Renderer)
			}
		}
		if stealthScript == "" {
			actualUA := page.MustEval(`() => navigator.userAgent`).String()
			var screenW, screenH, cores, mem int
			stealthScript, screenW, screenH, cores, mem = buildDefaultStealthScript(rand.Intn(100000), actualUA)
			fpScreenW = screenW
			fpScreenH = screenH
			fmt.Printf("[StealthTest] Using default fingerprint (screen: %dx%d, cores: %d, mem: %d)\n",
				screenW, screenH, cores, mem)
		}

		page.MustEvalOnNewDocument(stealthScript)
		fmt.Println("[StealthTest] Injected stealth JS via EvalOnNewDocument")

		// Resize browser window to match fingerprint dimensions
		if fpScreenW > 0 && fpScreenH > 0 {
			winRes, _ := proto.BrowserGetWindowForTarget{TargetID: page.TargetID}.Call(browser)
			if winRes != nil {
				proto.BrowserSetWindowBounds{
					WindowID: winRes.WindowID,
					Bounds:   &proto.BrowserBounds{Width: &fpScreenW, Height: &fpScreenH},
				}.Call(browser)
				fmt.Printf("[StealthTest] Resized browser window to %dx%d\n", fpScreenW, fpScreenH)
			}
		}
	}

	// Set Accept-Language header at CDP level to match navigator.languages
	proto.NetworkSetExtraHTTPHeaders{
		Headers: proto.NetworkHeaders{
			"Accept-Language": gson.New("en-US,en;q=0.9"),
		},
	}.Call(page)

	fmt.Println()

	// Run all test categories
	var allResults []stealthTestResult

	jsResults := testJavaScriptPage(page)
	allResults = append(allResults, jsResults...)

	rtcResults := testWebRTCPage(page)
	allResults = append(allResults, rtcResults...)

	canvasResults := testCanvasPage(page)
	allResults = append(allResults, canvasResults...)

	webglResults := testWebGLPage(page)
	allResults = append(allResults, webglResults...)

	featResults := testFeaturesPage(page)
	allResults = append(allResults, featResults...)

	// Print report
	fmt.Println()
	passed := 0
	failed := 0
	currentPage := ""
	for _, r := range allResults {
		if r.Page != currentPage {
			currentPage = r.Page
			count := 0
			for _, rr := range allResults {
				if rr.Page == currentPage {
					count++
				}
			}
			fmt.Printf("[%s] %d checks\n", currentPage, count)
		}
		if r.Pass {
			fmt.Printf("  [PASS] %s = %s\n", r.Check, r.Actual)
			passed++
		} else {
			fmt.Printf("  [FAIL] %s = %s (expected: %s)\n", r.Check, r.Actual, r.Expected)
			failed++
		}
	}

	fmt.Println()
	fmt.Printf("=== RESULTS: %d/%d passed, %d failed ===\n", passed, passed+failed, failed)

	if runBrowserScan {
		fmt.Println()
		fmt.Println("=== BrowserScan.net Live Test ===")
		bsResult := testBrowserScanLive(page)
		printBrowserScanResults(bsResult)
		fmt.Println()
		fmt.Println("[BrowserScan] Browser is open at browserscan.net — inspect manually.")
		fmt.Println("[BrowserScan] Press Enter to close browser and exit...")
		bufio.NewReader(os.Stdin).ReadBytes('\n')
	}

	return failed, nil
}

// testJavaScriptPage checks navigator properties on a blank page (no external navigation needed).
func testJavaScriptPage(page *rod.Page) []stealthTestResult {
	fmt.Println("[StealthTest] Running JavaScript checks...")

	// Navigate to about:blank to test our injected JS
	page.Timeout(5 * time.Second).Navigate("about:blank")
	time.Sleep(500 * time.Millisecond)

	var results []stealthTestResult

	checks := []struct {
		name     string
		js       string
		passFn   func(string) bool
		expected string
	}{
		{
			"navigator.webdriver",
			`() => String(navigator.webdriver)`,
			func(v string) bool { return v == "undefined" },
			"undefined",
		},
		{
			"'webdriver' in navigator",
			`() => String('webdriver' in navigator)`,
			func(v string) bool { return v == "false" },
			"false",
		},
		{
			"navigator.platform",
			`() => navigator.platform`,
			func(v string) bool { return v == "Win32" || v == "MacIntel" || v == "Linux x86_64" },
			"Win32|MacIntel|Linux x86_64",
		},
		{
			"navigator.vendor",
			`() => navigator.vendor`,
			func(v string) bool { return v == "Google Inc." },
			"Google Inc.",
		},
		{
			"navigator.plugins.length",
			`() => String(navigator.plugins.length)`,
			func(v string) bool { return v == "5" },
			"5",
		},
		{
			"navigator.languages",
			`() => JSON.stringify(navigator.languages)`,
			func(v string) bool { return v == `["en-US","en"]` },
			`["en-US","en"]`,
		},
		{
			"navigator.hardwareConcurrency",
			`() => String(navigator.hardwareConcurrency)`,
			func(v string) bool {
				n, err := strconv.Atoi(v)
				return err == nil && (n == 4 || n == 8 || n == 12 || n == 16)
			},
			"4|8|12|16",
		},
		{
			"navigator.deviceMemory",
			`() => String(navigator.deviceMemory)`,
			func(v string) bool {
				n, err := strconv.Atoi(v)
				return err == nil && (n == 4 || n == 8 || n == 16)
			},
			"4|8|16",
		},
		{
			"window.chrome exists",
			`() => typeof window.chrome`,
			func(v string) bool { return v == "object" },
			"object",
		},
		{
			"chrome.runtime exists",
			`() => typeof window.chrome.runtime`,
			func(v string) bool { return v == "object" },
			"object",
		},
		{
			"Notification.permission",
			`() => { try { return Notification.permission; } catch(e) { return 'default'; } }`,
			func(v string) bool { return v == "default" || v == "prompt" },
			"default|prompt",
		},
		{
			"UA version matches userAgentData brands",
			`() => {
				var ua = navigator.userAgent;
				var m = ua.match(/Chrome\/(\d+)/);
				if (!m) return "no Chrome version in UA";
				var uaVer = m[1];
				if (!navigator.userAgentData || !navigator.userAgentData.brands) return "no userAgentData";
				var brands = navigator.userAgentData.brands;
				for (var i = 0; i < brands.length; i++) {
					if (brands[i].brand === "Google Chrome" || brands[i].brand === "Chromium") {
						if (String(brands[i].version) === uaVer) return "match:" + uaVer;
						return "MISMATCH: UA=" + uaVer + " brands=" + brands[i].version;
					}
				}
				return "no Chrome brand found";
			}`,
			func(v string) bool { return strings.HasPrefix(v, "match:") },
			"match:<version>",
		},
	}

	for _, c := range checks {
		actual := safeEval(page, c.js)
		pass := c.passFn(actual)
		results = append(results, stealthTestResult{
			Page: "JavaScript", Check: c.name, Expected: c.expected, Actual: actual, Pass: pass,
		})
	}

	return results
}

// testWebRTCPage checks that RTCPeerConnection is disabled.
func testWebRTCPage(page *rod.Page) []stealthTestResult {
	fmt.Println("[StealthTest] Running WebRTC checks...")

	var results []stealthTestResult

	// Check RTCPeerConnection type
	actual := safeEval(page, `() => typeof window.RTCPeerConnection`)
	results = append(results, stealthTestResult{
		Page: "WebRTC", Check: "RTCPeerConnection disabled",
		Expected: "undefined", Actual: actual,
		Pass: actual == "undefined",
	})

	// Check that constructing throws
	actual2 := safeEval(page, `() => {
		try {
			new RTCPeerConnection();
			return "constructed";
		} catch(e) {
			return "throws: " + e.constructor.name;
		}
	}`)
	results = append(results, stealthTestResult{
		Page: "WebRTC", Check: "No IP leak (constructor throws)",
		Expected: "throws: TypeError", Actual: actual2,
		Pass: strings.HasPrefix(actual2, "throws:"),
	})

	return results
}

// testCanvasPage checks canvas fingerprinting noise is active.
func testCanvasPage(page *rod.Page) []stealthTestResult {
	fmt.Println("[StealthTest] Running Canvas checks...")

	var results []stealthTestResult

	// Check canvas renders (toDataURL returns non-trivial data)
	actual := safeEval(page, `() => {
		var c = document.createElement('canvas');
		c.width = 200; c.height = 50;
		var ctx = c.getContext('2d');
		ctx.fillStyle = '#f60';
		ctx.fillRect(0, 0, 200, 50);
		ctx.fillStyle = '#069';
		ctx.font = '14px Arial';
		ctx.fillText('fingerprint test', 2, 15);
		return String(c.toDataURL().length);
	}`)
	n, _ := strconv.Atoi(actual)
	results = append(results, stealthTestResult{
		Page: "Canvas", Check: "Canvas renders (toDataURL length)",
		Expected: "> 100", Actual: actual,
		Pass: n > 100,
	})

	// Check noise is active: call toDataURL twice on the same canvas, expect stable (deterministic) output
	actual2 := safeEval(page, `() => {
		var c = document.createElement('canvas');
		c.width = 200; c.height = 50;
		var ctx = c.getContext('2d');
		ctx.fillStyle = '#f60';
		ctx.fillRect(0, 0, 200, 50);
		ctx.fillStyle = '#069';
		ctx.font = '14px Arial';
		ctx.fillText('noise check', 2, 15);
		var a = c.toDataURL();
		var b = c.toDataURL();
		if (a !== b) return "UNSTABLE";
		if (a.length < 100) return "too short";
		return "stable";
	}`)
	results = append(results, stealthTestResult{
		Page: "Canvas", Check: "Noise deterministic (same canvas = same output)",
		Expected: "stable", Actual: actual2,
		Pass: actual2 == "stable",
	})

	return results
}

// testWebGLPage checks WebGL vendor/renderer overrides.
func testWebGLPage(page *rod.Page) []stealthTestResult {
	fmt.Println("[StealthTest] Running WebGL checks...")

	var results []stealthTestResult

	// UNMASKED_VENDOR
	actual := safeEval(page, `() => {
		var c = document.createElement('canvas');
		var gl = c.getContext('webgl');
		if (!gl) return 'no webgl';
		var ext = gl.getExtension('WEBGL_debug_renderer_info');
		if (!ext) return 'no ext';
		return gl.getParameter(ext.UNMASKED_VENDOR_WEBGL);
	}`)
	results = append(results, stealthTestResult{
		Page: "WebGL", Check: "UNMASKED_VENDOR",
		Expected: "Google Inc. (Intel)", Actual: actual,
		Pass: actual == "Google Inc. (Intel)",
	})

	// UNMASKED_RENDERER
	actual2 := safeEval(page, `() => {
		var c = document.createElement('canvas');
		var gl = c.getContext('webgl');
		if (!gl) return 'no webgl';
		var ext = gl.getExtension('WEBGL_debug_renderer_info');
		if (!ext) return 'no ext';
		return gl.getParameter(ext.UNMASKED_RENDERER_WEBGL);
	}`)
	expectedRenderer := "ANGLE (Intel, Intel(R) UHD Graphics 630 (CFL GT2), OpenGL 4.5)"
	results = append(results, stealthTestResult{
		Page: "WebGL", Check: "UNMASKED_RENDERER",
		Expected: expectedRenderer, Actual: actual2,
		Pass: actual2 == expectedRenderer,
	})

	return results
}

// testFeaturesPage checks for automation detection flags.
func testFeaturesPage(page *rod.Page) []stealthTestResult {
	fmt.Println("[StealthTest] Running automation-flag checks...")

	var results []stealthTestResult

	actual := safeEval(page, `() => {
		var leaks = [];
		if (navigator.webdriver === true) leaks.push('navigator.webdriver=true');
		if (window.__rod_test) leaks.push('__rod_test');
		// Check for cdc_ prefixed properties (ChromeDriver)
		for (var key in document) {
			if (key.indexOf('cdc_') === 0) { leaks.push(key); break; }
		}
		for (var key in window) {
			if (key.indexOf('cdc_') === 0) { leaks.push(key); break; }
		}
		if (window.domAutomation || window.domAutomationController) leaks.push('domAutomation');
		return leaks.length === 0 ? 'clean' : leaks.join(', ');
	}`)
	results = append(results, stealthTestResult{
		Page: "Features", Check: "No automation flags",
		Expected: "clean", Actual: actual,
		Pass: actual == "clean",
	})

	return results
}

// safeEval runs a JS expression and returns its string result, or an error marker.
func safeEval(page *rod.Page, js string) string {
	res, err := page.Timeout(5 * time.Second).Eval(js)
	if err != nil {
		return fmt.Sprintf("ERROR: %v", err)
	}
	return res.Value.Str()
}

// LaunchStealthTestBrowser is kept for backwards compatibility.
// It delegates to RunStealthTestSuite and ignores the fail count.
func LaunchStealthTestBrowser(browserPath, proxyAddr string, useRealFingerprints, useMinimalStealth bool, exeDir string) error {
	_, err := RunStealthTestSuite(browserPath, proxyAddr, useRealFingerprints, useMinimalStealth, exeDir, false)
	return err
}

// testBrowserScanLive navigates to browserscan.net and scrapes the fingerprint score.
func testBrowserScanLive(page *rod.Page) browserScanResult {
	fmt.Println("[BrowserScan] Navigating to browserscan.net...")
	err := page.Timeout(30 * time.Second).Navigate("https://www.browserscan.net/")
	if err != nil {
		return browserScanResult{RawError: fmt.Sprintf("navigation failed: %v", err)}
	}

	// Wait for page to stabilize
	page.Timeout(15 * time.Second).WaitStable(500 * time.Millisecond)

	// Poll for score text to appear (up to 60s)
	fmt.Println("[BrowserScan] Waiting for fingerprint analysis to complete...")
	scoreRe := regexp.MustCompile(`(?i)authenticity.*\d+\s*%`)
	found := false
	for attempt := 0; attempt < 30; attempt++ {
		bodyText := safeEval(page, `() => document.body ? document.body.innerText : ''`)
		if scoreRe.MatchString(bodyText) {
			found = true
			break
		}
		time.Sleep(2 * time.Second)
	}
	if !found {
		return browserScanResult{RawError: "timed out waiting for score (60s) — page may still be loading"}
	}

	// Give categories a moment to populate
	time.Sleep(3 * time.Second)

	// Scrape all results via innerText parsing
	jsCode := `() => {
		var text = document.body ? document.body.innerText : '';
		var result = { score: '', deductions: [], details: {} };

		// Score
		var sm = text.match(/fingerprint authenticity[:\s]*(\d+)\s*%/i);
		if (sm) result.score = sm[1];

		// Deductions: find lines matching -N%, grab preceding non-empty line as label
		var lines = text.split('\n');
		for (var i = 0; i < lines.length; i++) {
			var line = lines[i].trim();
			if (line.match(/^-(\d+)\s*%$/)) {
				var label = '';
				for (var k = i - 1; k >= 0; k--) {
					var prev = lines[k].trim();
					if (prev.length > 0 && prev.length < 100) { label = prev; break; }
				}
				result.deductions.push(label + '  ' + line);
			}
		}

		// Category details: search after "visitor ID" marker using exact line matching
		var hwIdx = text.indexOf('visitor ID');
		if (hwIdx === -1) hwIdx = text.indexOf('Hardware');
		var hwText = hwIdx !== -1 ? text.substring(hwIdx) : text;
		var hwLines = hwText.split('\n');

		var labels = ['visitor ID','Canvas','WebGL','WebGL Report',
			'Unmasked Vendor','Unmasked Renderer','Audio','Client Rects',
			'WebGPU Report','Screen Resolution','Available Screen Size',
			'Color Depth','Touch Support','Device Memory','Hardware Concurrency',
			'Incognito mode','OS','Browser Version',
			'Do Not Track','Bot Detection','Fonts'];
		for (var j = 0; j < labels.length; j++) {
			for (var li = 0; li < hwLines.length; li++) {
				if (hwLines[li].trim() === labels[j]) {
					for (var ni = li + 1; ni < hwLines.length && ni < li + 5; ni++) {
						var val = hwLines[ni].trim();
						if (val.length > 0 && val.length < 100) {
							result.details[labels[j]] = val;
							break;
						}
					}
					break;
				}
			}
		}

		return JSON.stringify(result);
	}`

	raw := safeEval(page, jsCode)

	var parsed struct {
		Score      string            `json:"score"`
		Deductions []string          `json:"deductions"`
		Details    map[string]string `json:"details"`
	}
	if jsonErr := json.Unmarshal([]byte(raw), &parsed); jsonErr != nil {
		return browserScanResult{RawError: fmt.Sprintf("failed to parse scraped JSON: %v (raw: %.200s)", jsonErr, raw)}
	}

	score, _ := strconv.Atoi(parsed.Score)
	scoreText := parsed.Score + "%"
	if parsed.Score == "" {
		scoreText = "(not found)"
	}

	return browserScanResult{
		Score:      score,
		ScoreText:  scoreText,
		Deductions: parsed.Deductions,
		Details:    parsed.Details,
	}
}

// printBrowserScanResults formats and prints the browserscan.net results.
func printBrowserScanResults(r browserScanResult) {
	if r.RawError != "" {
		fmt.Printf("  [ERROR] %s\n", r.RawError)
		fmt.Println("  Browser is still open — you can inspect browserscan.net manually.")
		return
	}

	fmt.Printf("  Authenticity Score: %s\n", r.ScoreText)

	if len(r.Deductions) > 0 {
		fmt.Println()
		fmt.Println("  Deductions:")
		for _, d := range r.Deductions {
			fmt.Printf("    - %s\n", d)
		}
	}

	if len(r.Details) > 0 {
		fmt.Println()
		fmt.Println("  Detection Summary:")
		// Print in a consistent order
		orderedLabels := []string{
			"Bot Detection", "Incognito mode", "Do Not Track",
			"Canvas", "WebGL", "WebGL Report", "Unmasked Vendor", "Unmasked Renderer",
			"Audio", "Client Rects", "WebGPU Report", "Fonts",
			"Screen Resolution", "Available Screen Size", "Color Depth",
			"Touch Support", "Device Memory", "Hardware Concurrency",
			"OS", "Browser Version", "visitor ID",
		}
		for _, label := range orderedLabels {
			if val, ok := r.Details[label]; ok {
				fmt.Printf("    %-24s %s\n", label+":", val)
			}
		}
		// Print any extras not in the ordered list
		for k, v := range r.Details {
			found := false
			for _, ol := range orderedLabels {
				if ol == k {
					found = true
					break
				}
			}
			if !found {
				fmt.Printf("    %-24s %s\n", k+":", v)
			}
		}
	}
}
