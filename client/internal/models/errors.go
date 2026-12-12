package models

import (
	"errors"
	"fmt"
)

// Common validation errors
var (
	ErrMissingEmail        = errors.New("email is required")
	ErrMissingPassword     = errors.New("password is required")
	ErrMissingName         = errors.New("first name and last name are required")
	ErrMissingShippingInfo = errors.New("shipping information is incomplete")
	ErrMissingBillingInfo  = errors.New("billing information is incomplete")
	ErrMissingPaymentInfo  = errors.New("payment information is required")
	ErrInvalidProduct      = errors.New("invalid product information")
	ErrInvalidSKU          = errors.New("invalid SKU format")
	ErrInvalidTCIN         = errors.New("invalid TCIN format")
)

// API-related errors
var (
	ErrProductNotFound     = errors.New("product not found")
	ErrProductOutOfStock   = errors.New("product is out of stock")
	ErrInvalidCredentials  = errors.New("invalid credentials")
	ErrAccountSuspended    = errors.New("account is suspended")
	ErrAccountBanned       = errors.New("account is banned")
	ErrSessionExpired      = errors.New("session has expired")
	ErrRateLimitExceeded   = errors.New("rate limit exceeded")
	ErrShapeChallenge      = errors.New("shape security challenge detected")
	ErrAddToCartFailed     = errors.New("failed to add item to cart")
	ErrCheckoutFailed      = errors.New("checkout failed")
	ErrPaymentDeclined     = errors.New("payment was declined")
	ErrAddressInvalid      = errors.New("address is invalid")
)

// Cookie-related errors
var (
	ErrNoCookiesAvailable  = errors.New("no cookies available in pool")
	ErrCookieExpired       = errors.New("cookie has expired")
	ErrCookieInvalid       = errors.New("cookie is invalid or corrupted")
	ErrCookieBlacklisted   = errors.New("cookie has been blacklisted")
)

// Network-related errors
var (
	ErrNetworkTimeout      = errors.New("network request timed out")
	ErrConnectionFailed    = errors.New("failed to establish connection")
	ErrProxyFailed         = errors.New("proxy connection failed")
	ErrTLSHandshakeFailed  = errors.New("TLS handshake failed")
)

// APIError represents a structured API error response
type APIError struct {
	Code      int    `json:"code"`
	Message   string `json:"message"`
	Details   string `json:"details,omitempty"`
	Timestamp int64  `json:"timestamp"`
	RequestID string `json:"request_id,omitempty"`
}

func (e APIError) Error() string {
	if e.Details != "" {
		return fmt.Sprintf("API Error %d: %s - %s", e.Code, e.Message, e.Details)
	}
	return fmt.Sprintf("API Error %d: %s", e.Code, e.Message)
}

// IsRetryableError determines if an error should trigger a retry
func IsRetryableError(err error) bool {
	switch err {
	case ErrNetworkTimeout, ErrConnectionFailed, ErrProxyFailed:
		return true
	case ErrRateLimitExceeded:
		return true  // With backoff
	case ErrSessionExpired:
		return true  // After refreshing session
	case ErrCookieExpired, ErrCookieInvalid:
		return true  // After getting new cookies
	}
	
	// Check if it's an APIError with retryable status code
	if apiErr, ok := err.(APIError); ok {
		return isRetryableHTTPStatus(apiErr.Code)
	}
	
	return false
}

// isRetryableHTTPStatus checks if an HTTP status code is retryable
func isRetryableHTTPStatus(code int) bool {
	switch code {
	case 429: // Too Many Requests
		return true
	case 500, 502, 503, 504: // Server errors
		return true
	case 408: // Request Timeout
		return true
	}
	return false
}

// IsShapeError checks if an error is related to Shape Security
func IsShapeError(err error) bool {
	return err == ErrShapeChallenge
}

// IsAccountError checks if an error is related to account issues
func IsAccountError(err error) bool {
	switch err {
	case ErrAccountSuspended, ErrAccountBanned, ErrInvalidCredentials:
		return true
	}
	return false
}

// IsCookieError checks if an error is related to cookie issues
func IsCookieError(err error) bool {
	switch err {
	case ErrNoCookiesAvailable, ErrCookieExpired, ErrCookieInvalid, ErrCookieBlacklisted:
		return true
	}
	return false
}