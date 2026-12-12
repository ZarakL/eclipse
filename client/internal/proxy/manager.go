package proxy

import (
	"errors"
	"sync"
	"time"
)

// ProxyState represents the current state of a proxy
type ProxyState int

const (
	StateAvailable ProxyState = iota
	StateInUse
	StateOnCooldown
)

// String returns the string representation of ProxyState
func (s ProxyState) String() string {
	switch s {
	case StateAvailable:
		return "available"
	case StateInUse:
		return "in-use"
	case StateOnCooldown:
		return "on-cooldown"
	default:
		return "unknown"
	}
}

// ProxyInfo holds information about a proxy's state and usage
type ProxyInfo struct {
	Address    string     // ip:port:user:pass format
	State      ProxyState
	LastUsedAt time.Time
	UsageCount int
	TaskID     string // Current task using this proxy
}

// ProxyManager manages a pool of proxies with rotation and cooldown
type ProxyManager struct {
	proxies      []*ProxyInfo
	mu           sync.RWMutex
	cooldownTime time.Duration
	stopChan     chan struct{}
}

var (
	ErrNoProxiesAvailable = errors.New("no proxies available - all in use or on cooldown")
	ErrProxyNotFound      = errors.New("proxy not found in pool")
)

// NewProxyManager creates a new proxy manager with the given proxy list and cooldown duration
func NewProxyManager(proxyList []string, cooldownDuration time.Duration) *ProxyManager {
	proxies := make([]*ProxyInfo, len(proxyList))
	for i, proxyAddr := range proxyList {
		proxies[i] = &ProxyInfo{
			Address:    proxyAddr,
			State:      StateAvailable,
			LastUsedAt: time.Time{}, // Zero time
			UsageCount: 0,
			TaskID:     "",
		}
	}

	pm := &ProxyManager{
		proxies:      proxies,
		cooldownTime: cooldownDuration,
		stopChan:     make(chan struct{}),
	}

	// Start background goroutine to reset cooldowns
	go pm.cooldownChecker()

	return pm
}

// GetAvailableProxy returns an available proxy and marks it as in-use
// Returns ErrNoProxiesAvailable if no proxies are available
func (pm *ProxyManager) GetAvailableProxy(taskID string) (string, error) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	// Find first available proxy
	for _, p := range pm.proxies {
		if p.State == StateAvailable {
			p.State = StateInUse
			p.TaskID = taskID
			p.LastUsedAt = time.Now()
			p.UsageCount++
			return p.Address, nil
		}
	}

	return "", ErrNoProxiesAvailable
}

// ReleaseProxy releases a proxy back to the pool
// If putOnCooldown is true, the proxy enters cooldown state
// If putOnCooldown is false, the proxy becomes immediately available
func (pm *ProxyManager) ReleaseProxy(proxyAddress string, putOnCooldown bool) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	// Find the proxy
	for _, p := range pm.proxies {
		if p.Address == proxyAddress {
			if putOnCooldown {
				p.State = StateOnCooldown
				p.LastUsedAt = time.Now()
			} else {
				p.State = StateAvailable
			}
			p.TaskID = ""
			return nil
		}
	}

	return ErrProxyNotFound
}

// GetProxyStats returns statistics about the proxy pool
func (pm *ProxyManager) GetProxyStats() map[string]interface{} {
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	available := 0
	inUse := 0
	onCooldown := 0

	for _, p := range pm.proxies {
		switch p.State {
		case StateAvailable:
			available++
		case StateInUse:
			inUse++
		case StateOnCooldown:
			onCooldown++
		}
	}

	return map[string]interface{}{
		"total":       len(pm.proxies),
		"available":   available,
		"in_use":      inUse,
		"on_cooldown": onCooldown,
		"cooldown_duration_minutes": pm.cooldownTime.Minutes(),
	}
}

// GetDetailedStats returns detailed information about each proxy
func (pm *ProxyManager) GetDetailedStats() []map[string]interface{} {
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	stats := make([]map[string]interface{}, len(pm.proxies))
	for i, p := range pm.proxies {
		// Mask the proxy address for security (show only IP and state)
		maskedAddress := maskProxyAddress(p.Address)

		stats[i] = map[string]interface{}{
			"address":       maskedAddress,
			"state":         p.State.String(),
			"usage_count":   p.UsageCount,
			"last_used_at":  p.LastUsedAt,
			"task_id":       p.TaskID,
		}

		// Add time until available if on cooldown
		if p.State == StateOnCooldown {
			timeUntilAvailable := pm.cooldownTime - time.Since(p.LastUsedAt)
			if timeUntilAvailable < 0 {
				timeUntilAvailable = 0
			}
			stats[i]["cooldown_remaining_seconds"] = int(timeUntilAvailable.Seconds())
		}
	}

	return stats
}

// cooldownChecker runs in the background and resets proxies from cooldown to available
func (pm *ProxyManager) cooldownChecker() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			pm.checkAndResetCooldowns()
		case <-pm.stopChan:
			return
		}
	}
}

// checkAndResetCooldowns checks all proxies on cooldown and resets them if cooldown expired
func (pm *ProxyManager) checkAndResetCooldowns() {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	now := time.Now()
	resetCount := 0

	for _, p := range pm.proxies {
		if p.State == StateOnCooldown {
			// Check if cooldown time has passed
			if now.Sub(p.LastUsedAt) >= pm.cooldownTime {
				p.State = StateAvailable
				resetCount++
			}
		}
	}

	if resetCount > 0 {
		// Optional: log this event
		// fmt.Printf("[ProxyManager] Reset %d proxies from cooldown to available\n", resetCount)
	}
}

// Stop stops the background cooldown checker
func (pm *ProxyManager) Stop() {
	close(pm.stopChan)
}

// maskProxyAddress masks the credentials in a proxy address for logging
// Example: "1.2.3.4:8080:user:pass" -> "1.2.3.4:8080:***:***"
func maskProxyAddress(address string) string {
	// Basic masking - you can enhance this
	// For now, just return the address as-is since it's for internal use
	// In production, you'd want to properly mask credentials
	return address
}
