package harvest

import (
	"cookie-farmer-go/internal/sensor"
	"fmt"
	"net/http"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
	"go.uber.org/zap"
)

// Harvester handles cookie harvesting from Target.com
type Harvester struct {
	baseURL   string
	logger    *zap.Logger
	collector *sensor.Collector
}

// HarvestResult represents the result of a cookie harvest
type HarvestResult struct {
	Cookies    []*http.Cookie
	SensorData *sensor.SensorData
	Success    bool
	Error      error
}

// NewHarvester creates a new Target cookie harvester
func NewHarvester(baseURL string, logger *zap.Logger) *Harvester {
	return &Harvester{
		baseURL:   baseURL,
		logger:    logger,
		collector: sensor.NewCollector(logger),
	}
}

// Harvest performs cookie harvesting from Target.com
func (h *Harvester) Harvest(page *rod.Page) (*HarvestResult, error) {
	h.logger.Info("Starting cookie harvest")

	result := &HarvestResult{
		Success: false,
	}

	// Navigate to Target homepage
	err := h.navigateToHomepage(page)
	if err != nil {
		result.Error = fmt.Errorf("failed to navigate to homepage: %w", err)
		return result, result.Error
	}

	// Wait for page to fully load
	time.Sleep(2 * time.Second)

	// Collect sensor data (simulate human behavior)
	sensorData, err := h.collector.CollectSensorData(page)
	if err != nil {
		h.logger.Warn("Failed to collect sensor data", zap.Error(err))
		// Continue anyway - sensor data is optional
	}
	result.SensorData = sensorData

	// Browse a product page for more cookies
	err = h.browseProductPage(page)
	if err != nil {
		h.logger.Warn("Failed to browse product page", zap.Error(err))
		// Continue anyway
	}

	// Extract cookies
	cookies, err := h.extractCookies(page)
	if err != nil {
		result.Error = fmt.Errorf("failed to extract cookies: %w", err)
		return result, result.Error
	}

	result.Cookies = cookies
	result.Success = true

	h.logger.Info("Cookie harvest complete",
		zap.Int("cookie_count", len(cookies)),
		zap.Float64("sensor_quality", sensorData.Quality))

	return result, nil
}

// navigateToHomepage navigates to the Target homepage
func (h *Harvester) navigateToHomepage(page *rod.Page) error {
	h.logger.Debug("Navigating to Target homepage", zap.String("url", h.baseURL))

	err := page.Navigate(h.baseURL)
	if err != nil {
		return fmt.Errorf("navigation failed: %w", err)
	}

	// Wait for page to load
	err = page.WaitLoad()
	if err != nil {
		return fmt.Errorf("wait load failed: %w", err)
	}

	// Additional wait for dynamic content
	time.Sleep(2 * time.Second)

	return nil
}

// browseProductPage navigates to a product page
func (h *Harvester) browseProductPage(page *rod.Page) error {
	// Navigate to a popular product (Coca-Cola as example)
	productURL := h.baseURL + "/p/coca-cola-soda/-/A-13353288"
	h.logger.Debug("Browsing product page", zap.String("url", productURL))

	err := page.Navigate(productURL)
	if err != nil {
		return err
	}

	err = page.WaitLoad()
	if err != nil {
		return err
	}

	// Wait and simulate some interaction
	time.Sleep(3 * time.Second)

	return nil
}

// extractCookies extracts all cookies from the browser
func (h *Harvester) extractCookies(page *rod.Page) ([]*http.Cookie, error) {
	h.logger.Debug("Extracting cookies")

	// Get all cookies
	rodCookies, err := page.Cookies([]string{h.baseURL})
	if err != nil {
		return nil, fmt.Errorf("failed to get cookies: %w", err)
	}

	// Convert Rod cookies to http.Cookie format
	cookies := make([]*http.Cookie, 0, len(rodCookies))
	for _, rc := range rodCookies {
		cookie := &http.Cookie{
			Name:     rc.Name,
			Value:    rc.Value,
			Domain:   rc.Domain,
			Path:     rc.Path,
			Expires:  time.Unix(int64(rc.Expires), 0),
			Secure:   rc.Secure,
			HttpOnly: rc.HTTPOnly,
			SameSite: convertSameSite(string(rc.SameSite)),
		}
		cookies = append(cookies, cookie)
	}

	h.logger.Debug("Cookies extracted",
		zap.Int("count", len(cookies)))

	return cookies, nil
}

// convertSameSite converts Rod SameSite to http.SameSite
func convertSameSite(rs string) http.SameSite {
	switch rs {
	case "Strict":
		return http.SameSiteStrictMode
	case "Lax":
		return http.SameSiteLaxMode
	case "None":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteDefaultMode
	}
}

// Login attempts to login to Target with provided credentials
func (h *Harvester) Login(page *rod.Page, email, password string) error {
	h.logger.Info("Attempting Target login", zap.String("email", email))

	// Navigate to sign-in page
	signInURL := h.baseURL + "/login"
	err := page.Navigate(signInURL)
	if err != nil {
		return fmt.Errorf("failed to navigate to login: %w", err)
	}

	err = page.WaitLoad()
	if err != nil {
		return err
	}

	// Wait for login form
	time.Sleep(2 * time.Second)

	// Fill in email (this is a simplified version - adjust selectors as needed)
	emailInput, err := page.Element("#username")
	if err != nil {
		return fmt.Errorf("email input not found: %w", err)
	}

	err = emailInput.Input(email)
	if err != nil {
		return fmt.Errorf("failed to input email: %w", err)
	}

	time.Sleep(500 * time.Millisecond)

	// Fill in password
	passwordInput, err := page.Element("#password")
	if err != nil {
		return fmt.Errorf("password input not found: %w", err)
	}

	err = passwordInput.Input(password)
	if err != nil {
		return fmt.Errorf("failed to input password: %w", err)
	}

	time.Sleep(500 * time.Millisecond)

	// Click login button
	loginButton, err := page.Element("button[type='submit']")
	if err != nil {
		return fmt.Errorf("login button not found: %w", err)
	}

	err = loginButton.Click(proto.InputMouseButtonLeft, 1)
	if err != nil {
		return fmt.Errorf("failed to click login: %w", err)
	}

	// Wait for redirect
	time.Sleep(5 * time.Second)

	h.logger.Info("Login completed")

	return nil
}
