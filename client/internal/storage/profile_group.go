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

// ProfileGroup represents a named group of profiles
type ProfileGroup struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	ProfileIDs []string  `json:"profile_ids"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// ProfileGroupStorage manages profile group persistence
type ProfileGroupStorage struct {
	dataDir string
	mutex   sync.RWMutex
	cache   map[string]*ProfileGroup
}

// NewProfileGroupStorage creates a new profile group storage manager
func NewProfileGroupStorage(dataDir string) (*ProfileGroupStorage, error) {
	groupsDir := filepath.Join(dataDir, "profile_groups")

	// Create directory if it doesn't exist
	if err := os.MkdirAll(groupsDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create profile groups directory: %w", err)
	}

	storage := &ProfileGroupStorage{
		dataDir: groupsDir,
		cache:   make(map[string]*ProfileGroup),
	}

	// Load all existing groups into cache
	if err := storage.loadAll(); err != nil {
		return nil, fmt.Errorf("failed to load profile groups: %w", err)
	}

	return storage, nil
}

// Create creates a new profile group
func (s *ProfileGroupStorage) Create(name string) (*ProfileGroup, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	group := &ProfileGroup{
		ID:         uuid.New().String(),
		Name:       name,
		ProfileIDs: []string{},
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	}

	if err := s.save(group); err != nil {
		return nil, err
	}

	s.cache[group.ID] = group
	return group, nil
}

// Get retrieves a profile group by ID
func (s *ProfileGroupStorage) Get(groupID string) (*ProfileGroup, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return nil, fmt.Errorf("profile group not found: %s", groupID)
	}

	return group, nil
}

// GetAll returns all profile groups
func (s *ProfileGroupStorage) GetAll() []*ProfileGroup {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	groups := make([]*ProfileGroup, 0, len(s.cache))
	for _, group := range s.cache {
		groups = append(groups, group)
	}

	return groups
}

// Update updates an existing profile group
func (s *ProfileGroupStorage) Update(group *ProfileGroup) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, exists := s.cache[group.ID]; !exists {
		return fmt.Errorf("profile group not found: %s", group.ID)
	}

	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	s.cache[group.ID] = group
	return nil
}

// Delete removes a profile group
func (s *ProfileGroupStorage) Delete(groupID string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, exists := s.cache[groupID]; !exists {
		return fmt.Errorf("profile group not found: %s", groupID)
	}

	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", groupID))
	if err := os.Remove(filePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to delete profile group file: %w", err)
	}

	delete(s.cache, groupID)
	return nil
}

// AddProfile adds a profile to a group
func (s *ProfileGroupStorage) AddProfile(groupID, profileID string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	group, exists := s.cache[groupID]
	if !exists {
		return fmt.Errorf("profile group not found: %s", groupID)
	}

	// Check if profile already exists in group
	for _, pid := range group.ProfileIDs {
		if pid == profileID {
			return nil // Already in group
		}
	}

	group.ProfileIDs = append(group.ProfileIDs, profileID)
	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	return nil
}

// RemoveProfile removes a profile from a group
func (s *ProfileGroupStorage) RemoveProfile(groupID, profileID string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	group, exists := s.cache[groupID]
	if !exists {
		return fmt.Errorf("profile group not found: %s", groupID)
	}

	// Find and remove the profile
	newProfileIDs := []string{}
	found := false

	for _, pid := range group.ProfileIDs {
		if pid == profileID {
			found = true
			continue // Skip this profile
		}
		newProfileIDs = append(newProfileIDs, pid)
	}

	if !found {
		return fmt.Errorf("profile not found in group: %s", profileID)
	}

	group.ProfileIDs = newProfileIDs
	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	return nil
}

// GetProfileIDs returns all profile IDs in a group
func (s *ProfileGroupStorage) GetProfileIDs(groupID string) ([]string, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return nil, fmt.Errorf("profile group not found: %s", groupID)
	}

	return group.ProfileIDs, nil
}

// GetProfileCount returns the number of profiles in a group
func (s *ProfileGroupStorage) GetProfileCount(groupID string) (int, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return 0, fmt.Errorf("profile group not found: %s", groupID)
	}

	return len(group.ProfileIDs), nil
}

// save persists a profile group to disk
func (s *ProfileGroupStorage) save(group *ProfileGroup) error {
	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", group.ID))

	data, err := json.MarshalIndent(group, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal profile group: %w", err)
	}

	if err := writeFileAtomic(filePath, data, 0644); err != nil {
		return fmt.Errorf("failed to write profile group file: %w", err)
	}

	return nil
}

// loadAll loads all profile groups from disk into cache
func (s *ProfileGroupStorage) loadAll() error {
	entries, err := os.ReadDir(s.dataDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // Directory doesn't exist yet, that's okay
		}
		return fmt.Errorf("failed to read profile groups directory: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}

		filePath := filepath.Join(s.dataDir, entry.Name())
		data, err := os.ReadFile(filePath)
		if err != nil {
			fmt.Printf("Warning: failed to read profile group file %s: %v\n", entry.Name(), err)
			continue
		}

		var group ProfileGroup
		if err := json.Unmarshal(data, &group); err != nil {
			fmt.Printf("Warning: failed to parse profile group file %s: %v\n", entry.Name(), err)
			continue
		}

		s.cache[group.ID] = &group
	}

	return nil
}
