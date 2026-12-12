package ratelimit

import (
	"fmt"
	"sync"
	"time"
)

// TokenJar implements a token bucket rate limiter
type TokenJar struct {
	targetRPS        float64
	tokensPerRefill  int
	refillIntervalMs int
	burstLimit       int
	currentTokens    int
	mu               sync.Mutex
	stopChan         chan struct{}
	requestCount     int64
	lastSample       time.Time
}

// NewTokenJar creates a new token bucket rate limiter
func NewTokenJar(targetRPS float64) *TokenJar {
	if targetRPS <= 0 {
		targetRPS = 0.5 // Default: 1 request per 2 seconds
	}

	// Calculate refill parameters
	burstLimit := int(targetRPS * 2) // Allow bursts up to 2x target RPS
	if burstLimit < 1 {
		burstLimit = 1
	}

	var tokensPerRefill int
	var refillIntervalMs int

	if targetRPS >= 10 {
		// High RPS: distribute tokens smoothly
		tokensPerRefill = int(targetRPS / 5)
		if tokensPerRefill < 1 {
			tokensPerRefill = 1
		}
		refillIntervalMs = 200 // Refill every 200ms
	} else {
		// Low RPS: simple refill
		tokensPerRefill = 1
		refillIntervalMs = int(1000.0 / targetRPS)
	}

	// Minimum refill interval: 10ms
	if refillIntervalMs < 10 {
		refillIntervalMs = 10
	}

	jar := &TokenJar{
		targetRPS:        targetRPS,
		tokensPerRefill:  tokensPerRefill,
		refillIntervalMs: refillIntervalMs,
		burstLimit:       burstLimit,
		currentTokens:    burstLimit / 2, // Start at 50% capacity
		stopChan:         make(chan struct{}),
		lastSample:       time.Now(),
	}

	// Start refill goroutine
	go jar.startRefill()

	return jar
}

// startRefill runs the token refill loop
func (tj *TokenJar) startRefill() {
	ticker := time.NewTicker(time.Duration(tj.refillIntervalMs) * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			tj.mu.Lock()
			tj.currentTokens += tj.tokensPerRefill
			if tj.currentTokens > tj.burstLimit {
				tj.currentTokens = tj.burstLimit
			}
			tj.mu.Unlock()
		case <-tj.stopChan:
			return
		}
	}
}

// WaitForToken blocks until a token is available
func (tj *TokenJar) WaitForToken() error {
	for {
		tj.mu.Lock()
		if tj.currentTokens > 0 {
			tj.currentTokens--
			tj.requestCount++
			tj.mu.Unlock()
			return nil
		}
		tj.mu.Unlock()

		// Wait a bit before checking again
		time.Sleep(time.Duration(tj.refillIntervalMs/2) * time.Millisecond)
	}
}

// GetActualRPS calculates the actual requests per second
func (tj *TokenJar) GetActualRPS() float64 {
	tj.mu.Lock()
	defer tj.mu.Unlock()

	elapsed := time.Since(tj.lastSample).Seconds()
	if elapsed == 0 {
		return 0
	}

	rps := float64(tj.requestCount) / elapsed

	// Reset counters
	tj.requestCount = 0
	tj.lastSample = time.Now()

	return rps
}

// GetTargetRPS returns the configured target RPS
func (tj *TokenJar) GetTargetRPS() float64 {
	return tj.targetRPS
}

// GetCurrentTokens returns the current number of available tokens
func (tj *TokenJar) GetCurrentTokens() int {
	tj.mu.Lock()
	defer tj.mu.Unlock()
	return tj.currentTokens
}

// Stop stops the refill goroutine
func (tj *TokenJar) Stop() {
	close(tj.stopChan)
}

// String returns a string representation of the token jar state
func (tj *TokenJar) String() string {
	tj.mu.Lock()
	defer tj.mu.Unlock()
	return fmt.Sprintf("TokenJar{targetRPS: %.2f, tokens: %d/%d, refillInterval: %dms}",
		tj.targetRPS, tj.currentTokens, tj.burstLimit, tj.refillIntervalMs)
}
