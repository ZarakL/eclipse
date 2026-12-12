package models

import (
	"time"
)

// AuthRequest represents a login request
type AuthRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	ClientID string `json:"client_id"`
	GrantType string `json:"grant_type"`
}

// AuthResponse represents the authentication response from Target
type AuthResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
	UserID       string `json:"user_id"`
	GuestID      string `json:"guest_id"`
	VisitorID    string `json:"visitor_id"`
}

// SessionInfo represents current session information
type SessionInfo struct {
	AccessToken    string    `json:"access_token"`
	RefreshToken   string    `json:"refresh_token"`
	TokenExpiresAt time.Time `json:"token_expires_at"`
	UserID         string    `json:"user_id"`
	GuestID        string    `json:"guest_id"`
	VisitorID      string    `json:"visitor_id"`
	SessionID      string    `json:"session_id"`
	IsLoggedIn     bool      `json:"is_logged_in"`
	LastRefresh    time.Time `json:"last_refresh"`
}

// AccountProfile represents the profile information stored on Target's servers
type AccountProfile struct {
	UserID      string            `json:"user_id"`
	Email       string            `json:"email"`
	FirstName   string            `json:"first_name"`
	LastName    string            `json:"last_name"`
	Phone       string            `json:"phone"`
	Addresses   []SavedAddress    `json:"addresses"`
	PaymentMethods []SavedPaymentMethod `json:"payment_methods"`
	Preferences ProfilePreferences `json:"preferences"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// SavedAddress represents an address saved in Target account
type SavedAddress struct {
	ID          string `json:"id"`
	Type        string `json:"type"` // "shipping" or "billing"
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	Company     string `json:"company,omitempty"`
	Address1    string `json:"address1"`
	Address2    string `json:"address2,omitempty"`
	City        string `json:"city"`
	State       string `json:"state"`
	ZipCode     string `json:"zip_code"`
	Country     string `json:"country"`
	Phone       string `json:"phone,omitempty"`
	IsDefault   bool   `json:"is_default"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// SavedPaymentMethod represents a payment method saved in Target account
type SavedPaymentMethod struct {
	ID              string    `json:"id"`
	Type            string    `json:"type"` // "credit_card", "debit_card", etc.
	LastFourDigits  string    `json:"last_four_digits"`
	ExpiryMonth     string    `json:"expiry_month"`
	ExpiryYear      string    `json:"expiry_year"`
	CardBrand       string    `json:"card_brand"` // "visa", "mastercard", "amex"
	CardholderName  string    `json:"cardholder_name"`
	BillingAddressID string   `json:"billing_address_id"`
	IsDefault       bool      `json:"is_default"`
	IsActive        bool      `json:"is_active"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// ProfilePreferences represents user preferences stored on Target
type ProfilePreferences struct {
	DefaultStoreID     string   `json:"default_store_id"`
	NewsletterOptIn    bool     `json:"newsletter_opt_in"`
	SMSOptIn           bool     `json:"sms_opt_in"`
	EmailPromotions    bool     `json:"email_promotions"`
	PushNotifications  bool     `json:"push_notifications"`
	FavoriteCategories []string `json:"favorite_categories"`
	BrandPreferences   []string `json:"brand_preferences"`
}

// AddressRequest represents a request to add/update an address
type AddressRequest struct {
	Type       string `json:"type"` // "shipping" or "billing"
	FirstName  string `json:"first_name"`
	LastName   string `json:"last_name"`
	Company    string `json:"company,omitempty"`
	Address1   string `json:"address1"`
	Address2   string `json:"address2,omitempty"`
	City       string `json:"city"`
	State      string `json:"state"`
	ZipCode    string `json:"zip_code"`
	Country    string `json:"country"`
	Phone      string `json:"phone,omitempty"`
	IsDefault  bool   `json:"is_default"`
}

// PaymentMethodRequest represents a request to add/update a payment method
type PaymentMethodRequest struct {
	Type               string `json:"type"`
	CardNumber         string `json:"card_number"`
	ExpiryMonth        string `json:"expiry_month"`
	ExpiryYear         string `json:"expiry_year"`
	SecurityCode       string `json:"security_code"`
	CardholderName     string `json:"cardholder_name"`
	BillingAddressID   string `json:"billing_address_id,omitempty"`
	IsDefault          bool   `json:"is_default"`
}

// ProfileSyncRequest represents a request to sync a complete profile
type ProfileSyncRequest struct {
	ShippingAddress *AddressRequest       `json:"shipping_address,omitempty"`
	BillingAddress  *AddressRequest       `json:"billing_address,omitempty"`
	PaymentMethod   *PaymentMethodRequest `json:"payment_method,omitempty"`
	Preferences     *ProfilePreferences   `json:"preferences,omitempty"`
}

// ProfileSyncResult represents the result of profile synchronization
type ProfileSyncResult struct {
	Success           bool     `json:"success"`
	ShippingAddressID string   `json:"shipping_address_id,omitempty"`
	BillingAddressID  string   `json:"billing_address_id,omitempty"`
	PaymentMethodID   string   `json:"payment_method_id,omitempty"`
	Errors            []string `json:"errors,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// IsTokenExpired checks if the access token has expired
func (s *SessionInfo) IsTokenExpired() bool {
	return time.Now().After(s.TokenExpiresAt)
}

// NeedsRefresh checks if the token needs to be refreshed soon (within 5 minutes)
func (s *SessionInfo) NeedsRefresh() bool {
	return time.Now().Add(5 * time.Minute).After(s.TokenExpiresAt)
}

// UpdateFromAuthResponse updates session info from auth response
func (s *SessionInfo) UpdateFromAuthResponse(resp *AuthResponse) {
	s.AccessToken = resp.AccessToken
	s.RefreshToken = resp.RefreshToken
	s.UserID = resp.UserID
	s.GuestID = resp.GuestID
	s.VisitorID = resp.VisitorID
	s.TokenExpiresAt = time.Now().Add(time.Duration(resp.ExpiresIn) * time.Second)
	s.IsLoggedIn = true
	s.LastRefresh = time.Now()
}

// Validate validates the address request
func (a *AddressRequest) Validate() error {
	if a.FirstName == "" || a.LastName == "" {
		return ErrMissingName
	}
	if a.Address1 == "" {
		return ErrMissingShippingInfo
	}
	if a.City == "" || a.State == "" || a.ZipCode == "" {
		return ErrMissingShippingInfo
	}
	if a.Country == "" {
		a.Country = "US" // Default to US
	}
	return nil
}

// Validate validates the payment method request
func (p *PaymentMethodRequest) Validate() error {
	if p.CardNumber == "" {
		return ErrMissingPaymentInfo
	}
	if p.ExpiryMonth == "" || p.ExpiryYear == "" {
		return ErrMissingPaymentInfo
	}
	if p.SecurityCode == "" {
		return ErrMissingPaymentInfo
	}
	if p.CardholderName == "" {
		return ErrMissingPaymentInfo
	}
	return nil
}

// GetFullName returns the full name from an address
func (a *SavedAddress) GetFullName() string {
	return a.FirstName + " " + a.LastName
}

// GetFormattedAddress returns the formatted address string
func (a *SavedAddress) GetFormattedAddress() string {
	addr := a.Address1
	if a.Address2 != "" {
		addr += ", " + a.Address2
	}
	return addr + ", " + a.City + ", " + a.State + " " + a.ZipCode
}

// GetMaskedCardNumber returns the masked card number
func (p *SavedPaymentMethod) GetMaskedCardNumber() string {
	return "**** **** **** " + p.LastFourDigits
}