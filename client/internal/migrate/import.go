package migrate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Import modes.
const (
	ModeReplace = "replace"
	ModeMerge   = "merge"
)

// ImportPreview is returned before the user commits. Lets them see counts
// and the export's timestamp/version so they know what they're restoring.
type ImportPreview struct {
	ExportedAt      int64          `json:"exportedAt"`
	EclipseVersion  string         `json:"eclipseVersion"`
	SchemaVersion   int            `json:"schemaVersion"`
	Encrypted       bool           `json:"encrypted"` // if true, a password is required on the commit call
	Counts          map[string]int `json:"counts"`
}

// ImportSummary is returned after the in-process staging step.
// Applying the swap happens on next boot — see apply.go.
type ImportSummary struct {
	Staged      bool           `json:"staged"`     // always true if returned without error
	Counts      map[string]int `json:"counts"`
	Mode        string         `json:"mode"`
	StagingDir  string         `json:"stagingDir"` // relative to dataDir
	WillRestart bool           `json:"willRestart"`
}

// Peek decrypts just enough to show the user a preview. If the archive is
// password-protected and `password` is empty, returns a preview with
// Encrypted=true and empty Counts — the UI should prompt for a password
// and call Peek again.
func Peek(rawEnvelope, password string) (*ImportPreview, error) {
	header, err := PeekEnvelope(rawEnvelope)
	if err != nil {
		return nil, err
	}
	if header.Mode == modePwd && password == "" {
		return &ImportPreview{
			ExportedAt:    header.TimestampMillis,
			SchemaVersion: header.SchemaVersion,
			Encrypted:     true,
		}, nil
	}

	payload, _, err := Decode(rawEnvelope, password)
	if err != nil {
		return nil, err
	}
	var bundle Bundle
	if err := json.Unmarshal(payload, &bundle); err != nil {
		return nil, fmt.Errorf("invalid bundle: %w", err)
	}
	return &ImportPreview{
		ExportedAt:     bundle.ExportedAt,
		EclipseVersion: bundle.EclipseVersion,
		SchemaVersion:  header.SchemaVersion,
		Encrypted:      header.Mode == modePwd,
		Counts:         bundle.Counts,
	}, nil
}

// PendingMarkerFile is the name of the marker file that signals to the next
// boot that there's staged data waiting to be applied.
const PendingMarkerFile = ".import_pending"

// PendingDirName is the dataDir-relative directory where decrypted files
// are staged before the atomic swap on next boot.
const PendingDirName = "_pending_import"

// pendingMarker is serialized into `.import_pending`.
type pendingMarker struct {
	StagedAt   int64  `json:"stagedAt"`
	StagingDir string `json:"stagingDir"` // relative to dataDir
	Mode       string `json:"mode"`       // ModeReplace or ModeMerge
}

// Stage decrypts the archive, validates every inner JSON parses as JSON
// (structural validation — catches truncation/corruption without coupling
// to per-storage struct types), writes the files to a staging dir, and
// writes the pending marker. The caller then calls RestartApp.
//
// Does NOT mutate the running dataDir at all — the swap happens at boot.
//
// Precondition: the caller MUST have already verified that no tasks are in
// a running/waiting state. This function doesn't inspect running state —
// it just operates on bytes.
func Stage(dataDir, rawEnvelope, password, mode string) (*ImportSummary, error) {
	if mode != ModeReplace && mode != ModeMerge {
		return nil, fmt.Errorf("invalid mode %q — must be %q or %q", mode, ModeReplace, ModeMerge)
	}

	payload, _, err := Decode(rawEnvelope, password)
	if err != nil {
		return nil, err
	}
	var bundle Bundle
	if err := json.Unmarshal(payload, &bundle); err != nil {
		return nil, fmt.Errorf("invalid bundle: %w", err)
	}

	// Validate every file parses as JSON before touching the disk.
	for relPath, content := range bundle.Files {
		if !strings.HasSuffix(relPath, ".json") {
			return nil, fmt.Errorf("bundle contains non-JSON entry %q", relPath)
		}
		// Guard against path traversal.
		if strings.Contains(relPath, "..") || filepath.IsAbs(relPath) {
			return nil, fmt.Errorf("bundle contains unsafe path %q", relPath)
		}
		var probe interface{}
		if err := json.Unmarshal([]byte(content), &probe); err != nil {
			return nil, fmt.Errorf("bundle file %q is not valid JSON: %w", relPath, err)
		}
	}

	// For bot_settings.json specifically: preserve destination's license fields.
	if raw, ok := bundle.Files["config/bot_settings.json"]; ok {
		merged, err := mergeDestinationLicense(dataDir, []byte(raw))
		if err != nil {
			return nil, fmt.Errorf("preserve license: %w", err)
		}
		bundle.Files["config/bot_settings.json"] = string(merged)
	}

	// Wipe any previous pending staging dir.
	stagingAbs := filepath.Join(dataDir, PendingDirName)
	if err := os.RemoveAll(stagingAbs); err != nil {
		return nil, fmt.Errorf("clear previous staging: %w", err)
	}

	// Write all files into staging.
	for relPath, content := range bundle.Files {
		destAbs := filepath.Join(stagingAbs, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(destAbs), 0755); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", filepath.Dir(destAbs), err)
		}
		if err := os.WriteFile(destAbs, []byte(content), 0600); err != nil {
			return nil, fmt.Errorf("write %s: %w", destAbs, err)
		}
	}

	// Write the marker. Its presence at next boot triggers the swap.
	marker := pendingMarker{
		StagedAt:   time.Now().UnixMilli(),
		StagingDir: PendingDirName,
		Mode:       mode,
	}
	markerBytes, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dataDir, PendingMarkerFile), markerBytes, 0600); err != nil {
		return nil, fmt.Errorf("write marker: %w", err)
	}

	return &ImportSummary{
		Staged:      true,
		Counts:      bundle.Counts,
		Mode:        mode,
		StagingDir:  PendingDirName,
		WillRestart: true,
	}, nil
}

// mergeDestinationLicense takes the bundle's bot_settings.json bytes and
// re-injects the license_key + last_license_status_code from whatever the
// destination machine currently has. Licenses are bound to hardware, so we
// never overwrite them.
func mergeDestinationLicense(dataDir string, bundleSettings []byte) ([]byte, error) {
	var incoming map[string]interface{}
	if err := json.Unmarshal(bundleSettings, &incoming); err != nil {
		return nil, err
	}

	destPath := filepath.Join(dataDir, "config", "bot_settings.json")
	destBytes, err := os.ReadFile(destPath)
	if err == nil {
		var dest map[string]interface{}
		if err := json.Unmarshal(destBytes, &dest); err == nil {
			for _, field := range scrubbedBotSettingsFields {
				if v, ok := dest[field]; ok {
					incoming[field] = v
				}
			}
		}
	}
	// If destination doesn't have settings yet, incoming stays license-less
	// (the export already scrubbed them) — that's the correct empty state.

	return json.MarshalIndent(incoming, "", "  ")
}
