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

// Task represents a checkout task that references an Account and Profile
type Task struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"` // "stopped", "waiting", "running"
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	LastUsed  time.Time `json:"last_used"`

	// NEW: Task type system
	TaskType string `json:"task_type"` // "checkout" or "monitor"

	// NEW: Monitor-specific configuration
	MonitorConfig *MonitorConfig `json:"monitor_config,omitempty"`

	// REFERENCES (instead of embedded data)
	AccountID string `json:"account_id"` // References Account by ID
	ProfileID string `json:"profile_id"` // References Profile by ID (empty = not linked)

	// Task-specific proxy and user-agent (assigned once, used consistently for Shape consistency)
	Proxy         string `json:"proxy"`          // Dedicated proxy from proxiesMain.txt
	UserAgent     string `json:"user_agent"`     // Dedicated UA for this task
	AssignedProxy string `json:"assigned_proxy"` // Proxy assigned before checkout starts (used for Shape API + checkout)
	ProxyGroupID  string `json:"proxy_group_id"` // Proxy group to rotate through; empty = localhost (direct)

	// Checkout attempt tracking (per-TCIN limit: max 10 attempts per SKU)
	CheckoutAttempts      map[string]int       `json:"checkout_attempts"`       // TCIN → attempt count
	CheckoutAttemptTimes  map[string]time.Time `json:"checkout_attempt_times"`  // TCIN → last attempt timestamp (for 5-min cooldown)

	// Multi-cart tracking (per-pair attempts)
	MultiCartAttempts     map[string]int       `json:"multi_cart_attempts"`      // "SKU1+SKU2" → attempt count
	MultiCartAttemptTimes map[string]time.Time `json:"multi_cart_attempt_times"` // "SKU1+SKU2" → last attempt timestamp

	// Per-task SKU filtering (if empty/nil, respond to all alerts)
	AllowedSKUs []string `json:"allowed_skus,omitempty"` // TCINs this task should respond to

	// Per-task checkout quantity (number of items to add to cart)
	Quantity int `json:"quantity,omitempty"` // Quantity per checkout attempt (default: 1)

	// Force ping flag (used during testing to skip 424 retries)
	ForcePing bool `json:"force_ping,omitempty"`

	// Fast Mode - enables Buy Now checkout flow (53% faster)
	FastMode bool `json:"fast_mode,omitempty"`

	// Stop after ATC — task stops with atc_success/atc_failed badge after Add-to-Cart
	StopOnATC bool `json:"stop_on_atc,omitempty"`

	// Checkout behavior control
	MaxCheckoutAttempts int  `json:"max_checkout_attempts,omitempty"` // 0 = unlimited (per TCIN)
	StopAfterSuccess    bool `json:"stop_after_success,omitempty"`    // Stop task after successful checkout

	// Preload state: true once ValidateAndSyncProfile + PI setup has completed for this task.
	// Reset by ClearTaskData or when the profile fingerprint changes.
	PreloadComplete           bool   `json:"preload_complete,omitempty"`
	PreloadProfileFingerprint string `json:"preload_profile_fingerprint,omitempty"`
	PreloadShippingAddressID  string `json:"preload_shipping_address_id,omitempty"` // Target address_id from last ValidateAndSyncProfile; passed to PreloadCart dummy ATC to pin the cart session to the current shipping address
	PreloadBillingAddressID   string `json:"preload_billing_address_id,omitempty"`  // Freshly-synced billing address_id; used as selected_profile_address_id in pre_checkout to bypass stale cart-level address copy

	// 429 rate-limit retry configuration
	RateLimitRetryPerProxy  int    `json:"rate_limit_retry_per_proxy"`            // retries per proxy on 429 (default 100, 0 = unlimited)
	RateLimitProxySwitches  int    `json:"rate_limit_proxy_switches"`             // proxy switches on 429 exhaustion (default 3, 0 = unlimited)
	RateLimitProxyGroupID   string `json:"rate_limit_proxy_group_id,omitempty"`   // proxy list for 429 switching (defaults to ProxyGroupID)

	// Shape block retry configuration
	ShapeBlockMaxRetries    int    `json:"shape_block_max_retries"`               // proxy rotations on shape block in ATC (default 5, 0 = unlimited)

	// Post-checkout address redirect
	ChangeAddressOnSubmit  bool   `json:"change_address_on_submit,omitempty"`  // if true, redirect order to MasterAddressProfileID's shipping address after success
	MasterAddressProfileID string `json:"master_address_profile_id,omitempty"` // profile ID whose shipping address to redirect to

	// Live status text for the UI badge (set by running tasks, cleared on stop)
	StatusText string `json:"status_text,omitempty"`

	// TCINs currently confirmed in stock (monitor tasks only, cleared on stop)
	InStockTCINs []string `json:"in_stock_tcins,omitempty"`

	// Checkout state tracking (NOT persisted - in-memory only)
	CheckoutsInProgress map[string]bool `json:"-"` // TCIN → is checkout running (prevents concurrent checkouts)
	checkoutMutex       sync.Mutex      `json:"-"` // Protects CheckoutsInProgress map
}

// ProductInfo holds cached product metadata fetched at monitor start.
type ProductInfo struct {
	Name     string `json:"name"`
	ImageURL string `json:"image_url"`
}

// MonitorConfig contains configuration for monitor tasks
type MonitorConfig struct {
	Mode         string   `json:"mode"`           // "serverside" or "local"
	SKUs         []string `json:"skus"`           // SKUs to monitor (local mode only)
	ProxyGroupID string   `json:"proxy_group_id"` // Proxy group (local mode only)

	// Simplified performance setting (local mode)
	MonitorDelay int `json:"monitor_delay"` // Milliseconds between checks per SKU (default: 2000)

	// DEPRECATED: Keep for backward compatibility, will be ignored if MonitorDelay is set
	TargetRPS      float64 `json:"target_rps,omitempty"`
	InitialWorkers int     `json:"initial_workers,omitempty"`
	MaxWorkers     int     `json:"max_workers,omitempty"`
	MinWorkers     int     `json:"min_workers,omitempty"`

	// Product metadata populated by the monitor at runtime (keyed by TCIN)
	ProductInfos map[string]ProductInfo `json:"product_infos,omitempty"`

	// Last confirmed-working proxy and the hash of the proxy list it was valid for.
	// Used to skip re-scanning on restart when the list hasn't changed.
	LastWorkingProxy string `json:"last_working_proxy,omitempty"`
	ProxyListHash    string `json:"proxy_list_hash,omitempty"`
}

// TaskStorage handles task persistence to JSON files
type TaskStorage struct {
	tasksDir string
}

// NewTaskStorage creates a new task storage manager
func NewTaskStorage(baseDir string) (*TaskStorage, error) {
	tasksDir := filepath.Join(baseDir, "data", "tasks")

	// Create tasks directory if it doesn't exist
	if err := os.MkdirAll(tasksDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create tasks directory: %w", err)
	}

	return &TaskStorage{
		tasksDir: tasksDir,
	}, nil
}

// CreateTask creates a new task linked to an account
func (ts *TaskStorage) CreateTask(accountID string) *Task {
	return &Task{
		ID:               uuid.New().String(),
		TaskType:         "checkout", // Default to checkout task
		AccountID:        accountID,
		ProfileID:        "", // Not linked to profile initially
		Status:           "stopped",
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
		LastUsed:         time.Time{},
		CheckoutAttempts: make(map[string]int),
	}
}

// SaveTask saves a task to a JSON file
func (ts *TaskStorage) SaveTask(task *Task) error {
	task.UpdatedAt = time.Now()
	filename := filepath.Join(ts.tasksDir, fmt.Sprintf("%s.json", task.ID))

	data, err := json.MarshalIndent(task, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal task: %w", err)
	}

	if err := writeFileAtomic(filename, data, 0644); err != nil {
		return fmt.Errorf("failed to write task file: %w", err)
	}

	return nil
}

// LoadTask loads a task from a JSON file by ID
func (ts *TaskStorage) LoadTask(taskID string) (*Task, error) {
	filename := filepath.Join(ts.tasksDir, fmt.Sprintf("%s.json", taskID))

	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to read task file: %w", err)
	}

	var task Task
	if err := json.Unmarshal(data, &task); err != nil {
		return nil, fmt.Errorf("failed to unmarshal task: %w", err)
	}

	// Backward compatibility: Set default TaskType if missing
	if task.TaskType == "" {
		task.TaskType = "checkout"
	}

	return &task, nil
}

// LoadAllTasks loads all tasks from the tasks directory
func (ts *TaskStorage) LoadAllTasks() ([]*Task, error) {
	files, err := filepath.Glob(filepath.Join(ts.tasksDir, "*.json"))
	if err != nil {
		return nil, fmt.Errorf("failed to glob task files: %w", err)
	}

	tasks := make([]*Task, 0, len(files))
	migrated := 0
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			fmt.Printf("⚠️  Warning: Failed to read %s: %v\n", file, err)
			continue
		}

		var task Task
		if err := json.Unmarshal(data, &task); err != nil {
			fmt.Printf("⚠️  Warning: Failed to parse %s: %v\n", file, err)
			continue
		}

		// Backward compatibility: Set default TaskType if missing
		if task.TaskType == "" {
			task.TaskType = "checkout"
			migrated++
			// Save the migrated task
			ts.SaveTask(&task)
		}

		tasks = append(tasks, &task)
	}

	if migrated > 0 {
		fmt.Printf("✅ Migrated %d task(s) to new task type system\n", migrated)
	}

	return tasks, nil
}

// DeleteTask deletes a task by ID
func (ts *TaskStorage) DeleteTask(taskID string) error {
	filename := filepath.Join(ts.tasksDir, fmt.Sprintf("%s.json", taskID))

	if err := os.Remove(filename); err != nil {
		return fmt.Errorf("failed to delete task file: %w", err)
	}

	return nil
}

// UpdateTaskStatus updates the status of a task
func (ts *TaskStorage) UpdateTaskStatus(taskID, status string) error {
	task, err := ts.LoadTask(taskID)
	if err != nil {
		return err
	}

	task.Status = status
	if status == "running" || status == "waiting" {
		task.LastUsed = time.Now()
	}

	return ts.SaveTask(task)
}

// ResetAllTaskStatuses resets all tasks with running/waiting status to stopped
// This is called on GUI startup to clean up stale statuses from previous sessions
func (ts *TaskStorage) ResetAllTaskStatuses() error {
	tasks, err := ts.LoadAllTasks()
	if err != nil {
		return fmt.Errorf("failed to load tasks for status reset: %w", err)
	}

	resetCount := 0
	for _, task := range tasks {
		if task.Status == "running" || task.Status == "waiting" {
			task.Status = "stopped"
			if err := ts.SaveTask(task); err != nil {
				fmt.Printf("⚠️  Failed to reset status for task %s: %v\n", task.ID, err)
				continue
			}
			resetCount++
		}
	}

	if resetCount > 0 {
		fmt.Printf("✅ Reset %d task(s) from stale running/waiting status to stopped\n", resetCount)
	}

	return nil
}

// ValidateTask checks if a task has all required references
func (ts *TaskStorage) ValidateTask(task *Task) error {
	if task.ID == "" {
		return fmt.Errorf("task ID is required")
	}

	// Set default task type if missing
	if task.TaskType == "" {
		task.TaskType = "checkout"
	}

	// Type-specific validation
	switch task.TaskType {
	case "checkout", "test_and_cancel":
		// Checkout tasks require account ID
		if task.AccountID == "" {
			return fmt.Errorf("%s task requires account ID", task.TaskType)
		}
		// ProfileID can be empty - will be validated at task start

	case "monitor":
		// Monitor tasks don't require account/profile
		if task.MonitorConfig == nil {
			return fmt.Errorf("monitor task requires monitor configuration")
		}
		// Validate monitor mode
		if task.MonitorConfig.Mode != "serverside" && task.MonitorConfig.Mode != "local" {
			return fmt.Errorf("invalid monitor mode: %s (must be 'serverside' or 'local')", task.MonitorConfig.Mode)
		}
		// Local mode requires SKUs and proxy group
		if task.MonitorConfig.Mode == "local" {
			if len(task.MonitorConfig.SKUs) == 0 {
				return fmt.Errorf("local monitor requires at least one SKU")
			}
			if task.MonitorConfig.ProxyGroupID == "" {
				return fmt.Errorf("local monitor requires proxy group")
			}
		}

	default:
		return fmt.Errorf("unknown task type: %s", task.TaskType)
	}

	return nil
}

// ResetCheckoutAttempts resets the attempt counter for a specific TCIN
func (t *Task) ResetCheckoutAttempts(tcin string) {
	if t.CheckoutAttempts != nil {
		delete(t.CheckoutAttempts, tcin)
	}
}

// ResetAllCheckoutAttempts clears all checkout attempt counters and timestamps for this task
func (t *Task) ResetAllCheckoutAttempts() {
	t.CheckoutAttempts = make(map[string]int)
	t.CheckoutAttemptTimes = make(map[string]time.Time)
	t.MultiCartAttempts = make(map[string]int)
	t.MultiCartAttemptTimes = make(map[string]time.Time)
}

// GetCheckoutAttemptsCount returns the total number of TCINs with attempts
func (t *Task) GetCheckoutAttemptsCount() int {
	if t.CheckoutAttempts == nil {
		return 0
	}
	return len(t.CheckoutAttempts)
}

// ContainsTCIN checks if a TCIN is in the task's allowed SKU list
// If AllowedSKUs is empty, all TCINs are allowed
func (t *Task) ContainsTCIN(tcin string) bool {
	// If no filter is set, allow all TCINs
	if len(t.AllowedSKUs) == 0 {
		return true
	}

	// Check if TCIN is in the allowed list
	for _, allowedTCIN := range t.AllowedSKUs {
		if allowedTCIN == tcin {
			return true
		}
	}

	return false
}

// GetAttemptCount returns the attempt count for a specific TCIN
func (t *Task) GetAttemptCount(tcin string) int {
	if t.CheckoutAttempts == nil {
		return 0
	}
	return t.CheckoutAttempts[tcin]
}

// IncrementAttemptCount increments the attempt counter for a specific TCIN
func (t *Task) IncrementAttemptCount(tcin string) {
	if t.CheckoutAttempts == nil {
		t.CheckoutAttempts = make(map[string]int)
	}
	t.CheckoutAttempts[tcin]++
}

// GetMonitorSettings calculates worker and RPS settings from simplified config
// Returns (workers, targetRPS) based on MonitorDelay and SKU count
func (mc *MonitorConfig) GetMonitorSettings() (workers int, targetRPS float64) {
	// New config path: Use MonitorDelay
	if mc.MonitorDelay > 0 {
		// Workers = number of SKUs (1 worker per SKU)
		workers = len(mc.SKUs)
		if workers == 0 {
			workers = 1 // At least 1 worker
		}

		// Calculate RPS: workers / (delay in seconds)
		// Example: 5 workers, 2000ms delay → 5 * 1000 / 2000 = 2.5 RPS
		targetRPS = float64(workers) * 1000.0 / float64(mc.MonitorDelay)

		return workers, targetRPS
	}

	// Legacy fallback path: Use old settings
	if mc.InitialWorkers > 0 {
		return mc.InitialWorkers, mc.TargetRPS
	}

	// Default fallback: 1 worker per SKU, 0.5 RPS (2 seconds per check)
	workers = len(mc.SKUs)
	if workers == 0 {
		workers = 1
	}
	return workers, 0.5
}

// GetAttemptTime returns the last attempt timestamp for a TCIN
func (t *Task) GetAttemptTime(tcin string) (time.Time, bool) {
	if t.CheckoutAttemptTimes == nil {
		return time.Time{}, false
	}
	timestamp, exists := t.CheckoutAttemptTimes[tcin]
	return timestamp, exists
}

// SetAttemptTime records the timestamp for a checkout attempt
func (t *Task) SetAttemptTime(tcin string, timestamp time.Time) {
	if t.CheckoutAttemptTimes == nil {
		t.CheckoutAttemptTimes = make(map[string]time.Time)
	}
	t.CheckoutAttemptTimes[tcin] = timestamp
}

// ResetCheckoutAttemptsAndTime resets BOTH counter and timestamp for a TCIN
func (t *Task) ResetCheckoutAttemptsAndTime(tcin string) {
	if t.CheckoutAttempts != nil {
		delete(t.CheckoutAttempts, tcin)
	}
	if t.CheckoutAttemptTimes != nil {
		delete(t.CheckoutAttemptTimes, tcin)
	}
}

// TryStartCheckout attempts to lock checkout for a TCIN
// Returns true if lock acquired, false if checkout already in progress
func (t *Task) TryStartCheckout(tcin string) bool {
	t.checkoutMutex.Lock()
	defer t.checkoutMutex.Unlock()

	if t.CheckoutsInProgress == nil {
		t.CheckoutsInProgress = make(map[string]bool)
	}

	if t.CheckoutsInProgress[tcin] {
		return false // Already processing
	}

	t.CheckoutsInProgress[tcin] = true
	return true
}

// FinishCheckout releases the checkout lock for a TCIN
func (t *Task) FinishCheckout(tcin string) {
	t.checkoutMutex.Lock()
	defer t.checkoutMutex.Unlock()

	if t.CheckoutsInProgress != nil {
		delete(t.CheckoutsInProgress, tcin)
	}
}
