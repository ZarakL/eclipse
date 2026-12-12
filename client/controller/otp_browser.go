package controller

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"eclipse-gui/internal/validator"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	"github.com/go-rod/stealth"
	"github.com/ysmood/gson"
)

// ErrShapeBlock is returned when Shape security blocks the OTP request.
var ErrShapeBlock = fmt.Errorf("shape security block detected")

// ErrProxyAuth is returned when the upstream proxy rejects authentication.
var ErrProxyAuth = fmt.Errorf("proxy authentication failed")

// dumpPageState logs a truncated snapshot of the current page HTML for debugging.
func dumpPageState(page *rod.Page, label string) {
	html, err := page.HTML()
	if err != nil {
		fmt.Printf("[OTP Browser] [%s] Could not get page HTML: %v\n", label, err)
		return
	}
	if len(html) > 2000 {
		html = html[:2000]
	}
	fmt.Printf("[OTP Browser] [%s] Current page HTML (first 2000 chars):\n%s\n", label, html)
}

// detectShapeBlock checks the page for Shape security error messages.
func detectShapeBlock(page *rod.Page) bool {
	el, err := page.Timeout(300 * time.Millisecond).ElementR("*", `/something went wrong|went wrong on our end|please try again later/i`)
	if err == nil && el != nil {
		text, _ := el.Text()
		if len(text) > 200 {
			text = text[:200]
		}
		fmt.Printf("[OTP Browser] Shape block detected: %q\n", text)
		return true
	}
	return false
}

// safeFidgetNoClick simulates human-like page interaction WITHOUT clicking.
// Same structure as humanFidget but removes the random "click empty space" action
// that can accidentally hit Shape overlay links and navigate the page away.
func safeFidgetNoClick(page *rod.Page) {
	numActions := 2 + rand.Intn(2) // 2-3 actions
	for i := 0; i < numActions; i++ {
		action := rand.Intn(4)
		switch action {
		case 0: // Scroll down then partially back (kept — human-like)
			scrollPx := 80 + rand.Float64()*200
			page.Mouse.Scroll(0, scrollPx, 5)
			time.Sleep(time.Duration(500+rand.Intn(800)) * time.Millisecond)
			backPx := -(scrollPx * (0.3 + rand.Float64()*0.5))
			page.Mouse.Scroll(0, backPx, 5)
		case 1: // Mouse wander via Bezier (move only, no click)
			cur := getMousePos(page)
			targetX := 100 + rand.Float64()*900
			targetY := 100 + rand.Float64()*500
			path := generateBezierPath(cur, point{x: targetX, y: targetY})
			for _, p := range path {
				proto.InputDispatchMouseEvent{
					Type: proto.InputDispatchMouseEventTypeMouseMoved, X: p.x, Y: p.y,
					PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
				}.Call(page)
				time.Sleep(time.Duration(6+rand.Intn(8)) * time.Millisecond)
			}
			setMousePos(page, point{x: targetX, y: targetY})
		case 2: // Idle drift
			idleMouseDrift(page)
		case 3: // Read pause
			wait := 800 + rand.Intn(1500)
			time.Sleep(time.Duration(wait) * time.Millisecond)
		}
		time.Sleep(time.Duration(300+rand.Intn(700)) * time.Millisecond)
	}
}

// heavyFidget performs extended human browsing behavior for Shape block recovery.
// Includes scrolling, whitespace clicks, mouse wandering, and idle pauses.
// More actions and longer duration than safeFidgetNoClick.
func heavyFidget(page *rod.Page) {
	numActions := 3 + rand.Intn(3) // 3-5 actions
	for i := 0; i < numActions; i++ {
		action := rand.Intn(6)
		switch action {
		case 0: // Scroll down then back
			scrollPx := 100 + rand.Float64()*300
			page.Mouse.Scroll(0, scrollPx, 5)
			time.Sleep(time.Duration(600+rand.Intn(1000)) * time.Millisecond)
			page.Mouse.Scroll(0, -(scrollPx * (0.4 + rand.Float64()*0.5)), 4)
		case 1: // Mouse wander to random spot
			cur := getMousePos(page)
			targetX := 50 + rand.Float64()*1000
			targetY := 80 + rand.Float64()*600
			path := generateBezierPath(cur, point{x: targetX, y: targetY})
			for _, p := range path {
				proto.InputDispatchMouseEvent{
					Type: proto.InputDispatchMouseEventTypeMouseMoved, X: p.x, Y: p.y,
					PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
				}.Call(page)
				time.Sleep(time.Duration(5+rand.Intn(10)) * time.Millisecond)
			}
			setMousePos(page, point{x: targetX, y: targetY})
		case 2: // Click whitespace (safe empty areas — top margin or side margin)
			clickX := 30 + rand.Float64()*50  // left margin
			clickY := 30 + rand.Float64()*100 // top area
			if rand.Intn(2) == 0 {
				clickX = 1000 + rand.Float64()*200 // right margin instead
			}
			cur := getMousePos(page)
			path := generateBezierPath(cur, point{x: clickX, y: clickY})
			for _, p := range path {
				proto.InputDispatchMouseEvent{
					Type: proto.InputDispatchMouseEventTypeMouseMoved, X: p.x, Y: p.y,
					PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
				}.Call(page)
				time.Sleep(time.Duration(6+rand.Intn(8)) * time.Millisecond)
			}
			setMousePos(page, point{x: clickX, y: clickY})
			time.Sleep(time.Duration(50+rand.Intn(100)) * time.Millisecond)
			proto.InputDispatchMouseEvent{
				Type: proto.InputDispatchMouseEventTypeMousePressed, X: clickX, Y: clickY,
				Button: proto.InputMouseButtonLeft, ClickCount: 1,
				PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
			}.Call(page)
			time.Sleep(time.Duration(40+rand.Intn(60)) * time.Millisecond)
			proto.InputDispatchMouseEvent{
				Type: proto.InputDispatchMouseEventTypeMouseReleased, X: clickX, Y: clickY,
				Button: proto.InputMouseButtonLeft, ClickCount: 1,
				PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
			}.Call(page)
		case 3: // Idle drift
			idleMouseDrift(page)
		case 4: // Read pause (longer)
			time.Sleep(time.Duration(1000+rand.Intn(2000)) * time.Millisecond)
		case 5: // Small scroll up
			page.Mouse.Scroll(0, -(50 + rand.Float64()*100), 3)
		}
		time.Sleep(time.Duration(400+rand.Intn(800)) * time.Millisecond)
	}
}

// multiClickWithJitter clicks an element 1-3 times with random intervals,
// simulating an impatient user re-clicking a button that seems unresponsive.
func multiClickWithJitter(page *rod.Page, el *rod.Element) error {
	clicks := 1 + rand.Intn(3) // 1-3 clicks
	for c := 0; c < clicks; c++ {
		if err := humanClick(page, el); err != nil {
			return err
		}
		if c < clicks-1 {
			// Jitter between clicks: 80-350ms (impatient re-click timing)
			time.Sleep(time.Duration(80+rand.Intn(270)) * time.Millisecond)
		}
	}
	return nil
}

// clickAndWaitForProgress is a reusable retry loop for critical button clicks.
// It clicks the button, polls for expected next-page elements, and if the page
// doesn't progress, performs heavy fidgeting (scrolling, whitespace clicks, mouse
// movement) and re-clicks with multi-click jitter. Retry decisions are based
// purely on whether the page progressed — not on error message detection.
func clickAndWaitForProgress(
	ctx context.Context,
	page *rod.Page,
	findButton func() (*rod.Element, error),
	checkProgress func() bool,
	label string,
	maxRetries int,
) error {
	for attempt := 1; attempt <= maxRetries; attempt++ {
		// Check for cancellation
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s cancelled", label)
		default:
		}
		// Re-find button each time (elements may re-render after fidget)
		btn, err := findButton()
		if err != nil {
			fmt.Printf("[OTP Browser] Could not find %s button (attempt %d/%d): %v\n", label, attempt, maxRetries, err)
			if attempt == maxRetries {
				return fmt.Errorf("could not find %s button after %d attempts: %w", label, maxRetries, err)
			}
			heavyFidget(page)
			time.Sleep(time.Duration(2000+attempt*500+rand.Intn(2000)) * time.Millisecond)
			continue
		}

		// First attempt: single human click. Retries: multi-click with jitter (impatient re-click).
		if attempt == 1 {
			if clickErr := humanClickRetry(page, btn, 3); clickErr != nil {
				fmt.Printf("[OTP Browser] Failed to click %s button (attempt %d/%d): %v\n", label, attempt, maxRetries, clickErr)
				heavyFidget(page)
				time.Sleep(time.Duration(1500+rand.Intn(2000)) * time.Millisecond)
				continue
			}
		} else {
			// On retries, use multi-click with jitter (1-3 rapid clicks)
			if clickErr := multiClickWithJitter(page, btn); clickErr != nil {
				fmt.Printf("[OTP Browser] Failed to multi-click %s button (attempt %d/%d): %v\n", label, attempt, maxRetries, clickErr)
				heavyFidget(page)
				time.Sleep(time.Duration(1500+rand.Intn(2000)) * time.Millisecond)
				continue
			}
		}

		// Poll for up to 8s checking if page progressed
		progressDeadline := time.Now().Add(8 * time.Second)
		progressed := false
		for time.Now().Before(progressDeadline) {
			if checkProgress() {
				progressed = true
				break
			}
			time.Sleep(500 * time.Millisecond)
		}

		if progressed {
			return nil
		}

		// Page didn't progress — frustrated rapid re-click like a human mashing the button
		fmt.Printf("[OTP Browser] Page didn't progress after %s click (attempt %d/%d) — rapid re-clicking...\n", label, attempt, maxRetries)

		// Immediately re-find and rapid-click 2-4 times (frustrated double/triple click)
		rapidClicks := 2 + rand.Intn(3) // 2-4 rapid clicks
		for rc := 0; rc < rapidClicks; rc++ {
			rBtn, rErr := findButton()
			if rErr != nil {
				break // button gone, check progress below
			}
			if clickErr := humanClick(page, rBtn); clickErr != nil {
				break
			}
			// Very short pause between frustrated clicks: 50-200ms
			time.Sleep(time.Duration(50+rand.Intn(150)) * time.Millisecond)
		}

		// Brief check if the rapid re-clicks broke through (2s)
		rapidDeadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(rapidDeadline) {
			if checkProgress() {
				return nil
			}
			time.Sleep(300 * time.Millisecond)
		}

		// Still stuck — log and prepare for next full retry
		if detectShapeBlock(page) {
			fmt.Printf("[OTP Browser] Shape block confirmed on page after %s click\n", label)
		}

		if attempt == maxRetries {
			return fmt.Errorf("%s failed after %d fidget retries: %w", label, maxRetries, ErrShapeBlock)
		}

		// Heavy fidget: scroll, click whitespace, wander mouse, pause — then retry
		heavyFidget(page)
		delay := 2000 + attempt*500 + rand.Intn(2000)
		time.Sleep(time.Duration(delay) * time.Millisecond)
	}

	return nil // unreachable
}

// attemptContinueAndGetCode runs the linear OTP flow: type email (once),
// click Continue with fidget-retry, check checkbox (once), click Get a code
// with fidget-retry. Only the button clicks are retried — setup steps run once.
func attemptContinueAndGetCode(ctx context.Context, page *rod.Page, email string) error {
	// Step 1: Find #username input and type email (ONCE)
	emailInput, err := page.Timeout(5 * time.Second).Element("#username")
	if err != nil {
		dumpPageState(page, "no username input")
		return fmt.Errorf("could not find email input (#username): %w", err)
	}
	fmt.Printf("[OTP Browser] Typing account email: %s\n", email)
	humanDelay("medium")
	humanType(page, emailInput, email)

	// Step 2: Idle drift after typing
	idleMouseDrift(page)
	humanDelay("medium") // Human reviews typed email before clicking

	// Step 3: Click Continue with fidget-retry (up to 10 attempts)
	fmt.Printf("[OTP Browser] Clicking Continue button...\n")
	err = clickAndWaitForProgress(
		ctx,
		page,
		func() (*rod.Element, error) {
			btn, btnErr := page.Timeout(5 * time.Second).Element(`button[type="submit"]`)
			if btnErr != nil {
				btn, btnErr = page.Timeout(3 * time.Second).ElementR("button", "/continue/i")
			}
			return btn, btnErr
		},
		func() bool {
			// Negative check: #username exists on the login page.
			// If it's gone, Continue succeeded and we've left the login form.
			// If Continue was Shape-blocked, #username will still be present.
			_, err := page.Timeout(300 * time.Millisecond).Element("#username")
			return err != nil
		},
		"Continue",
		10,
	)
	if err != nil {
		return err
	}
	fmt.Printf("[OTP Browser] Intermediate page reached after Continue\n")

	// Check for FieldError (e.g. invalid email) — structural, not retryable
	errEl, errErr := page.Timeout(1 * time.Second).Element(".FieldError")
	if errErr == nil && errEl != nil {
		errText, _ := errEl.Text()
		dumpPageState(page, "FieldError after Continue")
		return fmt.Errorf("login form error: %s", errText)
	}

	// Natural pause between phases (human reading/thinking)
	humanFidget(page)

	// Step 4: Check "Keep me signed in" checkbox (ONCE)
	keepSignedIn := false
	cbEl, cbErr := page.Timeout(3 * time.Second).Element(`input[type="checkbox"]`)
	if cbErr == nil && cbEl != nil {
		checked, _ := cbEl.Property("checked")
		if !checked.Bool() {
			humanClick(page, cbEl)
			fmt.Printf("[OTP Browser] Checked 'Keep me signed in' checkbox\n")
		} else {
			fmt.Printf("[OTP Browser] 'Keep me signed in' already checked\n")
		}
		keepSignedIn = true
	}
	if !keepSignedIn {
		labelEl, labelErr := page.Timeout(2 * time.Second).ElementR("label, span, div", "/keep me signed in/i")
		if labelErr == nil && labelEl != nil {
			humanClick(page, labelEl)
			fmt.Printf("[OTP Browser] Clicked 'Keep me signed in' label\n")
		}
	}
	humanDelay("medium")
	idleMouseDrift(page)

	// WaitStable after checkbox to let page settle
	if wsErr := page.Timeout(5 * time.Second).WaitStable(500 * time.Millisecond); wsErr != nil {
		fmt.Printf("[OTP Browser] WaitStable after checkbox failed (non-critical): %v\n", wsErr)
	}

	// Step 5: Click "Get a code" with fidget-retry (up to 10 attempts)
	fmt.Printf("[OTP Browser] Clicking 'Get a code' button...\n")
	err = clickAndWaitForProgress(
		ctx,
		page,
		func() (*rod.Element, error) {
			btn, btnErr := page.Timeout(3 * time.Second).Element(`#otp`)
			if btnErr == nil && btn != nil {
				return btn, nil
			}
			btn, btnErr = page.Timeout(2 * time.Second).ElementR(`[role="button"]`, "/get a code/i")
			if btnErr == nil && btn != nil {
				return btn, nil
			}
			btn, btnErr = page.Timeout(2 * time.Second).ElementR("button, a, div, span", "/send.*code|get.*code|email.*code/i")
			return btn, btnErr
		},
		func() bool {
			// OTP code input page loaded
			for _, sel := range []string{"#code", `input[name="code"]`, `input[type="tel"]`} {
				el, elErr := page.Timeout(300 * time.Millisecond).Element(sel)
				if elErr == nil && el != nil {
					return true
				}
			}
			el, elErr := page.Timeout(300 * time.Millisecond).ElementR("*", "/verification code|enter.*code/i")
			return elErr == nil && el != nil
		},
		"Get a code",
		10,
	)
	if err != nil {
		return err
	}

	fmt.Printf("[OTP Browser] OTP code page detected\n")
	return nil
}


// otpBrowserSession holds a live browser session for OTP login.
// The browser handles the entire auth flow natively — no header replay needed.
type otpBrowserSession struct {
	browser        *rod.Browser
	page           *rod.Page
	proxyForwarder *ProxyForwarder    // For auth proxy cleanup
	email          string
	accountID      string
	createdAt      time.Time
	cancel         context.CancelFunc // Timeout cleanup
	browserPID     int                // Chrome process ID for Shinobi mode window hiding
	shinobiCancel  context.CancelFunc // Stops the shinobi window-hide watcher
}

// startOTPBrowserSession launches a browser, navigates to Target login,
// enters the account email, clicks Continue, and waits for the OTP code page.
// The browser stays open so the user can enter the OTP code later.
func startOTPBrowserSession(ctx context.Context, email, browserPath, proxyAddr string, useRealFingerprints, useMinimalStealth, shinobiMode bool, exeDir string) (*otpBrowserSession, error) {
	fmt.Printf("[OTP Browser] Starting session for %s\n", email)

	var lastErr error

	// Outer loop: restart browser with fresh fingerprints on Shape blocks
	for browserAttempt := 1; browserAttempt <= 3; browserAttempt++ {
		// Check for cancellation before launching browser
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("OTP login cancelled for %s", email)
		default:
		}

		if browserAttempt > 1 {
			fmt.Printf("[OTP Browser] Browser restart %d/3 (Shape block)\n", browserAttempt)
			// Escalating delay: (3 + attempt*2)s + rand(0-3s)
			baseDelay := time.Duration(3+browserAttempt*2) * time.Second
			jitter := time.Duration(rand.Intn(3000)) * time.Millisecond
			select {
			case <-time.After(baseDelay + jitter):
			case <-ctx.Done():
				return nil, fmt.Errorf("OTP login cancelled for %s", email)
			}
		}

		// Configure launcher (same stealth flags as login_harvester.go)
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

		// Shinobi mode: launch offscreen so the window is never visible
		if shinobiMode {
			l = l.Set("window-position", "-32000,-32000")
			// Explicit size required — on headless Windows Server without an attached
			// display, omitting this leaves the viewport 0×0 and CDP Input events wedge.
			l = l.Set("window-size", "1280,800")
		}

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
					// Auth proxy: start local forwarder that adds Proxy-Authorization
					pf, pfErr := NewProxyForwarder(proxyHost, proxyPort, proxyUser, proxyPass)
					if pfErr != nil {
						return nil, fmt.Errorf("failed to start proxy forwarder: %w", pfErr)
					}
					proxyForwarder = pf
					l = l.Proxy(pf.Addr())
				} else {
					// Non-auth proxy: Chrome can handle it directly
					l = l.Proxy(fmt.Sprintf("%s:%s", proxyHost, proxyPort))
				}
				fmt.Printf("[OTP Browser] Configured proxy: %s:%s (auth: %v)\n", proxyHost, proxyPort, proxyUser != "")
			}
		}

		controlURL, err := l.Launch()
		if err != nil {
			if proxyForwarder != nil {
				proxyForwarder.Close()
			}
			lastErr = fmt.Errorf("failed to launch browser: %w", err)
			continue
		}

		// Shinobi mode: hide immediately after launch, before Chrome draws anything
		if shinobiMode && l.PID() > 0 {
			hideWindowsByPID(l.PID())
		}

		browser := rod.New().ControlURL(controlURL)
		if err := browser.Connect(); err != nil {
			browser.Close()
			if proxyForwarder != nil {
				proxyForwarder.Close()
			}
			lastErr = fmt.Errorf("failed to connect to browser: %w", err)
			continue
		}

		// Create stealth page and clean up any extra tabs (Aloha welcome, etc.)
		page, pageErr := stealth.Page(browser)
		if pageErr != nil {
			fmt.Printf("[OTP Browser] Failed to create stealth page: %v\n", pageErr)
			browser.Close()
			if proxyForwarder != nil {
				proxyForwarder.Close()
			}
			lastErr = fmt.Errorf("failed to create stealth page: %w", pageErr)
			continue
		}
		cleanupBrowserTabs(browser, page)

		// Shinobi mode: continuously hide browser windows from screen and taskbar
		browserPID := l.PID()
		var shinobiCancel context.CancelFunc
		if shinobiMode && browserPID > 0 {
			var shinobiCtx context.Context
			shinobiCtx, shinobiCancel = context.WithCancel(context.Background())
			go startShinobiWatcher(shinobiCtx, browserPID)
		}

		// Inject stealth fingerprint overrides BEFORE navigation
		if useMinimalStealth {
			fmt.Printf("[OTP Browser] Minimal stealth mode — skipping custom fingerprint overrides\n")
		} else {
			var stealthScript string
			var fpScreenW, fpScreenH int
			if useRealFingerprints {
				if err := ensureFingerprintsLoaded(exeDir); err != nil {
					fmt.Printf("[OTP Browser] Failed to load real fingerprints: %v, falling back to default\n", err)
				}
				fp := getRandomRealFingerprint(rand.Intn(100000))
				if fp != nil {
					stealthScript = buildRealFingerprintStealthScript(fp)
					fpScreenW = fp.Screen.Width
					fpScreenH = fp.Screen.Height
					fmt.Printf("[OTP Browser] Using real fingerprint (UA: %.60s, GPU: %.40s)\n",
						fp.Navigator.UserAgent, fp.GPU.Renderer)
				}
			}
			if stealthScript == "" {
				var actualUA string
				uaResult, uaErr := page.Eval(`() => navigator.userAgent`)
				if uaErr != nil {
					fmt.Printf("[OTP Browser] Failed to eval user agent: %v\n", uaErr)
				} else if uaResult != nil {
					actualUA = uaResult.Value.Str()
				}
				var screenW, screenH, cores, mem int
				stealthScript, screenW, screenH, cores, mem = buildDefaultStealthScript(rand.Intn(100000), actualUA)
				fpScreenW = screenW
				fpScreenH = screenH
				fmt.Printf("[OTP Browser] Using default fingerprint (screen: %dx%d, cores: %d, mem: %d)\n",
					screenW, screenH, cores, mem)
			}

			if _, evalErr := page.EvalOnNewDocument(stealthScript); evalErr != nil {
				fmt.Printf("[OTP Browser] Failed to inject stealth JS: %v — restarting browser\n", evalErr)
				page.Close()
				browser.Close()
				if proxyForwarder != nil {
					proxyForwarder.Close()
				}
				lastErr = fmt.Errorf("stealth injection failed: %w", evalErr)
				continue
			}
			fmt.Printf("[OTP Browser] Injected stealth JS via EvalOnNewDocument\n")

			// Resize browser window to match fingerprint dimensions
			if fpScreenW > 0 && fpScreenH > 0 {
				winRes, _ := proto.BrowserGetWindowForTarget{TargetID: page.TargetID}.Call(browser)
				if winRes != nil {
					proto.BrowserSetWindowBounds{
						WindowID: winRes.WindowID,
						Bounds:   &proto.BrowserBounds{Width: &fpScreenW, Height: &fpScreenH},
					}.Call(browser)
					fmt.Printf("[OTP Browser] Resized browser window to %dx%d\n", fpScreenW, fpScreenH)
				}
			}
		}

		// Set Accept-Language header at CDP level to match navigator.languages
		proto.NetworkSetExtraHTTPHeaders{
			Headers: proto.NetworkHeaders{
				"Accept-Language": gson.New("en-US,en;q=0.9"),
			},
		}.Call(page)

		// If proxy is configured, briefly visit an IP-check site so the user can verify
		if proxyAddr != "" {
			fmt.Printf("[OTP Browser] Checking proxy IP...\n")
			if navErr := page.Timeout(10 * time.Second).Navigate("https://api.ipify.org"); navErr == nil {
				page.Timeout(5 * time.Second).WaitStable(300 * time.Millisecond)
				bodyEl, bodyErr := page.Timeout(5 * time.Second).Element("body")
				if bodyErr == nil && bodyEl != nil {
					ipText, _ := bodyEl.Text()
					fmt.Printf("[OTP Browser] Proxy IP: %s\n", strings.TrimSpace(ipText))
				} else {
					fmt.Printf("[OTP Browser] Could not read proxy IP page\n")
				}
				time.Sleep(3 * time.Second)
			} else {
				errStr := navErr.Error()
				if strings.Contains(errStr, "ERR_PROXY") || strings.Contains(errStr, "502") || strings.Contains(errStr, "ERR_TUNNEL_CONNECTION_FAILED") {
					fmt.Printf("[OTP Browser] Proxy auth/connection failed during IP check: %v\n", navErr)
					browser.Close()
					if proxyForwarder != nil {
						proxyForwarder.Close()
					}
					return nil, fmt.Errorf("proxy failed during IP check: %w", ErrProxyAuth)
				}
				fmt.Printf("[OTP Browser] IP check failed (non-critical): %v\n", navErr)
			}
		}

		// Navigate to Target homepage
		fmt.Printf("[OTP Browser] Navigating to Target homepage...\n")
		if err = page.Timeout(30 * time.Second).Navigate("https://www.target.com"); err != nil {
			fmt.Printf("[OTP Browser] Navigation error detail: %v\n", err)
			browser.Close()
			if proxyForwarder != nil {
				proxyForwarder.Close()
			}
			errStr := err.Error()
			if strings.Contains(errStr, "ERR_PROXY") || strings.Contains(errStr, "502") || strings.Contains(errStr, "ERR_TUNNEL_CONNECTION_FAILED") {
				fmt.Printf("[OTP Browser] Proxy auth/connection failed during homepage nav: %v\n", err)
				return nil, fmt.Errorf("proxy failed during homepage navigation: %w", ErrProxyAuth)
			}
			lastErr = fmt.Errorf("homepage navigation failed: %w", err)
			continue
		}

		// Wait for stability + extra time for Shape scripts to load
		if err := page.Timeout(15 * time.Second).WaitStable(300 * time.Millisecond); err != nil {
			fmt.Printf("[OTP Browser] Page stability wait failed (non-critical): %v\n", err)
		}
		time.Sleep(2 * time.Second)

		// Warmup mouse movement before interaction
		warmupMouseMovement(page)
		preInteractionScroll(page)

		// Find and click sign-in button
		fmt.Printf("[OTP Browser] Looking for sign-in button...\n")
		signInSelectors := []string{
			`[data-test="@web/AccountLink"]`,
			`#account`,
			`a[href*="/account"]`,
		}
		var signInBtn *rod.Element
		for _, sel := range signInSelectors {
			el, elErr := page.Timeout(3 * time.Second).Element(sel)
			if elErr == nil && el != nil {
				signInBtn = el
				fmt.Printf("[OTP Browser] Found sign-in button via: %s\n", sel)
				break
			}
		}
		if signInBtn == nil {
			el, elErr := page.Timeout(3 * time.Second).ElementR("button, a", "/sign in/i")
			if elErr == nil && el != nil {
				signInBtn = el
				fmt.Printf("[OTP Browser] Found sign-in button via text match\n")
			}
		}
		if signInBtn == nil {
			browser.Close()
			if proxyForwarder != nil {
				proxyForwarder.Close()
			}
			lastErr = fmt.Errorf("could not find sign-in button on homepage")
			continue
		}

		fmt.Printf("[OTP Browser] Clicking sign-in button...\n")
		if err := humanClickRetry(page, signInBtn, 3); err != nil {
			browser.Close()
			if proxyForwarder != nil {
				proxyForwarder.Close()
			}
			lastErr = fmt.Errorf("failed to click sign-in button: %w", err)
			continue
		}
		humanDelay("medium")
		idleMouseDrift(page)

		// Wait for flyout
		time.Sleep(time.Duration(1500+rand.Intn(1000)) * time.Millisecond)

		// Click flyout "Sign in" link
		fmt.Printf("[OTP Browser] Clicking sign-in link in flyout...\n")
		flyoutSelectors := []string{
			`[data-test="accountNav-signIn"]`,
			`a[href*="/account/sign-in"]`,
			`a[href*="/login"]`,
		}
		var flyoutSignIn *rod.Element
		for _, sel := range flyoutSelectors {
			el, elErr := page.Timeout(5 * time.Second).Element(sel)
			if elErr == nil && el != nil {
				flyoutSignIn = el
				fmt.Printf("[OTP Browser] Found flyout sign-in via: %s\n", sel)
				break
			}
		}
		if flyoutSignIn == nil {
			el, elErr := page.Timeout(5 * time.Second).ElementR("a, button, span", `/^sign\s*in$/i`)
			if elErr == nil && el != nil {
				flyoutSignIn = el
				fmt.Printf("[OTP Browser] Found flyout sign-in via text match\n")
			}
		}
		if flyoutSignIn != nil {
			if err := humanClickRetry(page, flyoutSignIn, 3); err != nil {
				fmt.Printf("[OTP Browser] Flyout click failed: %v, trying direct nav\n", err)
				page.Timeout(15 * time.Second).Navigate("https://www.target.com/login")
			}
			humanDelay("short")
		} else {
			fmt.Printf("[OTP Browser] No flyout sign-in found, navigating directly\n")
			page.Timeout(15 * time.Second).Navigate("https://www.target.com/login")
		}

		// Wait for login form
		fmt.Printf("[OTP Browser] Waiting for login form...\n")
		if err := page.Timeout(15 * time.Second).WaitStable(300 * time.Millisecond); err != nil {
			fmt.Printf("[OTP Browser] Login form stability wait failed (non-critical): %v\n", err)
		}

		// Brief browsing behavior before interacting with login form
		time.Sleep(time.Duration(800+rand.Intn(1200)) * time.Millisecond)
		idleMouseDrift(page)

		// Check for cancellation before starting login flow
		select {
		case <-ctx.Done():
			fmt.Printf("[OTP Browser] Cancelled before login flow for %s\n", email)
			if shinobiCancel != nil {
				shinobiCancel()
			}
			page.Close()
			browser.Close()
			if proxyForwarder != nil {
				proxyForwarder.Close()
			}
			return nil, fmt.Errorf("OTP login cancelled for %s", email)
		default:
		}

		// attemptContinueAndGetCode handles its own 10-attempt fidget retry per phase
		lastErr = attemptContinueAndGetCode(ctx, page, email)
		if lastErr == nil {
			fmt.Printf("[OTP Browser] OTP code page detected — waiting for user to enter code\n")
			return &otpBrowserSession{
				browser:        browser,
				page:           page,
				proxyForwarder: proxyForwarder,
				email:          email,
				createdAt:      time.Now(),
				browserPID:     browserPID,
				shinobiCancel:  shinobiCancel,
			}, nil
		}
		fmt.Printf("[OTP Browser] All in-page retries failed: %v\n", lastErr)

		// Stop shinobi watcher before cleanup
		if shinobiCancel != nil {
			shinobiCancel()
			shinobiCancel = nil
		}

		// Cleanup browser before potential restart (with timeout to avoid hanging)
		done := make(chan struct{})
		go func() {
			defer func() { recover() }()
			page.Close()
			browser.Close()
			if proxyForwarder != nil {
				proxyForwarder.Close()
			}
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			fmt.Printf("[OTP Browser] Cleanup timed out, continuing\n")
		}

		// Restart browser for all failures (Shape blocks, missing buttons, page issues)
		// except terminal proxy errors which won't improve with a restart
		if errors.Is(lastErr, ErrProxyAuth) {
			break
		}
	}

	return nil, fmt.Errorf("failed after all attempts: %w", lastErr)
}

// enterOTPAndComplete types the OTP code, submits it, handles intermediate pages,
// and extracts authentication tokens from browser cookies.
func (s *otpBrowserSession) enterOTPAndComplete(code string) (accessToken, refreshToken, idToken, visitorID string, allCookies []map[string]interface{}, deviceFingerprint map[string]interface{}, err error) {
	fmt.Printf("[OTP Browser] Entering OTP code for %s\n", s.email)

	// Find OTP code input (try multiple selectors)
	var codeInput *rod.Element
	for _, sel := range []string{"#code", `input[name="code"]`, `input[type="tel"]`} {
		el, elErr := s.page.Timeout(5 * time.Second).Element(sel)
		if elErr == nil && el != nil {
			codeInput = el
			fmt.Printf("[OTP Browser] Found code input via: %s\n", sel)
			break
		}
	}
	if codeInput == nil {
		return "", "", "", "", nil, nil, fmt.Errorf("could not find OTP code input field")
	}

	// Brief browsing behavior before typing code (reading the page, moving mouse)
	safeFidgetNoClick(s.page)

	// Type the code with human-like keystrokes
	humanDelay("medium")
	humanType(s.page, codeInput, code)

	// Idle drift after typing OTP, pause, before clicking submit
	idleMouseDrift(s.page)
	humanDelay("short")

	// Click submit/verify button with fidget-retry (same pattern as Continue and Get-a-code)
	fmt.Printf("[OTP Browser] Clicking verify/submit button...\n")
	err = clickAndWaitForProgress(
		context.Background(),
		s.page,
		func() (*rod.Element, error) {
			btn, btnErr := s.page.Timeout(5 * time.Second).Element(`button[type="submit"]`)
			if btnErr != nil {
				btn, btnErr = s.page.Timeout(3 * time.Second).ElementR("button", "/verify|submit|continue/i")
			}
			return btn, btnErr
		},
		func() bool {
			// Negative check: if the OTP code input is gone, verify succeeded
			// and we've left the OTP form. If Shape blocked, the form stays.
			for _, sel := range []string{"#code", `input[name="code"]`, `input[type="tel"]`} {
				el, elErr := s.page.Timeout(300 * time.Millisecond).Element(sel)
				if elErr == nil && el != nil {
					return false // OTP form still present — no progress
				}
			}
			return true // OTP form gone — page progressed
		},
		"Verify",
		10,
	)
	if err != nil {
		return "", "", "", "", nil, nil, fmt.Errorf("OTP verify failed: %w", err)
	}

	// Handle intermediate pages (passwordless setup, passkey prompts)
	s.handleIntermediatePages()

	// Wait for login completion: poll browser cookies for accessToken (up to 30s)
	fmt.Printf("[OTP Browser] Waiting for login to complete (polling for accessToken cookie)...\n")
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		cdpRes, cdpErr := proto.NetworkGetCookies{
			Urls: []string{
				"https://www.target.com",
				"https://gsp.target.com",
			},
		}.Call(s.page)
		if cdpErr == nil {
			for _, c := range cdpRes.Cookies {
				if c.Name == "accessToken" && c.Value != "" {
					accessToken = c.Value
				}
			}
		}
		if accessToken != "" {
			fmt.Printf("[OTP Browser] accessToken cookie found!\n")
			break
		}
		time.Sleep(1 * time.Second)
	}

	if accessToken == "" {
		return "", "", "", "", nil, nil, fmt.Errorf("login did not complete — no accessToken cookie after 30s")
	}

	// Validate token scope — reject degraded tokens from partial Shape blocks
	scope, scopeErr := validator.ParseTokenScope(accessToken)
	if scopeErr != nil {
		fmt.Printf("[OTP Browser] WARNING: Could not parse token scope: %v\n", scopeErr)
	} else if !validator.HasMinimumScope(scope) {
		fmt.Printf("[OTP Browser] Token has degraded scope '%s' (need ecom.med) — rejecting\n", scope)
		return "", "", "", "", nil, nil, fmt.Errorf("OTP login produced degraded token (scope: %s), Shape block likely occurred", scope)
	} else {
		fmt.Printf("[OTP Browser] Token scope validated: %s\n", scope)
	}

	// Extract all cookies via CDP
	cdpRes, cdpErr := proto.NetworkGetCookies{
		Urls: []string{
			"https://www.target.com",
			"https://gsp.target.com",
			"https://assets.targetimg1.com",
		},
	}.Call(s.page)
	if cdpErr != nil {
		return "", "", "", "", nil, nil, fmt.Errorf("failed to extract cookies: %w", cdpErr)
	}

	for _, c := range cdpRes.Cookies {
		allCookies = append(allCookies, map[string]interface{}{
			"name":     c.Name,
			"value":    c.Value,
			"domain":   c.Domain,
			"path":     c.Path,
			"expires":  int64(c.Expires),
			"httpOnly": c.HTTPOnly,
			"secure":   c.Secure,
			"sameSite": string(c.SameSite),
		})

		// Extract specific auth tokens
		switch c.Name {
		case "accessToken":
			accessToken = c.Value
		case "refreshToken":
			refreshToken = c.Value
		case "idToken":
			idToken = c.Value
		case "visitorId":
			visitorID = c.Value
		}
	}

	// Capture device fingerprint from the live browser page
	deviceFingerprint = s.captureDeviceFingerprint()

	fmt.Printf("[OTP Browser] Extracted %d cookies (accessToken: %d chars, refreshToken: %d chars, fingerprint: %d fields)\n",
		len(allCookies), len(accessToken), len(refreshToken), len(deviceFingerprint))

	return accessToken, refreshToken, idToken, visitorID, allCookies, deviceFingerprint, nil
}

// handleIntermediatePages skips "set up passwordless" and "create passkey" prompts
func (s *otpBrowserSession) handleIntermediatePages() {
	// Try to find and click "Skip", "Not now", "Maybe later" buttons
	skipPatterns := []string{
		"/skip/i",
		"/not now/i",
		"/maybe later/i",
		"/no thanks/i",
	}
	for _, pattern := range skipPatterns {
		el, elErr := s.page.Timeout(2 * time.Second).ElementR("button, a, span", pattern)
		if elErr == nil && el != nil {
			fmt.Printf("[OTP Browser] Found intermediate page prompt, clicking skip...\n")
			humanClick(s.page, el)
			time.Sleep(2 * time.Second)
			// Check again in case there's another prompt
			break
		}
	}

	// Second pass for chained prompts (passkey after passwordless)
	for _, pattern := range skipPatterns {
		el, elErr := s.page.Timeout(2 * time.Second).ElementR("button, a, span", pattern)
		if elErr == nil && el != nil {
			fmt.Printf("[OTP Browser] Found second intermediate prompt, clicking skip...\n")
			humanClick(s.page, el)
			time.Sleep(1 * time.Second)
			break
		}
	}
}

// close safely shuts down the browser with a 10-second timeout
func (s *otpBrowserSession) close() {
	// Stop the shinobi window-hide watcher
	if s.shinobiCancel != nil {
		s.shinobiCancel()
	}
	if s.browser == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer func() {
			if r := recover(); r != nil {
				fmt.Printf("[OTP Browser] Recovered from panic during close: %v\n", r)
			}
		}()
		if s.page != nil {
			s.page.Close()
		}
		s.browser.Close()
		// Close proxy forwarder after browser is gone
		if s.proxyForwarder != nil {
			s.proxyForwarder.Close()
			s.proxyForwarder = nil
		}
		close(done)
	}()
	select {
	case <-done:
		fmt.Printf("[OTP Browser] Browser closed for %s\n", s.email)
	case <-time.After(10 * time.Second):
		fmt.Printf("[OTP Browser] Browser close timed out for %s, force killing\n", s.email)
	}
	s.browser = nil
}

// fingerprintJS is a self-contained script that captures device fingerprint fields.
// Ported from manualLoginCaptureOAuth.js (helper functions + main collection).
const fingerprintJS = `() => {
  function getCanvasFingerprint() {
    try {
      const canvas = document.createElement('canvas');
      const ctx = canvas.getContext('2d');
      const text = 'ClientJS,FingerPrint,1.0';
      ctx.textBaseline = 'top';
      ctx.font = "14px 'Arial'";
      ctx.textBaseline = 'alphabetic';
      ctx.fillStyle = '#f60';
      ctx.fillRect(125, 1, 62, 20);
      ctx.fillStyle = '#069';
      ctx.fillText(text, 2, 15);
      ctx.fillStyle = 'rgba(102, 204, 0, 0.7)';
      ctx.fillText(text, 4, 17);
      const dataURL = canvas.toDataURL();
      let hash = 0;
      for (let i = 0; i < dataURL.length; i++) {
        const char = dataURL.charCodeAt(i);
        hash = ((hash << 5) - hash) + char;
        hash = hash & hash;
      }
      return Math.abs(hash).toString(16);
    } catch (e) { return 'unknown'; }
  }

  function getPluginString() {
    const plugins = [];
    for (let i = 0; i < navigator.plugins.length; i++) {
      const plugin = navigator.plugins[i];
      const mimes = [];
      for (let j = 0; j < plugin.length; j++) {
        const mime = plugin[j];
        if (mime) mimes.push((mime.type || '') + '~' + (mime.suffixes || ''));
      }
      plugins.push(plugin.name + '::' + plugin.description + '::' + mimes.join(','));
    }
    return JSON.stringify(plugins);
  }

  function getJSFonts() {
    const baseFonts = ['monospace', 'sans-serif', 'serif'];
    const testString = 'mmmmmmmmmmlli';
    const testSize = '72px';
    const h = document.getElementsByTagName('body')[0];
    if (!h) return '[]';
    const s = document.createElement('span');
    s.style.fontSize = testSize;
    s.innerHTML = testString;
    const defaultWidth = {};
    const defaultHeight = {};
    for (const baseFont of baseFonts) {
      s.style.fontFamily = baseFont;
      h.appendChild(s);
      defaultWidth[baseFont] = s.offsetWidth;
      defaultHeight[baseFont] = s.offsetHeight;
      h.removeChild(s);
    }
    const detect = (font) => {
      for (const baseFont of baseFonts) {
        s.style.fontFamily = "'" + font + "'," + baseFont;
        h.appendChild(s);
        const matched = (s.offsetWidth !== defaultWidth[baseFont] || s.offsetHeight !== defaultHeight[baseFont]);
        h.removeChild(s);
        if (matched) return true;
      }
      return false;
    };
    const fontList = [
      'Arial', 'Arial Black', 'Arial Narrow', 'Book Antiqua', 'Bookman Old Style',
      'Calibri', 'Cambria', 'Cambria Math', 'Century', 'Century Gothic',
      'Century Schoolbook', 'Comic Sans MS', 'Consolas', 'Courier', 'Courier New',
      'Georgia', 'Helvetica', 'Impact', 'Lucida Bright', 'Lucida Calligraphy',
      'Lucida Console', 'Lucida Fax', 'Lucida Handwriting', 'Lucida Sans',
      'Lucida Sans Typewriter', 'Lucida Sans Unicode', 'Microsoft Sans Serif',
      'Monotype Corsiva', 'MS Gothic', 'MS PGothic', 'MS Reference Sans Serif',
      'MS Sans Serif', 'MS Serif', 'Palatino Linotype', 'Segoe Print',
      'Segoe Script', 'Segoe UI', 'Segoe UI Light', 'Segoe UI Semibold',
      'Segoe UI Symbol', 'Tahoma', 'Times', 'Times New Roman', 'Trebuchet MS',
      'Verdana', 'Wingdings', 'Wingdings 2', 'Wingdings 3'
    ];
    return JSON.stringify(fontList.filter(font => detect(font)));
  }

  function getVisitorId() {
    const cookies = document.cookie.split(';');
    for (let cookie of cookies) {
      const parts = cookie.trim().split('=');
      if (parts[0] === 'visitorId' || parts[0] === 'visitor_id') return parts[1];
    }
    return '019' + Math.random().toString(36).substring(2, 15).toUpperCase() +
           Math.random().toString(36).substring(2, 15).toUpperCase();
  }

  function getTealeafId() {
    const cookies = document.cookie.split(';');
    for (let cookie of cookies) {
      const parts = cookie.trim().split('=');
      if (parts[0] === 'TealeafAkaSid' || parts[0] === 'tealeaf_id') return parts[1];
    }
    return Math.random().toString(36).substring(2, 15) +
           Math.random().toString(36).substring(2, 15);
  }

  function getWebGLInfo() {
    try {
      const canvas = document.createElement('canvas');
      const gl = canvas.getContext('webgl') || canvas.getContext('experimental-webgl');
      if (!gl) return { renderer: 'unknown', vendor: 'unknown' };
      const debugInfo = gl.getExtension('WEBGL_debug_renderer_info');
      if (!debugInfo) return { renderer: 'unknown', vendor: 'unknown' };
      return {
        renderer: gl.getParameter(debugInfo.UNMASKED_RENDERER_WEBGL) || 'unknown',
        vendor: gl.getParameter(debugInfo.UNMASKED_VENDOR_WEBGL) || 'unknown'
      };
    } catch (e) { return { renderer: 'unknown', vendor: 'unknown' }; }
  }

  const webglInfo = getWebGLInfo();
  return {
    user_agent: navigator.userAgent,
    language: navigator.language || 'en-US',
    canvas: getCanvasFingerprint(),
    color_depth: String(screen.colorDepth),
    device_memory: String(navigator.deviceMemory || 'unknown'),
    pixel_ratio: String(window.devicePixelRatio || 'unknown'),
    hardware_concurrency: String(navigator.hardwareConcurrency || 'unknown'),
    resolution: JSON.stringify([screen.width, screen.height]),
    available_resolution: JSON.stringify([screen.availWidth, screen.availHeight]),
    timezone_offset: String(new Date().getTimezoneOffset()),
    session_storage: '1',
    local_storage: '1',
    indexed_db: '1',
    add_behavior: 'unknown',
    open_database: 'unknown',
    cpu_class: 'unknown',
    navigator_platform: navigator.platform,
    do_not_track: String(navigator.doNotTrack || 'unknown'),
    regular_plugins: getPluginString(),
    adblock: 'false',
    has_lied_languages: 'false',
    has_lied_resolution: 'false',
    has_lied_os: 'false',
    has_lied_browser: 'false',
    touch_support: JSON.stringify([
      navigator.maxTouchPoints || 0,
      'ontouchstart' in window,
      'TouchEvent' in window
    ]),
    js_fonts: getJSFonts(),
    navigator_vendor: navigator.vendor || '',
    navigator_webdriver: String(navigator.webdriver || 'false'),
    navigator_app_name: navigator.appName || 'Netscape',
    navigator_app_code_name: navigator.appCodeName || 'Mozilla',
    navigator_app_version: navigator.appVersion || '',
    navigator_languages: JSON.stringify(navigator.languages || ['en-US']),
    navigator_cookies_enabled: String(navigator.cookieEnabled),
    navigator_java_enabled: String(navigator.javaEnabled ? navigator.javaEnabled() : 'false'),
    visitor_id: getVisitorId(),
    tealeaf_id: getTealeafId(),
    webgl: webglInfo.renderer,
    webgl_vendor: webglInfo.vendor
  };
}`

// captureDeviceFingerprint extracts device fingerprint fields from the live browser page.
// This matches the fingerprint captured by manual login (manualLoginCaptureOAuth.js).
func (s *otpBrowserSession) captureDeviceFingerprint() map[string]interface{} {
	fmt.Printf("[OTP Browser] Extracting device fingerprint from browser...\n")

	result, err := s.page.Eval(fingerprintJS)
	if err != nil {
		fmt.Printf("[OTP Browser] Failed to collect fingerprint: %v\n", err)
		return nil
	}

	if result == nil || result.Value.Nil() {
		fmt.Printf("[OTP Browser] Fingerprint collection returned nil\n")
		return nil
	}

	// Convert gson map to map[string]interface{}
	raw := result.Value.Map()
	fingerprint := make(map[string]interface{}, len(raw)+10)
	for k, v := range raw {
		fingerprint[k] = v.Val()
	}

	// Parse UA string for browser/OS/engine fields (matches ua-parser-js output)
	ua, _ := fingerprint["user_agent"].(string)
	if ua != "" {
		for k, v := range parseUserAgentFields(ua) {
			fingerprint[k] = v
		}
	}

	fmt.Printf("[OTP Browser] Captured %d fingerprint fields (canvas: %v, visitor_id: %v)\n",
		len(fingerprint), fingerprint["canvas"], fingerprint["visitor_id"])
	return fingerprint
}

// parseUserAgentFields extracts browser, engine, OS, CPU, and device info from a UA string.
// Produces the same field names and values as ua-parser-js used by the Node.js manual login.
func parseUserAgentFields(ua string) map[string]string {
	fields := map[string]string{
		"browser_name": "Unknown", "browser_version": "Unknown",
		"engine_name": "Unknown", "engine_version": "Unknown",
		"os_name": "Unknown", "os_version": "Unknown",
		"cpu_architecture": "Unknown",
		"device_vendor": "Unknown", "device_model": "Unknown", "device_type": "Unknown",
	}

	// Browser detection (check Edge before Chrome since Edge UA contains Chrome/)
	// Helper: extract Blink engine version from AppleWebKit/ token
	blinkEngineVersion := "Unknown"
	if wi := strings.Index(ua, "AppleWebKit/"); wi != -1 {
		blinkEngineVersion = extractUAVersion(ua[wi+12:])
	}

	if idx := strings.Index(ua, "Edg/"); idx != -1 {
		fields["browser_name"] = "Edge"
		fields["browser_version"] = extractUAVersion(ua[idx+4:])
		fields["engine_name"] = "Blink"
		fields["engine_version"] = blinkEngineVersion
	} else if idx := strings.Index(ua, "Chrome/"); idx != -1 {
		fields["browser_name"] = "Chrome"
		fields["browser_version"] = extractUAVersion(ua[idx+7:])
		fields["engine_name"] = "Blink"
		fields["engine_version"] = blinkEngineVersion
	} else if idx := strings.Index(ua, "Firefox/"); idx != -1 {
		fields["browser_name"] = "Firefox"
		fields["browser_version"] = extractUAVersion(ua[idx+8:])
		fields["engine_name"] = "Gecko"
		if gi := strings.Index(ua, "rv:"); gi != -1 {
			fields["engine_version"] = extractUAVersion(ua[gi+3:])
		}
	} else if idx := strings.Index(ua, "Safari/"); idx != -1 {
		if vi := strings.Index(ua, "Version/"); vi != -1 {
			fields["browser_name"] = "Safari"
			fields["browser_version"] = extractUAVersion(ua[vi+8:])
		}
		fields["engine_name"] = "WebKit"
		if wi := strings.Index(ua, "AppleWebKit/"); wi != -1 {
			fields["engine_version"] = extractUAVersion(ua[wi+12:])
		}
	}

	// OS detection
	if idx := strings.Index(ua, "Windows NT "); idx != -1 {
		fields["os_name"] = "Windows"
		ntVer := extractUAVersion(ua[idx+11:])
		switch {
		case strings.HasPrefix(ntVer, "10"):
			fields["os_version"] = "10"
		case strings.HasPrefix(ntVer, "6.3"):
			fields["os_version"] = "8.1"
		case strings.HasPrefix(ntVer, "6.2"):
			fields["os_version"] = "8"
		case strings.HasPrefix(ntVer, "6.1"):
			fields["os_version"] = "7"
		case strings.HasPrefix(ntVer, "6.0"):
			fields["os_version"] = "Vista"
		case strings.HasPrefix(ntVer, "5.1"):
			fields["os_version"] = "XP"
		default:
			fields["os_version"] = ntVer
		}
	} else if idx := strings.Index(ua, "Mac OS X "); idx != -1 {
		fields["os_name"] = "Mac OS"
		ver := extractUAVersion(ua[idx+9:])
		fields["os_version"] = strings.ReplaceAll(ver, "_", ".")
	} else if strings.Contains(ua, "Linux") {
		fields["os_name"] = "Linux"
	}

	// CPU architecture
	if strings.Contains(ua, "Win64") || strings.Contains(ua, "x86_64") || strings.Contains(ua, "x64") || strings.Contains(ua, "amd64") {
		fields["cpu_architecture"] = "amd64"
	} else if strings.Contains(ua, "arm64") || strings.Contains(ua, "aarch64") {
		fields["cpu_architecture"] = "arm64"
	} else if strings.Contains(ua, "armv") {
		fields["cpu_architecture"] = "arm"
	}

	return fields
}

// extractUAVersion extracts a version string (digits, dots, underscores) from the start of s.
func extractUAVersion(s string) string {
	end := 0
	for end < len(s) && (s[end] >= '0' && s[end] <= '9' || s[end] == '.' || s[end] == '_') {
		end++
	}
	if end > 0 {
		return s[:end]
	}
	return "Unknown"
}
