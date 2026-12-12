package cleanup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"go.uber.org/zap"
)

// ProfileCleanerConfig holds configuration for the cleaner
type ProfileCleanerConfig struct {
	Interval    time.Duration // How often to run cleanup (default: 30 min)
	MaxAge      time.Duration // Delete profiles older than this (default: 20 min)
	ProfilePath string        // Path to rod profiles (default: %TEMP%/rod/user-data)
}

// ProfileCleaner manages periodic cleanup of rod browser profiles
type ProfileCleaner struct {
	config      ProfileCleanerConfig
	logger      *zap.Logger
	LogCallback func(string) // Optional callback for GUI log capture
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
}

// NewProfileCleaner creates a new profile cleaner
func NewProfileCleaner(logger *zap.Logger, config *ProfileCleanerConfig) *ProfileCleaner {
	cfg := ProfileCleanerConfig{
		Interval:    30 * time.Minute,
		MaxAge:      20 * time.Minute,
		ProfilePath: filepath.Join(os.TempDir(), "rod", "user-data"),
	}
	if config != nil {
		if config.Interval > 0 {
			cfg.Interval = config.Interval
		}
		if config.MaxAge > 0 {
			cfg.MaxAge = config.MaxAge
		}
		if config.ProfilePath != "" {
			cfg.ProfilePath = config.ProfilePath
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	return &ProfileCleaner{
		config: cfg,
		logger: logger,
		ctx:    ctx,
		cancel: cancel,
	}
}

// logEvent calls the LogCallback if set
func (pc *ProfileCleaner) logEvent(msg string) {
	if pc.LogCallback != nil {
		pc.LogCallback(msg)
	}
}

// Start begins the periodic cleanup goroutine
func (pc *ProfileCleaner) Start() {
	pc.wg.Add(1)
	go pc.cleanupLoop()
	pc.logger.Info("Profile cleaner started",
		zap.Duration("interval", pc.config.Interval),
		zap.Duration("maxAge", pc.config.MaxAge))
}

// Stop gracefully stops the cleaner
func (pc *ProfileCleaner) Stop() {
	pc.cancel()
	pc.wg.Wait()
	pc.logger.Info("Profile cleaner stopped")
}

// cleanupLoop runs cleanup on interval
func (pc *ProfileCleaner) cleanupLoop() {
	defer pc.wg.Done()

	ticker := time.NewTicker(pc.config.Interval)
	defer ticker.Stop()

	// Run initial cleanup after 1 minute (let app stabilize)
	initialDelay := time.NewTimer(1 * time.Minute)
	defer initialDelay.Stop()

	for {
		select {
		case <-pc.ctx.Done():
			return
		case <-initialDelay.C:
			pc.runCleanup()
		case <-ticker.C:
			pc.runCleanup()
		}
	}
}

// runCleanup performs one cleanup cycle
func (pc *ProfileCleaner) runCleanup() {
	pc.logEvent("Scanning rod profiles...")
	entries, err := os.ReadDir(pc.config.ProfilePath)
	if err != nil {
		if !os.IsNotExist(err) {
			pc.logger.Debug("Profile cleanup: directory not accessible", zap.Error(err))
		}
		pc.logEvent("No rod profiles found")
		return
	}

	if len(entries) == 0 {
		pc.logEvent("No rod profiles found")
		return
	}

	now := time.Now()
	cleaned := 0
	skipped := 0

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		profilePath := filepath.Join(pc.config.ProfilePath, entry.Name())

		info, err := entry.Info()
		if err != nil {
			skipped++
			continue
		}

		// Skip profiles newer than MaxAge
		if now.Sub(info.ModTime()) < pc.config.MaxAge {
			continue
		}

		// Try to delete - silently skip if locked
		if err := os.RemoveAll(profilePath); err != nil {
			skipped++ // Likely locked by active browser, will get next cycle
			pc.logEvent(fmt.Sprintf("Skipped (locked): %s", entry.Name()))
			continue
		}
		cleaned++
		pc.logEvent(fmt.Sprintf("Deleted profile: %s", entry.Name()))
	}

	// Only log if we actually did something
	if cleaned > 0 || skipped > 0 {
		pc.logger.Info("Profile cleanup cycle complete",
			zap.Int("cleaned", cleaned),
			zap.Int("skipped", skipped))
	}
	pc.logEvent(fmt.Sprintf("Cleanup complete: %d deleted, %d skipped", cleaned, skipped))
}

// RunNow triggers an immediate cleanup and returns stats
func (pc *ProfileCleaner) RunNow() (cleaned int, skipped int) {
	entries, err := os.ReadDir(pc.config.ProfilePath)
	if err != nil {
		return 0, 0
	}

	now := time.Now()

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		profilePath := filepath.Join(pc.config.ProfilePath, entry.Name())

		info, err := entry.Info()
		if err != nil {
			skipped++
			continue
		}

		// Skip profiles newer than MaxAge
		if now.Sub(info.ModTime()) < pc.config.MaxAge {
			continue
		}

		// Try to delete - silently skip if locked
		if err := os.RemoveAll(profilePath); err != nil {
			skipped++
			continue
		}
		cleaned++
	}

	return cleaned, skipped
}
