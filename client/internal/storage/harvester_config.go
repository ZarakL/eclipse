package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

// BrowserEntry represents a browser configuration within a harvester config
type BrowserEntry struct {
	Name string `json:"name"` // User-defined name (e.g., "My Chrome")
	Path string `json:"path"` // Full path to executable
}

// HarvesterConfig represents a user-defined harvester configuration
type HarvesterConfig struct {
	ID           string         `json:"id"`           // UUID
	Name         string         `json:"name"`         // User-defined name
	Type         string         `json:"type"`         // "shape" (expandable later)
	ProxyGroupID string         `json:"proxyGroupId"` // Proxy group UUID
	Browsers     []BrowserEntry `json:"browsers"`     // Browser pool for rotation
	WindowCount  int            `json:"windowCount"`  // Number of windows to spawn
	CreatedAt    time.Time      `json:"createdAt"`
	UpdatedAt    time.Time      `json:"updatedAt"`
}

// HarvesterConfigStorage manages harvester config persistence
type HarvesterConfigStorage struct {
	dataDir string
	mutex   sync.RWMutex
	cache   map[string]*HarvesterConfig
}

// NewHarvesterConfigStorage creates a new harvester config storage manager
func NewHarvesterConfigStorage(dataDir string) (*HarvesterConfigStorage, error) {
	configDir := filepath.Join(dataDir, "harvester_configs")

	// Create directory if it doesn't exist
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create harvester configs directory: %w", err)
	}

	storage := &HarvesterConfigStorage{
		dataDir: configDir,
		cache:   make(map[string]*HarvesterConfig),
	}

	// Load all existing configs into cache
	if err := storage.loadAll(); err != nil {
		return nil, fmt.Errorf("failed to load harvester configs: %w", err)
	}

	return storage, nil
}

// Create creates a new harvester config
func (s *HarvesterConfigStorage) Create(config *HarvesterConfig) (*HarvesterConfig, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	// Generate ID if not provided
	if config.ID == "" {
		config.ID = uuid.New().String()
	}

	// Set timestamps
	config.CreatedAt = time.Now()
	config.UpdatedAt = time.Now()

	// Default type to "shape" if not specified
	if config.Type == "" {
		config.Type = "shape"
	}

	// Default window count
	if config.WindowCount < 1 {
		config.WindowCount = 3
	}

	if err := s.save(config); err != nil {
		return nil, err
	}

	s.cache[config.ID] = config
	return config, nil
}

// Get retrieves a harvester config by ID
func (s *HarvesterConfigStorage) Get(configID string) (*HarvesterConfig, error) {
	s.mutex.RLock()
	config, exists := s.cache[configID]
	s.mutex.RUnlock()

	if exists {
		return config, nil
	}

	// Cache miss: try to reload from disk
	s.mutex.Lock()
	defer s.mutex.Unlock()

	// Double-check after acquiring write lock
	if config, exists := s.cache[configID]; exists {
		return config, nil
	}

	// Attempt to load from disk
	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", configID))
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("harvester config not found: %s", configID)
		}
		return nil, fmt.Errorf("failed to read harvester config file: %w", err)
	}

	var loadedConfig HarvesterConfig
	if err := json.Unmarshal(data, &loadedConfig); err != nil {
		return nil, fmt.Errorf("failed to parse harvester config file: %w", err)
	}

	s.cache[loadedConfig.ID] = &loadedConfig
	return &loadedConfig, nil
}

// GetAll returns all harvester configs
func (s *HarvesterConfigStorage) GetAll() []*HarvesterConfig {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	configs := make([]*HarvesterConfig, 0, len(s.cache))
	for _, config := range s.cache {
		configs = append(configs, config)
	}

	return configs
}

// Update updates an existing harvester config
func (s *HarvesterConfigStorage) Update(config *HarvesterConfig) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, exists := s.cache[config.ID]; !exists {
		return fmt.Errorf("harvester config not found: %s", config.ID)
	}

	config.UpdatedAt = time.Now()

	if err := s.save(config); err != nil {
		return err
	}

	s.cache[config.ID] = config
	return nil
}

// Delete removes a harvester config
func (s *HarvesterConfigStorage) Delete(configID string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, exists := s.cache[configID]; !exists {
		return fmt.Errorf("harvester config not found: %s", configID)
	}

	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", configID))
	if err := os.Remove(filePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to delete harvester config file: %w", err)
	}

	delete(s.cache, configID)
	return nil
}

// save persists a harvester config to disk
func (s *HarvesterConfigStorage) save(config *HarvesterConfig) error {
	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", config.ID))

	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal harvester config: %w", err)
	}

	if err := writeFileAtomic(filePath, data, 0644); err != nil {
		return fmt.Errorf("failed to write harvester config file: %w", err)
	}

	return nil
}

// loadAll loads all harvester configs from disk into cache
func (s *HarvesterConfigStorage) loadAll() error {
	entries, err := os.ReadDir(s.dataDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // Directory doesn't exist yet, that's okay
		}
		return fmt.Errorf("failed to read harvester configs directory: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}

		filePath := filepath.Join(s.dataDir, entry.Name())
		data, err := os.ReadFile(filePath)
		if err != nil {
			fmt.Printf("Warning: failed to read harvester config file %s: %v\n", entry.Name(), err)
			continue
		}

		var config HarvesterConfig
		if err := json.Unmarshal(data, &config); err != nil {
			fmt.Printf("Warning: failed to parse harvester config file %s: %v\n", entry.Name(), err)
			continue
		}

		s.cache[config.ID] = &config
	}

	return nil
}

// ValidateConfig validates a harvester config
func ValidateHarvesterConfig(config *HarvesterConfig) error {
	if config == nil {
		return fmt.Errorf("config is nil")
	}

	if config.Name == "" {
		return fmt.Errorf("config name cannot be empty")
	}

	if config.Type != "shape" && config.Type != "shape2" && config.Type != "shape3" && config.Type != "login" {
		return fmt.Errorf("invalid config type: %s (must be 'shape', 'shape2', 'shape3', or 'login')", config.Type)
	}

	if config.WindowCount < 1 || config.WindowCount > 20 {
		return fmt.Errorf("window count must be between 1 and 20, got %d", config.WindowCount)
	}

	// shape3 uses an embedded Camoufox browser — no user-supplied browser paths needed.
	if config.Type != "shape3" {
		if len(config.Browsers) == 0 {
			return fmt.Errorf("at least one browser must be configured")
		}
		for i, browser := range config.Browsers {
			if browser.Path == "" {
				return fmt.Errorf("browser %d has empty path", i)
			}
		}
	}

	return nil
}
