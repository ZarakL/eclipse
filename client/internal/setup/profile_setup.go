package setup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"eclipse-gui/internal/storage"
)

// ProfileSetup handles creating shipping addresses and payment methods via Target API
type ProfileSetup struct {
	client *http.Client
	apiKey string
}

// NewProfileSetup creates a new profile setup manager
func NewProfileSetup(apiKey string) *ProfileSetup {
	return &ProfileSetup{
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
		apiKey: apiKey,
	}
}

// CreateShippingAddress creates a shipping address via Target API and returns address_id
// Uses account for authentication and profile for address data
func (ps *ProfileSetup) CreateShippingAddress(account *storage.Account, profile *storage.Profile, shapeHeaders map[string]string) (string, error) {
	url := fmt.Sprintf("https://api.target.com/guest_addresses/v1/addresses?key=%s", ps.apiKey)

	// Build payload using snake_case format for shipping address
	payload := map[string]interface{}{
		"address_line1":           profile.ShippingAddress.AddressLine1,
		"address_line2":           profile.ShippingAddress.AddressLine2,
		"city":                    profile.ShippingAddress.City,
		"zip_code":                profile.ShippingAddress.ZipCode,
		"state":                   profile.ShippingAddress.State,
		"country":                 profile.ShippingAddress.Country,
		"default_address":         true,
		"delivery_instructions":   "",
		"first_name":              profile.ShippingAddress.FirstName,
		"last_name":               profile.ShippingAddress.LastName,
		"phone_number":            profile.ShippingAddress.PhoneNumber,
		"address_type":            "S", // S for shipping
		"drop_off_location":       "",
		"building_name":           "",
		"security_code":           "",
		"call_box":                "",
		"address_category":        "",
		"skip_address_validation": true, // Use exact user address without USPS validation
	}

	// Make API request using account authentication
	respData, err := ps.makeRequest(url, payload, account, shapeHeaders)
	if err != nil {
		return "", fmt.Errorf("failed to create shipping address: %w", err)
	}

	// Parse response to extract address_id
	var result map[string]interface{}
	if err := json.Unmarshal(respData, &result); err != nil {
		return "", fmt.Errorf("failed to parse shipping address response: %w", err)
	}

	// Try to extract address_id from nested structure
	addressData, ok := result["address"].(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("response missing 'address' field")
	}

	// Try address_id first
	if addressID, ok := addressData["address_id"].(string); ok && addressID != "" {
		return addressID, nil
	}

	// Try id as fallback
	if id, ok := addressData["id"].(string); ok && id != "" {
		return id, nil
	}

	return "", fmt.Errorf("failed to extract address_id from response")
}

// CreatePaymentMethod creates a payment method via Target API and returns payment_method_id
// Uses account for authentication and profile for card/billing data
func (ps *ProfileSetup) CreatePaymentMethod(account *storage.Account, profile *storage.Profile, shapeHeaders map[string]string) (string, error) {
	url := "https://profile.target.com/WalletWEB/wallet/v5/tenders?type=PC"

	// Detect card type from card number
	cardType := detectCardType(profile.CardInfo.CardNumber)

	// Build payload using camelCase format for payment method
	payload := map[string]interface{}{
		// Card information (camelCase!)
		"cardName":              profile.CardInfo.CardName,
		"cardNumber":            profile.CardInfo.CardNumber,
		"cardSubtype":           cardType,
		"cardType":              cardType,
		"defaultPayment":        true,
		"expiryMonth":           profile.CardInfo.ExpiryMonth,
		"expiryYear":            profile.CardInfo.ExpiryYear,
		"paidMembershipCard":    false,
		"skipAddressValidation": true,

		// Billing address (flat structure, not nested!)
		"addressLine1": profile.BillingAddress.AddressLine1,
		"addressLine2": profile.BillingAddress.AddressLine2,
		"addressType":  "R", // R for residential billing
		"city":         profile.BillingAddress.City,
		"state":        profile.BillingAddress.State,
		"zipCode":      profile.BillingAddress.ZipCode, // camelCase!
		"country":      profile.BillingAddress.Country,
		"firstName":    profile.BillingAddress.FirstName,
		"lastName":     profile.BillingAddress.LastName,
		"phone":        profile.BillingAddress.Phone, // Just "phone" for billing
	}

	// Make API request using account authentication
	respData, err := ps.makeRequest(url, payload, account, shapeHeaders)
	if err != nil {
		return "", fmt.Errorf("failed to create payment method: %w", err)
	}

	// Parse response to extract tenderId
	var result map[string]interface{}
	if err := json.Unmarshal(respData, &result); err != nil {
		return "", fmt.Errorf("failed to parse payment method response: %w", err)
	}

	// Try to extract tenderId
	if tenderID, ok := result["tenderId"].(string); ok && tenderID != "" && tenderID != "default" {
		return tenderID, nil
	}

	// If we got "default" as placeholder, try to extract from tender_id field
	if tenderID, ok := result["tender_id"].(string); ok && tenderID != "" && tenderID != "default" {
		return tenderID, nil
	}

	// Payment method created but ID may not be immediately available
	// In this case, return "default" which will be resolved in pre-checkout
	return "default", nil
}

// makeRequest makes an HTTP POST request with authentication and Shape headers
func (ps *ProfileSetup) makeRequest(url string, payload map[string]interface{}, account *storage.Account, shapeHeaders map[string]string) ([]byte, error) {
	// Marshal payload
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal payload: %w", err)
	}

	// Create request
	req, err := http.NewRequest("POST", url, bytes.NewBuffer(data))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Set standard headers
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Origin", "https://www.target.com")
	req.Header.Set("Referer", "https://www.target.com/")

	// Set authentication cookies — use full browser cookies (30+) with auth overrides
	req.Header.Set("Cookie", account.BuildFullCookieHeader())

	// Set Shape Security headers
	for key, value := range shapeHeaders {
		req.Header.Set(key, value)
	}

	// Make request
	resp, err := ps.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	// Read response
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	// Check status code
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	return body, nil
}

// detectCardType detects the card type from the card number
func detectCardType(cardNumber string) string {
	if len(cardNumber) == 0 {
		return "Unknown"
	}

	// Check first digit
	firstDigit := cardNumber[0]
	switch firstDigit {
	case '4':
		return "Visa"
	case '5':
		return "Mastercard"
	case '3':
		if len(cardNumber) >= 2 {
			secondDigit := cardNumber[1]
			if secondDigit == '4' || secondDigit == '7' {
				return "American Express"
			}
		}
		return "American Express"
	case '6':
		return "Discover"
	default:
		return "Unknown"
	}
}
