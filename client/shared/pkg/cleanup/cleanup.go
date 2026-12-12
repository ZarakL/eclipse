package cleanup

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

var (
	activeTempDirs       = make([]string, 0)
	tempDirMutex         sync.Mutex
	failedProfiles       = make(map[string]bool) // Track profiles that failed to delete (to avoid log spam)
	failedProfilesMutex  sync.Mutex
)

// KillZombieBrowsers kills any lingering browser processes that may be holding file locks.
// This is cross-platform and handles Windows, Mac, and Linux.
func KillZombieBrowsers() {
	// Common browser process names that rod/chromedp may spawn
	browserProcesses := []string{
		"chrome",
		"chromium",
		"aloha",
		"brave",
		"msedge",
		"opera",
	}

	if runtime.GOOS == "windows" {
		// Windows: use taskkill /F /IM <process>.exe
		for _, proc := range browserProcesses {
			// Kill main process
			cmd := exec.Command("taskkill", "/F", "/IM", proc+".exe")
			cmd.Run() // Ignore errors - process may not exist

			// Also kill any crashpad handlers
			crashpad := exec.Command("taskkill", "/F", "/IM", proc+"_crashpad_handler.exe")
			crashpad.Run()
		}
		// Kill generic crashpad handler
		exec.Command("taskkill", "/F", "/IM", "crashpad_handler.exe").Run()
	} else {
		// Mac/Linux: use pkill -9 <process>
		for _, proc := range browserProcesses {
			cmd := exec.Command("pkill", "-9", proc)
			cmd.Run() // Ignore errors - process may not exist
		}
		// Kill crashpad handlers on Mac/Linux
		exec.Command("pkill", "-9", "crashpad").Run()
		exec.Command("pkill", "-9", "chrome_crashpad").Run()
	}
}

// RegisterTempDir tracks a temp directory for emergency cleanup
func RegisterTempDir(dir string) {
	tempDirMutex.Lock()
	defer tempDirMutex.Unlock()
	activeTempDirs = append(activeTempDirs, dir)
}

// CleanupAllTempDirs removes all tracked temp directories
func CleanupAllTempDirs() {
	tempDirMutex.Lock()
	defer tempDirMutex.Unlock()

	for _, dir := range activeTempDirs {
		log.Printf("Emergency cleanup: %s", dir)
		if err := os.RemoveAll(dir); err != nil {
			log.Printf("Warning: Failed to remove %s: %v", dir, err)
		}
	}
	activeTempDirs = nil
}

// CleanupOldTempDirs removes stale temp directories (>1 hour old)
func CleanupOldTempDirs() {
	tempDir := os.TempDir()

	// Patterns for chromedp and browser temp dirs (PRIMARY cleanup - BIGGEST ISSUE)
	chromedpPatterns := []string{
		"chromedp-runner*", // Chromedp browser profiles (~110MB currently!)
	}

	// Patterns for our proxy extensions (SECONDARY cleanup)
	proxyPatterns := []string{
		"proxy-extension-*",
		"proxy-ext-*",
		"proxy_ext_*",
		"proxy-auth-*", // Proxy auth temp dirs
	}

	// Patterns for Chrome temporary files (TERTIARY cleanup)
	chromePatterns := []string{
		"scoped_dir*",          // Chrome temp profile dirs
		"chrome_CRASHPAD*",     // Chrome crash handler temp dirs
		"chrome_drag*",         // Chrome drag-and-drop temp dirs
		"chrome-user-data-*",   // Chrome user data temp dirs
		".com.google.Chrome.*", // Chrome temp data
	}

	allPatterns := append(chromedpPatterns, proxyPatterns...)
	allPatterns = append(allPatterns, chromePatterns...)

	for _, pattern := range allPatterns {
		matches, err := filepath.Glob(filepath.Join(tempDir, pattern))
		if err != nil {
			continue
		}

		for _, path := range matches {
			info, err := os.Stat(path)
			if err != nil {
				continue
			}

			// Clean if older than 1 hour
			if time.Since(info.ModTime()) > 1*time.Hour {
				log.Printf("Cleaning up old temp dir: %s", path)
				if err := os.RemoveAll(path); err != nil {
					log.Printf("Warning: Failed to remove %s: %v", path, err)
				}
			}
		}
	}

	// Special case: Rod browser profiles (nested directories in rod/user-data/)
	// These are created by go-rod and can accumulate to 28GB+ over time!
	rodUserDataPath := filepath.Join(tempDir, "rod", "user-data")
	if _, err := os.Stat(rodUserDataPath); err == nil {
		entries, err := os.ReadDir(rodUserDataPath)
		if err == nil {
			cleanedCount := 0
			log.Printf("Found %d rod browser profiles, checking ages...", len(entries))

			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}

				profilePath := filepath.Join(rodUserDataPath, entry.Name())
				info, err := os.Stat(profilePath)
				if err != nil {
					continue
				}

				// Clean if older than 1 hour
				if time.Since(info.ModTime()) > 1*time.Hour {
					log.Printf("Cleaning up old rod profile: %s", entry.Name())
					if err := os.RemoveAll(profilePath); err != nil {
						log.Printf("Warning: Failed to remove %s: %v", profilePath, err)
					} else {
						cleanedCount++
					}
				}
			}

			if cleanedCount > 0 {
				log.Printf("Cleaned up %d old rod browser profiles", cleanedCount)
			}
		}
	}
}

// CleanupRodProfilesPeriodically runs cleanup every interval in a background goroutine
func CleanupRodProfilesPeriodically(interval time.Duration, stopChan <-chan bool) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			// Clean Rod profiles older than 5 minutes (more aggressive than 1 hour)
			CleanupRodProfiles(5 * time.Minute)
		case <-stopChan:
			// Final cleanup on stop
			CleanupRodProfiles(0) // Clean ALL profiles
			return
		}
	}
}

// CleanupRodProfiles removes Rod user data directories older than maxAge.
// FIXED: Uses os.ReadDir instead of filepath.Walk to avoid walking INTO profile
// directories and deleting Chrome internals (Network/, ShaderCache/, etc.)
// instead of the profile directories themselves.
func CleanupRodProfiles(maxAge time.Duration) {
	tempDir := os.TempDir()
	rodUserDataPath := filepath.Join(tempDir, "rod", "user-data")

	// Check if rod directory exists
	if _, err := os.Stat(rodUserDataPath); os.IsNotExist(err) {
		return // Nothing to clean
	}

	// Read ONLY top-level entries (not recursive!)
	entries, err := os.ReadDir(rodUserDataPath)
	if err != nil {
		log.Printf("⚠️ Rod cleanup: failed to read directory: %v", err)
		return
	}

	cleanedCount := 0
	retryProfiles := []string{} // Track profiles that failed first attempt (for retry)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		profileName := entry.Name()
		profilePath := filepath.Join(rodUserDataPath, profileName)

		// Skip profiles that have already failed (avoid log spam)
		failedProfilesMutex.Lock()
		alreadyFailed := failedProfiles[profileName]
		failedProfilesMutex.Unlock()
		if alreadyFailed && maxAge != 0 {
			// Only skip for periodic cleanup, not for full cleanup (maxAge == 0)
			continue
		}

		info, err := os.Stat(profilePath)
		if err != nil {
			continue
		}

		// Check age - delete if older than maxAge (or all if maxAge == 0)
		if maxAge == 0 || time.Since(info.ModTime()) > maxAge {
			if err := os.RemoveAll(profilePath); err == nil {
				log.Printf("🧹 Cleaned Rod profile: %s", profileName)
				cleanedCount++
				// Remove from failed list if it was there
				failedProfilesMutex.Lock()
				delete(failedProfiles, profileName)
				failedProfilesMutex.Unlock()
			} else {
				// Track for retry
				retryProfiles = append(retryProfiles, profilePath)
			}
		}
	}

	// Retry failed profiles after a short delay (handles Windows file lock issues)
	if len(retryProfiles) > 0 {
		time.Sleep(500 * time.Millisecond) // Wait for file handles to release
		for _, profilePath := range retryProfiles {
			profileName := filepath.Base(profilePath)
			if err := os.RemoveAll(profilePath); err == nil {
				log.Printf("🧹 Cleaned Rod profile (retry): %s", profileName)
				cleanedCount++
				failedProfilesMutex.Lock()
				delete(failedProfiles, profileName)
				failedProfilesMutex.Unlock()
			} else {
				// Mark as failed so we don't spam logs on next cleanup cycle
				failedProfilesMutex.Lock()
				if !failedProfiles[profileName] {
					// Only log the first time it fails
					log.Printf("⚠️ Profile %s locked by another process, will retry later", profileName)
					failedProfiles[profileName] = true
				}
				failedProfilesMutex.Unlock()
			}
		}
	}

	if cleanedCount > 0 {
		log.Printf("🧹 Cleaned %d rod browser profiles", cleanedCount)
	}
}
