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

// TaskGroup represents a named group of tasks
type TaskGroup struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	TaskIDs   []string  `json:"task_ids"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TaskGroupStorage manages task group persistence
type TaskGroupStorage struct {
	dataDir string
	mutex   sync.RWMutex
	cache   map[string]*TaskGroup
}

// NewTaskGroupStorage creates a new task group storage manager
func NewTaskGroupStorage(dataDir string) (*TaskGroupStorage, error) {
	groupsDir := filepath.Join(dataDir, "task_groups")

	// Create directory if it doesn't exist
	if err := os.MkdirAll(groupsDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create task groups directory: %w", err)
	}

	storage := &TaskGroupStorage{
		dataDir: groupsDir,
		cache:   make(map[string]*TaskGroup),
	}

	// Load all existing groups into cache
	if err := storage.loadAll(); err != nil {
		return nil, fmt.Errorf("failed to load task groups: %w", err)
	}

	return storage, nil
}

// Create creates a new task group
func (s *TaskGroupStorage) Create(name string) (*TaskGroup, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	group := &TaskGroup{
		ID:        uuid.New().String(),
		Name:      name,
		TaskIDs:   []string{},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	if err := s.save(group); err != nil {
		return nil, err
	}

	s.cache[group.ID] = group
	return group, nil
}

// Get retrieves a task group by ID
func (s *TaskGroupStorage) Get(groupID string) (*TaskGroup, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return nil, fmt.Errorf("task group not found: %s", groupID)
	}

	return group, nil
}

// GetAll returns all task groups
func (s *TaskGroupStorage) GetAll() []*TaskGroup {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	groups := make([]*TaskGroup, 0, len(s.cache))
	for _, group := range s.cache {
		groups = append(groups, group)
	}

	return groups
}

// Update updates an existing task group
func (s *TaskGroupStorage) Update(group *TaskGroup) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, exists := s.cache[group.ID]; !exists {
		return fmt.Errorf("task group not found: %s", group.ID)
	}

	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	s.cache[group.ID] = group
	return nil
}

// Delete removes a task group
func (s *TaskGroupStorage) Delete(groupID string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, exists := s.cache[groupID]; !exists {
		return fmt.Errorf("task group not found: %s", groupID)
	}

	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", groupID))
	if err := os.Remove(filePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to delete task group file: %w", err)
	}

	delete(s.cache, groupID)
	return nil
}

// AddTask adds a task to a group
func (s *TaskGroupStorage) AddTask(groupID, taskID string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	group, exists := s.cache[groupID]
	if !exists {
		return fmt.Errorf("task group not found: %s", groupID)
	}

	// Check if task already exists in group
	for _, tid := range group.TaskIDs {
		if tid == taskID {
			return nil // Already in group
		}
	}

	group.TaskIDs = append(group.TaskIDs, taskID)
	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	return nil
}

// RemoveTask removes a task from a group
func (s *TaskGroupStorage) RemoveTask(groupID, taskID string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	group, exists := s.cache[groupID]
	if !exists {
		return fmt.Errorf("task group not found: %s", groupID)
	}

	// Find and remove the task
	newTaskIDs := []string{}
	found := false

	for _, tid := range group.TaskIDs {
		if tid == taskID {
			found = true
			continue // Skip this task
		}
		newTaskIDs = append(newTaskIDs, tid)
	}

	if !found {
		return fmt.Errorf("task not found in group: %s", taskID)
	}

	group.TaskIDs = newTaskIDs
	group.UpdatedAt = time.Now()

	if err := s.save(group); err != nil {
		return err
	}

	return nil
}

// GetTaskIDs returns all task IDs in a group
func (s *TaskGroupStorage) GetTaskIDs(groupID string) ([]string, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return nil, fmt.Errorf("task group not found: %s", groupID)
	}

	return group.TaskIDs, nil
}

// GetTaskCount returns the number of tasks in a group
func (s *TaskGroupStorage) GetTaskCount(groupID string) (int, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	group, exists := s.cache[groupID]
	if !exists {
		return 0, fmt.Errorf("task group not found: %s", groupID)
	}

	return len(group.TaskIDs), nil
}

// save persists a task group to disk
func (s *TaskGroupStorage) save(group *TaskGroup) error {
	filePath := filepath.Join(s.dataDir, fmt.Sprintf("%s.json", group.ID))

	data, err := json.MarshalIndent(group, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal task group: %w", err)
	}

	if err := writeFileAtomic(filePath, data, 0644); err != nil {
		return fmt.Errorf("failed to write task group file: %w", err)
	}

	return nil
}

// loadAll loads all task groups from disk into cache
func (s *TaskGroupStorage) loadAll() error {
	entries, err := os.ReadDir(s.dataDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // Directory doesn't exist yet, that's okay
		}
		return fmt.Errorf("failed to read task groups directory: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}

		filePath := filepath.Join(s.dataDir, entry.Name())
		data, err := os.ReadFile(filePath)
		if err != nil {
			fmt.Printf("Warning: failed to read task group file %s: %v\n", entry.Name(), err)
			continue
		}

		var group TaskGroup
		if err := json.Unmarshal(data, &group); err != nil {
			fmt.Printf("Warning: failed to parse task group file %s: %v\n", entry.Name(), err)
			continue
		}

		s.cache[group.ID] = &group
	}

	return nil
}
