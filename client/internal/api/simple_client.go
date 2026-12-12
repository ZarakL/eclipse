package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"go.uber.org/zap"

	"eclipse-gui/internal/cookies"
	"eclipse-gui/internal/models"
)

// SimpleClient handles API communication with Target.com using standard net/http
type SimpleClient struct {
	httpClient     *http.Client
	cookiePool     *cookies.CookiePool
	logger         *zap.Logger
	config         ClientConfig
	sessionData    *SessionData
	authManager    *SimpleAuthManager
	profileManager *SimpleProfileManager
}

// NewSimpleClient creates a new Target API client using standard HTTP
func NewSimpleClient(cookiePool *cookies.CookiePool, logger *zap.Logger, config ClientConfig) (*SimpleClient, error) {
	// Create HTTP client with proper configuration
	client := &http.Client{
		Timeout: config.RequestTimeout,
		Transport: &http.Transport{
			MaxIdleConns:        100,
			MaxIdleConnsPerHost: 10,
			IdleConnTimeout:     90 * time.Second,
		},
	}

	apiClient := &SimpleClient{
		httpClient:  client,
		cookiePool:  cookiePool,
		logger:      logger,
		config:      config,
		sessionData: &SessionData{},
	}

	// Initialize authentication and profile managers
	apiClient.authManager = NewSimpleAuthManager(apiClient, logger)
	apiClient.profileManager = NewSimpleProfileManager(apiClient, apiClient.authManager, logger)

	logger.Info("Simple Target API client initialized",
		zap.String("base_url", config.BaseURL))

	return apiClient, nil
}

// executeRequest executes an HTTP request with proper headers and cookies
func (c *SimpleClient) executeRequest(ctx context.Context, method, url string, body []byte, headers map[string]string) (*http.Response, []byte, error) {
	// Create request
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Get fresh cookie from pool if available
	cookie, err := c.cookiePool.GetBestCookie()
	if err != nil {
		c.logger.Debug("Failed to get cookie from pool, continuing without cookies", zap.Error(err))
	}

	// Build request headers
	requestHeaders := c.buildHeaders(cookie, headers)
	for key, value := range requestHeaders {
		req.Header.Set(key, value)
	}

	// Log request (excluding sensitive data)
	c.logger.Debug("Executing API request",
		zap.String("method", method),
		zap.String("url", url),
		zap.Int("headers_count", len(requestHeaders)),
		zap.Bool("has_cookie", cookie != nil))

	// Execute request
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("request execution failed: %w", err)
	}
	defer resp.Body.Close()

	// Read response body
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read response body: %w", err)
	}

	c.logger.Debug("API request completed",
		zap.String("url", url),
		zap.Int("status_code", resp.StatusCode),
		zap.Int("response_size", len(respBody)))

	return resp, respBody, nil
}

// buildHeaders creates the complete set of request headers
func (c *SimpleClient) buildHeaders(cookie *cookies.Cookie, additionalHeaders map[string]string) map[string]string {
	headers := map[string]string{
		"Accept":                    "application/json, text/plain, */*",
		"Accept-Language":           "en-US,en;q=0.9",
		"Accept-Encoding":           "gzip, deflate, br",
		"Cache-Control":             "no-cache",
		"Pragma":                    "no-cache",
		"Sec-Ch-Ua":                 `"Not_A Brand";v="8", "Chromium";v="120", "Google Chrome";v="120"`,
		"Sec-Ch-Ua-Mobile":          "?0",
		"Sec-Ch-Ua-Platform":        `"Windows"`,
		"Sec-Fetch-Dest":            "empty",
		"Sec-Fetch-Mode":            "cors",
		"Sec-Fetch-Site":            "same-origin",
		"User-Agent":                "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
		"X-Requested-With":          "XMLHttpRequest",
	}

	// Add cookies if available
	if cookie != nil {
		cookieHeaders := cookie.GetCookieHeaders()
		for key, value := range cookieHeaders {
			headers[key] = value
		}

		// Use user agent from cookie profile if available
		if cookie.Profile.UserAgent != "" {
			headers["User-Agent"] = cookie.Profile.UserAgent
		}
	}

	// Add session-specific headers
	if c.sessionData.VisitorID != "" {
		headers["X-Visitor-Id"] = c.sessionData.VisitorID
	}
	if c.sessionData.CSRFToken != "" {
		headers["X-CSRF-Token"] = c.sessionData.CSRFToken
	}

	// Add additional headers (can override defaults)
	for key, value := range additionalHeaders {
		headers[key] = value
	}

	return headers
}

// Implement the same interface as the main client
func (c *SimpleClient) LoginWithCredentials(ctx context.Context, email, password string) error {
	return c.authManager.LoginWithCredentials(ctx, email, password)
}

func (c *SimpleClient) SyncProfileToAccount(ctx context.Context, profile *models.Profile) (*models.ProfileSyncResult, error) {
	return c.profileManager.SyncProfileToAccount(ctx, profile)
}

func (c *SimpleClient) ValidateAccountForCheckout(ctx context.Context) error {
	return c.profileManager.ValidateAccountForCheckout(ctx)
}

func (c *SimpleClient) IsAuthenticated() bool {
	return c.authManager.IsAuthenticated()
}

func (c *SimpleClient) GetAccountProfile(ctx context.Context) (*models.AccountProfile, error) {
	return c.profileManager.GetAccountProfile(ctx)
}

func (c *SimpleClient) RefreshAuthToken(ctx context.Context) error {
	return c.authManager.RefreshToken(ctx)
}

func (c *SimpleClient) SetSessionData(locationID, storeID, zipCode string) {
	c.sessionData.LocationID = locationID
	c.sessionData.StoreID = storeID
	c.sessionData.ZipCode = zipCode
	
	c.logger.Debug("Session data updated",
		zap.String("location_id", locationID),
		zap.String("store_id", storeID),
		zap.String("zip_code", zipCode))
}

func (c *SimpleClient) GetProduct(ctx context.Context, sku string) (*models.Product, error) {
	// Simplified product lookup for testing
	c.logger.Info("Product lookup", zap.String("sku", sku))
	
	// Create a mock product for testing
	product := &models.Product{
		SKU:   sku,
		TCIN:  "12345678",
		Title: "Test Product for Authentication Flow",
		Brand: "Test Brand",
		Price: models.Price{
			Current:  29.99,
			Currency: "USD",
		},
		Availability: models.Availability{
			InStock:     true,
			LastChecked: time.Now(),
		},
		UpdatedAt: time.Now(),
	}
	
	return product, nil
}

func (c *SimpleClient) AddToCart(ctx context.Context, tcin string, quantity int) error {
	c.logger.Info("Add to cart", zap.String("tcin", tcin), zap.Int("quantity", quantity))
	// Mock successful add to cart
	return nil
}

func (c *SimpleClient) GetCart(ctx context.Context) (*models.Cart, error) {
	// Mock cart for testing
	cart := &models.Cart{
		ID:        "test_cart_123",
		Subtotal:  29.99,
		Tax:       2.60,
		Shipping:  0.00,
		Total:     32.59,
		Currency:  "USD",
		UpdatedAt: time.Now(),
		Items: []models.CartItem{
			{
				Quantity: 1,
				AddedAt:  time.Now(),
				Product: models.Product{
					TCIN:  "12345678",
					Title: "Test Product",
					Price: models.Price{Current: 29.99, Currency: "USD"},
				},
			},
		},
	}
	
	return cart, nil
}

func (c *SimpleClient) ProcessCheckout(ctx context.Context, shippingAddressID, billingAddressID, paymentMethodID string, testMode bool) (*CheckoutResult, error) {
	c.logger.Info("Processing checkout",
		zap.String("shipping_id", shippingAddressID),
		zap.String("billing_id", billingAddressID),
		zap.String("payment_id", paymentMethodID),
		zap.Bool("test_mode", testMode))
	
	// Mock successful checkout
	result := &CheckoutResult{
		Success:     true,
		OrderID:     fmt.Sprintf("TEST_ORDER_%d", time.Now().Unix()),
		OrderNumber: fmt.Sprintf("TO-%d", time.Now().Unix()),
		Total:       32.59,
		Status:      "test_completed",
		Message:     "Checkout flow completed successfully (test mode)",
		CompletedAt: time.Now(),
	}
	
	if testMode {
		result.Message += " - No real order was placed"
	}
	
	return result, nil
}

func (c *SimpleClient) Close() error {
	c.logger.Info("Simple Target API client closed")
	return nil
}