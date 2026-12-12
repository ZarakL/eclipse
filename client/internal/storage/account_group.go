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

// AccountGroup represents a named group of accounts
type AccountGroup struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	AccountIDs []string  `json:"account_ids"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// AccountGroupStorage manages account group persistence
type AccountGroupStorage struct {
	dataDir string
	mutex   sync.RWMutex
	cache   map[string]*AccountGroup
}

// NewAccountGroupStorage creates a new account group storage manager
func NewAccountGroupStorage(dataDir string) (*AccountGroupStorage, error) {
	groupsDir := filepath.Join(dataDir, "account_groups")

	// Create directory if it doesn't exist
	if err := os.MkdirAll(groupsDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create account groups directory: %w", err)
	}

	storage := &AccountGroupStorage{
		dataDir: groupsDir,
		cache:   make(map[string]*AccountGroup),
	}

	// Load all existing groups into cache
	if err := storage.loadAll(); err != nil {
		return nil, fmt.Errorf("failed to load account groups: %w", err)
	}

	return storage, nil
}

// Create creates a new account group
func (s *AccountGroupStorage) Create(name string) (*AccountGroup, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	group := &AccountGroup{
		ID:         uuid.New().String(),
		Name:       name,
		AccountIDs: []string{},
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	}

	if err := s.save(group); err != nil {
		return nil, err
	}

	s.cache[group.ID] = group
	return group, nil
}

// Get retrieves an account group by ID
func (s *AccountGroupStorage) Get(groupID string) (*AccountGroup, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return nil, fmt.Errorf("account group not found: %s", groupID)
	}

	return group, nil
}

// GetAll returns all account groups
func (s *AccountGroupStorage) GetAll() []*AccountGroup {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	groups := make([]*AccountGroup, 0, len(s.cache))
	for _, group := range s.cache {
		groups = append(groups, group)
	}

	return groups
}

// Update updates an existing account group
func (s *AccountGroupStorage) Update(group *AccountGroup) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, exists := s.cache[group.ID]; !exists {
		return fmt.Errorf("account group not found: %s", group.ID)
	}

	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	s.cache[group.ID] = group
	return nil
}

// Delete removes an account group
func (s *AccountGroupStorage) Delete(groupID string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, exists := s.cache[groupID]; !exists {
		return fmt.Errorf("account group not found: %s", groupID)
	}

	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", groupID))
	if err := os.Remove(filePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to delete account group file: %w", err)
	}

	delete(s.cache, groupID)
	return nil
}

// AddAccount adds an account to a group
func (s *AccountGroupStorage) AddAccount(groupID, accountID string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	group, exists := s.cache[groupID]
	if !exists {
		return fmt.Errorf("account group not found: %s", groupID)
	}

	// Check if account already exists in group
	for _, aid := range group.AccountIDs {
		if aid == accountID {
			return nil // Already in group
		}
	}

	group.AccountIDs = append(group.AccountIDs, accountID)
	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	return nil
}

// RemoveAccount removes an account from a group
func (s *AccountGroupStorage) RemoveAccount(groupID, accountID string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	group, exists := s.cache[groupID]
	if !exists {
		return fmt.Errorf("account group not found: %s", groupID)
	}

	// Find and remove the account
	newAccountIDs := []string{}
	found := false

	for _, aid := range group.AccountIDs {
		if aid == accountID {
			found = true
			continue // Skip this account
		}
		newAccountIDs = append(newAccountIDs, aid)
	}

	if !found {
		return fmt.Errorf("account not found in group: %s", accountID)
	}

	group.AccountIDs = newAccountIDs
	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	return nil
}

// GetAccountIDs returns all account IDs in a group
func (s *AccountGroupStorage) GetAccountIDs(groupID string) ([]string, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return nil, fmt.Errorf("account group not found: %s", groupID)
	}

	return group.AccountIDs, nil
}

// GetAccountCount returns the number of accounts in a group
func (s *AccountGroupStorage) GetAccountCount(groupID string) (int, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return 0, fmt.Errorf("account group not found: %s", groupID)
	}

	return len(group.AccountIDs), nil
}

// save persists an account group to disk
func (s *AccountGroupStorage) save(group *AccountGroup) error {
	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", group.ID))

	data, err := json.MarshalIndent(group, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal account group: %w", err)
	}

	if err := writeFileAtomic(filePath, data, 0644); err != nil {
		return fmt.Errorf("failed to write account group file: %w", err)
	}

	return nil
}

// loadAll loads all account groups from disk into cache
func (s *AccountGroupStorage) loadAll() error {
	entries, err := os.ReadDir(s.dataDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // Directory doesn't exist yet, that's okay
		}
		return fmt.Errorf("failed to read account groups directory: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}

		filePath := filepath.Join(s.dataDir, entry.Name())
		data, err := os.ReadFile(filePath)
		if err != nil {
			fmt.Printf("Warning: failed to read account group file %s: %v\n", entry.Name(), err)
			continue
		}

		var group AccountGroup
		if err := json.Unmarshal(data, &group); err != nil {
			fmt.Printf("Warning: failed to parse account group file %s: %v\n", entry.Name(), err)
			continue
		}

		s.cache[group.ID] = &group
	}

	return nil
}
