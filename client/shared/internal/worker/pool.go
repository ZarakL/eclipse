package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-redis/redis/v8"
	"eclipse/internal/client"
	"eclipse/internal/headers"
	"eclipse/internal/proxy"
	"eclipse/internal/ratelimit"
)

const (
	API_KEY = "YOUR_API_KEY_HERE"
)

// Config holds monitoring configuration
type Config struct {
	StoreID             string
	Latitude            string
	Longitude           string
	State               string
	Zip                 string
	WebhookURL          string
	TargetRPS           float64
	InitialWorkers      int
	MaxWorkers          int
	MinWorkers          int
	EnableScaling       bool
}

// StockResult represents a stock check result
type StockResult struct {
	TCIN        string
	ProductName string
	InStock     bool
	Quantity    float64
	Status      string // Track actual status string (OUT_OF_STOCK, PRE_ORDER_UNSELLABLE, etc.)
	StatusCode  int
	Error       error
}

// FulfillmentResponse matches Target's API response
type FulfillmentResponse struct {
	Data struct {
		Product struct {
			TCIN        string `json:"tcin"`
			Item        struct {
				ProductDescription struct {
					Title string `json:"title"`
				} `json:"product_description"`
			} `json:"item"`
			Fulfillment struct {
				SoldOut                          bool `json:"sold_out"`
				IsOutOfStockInAllStoreLocations bool `json:"is_out_of_stock_in_all_store_locations"`
				ShippingOptions struct {
					AvailabilityStatus         string  `json:"availability_status"`
					AvailableToPromiseQuantity float64 `json:"available_to_promise_quantity"`
				} `json:"shipping_options"`
				StoreOptions []struct {
					LocationAvailableToPromiseQuantity float64 `json:"location_available_to_promise_quantity"`
					OrderPickup                        struct {
						AvailabilityStatus string `json:"availability_status"`
					} `json:"order_pickup"`
				} `json:"store_options"`
			} `json:"fulfillment"`
		} `json:"product"`
	} `json:"data"`
}

// DebugState tracks previous status and quantity for debug SKUs
type DebugState struct {
	Status   string
	Quantity float64
}

// WorkerPool manages a dynamic pool of workers
type WorkerPool struct {
	skuQueue    chan string
	results     chan *StockResult
	tokenJar    *ratelimit.TokenJar
	proxyPool   *proxy.ProxyPool
	profilePool *headers.ProfilePool
	redis       *redis.Client
	config      *Config
	workers     []*Worker
	numWorkers  int32
	wg          sync.WaitGroup
	mu          sync.Mutex
	stopChan    chan struct{}
	ctx         context.Context
	cancel      context.CancelFunc
	skuNames    map[string]string      // Maps TCIN -> custom product name from skus.json
	logFile     *os.File               // Log file for unknown statuses
	lastStates  map[string]*DebugState // Track previous state for debug SKUs
}

// NewWorkerPool creates a new worker pool
func NewWorkerPool(initialWorkers int, tokenJar *ratelimit.TokenJar, proxyPool *proxy.ProxyPool, profilePool *headers.ProfilePool, redisClient *redis.Client, config *Config, logFile *os.File) *WorkerPool {
	ctx, cancel := context.WithCancel(context.Background())

	return &WorkerPool{
		skuQueue:    make(chan string, 1000),
		results:     make(chan *StockResult, 1000),
		tokenJar:    tokenJar,
		proxyPool:   proxyPool,
		profilePool: profilePool,
		redis:       redisClient,
		config:      config,
		workers:     make([]*Worker, 0),
		numWorkers:  int32(initialWorkers),
		stopChan:    make(chan struct{}),
		ctx:         ctx,
		cancel:      cancel,
		skuNames:    make(map[string]string),      // Initialize name mapping
		logFile:     logFile,
		lastStates:  make(map[string]*DebugState), // Initialize debug state tracking
	}
}

// NewWorkerPoolNoRedis creates a worker pool without Redis dependency (for embedded local monitoring)
func NewWorkerPoolNoRedis(initialWorkers int, tokenJar *ratelimit.TokenJar, proxyPool *proxy.ProxyPool, profilePool *headers.ProfilePool, config *Config) *WorkerPool {
	ctx, cancel := context.WithCancel(context.Background())

	return &WorkerPool{
		skuQueue:    make(chan string, 10000),
		results:     make(chan *StockResult, 1000),
		tokenJar:    tokenJar,
		proxyPool:   proxyPool,
		profilePool: profilePool,
		redis:       nil, // NO Redis for embedded monitoring
		config:      config,
		workers:     make([]*Worker, 0),
		numWorkers:  int32(initialWorkers),
		stopChan:    make(chan struct{}),
		ctx:         ctx,
		cancel:      cancel,
		skuNames:    make(map[string]string),
		logFile:     nil, // Optional - no file logging
		lastStates:  make(map[string]*DebugState),
	}
}

// Start starts all workers
func (wp *WorkerPool) Start() {
	wp.mu.Lock()
	defer wp.mu.Unlock()

	for i := 0; i < int(wp.numWorkers); i++ {
		wp.startWorker(i)
	}
}

// startWorker starts a single worker
func (wp *WorkerPool) startWorker(id int) {
	worker := &Worker{
		id:   id,
		pool: wp,
		quit: make(chan struct{}),
	}

	wp.workers = append(wp.workers, worker)
	wp.wg.Add(1)

	go worker.run()
}

// AddWorkers adds N workers to the pool
func (wp *WorkerPool) AddWorkers(count int) {
	wp.mu.Lock()
	defer wp.mu.Unlock()

	currentCount := int(atomic.LoadInt32(&wp.numWorkers))

	for i := 0; i < count; i++ {
		wp.startWorker(currentCount + i)
	}

	atomic.AddInt32(&wp.numWorkers, int32(count))
	fmt.Printf("📈 Scaled UP: Added %d workers (total: %d)\n", count, atomic.LoadInt32(&wp.numWorkers))
}

// RemoveWorkers removes N workers from the pool
func (wp *WorkerPool) RemoveWorkers(count int) {
	wp.mu.Lock()
	defer wp.mu.Unlock()

	if count > len(wp.workers) {
		count = len(wp.workers)
	}

	// Stop last N workers
	for i := 0; i < count; i++ {
		if len(wp.workers) > 0 {
			lastWorker := wp.workers[len(wp.workers)-1]
			close(lastWorker.quit)
			wp.workers = wp.workers[:len(wp.workers)-1]
		}
	}

	atomic.AddInt32(&wp.numWorkers, -int32(count))
	fmt.Printf("📉 Scaled DOWN: Removed %d workers (total: %d)\n", count, atomic.LoadInt32(&wp.numWorkers))
}

// AddSKU adds a SKU to the monitoring queue with its custom name
func (wp *WorkerPool) AddSKU(tcin string, name string) {
	wp.mu.Lock()
	wp.skuNames[tcin] = name // Store the custom name
	wp.mu.Unlock()
	wp.skuQueue <- tcin
}

// Stop stops all workers gracefully
func (wp *WorkerPool) Stop() {
	wp.cancel()
	close(wp.stopChan)

	// Stop all workers
	wp.mu.Lock()
	for _, worker := range wp.workers {
		close(worker.quit)
	}
	wp.mu.Unlock()

	// Wait for all workers to finish
	wp.wg.Wait()

	close(wp.skuQueue)
	close(wp.results)
}

// GetWorkerCount returns the current number of workers
func (wp *WorkerPool) GetWorkerCount() int {
	return int(atomic.LoadInt32(&wp.numWorkers))
}

// Results returns the results channel
func (wp *WorkerPool) Results() <-chan *StockResult {
	return wp.results
}

// Worker represents an individual worker
type Worker struct {
	id   int
	pool *WorkerPool
	quit chan struct{}
}

// run is the main worker loop
func (w *Worker) run() {
	defer w.pool.wg.Done()

	for {
		select {
		case <-w.quit:
			return
		case <-w.pool.ctx.Done():
			return
		case tcin := <-w.pool.skuQueue:
			// Process SKU
			result := w.checkStock(tcin)

			// Send result
			select {
			case w.pool.results <- result:
			case <-w.pool.ctx.Done():
				return
			}

			// Re-queue SKU for next check
			select {
			case w.pool.skuQueue <- tcin:
			case <-w.pool.ctx.Done():
				return
			}
		}
	}
}

// checkStock performs stock check for a TCIN
func (w *Worker) checkStock(tcin string) *StockResult {
	startTime := time.Now()
	fmt.Printf("\n🔍 [Worker-%d] ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n", w.id)
	fmt.Printf("   [Worker-%d] Starting check for TCIN: %s\n", w.id, tcin)

	// Wait for rate limit token
	fmt.Printf("   [Worker-%d] Waiting for rate limit token...\n", w.id)
	if err := w.pool.tokenJar.WaitForToken(); err != nil {
		fmt.Printf("   ❌ [Worker-%d] Rate limit token error: %v\n", w.id, err)
		return &StockResult{
			TCIN:  tcin,
			Error: err,
		}
	}
	fmt.Printf("   ✓ [Worker-%d] Rate limit token acquired\n", w.id)

	// Get proxy with 60-second minimum delay per proxy
	prox := w.pool.proxyPool.GetNextProxy(60 * time.Second)
	if prox == nil {
		fmt.Printf("   ❌ [Worker-%d] No proxies available\n", w.id)
		return &StockResult{
			TCIN:  tcin,
			Error: fmt.Errorf("no proxies available"),
		}
	}
	fmt.Printf("   🌐 [Worker-%d] Using proxy: %s:%s\n", w.id, prox.Host, prox.Port)

	// Build headers using Tonitor profiles
	profile := w.pool.profilePool.GetProfile()
	hdrs := headers.BuildHeaders(profile, tcin, w.pool.config.StoreID, w.pool.config.Latitude, w.pool.config.Longitude, w.pool.config.State, w.pool.config.Zip)
	fmt.Printf("   🎭 [Worker-%d] Browser profile: %s\n", w.id, profile.BrowserType)
	fmt.Printf("   📋 [Worker-%d] Headers built (%d headers)\n", w.id, len(hdrs))

	// Build API URL with is_bot=false
	apiURL := fmt.Sprintf(
		"https://redsky.target.com/redsky_aggregations/v1/web/product_fulfillment_and_variation_hierarchy_v1?key=%s&is_bot=false&required_store_id=%s&store_id=%s&latitude=%s&longitude=%s&state=%s&zip=%s&channel=WEB&tcin=%s&page=%%2Fp%%2FA-%s",
		API_KEY,
		w.pool.config.StoreID,
		w.pool.config.StoreID,
		w.pool.config.Latitude,
		w.pool.config.Longitude,
		w.pool.config.State,
		w.pool.config.Zip,
		tcin,
		tcin,
	)
	fmt.Printf("   🌍 [Worker-%d] API URL: %s\n", w.id, apiURL)

	// Create TLS client
	fmt.Printf("   🔐 [Worker-%d] Creating TLS client...\n", w.id)
	tlsClient, err := client.NewTargetClient(prox.FormatURL(), hdrs)
	if err != nil {
		fmt.Printf("   ❌ [Worker-%d] TLS client creation failed: %v\n", w.id, err)
		return &StockResult{
			TCIN:  tcin,
			Error: err,
		}
	}
	defer tlsClient.Close()
	fmt.Printf("   ✓ [Worker-%d] TLS client ready (Chrome 120 fingerprint)\n", w.id)

	// Make request
	fmt.Printf("   📡 [Worker-%d] Sending request...\n", w.id)
	requestStart := time.Now()
	resp, err := tlsClient.Get(apiURL)
	requestDuration := time.Since(requestStart)
	if err != nil {
		// Connection error - move proxy to cooldown (likely network issue or soft-ban)
		fmt.Printf("   ❌ [Worker-%d] Request failed after %v: %v\n", w.id, requestDuration, err)
		fmt.Printf("   ❄️  [Worker-%d] Moving proxy to cooldown due to connection error\n", w.id)
		w.pool.proxyPool.RemoveProxy(prox)
		return &StockResult{
			TCIN:  tcin,
			Error: err,
		}
	}
	fmt.Printf("   ✓ [Worker-%d] Response received in %v\n", w.id, requestDuration)
	fmt.Printf("   📊 [Worker-%d] Status: %d, Body size: %d bytes\n", w.id, resp.StatusCode, len(resp.Body))

	// Handle 404 - test proxy health with known-good TCIN
	if resp.StatusCode == 404 {
		fmt.Printf("   ⚠️  [Worker-%d] Got 404 response - testing proxy health...\n", w.id)
		if err := proxy.TestProxyHealth(prox, apiURL); err == proxy.ErrProxyBlocked {
			// Known-good TCIN (10805587) also returned 404 → Proxy is soft-banned
			fmt.Printf("   🚫 [Worker-%d] PROXY SOFT-BANNED - moving to cooldown (will restore in 10min)\n", w.id)
			w.pool.proxyPool.RemoveProxy(prox)
			if w.pool.profilePool != nil {
				w.pool.profilePool.ResetProfilePool()
			}
			totalTime := time.Since(startTime)
			fmt.Printf("   ⏱️  [Worker-%d] Total check time: %v\n", w.id, totalTime)
			return &StockResult{
				TCIN:       tcin,
				StatusCode: 404,
				Error:      proxy.ErrProxyBlocked,
			}
		}
		// Health check passed → Original SKU is legitimately OOS or pre-order
		fmt.Printf("   ✓ [Worker-%d] Proxy health OK - product is legitimately OOS/pre-order\n", w.id)
		totalTime := time.Since(startTime)
		fmt.Printf("   📦 [Worker-%d] Result: OUT OF STOCK (Status: 404)\n", w.id)
		fmt.Printf("   ⏱️  [Worker-%d] Total check time: %v\n", w.id, totalTime)
		return &StockResult{
			TCIN:       tcin,
			StatusCode: 404,
			InStock:    false,
			Status:     "OUT_OF_STOCK",
		}
	}

	// Handle 5xx server errors - these indicate potential proxy issues
	if resp.StatusCode >= 500 {
		fmt.Printf("   ⚠️  [Worker-%d] Server error (%d) - moving proxy to cooldown\n", w.id, resp.StatusCode)
		w.pool.proxyPool.RemoveProxy(prox)
		totalTime := time.Since(startTime)
		fmt.Printf("   ⏱️  [Worker-%d] Total check time: %v\n", w.id, totalTime)
		return &StockResult{
			TCIN:       tcin,
			StatusCode: resp.StatusCode,
			Error:      fmt.Errorf("server error %d", resp.StatusCode),
		}
	}

	// Parse response
	fmt.Printf("   🔍 [Worker-%d] Parsing JSON response...\n", w.id)
	var response FulfillmentResponse
	if err := json.Unmarshal(resp.Body, &response); err != nil {
		fmt.Printf("   ❌ [Worker-%d] JSON parse error: %v\n", w.id, err)
		fmt.Printf("   📄 [Worker-%d] Response body preview: %s\n", w.id, string(resp.Body[:min(200, len(resp.Body))]))
		totalTime := time.Since(startTime)
		fmt.Printf("   ⏱️  [Worker-%d] Total check time: %v\n", w.id, totalTime)
		return &StockResult{
			TCIN:       tcin,
			StatusCode: resp.StatusCode,
			Error:      err,
		}
	}

	// Extract fulfillment data
	fulfillment := response.Data.Product.Fulfillment

	// Use custom product name from skus.json
	w.pool.mu.Lock()
	productName := w.pool.skuNames[tcin]
	w.pool.mu.Unlock()

	if productName == "" {
		productName = tcin // Fallback to TCIN if custom name not found
		fmt.Printf("   ⚠️  [Worker-%d] Custom name not found, using TCIN as name\n", w.id)
	} else {
		fmt.Printf("   📝 [Worker-%d] Using custom name: %s\n", w.id, productName)
	}

	// ===== DEBUG LOGGING FOR SKU 95120822 & 1007935778 =====
	if tcin == "95120822" || tcin == "1007935778" {
		shippingStatus := fulfillment.ShippingOptions.AvailabilityStatus
		shippingQty := fulfillment.ShippingOptions.AvailableToPromiseQuantity

		// Check if status or quantity changed
		w.pool.mu.Lock()
		lastState := w.pool.lastStates[tcin]
		changed := false
		changeMsg := ""

		if lastState == nil {
			// First check for this SKU
			changed = true
			changeMsg = "First check"
			w.pool.lastStates[tcin] = &DebugState{
				Status:   shippingStatus,
				Quantity: shippingQty,
			}
		} else if lastState.Status != shippingStatus || lastState.Quantity != shippingQty {
			// Status or quantity changed
			changed = true
			changeMsg = fmt.Sprintf("Status: %s->%s, Qty: %.0f->%.0f",
				lastState.Status, shippingStatus,
				lastState.Quantity, shippingQty)
			lastState.Status = shippingStatus
			lastState.Quantity = shippingQty
		}

		// Log full response if changed
		if changed && w.pool.logFile != nil {
			timestamp := time.Now().Format("2006-01-02 15:04:05")

			// Pretty-print JSON response
			var prettyJSON bytes.Buffer
			json.Indent(&prettyJSON, resp.Body, "", "  ")

			logEntry := fmt.Sprintf("\n[%s] ===== SKU %s FULL RESPONSE (%s) =====\n%s\n===== END RESPONSE =====\n\n",
				timestamp, tcin, changeMsg, prettyJSON.String())

			w.pool.logFile.WriteString(logEntry)
			fmt.Printf("   📋 [Worker-%d] [%s] Logged full response to file (change detected)\n", w.id, tcin)
		}
		w.pool.mu.Unlock()
	}
	// ===== END DEBUG LOGGING =====

	// Extract shipping status FIRST (needed by all returns below)
	shippingStatus := fulfillment.ShippingOptions.AvailabilityStatus
	shippingQty := fulfillment.ShippingOptions.AvailableToPromiseQuantity

	// RULE 1: Check permanent sold-out flag
	if fulfillment.SoldOut {
		totalTime := time.Since(startTime)
		fmt.Printf("   ❌ [Worker-%d] Permanently sold out (sold_out flag)\n", w.id)
		fmt.Printf("   ⏱️  [Worker-%d] Total check time: %v\n", w.id, totalTime)
		return &StockResult{
			TCIN:        tcin,
			ProductName: productName,
			InStock:     false,
			Quantity:    0,
			Status:      shippingStatus,
			StatusCode:  resp.StatusCode,
		}
	}


	// RULE 3: Check shipping - EITHER status OR quantity (additive check)

	// Known status values (for logging purposes)
	knownStatuses := map[string]bool{
		"IN_STOCK":             true,
		"OUT_OF_STOCK":         true,
		"PRE_ORDER_UNSELLABLE": true,
		"PRE_ORDER_SELLABLE":   true,
		"UNAVAILABLE":          true,
		"NOT_SOLD_IN_STORE":    true,
	}

	// Log unknown shipping statuses for discovery
	if !knownStatuses[shippingStatus] && shippingStatus != "" {
		logMsg := fmt.Sprintf("   ⚠️  [Worker-%d] [%s] UNKNOWN SHIPPING STATUS: '%s' (qty=%.0f) - Add to monitor!\n",
			w.id, tcin, shippingStatus, shippingQty)
		fmt.Print(logMsg)

		// Write to log file with timestamp
		if w.pool.logFile != nil {
			timestamp := time.Now().Format("2006-01-02 15:04:05")
			logEntry := fmt.Sprintf("[%s] SKU=%s | UNKNOWN SHIPPING STATUS: '%s' | qty=%.0f\n",
				timestamp, tcin, shippingStatus, shippingQty)
			w.pool.logFile.WriteString(logEntry)
		}
	}

	fmt.Printf("   📊 [Worker-%d] Parsed results:\n", w.id)
	fmt.Printf("      - Availability Status: %s\n", shippingStatus)
	fmt.Printf("      - Quantity: %.0f\n", shippingQty)

	// Check shipping: known in-stock statuses only (qty alone is not reliable)
	if shippingStatus == "IN_STOCK" || shippingStatus == "PRE_ORDER_SELLABLE" {
		totalTime := time.Since(startTime)
		fmt.Printf("   🚨 [Worker-%d] *** IN STOCK DETECTED VIA SHIPPING *** (Status: %s, Qty: %.0f)\n", w.id, shippingStatus, shippingQty)
		fmt.Printf("   ⏱️  [Worker-%d] Total check time: %v\n", w.id, totalTime)
		return &StockResult{
			TCIN:        tcin,
			ProductName: productName,
			InStock:     true,
			Quantity:    shippingQty,
			Status:      shippingStatus,
			StatusCode:  resp.StatusCode,
		}
	}


	// Default: out of stock
	totalTime := time.Since(startTime)
	fmt.Printf("   ❌ [Worker-%d] Out of stock (no shipping available)\n", w.id)
	fmt.Printf("   ⏱️  [Worker-%d] Total check time: %v\n", w.id, totalTime)
	return &StockResult{
		TCIN:        tcin,
		ProductName: productName,
		InStock:     false,
		Quantity:    0,
		Status:      shippingStatus,
		StatusCode:  resp.StatusCode,
	}
}

// Scaler manages adaptive worker scaling
type Scaler struct {
	pool          *WorkerPool
	targetRPS     float64
	ticker        *time.Ticker
	stopChan      chan struct{}
}

// NewScaler creates a new auto-scaler
func NewScaler(pool *WorkerPool, targetRPS float64) *Scaler {
	return &Scaler{
		pool:      pool,
		targetRPS: targetRPS,
		stopChan:  make(chan struct{}),
	}
}

// Start starts the auto-scaling loop
func (s *Scaler) Start() {
	s.ticker = time.NewTicker(10 * time.Second)

	go func() {
		for {
			select {
			case <-s.ticker.C:
				s.evaluateAndScale()
			case <-s.stopChan:
				return
			}
		}
	}()
}

// evaluateAndScale checks RPS and adjusts worker count
func (s *Scaler) evaluateAndScale() {
	actualRPS := s.pool.tokenJar.GetActualRPS()
	currentWorkers := s.pool.GetWorkerCount()

	// Skip if no data
	if actualRPS == 0 {
		return
	}

	// Calculate adjustment
	if actualRPS < s.targetRPS * 0.8 {
		// Scale up
		newWorkers := min(int(float64(currentWorkers)*1.5), s.pool.config.MaxWorkers)
		adjustment := min(newWorkers-currentWorkers, 3)
		if adjustment > 0 {
			s.pool.AddWorkers(adjustment)
		}
	} else if actualRPS > s.targetRPS * 1.2 {
		// Scale down
		newWorkers := max(int(float64(currentWorkers)*0.8), s.pool.config.MinWorkers)
		adjustment := min(currentWorkers-newWorkers, 3)
		if adjustment > 0 {
			s.pool.RemoveWorkers(adjustment)
		}
	}
}

// Stop stops the auto-scaler
func (s *Scaler) Stop() {
	s.ticker.Stop()
	close(s.stopChan)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
