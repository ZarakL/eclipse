package browser

import (
	"cookie-farmer-go/internal/config"
	"cookie-farmer-go/internal/fingerprint"
	"fmt"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/stealth"
	"go.uber.org/zap"
)

// Manager handles browser lifecycle and pool management
type Manager struct {
	config    *config.BrowserConfig
	logger    *zap.Logger
	browsers  map[string]*BrowserInstance
	mu        sync.Mutex
	maxCycle  int
	headless  bool
}

// BrowserInstance represents a managed browser instance
type BrowserInstance struct {
	ID          string
	Browser     *rod.Browser
	Fingerprint *fingerprint.Fingerprint
	CreatedAt   time.Time
	HarvestCount int
}

// NewManager creates a new browser manager
func NewManager(cfg *config.BrowserConfig, maxCycle int, headless bool, logger *zap.Logger) *Manager {
	return &Manager{
		config:   cfg,
		logger:   logger,
		browsers: make(map[string]*BrowserInstance),
		maxCycle: maxCycle,
		headless: headless,
	}
}

// CreateBrowser launches a new Chrome browser with the given fingerprint
func (m *Manager) CreateBrowser(fp *fingerprint.Fingerprint) (*BrowserInstance, error) {
	m.logger.Info("Creating new browser instance",
		zap.String("fingerprint_id", fp.ID),
		zap.String("user_agent", fp.UserAgent))

	// Configure Chrome launcher
	l := launcher.New().
		Leakless(false).
		Bin(m.config.ChromePath).
		Headless(m.headless).
		Set("disable-blink-features", "AutomationControlled").
		Set("disable-dev-shm-usage").
		Set("no-sandbox").
		Set("disable-setuid-sandbox").
		Set("disable-web-security").
		Set("disable-features", "IsolateOrigins,site-per-process").
		Delete("enable-automation").
		Set("user-agent", fp.UserAgent).
		Set("window-size", fmt.Sprintf("%d,%d", fp.Screen.Width, fp.Screen.Height))

	// Use temporary user data directory
	if m.config.UserDataDir != "" {
		l = l.UserDataDir(m.config.UserDataDir)
	}

	// Launch browser
	url, err := l.Launch()
	if err != nil {
		return nil, fmt.Errorf("failed to launch browser: %w", err)
	}

	// Connect to browser
	browser := rod.New().ControlURL(url).MustConnect()

	// Create instance
	instance := &BrowserInstance{
		ID:          fmt.Sprintf("browser_%d", time.Now().UnixNano()),
		Browser:     browser,
		Fingerprint: fp,
		CreatedAt:   time.Now(),
		HarvestCount: 0,
	}

	m.mu.Lock()
	m.browsers[instance.ID] = instance
	m.mu.Unlock()

	m.logger.Info("Browser created successfully",
		zap.String("browser_id", instance.ID))

	return instance, nil
}

// GetPage creates a new page with fingerprint applied
func (m *Manager) GetPage(instance *BrowserInstance) (*rod.Page, error) {
	page := stealth.MustPage(instance.Browser)

	// Apply fingerprint overrides
	if err := m.applyFingerprint(page, instance.Fingerprint); err != nil {
		page.Close()
		return nil, fmt.Errorf("failed to apply fingerprint: %w", err)
	}

	m.logger.Debug("Page created with fingerprint",
		zap.String("browser_id", instance.ID))

	return page, nil
}

// applyFingerprint injects fingerprint overrides into the page
func (m *Manager) applyFingerprint(page *rod.Page, fp *fingerprint.Fingerprint) error {
	script := fmt.Sprintf(`
		() => {
			// Override navigator.webdriver
			Object.defineProperty(navigator, 'webdriver', {
				get: () => undefined
			});

			// Override navigator properties
			Object.defineProperty(navigator, 'platform', {
				get: () => '%s'
			});
			Object.defineProperty(navigator, 'vendor', {
				get: () => '%s'
			});
			Object.defineProperty(navigator, 'hardwareConcurrency', {
				get: () => %d
			});
			Object.defineProperty(navigator, 'deviceMemory', {
				get: () => %d
			});
			Object.defineProperty(navigator, 'maxTouchPoints', {
				get: () => %d
			});

			// Override WebGL
			const getParameter = WebGLRenderingContext.prototype.getParameter;
			WebGLRenderingContext.prototype.getParameter = function(parameter) {
				if (parameter === 37445) return '%s';
				if (parameter === 37446) return '%s';
				return getParameter.call(this, parameter);
			};

			// Override screen properties
			Object.defineProperty(screen, 'width', {
				get: () => %d
			});
			Object.defineProperty(screen, 'height', {
				get: () => %d
			});
			Object.defineProperty(screen, 'availWidth', {
				get: () => %d
			});
			Object.defineProperty(screen, 'availHeight', {
				get: () => %d
			});
			Object.defineProperty(screen, 'colorDepth', {
				get: () => %d
			});
			Object.defineProperty(screen, 'pixelDepth', {
				get: () => %d
			});

			// Override languages
			Object.defineProperty(navigator, 'languages', {
				get: () => %s
			});

			// Override plugins
			Object.defineProperty(navigator, 'plugins', {
				get: () => []
			});
		}
	`,
		fp.Navigator.Platform,
		fp.Navigator.Vendor,
		fp.Navigator.HardwareConcurrency,
		fp.Navigator.DeviceMemory,
		fp.Navigator.MaxTouchPoints,
		fp.WebGL.Vendor,
		fp.WebGL.Renderer,
		fp.Screen.Width,
		fp.Screen.Height,
		fp.Screen.AvailWidth,
		fp.Screen.AvailHeight,
		fp.Screen.ColorDepth,
		fp.Screen.PixelDepth,
		formatLanguages(fp.Navigator.Languages),
	)

	_, err := page.Eval(script)
	return err
}

// IncrementHarvestCount increments the harvest count for a browser
func (m *Manager) IncrementHarvestCount(instance *BrowserInstance) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	instance.HarvestCount++
	shouldCycle := instance.HarvestCount >= m.maxCycle

	m.logger.Debug("Incremented harvest count",
		zap.String("browser_id", instance.ID),
		zap.Int("count", instance.HarvestCount),
		zap.Bool("should_cycle", shouldCycle))

	return shouldCycle
}

// CloseBrowser closes and removes a browser from the pool
func (m *Manager) CloseBrowser(instance *BrowserInstance) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := instance.Browser.Close(); err != nil {
		m.logger.Warn("Failed to close browser cleanly",
			zap.String("browser_id", instance.ID),
			zap.Error(err))
	}

	delete(m.browsers, instance.ID)

	m.logger.Info("Browser closed and removed from pool",
		zap.String("browser_id", instance.ID),
		zap.Duration("uptime", time.Since(instance.CreatedAt)),
		zap.Int("total_harvests", instance.HarvestCount))

	return nil
}

// CloseAll closes all browsers
func (m *Manager) CloseAll() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for id, instance := range m.browsers {
		if err := instance.Browser.Close(); err != nil {
			m.logger.Warn("Failed to close browser",
				zap.String("browser_id", id),
				zap.Error(err))
		}
	}

	m.browsers = make(map[string]*BrowserInstance)
	m.logger.Info("All browsers closed")

	return nil
}

// formatLanguages formats language array for JavaScript
func formatLanguages(langs []string) string {
	if len(langs) == 0 {
		return `["en-US", "en"]`
	}

	result := "["
	for i, lang := range langs {
		if i > 0 {
			result += ", "
		}
		result += fmt.Sprintf(`"%s"`, lang)
	}
	result += "]"
	return result
}
