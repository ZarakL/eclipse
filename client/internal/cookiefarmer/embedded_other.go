//go:build !windows
// +build !windows

package cookiefarmer

import (
	"fmt"
	"sync"
)

var (
	extractedFarmerGo     string
	extractedCaptureLogin string
	extractedRefreshToken string
	alreadyExtracted      bool
	extractionMutex       sync.Mutex
)

// ExtractAll is not supported on non-Windows platforms.
func ExtractAll() error {
	return fmt.Errorf("cookie-farmer extraction only supported on Windows")
}

// GetCookieFarmerGoPath is not supported on non-Windows platforms.
func GetCookieFarmerGoPath() (string, error) {
	return "", fmt.Errorf("cookie-farmer only supported on Windows")
}

// GetCaptureLoginPath is not supported on non-Windows platforms.
func GetCaptureLoginPath() (string, error) {
	return "", fmt.Errorf("cookie-farmer only supported on Windows")
}

// GetRefreshTokenPath is not supported on non-Windows platforms.
func GetRefreshTokenPath() (string, error) {
	return "", fmt.Errorf("cookie-farmer only supported on Windows")
}

// CleanupAll is a no-op on non-Windows platforms.
func CleanupAll() {}
