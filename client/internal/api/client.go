package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"eclipse-gui/internal/cookies"
	"eclipse-gui/internal/models"
)

// Client handles API communication with Target.com
type Client struct {
	httpClient     *http.Client
	cookiePool     *cookies.CookiePool
	logger         *zap.Logger
	config         ClientConfig
	rateLimiter    *RateLimiter
	sessionData     *SessionData
	authManager     *AuthManager
	profileManager  *ProfileManager
	checkoutManager *CheckoutManager
}

// ClientConfig contains configuration for the API client
type ClientConfig struct {
	BaseURL           string
	APIBaseURL        string
	GraphQLEndpoint   string
	UserAgentRotation bool
	TLSFingerprinting bool
	ProxyRotation     bool
	RetryAttempts     int
	RetryDelay        time.Duration
	RequestTimeout    time.Duration
	RateLimit         RateLimitConfig
}

// RateLimitConfig contains rate limiting configuration
type RateLimitConfig struct {
	RequestsPerMinute int
	BurstLimit        int
	Enabled           bool
}

// SessionData holds session-specific information
type SessionData struct {
	LocationID    string
	StoreID       string
	ZipCode       string
	VisitorID     string
	SessionID     string
	CSRFToken     string
	CartID        string
}

// RateLimiter implements token bucket rate limiting
type RateLimiter struct {
	tokens    chan struct{}
	refillRate time.Duration
	capacity   int
	stop      chan struct{}
}

// NewClient creates a new Target API client
func NewClient(cookiePool *cookies.CookiePool, logger *zap.Logger, config ClientConfig) (*Client, error) {
	// Initialize standard HTTP client
	// TLS fingerprinting will be handled by browser-based Shape harvesting
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			return nil
		},
	}

	// Initialize rate limiter if enabled
	var rateLimiter *RateLimiter
	if config.RateLimit.Enabled {
		rateLimiter = NewRateLimiter(config.RateLimit.RequestsPerMinute, config.RateLimit.BurstLimit)
	}

	apiClient := &Client{
		httpClient:  client,
		cookiePool:  cookiePool,
		logger:      logger,
		config:      config,
		rateLimiter: rateLimiter,
		sessionData: &SessionData{},
	}

	// Initialize authentication, profile, and checkout managers
	apiClient.authManager = NewAuthManager(apiClient, logger)
	apiClient.profileManager = NewProfileManager(apiClient, apiClient.authManager, logger)
	apiClient.checkoutManager = NewCheckoutManager(apiClient, apiClient.authManager, logger)

	logger.Info("Target API client initialized",
		zap.String("base_url", config.BaseURL),
		zap.Bool("tls_fingerprinting", config.TLSFingerprinting),
		zap.Bool("rate_limiting", config.RateLimit.Enabled))

	return apiClient, nil
}

// executeRequest executes an HTTP request with proper headers and cookies
func (c *Client) executeRequest(ctx context.Context, method, url string, body []byte, headers map[string]string) (*http.Response, []byte, error) {
	// Apply rate limiting
	if c.rateLimiter != nil {
		if err := c.rateLimiter.Wait(ctx); err != nil {
			return nil, nil, fmt.Errorf("rate limit wait failed: %w", err)
		}
	}

	// Get fresh cookie from pool
	cookie, err := c.cookiePool.GetBestCookie()
	if err != nil {
		c.logger.Warn("Failed to get cookie from pool", zap.Error(err))
		// Continue without cookies - some requests might still work
	}

	// Build request headers
	requestHeaders := c.buildHeaders(cookie, headers)

	// Create HTTP request
	var req *http.Request
	if body != nil {
		req, err = http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	} else {
		req, err = http.NewRequestWithContext(ctx, method, url, nil)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Set headers
	for key, value := range requestHeaders {
		req.Header.Set(key, value)
	}

	// Log complete request details for debugging
	c.logRequestDetails(method, url, requestHeaders, body, cookie)

	// Log request (excluding sensitive data)
	c.logger.Debug("Executing API request",
		zap.String("method", method),
		zap.String("url", url),
		zap.Int("headers_count", len(requestHeaders)),
		zap.Bool("has_cookie", cookie != nil))

	// Execute request
	response, err := c.httpClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("request execution failed: %w", err)
	}
	defer response.Body.Close()

	// Read response body
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read response body: %w", err)
	}

	c.logger.Debug("API request completed",
		zap.String("url", url),
		zap.Int("status_code", response.StatusCode),
		zap.Int("response_size", len(responseBody)))

	return response, responseBody, nil
}

// logRequestDetails logs complete request information for debugging
func (c *Client) logRequestDetails(method, url string, headers map[string]string, body []byte, cookie *cookies.Cookie) {
	var sb strings.Builder

	sb.WriteString("\n" + strings.Repeat("=", 80) + "\n")
	sb.WriteString("🔍 HTTP REQUEST DETAILS\n")
	sb.WriteString(strings.Repeat("=", 80) + "\n\n")

	// Request line
	sb.WriteString(fmt.Sprintf("Method: %s\n", method))
	sb.WriteString(fmt.Sprintf("URL:    %s\n\n", url))

	// Headers section
	sb.WriteString("Headers:\n")
	sb.WriteString(strings.Repeat("-", 80) + "\n")

	// Group headers by category for better readability
	shapeHeaders := make(map[string]string)
	standardHeaders := make(map[string]string)

	for key, value := range headers {
		lowerKey := strings.ToLower(key)
		if strings.HasPrefix(lowerKey, "x-gyjwza5z-") {
			shapeHeaders[key] = value
		} else {
			standardHeaders[key] = value
		}
	}

	// Log Shape headers first (most important for debugging)
	if len(shapeHeaders) > 0 {
		sb.WriteString("  [Shape Security Headers]\n")
		for key, value := range shapeHeaders {
			// Truncate very long values for readability
			displayValue := value
			if len(value) > 100 {
				displayValue = value[:100] + "... (truncated)"
			}
			sb.WriteString(fmt.Sprintf("    %-20s: %s\n", key, displayValue))
		}
		sb.WriteString("\n")
	} else {
		sb.WriteString("  ⚠️  [No Shape Security Headers]\n\n")
	}

	// Log standard headers
	sb.WriteString("  [Standard Headers]\n")
	for key, value := range standardHeaders {
		// Redact sensitive headers
		displayValue := value
		if strings.ToLower(key) == "cookie" || strings.ToLower(key) == "authorization" {
			if len(value) > 50 {
				displayValue = value[:50] + "... [REDACTED]"
			}
		} else if len(value) > 200 {
			displayValue = value[:200] + "... (truncated)"
		}
		sb.WriteString(fmt.Sprintf("    %-20s: %s\n", key, displayValue))
	}
	sb.WriteString("\n")

	// Cookie info
	if cookie != nil {
		sb.WriteString("Cookie Pool Info:\n")
		sb.WriteString(strings.Repeat("-", 80) + "\n")
		sb.WriteString(fmt.Sprintf("  Cookie ID:  %s\n", cookie.ID))
		sb.WriteString(fmt.Sprintf("  User Agent: %s\n", cookie.Profile.UserAgent))
		if cookie.Proxy != nil {
			sb.WriteString(fmt.Sprintf("  Proxy:      %s:%d\n", cookie.Proxy.Host, cookie.Proxy.Port))
		} else {
			sb.WriteString("  Proxy:      None\n")
		}
		sb.WriteString("\n")
	} else {
		sb.WriteString("⚠️  No Cookie from Pool\n\n")
	}

	// Body section
	if body != nil && len(body) > 0 {
		sb.WriteString("Request Body:\n")
		sb.WriteString(strings.Repeat("-", 80) + "\n")

		// Try to pretty print JSON
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, body, "  ", "  "); err == nil {
			sb.WriteString(prettyJSON.String())
		} else {
			// Not JSON, print raw (truncated if too long)
			bodyStr := string(body)
			if len(bodyStr) > 1000 {
				sb.WriteString(bodyStr[:1000] + "\n  ... (truncated)")
			} else {
				sb.WriteString(bodyStr)
			}
		}
		sb.WriteString("\n\n")
	} else {
		sb.WriteString("Request Body: (empty)\n\n")
	}

	sb.WriteString(strings.Repeat("=", 80) + "\n")

	// Log as info so it appears in console
	c.logger.Info(sb.String())
}

// buildHeaders creates the complete set of request headers
func (c *Client) buildHeaders(cookie *cookies.Cookie, additionalHeaders map[string]string) map[string]string {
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

// GetProduct retrieves product information by SKU or TCIN
func (c *Client) GetProduct(ctx context.Context, sku string) (*models.Product, error) {
	// First try to get TCIN from SKU lookup
	tcin, err := c.lookupTCIN(ctx, sku)
	if err != nil {
		return nil, fmt.Errorf("failed to lookup TCIN for SKU %s: %w", sku, err)
	}

	// Get detailed product information using TCIN
	return c.getProductByTCIN(ctx, tcin)
}

// lookupTCIN converts SKU to TCIN using Target's search API
func (c *Client) lookupTCIN(ctx context.Context, sku string) (string, error) {
	searchURL := fmt.Sprintf("%s/redsky/v3/pdp/search/suggest", c.config.APIBaseURL)
	
	params := map[string]interface{}{
		"q":           sku,
		"count":       1,
		"offset":      0,
		"category":    "",
		"type_ahead":  "true",
	}

	paramsJSON, _ := json.Marshal(params)
	
	headers := map[string]string{
		"Content-Type": "application/json",
		"Referer":      c.config.BaseURL,
	}

	response, body, err := c.executeRequest(ctx, "POST", searchURL, paramsJSON, headers)
	if err != nil {
		return "", err
	}

	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("search API returned status %d", response.StatusCode)
	}

	// Parse search response
	var searchResp struct {
		Data struct {
			Search struct {
				Products []struct {
					TCIN string `json:"tcin"`
					Item struct {
						TCIN string `json:"tcin"`
					} `json:"item"`
				} `json:"products"`
			} `json:"search"`
		} `json:"data"`
	}

	if err := json.Unmarshal(body, &searchResp); err != nil {
		return "", fmt.Errorf("failed to parse search response: %w", err)
	}

	if len(searchResp.Data.Search.Products) == 0 {
		return "", models.ErrProductNotFound
	}

	tcin := searchResp.Data.Search.Products[0].TCIN
	if tcin == "" {
		tcin = searchResp.Data.Search.Products[0].Item.TCIN
	}

	if tcin == "" {
		return "", fmt.Errorf("no TCIN found in search results")
	}

	c.logger.Debug("TCIN lookup successful", zap.String("sku", sku), zap.String("tcin", tcin))
	return tcin, nil
}

// getProductByTCIN retrieves detailed product information using TCIN
func (c *Client) getProductByTCIN(ctx context.Context, tcin string) (*models.Product, error) {
	productURL := fmt.Sprintf("%s/redsky/v3/pdp/tcin/%s", c.config.APIBaseURL, tcin)
	
	params := map[string]string{
		"key": "YOUR_API_KEY_HERE",
		"pricing_store_id": c.sessionData.StoreID,
		"has_financing_options": "true",
		"has_size_context": "true",
		"latitude": "",
		"longitude": "",
		"zip": c.sessionData.ZipCode,
	}

	// Build query string
	var paramPairs []string
	for key, value := range params {
		if value != "" {
			paramPairs = append(paramPairs, fmt.Sprintf("%s=%s", key, value))
		}
	}
	if len(paramPairs) > 0 {
		productURL += "?" + strings.Join(paramPairs, "&")
	}

	headers := map[string]string{
		"Referer": fmt.Sprintf("%s/p/-/A-%s", c.config.BaseURL, tcin),
	}

	response, body, err := c.executeRequest(ctx, "GET", productURL, nil, headers)
	if err != nil {
		return nil, err
	}

	if response.StatusCode == http.StatusNotFound {
		return nil, models.ErrProductNotFound
	}

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("product API returned status %d: %s", response.StatusCode, string(body))
	}

	// Parse product response
	return c.parseProductResponse(body, tcin)
}

// parseProductResponse converts Target API response to Product model
func (c *Client) parseProductResponse(body []byte, tcin string) (*models.Product, error) {
	var apiResp struct {
		Data struct {
			Product struct {
				TCIN        string `json:"tcin"`
				Item        struct {
					ProductDescription struct {
						Title           string `json:"title"`
						BulletDescription []string `json:"bullet_description"`
					} `json:"product_description"`
					ProductBrand struct {
						Name string `json:"name"`
					} `json:"product_brand"`
					PrimaryBarcode string `json:"primary_barcode"`
					EnrichmentInfo struct {
						Images []struct {
							BaseURL     string `json:"base_url"`
							Primary     string `json:"primary"`
						} `json:"images"`
					} `json:"enrichment_info"`
				} `json:"item"`
				Price struct {
					Current struct {
						Amount       float64 `json:"amount"`
						CurrencyCode string  `json:"currency_code"`
					} `json:"current_retail"`
					Regular struct {
						Amount       float64 `json:"amount"`
						CurrencyCode string  `json:"currency_code"`
					} `json:"reg_retail"`
					LocationAvailability []struct {
						LocationID string `json:"location_id"`
						Availability struct {
							Available bool    `json:"available"`
							Quantity  int     `json:"quantity"`
						} `json:"availability"`
					} `json:"location_availability"`
				} `json:"price"`
				Promotions struct {
					OnSale bool `json:"on_sale"`
				} `json:"promotions"`
			} `json:"product"`
		} `json:"data"`
	}

	if err := json.Unmarshal(body, &apiResp); err != nil {
		return nil, fmt.Errorf("failed to parse product response: %w", err)
	}

	productData := apiResp.Data.Product

	// Convert to our Product model
	product := &models.Product{
		TCIN:        productData.TCIN,
		SKU:         productData.Item.PrimaryBarcode,
		Title:       productData.Item.ProductDescription.Title,
		Brand:       productData.Item.ProductBrand.Name,
		Description: strings.Join(productData.Item.ProductDescription.BulletDescription, " "),
		Price: models.Price{
			Current:  productData.Price.Current.Amount,
			Regular:  productData.Price.Regular.Amount,
			Currency: productData.Price.Current.CurrencyCode,
			OnSale:   productData.Promotions.OnSale,
		},
		UpdatedAt: time.Now(),
	}

	// Extract images
	for _, img := range productData.Item.EnrichmentInfo.Images {
		if img.Primary != "" {
			product.Images = append(product.Images, img.BaseURL+img.Primary)
		}
	}

	// Extract availability information
	product.Availability = models.Availability{
		InStock:     false,
		OnlineOnly:  true,
		LastChecked: time.Now(),
	}

	// Check store availability
	for _, loc := range productData.Price.LocationAvailability {
		if loc.LocationID == c.sessionData.LocationID {
			product.Availability.InStock = loc.Availability.Available
			product.Availability.Quantity = loc.Availability.Quantity
			if loc.Availability.Available {
				product.Availability.OnlineOnly = false
			}
			break
		}
	}

	// Set sale price if on sale
	if product.Price.OnSale && productData.Price.Current.Amount < productData.Price.Regular.Amount {
		product.Price.Sale = productData.Price.Current.Amount
	}

	c.logger.Debug("Product parsed successfully",
		zap.String("tcin", product.TCIN),
		zap.String("title", product.Title),
		zap.Float64("price", product.Price.Current),
		zap.Bool("in_stock", product.Availability.InStock))

	return product, nil
}

// AddToCart adds a product to the shopping cart
func (c *Client) AddToCart(ctx context.Context, tcin string, quantity int) error {
	cartURL := fmt.Sprintf("%s/cart/add", c.config.APIBaseURL)
	
	payload := map[string]interface{}{
		"cart_type": "REGULAR",
		"channel_id": "10",
		"shopping_context": "DIGITAL",
		"cart_item": map[string]interface{}{
			"tcin": tcin,
			"quantity": quantity,
			"item_channel_id": "10",
		},
	}

	if c.sessionData.LocationID != "" {
		payload["location_id"] = c.sessionData.LocationID
	}

	payloadJSON, _ := json.Marshal(payload)
	
	headers := map[string]string{
		"Content-Type": "application/json",
		"Referer":      fmt.Sprintf("%s/cart", c.config.BaseURL),
		"Origin":       c.config.BaseURL,
	}

	response, body, err := c.executeRequest(ctx, "POST", cartURL, payloadJSON, headers)
	if err != nil {
		return err
	}

	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusCreated {
		// Check for specific error messages
		if strings.Contains(string(body), "out of stock") {
			return models.ErrProductOutOfStock
		}
		if strings.Contains(string(body), "not available") {
			return models.ErrProductNotFound
		}
		
		return fmt.Errorf("add to cart failed with status %d: %s", response.StatusCode, string(body))
	}

	c.logger.Info("Product added to cart successfully",
		zap.String("tcin", tcin),
		zap.Int("quantity", quantity))

	return nil
}

// GetCart retrieves the current shopping cart
func (c *Client) GetCart(ctx context.Context) (*models.Cart, error) {
	cartURL := fmt.Sprintf("%s/cart", c.config.APIBaseURL)
	
	headers := map[string]string{
		"Referer": fmt.Sprintf("%s/cart", c.config.BaseURL),
	}

	response, body, err := c.executeRequest(ctx, "GET", cartURL, nil, headers)
	if err != nil {
		return nil, err
	}

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("get cart failed with status %d", response.StatusCode)
	}

	// Parse cart response and convert to Cart model
	return c.parseCartResponse(body)
}

// parseCartResponse converts Target cart API response to Cart model
func (c *Client) parseCartResponse(body []byte) (*models.Cart, error) {
	var cartResp struct {
		Cart struct {
			CartID   string `json:"cart_id"`
			Subtotal struct {
				Amount       float64 `json:"amount"`
				CurrencyCode string  `json:"currency_code"`
			} `json:"subtotal"`
			Tax struct {
				Amount float64 `json:"amount"`
			} `json:"tax"`
			Shipping struct {
				Amount float64 `json:"amount"`
			} `json:"shipping"`
			Total struct {
				Amount float64 `json:"amount"`
			} `json:"total"`
			Items []struct {
				TCIN     string `json:"tcin"`
				Quantity int    `json:"quantity"`
				Item     struct {
					ProductDescription struct {
						Title string `json:"title"`
					} `json:"product_description"`
					Price struct {
						Current struct {
							Amount float64 `json:"amount"`
						} `json:"current_retail"`
					} `json:"price"`
				} `json:"item"`
			} `json:"items"`
		} `json:"cart"`
	}

	if err := json.Unmarshal(body, &cartResp); err != nil {
		return nil, fmt.Errorf("failed to parse cart response: %w", err)
	}

	cart := &models.Cart{
		ID:        cartResp.Cart.CartID,
		Subtotal:  cartResp.Cart.Subtotal.Amount,
		Tax:       cartResp.Cart.Tax.Amount,
		Shipping:  cartResp.Cart.Shipping.Amount,
		Total:     cartResp.Cart.Total.Amount,
		Currency:  cartResp.Cart.Subtotal.CurrencyCode,
		UpdatedAt: time.Now(),
		Items:     make([]models.CartItem, 0, len(cartResp.Cart.Items)),
	}

	// Convert cart items
	for _, item := range cartResp.Cart.Items {
		cartItem := models.CartItem{
			Quantity: item.Quantity,
			AddedAt:  time.Now(),
			Product: models.Product{
				TCIN:  item.TCIN,
				Title: item.Item.ProductDescription.Title,
				Price: models.Price{
					Current:  item.Item.Price.Current.Amount,
					Currency: cartResp.Cart.Subtotal.CurrencyCode,
				},
			},
		}
		cart.Items = append(cart.Items, cartItem)
	}

	return cart, nil
}

// SetSessionData updates session-specific data
func (c *Client) SetSessionData(locationID, storeID, zipCode string) {
	c.sessionData.LocationID = locationID
	c.sessionData.StoreID = storeID
	c.sessionData.ZipCode = zipCode
	
	c.logger.Debug("Session data updated",
		zap.String("location_id", locationID),
		zap.String("store_id", storeID),
		zap.String("zip_code", zipCode))
}

// LoginWithCredentials authenticates with Target using email and password
func (c *Client) LoginWithCredentials(ctx context.Context, email, password string) error {
	return c.authManager.LoginWithCredentials(ctx, email, password)
}

// SyncProfileToAccount synchronizes local profile data to Target account
func (c *Client) SyncProfileToAccount(ctx context.Context, profile *models.Profile) (*models.ProfileSyncResult, error) {
	return c.profileManager.SyncProfileToAccount(ctx, profile)
}

// ValidateAccountForCheckout validates that the account is ready for checkout
func (c *Client) ValidateAccountForCheckout(ctx context.Context) error {
	return c.profileManager.ValidateAccountForCheckout(ctx)
}

// IsAuthenticated checks if the user is currently authenticated
func (c *Client) IsAuthenticated() bool {
	return c.authManager.IsAuthenticated()
}

// GetAccountProfile retrieves the current account profile
func (c *Client) GetAccountProfile(ctx context.Context) (*models.AccountProfile, error) {
	return c.profileManager.GetAccountProfile(ctx)
}

// RefreshAuthToken refreshes the authentication token if needed
func (c *Client) RefreshAuthToken(ctx context.Context) error {
	return c.authManager.RefreshToken(ctx)
}

// ProcessCheckout processes a complete checkout flow  
func (c *Client) ProcessCheckout(ctx context.Context, shippingAddressID, billingAddressID, paymentMethodID string, testMode bool) (*CheckoutResult, error) {
	// Get current cart to build checkout request
	cart, err := c.GetCart(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get cart for checkout: %w", err)
	}

	request := &CheckoutRequest{
		CartID:            cart.ID,
		ShippingAddressID: shippingAddressID,
		BillingAddressID:  billingAddressID,
		PaymentMethodID:   paymentMethodID,
		ShippingMethod:    "standard", // Default shipping method
		ExpectedTotal:     cart.Total,
		TestMode:          testMode,
	}

	return c.checkoutManager.ProcessCheckout(ctx, request)
}

// Close closes the API client and cleans up resources
func (c *Client) Close() error {
	if c.rateLimiter != nil {
		c.rateLimiter.Stop()
	}
	
	c.logger.Info("Target API client closed")
	return nil
}

// NewRateLimiter creates a new rate limiter
func NewRateLimiter(requestsPerMinute, burstLimit int) *RateLimiter {
	rl := &RateLimiter{
		tokens:     make(chan struct{}, burstLimit),
		capacity:   burstLimit,
		refillRate: time.Minute / time.Duration(requestsPerMinute),
		stop:       make(chan struct{}),
	}

	// Fill initial tokens
	for i := 0; i < burstLimit; i++ {
		rl.tokens <- struct{}{}
	}

	// Start token refill goroutine
	go rl.refill()

	return rl
}

// Wait waits for a token to be available
func (rl *RateLimiter) Wait(ctx context.Context) error {
	select {
	case <-rl.tokens:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-rl.stop:
		return fmt.Errorf("rate limiter stopped")
	}
}

// refill adds tokens at the specified rate
func (rl *RateLimiter) refill() {
	ticker := time.NewTicker(rl.refillRate)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			select {
			case rl.tokens <- struct{}{}:
				// Token added successfully
			default:
				// Token bucket is full
			}
		case <-rl.stop:
			return
		}
	}
}

// Stop stops the rate limiter
func (rl *RateLimiter) Stop() {
	close(rl.stop)
}