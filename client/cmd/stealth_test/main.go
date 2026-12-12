package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"eclipse-gui/controller"
)

func main() {
	browserPath := flag.String("browser", "", "Path to browser executable (empty = auto-detect Aloha/Chrome)")
	proxyAddr := flag.String("proxy", "", "Proxy address as host:port or host:port:user:pass")
	useReal := flag.Bool("real-fp", false, "Use real captured fingerprints from data/fingerprints/")
	minimal := flag.Bool("minimal", false, "Skip custom fingerprint overrides, use only browser-level stealth")
	browserscan := flag.Bool("browserscan", false, "Navigate to browserscan.net after local tests and scrape fingerprint score")
	flag.Parse()

	// Determine exe directory for fingerprint data path
	exe, _ := os.Executable()
	exeDir := filepath.Dir(exe)

	// Auto-detect browser path (same priority as OTP login flow)
	resolvedBrowser := *browserPath
	if resolvedBrowser == "" {
		resolvedBrowser = detectBrowserPath()
	}

	fmt.Println("=== Eclipse Stealth Test Browser ===")
	fmt.Printf("Browser: %s\n", orDefault(resolvedBrowser, "(rod default)"))
	fmt.Printf("Proxy:   %s\n", orDefault(*proxyAddr, "(none)"))
	fmt.Printf("Real FP: %v\n", *useReal)
	fmt.Printf("Minimal: %v\n", *minimal)
	fmt.Printf("Exe dir: %s\n", exeDir)
	fmt.Println()

	failCount, err := controller.RunStealthTestSuite(resolvedBrowser, *proxyAddr, *useReal, *minimal, exeDir, *browserscan)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if failCount > 0 {
		os.Exit(failCount)
	}
}

// detectBrowserPath mirrors the OTP flow's getOTPBrowserPath() logic:
// Aloha first, then system Chrome, then empty (Rod auto-download).
func detectBrowserPath() string {
	candidates := []string{
		`C:\Users\zarak\AppData\Local\Aloha Mobile\Aloha\Application\aloha.exe`,
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
