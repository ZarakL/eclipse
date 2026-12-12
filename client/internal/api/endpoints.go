package api

import (
	"fmt"
	"strings"
)

// Target API endpoints and configuration
const (
	// Base URLs
	TargetBaseURL    = "https://www.target.com"
	TargetAPIBaseURL = "https://redsky.target.com"
	
	// GraphQL endpoint
	GraphQLEndpoint = "https://target.com/p/graphql"
	
	// API Keys (public keys used by Target's frontend)
	RedSkyAPIKey = "YOUR_API_KEY_HERE"
	GraphQLAPIKey = "YOUR_API_KEY_HERE"
)

// Endpoint paths
const (
	// Product endpoints
	ProductSearchPath    = "/redsky/v3/pdp/search/suggest"
	ProductDetailsPath   = "/redsky/v3/pdp/tcin/%s"  // TCIN parameter
	ProductPricePath     = "/redsky/v1/redsky_aggregations/v1/web/pdp_client_v1"
	ProductAvailabilityPath = "/redsky/v3/pdp/tcin/%s/availability"
	
	// Cart endpoints  
	CartPath           = "/cart"
	CartAddPath        = "/cart/add"
	CartUpdatePath     = "/cart/update"
	CartRemovePath     = "/cart/remove"
	CartGuestPath      = "/cart/guest"
	
	// Checkout endpoints
	CheckoutPath       = "/checkout"
	CheckoutV3Path     = "/checkout/v3"
	PaymentPath        = "/checkout/payment"
	ShippingPath       = "/checkout/shipping"
	OrderSubmitPath    = "/checkout/submit"
	
	// Account endpoints
	AuthPath           = "/auth/oauth/v2/token"
	ProfilePath        = "/profile"
	AddressPath        = "/profile/addresses"
	PaymentMethodPath  = "/profile/payment-methods"
	
	// Location endpoints
	LocationPath       = "/redsky/v1/location_details"
	StoreSearchPath    = "/redsky/v3/stores/search"
	InventoryPath      = "/redsky/v1/inventory"
	
	// Search endpoints
	SearchPath         = "/redsky/v1/redsky_aggregations/v1/web/plp_search_v1"
	AutocompletePath   = "/redsky/v1/location_details/search/autocomplete"
	
	// Session endpoints
	SessionPath        = "/session"
	VisitorPath        = "/visitor"
	
	// Recommendations
	RecommendationsPath = "/redsky/v1/recommendations"
)

// EndpointConfig contains configuration for specific endpoints
type EndpointConfig struct {
	RequireAuth      bool
	RequireCookies   bool
	RateLimited      bool
	RequireCSRF      bool
	JSONResponse     bool
	RequireLocation  bool
}

// GetEndpointConfig returns configuration for specific endpoints
func GetEndpointConfig() map[string]EndpointConfig {
	return map[string]EndpointConfig{
		ProductSearchPath: {
			RequireAuth:     false,
			RequireCookies:  true,
			RateLimited:     true,
			RequireCSRF:     false,
			JSONResponse:    true,
			RequireLocation: false,
		},
		ProductDetailsPath: {
			RequireAuth:     false,
			RequireCookies:  true,
			RateLimited:     true,
			RequireCSRF:     false,
			JSONResponse:    true,
			RequireLocation: true,
		},
		CartAddPath: {
			RequireAuth:     false,
			RequireCookies:  true,
			RateLimited:     true,
			RequireCSRF:     true,
			JSONResponse:    true,
			RequireLocation: true,
		},
		CartPath: {
			RequireAuth:     false,
			RequireCookies:  true,
			RateLimited:     false,
			RequireCSRF:     false,
			JSONResponse:    true,
			RequireLocation: false,
		},
		CheckoutV3Path: {
			RequireAuth:     true,
			RequireCookies:  true,
			RateLimited:     true,
			RequireCSRF:     true,
			JSONResponse:    true,
			RequireLocation: true,
		},
		AuthPath: {
			RequireAuth:     false,
			RequireCookies:  true,
			RateLimited:     true,
			RequireCSRF:     false,
			JSONResponse:    true,
			RequireLocation: false,
		},
	}
}

// BuildURL constructs a complete URL for an endpoint
func BuildURL(baseURL, path string, params map[string]string) string {
	url := baseURL + path
	
	if len(params) > 0 {
		url += "?"
		first := true
		for key, value := range params {
			if !first {
				url += "&"
			}
			url += fmt.Sprintf("%s=%s", key, value)
			first = false
		}
	}
	
	return url
}

// Common query parameters
var (
	// Default parameters for product API calls
	DefaultProductParams = map[string]string{
		"key":                     RedSkyAPIKey,
		"pricing_store_id":        "1771", // Default store ID (can be overridden)
		"has_financing_options":   "true",
		"has_size_context":        "true",
		"channel":                 "WEB",
		"page":                    "/p/-/A-{tcin}",
	}
	
	// Default parameters for search API calls
	DefaultSearchParams = map[string]string{
		"key":                     RedSkyAPIKey,
		"channel":                 "WEB",
		"count":                   "24",
		"offset":                  "0",
		"pricing_store_id":        "1771",
		"visitor_id":              "",
		"category":                "",
		"facets":                  "",
	}
	
	// Default parameters for cart API calls
	DefaultCartParams = map[string]string{
		"key":           RedSkyAPIKey,
		"cart_type":     "REGULAR",
		"channel_id":    "10",
		"visitor_id":    "",
		"location_id":   "",
	}
)

// Target store locations (major cities for testing)
var DefaultStoreLocations = map[string]StoreLocation{
	"new_york": {
		StoreID:    "1771",
		LocationID: "1771",
		ZipCode:    "10001",
		Name:       "Manhattan Herald Square",
		Address:    "139 W 32nd St, New York, NY 10001",
	},
	"los_angeles": {
		StoreID:    "2785",
		LocationID: "2785", 
		ZipCode:    "90028",
		Name:       "Hollywood",
		Address:    "5466 Sunset Blvd, Los Angeles, CA 90027",
	},
	"chicago": {
		StoreID:    "1294",
		LocationID: "1294",
		ZipCode:    "60601",
		Name:       "Chicago State St",
		Address:    "1 S State St, Chicago, IL 60603",
	},
	"dallas": {
		StoreID:    "2304",
		LocationID: "2304",
		ZipCode:    "75201",
		Name:       "Dallas Downtown",
		Address:    "1537 Main St, Dallas, TX 75201",
	},
}

// StoreLocation represents a Target store location
type StoreLocation struct {
	StoreID    string `json:"store_id"`
	LocationID string `json:"location_id"`
	ZipCode    string `json:"zip_code"`
	Name       string `json:"name"`
	Address    string `json:"address"`
}

// HTTP headers commonly used by Target
var CommonHeaders = map[string]string{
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
	"X-Requested-With":          "XMLHttpRequest",
}

// Content type headers for different request types
var ContentTypeHeaders = map[string]string{
	"json":      "application/json",
	"form":      "application/x-www-form-urlencoded",
	"multipart": "multipart/form-data",
}

// Shape Security related constants
const (
	// Shape cookies that need to be included
	ShapeAbckCookie  = "_abck"
	ShapeBmSzCookie  = "bm_sz"
	ShapeBmScCookie  = "ak_bmsc"
	ShapeBmSvCookie  = "bm_sv"
	
	// Shape headers
	ShapeXForwardedFor = "X-Forwarded-For"
	ShapeUserAgent     = "User-Agent"
	ShapeAcceptLang    = "Accept-Language"
)

// Error messages from Target API
var TargetAPIErrors = map[string]string{
	"PRODUCT_NOT_FOUND":       "Product not found",
	"PRODUCT_OUT_OF_STOCK":    "Product is out of stock", 
	"CART_ADD_FAILED":         "Failed to add item to cart",
	"INVALID_LOCATION":        "Invalid store location",
	"SESSION_EXPIRED":         "Session has expired",
	"RATE_LIMIT_EXCEEDED":     "Rate limit exceeded",
	"SHAPE_CHALLENGE":         "Shape security challenge detected",
	"PAYMENT_DECLINED":        "Payment was declined",
	"CHECKOUT_FAILED":         "Checkout process failed",
	"AUTH_REQUIRED":           "Authentication required",
}

// Response status codes and their meanings
var HTTPStatusMeanings = map[int]string{
	200: "OK",
	201: "Created", 
	400: "Bad Request",
	401: "Unauthorized",
	403: "Forbidden (likely Shape challenge)",
	404: "Not Found",
	429: "Too Many Requests",
	500: "Internal Server Error",
	502: "Bad Gateway",
	503: "Service Unavailable",
}

// GetDefaultHeaders returns a copy of default headers
func GetDefaultHeaders() map[string]string {
	headers := make(map[string]string)
	for k, v := range CommonHeaders {
		headers[k] = v
	}
	return headers
}

// GetStoreLocation returns store information for a given location key
func GetStoreLocation(locationKey string) (StoreLocation, bool) {
	location, exists := DefaultStoreLocations[locationKey]
	return location, exists
}

// IsShapeSecurityError checks if an error is related to Shape Security
func IsShapeSecurityError(statusCode int, responseBody string) bool {
	if statusCode == 403 {
		return true
	}
	
	// Check for Shape-related error messages in response
	shapeIndicators := []string{
		"challenge",
		"verification", 
		"protection",
		"security",
		"blocked",
		"_abck",
		"bm_sz",
	}
	
	responseBodyLower := strings.ToLower(responseBody)
	for _, indicator := range shapeIndicators {
		if strings.Contains(responseBodyLower, indicator) {
			return true
		}
	}
	
	return false
}

// BuildProductURL creates a product page URL
func BuildProductURL(baseURL, title, tcin string) string {
	// Target URL format: https://www.target.com/p/product-title/-/A-TCIN
	cleanTitle := strings.ReplaceAll(strings.ToLower(title), " ", "-")
	cleanTitle = strings.ReplaceAll(cleanTitle, "&", "and")
	return fmt.Sprintf("%s/p/%s/-/A-%s", baseURL, cleanTitle, tcin)
}

// BuildCartURL creates a cart URL
func BuildCartURL(baseURL string) string {
	return fmt.Sprintf("%s/cart", baseURL)
}

// BuildCheckoutURL creates a checkout URL
func BuildCheckoutURL(baseURL string) string {
	return fmt.Sprintf("%s/checkout", baseURL)
}