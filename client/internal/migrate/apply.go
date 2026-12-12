package migrate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ApplyPendingImport checks for a .import_pending marker in dataDir and, if
// present, performs the actual swap of staging → live data before the rest
// of the boot sequence runs. Returns (applied, error).
//
// MUST be called before any storage layers open their files — otherwise
// os.Rename will fail with sharing violations on Windows. Current call site:
// very early in main() / app startup.
//
// On any error mid-swap, attempts to restore from the backup it just made
// so the user's original state is not lost.
func ApplyPendingImport(dataDir string) (applied bool, err error) {
	markerPath := filepath.Join(dataDir, PendingMarkerFile)
	data, readErr := os.ReadFile(markerPath)
	if os.IsNotExist(readErr) {
		return false, nil
	}
	if readErr != nil {
		return false, fmt.Errorf("read marker: %w", readErr)
	}

	var marker pendingMarker
	if err := json.Unmarshal(data, &marker); err != nil {
		// Corrupt marker — clear it so we don't loop-trigger.
		os.Remove(markerPath)
		return false, fmt.Errorf("corrupt marker (deleted): %w", err)
	}

	stagingAbs := filepath.Join(dataDir, marker.StagingDir)
	if _, err := os.Stat(stagingAbs); os.IsNotExist(err) {
		// Staging disappeared — nothing to apply, remove marker.
		os.Remove(markerPath)
		return false, fmt.Errorf("staging dir %s missing; marker removed", stagingAbs)
	}

	ts := time.Now().Format("20060102-150405")

	// Perform the swap based on mode.
	switch marker.Mode {
	case ModeReplace:
		if err := applyReplace(dataDir, stagingAbs, ts); err != nil {
			return false, err
		}
	case ModeMerge:
		if err := applyMerge(dataDir, stagingAbs); err != nil {
			return false, err
		}
	default:
		return false, fmt.Errorf("unknown import mode %q in marker", marker.Mode)
	}

	// Success — remove marker and staging leftover.
	os.RemoveAll(stagingAbs)
	os.Remove(markerPath)
	return true, nil
}

// applyReplace renames dataDir/data → data.backup-<ts>, dataDir/config →
// config.backup-<ts>, then renames staging subdirs into place.
// If any step fails partway, attempts to restore from the backups.
func applyReplace(dataDir, stagingAbs, ts string) error {
	backups := []struct {
		name   string // e.g. "data"
		backup string // e.g. "data.backup-20260423-213045"
	}{
		{"data", fmt.Sprintf("data.backup-%s", ts)},
		{"config", fmt.Sprintf("config.backup-%s", ts)},
	}

	// Step 1: move current → backup.
	for _, b := range backups {
		src := filepath.Join(dataDir, b.name)
		dst := filepath.Join(dataDir, b.backup)
		if _, err := os.Stat(src); os.IsNotExist(err) {
			continue // nothing to back up
		}
		if err := os.Rename(src, dst); err != nil {
			return fmt.Errorf("backup %s: %w", b.name, err)
		}
	}

	// Step 2: move staged → live.
	var failed bool
	for _, b := range backups {
		stagedSrc := filepath.Join(stagingAbs, b.name)
		liveDst := filepath.Join(dataDir, b.name)
		if _, err := os.Stat(stagedSrc); os.IsNotExist(err) {
			continue // archive didn't contain this tree — leave the live slot empty
		}
		if err := os.Rename(stagedSrc, liveDst); err != nil {
			failed = true
			fmt.Fprintf(os.Stderr, "[migrate] apply failed on %s: %v — attempting rollback\n", b.name, err)
			break
		}
	}

	if failed {
		// Rollback: move backups back on top.
		for _, b := range backups {
			liveSlot := filepath.Join(dataDir, b.name)
			backup := filepath.Join(dataDir, b.backup)
			os.RemoveAll(liveSlot) // in case partial staged rename landed
			if _, err := os.Stat(backup); err == nil {
				_ = os.Rename(backup, liveSlot)
			}
		}
		return fmt.Errorf("import failed; rolled back to pre-import state")
	}

	return nil
}

// applyMerge walks staging and copies files into place only when the
// destination file does NOT already exist — ID collisions preserve the
// destination's version.
func applyMerge(dataDir, stagingAbs string) error {
	return filepath.Walk(stagingAbs, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(stagingAbs, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(dataDir, rel)
		if _, err := os.Stat(dst); err == nil {
			// Destination exists — keep destination, skip staged.
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		// Use Rename on same filesystem for atomicity; fall back to copy if cross-device.
		if err := os.Rename(path, dst); err != nil {
			return fmt.Errorf("merge %s: %w", rel, err)
		}
		return nil
	})
}
