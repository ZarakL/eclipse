package models

import (
	"time"
)

// Profile represents a user profile with all necessary information for checkout
type Profile struct {
	ID        string    `json:"id" yaml:"id"`
	Name      string    `json:"name" yaml:"name"`
	Email     string    `json:"email" yaml:"email"`
	Phone     string    `json:"phone" yaml:"phone"`
	CreatedAt time.Time `json:"created_at" yaml:"created_at"`
	UpdatedAt time.Time `json:"updated_at" yaml:"updated_at"`

	// Shipping Information
	Shipping ShippingAddress `json:"shipping" yaml:"shipping"`
	
	// Billing Information  
	Billing BillingAddress `json:"billing" yaml:"billing"`
	
	// Payment Information
	Payment PaymentMethod `json:"payment" yaml:"payment"`

	// Profile Settings
	Settings ProfileSettings `json:"settings" yaml:"settings"`
}

// ShippingAddress contains shipping details
type ShippingAddress struct {
	FirstName string `json:"first_name" yaml:"first_name"`
	LastName  string `json:"last_name" yaml:"last_name"`
	Address1  string `json:"address1" yaml:"address1"`
	Address2  string `json:"address2,omitempty" yaml:"address2,omitempty"`
	City      string `json:"city" yaml:"city"`
	State     string `json:"state" yaml:"state"`
	ZipCode   string `json:"zip_code" yaml:"zip_code"`
	Country   string `json:"country" yaml:"country"`
}

// BillingAddress contains billing details
type BillingAddress struct {
	FirstName string `json:"first_name" yaml:"first_name"`
	LastName  string `json:"last_name" yaml:"last_name"`
	Address1  string `json:"address1" yaml:"address1"`
	Address2  string `json:"address2,omitempty" yaml:"address2,omitempty"`
	City      string `json:"city" yaml:"city"`
	State     string `json:"state" yaml:"state"`
	ZipCode   string `json:"zip_code" yaml:"zip_code"`
	Country   string `json:"country" yaml:"country"`
}

// PaymentMethod contains payment information
type PaymentMethod struct {
	Type           string `json:"type" yaml:"type"` // credit_card, debit_card, paypal
	CardNumber     string `json:"card_number,omitempty" yaml:"card_number,omitempty"`
	ExpiryMonth    string `json:"expiry_month,omitempty" yaml:"expiry_month,omitempty"`
	ExpiryYear     string `json:"expiry_year,omitempty" yaml:"expiry_year,omitempty"`
	SecurityCode   string `json:"security_code,omitempty" yaml:"security_code,omitempty"`
	CardholderName string `json:"cardholder_name,omitempty" yaml:"cardholder_name,omitempty"`
	
	// For PayPal or other methods
	Email    string `json:"email,omitempty" yaml:"email,omitempty"`
	Password string `json:"password,omitempty" yaml:"password,omitempty"`
}

// ProfileSettings contains profile-specific configuration
type ProfileSettings struct {
	PreferredStore   string   `json:"preferred_store" yaml:"preferred_store"`
	AutoCheckout     bool     `json:"auto_checkout" yaml:"auto_checkout"`
	MaxPrice         float64  `json:"max_price" yaml:"max_price"`
	NotifyOnSuccess  bool     `json:"notify_on_success" yaml:"notify_on_success"`
	NotifyOnFailure  bool     `json:"notify_on_failure" yaml:"notify_on_failure"`
	RetryAttempts    int      `json:"retry_attempts" yaml:"retry_attempts"`
	DelayBetweenReqs int      `json:"delay_between_requests" yaml:"delay_between_requests"` // milliseconds
	Categories       []string `json:"categories" yaml:"categories"`
	Sizes            []string `json:"sizes" yaml:"sizes"`
}

// Validate checks if the profile has all required fields
func (p *Profile) Validate() error {
	if p.Email == "" {
		return ErrMissingEmail
	}
	if p.Shipping.FirstName == "" || p.Shipping.LastName == "" {
		return ErrMissingShippingInfo
	}
	if p.Billing.FirstName == "" || p.Billing.LastName == "" {
		return ErrMissingBillingInfo
	}
	if p.Payment.Type == "" {
		return ErrMissingPaymentInfo
	}
	return nil
}

// GetFullName returns the full name from shipping address
func (p *Profile) GetFullName() string {
	return p.Shipping.FirstName + " " + p.Shipping.LastName
}

// GetShippingAddress returns formatted shipping address
func (p *Profile) GetShippingAddress() string {
	addr := p.Shipping.Address1
	if p.Shipping.Address2 != "" {
		addr += ", " + p.Shipping.Address2
	}
	return addr + ", " + p.Shipping.City + ", " + p.Shipping.State + " " + p.Shipping.ZipCode
}

// IsBillingSameAsShipping checks if billing and shipping addresses match
func (p *Profile) IsBillingSameAsShipping() bool {
	return p.Billing.Address1 == p.Shipping.Address1 &&
		   p.Billing.City == p.Shipping.City &&
		   p.Billing.State == p.Shipping.State &&
		   p.Billing.ZipCode == p.Shipping.ZipCode
}