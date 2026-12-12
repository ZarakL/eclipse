package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Account represents a Target account with authentication cookies
type Account struct {
	ID         string    `json:"id"`          // UUID
	Email      string    `json:"email"`       // Target account email
	Password   string    `json:"password"`    // Optional, stored for reference
	LoginProxy string    `json:"login_proxy"` // Proxy for manual login: "localhost" or "host:port:user:pass"
	Status     string    `json:"status"`      // "logged_out", "logged_in", "expired"
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`

	// Auth Cookies (captured from manual login via browser)
	AuthCookies AuthCookies `json:"auth_cookies"`

	// Device fingerprint (captured during manual login, reused for token refresh)
	// This 48+ field fingerprint must match between login and refresh for ecom.med scope
	DeviceFingerprint map[string]interface{} `json:"device_fingerprint,omitempty"`

	// All browser cookies (42+) for token refresh - preserves ecom.med scope
	// JS login captures these; must be preserved when Go saves account to prevent scope downgrade
	AllCookies []map[string]interface{} `json:"all_cookies,omitempty"`

	// Shape Security headers (captured during login, valid for 4 hours)
	ShapeHeaders       map[string]string `json:"shape_headers"`
	ShapeHeadersSource string            `json:"shape_headers_source"` // "shape-api" or "redis"
	ShapeExpiresAt     time.Time         `json:"shape_expires_at"`     // 4 hours after capture

	// Last login timestamp
	LastLoginAt time.Time `json:"last_login_at"`
}

// AuthCookies stores authentication tokens from Target manual login
// Target provides 4 authentication cookies: accessToken (4-hour JWT), refreshToken (90-day),
// idToken (identity verification), and visitorId (session tracking)
type AuthCookies struct {
	AccessToken   string `json:"accessToken"`   // JWT token, 4-hour expiry
	AccessTokenID string `json:"accessTokenId"` // Unique token identifier
	TransactionID string `json:"transactionId"` // Transaction tracking ID
	VisitorID     string `json:"visitorId"`     // Session visitor ID
	RefreshToken  string `json:"refreshToken"`  // 90-day token for session refresh
	IDToken       string `json:"idToken"`       // Identity token for guest verification
	ExpiresIn     int    `json:"expiresIn"`     // Token expiry in seconds (14400 = 4 hours)
	ExpiresAt     string `json:"expiresAt"`     // ISO timestamp of expiry
}

// BuildFullCookieHeader builds a Cookie header string from AllCookies (30+ browser cookies)
// with AuthCookies values overriding accessToken/refreshToken/idToken/visitorId.
// Falls back to 4-cookie format if AllCookies is empty (backward compatibility).
func (a *Account) BuildFullCookieHeader() string {
	if len(a.AllCookies) == 0 {
		// Backward compat: accounts without all_cookies use 4 auth cookies only
		return fmt.Sprintf("accessToken=%s; refreshToken=%s; idToken=%s; visitorId=%s",
			a.AuthCookies.AccessToken, a.AuthCookies.RefreshToken,
			a.AuthCookies.IDToken, a.AuthCookies.VisitorID)
	}

	// Auth cookie override map — these come from /client_tokens exchange
	// and may be newer than the browser cookie values in AllCookies
	overrides := map[string]string{
		"accessToken":  a.AuthCookies.AccessToken,
		"refreshToken": a.AuthCookies.RefreshToken,
		"idToken":      a.AuthCookies.IDToken,
		"visitorId":    a.AuthCookies.VisitorID,
	}

	var parts []string
	seen := make(map[string]bool)

	for _, c := range a.AllCookies {
		name, _ := c["name"].(string)
		if name == "" {
			continue
		}
		if seen[name] {
			continue // skip duplicates, keep first occurrence
		}
		seen[name] = true

		value, _ := c["value"].(string)
		// Override auth cookies with current AuthCookies values
		if override, ok := overrides[name]; ok && override != "" {
			value = override
		}
		parts = append(parts, fmt.Sprintf("%s=%s", name, value))
	}

	// Ensure auth cookies are present even if missing from AllCookies
	for _, name := range []string{"accessToken", "refreshToken", "idToken", "visitorId"} {
		if !seen[name] {
			if val := overrides[name]; val != "" {
				parts = append(parts, fmt.Sprintf("%s=%s", name, val))
			}
		}
	}

	return strings.Join(parts, "; ")
}

// BuildCookieHeaderWithOverlay is BuildFullCookieHeader plus a per-request overlay
// of arbitrary cookie name → value pairs that take precedence over AllCookies.
//
// Use case: when a browser-harvested pool cookie carries matching Shape session
// cookies (`3YCzT93n`, `TealeafAkaSid`, `ak_bmsc`, `bm_sv`, etc.), those need
// to accompany the pool cookie's `X-Gyjwza5z-C/D` headers. If the login-origin
// Shape session cookies from `AllCookies` are sent instead, Target cross-validates
// the mismatched pair and returns `T83072242 _ERR_AUTH_DENIED`.
//
// Precedence (highest → lowest):
//   1. AuthCookies (Target auth tokens — always win so stale overlay values
//      can't clobber fresh JWTs)
//   2. overlay (matching Shape session cookies from the pool cookie)
//   3. AllCookies (the account's login-origin cookies)
//
// An empty or nil overlay behaves identically to BuildFullCookieHeader.
func (a *Account) BuildCookieHeaderWithOverlay(overlay map[string]string) string {
	if len(overlay) == 0 {
		return a.BuildFullCookieHeader()
	}

	authOverrides := map[string]string{
		"accessToken":  a.AuthCookies.AccessToken,
		"refreshToken": a.AuthCookies.RefreshToken,
		"idToken":      a.AuthCookies.IDToken,
		"visitorId":    a.AuthCookies.VisitorID,
	}

	// Account with no AllCookies recorded — still honor the overlay on top
	// of the legacy 4-cookie auth format.
	if len(a.AllCookies) == 0 {
		var parts []string
		for name, val := range overlay {
			if val == "" {
				continue
			}
			if _, isAuth := authOverrides[name]; isAuth {
				continue
			}
			parts = append(parts, fmt.Sprintf("%s=%s", name, val))
		}
		for _, name := range []string{"accessToken", "refreshToken", "idToken", "visitorId"} {
			if val := authOverrides[name]; val != "" {
				parts = append(parts, fmt.Sprintf("%s=%s", name, val))
			}
		}
		return strings.Join(parts, "; ")
	}

	var parts []string
	seen := make(map[string]bool)

	for _, c := range a.AllCookies {
		name, _ := c["name"].(string)
		if name == "" {
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true

		value, _ := c["value"].(string)
		if override, ok := authOverrides[name]; ok && override != "" {
			value = override
		} else if ov, ok := overlay[name]; ok && ov != "" {
			value = ov
		}
		parts = append(parts, fmt.Sprintf("%s=%s", name, value))
	}

	// Overlay keys that weren't present in AllCookies.
	for name, val := range overlay {
		if seen[name] || val == "" {
			continue
		}
		if _, isAuth := authOverrides[name]; isAuth {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s=%s", name, val))
		seen[name] = true
	}

	// Ensure auth cookies are always present.
	for _, name := range []string{"accessToken", "refreshToken", "idToken", "visitorId"} {
		if !seen[name] {
			if val := authOverrides[name]; val != "" {
				parts = append(parts, fmt.Sprintf("%s=%s", name, val))
			}
		}
	}

	return strings.Join(parts, "; ")
}

// AccountStorage handles account persistence to JSON files
type AccountStorage struct {
	accountsDir string
}

// NewAccountStorage creates a new account storage manager
func NewAccountStorage(baseDir string) (*AccountStorage, error) {
	accountsDir := filepath.Join(baseDir, "data", "accounts")

	// Verify directory exists (should be pre-created by manager)
	if _, err := os.Stat(accountsDir); os.IsNotExist(err) {
		return nil, fmt.Errorf("accounts directory does not exist at %s - ensure manager initialization ran correctly", accountsDir)
	}

	return &AccountStorage{
		accountsDir: accountsDir,
	}, nil
}

// CreateAccount creates a new account with a unique ID
func (as *AccountStorage) CreateAccount(email string) *Account {
	return &Account{
		ID:           uuid.New().String(),
		Email:        email,
		Status:       "logged_out",
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
		ShapeHeaders: make(map[string]string),
	}
}

// SaveAccount saves an account to a JSON file
func (as *AccountStorage) SaveAccount(account *Account) error {
	account.UpdatedAt = time.Now()
	filename := filepath.Join(as.accountsDir, fmt.Sprintf("%s.json", account.ID))

	data, err := json.MarshalIndent(account, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal account: %w", err)
	}

	if err := writeFileAtomic(filename, data, 0644); err != nil {
		return fmt.Errorf("failed to write account file: %w", err)
	}

	return nil
}

// LoadAccount loads an account from a JSON file by ID
func (as *AccountStorage) LoadAccount(accountID string) (*Account, error) {
	filename := filepath.Join(as.accountsDir, fmt.Sprintf("%s.json", accountID))

	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to read account file: %w", err)
	}

	var account Account
	if err := json.Unmarshal(data, &account); err != nil {
		return nil, fmt.Errorf("failed to unmarshal account: %w", err)
	}

	return &account, nil
}

// LoadAccountByEmail loads an account by email address
func (as *AccountStorage) LoadAccountByEmail(email string) (*Account, error) {
	accounts, err := as.LoadAllAccounts()
	if err != nil {
		return nil, err
	}

	for _, account := range accounts {
		if account.Email == email {
			return account, nil
		}
	}

	return nil, fmt.Errorf("account not found with email: %s", email)
}

// LoadAllAccounts loads all accounts from the accounts directory
func (as *AccountStorage) LoadAllAccounts() ([]*Account, error) {
	files, err := filepath.Glob(filepath.Join(as.accountsDir, "*.json"))
	if err != nil {
		return nil, fmt.Errorf("failed to glob account files: %w", err)
	}

	accounts := make([]*Account, 0, len(files))
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			fmt.Printf("⚠️  Warning: Failed to read %s: %v\n", file, err)
			continue
		}

		var account Account
		if err := json.Unmarshal(data, &account); err != nil {
			fmt.Printf("⚠️  Warning: Failed to parse %s: %v\n", file, err)
			continue
		}

		accounts = append(accounts, &account)
	}

	return accounts, nil
}

// DeleteAccount deletes an account by ID
func (as *AccountStorage) DeleteAccount(accountID string) error {
	filename := filepath.Join(as.accountsDir, fmt.Sprintf("%s.json", accountID))

	if err := os.Remove(filename); err != nil {
		return fmt.Errorf("failed to delete account file: %w", err)
	}

	return nil
}

// UpdateAccountStatus updates the status of an account
func (as *AccountStorage) UpdateAccountStatus(accountID, status string) error {
	account, err := as.LoadAccount(accountID)
	if err != nil {
		return err
	}

	account.Status = status
	account.UpdatedAt = time.Now()

	return as.SaveAccount(account)
}
