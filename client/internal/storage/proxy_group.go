package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Proxy represents a single proxy server
type Proxy struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// ProxyGroup represents a named group of proxies
type ProxyGroup struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Proxies   []Proxy   `json:"proxies"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ProxyGroupStorage manages proxy group persistence
type ProxyGroupStorage struct {
	dataDir string
	mutex   sync.RWMutex
	cache   map[string]*ProxyGroup
}

// NewProxyGroupStorage creates a new proxy group storage manager
func NewProxyGroupStorage(dataDir string) (*ProxyGroupStorage, error) {
	groupsDir := filepath.Join(dataDir, "proxy_groups")

	// Create directory if it doesn't exist
	if err := os.MkdirAll(groupsDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create proxy groups directory: %w", err)
	}

	storage := &ProxyGroupStorage{
		dataDir: groupsDir,
		cache:   make(map[string]*ProxyGroup),
	}

	// Load all existing groups into cache
	if err := storage.loadAll(); err != nil {
		return nil, fmt.Errorf("failed to load proxy groups: %w", err)
	}

	return storage, nil
}

// Create creates a new proxy group
func (s *ProxyGroupStorage) Create(name string) (*ProxyGroup, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	group := &ProxyGroup{
		ID:        uuid.New().String(),
		Name:      name,
		Proxies:   []Proxy{},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	if err := s.save(group); err != nil {
		return nil, err
	}

	s.cache[group.ID] = group
	return group, nil
}

// Get retrieves a proxy group by ID
func (s *ProxyGroupStorage) Get(groupID string) (*ProxyGroup, error) {
	// Fast path: check cache with read lock
	s.mutex.RLock()
	group, exists := s.cache[groupID]
	s.mutex.RUnlock()

	if exists {
		return group, nil
	}

	// Cache miss: try to reload from disk
	s.mutex.Lock()
	defer s.mutex.Unlock()

	// Double-check after acquiring write lock (another goroutine may have loaded it)
	if group, exists := s.cache[groupID]; exists {
		return group, nil
	}

	// Attempt to load from disk
	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", groupID))
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("proxy group not found: %s (may have been deleted)", groupID)
		}
		return nil, fmt.Errorf("failed to read proxy group file: %w", err)
	}

	var loadedGroup ProxyGroup
	if err := json.Unmarshal(data, &loadedGroup); err != nil {
		return nil, fmt.Errorf("failed to parse proxy group file: %w", err)
	}

	// Update cache
	s.cache[loadedGroup.ID] = &loadedGroup
	fmt.Printf("✅ Reloaded proxy group from disk: %s\n", loadedGroup.Name)

	return &loadedGroup, nil
}

// GetAll returns all proxy groups
func (s *ProxyGroupStorage) GetAll() []*ProxyGroup {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	groups := make([]*ProxyGroup, 0, len(s.cache))
	for _, group := range s.cache {
		groups = append(groups, group)
	}

	return groups
}

// Update updates an existing proxy group
func (s *ProxyGroupStorage) Update(group *ProxyGroup) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, exists := s.cache[group.ID]; !exists {
		return fmt.Errorf("proxy group not found: %s", group.ID)
	}

	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	s.cache[group.ID] = group
	return nil
}

// Delete removes a proxy group
func (s *ProxyGroupStorage) Delete(groupID string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, exists := s.cache[groupID]; !exists {
		return fmt.Errorf("proxy group not found: %s", groupID)
	}

	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", groupID))
	if err := os.Remove(filePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to delete proxy group file: %w", err)
	}

	delete(s.cache, groupID)
	return nil
}

// AddProxy adds a proxy to a group
func (s *ProxyGroupStorage) AddProxy(groupID string, proxy Proxy) error {
	// Validate proxy before adding
	if err := ValidateProxy(&proxy); err != nil {
		return fmt.Errorf("cannot add proxy: %w", err)
	}

	s.mutex.Lock()
	defer s.mutex.Unlock()

	group, exists := s.cache[groupID]
	if !exists {
		return fmt.Errorf("proxy group not found: %s", groupID)
	}

	group.Proxies = append(group.Proxies, proxy)
	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	return nil
}

// RemoveProxy removes a proxy from a group by host and port
func (s *ProxyGroupStorage) RemoveProxy(groupID, host string, port int) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	group, exists := s.cache[groupID]
	if !exists {
		return fmt.Errorf("proxy group not found: %s", groupID)
	}

	// Find and remove the proxy
	newProxies := []Proxy{}
	found := false

	for _, proxy := range group.Proxies {
		if proxy.Host == host && proxy.Port == port {
			found = true
			continue // Skip this proxy
		}
		newProxies = append(newProxies, proxy)
	}

	if !found {
		return fmt.Errorf("proxy not found: %s:%d", host, port)
	}

	group.Proxies = newProxies
	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	return nil
}

// GetProxies returns all proxies in a group
func (s *ProxyGroupStorage) GetProxies(groupID string) ([]Proxy, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return nil, fmt.Errorf("proxy group not found: %s", groupID)
	}

	return group.Proxies, nil
}

// GetProxyCount returns the number of proxies in a group
func (s *ProxyGroupStorage) GetProxyCount(groupID string) (int, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return 0, fmt.Errorf("proxy group not found: %s", groupID)
	}

	return len(group.Proxies), nil
}

// GetRandomProxy returns a random proxy from a group
func (s *ProxyGroupStorage) GetRandomProxy(groupID string) (*Proxy, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return nil, fmt.Errorf("proxy group not found: %s", groupID)
	}

	if len(group.Proxies) == 0 {
		return nil, fmt.Errorf("no proxies in group: %s", groupID)
	}

	// Simple random selection (use time-based index)
	index := int(time.Now().UnixNano()) % len(group.Proxies)
	return &group.Proxies[index], nil
}

// SetProxies replaces all proxies in a group
func (s *ProxyGroupStorage) SetProxies(groupID string, proxies []Proxy) error {
	// Validate all proxies before setting
	for i, proxy := range proxies {
		if err := ValidateProxy(&proxy); err != nil {
			return fmt.Errorf("invalid proxy at index %d: %w", i, err)
		}
	}

	s.mutex.Lock()
	defer s.mutex.Unlock()

	group, exists := s.cache[groupID]
	if !exists {
		return fmt.Errorf("proxy group not found: %s", groupID)
	}

	group.Proxies = proxies
	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	return nil
}

// save persists a proxy group to disk
func (s *ProxyGroupStorage) save(group *ProxyGroup) error {
	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", group.ID))

	data, err := json.MarshalIndent(group, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal proxy group: %w", err)
	}

	if err := writeFileAtomic(filePath, data, 0644); err != nil {
		return fmt.Errorf("failed to write proxy group file: %w", err)
	}

	return nil
}

// loadAll loads all proxy groups from disk into cache
func (s *ProxyGroupStorage) loadAll() error {
	entries, err := os.ReadDir(s.dataDir)
	if err != nil {
		return fmt.Errorf("failed to read proxy groups directory: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}

		filePath := filepath.Join(s.dataDir, entry.Name())
		data, err := os.ReadFile(filePath)
		if err != nil {
			fmt.Printf("Warning: failed to read proxy group file %s: %v\n", entry.Name(), err)
			continue
		}

		var group ProxyGroup
		if err := json.Unmarshal(data, &group); err != nil {
			fmt.Printf("Warning: failed to parse proxy group file %s: %v\n", entry.Name(), err)
			continue
		}

		s.cache[group.ID] = &group
	}

	return nil
}

// ParseProxyString parses a proxy string in format "host:port:username:password"
func ParseProxyString(proxyStr string) (*Proxy, error) {
	// Expected format: "host:port:username:password"
	// or "host:port" (no auth)

	parts := make([]string, 0)
	current := ""

	for _, char := range proxyStr {
		if char == ':' {
			parts = append(parts, current)
			current = ""
		} else {
			current += string(char)
		}
	}

	if current != "" {
		parts = append(parts, current)
	}

	if len(parts) < 2 {
		return nil, fmt.Errorf("invalid proxy format: %s (expected host:port or host:port:user:pass)", proxyStr)
	}

	proxy := &Proxy{
		Host: parts[0],
	}

	// Parse port
	var port int
	if _, err := fmt.Sscanf(parts[1], "%d", &port); err != nil {
		return nil, fmt.Errorf("invalid port: %s", parts[1])
	}
	proxy.Port = port

	// Optional username and password
	if len(parts) >= 3 {
		proxy.Username = parts[2]
	}
	if len(parts) >= 4 {
		proxy.Password = parts[3]
	}

	// Validate proxy before returning
	if err := ValidateProxy(proxy); err != nil {
		return nil, fmt.Errorf("invalid proxy: %w", err)
	}

	return proxy, nil
}

// ValidateProxy validates a proxy's fields
func ValidateProxy(proxy *Proxy) error {
	if proxy == nil {
		return fmt.Errorf("proxy is nil")
	}

	if proxy.Host == "" {
		return fmt.Errorf("proxy host cannot be empty")
	}

	// Check for protocol prefix in host (common mistake)
	if strings.HasPrefix(proxy.Host, "http://") || strings.HasPrefix(proxy.Host, "https://") {
		return fmt.Errorf("proxy host should not include protocol (found '%s')", proxy.Host)
	}

	// Validate port range
	if proxy.Port <= 0 || proxy.Port > 65535 {
		return fmt.Errorf("proxy port must be between 1 and 65535 (got %d)", proxy.Port)
	}

	return nil
}

// FormatProxyString formats a proxy as a connection string
func FormatProxyString(proxy *Proxy) string {
	if proxy.Username != "" && proxy.Password != "" {
		return fmt.Sprintf("%s:%d:%s:%s", proxy.Host, proxy.Port, proxy.Username, proxy.Password)
	}
	return fmt.Sprintf("%s:%d", proxy.Host, proxy.Port)
}

// FormatProxyURL formats a proxy as a URL for HTTP client
func FormatProxyURL(proxy *Proxy) string {
	host := proxy.Host

	// Defensive: strip protocol prefix if present (shouldn't happen with validation)
	if strings.HasPrefix(host, "http://") {
		host = strings.TrimPrefix(host, "http://")
		fmt.Printf("⚠️  Warning: Proxy host contained 'http://' prefix, stripped: %s\n", proxy.Host)
	} else if strings.HasPrefix(host, "https://") {
		host = strings.TrimPrefix(host, "https://")
		fmt.Printf("⚠️  Warning: Proxy host contained 'https://' prefix, stripped: %s\n", proxy.Host)
	}

	if proxy.Username != "" && proxy.Password != "" {
		return fmt.Sprintf("http://%s:%s@%s:%d", proxy.Username, proxy.Password, host, proxy.Port)
	}
	return fmt.Sprintf("http://%s:%d", host, proxy.Port)
}

// ValidationError represents a proxy validation error
type ValidationError struct {
	Index int    `json:"index"`
	Proxy Proxy  `json:"proxy"`
	Error string `json:"error"`
}

// ValidateProxyGroup validates all proxies in a group
func (s *ProxyGroupStorage) ValidateProxyGroup(groupID string) (valid []Proxy, invalid []ValidationError, err error) {
	group, err := s.Get(groupID)
	if err != nil {
		return nil, nil, err
	}

	valid = make([]Proxy, 0, len(group.Proxies))
	invalid = make([]ValidationError, 0)

	for i, proxy := range group.Proxies {
		if err := ValidateProxy(&proxy); err != nil {
			invalid = append(invalid, ValidationError{
				Index: i,
				Proxy: proxy,
				Error: err.Error(),
			})
		} else {
			valid = append(valid, proxy)
		}
	}

	return valid, invalid, nil
}
