package migrate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ExportSummary is returned to the UI after a successful export.
type ExportSummary struct {
	Path        string         `json:"path"`
	ByteSize    int64          `json:"byteSize"`
	Counts      map[string]int `json:"counts"`
	ExportedAt  int64          `json:"exportedAt"`
	Encrypted   bool           `json:"encrypted"` // true if password-protected
}

// Export collects all portable data under dataDir and writes an envelope
// to targetPath. If password is empty, auto mode is used.
func Export(dataDir, targetPath, eclipseVersion, password string) (*ExportSummary, error) {
	bundle := Bundle{
		ExportedAt:     time.Now().UnixMilli(),
		EclipseVersion: eclipseVersion,
		Counts:         map[string]int{},
		Files:          map[string]string{},
	}

	// Walk each included directory, pulling *.json files.
	for _, relDir := range includedDirs {
		absDir := filepath.Join(dataDir, relDir)
		entries, err := os.ReadDir(absDir)
		if err != nil {
			if os.IsNotExist(err) {
				continue // legacy or not-yet-populated dir; skip silently
			}
			return nil, fmt.Errorf("read %s: %w", absDir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			absFile := filepath.Join(absDir, entry.Name())
			data, err := os.ReadFile(absFile)
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", absFile, err)
			}
			relPath := filepath.ToSlash(filepath.Join(relDir, entry.Name()))
			bundle.Files[relPath] = string(data)
			if category, ok := countCategories[relDir+"/"]; ok {
				bundle.Counts[category]++
			}
		}
	}

	// Explicit single-file includes (cookie_pool.json, settings, webhook, imap).
	for _, relFile := range includedFiles {
		absFile := filepath.Join(dataDir, relFile)
		data, err := os.ReadFile(absFile)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read %s: %w", absFile, err)
		}
		// Scrub license fields from bot_settings.json — destination keeps its own.
		if relFile == "config/bot_settings.json" {
			data, err = scrubBotSettings(data)
			if err != nil {
				return nil, fmt.Errorf("scrub bot settings: %w", err)
			}
		}
		bundle.Files[filepath.ToSlash(relFile)] = string(data)
	}

	// Marshal bundle → encrypt → envelope.
	payload, err := json.Marshal(bundle)
	if err != nil {
		return nil, fmt.Errorf("marshal bundle: %w", err)
	}
	enc, err := Encode(payload, password)
	if err != nil {
		return nil, err
	}

	// Write atomically: tmp file → rename.
	tmpPath := targetPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(enc), 0600); err != nil {
		return nil, fmt.Errorf("write tmp: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		os.Remove(tmpPath)
		return nil, fmt.Errorf("rename: %w", err)
	}

	info, err := os.Stat(targetPath)
	if err != nil {
		return nil, fmt.Errorf("stat result: %w", err)
	}

	return &ExportSummary{
		Path:       targetPath,
		ByteSize:   info.Size(),
		Counts:     bundle.Counts,
		ExportedAt: bundle.ExportedAt,
		Encrypted:  password != "",
	}, nil
}

func scrubBotSettings(data []byte) ([]byte, error) {
	var obj map[string]interface{}
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, err
	}
	for _, field := range scrubbedBotSettingsFields {
		delete(obj, field)
	}
	return json.MarshalIndent(obj, "", "  ")
}
