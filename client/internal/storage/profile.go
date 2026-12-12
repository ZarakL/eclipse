package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

// Profile represents a reusable checkout profile with shipping, billing, and payment information
type Profile struct {
	ID        string    `json:"id"`    // UUID
	Name      string    `json:"name"`  // User-defined label (e.g., "John NYC Profile")
	Email     string    `json:"email"` // Optional — used by task "Match profile to account" to pair with an account
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// Address & Payment Data
	ShippingAddress ShippingAddress `json:"shipping_address"`
	BillingAddress  BillingAddress  `json:"billing_address"`
	CardInfo        CardInfo        `json:"card_info"`

	// Target API IDs (created per-account on first use)
	// Tracked per account because Target API requires account-specific IDs
	AddressIDs map[string]string `json:"address_ids"` // accountID → address_id from guest_addresses API
	PaymentIDs map[string]string `json:"payment_ids"` // accountID → payment_id from wallet/tenders API

	// When true, this profile appears as a selectable "Master Address" in checkout tasks.
	IsMasterAddress bool `json:"is_master_address,omitempty"`
}

// ShippingAddress stores shipping information (snake_case for API compatibility)
type ShippingAddress struct {
	FirstName    string `json:"first_name"`
	LastName     string `json:"last_name"`
	AddressLine1 string `json:"address_line1"`
	AddressLine2 string `json:"address_line2"`
	City         string `json:"city"`
	State        string `json:"state"`     // 2-letter state code
	ZipCode      string `json:"zip_code"`  // ZIP code
	PhoneNumber  string `json:"phone_number"`
	Country      string `json:"country"` // Default: "US"
}

// BillingAddress stores billing information (camelCase for wallet API compatibility)
type BillingAddress struct {
	FirstName    string `json:"firstName"`
	LastName     string `json:"lastName"`
	AddressLine1 string `json:"addressLine1"`
	AddressLine2 string `json:"addressLine2"`
	City         string `json:"city"`
	State        string `json:"state"`
	ZipCode      string `json:"zipCode"` // camelCase for wallet API
	Phone        string `json:"phone"`   // "phone" not "phoneNumber"
	Country      string `json:"country"` // Default: "US"
}

// CardInfo stores payment card information (camelCase for wallet API compatibility)
type CardInfo struct {
	CardNumber  string `json:"cardNumber"`  // Full card number
	CardName    string `json:"cardName"`    // Cardholder name
	ExpiryMonth string `json:"expiryMonth"` // "01" to "12"
	ExpiryYear  string `json:"expiryYear"`  // Full 4-digit year: "2025"
	CVV         string `json:"cvv"`         // Security code
	CardType    string `json:"cardType"`    // "Visa", "Mastercard", "Amex", "Discover"
}

// ProfileStorage handles profile persistence to JSON files
type ProfileStorage struct {
	profilesDir string
}

// NewProfileStorage creates a new profile storage manager
func NewProfileStorage(baseDir string) (*ProfileStorage, error) {
	profilesDir := filepath.Join(baseDir, "data", "profiles")

	// Create profiles directory if it doesn't exist
	if err := os.MkdirAll(profilesDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create profiles directory: %w", err)
	}

	return &ProfileStorage{
		profilesDir: profilesDir,
	}, nil
}

// CreateProfile creates a new profile with a unique ID
func (ps *ProfileStorage) CreateProfile(name string) *Profile {
	return &Profile{
		ID:         uuid.New().String(),
		Name:       name,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
		AddressIDs: make(map[string]string), // Initialize empty map
		PaymentIDs: make(map[string]string), // Initialize empty map
		ShippingAddress: ShippingAddress{
			Country: "US",
		},
		BillingAddress: BillingAddress{
			Country: "US",
		},
	}
}

// SaveProfile saves a profile to a JSON file
func (ps *ProfileStorage) SaveProfile(profile *Profile) error {
	profile.UpdatedAt = time.Now()
	filename := filepath.Join(ps.profilesDir, fmt.Sprintf("%s.json", profile.ID))

	data, err := json.MarshalIndent(profile, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal profile: %w", err)
	}

	if err := writeFileAtomic(filename, data, 0644); err != nil {
		return fmt.Errorf("failed to write profile file: %w", err)
	}

	return nil
}

// LoadProfile loads a profile from a JSON file by ID
func (ps *ProfileStorage) LoadProfile(profileID string) (*Profile, error) {
	filename := filepath.Join(ps.profilesDir, fmt.Sprintf("%s.json", profileID))

	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to read profile file: %w", err)
	}

	var profile Profile
	if err := json.Unmarshal(data, &profile); err != nil {
		return nil, fmt.Errorf("failed to unmarshal profile: %w", err)
	}

	return &profile, nil
}

// LoadAllProfiles loads all profiles from the profiles directory
func (ps *ProfileStorage) LoadAllProfiles() ([]*Profile, error) {
	files, err := filepath.Glob(filepath.Join(ps.profilesDir, "*.json"))
	if err != nil {
		return nil, fmt.Errorf("failed to glob profile files: %w", err)
	}

	profiles := make([]*Profile, 0, len(files))
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			fmt.Printf("⚠️  Warning: Failed to read %s: %v\n", file, err)
			continue
		}

		var profile Profile
		if err := json.Unmarshal(data, &profile); err != nil {
			fmt.Printf("⚠️  Warning: Failed to parse %s: %v\n", file, err)
			continue
		}

		profiles = append(profiles, &profile)
	}

	return profiles, nil
}

// DeleteProfile deletes a profile by ID
func (ps *ProfileStorage) DeleteProfile(profileID string) error {
	filename := filepath.Join(ps.profilesDir, fmt.Sprintf("%s.json", profileID))

	if err := os.Remove(filename); err != nil {
		return fmt.Errorf("failed to delete profile file: %w", err)
	}

	return nil
}

// UpdateProfile updates an existing profile
func (ps *ProfileStorage) UpdateProfile(profile *Profile) error {
	return ps.SaveProfile(profile)
}
