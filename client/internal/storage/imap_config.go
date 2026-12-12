package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

// IMAPAccount represents an IMAP email account used for OTP code fetching
type IMAPAccount struct {
	ID          string    `json:"id"`
	Email       string    `json:"email"`
	Password    string    `json:"password"`
	Host        string    `json:"host"`
	Port        int       `json:"port"`
	Provider    string    `json:"provider"` // "gmail", "icloud", "yahoo", "custom"
	Enabled     bool      `json:"enabled"`
	Status      string    `json:"status"`      // "connected", "error", "untested"
	LastError   string    `json:"last_error"`
	LastChecked time.Time `json:"last_checked"`
}

// IMAPAccountsConfig is the top-level JSON structure for IMAP accounts
type IMAPAccountsConfig struct {
	Accounts []IMAPAccount `json:"accounts"`
}

// IMAPConfigStorage handles IMAP account persistence
type IMAPConfigStorage struct {
	configPath string
	mu         sync.RWMutex
}

// NewIMAPConfigStorage creates a new IMAP config storage manager
func NewIMAPConfigStorage(baseDir string) (*IMAPConfigStorage, error) {
	configPath := filepath.Join(baseDir, "config", "imap_accounts.json")

	configDir := filepath.Dir(configPath)
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create config directory: %w", err)
	}

	return &IMAPConfigStorage{
		configPath: configPath,
	}, nil
}

// LoadAccounts loads all IMAP accounts from the JSON file
func (s *IMAPConfigStorage) LoadAccounts() ([]IMAPAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if _, err := os.Stat(s.configPath); os.IsNotExist(err) {
		return []IMAPAccount{}, nil
	}

	data, err := os.ReadFile(s.configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read IMAP config: %w", err)
	}

	var config IMAPAccountsConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse IMAP config: %w", err)
	}

	return config.Accounts, nil
}

// saveAccountsLocked writes accounts to disk (caller must hold write lock)
func (s *IMAPConfigStorage) saveAccountsLocked(accounts []IMAPAccount) error {
	config := IMAPAccountsConfig{Accounts: accounts}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal IMAP config: %w", err)
	}
	if err := writeFileAtomic(s.configPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write IMAP config: %w", err)
	}
	return nil
}

// SaveAccounts saves all IMAP accounts to the JSON file
func (s *IMAPConfigStorage) SaveAccounts(accounts []IMAPAccount) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveAccountsLocked(accounts)
}

// AddAccount adds a new IMAP account
func (s *IMAPConfigStorage) AddAccount(account IMAPAccount) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	accounts, err := s.loadAccountsLocked()
	if err != nil {
		return err
	}

	if account.ID == "" {
		account.ID = uuid.New().String()
	}

	accounts = append(accounts, account)
	return s.saveAccountsLocked(accounts)
}

// RemoveAccount removes an IMAP account by ID
func (s *IMAPConfigStorage) RemoveAccount(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	accounts, err := s.loadAccountsLocked()
	if err != nil {
		return err
	}

	filtered := make([]IMAPAccount, 0, len(accounts))
	for _, a := range accounts {
		if a.ID != id {
			filtered = append(filtered, a)
		}
	}

	return s.saveAccountsLocked(filtered)
}

// UpdateAccount updates an existing IMAP account by ID
func (s *IMAPConfigStorage) UpdateAccount(account IMAPAccount) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	accounts, err := s.loadAccountsLocked()
	if err != nil {
		return err
	}

	for i, a := range accounts {
		if a.ID == account.ID {
			accounts[i] = account
			return s.saveAccountsLocked(accounts)
		}
	}

	return fmt.Errorf("IMAP account not found: %s", account.ID)
}

// GetAccount returns an IMAP account by ID
func (s *IMAPConfigStorage) GetAccount(id string) (*IMAPAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	accounts, err := s.loadAccountsLocked()
	if err != nil {
		return nil, err
	}

	for _, a := range accounts {
		if a.ID == id {
			return &a, nil
		}
	}

	return nil, fmt.Errorf("IMAP account not found: %s", id)
}

// ToggleAccount enables or disables an IMAP account
func (s *IMAPConfigStorage) ToggleAccount(id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	accounts, err := s.loadAccountsLocked()
	if err != nil {
		return err
	}

	for i, a := range accounts {
		if a.ID == id {
			accounts[i].Enabled = enabled
			return s.saveAccountsLocked(accounts)
		}
	}

	return fmt.Errorf("IMAP account not found: %s", id)
}

// loadAccountsLocked reads accounts from disk without acquiring locks (caller must hold lock)
func (s *IMAPConfigStorage) loadAccountsLocked() ([]IMAPAccount, error) {
	if _, err := os.Stat(s.configPath); os.IsNotExist(err) {
		return []IMAPAccount{}, nil
	}

	data, err := os.ReadFile(s.configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read IMAP config: %w", err)
	}

	var config IMAPAccountsConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse IMAP config: %w", err)
	}

	return config.Accounts, nil
}
