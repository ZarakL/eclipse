package storage

import (
	"fmt"
	"sync"
	"time"
)

// ShapeData represents cached Shape headers for an account
type ShapeData struct {
	Headers    map[string]string // x-gyjwza5z-* headers
	CreatedAt  time.Time
	ExpiresAt  time.Time
	Quality    float64 // 0.0-1.0 quality score
	UsageCount int
	AccountID  string
}

// ShapeCache manages in-memory Shape cookie storage (replaces Redis)
type ShapeCache struct {
	cache         map[string]*ShapeData // accountID -> ShapeData
	mutex         sync.RWMutex
	cleanupTicker *time.Ticker
	stopCleanup   chan bool
}

// NewShapeCache creates a new in-memory Shape cache
func NewShapeCache() *ShapeCache {
	cache := &ShapeCache{
		cache:       make(map[string]*ShapeData),
		stopCleanup: make(chan bool),
	}

	// Start background cleanup goroutine
	cache.StartCleanup()

	return cache
}

// Get retrieves Shape headers for an account
func (c *ShapeCache) Get(accountID string) (*ShapeData, error) {
	c.mutex.RLock()
	defer c.mutex.RUnlock()

	data, exists := c.cache[accountID]
	if !exists {
		return nil, fmt.Errorf("no Shape headers found for account %s", accountID)
	}

	// Check expiry
	if time.Now().After(data.ExpiresAt) {
		return nil, fmt.Errorf("Shape headers expired for account %s", accountID)
	}

	return data, nil
}

// Set stores Shape headers for an account with 4-hour expiry
func (c *ShapeCache) Set(accountID string, headers map[string]string, quality float64) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	c.cache[accountID] = &ShapeData{
		Headers:    headers,
		CreatedAt:  time.Now(),
		ExpiresAt:  time.Now().Add(4 * time.Hour),
		Quality:    quality,
		UsageCount: 0,
		AccountID:  accountID,
	}
}

// IncrementUsage increments the usage counter for an account's Shape headers
func (c *ShapeCache) IncrementUsage(accountID string) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	data, exists := c.cache[accountID]
	if !exists {
		return fmt.Errorf("no Shape headers found for account %s", accountID)
	}

	data.UsageCount++
	return nil
}

// Delete removes Shape headers for an account
func (c *ShapeCache) Delete(accountID string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	delete(c.cache, accountID)
}

// Clear removes all Shape headers from cache
func (c *ShapeCache) Clear() {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	c.cache = make(map[string]*ShapeData)
}

// GetAll returns all cached Shape data (for monitoring/debugging)
func (c *ShapeCache) GetAll() []*ShapeData {
	c.mutex.RLock()
	defer c.mutex.RUnlock()

	result := make([]*ShapeData, 0, len(c.cache))
	for _, data := range c.cache {
		result = append(result, data)
	}

	return result
}

// Count returns the number of cached Shape headers
func (c *ShapeCache) Count() int {
	c.mutex.RLock()
	defer c.mutex.RUnlock()

	return len(c.cache)
}

// GetBestQuality returns the account ID with the highest quality Shape headers
func (c *ShapeCache) GetBestQuality() (string, *ShapeData, error) {
	c.mutex.RLock()
	defer c.mutex.RUnlock()

	var bestAccountID string
	var bestData *ShapeData
	bestQuality := -1.0

	now := time.Now()
	for accountID, data := range c.cache {
		// Skip expired headers
		if now.After(data.ExpiresAt) {
			continue
		}

		if data.Quality > bestQuality {
			bestQuality = data.Quality
			bestAccountID = accountID
			bestData = data
		}
	}

	if bestData == nil {
		return "", nil, fmt.Errorf("no valid Shape headers available")
	}

	return bestAccountID, bestData, nil
}

// StartCleanup starts a background goroutine to clean up expired entries
func (c *ShapeCache) StartCleanup() {
	c.cleanupTicker = time.NewTicker(10 * time.Minute)

	go func() {
		for {
			select {
			case <-c.cleanupTicker.C:
				c.cleanup()
			case <-c.stopCleanup:
				c.cleanupTicker.Stop()
				return
			}
		}
	}()
}

// StopCleanup stops the background cleanup goroutine
func (c *ShapeCache) StopCleanup() {
	c.stopCleanup <- true
}

// cleanup removes expired entries from the cache
func (c *ShapeCache) cleanup() {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	now := time.Now()
	removed := 0

	for accountID, data := range c.cache {
		if now.After(data.ExpiresAt) {
			delete(c.cache, accountID)
			removed++
		}
	}

	if removed > 0 {
		fmt.Printf("[ShapeCache] Cleaned up %d expired entries\n", removed)
	}
}

// GetStats returns cache statistics
func (c *ShapeCache) GetStats() map[string]interface{} {
	c.mutex.RLock()
	defer c.mutex.RUnlock()

	totalUsage := 0
	avgQuality := 0.0
	expired := 0

	now := time.Now()
	for _, data := range c.cache {
		totalUsage += data.UsageCount
		avgQuality += data.Quality

		if now.After(data.ExpiresAt) {
			expired++
		}
	}

	count := len(c.cache)
	if count > 0 {
		avgQuality /= float64(count)
	}

	return map[string]interface{}{
		"total_entries":   count,
		"expired_entries": expired,
		"active_entries":  count - expired,
		"total_usage":     totalUsage,
		"avg_quality":     avgQuality,
	}
}
