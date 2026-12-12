package storage

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// StockAlert represents a stock availability alert
type StockAlert struct {
	SKU       string    `json:"sku"`
	TCIN      string    `json:"tcin"`
	Title     string    `json:"title"`
	Available bool      `json:"available"`
	Timestamp time.Time `json:"timestamp"`
	Source    string    `json:"source"` // "server" or "local"
	// Multi-cart support (force ping with sku1+sku2+sku3 syntax)
	MultiCartTCINs []string `json:"multi_cart_tcins,omitempty"`
	MultiCartNames []string `json:"multi_cart_names,omitempty"`
}

// TaskSubscriber represents a task that subscribes to stock alerts
type TaskSubscriber struct {
	TaskID      string
	AllowedSKUs []string // Empty = all SKUs
	Channel     chan StockAlert
}

// AlertManager manages stock alert routing (replaces Redis pub/sub)
type AlertManager struct {
	subscribers map[string]*TaskSubscriber // taskID -> subscriber
	mutex       sync.Mutex
	alertLog    []StockAlert // Recent alerts for debugging
	logMutex    sync.Mutex

	// Tracks items currently in stock. Doubles as the dedup gate: once a TCIN is added here,
	// further in-stock signals from other monitors for the same TCIN are ignored until MarkOOS
	// clears it. This is the correct semantic dedup — time-based windows fail when monitors are
	// staggered by more than the window.
	currentlyInStock map[string]StockAlert // dedupKey → most recent in-stock alert

	// skipReplayOnce holds taskIDs whose next Subscribe call should not replay currentlyInStock.
	// Set when a task stops after StopAfterSuccess so a manual restart waits for a fresh alert
	// instead of immediately re-triggering checkout from the stale monitor-driven in-stock entry.
	skipReplayOnce map[string]struct{}
}

// NewAlertManager creates a new alert manager
func NewAlertManager() *AlertManager {
	return &AlertManager{
		subscribers:      make(map[string]*TaskSubscriber),
		alertLog:         make([]StockAlert, 0, 100),
		currentlyInStock: make(map[string]StockAlert),
		skipReplayOnce:   make(map[string]struct{}),
	}
}

// Subscribe registers a task to receive stock alerts
func (m *AlertManager) Subscribe(taskID string, allowedSKUs []string) chan StockAlert {
	m.mutex.Lock()

	alertChan := make(chan StockAlert, 100)

	subscriber := &TaskSubscriber{
		TaskID:      taskID,
		AllowedSKUs: allowedSKUs,
		Channel:     alertChan,
	}

	m.subscribers[taskID] = subscriber

	// Snapshot any currently in-stock items that match this subscriber so we can
	// replay them immediately — tasks that start while items are already in stock
	// would otherwise never receive the alert since the monitor only fires on transitions.
	// Exception: if MarkSkipNextReplay was called for this task (e.g. StopAfterSuccess just
	// fired), skip the replay so the task returns to idle instead of immediately re-checking out.
	var replay []StockAlert
	if _, skip := m.skipReplayOnce[taskID]; skip {
		delete(m.skipReplayOnce, taskID)
		fmt.Printf("[AlertManager] Suppressing in-stock replay for task %s (StopAfterSuccess restart)\n", taskID)
	} else {
		for _, alert := range m.currentlyInStock {
			if m.shouldReceiveAlert(subscriber, alert) {
				replay = append(replay, alert)
			}
		}
	}

	m.mutex.Unlock()

	fmt.Printf("[AlertManager] Task %s subscribed (AllowedSKUs: %v)\n", taskID, allowedSKUs)

	for _, alert := range replay {
		select {
		case alertChan <- alert:
			fmt.Printf("[AlertManager] Replayed in-stock alert for SKU %s to task %s\n", alert.SKU, taskID)
		default:
		}
	}

	return alertChan
}

// Unsubscribe removes a task from receiving stock alerts
func (m *AlertManager) Unsubscribe(taskID string) {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	if subscriber, exists := m.subscribers[taskID]; exists {
		close(subscriber.Channel)
		delete(m.subscribers, taskID)

		fmt.Printf("[AlertManager] Task %s unsubscribed\n", taskID)
	}
}

// MarkSkipNextReplay suppresses the currentlyInStock replay for this task's next Subscribe call.
// Call when a task stops after StopAfterSuccess so a manual restart goes to idle instead of
// immediately re-triggering checkout from a stale monitor-driven in-stock entry.
func (m *AlertManager) MarkSkipNextReplay(taskID string) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.skipReplayOnce[taskID] = struct{}{}
	fmt.Printf("[AlertManager] Task %s will skip in-stock replay on next Subscribe\n", taskID)
}

// PublishAlert broadcasts a stock alert to all subscribed tasks
func (m *AlertManager) PublishAlert(alert StockAlert) {
	// Build dedup key: use composite key for multi-cart so different combos aren't falsely deduped
	dedupKey := alert.TCIN
	if len(alert.MultiCartTCINs) > 1 {
		dedupKey = strings.Join(alert.MultiCartTCINs, "+")
	}

	m.mutex.Lock()
	defer m.mutex.Unlock()

	if alert.Available {
		// Deduplicate in-stock signals using currentlyInStock as the gate.
		// Once any monitor fires for a TCIN, all subsequent monitors firing for the same
		// TCIN are ignored until MarkOOS clears it. This correctly handles N monitors
		// watching the same SKUs regardless of how staggered their detection times are.
		// Force pings (explicit user triggers) bypass dedup AND are not stored in
		// currentlyInStock — they are one-shot triggers and must not replay to tasks
		// that subscribe after the ping fires.
		if alert.Source != "force_ping" {
			if _, alreadyInStock := m.currentlyInStock[dedupKey]; alreadyInStock {
				fmt.Printf("[AlertManager] Skipping duplicate in-stock for %s (already tracked in-stock)\n", dedupKey)
				return
			}
			m.currentlyInStock[dedupKey] = alert
		}
	} else {
		delete(m.currentlyInStock, dedupKey)
	}

	// Log the alert
	m.logAlert(alert)

	// Broadcast to all matching subscribers
	sent := 0
	for taskID, subscriber := range m.subscribers {
		if m.shouldReceiveAlert(subscriber, alert) {
			// Non-blocking send
			select {
			case subscriber.Channel <- alert:
				sent++
			default:
				fmt.Printf("[AlertManager] Warning: Alert channel full for task %s\n", taskID)
			}
		}
	}

	fmt.Printf("[AlertManager] Published alert for SKU %s to %d tasks\n", alert.SKU, sent)
}

// shouldReceiveAlert checks if a subscriber should receive an alert
func (m *AlertManager) shouldReceiveAlert(subscriber *TaskSubscriber, alert StockAlert) bool {
	// Force pings bypass all SKU filters — always deliver to every task
	if alert.Source == "force_ping" {
		return true
	}

	// If AllowedSKUs is empty, receive all alerts
	if len(subscriber.AllowedSKUs) == 0 {
		return true
	}

	// Check if primary SKU matches any allowed SKUs
	for _, allowedSKU := range subscriber.AllowedSKUs {
		if allowedSKU == alert.SKU || allowedSKU == alert.TCIN {
			return true
		}
	}

	return false
}

// logAlert adds an alert to the recent alerts log
func (m *AlertManager) logAlert(alert StockAlert) {
	m.logMutex.Lock()
	defer m.logMutex.Unlock()

	m.alertLog = append(m.alertLog, alert)

	// Keep only last 100 alerts
	if len(m.alertLog) > 100 {
		m.alertLog = m.alertLog[len(m.alertLog)-100:]
	}
}

// GetRecentAlerts returns recent alerts for debugging
func (m *AlertManager) GetRecentAlerts() []StockAlert {
	m.logMutex.Lock()
	defer m.logMutex.Unlock()

	// Return copy
	result := make([]StockAlert, len(m.alertLog))
	copy(result, m.alertLog)

	return result
}

// GetSubscriberCount returns the number of active subscribers
func (m *AlertManager) GetSubscriberCount() int {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	return len(m.subscribers)
}

// GetSubscribers returns all active subscribers (for monitoring)
func (m *AlertManager) GetSubscribers() []*TaskSubscriber {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	result := make([]*TaskSubscriber, 0, len(m.subscribers))
	for _, subscriber := range m.subscribers {
		result = append(result, subscriber)
	}

	return result
}

// ClearSubscribers removes all subscribers
func (m *AlertManager) ClearSubscribers() {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	for taskID, subscriber := range m.subscribers {
		close(subscriber.Channel)
		delete(m.subscribers, taskID)
	}

	fmt.Printf("[AlertManager] Cleared all subscribers\n")
}

// UpdateAllowedSKUs updates the allowed SKUs for a task
func (m *AlertManager) UpdateAllowedSKUs(taskID string, allowedSKUs []string) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	subscriber, exists := m.subscribers[taskID]
	if !exists {
		return fmt.Errorf("task not subscribed: %s", taskID)
	}

	subscriber.AllowedSKUs = allowedSKUs

	fmt.Printf("[AlertManager] Updated AllowedSKUs for task %s: %v\n", taskID, allowedSKUs)

	return nil
}

// IsSubscribed checks if a task is currently subscribed
func (m *AlertManager) IsSubscribed(taskID string) bool {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	_, exists := m.subscribers[taskID]
	return exists
}

// GetStats returns alert manager statistics
func (m *AlertManager) GetStats() map[string]interface{} {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	m.logMutex.Lock()
	defer m.logMutex.Unlock()

	// Count alerts by source
	serverAlerts := 0
	localAlerts := 0

	for _, alert := range m.alertLog {
		if alert.Source == "server" {
			serverAlerts++
		} else {
			localAlerts++
		}
	}

	return map[string]interface{}{
		"active_subscribers": len(m.subscribers),
		"total_alerts":       len(m.alertLog),
		"server_alerts":      serverAlerts,
		"local_alerts":       localAlerts,
	}
}

// MarkOOS removes a TCIN from the currently-in-stock cache.
// Call this when the local monitor reports an item going out of stock so that
// tasks subscribing after the OOS transition don't receive a stale in-stock replay.
func (m *AlertManager) MarkOOS(tcin string) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	delete(m.currentlyInStock, tcin)
}

// ClearInStock removes the given TCINs from the in-stock cache.
// Call this when a local monitor stops so restarted tasks don't receive stale replays.
func (m *AlertManager) ClearInStock(tcins []string) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	for _, tcin := range tcins {
		delete(m.currentlyInStock, tcin)
	}
}

// ForcePing manually triggers a stock alert (for testing)
func (m *AlertManager) ForcePing(tcins []string) error {
	for _, tcin := range tcins {
		alert := StockAlert{
			SKU:       tcin,
			TCIN:      tcin,
			Title:     "Manual Ping",
			Available: true,
			Timestamp: time.Now(),
			Source:    "local",
		}

		m.PublishAlert(alert)
	}

	return nil
}

