package admin

import (
	"sync"
)

// FeatureFlagManager manages global feature flags that can be toggled by admin
type FeatureFlagManager struct {
	flags map[string]bool
	mu    sync.RWMutex

	// Callback to notify when a flag changes
	onFlagChange func(feature string, enabled bool)
}

// NewFeatureFlagManager creates a new feature flag manager with all features enabled by default
func NewFeatureFlagManager() *FeatureFlagManager {
	return &FeatureFlagManager{
		flags: map[string]bool{
			"monitor":       true, // Serverside monitoring
			"api_harvester": true, // API harvester
		},
	}
}

// SetOnFlagChange sets a callback that is called when a flag changes
func (f *FeatureFlagManager) SetOnFlagChange(callback func(feature string, enabled bool)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onFlagChange = callback
}

// IsEnabled checks if a feature is enabled
func (f *FeatureFlagManager) IsEnabled(feature string) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()

	enabled, exists := f.flags[feature]
	if !exists {
		return true // Unknown features default to enabled
	}
	return enabled
}

// SetEnabled sets the enabled state for a feature
func (f *FeatureFlagManager) SetEnabled(feature string, enabled bool) {
	f.mu.Lock()
	f.flags[feature] = enabled
	callback := f.onFlagChange
	f.mu.Unlock()

	if callback != nil {
		callback(feature, enabled)
	}
}

// GetAllFlags returns a copy of all feature flags
func (f *FeatureFlagManager) GetAllFlags() map[string]bool {
	f.mu.RLock()
	defer f.mu.RUnlock()

	flags := make(map[string]bool)
	for k, v := range f.flags {
		flags[k] = v
	}
	return flags
}
