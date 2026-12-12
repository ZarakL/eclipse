package updater

import (
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/hashicorp/go-version"
)

type VersionInfo struct {
	LatestVersion      string `json:"latest_version"`
	DownloadURLWindows string `json:"download_url_windows"`
	DownloadURLMacOS   string `json:"download_url_macos"`
	SHA512Windows      string `json:"sha512_windows,omitempty"`
	SHA512MacOS        string `json:"sha512_macos,omitempty"`
	Required           bool   `json:"required"`
	Changelog          string `json:"changelog"`
}

// UpdateInfo is written alongside the downloaded installer for verification
type UpdateInfo struct {
	FileName             string `json:"fileName"`
	SHA512               string `json:"sha512"`
	Version              string `json:"version"`
	IsAdminRightsRequired bool  `json:"isAdminRightsRequired"`
}

type Updater struct {
	serverURL      string
	currentVersion string
	httpClient     *http.Client
}

func NewUpdater(serverURL, currentVersion string) *Updater {
	return &Updater{
		serverURL:      serverURL,
		currentVersion: currentVersion,
		httpClient: &http.Client{
			Timeout: 5 * time.Minute, // Longer timeout for large downloads
		},
	}
}

// CheckForUpdates checks if a new version is available
func (u *Updater) CheckForUpdates() (*VersionInfo, bool, error) {
	url := u.serverURL + "/api/version"

	checkClient := &http.Client{Timeout: 30 * time.Second}
	resp, err := checkClient.Get(url)
	if err != nil {
		return nil, false, fmt.Errorf("failed to check version: %w", err)
	}
	defer resp.Body.Close()

	var info VersionInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, false, fmt.Errorf("failed to parse version info: %w", err)
	}

	// Compare versions
	current, err := version.NewVersion(u.currentVersion)
	if err != nil {
		return nil, false, fmt.Errorf("invalid current version: %w", err)
	}

	latest, err := version.NewVersion(info.LatestVersion)
	if err != nil {
		return nil, false, fmt.Errorf("invalid latest version: %w", err)
	}

	updateAvailable := latest.GreaterThan(current)

	return &info, updateAvailable, nil
}

// getPendingDir returns the staging directory for update downloads
func getPendingDir() string {
	if runtime.GOOS == "windows" {
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData != "" {
			return filepath.Join(localAppData, "Eclipse", "pending")
		}
	}
	return filepath.Join(os.TempDir(), "eclipse-updates")
}

// DownloadUpdate downloads the update installer to the staging directory
func (u *Updater) DownloadUpdate(info *VersionInfo) (string, error) {
	// Determine download URL and expected hash based on platform
	var downloadURL, expectedHash string
	if runtime.GOOS == "windows" {
		downloadURL = info.DownloadURLWindows
		expectedHash = info.SHA512Windows
	} else if runtime.GOOS == "darwin" {
		downloadURL = info.DownloadURLMacOS
		expectedHash = info.SHA512MacOS
	} else {
		return "", fmt.Errorf("unsupported platform: %s", runtime.GOOS)
	}

	if downloadURL == "" {
		return "", fmt.Errorf("no download URL for platform %s", runtime.GOOS)
	}

	// Create staging directory
	pendingDir := getPendingDir()
	if err := os.MkdirAll(pendingDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create staging directory: %w", err)
	}

	// Determine filename
	var filename string
	if runtime.GOOS == "windows" {
		filename = fmt.Sprintf("Eclipse-Setup-%s.exe", info.LatestVersion)
	} else {
		filename = fmt.Sprintf("Eclipse-%s.dmg", info.LatestVersion)
	}
	installerPath := filepath.Join(pendingDir, filename)

	// Download installer
	resp, err := u.httpClient.Get(downloadURL)
	if err != nil {
		return "", fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download returned status %d", resp.StatusCode)
	}

	out, err := os.Create(installerPath)
	if err != nil {
		return "", fmt.Errorf("failed to create installer file: %w", err)
	}

	_, err = io.Copy(out, resp.Body)
	out.Close()
	if err != nil {
		os.Remove(installerPath)
		return "", fmt.Errorf("failed to save installer: %w", err)
	}

	// Compute SHA512 of downloaded file
	computedHash, err := computeSHA512(installerPath)
	if err != nil {
		os.Remove(installerPath)
		return "", fmt.Errorf("failed to compute hash: %w", err)
	}

	// Verify hash if server provided one
	if expectedHash != "" && computedHash != expectedHash {
		os.Remove(installerPath)
		return "", fmt.Errorf("SHA512 mismatch: expected %s, got %s", expectedHash, computedHash)
	}

	// Write update-info.json alongside the installer
	updateInfo := UpdateInfo{
		FileName:             filename,
		SHA512:               computedHash,
		Version:              info.LatestVersion,
		IsAdminRightsRequired: false,
	}
	infoJSON, _ := json.MarshalIndent(updateInfo, "", "  ")
	os.WriteFile(filepath.Join(pendingDir, "update-info.json"), infoJSON, 0644)

	return installerPath, nil
}

// ApplyUpdate applies the downloaded update
func (u *Updater) ApplyUpdate(updateFile string) error {
	if runtime.GOOS == "windows" {
		return u.applyUpdateWindows(updateFile)
	} else if runtime.GOOS == "darwin" {
		return u.applyUpdateMacOS(updateFile)
	}
	return fmt.Errorf("unsupported platform")
}

// applyUpdateWindows runs the NSIS installer silently and exits
func (u *Updater) applyUpdateWindows(installerPath string) error {
	// Kill shape3_worker.exe process trees before exiting so the NSIS installer
	// can overwrite shape3_worker.exe (Windows file-locks running executables).
	// Eclipse.exe child processes are NOT automatically killed on parent exit.
	exec.Command("taskkill", "/f", "/t", "/im", "shape3_worker.exe").Run()

	// Determine install directory
	installDir := ""
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData != "" {
		installDir = filepath.Join(localAppData, "Programs", "Eclipse")
	}

	// Build command args: /S for silent install
	args := []string{"/S"}
	if installDir != "" {
		// /D must be the last parameter and must not contain quotes in NSIS
		args = append(args, fmt.Sprintf("/D=%s", installDir))
	}

	// Launch NSIS installer silently (it replaces Eclipse.exe and auto-launches)
	cmd := exec.Command(installerPath, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start installer: %w", err)
	}

	// Exit current process — the installer will overwrite Eclipse.exe and relaunch
	os.Exit(0)
	return nil
}

// applyUpdateMacOS extracts DMG/zip and replaces the .app bundle
func (u *Updater) applyUpdateMacOS(updateFile string) error {
	appPath := "/Applications/Eclipse.app"

	// Create shell script to replace app after this process exits
	scriptPath := filepath.Join(os.TempDir(), "eclipse-updater.sh")
	script := fmt.Sprintf(`#!/bin/bash
sleep 2
rm -rf "%s"
# Handle both DMG and ZIP formats
if [[ "%s" == *.dmg ]]; then
    MOUNT_POINT=$(hdiutil attach "%s" -nobrowse -noautoopen | tail -1 | awk '{print $NF}')
    cp -R "$MOUNT_POINT/Eclipse.app" /Applications/
    hdiutil detach "$MOUNT_POINT" -quiet
else
    unzip -q -o "%s" -d /Applications/
fi
open "%s"
rm "%s"
rm "$0"
`, appPath, updateFile, updateFile, updateFile, appPath, updateFile)

	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		return err
	}

	cmd := exec.Command("sh", scriptPath)
	cmd.Start()

	os.Exit(0)
	return nil
}

// computeSHA512 computes the SHA512 hash of a file
func computeSHA512(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha512.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}
