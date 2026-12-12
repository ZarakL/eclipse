//go:build windows
// +build windows

package cookiefarmer

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// Embed all three binaries
// NOTE: CI embeds main.exe (legacy cookie-farmer). Built in CI, excluded from this snapshot.
var farmerGoBinary []byte

// NOTE: CI embeds capture-login.exe. Built in CI, excluded from this snapshot.
var captureLoginBinary []byte

// NOTE: CI embeds refresh-token.exe. Built in CI, excluded from this snapshot.
var refreshTokenBinary []byte

var (
	extractedFarmerGo     string
	extractedCaptureLogin string
	extractedRefreshToken string
	alreadyExtracted      bool
	extractionMutex       sync.Mutex
)

// ExtractAll extracts all embedded cookie-farmer binaries to a hidden temp location
func ExtractAll() error {
	extractionMutex.Lock()
	defer extractionMutex.Unlock()

	if alreadyExtracted {
		// Check if all files still exist
		if _, err := os.Stat(extractedFarmerGo); err == nil {
			if _, err := os.Stat(extractedCaptureLogin); err == nil {
				if _, err := os.Stat(extractedRefreshToken); err == nil {
					return nil // All already extracted
				}
			}
		}
	}

	// Create hidden temp directory
	tempDir := filepath.Join(os.Getenv("TEMP"), ".eclipse_runtime")
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		return fmt.Errorf("failed to create temp dir: %w", err)
	}

	// Set hidden attribute on Windows
	if err := hideDirectory(tempDir); err != nil {
		fmt.Printf("⚠️  Warning: Failed to hide temp directory: %v\n", err)
	}

	// Extract cookie-farmer-go
	extractedFarmerGo = filepath.Join(tempDir, "cookie-farmer.exe")
	if err := os.WriteFile(extractedFarmerGo, farmerGoBinary, 0755); err != nil {
		return fmt.Errorf("failed to extract cookie-farmer: %w", err)
	}

	// Extract capture-login
	extractedCaptureLogin = filepath.Join(tempDir, "capture-login.exe")
	if err := os.WriteFile(extractedCaptureLogin, captureLoginBinary, 0755); err != nil {
		return fmt.Errorf("failed to extract capture-login: %w", err)
	}

	// Extract refresh-token
	extractedRefreshToken = filepath.Join(tempDir, "refresh-token.exe")
	if err := os.WriteFile(extractedRefreshToken, refreshTokenBinary, 0755); err != nil {
		return fmt.Errorf("failed to extract refresh-token: %w", err)
	}

	alreadyExtracted = true

	totalSize := (len(farmerGoBinary) + len(captureLoginBinary) + len(refreshTokenBinary)) / 1024
	fmt.Printf("✅ Cookie-farmer binaries extracted to hidden location (%d KB total)\n", totalSize)
	return nil
}

// GetCookieFarmerGoPath returns the path to extracted cookie-farmer-go
func GetCookieFarmerGoPath() (string, error) {
	if err := ExtractAll(); err != nil {
		return "", err
	}
	return extractedFarmerGo, nil
}

// GetCaptureLoginPath returns the path to extracted capture-login executable
func GetCaptureLoginPath() (string, error) {
	if err := ExtractAll(); err != nil {
		return "", err
	}
	return extractedCaptureLogin, nil
}

// GetRefreshTokenPath returns the path to extracted refresh-token executable
func GetRefreshTokenPath() (string, error) {
	if err := ExtractAll(); err != nil {
		return "", err
	}
	return extractedRefreshToken, nil
}

// hideDirectory sets the Windows hidden attribute
func hideDirectory(path string) error {
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return syscall.SetFileAttributes(pathPtr, syscall.FILE_ATTRIBUTE_HIDDEN)
}

// CleanupAll removes all extracted binaries
func CleanupAll() {
	if extractedFarmerGo != "" {
		os.Remove(extractedFarmerGo)
	}
	if extractedCaptureLogin != "" {
		os.Remove(extractedCaptureLogin)
	}
	if extractedRefreshToken != "" {
		os.Remove(extractedRefreshToken)
	}
	fmt.Println("🧹 Cleaned up all temporary cookie-farmer binaries")
}
