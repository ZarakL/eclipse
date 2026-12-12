package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// BotSettings contains global bot configuration
type BotSettings struct {
	// Checkout settings
	CheckoutQuantity    int `json:"checkout_quantity"`     // Items to purchase per checkout (1-10)
	MaxCheckoutAttempts int `json:"max_checkout_attempts"` // Max checkout attempts per SKU (1-100)

	// Harvester settings
	HarvesterCount    int     `json:"harvester_count"`     // Number of cookie harvesters (1-10)
	HarvestInterval   int     `json:"harvest_interval"`    // Harvest interval in seconds (60-3600)
	TargetMonitor     int     `json:"target_monitor"`      // Target monitor for browser windows (0=auto, 1-N=specific)
	MinCookieQuality  float64 `json:"min_cookie_quality"`  // Minimum cookie quality threshold (0.1-1.0)

	// NEW: Global harvester pool settings
	MaxCookies       int `json:"max_cookies"`        // Max cookies in pool (default: 50, no upper bound)
	CookieTTLSeconds int `json:"cookie_ttl_seconds"` // Cookie expiry time in seconds (default: 14400 = 4 hours, no upper bound)

	// Shape API harvester concurrency. Number of worker goroutines that call
	// ClearCaptcha shape_cheap in parallel. 6 is the empirically measured safe
	// ceiling — CC returns 500-Fail at 7+ in-flight (see
	// internal/login/request_login.go:202 maxConcurrentShapeCalls).
	ShapeAPIHarvesterWorkers int `json:"shape_api_harvester_workers"` // (default: 6)

	// SidecarPoolSize controls how many headless Chrome tabs the local eclipse_rt.exe
	// sidecar maintains. Each tab handles one Shape header generation at a time (~6s).
	// More tabs = more concurrent generations. RAM cost: ~200MB base + ~50MB/tab.
	// Effective range: 1-20. Applied at next app start (sidecar restarts with new pool).
	SidecarPoolSize int `json:"sidecar_pool_size"` // (default: 5)

	// NEW: Exclusive harvester selection (only one active at a time)
	ActiveHarvester string `json:"active_harvester"` // "go-rod", "chromedp", "playwright", "cdp", "api", "" = none
	HarvesterEngine string `json:"harvester_engine"` // DEPRECATED: Use ActiveHarvester instead (kept for migration)

	// NEW: Proxy group assignments per harvester
	GoRodProxyGroupID      string `json:"gorod_proxy_group_id"`       // Proxy group ID for Go-Rod harvester
	ChromeDPProxyGroupID   string `json:"chromedp_proxy_group_id"`    // Proxy group ID for ChromeDP harvester
	PlaywrightProxyGroupID string `json:"playwright_proxy_group_id"`  // Proxy group ID for Playwright harvester
	CDPProxyGroupID        string `json:"cdp_proxy_group_id"`         // Proxy group ID for CDP harvester
	ShapeAPIProxyGroupID   string `json:"gatsbie_api_proxy_group_id"` // Proxy group ID for Shape API harvester (JSON key kept for compat)

	// Legacy proxy settings (for backward compatibility)
	ProxyInput   string `json:"proxy_input"`   // Raw proxy text from GUI (one per line)
	UseLocalhost bool   `json:"use_localhost"` // Toggle for localhost-only harvesting

	// Shape API settings
	UseAPI          bool   `json:"use_api"`            // Toggle for Shape API mode (on-demand Shape headers)
	ShapeAPIKey     string `json:"gatsbie_api_key"`    // ClearCaptcha API token (JSON key kept for compat)
	TMXSolverURL    string `json:"tmx_solver_url"`     // TMX solver URL (fallback if not pushed by Railway)
	TMXSolverAPIKey string `json:"tmx_solver_api_key"` // API key for external TMX solver (post04/tmx-solver-golang)

	// Experimental features
	UseExperimentalFingerprints bool `json:"use_experimental_fingerprints"` // Use real captured browser fingerprints
	UseMinimalStealth           bool `json:"use_minimal_stealth"`           // Skip custom fingerprint overrides, use only browser-level stealth
	ShinobiMode                 bool `json:"shinobi_mode"`                  // Hide OTP browser windows (Win32 SW_HIDE)

	// Browser settings
	DefaultBrowserPath string `json:"default_browser_path"` // Browser exe for OTP login (empty = auto-detect)

	// NEW: Server integration settings
	ServerURL             string `json:"server_url"`                         // WebSocket server URL for Windows server
	RailwayURL            string `json:"railway_url"`                        // Railway API URL for license validation
	LicenseKey            string `json:"license_key"`                        // Whop license key
	LastLicenseStatusCode int    `json:"last_license_status_code,omitempty"` // Last auth status (200, 201, or 0)
	EnableServerAlerts    bool   `json:"enable_server_alerts"`               // Use server for stock monitoring
	BotVersion            string `json:"bot_version"`                        // Current bot version
}

// BotSettingsStorage handles bot settings persistence
type BotSettingsStorage struct {
	configPath string
}

// NewBotSettingsStorage creates a new bot settings storage manager
func NewBotSettingsStorage(baseDir string) (*BotSettingsStorage, error) {
	configPath := filepath.Join(baseDir, "config", "bot_settings.json")

	// Create configs directory if it doesn't exist
	configDir := filepath.Dir(configPath)
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create configs directory: %w", err)
	}

	return &BotSettingsStorage{
		configPath: configPath,
	}, nil
}

// LoadSettings loads bot settings from JSON file, returns defaults if file doesn't exist
func (bs *BotSettingsStorage) LoadSettings() (*BotSettings, error) {
	// Default settings
	defaults := &BotSettings{
		// Checkout settings
		CheckoutQuantity:    1,  // Default: 1 item per checkout
		MaxCheckoutAttempts: 10, // Default: 10 attempts per SKU

		// Harvester settings
		HarvesterCount:    3,   // Default: 3 harvesters
		HarvestInterval:   300, // Default: 300 seconds (5 minutes)
		TargetMonitor:     0,   // Default: 0 (auto-distribute)
		MinCookieQuality:  0.5, // Default: 0.5 minimum quality

		// Global harvester pool settings
		MaxCookies:       50,    // Default: 50 cookies max in pool
		CookieTTLSeconds: 14400, // Default: 4 hours (14400 seconds)

		// Shape API harvester concurrency
		ShapeAPIHarvesterWorkers: 6, // Default: 6 (CC shape_cheap concurrency cap, fails at 7+)

		// Local sidecar Chrome tab pool
		SidecarPoolSize: 5, // Default: 5 tabs in one headless Chrome process

		// Exclusive harvester selection
		ActiveHarvester: "",      // Default: none active (user must enable one)
		HarvesterEngine: "gorod", // DEPRECATED: kept for migration

		// Proxy group assignments (empty = no proxy group assigned)
		GoRodProxyGroupID:      "",
		ChromeDPProxyGroupID:   "",
		PlaywrightProxyGroupID: "",
		CDPProxyGroupID:        "",
		ShapeAPIProxyGroupID:   "",

		// Legacy proxy settings
		ProxyInput:   "",    // Default: empty (no proxies configured)
		UseLocalhost: false, // Default: false (use file or configured proxies)

		// Shape API settings
		UseAPI:      false, // Default: false (use harvesters, not Shape API)
		ShapeAPIKey: "",    // Default: no API key

		// Server integration settings
		ServerURL:             "wss://eclipse.monkeyluvr.com/ws",                         // Default: Eclipse WebSocket server
		RailwayURL:            "https://target-server-backend-production.up.railway.app", // Default: Railway license validation API
		LicenseKey:            "",                                                        // Default: no license key
		LastLicenseStatusCode: 0,                                                         // Default: no status (not authenticated)
		EnableServerAlerts:    false,                                                     // Default: local monitoring only
		BotVersion:            "1.0.0",                                                   // Default version
	}

	// Check if file exists
	if _, err := os.Stat(bs.configPath); os.IsNotExist(err) {
		// File doesn't exist, create it with defaults
		if err := bs.SaveSettings(defaults); err != nil {
			// If we can't save, just return defaults in memory
			return defaults, nil
		}
		return defaults, nil
	}

	// Read existing file
	data, err := os.ReadFile(bs.configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read settings file: %w", err)
	}

	var settings BotSettings
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, fmt.Errorf("failed to parse settings file: %w", err)
	}

	// MIGRATION: Merge loaded settings with defaults for missing fields
	migrated := false
	if settings.MinCookieQuality == 0.0 {
		settings.MinCookieQuality = defaults.MinCookieQuality
		migrated = true
	}
	if settings.CheckoutQuantity == 0 {
		settings.CheckoutQuantity = defaults.CheckoutQuantity
		migrated = true
	}
	if settings.MaxCheckoutAttempts == 0 {
		settings.MaxCheckoutAttempts = defaults.MaxCheckoutAttempts
		migrated = true
	}
	if settings.HarvesterCount == 0 {
		settings.HarvesterCount = defaults.HarvesterCount
		migrated = true
	}
	if settings.HarvestInterval == 0 {
		settings.HarvestInterval = defaults.HarvestInterval
		migrated = true
	}
	if settings.TargetMonitor < 0 {
		settings.TargetMonitor = defaults.TargetMonitor
		migrated = true
	}
	if settings.HarvesterEngine == "" {
		settings.HarvesterEngine = defaults.HarvesterEngine
		migrated = true
	}
	if settings.MaxCookies == 0 {
		settings.MaxCookies = defaults.MaxCookies
		migrated = true
	}
	if settings.CookieTTLSeconds == 0 {
		settings.CookieTTLSeconds = defaults.CookieTTLSeconds
		migrated = true
	}
	if settings.ShapeAPIHarvesterWorkers == 0 {
		settings.ShapeAPIHarvesterWorkers = defaults.ShapeAPIHarvesterWorkers
		migrated = true
	}
	if settings.SidecarPoolSize == 0 {
		settings.SidecarPoolSize = defaults.SidecarPoolSize
		migrated = true
	}

	// Validate loaded settings after migration
	if err := bs.ValidateSettings(&settings); err != nil {
		fmt.Printf("⚠️  Warning: Invalid settings after migration, using defaults: %v\n", err)
		return defaults, nil
	}

	// Save migrated settings back to file
	if migrated {
		fmt.Println("ℹ️  Migrating settings file to include new fields...")
		if err := bs.SaveSettings(&settings); err != nil {
			fmt.Printf("⚠️  Warning: Failed to save migrated settings: %v\n", err)
		} else {
			fmt.Println("✅ Settings migration complete")
		}
	}

	return &settings, nil
}

// SaveSettings saves bot settings to JSON file
func (bs *BotSettingsStorage) SaveSettings(settings *BotSettings) error {
	// Validate before saving
	if err := bs.ValidateSettings(settings); err != nil {
		return fmt.Errorf("invalid settings: %w", err)
	}

	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal settings: %w", err)
	}

	if err := writeFileAtomic(bs.configPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write settings file: %w", err)
	}

	return nil
}

// ValidateSettings validates bot settings values
func (bs *BotSettingsStorage) ValidateSettings(settings *BotSettings) error {
	// Validate checkout quantity
	if settings.CheckoutQuantity < 1 || settings.CheckoutQuantity > 10 {
		return fmt.Errorf("checkout quantity must be between 1 and 10, got %d", settings.CheckoutQuantity)
	}

	// Validate max checkout attempts
	if settings.MaxCheckoutAttempts < 1 || settings.MaxCheckoutAttempts > 100 {
		return fmt.Errorf("max checkout attempts must be between 1 and 100, got %d", settings.MaxCheckoutAttempts)
	}

	// Validate harvester count
	if settings.HarvesterCount < 1 || settings.HarvesterCount > 10 {
		return fmt.Errorf("harvester count must be between 1 and 10, got %d", settings.HarvesterCount)
	}

	// Validate harvest interval
	if settings.HarvestInterval < 60 || settings.HarvestInterval > 3600 {
		return fmt.Errorf("harvest interval must be between 60 and 3600 seconds, got %d", settings.HarvestInterval)
	}

	// Validate target monitor
	if settings.TargetMonitor < 0 || settings.TargetMonitor > 3 {
		return fmt.Errorf("target monitor must be between 0 (auto) and 3, got %d", settings.TargetMonitor)
	}

	// Validate min cookie quality
	if settings.MinCookieQuality < 0.1 || settings.MinCookieQuality > 1.0 {
		return fmt.Errorf("min cookie quality must be between 0.1 and 1.0, got %.2f", settings.MinCookieQuality)
	}

	// Validate harvester engine (DEPRECATED - kept for backward compatibility)
	validEngines := map[string]bool{
		"chromedp":   true, // Legacy (now go-rod)
		"gorod":      true, // New go-rod implementation
		"playwright": true,
		"cdp":        true, // CDP-minimal
	}
	if settings.HarvesterEngine != "" && !validEngines[settings.HarvesterEngine] {
		return fmt.Errorf("harvester engine must be 'gorod', 'playwright', or 'cdp' (legacy: 'chromedp'), got '%s'", settings.HarvesterEngine)
	}

	// Validate active harvester (new exclusive selection)
	validHarvesters := map[string]bool{
		"":           true, // None active
		"gorod":      true,
		"chromedp":   true,
		"playwright": true,
		"cdp":        true,
		"api":        true, // Shape API (ClearCaptcha)
	}
	if !validHarvesters[settings.ActiveHarvester] {
		return fmt.Errorf("active harvester must be '', 'gorod', 'chromedp', 'playwright', 'cdp', or 'api', got '%s'", settings.ActiveHarvester)
	}

	return nil
}

// ParseProxies parses the ProxyInput field into a slice of proxy strings
func (bs *BotSettings) ParseProxies() []string {
	if bs.UseLocalhost || strings.TrimSpace(bs.ProxyInput) == "" {
		return []string{} // Empty = localhost mode
	}

	var proxies []string
	lines := strings.Split(bs.ProxyInput, "\n")

	for _, line := range lines {
		line = strings.TrimSpace(line)
		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Validate format: host:port:username:password
		parts := strings.Split(line, ":")
		if len(parts) == 4 {
			proxies = append(proxies, line)
		}
	}

	return proxies
}

// ValidateProxyFormat validates the proxy input format
func (bs *BotSettings) ValidateProxyFormat() error {
	if bs.UseLocalhost {
		return nil // No validation needed for localhost mode
	}

	if strings.TrimSpace(bs.ProxyInput) == "" {
		return nil // Empty is valid (will use localhost)
	}

	lines := strings.Split(bs.ProxyInput, "\n")
	invalidLines := []string{}

	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.Split(line, ":")
		if len(parts) != 4 {
			invalidLines = append(invalidLines, fmt.Sprintf("Line %d: %s", i+1, line))
		}
	}

	if len(invalidLines) > 0 {
		return fmt.Errorf("Invalid proxy format:\n%s\n\nExpected: host:port:username:password",
			strings.Join(invalidLines, "\n"))
	}

	return nil
}
