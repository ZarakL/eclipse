//go:build !windows
// +build !windows

package harvester

import (
	"fmt"
	"sync"
)

var (
	extractedPath    string
	extractionMutex  sync.Mutex
	alreadyExtracted bool
)

// ExtractHarvester is not supported on non-Windows platforms.
func ExtractHarvester() (string, error) {
	return "", fmt.Errorf("harvester extraction only supported on Windows")
}

// CleanupHarvester is a no-op on non-Windows platforms.
func CleanupHarvester() {}

// GetEmbeddedSize returns 0 on non-Windows platforms (no embedded binary).
func GetEmbeddedSize() int {
	return 0
}

// IsExtracted always returns false on non-Windows platforms.
func IsExtracted() bool {
	return false
}
