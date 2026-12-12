package monitor

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// StockAlert represents a stock availability alert (exported)
type StockAlert struct {
	SKU       string
	TCIN      string
	Title     string
	Available bool
	Timestamp time.Time
	Source    string
}

// AlertPublisher is a callback function for publishing alerts
type AlertPublisher func(alert StockAlert)

// LocalMonitorConfig contains configuration for the Chrome-based local monitor
type LocalMonitorConfig struct {
	TaskID              string
	SKUs                []string // TCINs to monitor
	ProxyGroupID        string
	Proxies             []string // host:port:user:pass format
	MonitorDelay        int      // milliseconds between sweeps (default 2000)
	ChromePath          string   // path to chrome.exe; blank = Playwright auto-detects
	ChromeMonitorExePath string  // path to chrome_monitor.exe; set by caller from embedded binary

	// If set, Python will try this proxy first before scanning the list.
	// Cleared by the caller when the proxy list changes.
	ResumeProxy string

	// Callbacks
	AlertPublisher AlertPublisher
	LogLine        func(string) // receives every stdout line from chrome_monitor.py
}

// LocalMonitor manages the chrome_monitor.py subprocess
type LocalMonitor struct {
	config *LocalMonitorConfig
	wg     sync.WaitGroup
}

// NewLocalMonitor validates config and returns a ready-to-start monitor
func NewLocalMonitor(config *LocalMonitorConfig) (*LocalMonitor, error) {
	if len(config.SKUs) == 0 {
		return nil, fmt.Errorf("no SKUs configured")
	}
	if len(config.Proxies) == 0 {
		return nil, fmt.Errorf("no proxies provided")
	}
	if config.MonitorDelay <= 0 {
		config.MonitorDelay = 2000
	}
	return &LocalMonitor{config: config}, nil
}

// Start spawns chrome_monitor.py and begins processing its output.
// Returns immediately; the subprocess runs in the background until ctx is cancelled.
func (m *LocalMonitor) Start(ctx context.Context) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.runLoop(ctx)
	}()
}

// Stop waits for the subprocess to exit (ctx cancellation kills it).
func (m *LocalMonitor) Stop() {
	m.wg.Wait()
}

// runLoop manages the subprocess lifecycle, restarting on unexpected exits.
func (m *LocalMonitor) runLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		err := m.runOnce(ctx)
		if ctx.Err() != nil {
			return // context cancelled — normal shutdown
		}

		msg := "[ERROR] Chrome monitor exited unexpectedly"
		if err != nil {
			msg = fmt.Sprintf("[ERROR] Chrome monitor exited: %v", err)
		}
		m.logLine(msg)
		m.logLine("[INFO] Restarting in 5s...")

		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// runOnce spawns the subprocess, reads its stdout until it exits or ctx is cancelled.
func (m *LocalMonitor) runOnce(ctx context.Context) error {
	exe, args, err := findChromeMonitor(m.config.ChromeMonitorExePath)
	if err != nil {
		m.logLine(fmt.Sprintf("[ERROR] Cannot locate chrome_monitor: %v", err))
		return err
	}

	// Write proxy list to a temp file to avoid command-line length limits
	proxyFile, err := os.CreateTemp("", "eclipse_monitor_proxies_*.txt")
	if err != nil {
		return fmt.Errorf("proxy temp file: %w", err)
	}
	_, _ = io.WriteString(proxyFile, strings.Join(m.config.Proxies, "\n"))
	proxyFile.Close()
	defer os.Remove(proxyFile.Name())

	delay := m.config.MonitorDelay

	allArgs := append(args,
		"--tcins", strings.Join(m.config.SKUs, ","),
		"--proxy-file", proxyFile.Name(),
		"--delay-ms", fmt.Sprintf("%d", delay),
		"--chrome-path", m.config.ChromePath,
	)
	if m.config.ResumeProxy != "" {
		allArgs = append(allArgs, "--resume-proxy", m.config.ResumeProxy)
	}

	// Use exec.Command (not exec.CommandContext) so we control shutdown ourselves.
	// On Windows, PyInstaller --onefile spawns the Python script as a child of the
	// bootloader exe. exec.CommandContext only kills the bootloader; the Python child
	// keeps running and holds the stdout pipe open, blocking scanner.Scan forever.
	// We kill the full tree with taskkill /f /t instead.
	cmd := exec.Command(exe, allArgs...)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("stdout pipe: %w", err)
	}
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start: %w", err)
	}

	// Watch for context cancellation and kill the full process tree.
	// processExited prevents a goroutine leak when the process ends naturally.
	processExited := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			if cmd.Process != nil {
				if runtime.GOOS == "windows" {
					exec.Command("taskkill", "/f", "/t", "/pid",
						fmt.Sprintf("%d", cmd.Process.Pid)).Run()
				} else {
					cmd.Process.Kill()
				}
			}
		case <-processExited:
		}
	}()

	// Read stdout line-by-line
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := scanner.Text()
		m.logLine(line)
		m.handleLine(line)
	}
	close(processExited)

	return cmd.Wait()
}

// handleLine parses [INSTOCK] lines and fires the alert publisher.
func (m *LocalMonitor) handleLine(line string) {
	if !strings.HasPrefix(line, "[INSTOCK] ") {
		return
	}
	rest  := strings.TrimPrefix(line, "[INSTOCK] ")
	parts := strings.SplitN(rest, "|", 2)
	tcin  := strings.TrimSpace(parts[0])
	title := ""
	if len(parts) >= 2 {
		title = strings.TrimSpace(parts[1])
	}
	if tcin == "" || m.config.AlertPublisher == nil {
		return
	}
	m.config.AlertPublisher(StockAlert{
		SKU:       tcin,
		TCIN:      tcin,
		Title:     title,
		Available: true,
		Timestamp: time.Now(),
		Source:    "local",
	})
}

func (m *LocalMonitor) logLine(line string) {
	if m.config.LogLine != nil {
		m.config.LogLine(line)
	}
}

// findChromeMonitor locates the chrome_monitor executable.
//
// Priority order:
//  1. embeddedPath — extracted embedded binary supplied by the caller (production builds).
//  2. chrome_monitor.exe placed next to eclipse.exe — legacy / manual deployment.
//  3. chrome_monitor.py in the source tree — wails dev mode.
func findChromeMonitor(embeddedPath string) (exe string, args []string, err error) {
	// 1. Embedded binary path provided by caller (eclipse-gui/internal/embedded)
	if embeddedPath != "" {
		if _, e := os.Stat(embeddedPath); e == nil {
			return embeddedPath, nil, nil
		}
	}

	// 2. Compiled exe next to our own binary (manual deployment / legacy)
	if exeDir, e := executableDir(); e == nil {
		candidate := filepath.Join(exeDir, "chrome_monitor.exe")
		if _, e2 := os.Stat(candidate); e2 == nil {
			return candidate, nil, nil
		}
	}

	// 2. Dev mode: find chrome_monitor.py relative to the working directory
	//    (wails dev runs from eclipse-gui/eclipse-gui/)
	scriptCandidates := []string{
		filepath.Join("shared", "pkg", "monitor", "chrome_monitor.py"),
		filepath.Join("..", "shared", "pkg", "monitor", "chrome_monitor.py"),
		filepath.Join("..", "..", "shared", "pkg", "monitor", "chrome_monitor.py"),
	}

	pythonCandidates := []string{"python", "python3"}
	if runtime.GOOS == "windows" {
		pythonCandidates = []string{"python", "python3", "py"}
	}

	for _, scriptPath := range scriptCandidates {
		if _, e := os.Stat(scriptPath); e != nil {
			continue
		}
		absScript, _ := filepath.Abs(scriptPath)
		for _, py := range pythonCandidates {
			if _, e := exec.LookPath(py); e == nil {
				return py, []string{absScript}, nil
			}
		}
		// python not in PATH but script exists — return script path; caller will get a
		// meaningful error ("python: executable not found") rather than a generic one
		return "python", []string{absScript}, nil
	}

	return "", nil, fmt.Errorf(
		"chrome_monitor not found — place chrome_monitor.exe next to eclipse.exe " +
			"or ensure shared/pkg/monitor/chrome_monitor.py exists in the source tree",
	)
}

func executableDir() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(self), nil
}

// ── Legacy constants kept for backward compatibility with any callers ─────────

const (
	DefaultStoreID   = "911"
	DefaultLatitude  = "38.9072"
	DefaultLongitude = "-77.0369"
	DefaultState     = "VA"
	DefaultZip       = "22031"
)
