package proxy

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Proxy represents a proxy server
type Proxy struct {
	Host     string
	Port     string
	Username string
	Password string
	lastUsed time.Time  // Track last use time for rate limiting
	mu       sync.Mutex // Protect lastUsed access
}

// FormatURL returns the proxy URL string
func (p *Proxy) FormatURL() string {
	if p.Username != "" && p.Password != "" {
		return fmt.Sprintf("http://%s:%s@%s:%s", p.Username, p.Password, p.Host, p.Port)
	}
	return fmt.Sprintf("http://%s:%s", p.Host, p.Port)
}

// CoolingProxy represents a proxy in cooldown period
type CoolingProxy struct {
	Proxy      *Proxy
	CooldownAt time.Time
}

// ProxyPool manages a pool of proxies with round-robin rotation and cooldown system
type ProxyPool struct {
	proxies        []*Proxy
	coolingProxies map[string]*CoolingProxy // key: "host:port"
	counter        uint32
	mu             sync.RWMutex
	cooldownPeriod time.Duration
}

// NewProxyPoolFromStrings creates a proxy pool from a list of proxy strings
func NewProxyPoolFromStrings(proxyStrings []string) (*ProxyPool, error) {
	var proxies []*Proxy

	for _, line := range proxyStrings {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		proxy, err := parseProxy(line)
		if err != nil {
			fmt.Printf("⚠️  Skipping invalid proxy: %s (%v)\n", line, err)
			continue
		}

		proxies = append(proxies, proxy)
	}

	if len(proxies) == 0 {
		return nil, fmt.Errorf("no valid proxies provided")
	}

	return &ProxyPool{
		proxies:        proxies,
		coolingProxies: make(map[string]*CoolingProxy),
		counter:        0,
		cooldownPeriod: 10 * time.Minute, // 10-minute cooldown
	}, nil
}

// LoadProxies loads proxies from a file
func LoadProxies(filename string) (*ProxyPool, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to open proxy file: %w", err)
	}
	defer file.Close()

	var proxies []*Proxy
	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		proxy, err := parseProxy(line)
		if err != nil {
			fmt.Printf("⚠️  Skipping invalid proxy: %s (%v)\n", line, err)
			continue
		}

		proxies = append(proxies, proxy)
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("error reading proxy file: %w", err)
	}

	if len(proxies) == 0 {
		return nil, fmt.Errorf("no valid proxies found in %s", filename)
	}

	return &ProxyPool{
		proxies:        proxies,
		coolingProxies: make(map[string]*CoolingProxy),
		counter:        0,
		cooldownPeriod: 10 * time.Minute, // 10-minute cooldown
	}, nil
}

// parseProxy parses a proxy string
// Supports: host:port or host:port:username:password
func parseProxy(line string) (*Proxy, error) {
	parts := strings.Split(line, ":")
	if len(parts) < 2 {
		return nil, fmt.Errorf("invalid format, expected host:port")
	}

	proxy := &Proxy{
		Host: parts[0],
		Port: parts[1],
	}

	if len(parts) >= 4 {
		proxy.Username = parts[2]
		proxy.Password = parts[3]
	}

	return proxy, nil
}

// GetNextProxy returns the next proxy in round-robin fashion with per-proxy rate limiting
// minDelay: minimum time before a proxy can be reused (recommended: 60 seconds)
func (pp *ProxyPool) GetNextProxy(minDelay time.Duration) *Proxy {
	pp.mu.RLock()
	defer pp.mu.RUnlock()

	if len(pp.proxies) == 0 {
		return nil
	}

	now := time.Now()
	startIdx := atomic.AddUint32(&pp.counter, 1) % uint32(len(pp.proxies))

	// Try all proxies starting from round-robin position
	for i := 0; i < len(pp.proxies); i++ {
		idx := (startIdx + uint32(i)) % uint32(len(pp.proxies))
		proxy := pp.proxies[idx]

		proxy.mu.Lock()
		timeSinceLastUse := now.Sub(proxy.lastUsed)

		if timeSinceLastUse >= minDelay || proxy.lastUsed.IsZero() {
			// Proxy is ready to use
			proxy.lastUsed = now
			proxy.mu.Unlock()
			return proxy
		}
		proxy.mu.Unlock()
	}

	// Graceful degradation: If all proxies are resting, return the least-recently-used one
	fmt.Printf("⚠️  All proxies in rest period - using least-recently-used proxy\n")
	leastRecentProxy := pp.proxies[startIdx]
	leastRecentTime := now

	for _, proxy := range pp.proxies {
		proxy.mu.Lock()
		if proxy.lastUsed.Before(leastRecentTime) {
			leastRecentTime = proxy.lastUsed
			leastRecentProxy = proxy
		}
		proxy.mu.Unlock()
	}

	leastRecentProxy.mu.Lock()
	leastRecentProxy.lastUsed = now
	leastRecentProxy.mu.Unlock()

	return leastRecentProxy
}

// RemoveProxy moves a proxy to cooldown (soft-ban recovery)
func (pp *ProxyPool) RemoveProxy(proxy *Proxy) int {
	pp.mu.Lock()
	defer pp.mu.Unlock()

	for i, p := range pp.proxies {
		if p.Host == proxy.Host && p.Port == proxy.Port {
			// Remove proxy from active pool
			pp.proxies = append(pp.proxies[:i], pp.proxies[i+1:]...)

			// Add to cooling pool with cooldown timestamp
			key := fmt.Sprintf("%s:%s", proxy.Host, proxy.Port)
			pp.coolingProxies[key] = &CoolingProxy{
				Proxy:      proxy,
				CooldownAt: time.Now().Add(pp.cooldownPeriod),
			}

			fmt.Printf("❄️  Proxy cooling down: %s:%s (will restore in %v) - Active: %d, Cooling: %d\n",
				proxy.Host, proxy.Port, pp.cooldownPeriod, len(pp.proxies), len(pp.coolingProxies))
			return len(pp.proxies)
		}
	}

	return len(pp.proxies)
}

// Count returns the number of proxies in the pool
func (pp *ProxyPool) Count() int {
	pp.mu.RLock()
	defer pp.mu.RUnlock()
	return len(pp.proxies)
}

// GetAll returns all proxies (for inspection)
func (pp *ProxyPool) GetAll() []*Proxy {
	pp.mu.RLock()
	defer pp.mu.RUnlock()
	return pp.proxies
}

// RestoreCooledProxies checks cooling proxies and restores those past cooldown
func (pp *ProxyPool) RestoreCooledProxies() {
	pp.mu.Lock()
	defer pp.mu.Unlock()

	now := time.Now()
	restoredCount := 0

	for key, coolingProxy := range pp.coolingProxies {
		if now.After(coolingProxy.CooldownAt) {
			// Cooldown period has expired - restore to active pool
			pp.proxies = append(pp.proxies, coolingProxy.Proxy)
			delete(pp.coolingProxies, key)
			restoredCount++

			fmt.Printf("♻️  Proxy restored: %s:%s (Active: %d, Cooling: %d)\n",
				coolingProxy.Proxy.Host, coolingProxy.Proxy.Port, len(pp.proxies), len(pp.coolingProxies))
		}
	}

	if restoredCount > 0 {
		fmt.Printf("✅ Restored %d proxies from cooldown\n", restoredCount)
	}
}

// StartCooldownManager starts background goroutine to restore cooled proxies
func (pp *ProxyPool) StartCooldownManager() {
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()

		for range ticker.C {
			pp.RestoreCooledProxies()
		}
	}()
	fmt.Println("✅ Proxy cooldown manager started (checks every 1 minute)")
}
