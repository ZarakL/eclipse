// test_atc_eclipse_mirror
//
// Mirrors Eclipse's production ATC flow against SKU 95081078 to measure how
// often ClearCaptcha shape_cheap headers actually produce a 200 from
// carts.target.com/web_checkouts/v1/cart_items.
//
// Why this exists: the May 29 2026 checkout log shows every task hitting
// 401 T83072242 _ERR_AUTH_DENIED with cancel reason "shape_blocked_max_retries".
// The shape_cheap regression note (2026-05-07) says all shape_cheap tokens have
// been universally blocked since then. This binary isolates the Shape pipeline
// itself: real internal/checkout.GetShapeHeaders -> real internal/cookies.FileCookiePool
// -> real bogdanfinn/tls-client request shape, but without account JWTs so we
// can tell apart "Shape rejected" from "auth rejected".
//
// Usage:
//   set CLEARCAPTCHA_API_KEY=...
//   go run ./cmd/test_atc_eclipse_mirror -n 20
//
// Flags:
//   -n N         number of attempts (default 20)
//   -warmup      GET https://www.target.com/ first to collect Akamai session
//                cookies (_abck, bm_sz, ak_bmsc, ...) before ATC. Default: true.
//   -account F   path to an Eclipse account JSON; if set, runs an AUTH pass too
//                with the full cookie jar + shape overlay (for the fallback the
//                user asked for).
//   -cc-key K    ClearCaptcha API key (overrides env var).

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"sort"
	"strings"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"eclipse-gui/internal/checkout"
	"eclipse-gui/internal/cookies"
	eproxy "eclipse-gui/internal/proxy"
	"eclipse-gui/internal/storage"
)

const (
	SKU      = "95081078"
	QTY      = 1
	ATC_URL  = "https://carts.target.com/web_checkouts/v1/cart_items?field_groups=CART%2CCART_ITEMS%2CSUMMARY&key=YOUR_API_KEY_HERE"
	HOME_URL = "https://www.target.com/"
	PROXY    = "b2b.liveproxies.io:7383:LV78013218-lv_us:NuOm2elrTXYxltw8xVpL"
	POOL_DIR = "./tmp_test_pool"
)

// profileEntry mirrors internal/worker/tmx_fingerprints.go - same six Chrome
// versions Eclipse picks from when InitTaskTLSClient fires.
type profileEntry struct {
	UA       string
	Profile  profiles.ClientProfile
	SecChUa  string
	Platform string
}

var browserProfiles = []profileEntry{
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36", profiles.Chrome_146, `"Chromium";v="146", "Google Chrome";v="146", "Not_A Brand";v="24"`, "Windows"},
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_7_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36", profiles.Chrome_146, `"Chromium";v="146", "Google Chrome";v="146", "Not_A Brand";v="24"`, "macOS"},
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/144.0.0.0 Safari/537.36", profiles.Chrome_144, `"Chromium";v="144", "Google Chrome";v="144", "Not_A Brand";v="24"`, "Windows"},
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_7_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/144.0.0.0 Safari/537.36", profiles.Chrome_144, `"Chromium";v="144", "Google Chrome";v="144", "Not_A Brand";v="24"`, "macOS"},
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36", profiles.Chrome_133, `"Chromium";v="133", "Google Chrome";v="133", "Not_A Brand";v="24"`, "Windows"},
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 13_5_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36", profiles.Chrome_133, `"Chromium";v="133", "Google Chrome";v="133", "Not_A Brand";v="24"`, "macOS"},
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", profiles.Chrome_131, `"Chromium";v="131", "Google Chrome";v="131", "Not_A Brand";v="24"`, "Windows"},
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 13_5_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", profiles.Chrome_131, `"Chromium";v="131", "Google Chrome";v="131", "Not_A Brand";v="24"`, "macOS"},
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36", profiles.Chrome_124, `"Chromium";v="124", "Google Chrome";v="124", "Not_A Brand";v="99"`, "Windows"},
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 13_5_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36", profiles.Chrome_124, `"Chromium";v="124", "Google Chrome";v="124", "Not_A Brand";v="99"`, "macOS"},
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36", profiles.Chrome_120, `"Chromium";v="120", "Google Chrome";v="120", "Not_A Brand";v="99"`, "Windows"},
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 13_5_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36", profiles.Chrome_120, `"Chromium";v="120", "Google Chrome";v="120", "Not_A Brand";v="99"`, "macOS"},
}

// Same set as worker.shapeOwnedCookieNames in checkout_worker.go:3069
var shapeOwnedCookies = map[string]bool{
	"3YCzT93n":      true,
	"TealeafAkaSid": true,
	"ak_bmsc":       true,
	"bm_sv":         true,
	"bm_sz":         true,
	"_abck":         true,
}

type attemptResult struct {
	idx         int
	mode        string // GUEST or AUTH
	profile     string
	harvestMs   int64
	warmupMs    int64
	atcMs       int64
	status      int
	verdict     string
	errCode     string
	errKey      string
	bodySnippet string
	harvestErr  error
	atcErr      error
}

func main() {
	n := flag.Int("n", 20, "attempts")
	warmup := flag.Bool("warmup", true, "GET target.com first to collect Akamai session cookies")
	accountPath := flag.String("account", "", "path to Eclipse account JSON for AUTH fallback pass")
	ccKeyFlag := flag.String("cc-key", "", "ClearCaptcha API key (overrides CLEARCAPTCHA_API_KEY env var)")
	flag.Parse()

	ccKey := *ccKeyFlag
	if ccKey == "" {
		ccKey = os.Getenv("CLEARCAPTCHA_API_KEY")
	}
	if ccKey == "" {
		fail("ClearCaptcha API key required: pass -cc-key or set CLEARCAPTCHA_API_KEY env var")
	}

	logger, _ := zap.NewProduction()
	defer logger.Sync()

	// Fresh throwaway pool each run.
	_ = os.RemoveAll(POOL_DIR)
	pool, err := cookies.NewFileCookiePool(POOL_DIR, logger)
	if err != nil {
		fail("pool init: %v", err)
	}

	var account *storage.Account
	if *accountPath != "" {
		account, err = loadAccount(*accountPath)
		if err != nil {
			fail("load account %s: %v", *accountPath, err)
		}
		fmt.Printf("Loaded auth account %s (auth_cookies present=%v)\n", account.Email, account.AuthCookies.AccessToken != "")
	}

	fmt.Println("================================================================================")
	fmt.Printf("test_atc_eclipse_mirror  |  SKU=%s qty=%d  |  n=%d  |  warmup=%v\n", SKU, QTY, *n, *warmup)
	fmt.Printf("Proxy: %s\n", eproxy.MaskProxy(PROXY))
	fmt.Printf("Mode:  GUEST%s\n", map[bool]string{true: " + AUTH fallback", false: ""}[account != nil])
	fmt.Println("================================================================================")

	results := make([]attemptResult, 0, *n)
	for i := 1; i <= *n; i++ {
		r := runAttempt(i, "GUEST", ccKey, pool, *warmup, nil)
		results = append(results, r)
		printAttempt(r)

		// Auth fallback: if guest produced a NON-Shape 401 (signal that login is
		// what's missing rather than Shape itself), re-run that attempt with the
		// account's full cookie jar overlaid.
		if account != nil && r.verdict == "OTHER-401" {
			fmt.Printf("     -> retrying with AUTH account jar (not a Shape 401)\n")
			r2 := runAttempt(i, "AUTH", ccKey, pool, *warmup, account)
			results = append(results, r2)
			printAttempt(r2)
		}
	}

	printSummary(results, *n)
}

func runAttempt(idx int, mode, ccKey string, pool *cookies.FileCookiePool, warmup bool, account *storage.Account) attemptResult {
	r := attemptResult{idx: idx, mode: mode}
	fp := browserProfiles[rand.Intn(len(browserProfiles))]
	r.profile = shortUA(fp.UA)

	// 1. Harvest Shape via production ClearCaptcha path.
	hStart := time.Now()
	cfg := checkout.ShapeAPIConfig{
		APIKey:     ccKey,
		UserAgent:  fp.UA,
		Timeout:    30,
		ProductURL: fmt.Sprintf("https://www.target.com/p/A-%s", SKU),
		Title:      "Target : Expect More. Pay Less.",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	shapeRes, err := checkout.GetShapeHeaders(ctx, cfg, PROXY, 2)
	r.harvestMs = time.Since(hStart).Milliseconds()
	if err != nil {
		r.verdict = "HARVEST-FAIL"
		r.harvestErr = err
		return r
	}

	// 2. Store + 3. pull back through production pool (round-trip mirrors task
	// flow: harvester deposits, task pulls).
	shapeData := make(map[string]interface{}, len(shapeRes.ShapeHeaders))
	for k, v := range shapeRes.ShapeHeaders {
		shapeData[k] = v
	}
	ip, port, user, pass, _ := eproxy.ParseProxy(PROXY)
	poolEntry := &cookies.Cookie{
		ID:                 uuid.New().String(),
		ShapeData:          shapeData,
		HeaderSets:         []map[string]string{shapeRes.ShapeHeaders},
		CapturedDeviceInfo: shapeRes.DeviceInfo,
		Proxy:              &cookies.ProxyData{Host: ip, Port: port, Username: user, Password: pass},
		Metadata: cookies.CookieMetadata{
			Source:         "shape-api",
			BrowserProfile: "clearcaptcha",
			QualityScore:   0.95,
			IsActive:       true,
			CreatedAt:      time.Now().UnixMilli(),
			ExpiresAt:      time.Now().Add(4 * time.Hour).UnixMilli(),
		},
	}
	if err := pool.StoreCookie(poolEntry); err != nil {
		r.verdict = "POOL-STORE-FAIL"
		r.atcErr = err
		return r
	}
	pulled, err := pool.GetBestCookieBySource("shape-api")
	if err != nil || pulled == nil {
		r.verdict = "POOL-PULL-FAIL"
		r.atcErr = err
		return r
	}
	shapeHeaders := map[string]string{}
	for k, v := range pulled.ShapeData {
		if s, ok := v.(string); ok {
			shapeHeaders[k] = s
		}
	}

	// 4. Build TLS client with bogdanfinn matching Eclipse's makeRequestTLS.
	proxyURL, err := eproxy.ConvertToHTTPFormat(PROXY)
	if err != nil {
		r.verdict = "PROXY-CFG-FAIL"
		r.atcErr = err
		return r
	}
	tlsClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(),
		tls_client.WithTimeoutSeconds(30),
		tls_client.WithClientProfile(fp.Profile),
		tls_client.WithNotFollowRedirects(),
		tls_client.WithProxyUrl(proxyURL),
	)
	if err != nil {
		r.verdict = "TLS-INIT-FAIL"
		r.atcErr = err
		return r
	}

	// 4a. Warmup: GET target.com to harvest Akamai's session cookies (_abck,
	// bm_sz, ak_bmsc, ...). This is how a real Chrome session would arrive at
	// ATC. Cookies are kept locally and applied to the subsequent ATC POST.
	warmupCookies := map[string]string{}
	if warmup {
		wStart := time.Now()
		homeReq, _ := fhttp.NewRequest("GET", HOME_URL, nil)
		applyBrowserHeaders(homeReq, fp)
		homeReq.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
		homeReq.Header.Set("Sec-Fetch-Dest", "document")
		homeReq.Header.Set("Sec-Fetch-Mode", "navigate")
		homeReq.Header.Set("Sec-Fetch-Site", "none")
		homeReq.Header.Set("Sec-Fetch-User", "?1")
		homeReq.Header.Set("Upgrade-Insecure-Requests", "1")
		homeResp, werr := tlsClient.Do(homeReq)
		r.warmupMs = time.Since(wStart).Milliseconds()
		if werr == nil {
			for _, c := range homeResp.Cookies() {
				warmupCookies[c.Name] = c.Value
			}
			io.Copy(io.Discard, homeResp.Body)
			homeResp.Body.Close()
		}
	}

	// 5. Build ATC request. Header set + ordering mirrors makeRequestTLS.
	bodyJSON, _ := json.Marshal(map[string]interface{}{
		"cart_type": "REGULAR",
		"cart_item": map[string]interface{}{
			"tcin":            SKU,
			"quantity":        QTY,
			"item_channel_id": "10",
		},
		"channel_id":       "10",
		"shopping_context": "DIGITAL",
	})
	req, err := fhttp.NewRequest("POST", ATC_URL, bytes.NewBuffer(bodyJSON))
	if err != nil {
		r.verdict = "REQ-BUILD-FAIL"
		r.atcErr = err
		return r
	}
	applyBrowserHeaders(req, fp)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://www.target.com")
	req.Header.Set("Referer", "https://www.target.com/")
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-site", "same-site")
	req.Header.Set("x-application-name", "web")
	for k, v := range shapeHeaders {
		lk := strings.ToLower(k)
		if lk == "user-agent" || strings.HasPrefix(lk, "sec-fetch-") || strings.HasPrefix(lk, "sec-ch-") {
			continue
		}
		req.Header.Set(k, v)
	}

	// Cookie header:
	//   GUEST = warmup-set Akamai cookies only (or none if warmup off).
	//   AUTH  = account's full cookie jar with the Shape-owned cookies overlaid
	//           by the warmup-set freshest values.
	cookieHeader := buildCookieHeader(mode, account, warmupCookies)
	if cookieHeader != "" {
		req.Header.Set("Cookie", cookieHeader)
	}

	// 6. Fire.
	aStart := time.Now()
	resp, err := tlsClient.Do(req)
	r.atcMs = time.Since(aStart).Milliseconds()
	if err != nil {
		r.verdict = "PROXY-ERR"
		r.atcErr = err
		return r
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	r.status = resp.StatusCode
	r.bodySnippet = trimBody(string(bodyBytes), 300)

	// 7. Classify.
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		r.verdict = "GOOD"
		return r
	}
	var errResp struct {
		ErrorCode string `json:"errorCode"`
		ErrorKey  string `json:"errorKey"`
	}
	_ = json.Unmarshal(bodyBytes, &errResp)
	r.errCode = errResp.ErrorCode
	r.errKey = errResp.ErrorKey
	switch {
	case errResp.ErrorCode == "T83072242" || errResp.ErrorKey == "_ERR_AUTH_DENIED":
		r.verdict = "SHAPE-BLOCKED-401"
	case resp.StatusCode == 429:
		r.verdict = "RATE-LIMITED-429"
	case resp.StatusCode == 424:
		r.verdict = "OOS-424"
	case resp.StatusCode == 401:
		r.verdict = "OTHER-401"
	default:
		r.verdict = fmt.Sprintf("HTTP-%d", resp.StatusCode)
	}
	return r
}

func applyBrowserHeaders(req *fhttp.Request, fp profileEntry) {
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("sec-ch-ua", fp.SecChUa)
	req.Header.Set("sec-ch-ua-mobile", "?0")
	req.Header.Set("sec-ch-ua-platform", `"`+fp.Platform+`"`)
	req.Header.Set("User-Agent", fp.UA)
}

func buildCookieHeader(mode string, account *storage.Account, warmup map[string]string) string {
	// GUEST: only the cookies Target set on us during warmup. No JWTs.
	if mode == "GUEST" {
		if len(warmup) == 0 {
			return ""
		}
		var parts []string
		for k, v := range warmup {
			parts = append(parts, fmt.Sprintf("%s=%s", k, v))
		}
		sort.Strings(parts)
		return strings.Join(parts, "; ")
	}
	// AUTH: account jar (auth + AllCookies) with shape-owned cookies overlaid
	// from this attempt's warmup so we use the freshest Shape session vs the
	// stale ones baked into the account file from login time.
	if account == nil {
		return ""
	}
	overlay := map[string]string{}
	for name, val := range warmup {
		if shapeOwnedCookies[name] && val != "" {
			overlay[name] = val
		}
	}
	if len(overlay) > 0 {
		return account.BuildCookieHeaderWithOverlay(overlay)
	}
	return account.BuildFullCookieHeader()
}

func loadAccount(path string) (*storage.Account, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var a storage.Account
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

func printAttempt(r attemptResult) {
	tag := r.verdict
	switch r.verdict {
	case "GOOD":
		tag = "✓ GOOD"
	case "SHAPE-BLOCKED-401":
		tag = "✗ SHAPE-401"
	}
	fmt.Printf("[%02d %s] harvest=%4dms warmup=%4dms atc=%4dms  http=%d  %-18s  %s\n",
		r.idx, r.mode, r.harvestMs, r.warmupMs, r.atcMs, r.status, tag, r.profile)
	if r.errCode != "" || r.errKey != "" {
		fmt.Printf("     err: code=%s key=%s\n", r.errCode, r.errKey)
	}
	if r.verdict != "GOOD" && r.bodySnippet != "" {
		fmt.Printf("     body: %s\n", r.bodySnippet)
	}
	if r.harvestErr != nil {
		fmt.Printf("     harvest_err: %v\n", r.harvestErr)
	}
	if r.atcErr != nil {
		fmt.Printf("     atc_err: %v\n", r.atcErr)
	}
}

func printSummary(results []attemptResult, attempts int) {
	guest := []attemptResult{}
	auth := []attemptResult{}
	for _, r := range results {
		if r.mode == "AUTH" {
			auth = append(auth, r)
		} else {
			guest = append(guest, r)
		}
	}

	fmt.Println()
	fmt.Println("================================================================================")
	fmt.Printf("SUMMARY  (%d attempts, %d total runs incl. auth fallback)\n", attempts, len(results))
	fmt.Println("================================================================================")
	if len(guest) > 0 {
		printModeSummary("GUEST", guest)
	}
	if len(auth) > 0 {
		printModeSummary("AUTH ", auth)
	}
	fmt.Printf("\nEstimated ClearCaptcha cost: $%.3f  (@ $0.006/solve x %d harvests)\n",
		float64(len(results))*0.006, len(results))
}

func printModeSummary(label string, results []attemptResult) {
	counts := map[string]int{}
	var hSum, aSum int64
	var hN, aN int64
	for _, r := range results {
		counts[r.verdict]++
		if r.harvestMs > 0 {
			hSum += r.harvestMs
			hN++
		}
		if r.atcMs > 0 {
			aSum += r.atcMs
			aN++
		}
	}
	n := len(results)
	fmt.Printf("\n[%s]  n=%d  avg_harvest=%dms  avg_atc=%dms\n", label, n,
		div(hSum, hN), div(aSum, aN))
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return counts[keys[i]] > counts[keys[j]] })
	for _, k := range keys {
		c := counts[k]
		fmt.Printf("  %-20s %3d  (%.0f%%)\n", k, c, 100*float64(c)/float64(n))
	}
}

func div(a, b int64) int64 {
	if b == 0 {
		return 0
	}
	return a / b
}

func shortUA(ua string) string {
	// Trim to the Chrome-version identifier for compact log lines.
	if i := strings.Index(ua, "Chrome/"); i >= 0 {
		end := i + 7
		for end < len(ua) && (ua[end] == '.' || (ua[end] >= '0' && ua[end] <= '9')) {
			end++
		}
		platform := "Win"
		if strings.Contains(ua, "Macintosh") {
			platform = "Mac"
		}
		return platform + " " + ua[i:end]
	}
	if len(ua) > 30 {
		return ua[:30]
	}
	return ua
}

func trimBody(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) > max {
		return s[:max] + "..."
	}
	return s
}

func fail(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "FATAL: "+format+"\n", args...)
	os.Exit(1)
}
