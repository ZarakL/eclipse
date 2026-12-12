package embedded

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Shape3WorkerPath extracts shape3_worker.exe from the embedded bytes to
// %LOCALAPPDATA%\Eclipse\ and returns the path.
//
// Returns ("", nil) when Shape3WorkerExe is empty (dev / wails-dev builds),
// so the caller can fall back to the Python dev path.
//
// Re-extracts automatically when the embedded binary changes (detected via
// SHA-256 prefix hash stored alongside the extracted file).  Kills any running
// shape3_worker.exe process tree before overwriting so the file is not locked.
func Shape3WorkerPath() (string, error) {
	if len(Shape3WorkerExe) == 0 {
		return "", nil
	}

	cacheDir, err := cacheDirectory()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return "", fmt.Errorf("create shape3 cache dir: %w", err)
	}

	exePath := filepath.Join(cacheDir, "shape3_worker.exe")
	hashPath := filepath.Join(cacheDir, "shape3_worker.hash")

	embeddedHash := quickHash(Shape3WorkerExe)

	// Reuse existing extraction if hash matches and file exists.
	if stored, err := os.ReadFile(hashPath); err == nil && string(stored) == embeddedHash {
		if _, err2 := os.Stat(exePath); err2 == nil {
			return exePath, nil
		}
	}

	// Kill any running worker so the file is not locked on Windows.
	if runtime.GOOS == "windows" {
		exec.Command("taskkill", "/f", "/t", "/im", "shape3_worker.exe").Run()
	}

	if err := os.WriteFile(exePath, Shape3WorkerExe, 0755); err != nil {
		return "", fmt.Errorf("extract shape3_worker.exe: %w", err)
	}
	os.WriteFile(hashPath, []byte(embeddedHash), 0644)

	return exePath, nil
}

// LoginWorkerPath extracts login_harvest_worker.exe from the embedded bytes to
// %LOCALAPPDATA%\Eclipse\ and returns the path.
//
// Returns ("", nil) when LoginWorkerExe is empty (dev builds), so the caller
// can fall back to the Python dev path.
func LoginWorkerPath() (string, error) {
	if len(LoginWorkerExe) == 0 {
		return "", nil
	}

	cacheDir, err := cacheDirectory()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return "", fmt.Errorf("create login worker cache dir: %w", err)
	}

	exePath := filepath.Join(cacheDir, "login_harvest_worker.exe")
	hashPath := filepath.Join(cacheDir, "login_harvest_worker.hash")

	embeddedHash := quickHash(LoginWorkerExe)

	if stored, err := os.ReadFile(hashPath); err == nil && string(stored) == embeddedHash {
		if _, err2 := os.Stat(exePath); err2 == nil {
			return exePath, nil
		}
	}

	if runtime.GOOS == "windows" {
		exec.Command("taskkill", "/f", "/t", "/im", "login_harvest_worker.exe").Run()
	}

	if err := os.WriteFile(exePath, LoginWorkerExe, 0755); err != nil {
		return "", fmt.Errorf("extract login_harvest_worker.exe: %w", err)
	}
	os.WriteFile(hashPath, []byte(embeddedHash), 0644)

	return exePath, nil
}

// ChromeMonitorPath extracts chrome_monitor.exe from the embedded bytes to
// %LOCALAPPDATA%\Eclipse\ and returns the path.
//
// Returns ("", nil) when ChromeMonitorExe is empty (dev builds), so the caller
// can fall back to the Python dev path.
func ChromeMonitorPath() (string, error) {
	if len(ChromeMonitorExe) == 0 {
		return "", nil
	}

	cacheDir, err := cacheDirectory()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return "", fmt.Errorf("create chrome monitor cache dir: %w", err)
	}

	exePath := filepath.Join(cacheDir, "chrome_monitor.exe")
	hashPath := filepath.Join(cacheDir, "chrome_monitor.hash")

	embeddedHash := quickHash(ChromeMonitorExe)

	if stored, err := os.ReadFile(hashPath); err == nil && string(stored) == embeddedHash {
		if _, err2 := os.Stat(exePath); err2 == nil {
			return exePath, nil
		}
	}

	if runtime.GOOS == "windows" {
		exec.Command("taskkill", "/f", "/t", "/im", "chrome_monitor.exe").Run()
	}

	if err := os.WriteFile(exePath, ChromeMonitorExe, 0755); err != nil {
		return "", fmt.Errorf("extract chrome_monitor.exe: %w", err)
	}
	os.WriteFile(hashPath, []byte(embeddedHash), 0644)

	return exePath, nil
}

func cacheDirectory() (string, error) {
	if runtime.GOOS == "windows" {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			return "", fmt.Errorf("LOCALAPPDATA not set")
		}
		return filepath.Join(local, "Eclipse"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".eclipse"), nil
}

// quickHash returns a short hex string of the SHA-256 of the first 128 KB of data.
// Sufficient to detect version changes without hashing the full ~100 MB binary.
func quickHash(data []byte) string {
	cap := 128 * 1024
	if len(data) < cap {
		cap = len(data)
	}
	h := sha256.Sum256(data[:cap])
	return hex.EncodeToString(h[:])
}
