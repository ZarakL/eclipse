package models

import (
	"time"
)

// Account represents a Target account with credentials and session info
type Account struct {
	ID           string            `json:"id" yaml:"id"`
	Email        string            `json:"email" yaml:"email"`
	Password     string            `json:"password" yaml:"password"`
	FirstName    string            `json:"first_name" yaml:"first_name"`
	LastName     string            `json:"last_name" yaml:"last_name"`
	Phone        string            `json:"phone,omitempty" yaml:"phone,omitempty"`
	DOB          string            `json:"date_of_birth,omitempty" yaml:"date_of_birth,omitempty"`
	Status       AccountStatus     `json:"status" yaml:"status"`
	CreatedAt    time.Time         `json:"created_at" yaml:"created_at"`
	LastLoginAt  *time.Time        `json:"last_login_at,omitempty" yaml:"last_login_at,omitempty"`
	
	// Target-specific fields
	TargetID     string            `json:"target_id,omitempty" yaml:"target_id,omitempty"`
	GuestID      string            `json:"guest_id,omitempty" yaml:"guest_id,omitempty"`
	
	// Session Management
	Session      AccountSession    `json:"session" yaml:"session"`
	
	// Account Preferences
	Preferences  AccountPreferences `json:"preferences" yaml:"preferences"`
	
	// Statistics
	Stats        AccountStats      `json:"stats" yaml:"stats"`
}

// AccountStatus represents the current status of an account
type AccountStatus string

const (
	AccountStatusActive    AccountStatus = "active"
	AccountStatusSuspended AccountStatus = "suspended"
	AccountStatusBanned    AccountStatus = "banned"
	AccountStatusPending   AccountStatus = "pending"
)

// AccountSession contains session-related information
type AccountSession struct {
	AccessToken     string    `json:"access_token,omitempty" yaml:"access_token,omitempty"`
	RefreshToken    string    `json:"refresh_token,omitempty" yaml:"refresh_token,omitempty"`
	TokenExpiresAt  *time.Time `json:"token_expires_at,omitempty" yaml:"token_expires_at,omitempty"`
	SessionID       string    `json:"session_id,omitempty" yaml:"session_id,omitempty"`
	UserAgent       string    `json:"user_agent,omitempty" yaml:"user_agent,omitempty"`
	LastIP          string    `json:"last_ip,omitempty" yaml:"last_ip,omitempty"`
	
	// Target-specific session data
	TargetSession   string    `json:"target_session,omitempty" yaml:"target_session,omitempty"`
	CartID          string    `json:"cart_id,omitempty" yaml:"cart_id,omitempty"`
	LocationID      string    `json:"location_id,omitempty" yaml:"location_id,omitempty"`
}

// AccountPreferences contains account settings and preferences
type AccountPreferences struct {
	DefaultStore     string   `json:"default_store" yaml:"default_store"`
	NewsletterOptIn  bool     `json:"newsletter_opt_in" yaml:"newsletter_opt_in"`
	SMSOptIn         bool     `json:"sms_opt_in" yaml:"sms_opt_in"`
	
	// Shopping preferences
	FavoriteCategories []string `json:"favorite_categories" yaml:"favorite_categories"`
	PreferredSizes     []string `json:"preferred_sizes" yaml:"preferred_sizes"`
	BrandPreferences   []string `json:"brand_preferences" yaml:"brand_preferences"`
	
	// Notification preferences
	PriceDropAlerts    bool     `json:"price_drop_alerts" yaml:"price_drop_alerts"`
	RestockAlerts      bool     `json:"restock_alerts" yaml:"restock_alerts"`
	OrderUpdates       bool     `json:"order_updates" yaml:"order_updates"`
}

// AccountStats contains usage statistics for the account
type AccountStats struct {
	TotalLogins        int       `json:"total_logins" yaml:"total_logins"`
	TotalOrders        int       `json:"total_orders" yaml:"total_orders"`
	TotalSpent         float64   `json:"total_spent" yaml:"total_spent"`
	LastOrderDate      *time.Time `json:"last_order_date,omitempty" yaml:"last_order_date,omitempty"`
	SuccessfulCheckouts int      `json:"successful_checkouts" yaml:"successful_checkouts"`
	FailedCheckouts    int       `json:"failed_checkouts" yaml:"failed_checkouts"`
	AverageOrderValue  float64   `json:"average_order_value" yaml:"average_order_value"`
	
	// Bot-specific stats
	APIRequests        int       `json:"api_requests" yaml:"api_requests"`
	LastActivity       time.Time `json:"last_activity" yaml:"last_activity"`
	CookieRefreshCount int       `json:"cookie_refresh_count" yaml:"cookie_refresh_count"`
}

// Validate checks if the account has all required fields
func (a *Account) Validate() error {
	if a.Email == "" {
		return ErrMissingEmail
	}
	if a.Password == "" {
		return ErrMissingPassword
	}
	if a.FirstName == "" || a.LastName == "" {
		return ErrMissingName
	}
	return nil
}

// IsActive checks if the account is in active status
func (a *Account) IsActive() bool {
	return a.Status == AccountStatusActive
}

// IsSessionValid checks if the current session is still valid
func (a *Account) IsSessionValid() bool {
	if a.Session.TokenExpiresAt == nil {
		return false
	}
	return time.Now().Before(*a.Session.TokenExpiresAt)
}

// GetFullName returns the full name of the account holder
func (a *Account) GetFullName() string {
	return a.FirstName + " " + a.LastName
}

// UpdateLastLogin updates the last login timestamp
func (a *Account) UpdateLastLogin() {
	now := time.Now()
	a.LastLoginAt = &now
	a.Stats.TotalLogins++
	a.Stats.LastActivity = now
}

// UpdateStats updates account statistics after a checkout attempt
func (a *Account) UpdateStats(success bool, orderValue float64) {
	a.Stats.LastActivity = time.Now()
	a.Stats.APIRequests++
	
	if success {
		a.Stats.SuccessfulCheckouts++
		a.Stats.TotalOrders++
		a.Stats.TotalSpent += orderValue
		now := time.Now()
		a.Stats.LastOrderDate = &now
		
		// Calculate average order value
		if a.Stats.TotalOrders > 0 {
			a.Stats.AverageOrderValue = a.Stats.TotalSpent / float64(a.Stats.TotalOrders)
		}
	} else {
		a.Stats.FailedCheckouts++
	}
}

// NeedsCookieRefresh determines if the account needs fresh cookies
func (a *Account) NeedsCookieRefresh() bool {
	// Refresh cookies if:
	// 1. No recent successful activity
	// 2. High failure rate
	// 3. Session is old
	
	if a.Stats.LastActivity.IsZero() {
		return true
	}
	
	// If last activity was more than 30 minutes ago
	if time.Since(a.Stats.LastActivity) > 30*time.Minute {
		return true
	}
	
	// If failure rate is above 50%
	total := a.Stats.SuccessfulCheckouts + a.Stats.FailedCheckouts
	if total > 10 && float64(a.Stats.FailedCheckouts)/float64(total) > 0.5 {
		return true
	}
	
	return false
}