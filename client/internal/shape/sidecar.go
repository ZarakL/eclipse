package shape

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultPort = 3100

// Sidecar manages the local shape-generation service process.
// The process listens on 127.0.0.1 only and is never visible to users.
type Sidecar struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	ready    bool
	port     int
	poolSize int
	baseURL  string
}

// New creates a Sidecar using the default port and given pool size.
// poolSize controls how many headless Chrome tabs the process maintains.
// Call Start() to launch the process.
func New(poolSize int) *Sidecar {
	if poolSize < 1 {
		poolSize = 5
	}
	p := defaultPort
	return &Sidecar{
		port:     p,
		poolSize: poolSize,
		baseURL:  fmt.Sprintf("http://127.0.0.1:%d", p),
	}
}

// Start locates and launches the sidecar executable, waiting until /health responds.
// Safe to call concurrently; subsequent calls are no-ops if already running.
//
// On every call (including first startup) any previous instance tracked by the
// PID file is killed so wails dev hot-reloads always get a fresh sidecar with the
// current shape_svc.js code rather than adopting a stale process.
func (s *Sidecar) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.ready {
		return nil
	}

	// Kill any lingering sidecar from a previous (crashed/hot-reloaded) session.
	// This runs before the health ping so we never adopt a stale process.
	s.killPreviousInstance()

	// After killing, give the port a moment to free up.
	if s.ping() == nil {
		// Something else is on the port (not our PID-tracked process).
		// Leave it alone and adopt rather than fight with it.
		s.ready = true
		fmt.Printf("[Shape] adopted running service on port %d\n", s.port)
		return nil
	}

	exePath, exeArgs, err := findExe()
	if err != nil {
		return fmt.Errorf("shape sidecar not found: %w", err)
	}

	chromePath := findChrome()
	if chromePath == "" {
		return fmt.Errorf("Google Chrome not found — install Chrome to enable local shape generation")
	}

	cmd := exec.Command(exePath, exeArgs...)
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("PORT=%d", s.port),
		fmt.Sprintf("POOL_SIZE=%d", s.poolSize),
		fmt.Sprintf("PUPPETEER_EXECUTABLE_PATH=%s", chromePath),
	)
	hideWindow(cmd)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch sidecar: %w", err)
	}
	s.cmd = cmd

	label := filepath.Base(exePath)
	if len(exeArgs) > 0 {
		label = "node " + filepath.Base(exeArgs[0]) // e.g. "node shape_svc.js"
	}
	fmt.Printf("[Shape] sidecar starting (%s, PID %d, port %d, chrome=%s)…\n",
		label, cmd.Process.Pid, s.port, filepath.Base(chromePath))

	// Persist PID so the next startup can kill this process even if shutdown
	// hooks don't fire (wails dev hot-reload, OS kill, etc.).
	s.writePIDFile(cmd.Process.Pid)

	deadline := time.Now().Add(75 * time.Second) // extra time for warmup
	for time.Now().Before(deadline) {
		if s.ping() == nil {
			s.ready = true
			fmt.Printf("[Shape] sidecar ready\n")
			return nil
		}
		time.Sleep(700 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	s.removePIDFile()
	return fmt.Errorf("sidecar did not become healthy within 75s")
}

// IsReady reports whether the sidecar is up and serving /headers.
func (s *Sidecar) IsReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready
}

// Stop kills the sidecar process.
func (s *Sidecar) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ready = false
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		s.cmd = nil
	}
	s.removePIDFile()
}

// GenerateHeaders calls the sidecar /headers endpoint and returns Shape headers
// and the browser fingerprint. shapeSeed, if provided, fixes the randomised
// fingerprint (GPU, screen, canvas colour) so multiple calls in one login
// session produce a consistent device fingerprint for device_info payloads.
func (s *Sidecar) GenerateHeaders(ctx context.Context, bootText, seedJsText, nonce, targetURL string, shapeSeed ...uint32) (map[string]string, map[string]interface{}, error) {
	payload := map[string]interface{}{
		"bootText":   bootText,
		"seedJsText": seedJsText,
		"nonce":      nonce,
		"targetUrl":  targetURL,
	}
	if len(shapeSeed) > 0 {
		payload["seed"] = shapeSeed[0]
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", s.baseURL+"/headers",
		strings.NewReader(string(body)))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := (&http.Client{Timeout: 35 * time.Second}).Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("sidecar /headers: %w", err)
	}
	defer resp.Body.Close()

	var out struct {
		Headers     map[string]string      `json:"headers"`
		Fingerprint map[string]interface{} `json:"fingerprint"`
		Elapsed     int                    `json:"elapsed"`
		Error       string                 `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, nil, fmt.Errorf("decode sidecar response: %w", err)
	}
	if out.Error != "" {
		return nil, nil, fmt.Errorf("sidecar: %s", out.Error)
	}
	if len(out.Headers) == 0 {
		return nil, nil, fmt.Errorf("sidecar returned empty headers")
	}
	fmt.Printf("[Shape] headers generated in %dms\n", out.Elapsed)
	return out.Headers, out.Fingerprint, nil
}

func (s *Sidecar) ping() error {
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Get(s.baseURL + "/health")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("health returned %d", resp.StatusCode)
	}
	return nil
}

// pidFilePath returns a stable path for the PID file next to the running binary.
func (s *Sidecar) pidFilePath() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "sidecar.pid")
	}
	return ""
}

func (s *Sidecar) writePIDFile(pid int) {
	p := s.pidFilePath()
	if p == "" {
		return
	}
	_ = os.WriteFile(p, []byte(strconv.Itoa(pid)), 0644)
}

func (s *Sidecar) removePIDFile() {
	if p := s.pidFilePath(); p != "" {
		_ = os.Remove(p)
	}
}

// killPreviousInstance kills any lingering sidecar process.
// It tries the PID file first (precise), then falls back to killing by
// process image name (handles the first run after an upgrade where no PID
// file exists yet).  Silently ignores all errors.
func (s *Sidecar) killPreviousInstance() {
	killedByPID := false

	// --- PID file path (precise kill) ---
	if p := s.pidFilePath(); p != "" {
		if data, err := os.ReadFile(p); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
				if proc, err := os.FindProcess(pid); err == nil {
					if killErr := proc.Kill(); killErr == nil {
						fmt.Printf("[Shape] killed previous sidecar (PID %d)\n", pid)
						killedByPID = true
					}
				}
			}
			_ = os.Remove(p)
		}
	}

	// --- Name-based fallback (bootstrap: no PID file from old code) ---
	if !killedByPID {
		for _, name := range []string{"eclipse_rt.exe", "shape_svc.exe"} {
			out, err := exec.Command("taskkill", "/F", "/IM", name).CombinedOutput()
			if err == nil {
				fmt.Printf("[Shape] killed stale %s via taskkill: %s\n", name, strings.TrimSpace(string(out)))
			}
		}
	}

	// Brief pause to let the port free up.
	time.Sleep(300 * time.Millisecond)
}

// findExe locates the sidecar to run.
//
// Priority:
//  1. Dev mode — if node is in PATH and internal/shape/shape_svc.js is
//     reachable from the working directory, use "node shape_svc.js" directly.
//     This means wails dev always picks up live JS changes without rebuilding
//     the exe.  The source file presence is the dev-mode signal.
//  2. Production — compiled eclipse_rt.exe / shape_svc.exe beside the binary,
//     in the working directory, or in %LOCALAPPDATA%\Eclipse\.
func findExe() (exePath string, exeArgs []string, err error) {
	// 1. Dev-mode: prefer node + live source when available.
	if nodePath, nodeErr := exec.LookPath("node"); nodeErr == nil {
		var searchDirs []string
		if cwd, e := os.Getwd(); e == nil {
			searchDirs = append(searchDirs, cwd)
		}
		if exe, e := os.Executable(); e == nil {
			searchDirs = append(searchDirs, filepath.Dir(exe))
		}
		for _, dir := range searchDirs {
			for _, rel := range []string{
				filepath.Join("internal", "shape", "shape_svc.js"),
				"shape_svc.js",
			} {
				if jsPath := filepath.Join(dir, rel); fileExists(jsPath) {
					fmt.Printf("[Shape] dev mode: using node %s\n", jsPath)
					return nodePath, []string{jsPath}, nil
				}
			}
		}
	}

	// 2. Production: compiled exe.
	var dirs []string
	if exe, e := os.Executable(); e == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	if cwd, e := os.Getwd(); e == nil {
		dirs = append(dirs, cwd)
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		dirs = append(dirs, filepath.Join(local, "Eclipse"))
	}
	for _, dir := range dirs {
		for _, name := range []string{"eclipse_rt.exe", "shape_svc.exe"} {
			if p := filepath.Join(dir, name); fileExists(p) {
				return p, nil, nil
			}
		}
	}

	return "", nil, fmt.Errorf("shape_svc.js (dev) and eclipse_rt.exe / shape_svc.exe (production) not found")
}

// findChrome returns the path to Chrome on Windows.
func findChrome() string {
	paths := []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		paths = append(paths, filepath.Join(local, "Google", "Chrome", "Application", "chrome.exe"))
	}
	if prog := os.Getenv("ProgramFiles"); prog != "" {
		paths = append(paths, filepath.Join(prog, "Google", "Chrome", "Application", "chrome.exe"))
	}
	for _, p := range paths {
		if fileExists(p) {
			return p
		}
	}
	return ""
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
