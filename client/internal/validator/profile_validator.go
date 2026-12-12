package validator

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"strings"
	"time"

	"eclipse-gui/internal/storage"
)

const (
	// API endpoints
	GuestAddressesPath    = "https://api.target.com/guest_addresses/v1/addresses"
	GuestPaymentCardsPath = "https://api.target.com/guest_payments/v1/payment_cards"
	WalletTendersPath     = "https://profile.target.com/WalletWEB/wallet/v5/tenders?type=PC"

	// API Key from HAR file
	GuestAPIKey = "YOUR_API_KEY_HERE"
)

// ProfileValidator handles profile validation and synchronization
type ProfileValidator struct {
	client            *http.Client
	apiKey            string
	logFunc           func(string, ...interface{})
	proxyGroupStorage *storage.ProxyGroupStorage
}

// ValidationResult contains validation and sync results
type ValidationResult struct {
	Success                 bool
	ShippingAddressExists   bool     // True if address exists and matches task JSON
	BillingAddressExists    bool     // True if address exists and matches task JSON
	PaymentMethodExists     bool     // True if payment exists and matches task JSON
	DefaultsSetSuccessfully bool     // True if all "set as default" calls succeeded
	DefaultSettingWarnings  []string // Non-critical warnings about defaults
	Errors                  []string
	ShippingAddressID       string // Target address_id of the synced shipping address
	BillingAddressID        string // Target address_id of the synced billing address (freshly created when missing)
}

// CurrentProfile contains account's current profile data
type CurrentProfile struct {
	Addresses      []AccountAddress
	PaymentMethods []AccountPaymentMethod
}

// AccountAddress represents an address on the account
type AccountAddress struct {
	AddressID      string `json:"address_id"`
	AddressType    string `json:"address_type"`
	AddressLine1   string `json:"address_line1"`
	AddressLine2   string `json:"address_line2"`
	City           string `json:"city"`
	State          string `json:"state"`
	ZipCode        string `json:"zip_code"`
	Country        string `json:"country"`
	FirstName      string `json:"first_name"`
	LastName       string `json:"last_name"`
	PhoneNumber    string `json:"phone_number"`
	DefaultAddress bool   `json:"default_address"`
}

// AccountPaymentMethod represents a payment method on the account
type AccountPaymentMethod struct {
	CardID         string `json:"card_id"`
	CardNumber     string `json:"card_number"`
	CardType       string `json:"card_type"`
	ExpiryMonth    string `json:"expiry_month"`
	ExpiryYear     string `json:"expiry_year"`
	CardName       string `json:"card_name"`
	DefaultPayment bool   `json:"default_payment"`
	BillingAddress struct {
		AddressID string `json:"address_id"`
	} `json:"billing_address"`
}

// AddressesResponse is the wrapper for GET addresses API
type AddressesResponse struct {
	MetaData struct {
		TotalCount int    `json:"total_count"`
		GuestType  string `json:"guest_type"`
	} `json:"meta_data"`
	GuestProfileID string `json:"guest_profile_id"`
	Addresses      []struct {
		Address AccountAddress `json:"address"`
	} `json:"addresses"`
}

// PaymentCardsResponse is the wrapper for GET payment cards API
type PaymentCardsResponse struct {
	MetaData struct {
		Count     int    `json:"count"`
		GuestType string `json:"guest_type"`
	} `json:"meta_data"`
	GuestProfileID string                 `json:"guest_profile_id"`
	Cards          []AccountPaymentMethod `json:"cards"`
}

// ScopeError indicates OAuth token scope is insufficient for an operation
type ScopeError struct {
	Operation string // e.g., "add_payment_method"
	Required  string // e.g., "ecom.med or higher"
	Current   string // e.g., "ecom.low"
	Message   string
}

func (e *ScopeError) Error() string {
	return fmt.Sprintf("%s: requires '%s' but token has '%s'", e.Operation, e.Required, e.Current)
}

func (e *ScopeError) IsScopeError() bool {
	return true
}

// NewProfileValidator creates a new profile validator
func NewProfileValidator(proxyGroupStorage *storage.ProxyGroupStorage) *ProfileValidator {
	return &ProfileValidator{
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
		apiKey:            GuestAPIKey,
		proxyGroupStorage: proxyGroupStorage,
	}
}

// makeProxiedClient creates an HTTP client routed through the given proxy
func (pv *ProfileValidator) makeProxiedClient(p *storage.Proxy) (*http.Client, error) {
	proxyURL, err := url.Parse(storage.FormatProxyURL(p))
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
	}, nil
}

// ValidateAndSyncProfileWithRetry wraps ValidateAndSyncProfile with proxy retry logic.
// Attempt 1 is direct (no proxy). If it fails, attempts 2-10 cycle through the
// task's assigned proxy group (proxyGroupID) — reusing proxies with modulo when
// the group has fewer than 9 entries. The task's group is the ONLY source of
// retry proxies; other groups are never touched. If proxyGroupID is empty, the
// group is missing, or the group has no proxies, no retries are attempted.
func (pv *ProfileValidator) ValidateAndSyncProfileWithRetry(
	account *storage.Account,
	profile *storage.Profile,
	proxyGroupID string,
) (*ValidationResult, error) {
	// Attempt 1: direct (no proxy)
	result, err := pv.ValidateAndSyncProfile(account, profile)
	if err == nil && result.Success {
		return result, nil
	}
	firstErr := err

	if pv.proxyGroupStorage == nil {
		return result, firstErr
	}
	if proxyGroupID == "" {
		pv.log("Profile sync failed direct; task has no proxy_group_id assigned — no retries")
		return result, firstErr
	}

	group, getErr := pv.proxyGroupStorage.Get(proxyGroupID)
	if getErr != nil || group == nil {
		pv.log("Profile sync failed direct; proxy group %q not found (%v) — no retries", proxyGroupID, getErr)
		return result, firstErr
	}
	if len(group.Proxies) == 0 {
		pv.log("Profile sync failed direct; proxy group %q (%s) is empty — no retries", group.Name, proxyGroupID)
		return result, firstErr
	}

	pv.log("Profile sync failed direct, retrying with proxies from group %q (%d proxies, up to 10 attempts)...",
		group.Name, len(group.Proxies))

	// Random starting offset so we don't always begin with the same proxy.
	startIdx := rand.Intn(len(group.Proxies))

	// Attempts 2-10: cycle through the group's proxies. If the group has fewer
	// than 9 proxies they get reused.
	for attempt := 2; attempt <= 10; attempt++ {
		p := group.Proxies[(startIdx+attempt-2)%len(group.Proxies)]

		proxiedClient, clientErr := pv.makeProxiedClient(&p)
		if clientErr != nil {
			pv.log("  [attempt %d] bad proxy %s:%d: %v", attempt, p.Host, p.Port, clientErr)
			continue
		}

		// Swap client, run sync, restore original
		origClient := pv.client
		pv.client = proxiedClient
		pv.log("  [attempt %d/%d] trying proxy %s:%d (group=%q)", attempt, 10, p.Host, p.Port, group.Name)
		result, err = pv.ValidateAndSyncProfile(account, profile)
		pv.client = origClient

		if err == nil && result.Success {
			pv.log("  [attempt %d] profile sync succeeded via proxy %s:%d", attempt, p.Host, p.Port)
			return result, nil
		}
		pv.log("  [attempt %d] failed: %v", attempt, err)
	}

	// All 10 attempts exhausted
	pv.log("Profile sync failed after 10 attempts (group %q)", group.Name)
	return result, fmt.Errorf("profile sync failed after 10 attempts (first error: %v, last error: %v)", firstErr, err)
}

// SetLogFunc sets a logging callback for diagnostic output
func (pv *ProfileValidator) SetLogFunc(f func(string, ...interface{})) {
	pv.logFunc = f
}

// log writes a formatted message through logFunc if set, otherwise to fmt.Printf
func (pv *ProfileValidator) log(format string, args ...interface{}) {
	if pv.logFunc != nil {
		pv.logFunc(format, args...)
	}
}

// buildCookieHeader builds Cookie header from account's full browser cookies (30+)
// with auth cookie overrides, falling back to 4-cookie format if AllCookies is empty
func (pv *ProfileValidator) buildCookieHeader(account *storage.Account) string {
	return account.BuildFullCookieHeader()
}

// JWTDiagnostics holds decoded JWT fields for diagnostic logging
type JWTDiagnostics struct {
	Issuer    string `json:"iss"`
	Scope     string `json:"sco"`
	Subject   string `json:"sub"`
	SubType   string `json:"sut"`
	ExpiresAt int64  `json:"exp"`
	IssuedAt  int64  `json:"iat"`
	ClientID  string `json:"cli"`
	AuthLevel string `json:"asl"`
}

// DecodeJWTDiagnostics extracts key fields from a JWT for diagnostic logging
func DecodeJWTDiagnostics(accessToken string) (*JWTDiagnostics, error) {
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid JWT format (%d parts)", len(parts))
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("failed to decode JWT payload: %w", err)
	}

	var diag JWTDiagnostics
	if err := json.Unmarshal(payload, &diag); err != nil {
		return nil, fmt.Errorf("failed to parse JWT claims: %w", err)
	}

	return &diag, nil
}

// FormatJWTDiagnostics returns a compact diagnostic string for logging
func FormatJWTDiagnostics(token string) string {
	diag, err := DecodeJWTDiagnostics(token)
	if err != nil {
		return fmt.Sprintf("JWT_DECODE_ERR: %v", err)
	}
	expiresIn := time.Until(time.Unix(diag.ExpiresAt, 0)).Round(time.Second)
	return fmt.Sprintf("iss=%s sco=%s sut=%s cli=%s asl=%s exp_in=%s sub=%.10s...", diag.Issuer, diag.Scope, diag.SubType, diag.ClientID, diag.AuthLevel, expiresIn, diag.Subject)
}

// ParseTokenScope extracts the OAuth scope from a JWT access token
func ParseTokenScope(accessToken string) (string, error) {
	// Split JWT: header.payload.signature
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("invalid JWT format")
	}

	// Decode payload (base64)
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("failed to decode JWT payload: %w", err)
	}

	// Parse JSON
	var claims struct {
		Scope string `json:"sco"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", fmt.Errorf("failed to parse JWT claims: %w", err)
	}

	return claims.Scope, nil
}

// HasMinimumScope checks if token has sufficient scope for write operations
func HasMinimumScope(scope string) bool {
	// Check for ecom.med or ecom.high
	return strings.Contains(scope, "ecom.med") ||
		strings.Contains(scope, "ecom.high")
}

// isAddressUpdateError checks if error is the specific Target API address update error
// Target returns: {"errors":[{"error_key":"_ERR_UPDATING_ADDRESS","error_message":"Could not modify address","status":400,"error_code":2000}]}
func isAddressUpdateError(err error) bool {
	if err == nil {
		return false
	}
	errMsg := err.Error()
	// Check for the exact error_key (with underscore prefix) or error message
	return strings.Contains(errMsg, "_ERR_UPDATING_ADDRESS") ||
		strings.Contains(errMsg, "ERR_UPDATING_ADDRESS") ||
		strings.Contains(errMsg, "Could not modify address") ||
		strings.Contains(errMsg, "error_code\":2000") // Target's error code for address update failures
}

// ValidateAndSyncProfile validates and syncs account profile with task JSON
func (pv *ProfileValidator) ValidateAndSyncProfile(account *storage.Account, profile *storage.Profile) (*ValidationResult, error) {
	result := &ValidationResult{
		Success: false,
		Errors:  []string{},
	}

	fmt.Printf("🔍 [%s] Validating profile...\n", account.Email)
	pv.log("[ValidateAndSyncProfile] Starting for %s", account.Email)

	// Pre-check token scope
	scope, err := ParseTokenScope(account.AuthCookies.AccessToken)
	if err != nil {
		fmt.Printf("   ⚠️  Failed to parse token scope: %v\n", err)
		pv.log("   Failed to parse token scope: %v", err)
	} else if !HasMinimumScope(scope) {
		fmt.Printf("   ⚠️  Token has insufficient scope: %s (need ecom.med for address creation)\n", scope)
		pv.log("   Token scope insufficient: %s", scope)
		return result, &ScopeError{
			Operation: "profile_validation",
			Required:  "ecom.med or higher",
			Current:   scope,
			Message:   "Token scope insufficient for checkout - please re-login this account",
		}
	}

	pv.log("   Token scope OK: %s (token prefix: %.20s...)", scope, account.AuthCookies.AccessToken)

	// Get current profile from Target
	currentProfile, err := pv.GetCurrentProfile(account)
	if err != nil {
		pv.log("   Failed to fetch profile: %v", err)
		result.Errors = append(result.Errors, fmt.Sprintf("Failed to fetch profile: %v", err))
		return result, err
	}

	pv.log("   Fetched %d addresses and %d payment methods", len(currentProfile.Addresses), len(currentProfile.PaymentMethods))
	fmt.Printf("   ✓ Fetched %d addresses and %d payment methods\n", len(currentProfile.Addresses), len(currentProfile.PaymentMethods))

	// Validate and sync shipping address
	shippingID, shippingMatches := pv.CompareAddresses(profile.ShippingAddress, currentProfile.Addresses, "shipping")
	if !shippingMatches {
		if len(currentProfile.Addresses) > 0 {
			// Update the first existing address in place instead of delete+create.
			// This preserves the address ID that may already be baked into the
			// account's cart session as selected_profile_address_id — creating a
			// new ID and deleting the old one breaks the cart reference and causes
			// CANCEL_FRAUD "Policy - Item Demand" at checkout.
			existingID := currentProfile.Addresses[0].AddressID
			fmt.Printf("   ⚠️  Shipping address not found - updating existing ID %s in place\n", existingID)
			if err := pv.SetDefaultAddress(existingID, account, profile, "shipping"); err != nil {
				fmt.Printf("   ⚠️  In-place update failed (%v) - creating new address\n", err)
				newID, err := pv.AddShippingAddress(account, profile)
				if err != nil {
					result.Errors = append(result.Errors, fmt.Sprintf("Failed to add shipping address: %v", err))
					return result, err
				}
				shippingID = newID
				fmt.Printf("   ✓ Created shipping address (ID: %s)\n", shippingID)
			} else {
				shippingID = existingID
				fmt.Printf("   ✓ Updated shipping address in place (ID: %s)\n", shippingID)
			}
		} else {
			fmt.Printf("   ⚠️  Shipping address not found - creating new address\n")
			newID, err := pv.AddShippingAddress(account, profile)
			if err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("Failed to add shipping address: %v", err))
				return result, err
			}
			shippingID = newID
			fmt.Printf("   ✓ Created shipping address (ID: %s)\n", shippingID)
		}
	}

	// Address exists and matches - mark as exists
	result.ShippingAddressExists = true
	result.ShippingAddressID = shippingID
	fmt.Printf("   ✓ Shipping address exists and matches task JSON\n")

	// Try to set as default
	if err := pv.SetDefaultAddress(shippingID, account, profile, "shipping"); err != nil {
		if isAddressUpdateError(err) {
			// Known Target API issue - log warning but continue
			fmt.Printf("   ⚠️  Could not mark shipping as default (Target API issue): %v\n", err)
			result.DefaultSettingWarnings = append(result.DefaultSettingWarnings,
				fmt.Sprintf("shipping set-as-default: %v", err))
		} else {
			// Unknown error - fail immediately
			result.Errors = append(result.Errors, fmt.Sprintf("Failed to set default shipping: %v", err))
			return result, err
		}
	} else {
		fmt.Printf("   ✓ Shipping address marked as default\n")
	}

	// Validate and sync billing address.
	// Exclude the shipping ID from candidates so two addresses with identical
	// content (common when a task uses the same physical address for both)
	// don't collapse onto one ID — Target returns them in updated_at order,
	// and if we pick the same ID for both, the second SetDefaultAddress PUT
	// triggers _ERR_UPDATING_ADDRESS which flags the session with GSP.
	billingCandidates := filterOutAddressID(currentProfile.Addresses, shippingID)
	billingID, billingMatches := pv.CompareBillingAddresses(profile.BillingAddress, billingCandidates)
	if !billingMatches {
		fmt.Printf("   ⚠️  Billing address not found - creating new address\n")
		newID, err := pv.AddBillingAddress(account, profile)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("Failed to add billing address: %v", err))
			return result, err
		}
		billingID = newID
		fmt.Printf("   ✓ Created billing address (ID: %s)\n", billingID)
	}

	// Address exists and matches - mark as exists
	result.BillingAddressExists = true
	result.BillingAddressID = billingID
	fmt.Printf("   ✓ Billing address exists and matches task JSON\n")

	// Try to set as default. Skip when billingID == shippingID — the shipping
	// PUT above already set that address as default; a second PUT on the same
	// resource within milliseconds returns 400 _ERR_UPDATING_ADDRESS.
	if billingID != shippingID {
		if err := pv.SetDefaultAddress(billingID, account, profile, "billing"); err != nil {
			if isAddressUpdateError(err) {
				// Known Target API issue - log warning but continue
				fmt.Printf("   ⚠️  Could not mark billing as default (Target API issue): %v\n", err)
				result.DefaultSettingWarnings = append(result.DefaultSettingWarnings,
					fmt.Sprintf("billing set-as-default: %v", err))
			} else {
				// Unknown error - fail immediately
				result.Errors = append(result.Errors, fmt.Sprintf("Failed to set default billing: %v", err))
				return result, err
			}
		} else {
			fmt.Printf("   ✓ Billing address marked as default\n")
		}
	} else {
		fmt.Printf("   ✓ Billing address shares shipping ID — default already set\n")
	}

	// Validate and sync payment method
	cardLast4 := pv.getCardLast4(profile.CardInfo.CardNumber)
	cardID, cardMatches := pv.ComparePaymentMethods(cardLast4, currentProfile.PaymentMethods)
	if !cardMatches {
		fmt.Printf("   ⚠️  Payment method (ending in %s) not found - creating new card\n", cardLast4)
		newCardID, err := pv.AddPaymentMethod(account, profile, billingID)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("Failed to add payment method: %v", err))
			return result, err
		}
		cardID = newCardID
		fmt.Printf("   ✓ Created payment method (ID: %s)\n", cardID)
	}

	// Payment method exists and matches - mark as exists
	result.PaymentMethodExists = true
	fmt.Printf("   ✓ Payment method exists and matches task JSON\n")

	// Try to set as default
	if err := pv.SetDefaultPaymentMethod(cardID, account); err != nil {
		if isAddressUpdateError(err) {
			// Known Target API issue - log warning but continue
			fmt.Printf("   ⚠️  Could not mark payment as default (Target API issue): %v\n", err)
			result.DefaultSettingWarnings = append(result.DefaultSettingWarnings,
				fmt.Sprintf("payment set-as-default: %v", err))
		} else {
			// Unknown error - fail immediately
			result.Errors = append(result.Errors, fmt.Sprintf("Failed to set default payment: %v", err))
			return result, err
		}
	} else {
		fmt.Printf("   ✓ Payment method marked as default\n")
	}

	// Verify billing address on payment method matches task billing
	fmt.Printf("   🔍 Verifying billing address on payment method...\n")
	card := pv.findPaymentMethodByID(cardID, currentProfile.PaymentMethods)
	if card != nil {
		// Compare billing address on card with task billing address
		billingMatches := false
		for _, addr := range currentProfile.Addresses {
			if addr.AddressID == card.BillingAddress.AddressID {
				// Found the billing address - check if it matches task billing
				if strings.EqualFold(addr.AddressLine1, profile.BillingAddress.AddressLine1) &&
					strings.EqualFold(addr.City, profile.BillingAddress.City) &&
					strings.EqualFold(addr.State, profile.BillingAddress.State) &&
					addr.ZipCode == profile.BillingAddress.ZipCode {
					billingMatches = true
					fmt.Printf("   ✓ Billing address on payment method matches\n")
				}
				break
			}
		}

		if !billingMatches {
			// Need to update billing address on payment method
			fmt.Printf("   ⚠️  Billing address mismatch - updating payment method billing...\n")
			if err := pv.UpdatePaymentBillingAddress(cardID, billingID, card, account); err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("Failed to update billing: %v", err))
				return result, err
			}
			fmt.Printf("   ✓ Billing address updated on payment method\n")
		}
	}

	// Clean up all old payment methods that don't match task JSON
	// IMPORTANT: Do this BEFORE address cleanup to avoid billing tag conflicts
	fmt.Printf("   🧹 Cleaning up old payment methods...\n")
	if err := pv.CleanupOldPaymentMethods(account, currentProfile, cardID); err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("Failed to cleanup payment methods: %v", err))
		return result, err
	}
	fmt.Printf("   ✓ Old payment methods cleaned up\n")

	// Clean up all old addresses that don't match task JSON
	fmt.Printf("   🧹 Cleaning up old addresses...\n")

	// Re-fetch profile to get updated payment methods list for cleanup
	freshProfile, err := pv.GetCurrentProfile(account)
	if err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("Failed to fetch fresh profile for cleanup: %v", err))
		return result, err
	}

	if err := pv.CleanupOldAddresses(account, freshProfile, shippingID, billingID, cardID); err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("Failed to cleanup addresses: %v", err))
		return result, err
	}
	fmt.Printf("   ✓ Old addresses cleaned up\n")

	// Re-set all defaults after cleanup to ensure they stick
	// (Target may reset defaults during bulk deletions, especially on accounts with many addresses/payments)
	fmt.Printf("   🔄 Re-confirming all defaults after cleanup...\n")

	// Re-set shipping address as default
	if err := pv.SetDefaultAddress(shippingID, account, profile, "shipping"); err != nil {
		if isAddressUpdateError(err) {
			// Known Target API issue - log warning but continue
			fmt.Printf("   ⚠️  Could not re-confirm shipping as default (Target API issue): %v\n", err)
			result.DefaultSettingWarnings = append(result.DefaultSettingWarnings,
				fmt.Sprintf("shipping re-confirmation: %v", err))
		} else {
			// Unknown error - fail immediately
			result.Errors = append(result.Errors, fmt.Sprintf("Failed to re-confirm default shipping: %v", err))
			return result, err
		}
	}

	// Re-set billing address as default (if different from shipping)
	if billingID != shippingID {
		if err := pv.SetDefaultAddress(billingID, account, profile, "billing"); err != nil {
			if isAddressUpdateError(err) {
				// Known Target API issue - log warning but continue
				fmt.Printf("   ⚠️  Could not re-confirm billing as default (Target API issue): %v\n", err)
				result.DefaultSettingWarnings = append(result.DefaultSettingWarnings,
					fmt.Sprintf("billing re-confirmation: %v", err))
			} else {
				// Unknown error - fail immediately
				result.Errors = append(result.Errors, fmt.Sprintf("Failed to re-confirm default billing: %v", err))
				return result, err
			}
		}
	}

	// Re-set payment method as default
	if err := pv.SetDefaultPaymentMethod(cardID, account); err != nil {
		if isAddressUpdateError(err) {
			// Known Target API issue - log warning but continue
			fmt.Printf("   ⚠️  Could not re-confirm payment as default (Target API issue): %v\n", err)
			result.DefaultSettingWarnings = append(result.DefaultSettingWarnings,
				fmt.Sprintf("payment re-confirmation: %v", err))
		} else {
			// Unknown error - fail immediately
			result.Errors = append(result.Errors, fmt.Sprintf("Failed to re-confirm default payment: %v", err))
			return result, err
		}
	}

	fmt.Printf("   ✓ All defaults re-confirmed\n")

	// Final validation: Check if all components exist
	if !result.ShippingAddressExists || !result.BillingAddressExists || !result.PaymentMethodExists {
		// Critical validation failure - components are missing
		fmt.Printf("   ❌ Profile validation failed: missing required components\n")
		fmt.Printf("   Shipping: %v | Billing: %v | Payment: %v\n",
			result.ShippingAddressExists, result.BillingAddressExists, result.PaymentMethodExists)
		result.Errors = append(result.Errors, "Profile validation failed: required components missing")
		return result, fmt.Errorf("profile validation failed: required components missing")
	}

	// Check if any "set as default" operations failed
	if len(result.DefaultSettingWarnings) > 0 {
		// Non-critical warnings - all data exists, just couldn't set defaults
		result.DefaultsSetSuccessfully = false
		fmt.Printf("   ⚠️  Profile data exists and matches, but some defaults could not be set\n")
		fmt.Printf("   ℹ️  This is a Target API issue, not a validation failure\n")
		fmt.Printf("   ✓ Shipping address: EXISTS ✓\n")
		fmt.Printf("   ✓ Billing address: EXISTS ✓\n")
		fmt.Printf("   ✓ Payment method: EXISTS ✓\n")
		fmt.Printf("   ⚠️  Warnings: %d\n", len(result.DefaultSettingWarnings))

		// Log warnings to result
		for _, warning := range result.DefaultSettingWarnings {
			result.Errors = append(result.Errors, fmt.Sprintf("WARNING (non-critical): %s", warning))
		}
	} else {
		result.DefaultsSetSuccessfully = true
		fmt.Printf("   ✓ All profile data verified and defaults set successfully\n")
	}

	result.Success = true
	fmt.Printf("✅ [%s] Profile validated and synced successfully\n", account.Email)
	return result, nil
}

// GetCurrentProfile fetches current addresses and payment methods
func (pv *ProfileValidator) GetCurrentProfile(account *storage.Account) (*CurrentProfile, error) {
	profile := &CurrentProfile{}

	// Get addresses
	addresses, err := pv.getAddresses(account)
	if err != nil {
		return nil, fmt.Errorf("failed to get addresses: %w", err)
	}
	profile.Addresses = addresses

	// Get payment methods
	paymentMethods, err := pv.getPaymentMethods(account)
	if err != nil {
		return nil, fmt.Errorf("failed to get payment methods: %w", err)
	}
	profile.PaymentMethods = paymentMethods

	return profile, nil
}

// setStandardHeaders sets browser-like headers on API requests to pass Target's gateway validation
func (pv *ProfileValidator) setStandardHeaders(req *http.Request, account *storage.Account) {
	req.Header.Set("x-api-key", pv.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Origin", "https://www.target.com")
	req.Header.Set("Referer", "https://www.target.com/account")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("sec-ch-ua", `"Chromium";v="131", "Not_A Brand";v="24"`)
	req.Header.Set("sec-ch-ua-mobile", "?0")
	req.Header.Set("sec-ch-ua-platform", `"Windows"`)
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-site", "same-site")
	req.Header.Set("x-application-name", "web")
	req.Header.Set("Cookie", pv.buildCookieHeader(account))
	for key, value := range account.ShapeHeaders {
		req.Header.Set(key, value)
	}

	// --- DIAGNOSTIC LOGGING ---
	tokenStr := account.AuthCookies.AccessToken
	tokenPrefix := tokenStr
	if len(tokenPrefix) > 40 {
		tokenPrefix = tokenPrefix[:40]
	}
	tokenSuffix := ""
	if len(tokenStr) > 20 {
		tokenSuffix = tokenStr[len(tokenStr)-20:]
	}
	pv.log("   [AUTH-DIAG] Cookie accessToken: %s...%s (len=%d)", tokenPrefix, tokenSuffix, len(tokenStr))
	pv.log("   [AUTH-DIAG] JWT: %s", FormatJWTDiagnostics(tokenStr))
	pv.log("   [AUTH-DIAG] Cookie accessToken len=%d, refreshToken len=%d, idToken len=%d, visitorId=%s",
		len(account.AuthCookies.AccessToken), len(account.AuthCookies.RefreshToken),
		len(account.AuthCookies.IDToken), account.AuthCookies.VisitorID)
	pv.log("   [AUTH-DIAG] ShapeHeaders: %d keys, AllCookies: %d", len(account.ShapeHeaders), len(account.AllCookies))
	if len(account.ShapeHeaders) > 0 {
		shapeKeys := make([]string, 0, len(account.ShapeHeaders))
		for k := range account.ShapeHeaders {
			shapeKeys = append(shapeKeys, k)
		}
		pv.log("   [AUTH-DIAG] Shape keys: %v", shapeKeys)
	}
	fmt.Printf("   [AUTH-DIAG] JWT: %s\n", FormatJWTDiagnostics(tokenStr))
}

// getAddresses fetches all addresses from Target API
func (pv *ProfileValidator) getAddresses(account *storage.Account) ([]AccountAddress, error) {
	req, err := http.NewRequest("GET", GuestAddressesPath, nil)
	if err != nil {
		return nil, err
	}

	pv.setStandardHeaders(req, account)

	pv.log("   [getAddresses] GET %s (token prefix: %.20s...)", GuestAddressesPath, account.AuthCookies.AccessToken)
	pv.log("   [getAddresses] JWT: %s", FormatJWTDiagnostics(account.AuthCookies.AccessToken))

	resp, err := pv.client.Do(req)
	if err != nil {
		pv.log("   [getAddresses] HTTP error: %v", err)
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		pv.log("   [getAddresses] API returned %d: %.500s", resp.StatusCode, string(body))
		pv.log("   [getAddresses] RESPONSE HEADERS: %v", resp.Header)
		return nil, fmt.Errorf("API returned %d: %s", resp.StatusCode, string(body))
	}

	var response AddressesResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, fmt.Errorf("failed to decode: %w", err)
	}

	// Extract addresses from wrapper
	addresses := make([]AccountAddress, 0, len(response.Addresses))
	for _, item := range response.Addresses {
		addresses = append(addresses, item.Address)
	}

	return addresses, nil
}

// getPaymentMethods fetches all payment methods from Target API
func (pv *ProfileValidator) getPaymentMethods(account *storage.Account) ([]AccountPaymentMethod, error) {
	req, err := http.NewRequest("GET", GuestPaymentCardsPath, nil)
	if err != nil {
		return nil, err
	}

	pv.setStandardHeaders(req, account)

	pv.log("   [getPaymentMethods] GET %s (token prefix: %.20s...)", GuestPaymentCardsPath, account.AuthCookies.AccessToken)

	resp, err := pv.client.Do(req)
	if err != nil {
		pv.log("   [getPaymentMethods] HTTP error: %v", err)
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		pv.log("   [getPaymentMethods] API returned %d: %s", resp.StatusCode, string(body))
		return nil, fmt.Errorf("API returned %d: %s", resp.StatusCode, string(body))
	}

	var response PaymentCardsResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, fmt.Errorf("failed to decode: %w", err)
	}

	return response.Cards, nil
}

// filterOutAddressID returns a copy of addrs with the given ID removed.
// Used to prevent shipping and billing matching from collapsing onto the same
// address when the task's shipping and billing have identical content.
func filterOutAddressID(addrs []AccountAddress, excludeID string) []AccountAddress {
	if excludeID == "" {
		return addrs
	}
	out := make([]AccountAddress, 0, len(addrs))
	for _, a := range addrs {
		if a.AddressID != excludeID {
			out = append(out, a)
		}
	}
	return out
}

// CompareAddresses compares task shipping address with account addresses
func (pv *ProfileValidator) CompareAddresses(taskAddr storage.ShippingAddress, accountAddrs []AccountAddress, addrType string) (string, bool) {
	// Prefer pure-shipping type (S) to avoid stealing an SB address that billing
	// needs to stay stable. Both passes use the same content comparison.
	var firstMatch string
	for _, addr := range accountAddrs {
		if strings.EqualFold(addr.AddressLine1, taskAddr.AddressLine1) &&
			strings.EqualFold(addr.City, taskAddr.City) &&
			strings.EqualFold(addr.State, taskAddr.State) &&
			addr.ZipCode == taskAddr.ZipCode {
			t := strings.ToUpper(addr.AddressType)
			if t == "S" || t == "SHIPPING" {
				return addr.AddressID, true // ideal match
			}
			if firstMatch == "" {
				firstMatch = addr.AddressID
			}
		}
	}
	if firstMatch != "" {
		return firstMatch, true
	}
	return "", false
}

// CompareBillingAddresses compares task billing address with account addresses
func (pv *ProfileValidator) CompareBillingAddresses(taskAddr storage.BillingAddress, accountAddrs []AccountAddress) (string, bool) {
	// Prefer billing-capable types (SB or B) so the freshly-created billing address
	// is consistently picked rather than alternating with the shipping address.
	var firstMatch string
	for _, addr := range accountAddrs {
		if strings.EqualFold(addr.AddressLine1, taskAddr.AddressLine1) &&
			strings.EqualFold(addr.City, taskAddr.City) &&
			strings.EqualFold(addr.State, taskAddr.State) &&
			addr.ZipCode == taskAddr.ZipCode {
			t := strings.ToUpper(addr.AddressType)
			if t == "SB" || t == "B" || t == "BILLING" {
				return addr.AddressID, true // ideal match
			}
			if firstMatch == "" {
				firstMatch = addr.AddressID
			}
		}
	}
	if firstMatch != "" {
		return firstMatch, true
	}
	return "", false
}

// ComparePaymentMethods compares task card with account payment methods
func (pv *ProfileValidator) ComparePaymentMethods(taskLast4 string, accountCards []AccountPaymentMethod) (string, bool) {
	for _, card := range accountCards {
		// Extract last 4 from card_number (format: "****1234")
		cardLast4 := card.CardNumber
		if len(card.CardNumber) >= 4 {
			cardLast4 = card.CardNumber[len(card.CardNumber)-4:]
		}

		if cardLast4 == taskLast4 {
			return card.CardID, true
		}
	}
	return "", false
}

// AddShippingAddress creates a new shipping address on the account
func (pv *ProfileValidator) AddShippingAddress(account *storage.Account, profile *storage.Profile) (string, error) {
	payload := map[string]interface{}{
		"first_name":              profile.ShippingAddress.FirstName,
		"last_name":               profile.ShippingAddress.LastName,
		"address_line1":           profile.ShippingAddress.AddressLine1,
		"address_line2":           profile.ShippingAddress.AddressLine2,
		"city":                    profile.ShippingAddress.City,
		"state":                   profile.ShippingAddress.State,
		"zip_code":                profile.ShippingAddress.ZipCode,
		"country":                 profile.ShippingAddress.Country,
		"phone_number":            profile.ShippingAddress.PhoneNumber,
		"address_type":            "S",
		"skip_address_validation": true,
	}

	body, _ := json.Marshal(payload)
	req, err := http.NewRequest("POST", GuestAddressesPath, bytes.NewBuffer(body))
	if err != nil {
		return "", err
	}

	pv.setStandardHeaders(req, account)
	req.Header.Set("Content-Type", "application/json")

	pv.log("   [AddShippingAddress] POST %s", GuestAddressesPath)

	resp, err := pv.client.Do(req)
	if err != nil {
		pv.log("   [AddShippingAddress] HTTP error: %v", err)
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 201 && resp.StatusCode != 200 {
		respBody, _ := io.ReadAll(resp.Body)
		pv.log("   [AddShippingAddress] API returned %d: %s", resp.StatusCode, string(respBody))
		// Check for scope error specifically
		if resp.StatusCode == http.StatusForbidden && strings.Contains(string(respBody), "does not have a valid scope") {
			return "", fmt.Errorf("insufficient token scope for address creation (need ecom.med) - please re-authenticate this account. API error: %s", string(respBody))
		}
		return "", fmt.Errorf("API returned %d: %s", resp.StatusCode, string(respBody))
	}

	// Parse response to get address ID
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}

	// Extract address from wrapper
	address, ok := result["address"].(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("no address object in response")
	}

	addressID, ok := address["address_id"].(string)
	if !ok {
		return "", fmt.Errorf("no address_id in response")
	}

	return addressID, nil
}

// AddBillingAddress creates a new billing address on the account
func (pv *ProfileValidator) AddBillingAddress(account *storage.Account, profile *storage.Profile) (string, error) {
	payload := map[string]interface{}{
		"first_name":              profile.BillingAddress.FirstName,
		"last_name":               profile.BillingAddress.LastName,
		"address_line1":           profile.BillingAddress.AddressLine1,
		"address_line2":           profile.BillingAddress.AddressLine2,
		"city":                    profile.BillingAddress.City,
		"state":                   profile.BillingAddress.State,
		"zip_code":                profile.BillingAddress.ZipCode,
		"country":                 profile.BillingAddress.Country,
		"phone_number":            profile.BillingAddress.Phone,
		"address_type":            "B",
		"skip_address_validation": true,
	}

	body, _ := json.Marshal(payload)
	req, err := http.NewRequest("POST", GuestAddressesPath, bytes.NewBuffer(body))
	if err != nil {
		return "", err
	}

	pv.setStandardHeaders(req, account)
	req.Header.Set("Content-Type", "application/json")

	pv.log("   [AddBillingAddress] POST %s", GuestAddressesPath)

	resp, err := pv.client.Do(req)
	if err != nil {
		pv.log("   [AddBillingAddress] HTTP error: %v", err)
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 201 && resp.StatusCode != 200 {
		respBody, _ := io.ReadAll(resp.Body)
		pv.log("   [AddBillingAddress] API returned %d: %s", resp.StatusCode, string(respBody))
		// Check for scope error specifically
		if resp.StatusCode == http.StatusForbidden && strings.Contains(string(respBody), "does not have a valid scope") {
			return "", fmt.Errorf("insufficient token scope for billing address creation (need ecom.med) - please re-authenticate this account. API error: %s", string(respBody))
		}
		return "", fmt.Errorf("API returned %d: %s", resp.StatusCode, string(respBody))
	}

	// Parse response to get address ID
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}

	// Extract address from wrapper
	address, ok := result["address"].(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("no address object in response")
	}

	addressID, ok := address["address_id"].(string)
	if !ok {
		return "", fmt.Errorf("no address_id in response")
	}

	return addressID, nil
}

// AddPaymentMethod creates a new payment method on the account
func (pv *ProfileValidator) AddPaymentMethod(account *storage.Account, profile *storage.Profile, billingAddressID string) (string, error) {
	fmt.Printf("   💳 Adding payment method via WalletWEB API...\n")

	// Detect card type for WalletWEB API
	cardType := pv.detectCardType(profile.CardInfo.CardNumber)

	payload := map[string]interface{}{
		"cardName":              profile.CardInfo.CardName,
		"cardNumber":            profile.CardInfo.CardNumber,
		"cardSubtype":           cardType,
		"cardType":              cardType,
		"expiryMonth":           profile.CardInfo.ExpiryMonth,
		"expiryYear":            profile.CardInfo.ExpiryYear,
		"defaultPayment":        true,
		"paidMembershipCard":    false,
		"skipAddressValidation": true,
		"addressId":             billingAddressID,
	}

	body, _ := json.Marshal(payload)
	req, err := http.NewRequest("POST", WalletTendersPath, bytes.NewBuffer(body))
	if err != nil {
		return "", err
	}

	// WalletWEB uses cookie auth + key header (not Authorization bearer)
	pv.setStandardHeaders(req, account)
	req.Header.Del("Authorization")
	req.Header.Set("key", pv.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://www.target.com/account/payments/new")

	resp, err := pv.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	// Read response body for parsing and error handling
	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != 201 && resp.StatusCode != 200 {
		return "", fmt.Errorf("API returned %d: %s", resp.StatusCode, string(respBody))
	}

	// Parse response to get card ID
	var result map[string]interface{}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", err
	}

	// WalletWEB returns nested structure: result["card"]["cardId"]
	card, ok := result["card"].(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("no 'card' object in response")
	}

	cardID, ok := card["cardId"].(string)
	if !ok {
		return "", fmt.Errorf("no 'cardId' in card object")
	}

	return cardID, nil
}

// SetDefaultAddress sets an address as default by updating it with full details
func (pv *ProfileValidator) SetDefaultAddress(addressID string, account *storage.Account, profile *storage.Profile, addrType string) error {
	url := fmt.Sprintf("%s/%s", GuestAddressesPath, addressID)

	// Build full address payload (Target requires ALL fields)
	var payload map[string]interface{}
	if addrType == "billing" {
		payload = map[string]interface{}{
			"first_name":              profile.BillingAddress.FirstName,
			"last_name":               profile.BillingAddress.LastName,
			"address_line1":           profile.BillingAddress.AddressLine1,
			"address_line2":           profile.BillingAddress.AddressLine2,
			"city":                    profile.BillingAddress.City,
			"state":                   profile.BillingAddress.State,
			"zip_code":                profile.BillingAddress.ZipCode,
			"country":                 profile.BillingAddress.Country,
			"phone_number":            profile.BillingAddress.Phone,
			"address_type":            "SB", // Shipping + Billing
			"default_address":         true, // The key flag
			"skip_address_validation": true,
			"delivery_instructions":   "",
			"drop_off_location":       "",
			"building_name":           "",
			"security_code":           "",
			"call_box":                "",
			"address_category":        "",
		}
	} else {
		payload = map[string]interface{}{
			"first_name":              profile.ShippingAddress.FirstName,
			"last_name":               profile.ShippingAddress.LastName,
			"address_line1":           profile.ShippingAddress.AddressLine1,
			"address_line2":           profile.ShippingAddress.AddressLine2,
			"city":                    profile.ShippingAddress.City,
			"state":                   profile.ShippingAddress.State,
			"zip_code":                profile.ShippingAddress.ZipCode,
			"country":                 profile.ShippingAddress.Country,
			"phone_number":            profile.ShippingAddress.PhoneNumber,
			"address_type":            "SB", // Shipping + Billing
			"default_address":         true, // The key flag
			"skip_address_validation": true,
			"delivery_instructions":   "",
			"drop_off_location":       "",
			"building_name":           "",
			"security_code":           "",
			"call_box":                "",
			"address_category":        "",
		}
	}

	body, _ := json.Marshal(payload)
	req, err := http.NewRequest("PUT", url, bytes.NewBuffer(body)) // Changed to PUT
	if err != nil {
		return err
	}

	pv.setStandardHeaders(req, account)
	req.Header.Set("Content-Type", "application/json")

	pv.log("   [SetDefaultAddress] PUT %s (%s) payload=%s", url, addrType, string(body))

	resp, err := pv.client.Do(req)
	if err != nil {
		pv.log("   [SetDefaultAddress] HTTP error: %v", err)
		return err
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)

	// Log response headers that might indicate token invalidation
	if setCookie := resp.Header.Get("Set-Cookie"); setCookie != "" {
		pv.log("   [SetDefaultAddress] RESPONSE Set-Cookie: %s", setCookie)
	}
	if wwwAuth := resp.Header.Get("WWW-Authenticate"); wwwAuth != "" {
		pv.log("   [SetDefaultAddress] RESPONSE WWW-Authenticate: %s", wwwAuth)
	}

	if resp.StatusCode != 200 {
		pv.log("   [SetDefaultAddress] API returned %d: %s", resp.StatusCode, string(respBody))
		pv.log("   [SetDefaultAddress] RESPONSE HEADERS: %v", resp.Header)
		fmt.Printf("   [SetDefaultAddress-DIAG] %s returned %d: %s\n", addrType, resp.StatusCode, string(respBody))
		return fmt.Errorf("API returned %d: %s", resp.StatusCode, string(respBody))
	}

	pv.log("   [SetDefaultAddress] %s OK (200): %s", addrType, string(respBody))
	return nil
}

// SetDefaultPaymentMethod sets a payment method as default
func (pv *ProfileValidator) SetDefaultPaymentMethod(cardID string, account *storage.Account) error {
	url := fmt.Sprintf("%s/%s", GuestPaymentCardsPath, cardID)

	payload := map[string]interface{}{
		"cardId":          cardID,
		"default_payment": true,
	}

	body, _ := json.Marshal(payload)
	req, err := http.NewRequest("PATCH", url, bytes.NewBuffer(body))
	if err != nil {
		return err
	}

	pv.setStandardHeaders(req, account)
	req.Header.Set("Content-Type", "application/json")

	pv.log("   [SetDefaultPaymentMethod] PATCH %s", url)

	resp, err := pv.client.Do(req)
	if err != nil {
		pv.log("   [SetDefaultPaymentMethod] HTTP error: %v", err)
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 && resp.StatusCode != 204 {
		respBody, _ := io.ReadAll(resp.Body)
		pv.log("   [SetDefaultPaymentMethod] API returned %d: %s", resp.StatusCode, string(respBody))
		return fmt.Errorf("API returned %d: %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// getCardLast4 extracts last 4 digits from card number
func (pv *ProfileValidator) getCardLast4(cardNumber string) string {
	if len(cardNumber) < 4 {
		return cardNumber
	}
	return cardNumber[len(cardNumber)-4:]
}

// findPaymentMethodByID finds a payment method by card ID
func (pv *ProfileValidator) findPaymentMethodByID(cardID string, cards []AccountPaymentMethod) *AccountPaymentMethod {
	for i := range cards {
		if cards[i].CardID == cardID {
			return &cards[i]
		}
	}
	return nil
}

// UpdatePaymentBillingAddress updates the billing address on a payment method
func (pv *ProfileValidator) UpdatePaymentBillingAddress(cardID string, billingAddressID string, card *AccountPaymentMethod, account *storage.Account) error {
	url := fmt.Sprintf("%s/%s?type=PC", GuestPaymentCardsPath, cardID)

	payload := map[string]interface{}{
		"card_name":               card.CardName,
		"expiry_month":            card.ExpiryMonth,
		"expiry_year":             card.ExpiryYear,
		"paid_membership_card":    false,
		"default_payment":         true,
		"skip_address_validation": true,
		"address_id":              billingAddressID,
	}

	body, _ := json.Marshal(payload)
	req, err := http.NewRequest("PUT", url, bytes.NewBuffer(body))
	if err != nil {
		return err
	}

	pv.setStandardHeaders(req, account)
	req.Header.Set("Content-Type", "application/json")

	pv.log("   [UpdatePaymentBillingAddress] PUT %s", url)

	resp, err := pv.client.Do(req)
	if err != nil {
		pv.log("   [UpdatePaymentBillingAddress] HTTP error: %v", err)
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		respBody, _ := io.ReadAll(resp.Body)
		pv.log("   [UpdatePaymentBillingAddress] API returned %d: %s", resp.StatusCode, string(respBody))
		return fmt.Errorf("API returned %d: %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// DeleteAddress deletes an address from the account
func (pv *ProfileValidator) DeleteAddress(addressID string, account *storage.Account) error {
	url := fmt.Sprintf("%s/%s", GuestAddressesPath, addressID)

	req, err := http.NewRequest("DELETE", url, nil)
	if err != nil {
		return err
	}

	pv.setStandardHeaders(req, account)

	resp, err := pv.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// SUCCESS: 200 or 204 status
	if resp.StatusCode == 200 || resp.StatusCode == 204 {
		return nil
	}

	// SUCCESS: 404 means address already deleted (happens after payment method cleanup)
	if resp.StatusCode == 404 {
		fmt.Printf("   ℹ️  Address already deleted (404)\n")
		return nil
	}

	// ERROR: Any other status
	respBody, _ := io.ReadAll(resp.Body)
	return fmt.Errorf("API returned %d: %s", resp.StatusCode, string(respBody))
}

// DeletePaymentMethod deletes a payment method from the account
func (pv *ProfileValidator) DeletePaymentMethod(cardID string, account *storage.Account) error {
	url := fmt.Sprintf("%s/%s", GuestPaymentCardsPath, cardID)

	req, err := http.NewRequest("DELETE", url, nil)
	if err != nil {
		return err
	}

	pv.setStandardHeaders(req, account)

	resp, err := pv.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 && resp.StatusCode != 204 {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("API returned %d: %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// LinkAddressToPaymentMethod links a billing address to a payment method
func (pv *ProfileValidator) LinkAddressToPaymentMethod(cardID string, addressID string, card *AccountPaymentMethod, account *storage.Account) error {
	url := fmt.Sprintf("%s/%s?type=PC", GuestPaymentCardsPath, cardID)

	payload := map[string]interface{}{
		"card_name":               card.CardName,
		"expiry_month":            card.ExpiryMonth,
		"expiry_year":             card.ExpiryYear,
		"paid_membership_card":    false,
		"default_payment":         card.DefaultPayment,
		"skip_address_validation": true,
		"address_id":              addressID,
	}

	body, _ := json.Marshal(payload)
	req, err := http.NewRequest("PUT", url, bytes.NewBuffer(body))
	if err != nil {
		return err
	}

	pv.setStandardHeaders(req, account)
	req.Header.Set("Content-Type", "application/json")

	resp, err := pv.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("API returned %d: %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// DeleteAddressWithBillingTag deletes an address that has a billing tag
// by unlinking it from payment methods first
func (pv *ProfileValidator) DeleteAddressWithBillingTag(
	addressID string,
	correctAddressID string,
	paymentMethodID string,
	card *AccountPaymentMethod,
	account *storage.Account,
	profile *storage.Profile,
) error {
	// Step 1: Set problematic address as default
	err := pv.SetDefaultAddress(addressID, account, profile, "billing")
	if err != nil {
		// If 404, address is already deleted - skip remaining steps
		if strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "_ERR_ADDRESS_NOT_FOUND") {
			fmt.Printf("   ℹ️  Address already deleted during payment cleanup\n")
			return nil
		}
		return fmt.Errorf("failed to set address as default: %w", err)
	}

	// Step 2: Link this address to the payment method
	if err := pv.LinkAddressToPaymentMethod(paymentMethodID, addressID, card, account); err != nil {
		return fmt.Errorf("failed to link address to payment: %w", err)
	}

	// Step 3: Link the correct address to the payment method
	// This unlinks the old address (removes billing tag)
	if err := pv.LinkAddressToPaymentMethod(paymentMethodID, correctAddressID, card, account); err != nil {
		return fmt.Errorf("failed to unlink old address: %w", err)
	}

	// Step 4: Now delete the old address
	if err := pv.DeleteAddress(addressID, account); err != nil {
		return fmt.Errorf("failed to delete address: %w", err)
	}

	return nil
}

// CleanupOldPaymentMethods deletes all payment methods that don't match task JSON
func (pv *ProfileValidator) CleanupOldPaymentMethods(account *storage.Account, profile *CurrentProfile, correctCardID string) error {
	// Count how many payment methods need deletion
	toDelete := 0
	for _, card := range profile.PaymentMethods {
		if card.CardID != correctCardID {
			toDelete++
		}
	}

	if toDelete == 0 {
		fmt.Printf("   ✓ No old payment methods to clean up\n")
		return nil
	}

	fmt.Printf("   🧹 Cleaning up %d old payment method(s)...\n", toDelete)

	// Delete all payment methods except the correct one
	for _, card := range profile.PaymentMethods {
		if card.CardID == correctCardID {
			continue // Keep this card
		}

		// Extract last 4 digits for logging
		cardLast4 := card.CardNumber
		if len(card.CardNumber) >= 4 {
			cardLast4 = card.CardNumber[len(card.CardNumber)-4:]
		}

		defaultMarker := ""
		if card.DefaultPayment {
			defaultMarker = " (was default)"
		}

		fmt.Printf("   🗑️  Deleting old payment method: %s ending in %s%s\n",
			card.CardType, cardLast4, defaultMarker)

		err := pv.DeletePaymentMethod(card.CardID, account)
		if err != nil {
			return fmt.Errorf("failed to delete payment method %s: %w", card.CardID, err)
		}

		fmt.Printf("   ✓ Deleted payment method\n")
	}

	return nil
}

// CleanupOldAddresses deletes all addresses that don't match task JSON
func (pv *ProfileValidator) CleanupOldAddresses(account *storage.Account, currentProfile *CurrentProfile, shippingID string, billingID string, cardID string) error {
	// Determine which address IDs to keep
	keepAddresses := make(map[string]bool)
	keepAddresses[shippingID] = true

	// If billing is different from shipping, keep it too
	if billingID != shippingID {
		keepAddresses[billingID] = true
	}

	// Get the payment method by ID (consistent with other cleanup functions)
	defaultCard := pv.findPaymentMethodByID(cardID, currentProfile.PaymentMethods)
	if defaultCard == nil {
		return fmt.Errorf("payment method %s not found", cardID)
	}

	// Delete all addresses not in the keep list
	for _, addr := range currentProfile.Addresses {
		if keepAddresses[addr.AddressID] {
			continue // Keep this address
		}

		fmt.Printf("   🗑️  Deleting old address: %s %s, %s\n",
			addr.FirstName, addr.LastName, addr.AddressLine1)

		// Try simple deletion first
		err := pv.DeleteAddress(addr.AddressID, account)
		if err != nil {
			// If deletion fails, it likely has a billing tag
			fmt.Printf("   ⚠️  Address has billing tag - unlinking first...\n")

			// Use complex deletion process (need to create a temp Profile with billingAddress for SetDefaultAddress)
			// Create a complete profile struct for the DeleteAddressWithBillingTag call
			// All address fields must be populated to prevent Target API from rejecting with _ERR_PATTERN_FIRSTNAME and _ERR_PATTERN_LASTNAME errors
			tempProfile := &storage.Profile{
				BillingAddress: storage.BillingAddress{
					FirstName:    addr.FirstName,
					LastName:     addr.LastName,
					AddressLine1: addr.AddressLine1,
					AddressLine2: addr.AddressLine2,
					City:         addr.City,
					State:        addr.State,
					ZipCode:      addr.ZipCode,
					Phone:        addr.PhoneNumber,
					Country:      addr.Country,
				},
			}

			err = pv.DeleteAddressWithBillingTag(
				addr.AddressID,
				billingID, // Use correct billing address for unlinking
				defaultCard.CardID,
				defaultCard,
				account,
				tempProfile,
			)

			if err != nil {
				return fmt.Errorf("failed to delete address %s: %w", addr.AddressID, err)
			}
		}

		fmt.Printf("   ✓ Deleted old address\n")
	}

	return nil
}

// detectCardType determines card brand from card number
func (pv *ProfileValidator) detectCardType(cardNumber string) string {
	if len(cardNumber) == 0 {
		return "Unknown"
	}

	firstDigit := cardNumber[0]
	switch firstDigit {
	case '4':
		return "Visa"
	case '5':
		return "MasterCard"
	case '3':
		if len(cardNumber) >= 2 && cardNumber[1] == '7' {
			return "American Express"
		}
		return "American Express" // Default for 3x cards
	case '6':
		return "Discover"
	default:
		return "Unknown"
	}
}
