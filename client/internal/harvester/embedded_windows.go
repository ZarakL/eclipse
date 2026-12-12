//go:build windows
// +build windows

package harvester

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

// Embed the harvester binary at compile time
// NOTE: CI embeds ShapeHarvester.exe here. Legacy Shape 1/2 harvester —
// superseded by the Shape 3 Camoufox worker (see shape3_harvester/). Binary
// is CI-built and excluded from this sanitized snapshot.
var harvesterBinary []byte

var (
	extractedPath     string
	extractionMutex   sync.Mutex
	alreadyExtracted  bool
)

// ExtractHarvester extracts the embedded harvester to a hidden temp location
// Returns the path to the extracted executable
func ExtractHarvester() (string, error) {
	extractionMutex.Lock()
	defer extractionMutex.Unlock()

	// If already extracted, return cached path
	if alreadyExtracted && extractedPath != "" {
		// Verify file still exists
		if _, err := os.Stat(extractedPath); err == nil {
			return extractedPath, nil
		}
	}

	// Use Windows temp directory with hidden subfolder
	tempDir := filepath.Join(os.Getenv("TEMP"), ".eclipse_runtime")

	if err := os.MkdirAll(tempDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create temp dir: %w", err)
	}

	// Mark directory as hidden (Windows)
	if err := hideDirectory(tempDir); err != nil {
		// Non-fatal, continue even if hiding fails
		fmt.Printf("⚠️  Warning: Failed to hide temp directory: %v\n", err)
	}

	harvesterPath := filepath.Join(tempDir, "harvester.exe")

	// Write embedded binary to temp file
	if err := os.WriteFile(harvesterPath, harvesterBinary, 0755); err != nil {
		return "", fmt.Errorf("failed to extract harvester: %w", err)
	}

	// Cache the path
	extractedPath = harvesterPath
	alreadyExtracted = true

	fmt.Printf("✅ Harvester extracted to hidden location (%d KB)\n", len(harvesterBinary)/1024)
	return harvesterPath, nil
}

// hideDirectory marks a directory as hidden on Windows
func hideDirectory(path string) error {
	// Convert path to UTF16
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}

	// Load kernel32.dll and get SetFileAttributesW
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	setFileAttributesW := kernel32.NewProc("SetFileAttributesW")

	// FILE_ATTRIBUTE_HIDDEN = 0x2
	const FILE_ATTRIBUTE_HIDDEN = 0x2

	ret, _, err := setFileAttributesW.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		uintptr(FILE_ATTRIBUTE_HIDDEN),
	)

	if ret == 0 {
		return fmt.Errorf("SetFileAttributesW failed: %w", err)
	}

	return nil
}

// CleanupHarvester removes the extracted harvester on shutdown
func CleanupHarvester() {
	tempDir := filepath.Join(os.Getenv("TEMP"), ".eclipse_runtime")

	// Best effort cleanup - don't fail if it doesn't work
	if err := os.RemoveAll(tempDir); err != nil {
		fmt.Printf("⚠️  Warning: Failed to cleanup temp harvester: %v\n", err)
	} else {
		fmt.Println("🧹 Cleaned up temporary harvester files")
	}
}

// GetEmbeddedSize returns the size of the embedded harvester in bytes
func GetEmbeddedSize() int {
	return len(harvesterBinary)
}

// IsExtracted returns true if the harvester has been extracted
func IsExtracted() bool {
	extractionMutex.Lock()
	defer extractionMutex.Unlock()
	return alreadyExtracted
}
