package controller

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"eclipse-gui/internal/checkout"
	"eclipse-gui/internal/cookies"
	"eclipse-gui/internal/proxy"
	"eclipse-gui/internal/server"
	"eclipse-gui/internal/shape"
)

// defaultShapeWorkers is the fallback worker count when BotSettings is missing
// the field. Matches the safe ceiling measured for CC shape_cheap concurrency
// (see internal/login/request_login.go:202).
const defaultShapeWorkers = 6

// atcTargetURL is the Shape-protected ATC endpoint the sidecar fires an XHR to
// in order to compute Shape headers bound to that URL.
const atcTargetURL = "https://carts.target.com/web_checkouts/v1/cart_items?field_groups=CART%2CCART_ITEMS%2CSUMMARY&key=YOUR_API_KEY_HERE"

// sidecarChromeUA is the User-Agent the sidecar's Chrome instance presents.
const sidecarChromeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36"

// sidecarSecChUa is the sec-ch-ua brand string for Chrome 136.
const sidecarSecChUa = `"Chromium";v="136", "Google Chrome";v="136", "Not.A/Brand";v="99"`

// busyRetryDelay is how long a worker sleeps before retrying CC after a
// "Generator is busy" response. Mirrors login flow's request_login.go:1013.
const busyRetryDelay = 2 * time.Second

// APIHarvester runs N parallel worker goroutines that pre-generate Shape
// headers and store them in the cookie pool. Workers use the local shape
// sidecar (eclipse_rt.exe) when it is ready; otherwise they fall back to
// ClearCaptcha shape_cheap.
//
// Concurrency model — same pattern as runMassOTPLogin + maxConcurrentShapeCalls
// in the login flow:
//   - N workers (BotSettings.ShapeAPIHarvesterWorkers, default 6) run in parallel
//   - Each worker has its own loop body: pool-cap check -> proxy pick -> solve -> store
//   - "Generator is busy" is a CC concurrency-gate signal, NOT a real error;
//     workers sleep 2s and retry without counting toward consecutiveErrors
//   - Real errors increment consecutiveErrors (shared atomic) and trigger exp backoff
//   - inFlight (atomic) tracks how many workers are currently inside a solve call —
//     printed on every solve so the console shows live concurrency utilization
type APIHarvester struct {
	mu      sync.Mutex
	running bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	// Dependencies
	manager      *GUIManager
	serverClient *server.ServerClient
	sidecar      *shape.Sidecar // non-nil = prefer sidecar over CC

	// Runtime state
	proxyAddrs []string
	proxyIndex int
	proxyMu    sync.Mutex

	// Metrics
	totalGenerated  int64
	totalErrors     int64
	totalBusyRetry  int64        // CC "Generator is busy" responses (does not count as totalErrors)
	inFlight        int64        // workers currently inside a solve HTTP call
	consecutiveErrs int64        // shared across workers — drives global backoff
	lastGenAt       atomic.Value // time.Time
}

// NewAPIHarvester creates a new API harvester with the given dependencies.
// sidecar may be nil; when non-nil and IsReady() the workers use it instead of CC.
func NewAPIHarvester(manager *GUIManager, serverClient *server.ServerClient, proxies []string, sidecar *shape.Sidecar) *APIHarvester {
	h := &APIHarvester{
		manager:      manager,
		serverClient: serverClient,
		sidecar:      sidecar,
		proxyAddrs:   proxies,
	}
	h.lastGenAt.Store(time.Time{})
	return h
}

// Start kicks off the worker pool. Returns immediately — actual worker spawning
// runs in a goroutine so the caller (controller/manager.go) can release its
// gm.mu lock before we try to read BotSettings via GetBotSettings (which would
// otherwise re-acquire gm.mu and deadlock).
//
// Owns the context lifecycle — caller just passes a parent context.
func (h *APIHarvester) Start(parentCtx context.Context) {
	h.mu.Lock()
	if h.running {
		h.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parentCtx)
	h.cancel = cancel
	h.running = true
	h.mu.Unlock()

	// Defer the BotSettings read + worker spawn into a goroutine. This is the
	// lock-safety contract: caller may hold gm.mu when invoking Start (see
	// manager.go:2231 path under StartHarvester) and Start must not block on
	// any operation that re-enters gm.mu.
	go h.spawnWorkers(ctx)
}

// spawnWorkers reads the configured worker count and launches N harvestWorker
// goroutines. Runs as a goroutine off Start(); not tracked in h.wg because it
// finishes in microseconds and Stop() only needs to wait on the actual workers.
func (h *APIHarvester) spawnWorkers(ctx context.Context) {
	workers := defaultShapeWorkers
	if h.manager != nil {
		if s := h.manager.GetBotSettings(); s != nil && s.ShapeAPIHarvesterWorkers > 0 {
			workers = s.ShapeAPIHarvesterWorkers
		}
	}

	mode := "CC shape_cheap"
	if h.sidecar != nil && h.sidecar.IsReady() {
		mode = "local sidecar"
	}
	h.manager.AddGlobalLog(fmt.Sprintf("[API Harvester] Starting %d concurrent workers (%s)", workers, mode))

	for i := 1; i <= workers; i++ {
		h.wg.Add(1)
		go h.harvestWorker(ctx, i, workers)
	}
}

// Stop gracefully shuts down all worker goroutines.
// Bounded at 5 seconds — if a goroutine is stuck in a non-cancellable HTTP call,
// we log a warning and return anyway.
func (h *APIHarvester) Stop() {
	h.mu.Lock()
	if !h.running {
		h.mu.Unlock()
		return
	}
	h.running = false
	cancel := h.cancel
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		h.manager.AddGlobalLog("[API Harvester] Stop timeout — goroutines may still be running (will exit with process)")
	}
}

// IsRunning returns whether the harvester is active.
func (h *APIHarvester) IsRunning() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.running
}

// GetStats returns metrics for UI display.
func (h *APIHarvester) GetStats() map[string]interface{} {
	lastGen, _ := h.lastGenAt.Load().(time.Time)

	return map[string]interface{}{
		"totalGenerated": atomic.LoadInt64(&h.totalGenerated),
		"totalErrors":    atomic.LoadInt64(&h.totalErrors),
		"totalBusyRetry": atomic.LoadInt64(&h.totalBusyRetry),
		"inFlight":       atomic.LoadInt64(&h.inFlight),
		"lastGenAt":      lastGen,
		"running":        h.IsRunning(),
	}
}

func (h *APIHarvester) nextProxy() string {
	h.proxyMu.Lock()
	defer h.proxyMu.Unlock()
	if len(h.proxyAddrs) == 0 {
		return ""
	}
	p := h.proxyAddrs[h.proxyIndex%len(h.proxyAddrs)]
	h.proxyIndex++
	return p
}

// getCookieLimit returns the pool cap from Harvester Settings (MaxCookies).
// The sidecar harvester doesn't use a paid external API so there is no
// server-side limit to enforce — the local setting is the sole authority.
func (h *APIHarvester) getCookieLimit() int {
	if h.manager != nil {
		if s := h.manager.GetBotSettings(); s != nil && s.MaxCookies >= 1 {
			return s.MaxCookies
		}
	}
	return 50
}

// harvestWorker is the per-goroutine harvest loop. N of these run in parallel.
// The pool-cap check, proxy round-robin, and error counters are shared via
// h.proxyMu, atomics, and h.manager.cookiePool — so workers coordinate on
// shared state but each owns its CC call lifecycle.
func (h *APIHarvester) harvestWorker(ctx context.Context, workerID, totalWorkers int) {
	defer h.wg.Done()
	tag := fmt.Sprintf("[API Harvester #%d/%d]", workerID, totalWorkers)
	h.manager.AddGlobalLog(fmt.Sprintf("%s worker started", tag))

	// One-shot diagnostic: print which pool cap won. Only worker #1 emits to
	// avoid log spam (all workers would print identical values).
	if workerID == 1 {
		h.manager.AddGlobalLog(fmt.Sprintf(
			"%s pool cap: max=%d (from Harvester Settings)",
			tag, h.getCookieLimit(),
		))
	}

	for {
		select {
		case <-ctx.Done():
			h.manager.AddGlobalLog(fmt.Sprintf("%s worker stopped", tag))
			return
		default:
		}

		if h.serverClient != nil && !h.serverClient.IsModuleEnabled("api_harvester") {
			h.manager.AddGlobalLog(fmt.Sprintf("%s module disabled by server, stopping", tag))
			return
		}

		// Pool-cap gate. Uses the user's MaxCookies setting (from Harvester
		// Settings modal), not the server-controlled limit. When pool is at
		// cap, sleep 30s and re-check — this is the "stop generating once cap
		// is hit; resume when consumed below cap" behavior.
		poolStats, err := h.manager.cookiePool.GetPoolStats()
		if err != nil {
			h.manager.AddGlobalLog(fmt.Sprintf("%s pool stats error: %v", tag, err))
			sleepWithContext(ctx, 10*time.Second)
			continue
		}
		cookieLimit := h.getCookieLimit()
		if poolStats.Active >= cookieLimit {
			// Pool full — back off. All workers will hit this and stagger their
			// 30s wakes naturally because they started at slightly different times.
			sleepWithContext(ctx, 30*time.Second)
			continue
		}

		// API key is only needed for the CC path — skip the fetch when the
		// sidecar is available so we don't stall if the key isn't provisioned.
		apiKey := ""
		if h.sidecar == nil || !h.sidecar.IsReady() {
			if h.serverClient != nil {
				var ok bool
				apiKey, ok = h.serverClient.GetShapeAPIKey()
				if !ok || apiKey == "" {
					h.manager.AddGlobalLog(fmt.Sprintf("%s API key not available, waiting...", tag))
					sleepWithContext(ctx, 10*time.Second)
					continue
				}
			}
		}

		proxyAddr := h.nextProxy()
		if proxyAddr == "" {
			h.manager.AddGlobalLog(fmt.Sprintf("%s no proxies available", tag))
			sleepWithContext(ctx, 10*time.Second)
			continue
		}

		if h.sidecar != nil && h.sidecar.IsReady() {
			// ── SIDECAR PATH ──────────────────────────────────────────────────
			// 1. Fetch Shape bootstrap JS via proxy (builds seed URL + nonce).
			// 2. Ask the local Chrome sidecar to generate x-gyjwza5z-* headers
			//    for the ATC endpoint. Runs against real Windows hardware so
			//    block rate is ~0%.
			inFlight := atomic.AddInt64(&h.inFlight, 1)
			h.manager.AddGlobalLog(fmt.Sprintf("%s -> sidecar ATC (in-flight: %d/%d, pool: %d/%d)",
				tag, inFlight, totalWorkers, poolStats.Active, cookieLimit))

			start := time.Now()
			boot, bootErr := shape.Fetch(ctx, proxyAddr)
			if bootErr != nil {
				atomic.AddInt64(&h.inFlight, -1)
				if ctx.Err() != nil {
					h.manager.AddGlobalLog(fmt.Sprintf("%s worker stopped (context cancelled)", tag))
					return
				}
				atomic.AddInt64(&h.totalErrors, 1)
				cErrs := atomic.AddInt64(&h.consecutiveErrs, 1)
				backoff := time.Duration(5<<uint(min64(cErrs-1, 3))) * time.Second
				if backoff > 60*time.Second {
					backoff = 60 * time.Second
				}
				h.manager.AddGlobalLog(fmt.Sprintf("%s bootstrap fetch error: %v (backoff %s)", tag, bootErr, backoff))
				sleepWithContext(ctx, backoff)
				continue
			}

			hdrs, _, err := h.sidecar.GenerateHeaders(ctx, boot.BootText, boot.SeedJsText, boot.Nonce, atcTargetURL)
			elapsed := time.Since(start)
			atomic.AddInt64(&h.inFlight, -1)

			if err != nil {
				if ctx.Err() != nil {
					h.manager.AddGlobalLog(fmt.Sprintf("%s worker stopped (context cancelled mid-solve)", tag))
					return
				}
				atomic.AddInt64(&h.totalErrors, 1)
				cErrs := atomic.AddInt64(&h.consecutiveErrs, 1)
				backoff := time.Duration(5<<uint(min64(cErrs-1, 3))) * time.Second
				if backoff > 60*time.Second {
					backoff = 60 * time.Second
				}
				if cErrs >= 3 {
					h.manager.AddGlobalLog(fmt.Sprintf("%s 3 consecutive errors (shared), backing off 30s...", tag))
					atomic.StoreInt64(&h.consecutiveErrs, 0)
					backoff = 30 * time.Second
				}
				h.manager.AddGlobalLog(fmt.Sprintf("%s sidecar error after %.1fs: %v (backoff %s)",
					tag, elapsed.Seconds(), err, backoff))
				sleepWithContext(ctx, backoff)
				continue
			}

			atomic.StoreInt64(&h.consecutiveErrs, 0)
			cookie := h.buildSidecarCookie(hdrs, proxyAddr)
			if err := h.manager.cookiePool.StoreCookie(cookie); err != nil {
				h.manager.AddGlobalLog(fmt.Sprintf("%s failed to store cookie: %v", tag, err))
				continue
			}
			atomic.AddInt64(&h.totalGenerated, 1)
			h.lastGenAt.Store(time.Now())
			h.manager.enforcePoolLimits()
			h.manager.emitCookieCountUpdate()
			h.manager.AddGlobalLog(fmt.Sprintf("%s cookie stored via sidecar (pool: %d/%d, took %.1fs, headers: %d, total: %d)",
				tag, poolStats.Active+1, cookieLimit, elapsed.Seconds(), len(hdrs),
				atomic.LoadInt64(&h.totalGenerated)))
			delay := calculateDelay(poolStats.Active+1, cookieLimit) / time.Duration(totalWorkers)
			if delay < 100*time.Millisecond {
				delay = 100 * time.Millisecond
			}
			sleepWithContext(ctx, delay)

		} else {
			// ── CC PATH (ClearCaptcha shape_cheap) ────────────────────────────
			config := checkout.ShapeAPIConfig{
				APIKey:    apiKey,
				UserAgent: checkout.DefaultUA,
				Timeout:   checkout.DefaultTimeout,
				Title:     "Target : Expect More. Pay Less.",
			}

			// Enter CC call — bump inFlight counter so the log line shows how many
			// workers are currently solving simultaneously.
			inFlight := atomic.AddInt64(&h.inFlight, 1)
			h.manager.AddGlobalLog(fmt.Sprintf("%s -> CC shape_cheap (in-flight: %d/%d, pool: %d/%d)",
				tag, inFlight, totalWorkers, poolStats.Active, cookieLimit))

			start := time.Now()
			result, err := checkout.GetShapeHeaders(ctx, config, proxyAddr, 2)
			elapsed := time.Since(start)
			atomic.AddInt64(&h.inFlight, -1)

			// Shutdown signal — context was cancelled mid-CC-call. Exit silently;
			// these aren't real errors and shouldn't trigger the error-backoff path
			// or pollute the console with N "context canceled" lines on Stop().
			if err != nil && ctx.Err() != nil {
				h.manager.AddGlobalLog(fmt.Sprintf("%s worker stopped (context cancelled mid-call)", tag))
				return
			}

			// "Generator is busy" = CC's own concurrency-gate response, NOT a real
			// error. Don't count toward consecutiveErrors. Sleep 2s and retry.
			if err != nil && strings.Contains(err.Error(), "Generator is busy") {
				atomic.AddInt64(&h.totalBusyRetry, 1)
				h.manager.AddGlobalLog(fmt.Sprintf("%s CC BUSY after %.1fs — waiting %s and retrying...",
					tag, elapsed.Seconds(), busyRetryDelay))
				sleepWithContext(ctx, busyRetryDelay)
				continue
			}

			if err != nil {
				atomic.AddInt64(&h.totalErrors, 1)
				cErrs := atomic.AddInt64(&h.consecutiveErrs, 1)
				backoff := time.Duration(5<<uint(min64(cErrs-1, 3))) * time.Second
				if backoff > 60*time.Second {
					backoff = 60 * time.Second
				}
				if cErrs >= 3 {
					h.manager.AddGlobalLog(fmt.Sprintf("%s 3 consecutive errors (shared), backing off 30s...", tag))
					atomic.StoreInt64(&h.consecutiveErrs, 0)
					backoff = 30 * time.Second
				}
				h.manager.AddGlobalLog(fmt.Sprintf("%s error after %.1fs: %v (backoff %s)",
					tag, elapsed.Seconds(), err, backoff))
				sleepWithContext(ctx, backoff)
				continue
			}

			atomic.StoreInt64(&h.consecutiveErrs, 0)
			cookie := h.buildCookie(result, proxyAddr)
			if err := h.manager.cookiePool.StoreCookie(cookie); err != nil {
				h.manager.AddGlobalLog(fmt.Sprintf("%s failed to store cookie: %v", tag, err))
				continue
			}
			atomic.AddInt64(&h.totalGenerated, 1)
			h.lastGenAt.Store(time.Now())
			h.manager.enforcePoolLimits()
			h.manager.emitCookieCountUpdate()
			h.manager.AddGlobalLog(fmt.Sprintf("%s cookie stored (pool: %d/%d, took %.1fs, headers: %d, total: %d)",
				tag, poolStats.Active+1, cookieLimit, elapsed.Seconds(), len(result.ShapeHeaders),
				atomic.LoadInt64(&h.totalGenerated)))
			delay := calculateDelay(poolStats.Active+1, cookieLimit) / time.Duration(totalWorkers)
			if delay < 100*time.Millisecond {
				delay = 100 * time.Millisecond
			}
			sleepWithContext(ctx, delay)
		}
	}
}

func (h *APIHarvester) buildCookie(result *checkout.ShapeAPIResult, proxyAddr string) *cookies.Cookie {
	shapeData := make(map[string]interface{}, len(result.ShapeHeaders))
	for k, v := range result.ShapeHeaders {
		shapeData[k] = v
	}

	var proxyData *cookies.ProxyData
	ip, port, user, pass, err := proxy.ParseProxy(proxyAddr)
	if err == nil {
		proxyData = &cookies.ProxyData{Host: ip, Port: port, Username: user, Password: pass}
	}

	var fingerprint *cookies.FingerprintData
	if len(result.BrowserHeaders) > 0 {
		// Override locale headers — ClearCaptcha returns random locales (zh-CN, ru-RU, etc.)
		// which cause Target to block checkout requests from US proxies due to locale mismatch.
		headers := make(map[string]string, len(result.BrowserHeaders))
		for k, v := range result.BrowserHeaders {
			headers[k] = v
		}
		headers["accept-language"] = "en-US,en;q=0.9"

		fingerprint = &cookies.FingerprintData{
			UserAgent: result.BrowserHeaders["user-agent"],
			Headers:   headers,
			Navigator: cookies.NavigatorData{
				SecChUa:         result.BrowserHeaders["sec-ch-ua"],
				SecChUaPlatform: result.BrowserHeaders["sec-ch-ua-platform"],
			},
		}
	}

	var capturedDeviceInfo map[string]interface{}
	if result.DeviceInfo != nil {
		capturedDeviceInfo = result.DeviceInfo
	}

	return &cookies.Cookie{
		ID:                 uuid.New().String(),
		ShapeData:          shapeData,
		HeaderSets:         []map[string]string{result.ShapeHeaders},
		CapturedDeviceInfo: capturedDeviceInfo,
		Fingerprint:        fingerprint,
		Proxy:              proxyData,
		Metadata: cookies.CookieMetadata{
			CreatedAt: time.Now().UnixMilli(),
			// Shape API cookies are kept for 12h regardless of the global
			// Cookie Expiry setting in Harvester Settings — see ShapeAPISourceTag
			// special-case in file_pool.go cleanup. This is the contract the
			// rest of the bot relies on for shape-api pool entries.
			ExpiresAt:      time.Now().Add(12 * time.Hour).UnixMilli(),
			QualityScore:   0.95,
			Source:         "shape-api",
			BrowserProfile: "clearcaptcha",
			IsActive:       true,
		},
	}
}

// buildSidecarCookie builds a cookie pool entry from Shape headers generated by
// the local Chrome sidecar. Uses Chrome 136 fingerprint data since that is what
// the sidecar's headless Chrome instance presents to Target's Shape WASM.
// Source is kept "shape-api" so the pool's 12h TTL exemption applies (same as CC).
func (h *APIHarvester) buildSidecarCookie(shapeHeaders map[string]string, proxyAddr string) *cookies.Cookie {
	shapeData := make(map[string]interface{}, len(shapeHeaders))
	for k, v := range shapeHeaders {
		shapeData[k] = v
	}

	var proxyData *cookies.ProxyData
	ip, port, user, pass, err := proxy.ParseProxy(proxyAddr)
	if err == nil {
		proxyData = &cookies.ProxyData{Host: ip, Port: port, Username: user, Password: pass}
	}

	fingerprint := &cookies.FingerprintData{
		UserAgent: sidecarChromeUA,
		Headers: map[string]string{
			"user-agent":         sidecarChromeUA,
			"sec-ch-ua":          sidecarSecChUa,
			"sec-ch-ua-platform": `"Windows"`,
			"accept-language":    "en-US,en;q=0.9",
		},
		Navigator: cookies.NavigatorData{
			Platform:            "Win32",
			Language:            "en-US",
			Languages:           []string{"en-US", "en"},
			HardwareConcurrency: 8,
			DeviceMemory:        8,
			SecChUa:             sidecarSecChUa,
			SecChUaPlatform:     `"Windows"`,
		},
	}

	return &cookies.Cookie{
		ID:          uuid.New().String(),
		ShapeData:   shapeData,
		HeaderSets:  []map[string]string{shapeHeaders},
		Fingerprint: fingerprint,
		Proxy:       proxyData,
		Metadata: cookies.CookieMetadata{
			CreatedAt:      time.Now().UnixMilli(),
			ExpiresAt:      time.Now().Add(12 * time.Hour).UnixMilli(),
			QualityScore:   1.0,
			Source:         "shape-api",
			BrowserProfile: "chrome136",
			IsActive:       true,
		},
	}
}

func calculateDelay(currentCount, maxCount int) time.Duration {
	if maxCount <= 0 {
		maxCount = 50
	}
	ratio := float64(currentCount) / float64(maxCount)
	switch {
	case ratio >= 0.95:
		return 60 * time.Second
	case ratio >= 0.80:
		return 30 * time.Second
	case ratio >= 0.50:
		return 15 * time.Second
	default:
		return 3 * time.Second
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// min64 returns the smaller of two int64 values. Used for clamping the
// consecutiveErrors-driven backoff exponent at 3 (5<<3 = 40s base).
func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
