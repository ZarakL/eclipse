package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	goversion "github.com/hashicorp/go-version"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"eclipse-gui/controller"
	"eclipse-gui/internal/console"
	cookiefarmer "eclipse-gui/internal/cookiefarmer"
	"eclipse-gui/internal/harvester"
	imapClient "eclipse-gui/internal/imap"
	"eclipse-gui/internal/login"
	"eclipse-gui/internal/shape"
	"eclipse-gui/internal/migrate"
	"eclipse-gui/internal/server"
	"eclipse-gui/internal/storage"
	"eclipse-gui/internal/updater"
	"eclipse/pkg/cleanup"
)

// AppPaths holds the separated paths for exe and user data
type AppPaths struct {
	ExeDir  string // Where Eclipse.exe lives (or project root in dev mode)
	DataDir string // Where user data lives (config/, data/, logs/)
}

// App struct
type App struct {
	ctx                context.Context
	manager            *controller.GUIManager
	serverClient       *server.ServerClient
	projectRoot        string // Deprecated: use dataDir instead
	dataDir            string // Where user data lives (config/, data/, logs/)
	exeDir             string // Where the executable lives
	appVersion         string // Build-time version (set via -ldflags)
	proxyGroupMgr      *storage.ProxyGroupStorage
	harvesterConfigMgr *storage.HarvesterConfigStorage
	shapeCache         *storage.ShapeCache
	alertManager       *storage.AlertManager
	isShuttingDown     bool
	licenseInvalid     bool                 // Set when license validation fails in startup
	shutdownChan       chan struct{}        // Signal to stop background goroutines
	pendingUpdate      *updater.VersionInfo // Cached from broadcast or poll
	pendingUpdateMu    sync.Mutex
	imapStorage        *storage.IMAPConfigStorage
	imapSearcher       *imapClient.IMAPSearcher
	massOTPCancel      context.CancelFunc
	massOTPCancels     map[string]context.CancelFunc // per-account cancel functions
	massOTPRunning     bool
	massOTPMu          sync.Mutex
	shapeSidecar       *shape.Sidecar // local shape generation service (started at launch)
	loginActiveMu      sync.Mutex
	loginActive        map[string]string             // accountID → kind ("request-otp"|"request-password")
	loginCancels       map[string]context.CancelFunc // accountID → cancel func for running login
	accountLogs        map[string]*accountLogBuffer
	accountLogsMu      sync.Mutex
}

const accountLogMaxEntries = 500

// logEntry is a single line in an account's log history.
type logEntry struct {
	Timestamp time.Time `json:"ts"`
	Level     string    `json:"level"` // "info" | "warn" | "error" | "success"
	Message   string    `json:"msg"`
}

// accountLogBuffer is a bounded ring of log entries for one account.
type accountLogBuffer struct {
	mu      sync.Mutex
	entries []logEntry
}

// NewApp creates a new App application struct
func NewApp() *App {
	return &App{
		accountLogs:  make(map[string]*accountLogBuffer),
		loginActive:  make(map[string]string),
		loginCancels: make(map[string]context.CancelFunc),
	}
}

// startup is called when the app starts
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.shutdownChan = make(chan struct{})

	// Determine app paths (separate exe dir from data dir)
	paths := getAppPaths()
	a.exeDir = paths.ExeDir
	a.dataDir = paths.DataDir
	a.projectRoot = paths.DataDir // Backwards compatibility
	fmt.Printf("✅ Exe dir: %s\n", a.exeDir)
	fmt.Printf("✅ Data dir: %s\n", a.dataDir)
	if isInstalledMode(a.exeDir) {
		fmt.Println("📦 Running in installed mode (AppData)")
	} else {
		fmt.Println("🛠️  Running in development mode")
	}

	// Start mirroring the captured console stream (already active from
	// console.Init() in main()) to logs/errors/session_*.log, and begin
	// streaming lines into the GUI console pane over the Wails context.
	console.EnableDiskMirror(a.dataDir)
	console.Attach(ctx)

	// If a previous session staged an import before restarting, apply the
	// atomic directory swap NOW — must happen before any storage layer
	// opens a file handle, otherwise Windows sharing violations block the
	// rename. Mirrors the pattern from the updater (apply after restart).
	if applied, err := migrate.ApplyPendingImport(a.dataDir); err != nil {
		fmt.Printf("⚠️  Pending import apply failed: %v\n", err)
	} else if applied {
		fmt.Println("📦 Applied pending data import from previous session")
	}

	// First-run: ensure data directories and default config exist
	a.ensureFirstRunSetup()

	// CRITICAL: Check license BEFORE showing any GUI
	settings, err := a.loadBotSettings()
	if err != nil || settings.LicenseKey == "" {
		// NO manager, NO GUI elements until license is entered
		fmt.Println("⚠️  No license key found - license required")
		runtime.EventsEmit(ctx, "license:required", nil)
		return
	}

	// Validate license with server
	fmt.Println("🔐 Validating saved license...")
	status, err := a.validateLicense(settings, true)

	if err != nil {
		// Check if this is a metadata mismatch (license reset on Whop)
		if status != nil && status.StatusCode == 400 {
			fmt.Printf("❌ License bound to different PC - reset required\n")
			a.clearLicenseAndPrompt(ctx, "License bound to different PC. Please re-enter your license key.")
			return
		}

		// Other validation errors
		fmt.Printf("❌ License validation failed: %v\n", err)
		a.licenseInvalid = true
		runtime.EventsEmit(ctx, "license:invalid", map[string]string{
			"error": err.Error(),
		})
		return
	}

	// NEW: Check if license was reset (201 when previously 200)
	if status.StatusCode == 201 && settings.LastLicenseStatusCode == 200 {
		fmt.Println("⚠️  License was reset on Whop - re-authentication required")
		a.clearLicenseAndPrompt(ctx, "License was reset. Please re-enter your license key.")
		return
	}

	// License valid → update last status code and save
	settings.LastLicenseStatusCode = status.StatusCode
	settingsPath := filepath.Join(a.dataDir, "config", "bot_settings.json")
	data, _ := json.MarshalIndent(settings, "", "  ")
	os.WriteFile(settingsPath, data, 0644)

	// License valid → initialize full app
	fmt.Println("✅ License valid - initializing bot...")

	// EMIT license:validated EVENT (NEW)
	// This ensures the frontend recognizes the auto-validated license
	runtime.EventsEmit(ctx, "license:validated", nil)

	if err := a.initializeManager(); err != nil {
		fmt.Printf("Failed to initialize bot: %v\n", err)
		runtime.EventsEmit(ctx, "error", map[string]string{
			"message": fmt.Sprintf("Failed to initialize bot: %v", err),
		})
		return
	}

	// Start background update checker
	go a.startUpdateChecker()

	// Emit startup complete event
	runtime.EventsEmit(ctx, "startup:complete", map[string]interface{}{
		"message": "Eclipse bot initialized successfully",
	})
}

// clearLicenseAndPrompt clears the saved license key and prompts for re-entry
func (a *App) clearLicenseAndPrompt(ctx context.Context, message string) {
	settingsPath := filepath.Join(a.dataDir, "config", "bot_settings.json")

	settings, err := a.loadBotSettings()
	if err != nil {
		runtime.EventsEmit(ctx, "license:required", nil)
		return
	}

	// Clear license key and last status
	settings.LicenseKey = ""
	settings.LastLicenseStatusCode = 0

	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		runtime.EventsEmit(ctx, "license:required", nil)
		return
	}

	if err := os.WriteFile(settingsPath, data, 0644); err != nil {
		runtime.EventsEmit(ctx, "license:required", nil)
		return
	}

	// Prompt for license re-entry with custom message
	runtime.EventsEmit(ctx, "license:reset_required", map[string]string{
		"error": message,
	})
}

// startUpdateChecker checks for updates every 30 minutes
func (a *App) startUpdateChecker() {
	fmt.Println("[update-checker] v1.0.4 - auto-update loop active")
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()

	settings, err := a.loadBotSettings()
	if err != nil {
		return
	}

	serverURL := settings.RailwayURL
	if serverURL == "" {
		serverURL = "https://target-server-backend-production.up.railway.app"
	}

	// Use build-time version if available, otherwise fall back to settings
	currentVersion := a.appVersion
	if currentVersion == "" || currentVersion == "dev" {
		currentVersion = settings.BotVersion
	}
	if currentVersion == "" {
		currentVersion = "0.0.0"
	}

	updaterInst := updater.NewUpdater(serverURL, currentVersion)

	// Check immediately on startup
	a.checkAndPromptUpdate(updaterInst)

	// Listen for server update notifications (NEW)
	if a.serverClient != nil {
		go a.listenForServerUpdates()
	}

	// Continue polling every 30 minutes (backup)
	for {
		select {
		case <-a.shutdownChan:
			return
		case <-ticker.C:
			a.checkAndPromptUpdate(updaterInst)
		}
	}
}

// checkAndPromptUpdate checks for updates and notifies user
func (a *App) checkAndPromptUpdate(u *updater.Updater) {
	info, available, err := u.CheckForUpdates()
	if err != nil {
		// Log error but don't bother user
		return
	}

	if available {
		// Cache the update info for DownloadAndInstallUpdate
		a.pendingUpdateMu.Lock()
		a.pendingUpdate = info
		a.pendingUpdateMu.Unlock()

		runtime.EventsEmit(a.ctx, "update:available", map[string]interface{}{
			"version":   info.LatestVersion,
			"required":  info.Required,
			"changelog": info.Changelog,
		})
	}
}

// listenForServerUpdates listens for update notifications from server
func (a *App) listenForServerUpdates() {
	if a.serverClient == nil {
		return
	}

	updateChan := a.serverClient.GetUpdateChannel()

	for {
		select {
		case <-a.shutdownChan:
			return
		case updateInfo, ok := <-updateChan:
			if !ok {
				return // Channel closed
			}
			fmt.Printf("📢 Server update notification: v%s\n", updateInfo.Version)

			// Cache the update info for DownloadAndInstallUpdate
			a.pendingUpdateMu.Lock()
			a.pendingUpdate = &updater.VersionInfo{
				LatestVersion:      updateInfo.Version,
				DownloadURLWindows: updateInfo.DownloadURLWindows,
				DownloadURLMacOS:   updateInfo.DownloadURLMacOS,
				SHA512Windows:      updateInfo.SHA512Windows,
				SHA512MacOS:        updateInfo.SHA512MacOS,
				Required:           updateInfo.Required,
				Changelog:          updateInfo.Changelog,
			}
			a.pendingUpdateMu.Unlock()

			// Emit to frontend immediately
			runtime.EventsEmit(a.ctx, "update:available", map[string]interface{}{
				"version":   updateInfo.Version,
				"required":  updateInfo.Required,
				"changelog": updateInfo.Changelog,
			})
		}
	}
}

// isInstalledMode checks if the exe is running from an installed location (AppData\Local\Programs)
func isInstalledMode(exeDir string) bool {
	normalized := filepath.ToSlash(strings.ToLower(exeDir))
	return strings.Contains(normalized, "appdata/local/programs")
}

// getAppPaths determines the exe directory and data directory
// In production (installed mode): exe in AppData\Local\Programs\Eclipse, data in AppData\Roaming\Eclipse
// In dev mode: both point to the project root (current behavior preserved)
func getAppPaths() AppPaths {
	exePath, err := os.Executable()
	if err == nil {
		exePath, _ = filepath.EvalSymlinks(exePath)
		exeDir := filepath.Dir(exePath)

		// Production mode: exe is inside AppData\Local\Programs
		if isInstalledMode(exeDir) {
			appDataDir := os.Getenv("APPDATA")
			if appDataDir == "" {
				appDataDir = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Roaming")
			}
			return AppPaths{
				ExeDir:  filepath.Clean(exeDir),
				DataDir: filepath.Clean(filepath.Join(appDataDir, "Eclipse")),
			}
		}

		// Dev mode: If binary is in bin/ directory, go up TWO levels to project root
		if filepath.Base(exeDir) == "bin" {
			root := filepath.Join(exeDir, "..", "..")
			root, _ = filepath.Abs(root)
			root = filepath.Clean(root)
			return AppPaths{ExeDir: root, DataDir: root}
		}

		// Dev mode: binary is directly in project root
		root, _ := filepath.Abs(exeDir)
		root = filepath.Clean(root)
		return AppPaths{ExeDir: root, DataDir: root}
	}

	// Fallback: use working directory
	wd, _ := os.Getwd()
	root, _ := filepath.Abs(wd)

	// If we're in build/ directory (dev mode), go up one level
	if filepath.Base(root) == "build" {
		root = filepath.Join(root, "..")
		root, _ = filepath.Abs(root)
	}

	root = filepath.Clean(root)
	return AppPaths{ExeDir: root, DataDir: root}
}

// ensureFirstRunSetup creates required directories and default config files
// if they don't exist yet (handles first launch after install)
func (a *App) ensureFirstRunSetup() {
	// Ensure config directory exists
	configDir := filepath.Join(a.dataDir, "config")
	os.MkdirAll(configDir, 0755)

	// Ensure data directories exist
	dataDirs := []string{
		"data", "data/accounts", "data/profiles", "data/tasks",
		"data/cookies", "data/proxies", "data/proxy_groups",
		"data/profile_groups", "data/account_groups", "data/task_groups",
		"data/harvester_configs", "data/temp",
		"logs", "logs/checkout",
	}
	for _, dir := range dataDirs {
		os.MkdirAll(filepath.Join(a.dataDir, dir), 0755)
	}

	// Write default bot_settings.json if it doesn't exist
	settingsPath := filepath.Join(configDir, "bot_settings.json")
	if _, err := os.Stat(settingsPath); os.IsNotExist(err) {
		fmt.Println("📝 First run detected — creating default settings")
		defaultSettings := map[string]interface{}{
			"license_key":           "",
			"bot_version":           a.appVersion,
			"server_url":            "wss://eclipse.monkeyluvr.com/ws",
			"railway_url":           "https://target-server-backend-production.up.railway.app",
			"checkout_quantity":     1,
			"max_checkout_attempts": 0,
			"harvester_count":       1,
			"max_cookies":           50,
			"cookie_ttl_seconds":    1800,
			"target_monitor":        0,
		}
		data, _ := json.MarshalIndent(defaultSettings, "", "  ")
		os.WriteFile(settingsPath, data, 0644)
	}

	// Write default webhook.json if it doesn't exist
	webhookPath := filepath.Join(configDir, "webhook.json")
	if _, err := os.Stat(webhookPath); os.IsNotExist(err) {
		defaultWebhook := map[string]interface{}{
			"url":     "",
			"enabled": false,
		}
		data, _ := json.MarshalIndent(defaultWebhook, "", "  ")
		os.WriteFile(webhookPath, data, 0644)
	}
}

// loadBotSettings loads bot settings from file
func (a *App) loadBotSettings() (*storage.BotSettings, error) {
	settingsPath := filepath.Join(a.dataDir, "config", "bot_settings.json")

	data, err := os.ReadFile(settingsPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read settings: %w", err)
	}

	var settings storage.BotSettings
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, fmt.Errorf("failed to parse settings: %w", err)
	}

	return &settings, nil
}

// validateLicense validates the license with the server
// Supports both Railway mode (TOKEN_SECRET set) and legacy mode (direct Whop)
func (a *App) validateLicense(settings *storage.BotSettings, isSavedKey bool) (*server.LicenseStatus, error) {
	// Check if already connected and disconnect old connection first.
	// userInitiated=true: this is a user-level re-validation, not a revalidation failure.
	if a.serverClient != nil {
		a.serverClient.Disconnect(true)
		a.serverClient = nil
	}

	// Use default server URL if not set
	serverURL := settings.ServerURL
	if serverURL == "" {
		serverURL = "wss://eclipse.monkeyluvr.com/ws"
	}

	client := server.NewServerClient(serverURL, settings.LicenseKey, settings.BotVersion)

	// Check if Railway URL is configured for token-based auth
	railwayURL := settings.RailwayURL
	if railwayURL == "" {
		railwayURL = "https://target-server-backend-production.up.railway.app"
	}
	if railwayURL != "" {
		// Railway mode: validate with Railway API first, then connect with token
		fmt.Println("🔐 Using Railway validation mode...")
		client.SetRailwayURL(railwayURL)

		// Step 1: Validate with Railway
		resp, err := client.ValidateWithRailway(isSavedKey)
		if err != nil {
			return nil, fmt.Errorf("Railway validation failed: %w", err)
		}

		if !resp.Valid {
			// Convert Railway response to LicenseStatus for caller
			return &server.LicenseStatus{
				Valid:      false,
				Status:     resp.Status,
				StatusCode: resp.StatusCode,
				Message:    resp.Message,
				MemberID:   resp.MemberID,
			}, fmt.Errorf("validation failed: %s", resp.Message)
		}

		// Step 2: Connect to Windows server with token
		if err := client.ConnectWithToken(); err != nil {
			return nil, fmt.Errorf("server connection failed: %w", err)
		}

		// Wire the license-warning handlers BEFORE periodic revalidation starts
		// so any warnings from the first minute are reported to the UI.
		client.SetLicenseWarningHandler(func(count, max int, message string) {
			runtime.EventsEmit(a.ctx, "license:warning", map[string]interface{}{
				"count":   count,
				"max":     max,
				"message": message,
			})
		})
		client.SetLicenseWarningClearHandler(func() {
			runtime.EventsEmit(a.ctx, "license:warning:clear", nil)
		})
		// Fires when backgroundLicenseProbe successfully reconnects after a
		// hard disconnect. Tasks remain stopped — the event is UI-only.
		client.SetLicenseRestoredHandler(func(message string) {
			runtime.EventsEmit(a.ctx, "license:restored", map[string]interface{}{
				"message": message,
			})
		})

		// Step 3: Start periodic revalidation
		client.StartPeriodicRevalidation()

		a.serverClient = client
		client.StartPinger()

		// Monitor connection (for license validation)
		go a.monitorConnection(client)

		fmt.Println("✅ Railway validation successful, connected to server")
		runtime.EventsEmit(a.ctx, "server:connected", map[string]interface{}{
			"status":       resp.Status,
			"apiAvailable": client.IsAPIAvailable(),
			"modules":      resp.Modules,
		})

		// Emit initial API status
		if client.IsAPIAvailable() {
			runtime.EventsEmit(a.ctx, "api:connected", nil)
		}

		return &server.LicenseStatus{
			Valid:      true,
			Status:     resp.Status,
			StatusCode: resp.StatusCode,
			Message:    resp.Message,
			MemberID:   resp.MemberID,
		}, nil
	}

	// Legacy mode: connect to server and authenticate directly
	fmt.Println("🔐 Using legacy Whop validation mode...")

	if err := client.Connect(); err != nil {
		return nil, fmt.Errorf("server connection failed: %w", err)
	}

	status, err := client.Authenticate(isSavedKey)
	if err != nil {
		// Return status even on failure so caller can check StatusCode
		return status, fmt.Errorf("authentication failed: %w", err)
	}

	if !status.Valid {
		return status, fmt.Errorf("invalid license: %s", status.Message)
	}

	a.serverClient = client
	client.StartPinger()

	// Monitor connection (for license validation)
	go a.monitorConnection(client)

	fmt.Println("✅ Server connected")
	runtime.EventsEmit(a.ctx, "server:connected", map[string]interface{}{
		"status":       status.Status,
		"expiresAt":    status.ExpiresAt,
		"apiAvailable": client.IsAPIAvailable(),
	})

	// Emit initial API status
	if client.IsAPIAvailable() {
		runtime.EventsEmit(a.ctx, "api:connected", nil)
	}

	return status, nil
}

// initializeManager initializes the GUI manager and related components
func (a *App) initializeManager() error {
	manager, err := controller.NewGUIManager(a.dataDir, a.exeDir)
	if err != nil {
		return fmt.Errorf("failed to initialize manager: %w", err)
	}

	manager.SetContext(a.ctx)
	manager.SetServerClient(a.serverClient)
	a.manager = manager

	// Start local shape sidecar in background. Warms up while the user opens Eclipse;
	// by the time they click OTP login it's ready. Fails silently — OTP login falls
	// back to ClearCaptcha when the sidecar is unavailable.
	sidecarPoolSize := 5
	if s := manager.GetBotSettings(); s != nil && s.SidecarPoolSize >= 1 {
		sidecarPoolSize = s.SidecarPoolSize
	}
	a.shapeSidecar = shape.New(sidecarPoolSize)
	manager.SetShapeSidecar(a.shapeSidecar)
	go func() {
		time.Sleep(4 * time.Second) // let startup finish first
		if err := a.shapeSidecar.Start(); err != nil {
			fmt.Printf("[Shape] sidecar unavailable: %v — OTP login will use ClearCaptcha\n", err)
		}
	}()

	// Initialize storage systems
	a.shapeCache = storage.NewShapeCache()
	a.alertManager = storage.NewAlertManager()

	// Set alert manager in the GUI manager (for monitor tasks)
	manager.SetAlertManager(a.alertManager)

	dataDir := filepath.Join(a.dataDir, "data")
	a.proxyGroupMgr, err = storage.NewProxyGroupStorage(dataDir)
	if err != nil {
		fmt.Printf("⚠️  Failed to initialize proxy group storage: %v\n", err)
	}

	// Initialize harvester config storage
	a.harvesterConfigMgr, err = storage.NewHarvesterConfigStorage(dataDir)
	if err != nil {
		fmt.Printf("⚠️  Failed to initialize harvester config storage: %v\n", err)
	}

	// Initialize IMAP storage and searcher
	a.imapStorage, err = storage.NewIMAPConfigStorage(a.dataDir)
	if err != nil {
		fmt.Printf("⚠️  Failed to initialize IMAP storage: %v\n", err)
	} else {
		a.imapSearcher = imapClient.NewIMAPSearcher(a.imapStorage)
	}

	return nil
}

// monitorConnection monitors the server connection and stops tasks if disconnected
func (a *App) monitorConnection(client *server.ServerClient) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	lastAPIStatus := client.IsAPIAvailable()
	wasConnected := true
	const reconnectGrace = 30 * time.Second

	for {
		select {
		case <-a.shutdownChan:
			return
		case <-ticker.C:
			connected := client.IsConnected()

			if connected && !wasConnected {
				// Connection restored
				fmt.Println("✅ Server reconnected")
				runtime.EventsEmit(a.ctx, "server:reconnected", nil)
				wasConnected = true
			}

			if !connected && wasConnected {
				// Just noticed disconnect — wait for reconnect before killing tasks
				fmt.Println("⚠️ Server disconnected - waiting for reconnect...")
				runtime.EventsEmit(a.ctx, "server:disconnected", nil)
				runtime.EventsEmit(a.ctx, "api:disconnected", nil)
				wasConnected = false

				// Give reconnect logic time to recover
				graceTimer := time.NewTimer(reconnectGrace)
				graceOver := false
			graceLoop:
				for !graceOver {
					select {
					case <-a.shutdownChan:
						graceTimer.Stop()
						return
					case <-graceTimer.C:
						graceOver = true
					case <-time.After(2 * time.Second):
						if client.IsConnected() {
							graceTimer.Stop()
							fmt.Println("✅ Server reconnected during grace period")
							runtime.EventsEmit(a.ctx, "server:reconnected", nil)
							wasConnected = true
							break graceLoop
						}
					}
				}

				// If still disconnected after grace period, stop tasks
				if !wasConnected && !client.IsConnected() {
					fmt.Println("❌ Server still disconnected after grace period - stopping all tasks")
					if a.manager != nil {
						a.manager.StopAllTasks()
					}
					// Continue monitoring — don't return
				}
			}

			// Check if API status changed
			currentAPIStatus := client.IsAPIAvailable()
			if currentAPIStatus != lastAPIStatus {
				if currentAPIStatus {
					fmt.Println("✅ Shape API connected")
					runtime.EventsEmit(a.ctx, "api:connected", nil)
				} else {
					fmt.Println("❌ Shape API disconnected")
					runtime.EventsEmit(a.ctx, "api:disconnected", nil)
				}
				lastAPIStatus = currentAPIStatus
			}
		}
	}
}

// performShutdown performs the actual shutdown with progress events
func (a *App) performShutdown(ctx context.Context) {
	fmt.Println("🛑 GUI shutting down...")

	// Signal all background goroutines to stop
	if a.shutdownChan != nil {
		close(a.shutdownChan)
	}

	// Give goroutines time to exit cleanly
	time.Sleep(100 * time.Millisecond)

	// Step 1: Cleaning up browser profiles
	runtime.EventsEmit(ctx, "shutdown:step", map[string]interface{}{
		"step":    1,
		"total":   6,
		"message": "Cleaning up browser profiles...",
	})
	cleanup.CleanupRodProfiles(0) // 0 = remove ALL profiles regardless of age

	// Step 2: Disconnecting from server
	runtime.EventsEmit(ctx, "shutdown:step", map[string]interface{}{
		"step":    2,
		"total":   6,
		"message": "Disconnecting from server...",
	})
	if a.serverClient != nil {
		// userInitiated=true: app shutdown, no background probe should run.
		if err := a.serverClient.Disconnect(true); err != nil {
			fmt.Printf("⚠️ Error disconnecting from server: %v\n", err)
		}
		a.serverClient = nil
	}

	// Stop shape sidecar process
	if a.shapeSidecar != nil {
		a.shapeSidecar.Stop()
	}

	// Step 3: Stopping tasks
	runtime.EventsEmit(ctx, "shutdown:step", map[string]interface{}{
		"step":    3,
		"total":   6,
		"message": "Stopping all tasks...",
	})
	if a.manager != nil {
		if err := a.manager.StopAllTasks(); err != nil {
			fmt.Printf("⚠️ Error stopping tasks: %v\n", err)
		}
	}

	// Step 4: Closing manager
	runtime.EventsEmit(ctx, "shutdown:step", map[string]interface{}{
		"step":    4,
		"total":   6,
		"message": "Closing manager...",
	})
	if a.manager != nil {
		if err := a.manager.Close(); err != nil {
			fmt.Printf("⚠️ Error closing manager: %v\n", err)
		}
	}

	// Step 5: Cleaning up temporary files
	runtime.EventsEmit(ctx, "shutdown:step", map[string]interface{}{
		"step":    5,
		"total":   6,
		"message": "Cleaning up temporary files...",
	})
	harvester.CleanupHarvester()
	cookiefarmer.CleanupAll()

	// Step 6: Complete
	runtime.EventsEmit(ctx, "shutdown:step", map[string]interface{}{
		"step":    6,
		"total":   6,
		"message": "Shutdown complete!",
	})

	// Small delay so user sees completion
	time.Sleep(500 * time.Millisecond)
}

// shutdown is called by wails after we call runtime.Quit()
func (a *App) shutdown(ctx context.Context) {
	// The actual cleanup already happened in performShutdown()
	fmt.Println("✅ Shutdown complete")
	console.Close()
}

// GetRecentLogs returns the most recent captured console lines, oldest first.
// The ConsolePane calls this on mount to backfill before subscribing to live
// "console:lines" events. limit <= 0 returns the full buffer (cap 5000).
func (a *App) GetRecentLogs(limit int) []console.Line {
	return console.GetRecent(limit)
}

// beforeClose is called before the app window closes
func (a *App) beforeClose(ctx context.Context) bool {
	// If already shutting down, prevent spam
	if a.isShuttingDown {
		return true // Prevent additional close attempts
	}

	a.isShuttingDown = true

	// Emit event to show shutdown modal
	runtime.EventsEmit(ctx, "shutdown:starting", nil)

	// Watchdog: absolute upper bound on shutdown time. Runs independently of
	// performShutdown — whichever goroutine calls os.Exit first wins. This
	// guarantees the process terminates within 15 seconds regardless of
	// goroutines stuck in non-cancellable HTTP calls (task workers mid-checkout,
	// harvester mid-ClearCaptcha call, etc.).
	go func() {
		time.Sleep(15 * time.Second)
		fmt.Println("⚠️  Shutdown exceeded 15s deadline — force exiting")
		os.Exit(1)
	}()

	// Run shutdown in background so UI can update
	go func() {
		a.performShutdown(ctx)
		runtime.Quit(ctx)

		// Fallback: force exit if Quit doesn't close the window
		// (can happen with lingering goroutines or in dev mode)
		time.Sleep(1 * time.Second)
		os.Exit(0)
	}()

	return true // Prevent immediate close - we'll call Quit() when ready
}

// NOTE: This function has been removed as it was duplicate logic.
// All server connection initialization is now handled by validateLicense()
// which includes connection state checks to prevent multiple connections.
//
// initializeServerConnection sets up the server WebSocket connection
// func (a *App) initializeServerConnection(settings *storage.BotSettings) {
// 	client := server.NewServerClient(settings.ServerURL, settings.LicenseKey, settings.BotVersion)
//
// 	if err := client.Connect(); err != nil {
// 		fmt.Printf("Failed to connect to server: %v\n", err)
// 		return
// 	}
//
// 	// Authenticate
// 	licenseStatus, err := client.Authenticate()
// 	if err != nil {
// 		fmt.Printf("Failed to authenticate: %v\n", err)
// 		return
// 	}
//
// 	if !licenseStatus.Valid {
// 		fmt.Printf("License invalid: %s\n", licenseStatus.Message)
// 		runtime.EventsEmit(a.ctx, "license:invalid", map[string]string{
// 			"message": licenseStatus.Message,
// 		})
// 		return
// 	}
//
// 	// Start heartbeat
// 	client.StartHeartbeat(60 * time.Second)
//
// 	// Listen for stock alerts from server
// 	if settings.EnableServerAlerts {
// 		go a.listenForServerAlerts(client)
// 	}
//
// 	a.serverClient = client
//
// 	runtime.EventsEmit(a.ctx, "server:connected", map[string]interface{}{
// 		"status":    licenseStatus.Status,
// 		"expiresAt": licenseStatus.ExpiresAt,
// 	})
// }

// listenForServerAlerts listens for stock alerts from server and forwards to AlertManager
func (a *App) listenForServerAlerts(client *server.ServerClient) {
	alertChan := client.GetAlertChannel()

	for alert := range alertChan {
		// Convert to local alert type
		localAlert := storage.StockAlert{
			SKU:       alert.SKU,
			TCIN:      alert.TCIN,
			Title:     alert.Title,
			Available: alert.Available,
			Timestamp: alert.Timestamp,
			Source:    "server",
		}

		// Publish to local AlertManager
		a.alertManager.PublishAlert(localAlert)

		// Emit to frontend
		runtime.EventsEmit(a.ctx, "stock:alert", map[string]interface{}{
			"sku":       alert.SKU,
			"tcin":      alert.TCIN,
			"title":     alert.Title,
			"available": alert.Available,
			"source":    "server",
		})
	}
}

// ===========================
// LICENSE METHODS
// ===========================

// CheckForUpdatesManual performs an on-demand update check for the Settings
// "Check for updates" button. On update available, emits "update:available"
// (UpdateModal shows automatically) and returns status=update_available.
// On up-to-date, returns status=up_to_date with current version.
func (a *App) CheckForUpdatesManual() (map[string]interface{}, error) {
	settings, err := a.loadBotSettings()
	if err != nil {
		return nil, fmt.Errorf("failed to load settings: %w", err)
	}

	serverURL := settings.RailwayURL
	if serverURL == "" {
		serverURL = "https://target-server-backend-production.up.railway.app"
	}

	currentVersion := a.appVersion
	if currentVersion == "" || currentVersion == "dev" {
		currentVersion = settings.BotVersion
	}
	if currentVersion == "" {
		currentVersion = "0.0.0"
	}

	updaterInst := updater.NewUpdater(serverURL, currentVersion)
	info, available, err := updaterInst.CheckForUpdates()
	if err != nil {
		return nil, fmt.Errorf("update check failed: %w", err)
	}

	if available {
		a.pendingUpdateMu.Lock()
		a.pendingUpdate = info
		a.pendingUpdateMu.Unlock()

		runtime.EventsEmit(a.ctx, "update:available", map[string]interface{}{
			"version":   info.LatestVersion,
			"required":  info.Required,
			"changelog": info.Changelog,
			"manual":    true, // UpdateModal uses this to reset dismissedRef
		})

		return map[string]interface{}{
			"status":          "update_available",
			"current_version": currentVersion,
			"latest_version":  info.LatestVersion,
		}, nil
	}

	return map[string]interface{}{
		"status":          "up_to_date",
		"current_version": currentVersion,
	}, nil
}

// ExportAllData writes a .eclipse archive of all portable Eclipse data to
// targetPath. If password is non-empty, the archive is encrypted with a
// user-supplied password (scrypt-derived key). If empty, the baked-in auto
// key is used — archives are portable between any Eclipse install of the
// same schema version.
//
// Read-only against dataDir — safe to run while tasks are stopped or running.
func (a *App) ExportAllData(targetPath string, password string) (*migrate.ExportSummary, error) {
	if a.dataDir == "" {
		return nil, fmt.Errorf("dataDir not initialized")
	}
	return migrate.Export(a.dataDir, targetPath, a.appVersion, password)
}

// ImportAllDataPeek reads a .eclipse archive and returns a preview (counts,
// timestamp, encrypted-flag) WITHOUT touching any live data. Used by the UI
// to show the user what they're about to import before they commit.
//
// If the archive is password-protected and password is empty, returns a
// preview with Encrypted=true and empty Counts — the UI should prompt for
// the password and re-peek.
func (a *App) ImportAllDataPeek(sourcePath string, password string) (*migrate.ImportPreview, error) {
	raw, err := os.ReadFile(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("read archive: %w", err)
	}
	return migrate.Peek(string(raw), password)
}

// ImportAllData decrypts the archive, validates every inner JSON, stages the
// files into a pending-import directory, and returns a summary. The actual
// atomic swap of dataDir/data and dataDir/config happens on the next boot
// (see migrate.ApplyPendingImport, called from OnStartup) because Windows
// holds file handles on the storage JSONs while Eclipse is running.
//
// The caller (frontend) is expected to call RestartApp() immediately after
// this returns successfully so the swap actually lands.
//
// Refuses to stage if any task has status other than "stopped" — running
// tasks have in-flight cookie/pool state that would be clobbered by a swap.
//
// mode must be "replace" (default 1:1 copy, keeps backups) or "merge"
// (keep existing entities on ID collision).
func (a *App) ImportAllData(sourcePath string, password string, mode string) (*migrate.ImportSummary, error) {
	if a.dataDir == "" {
		return nil, fmt.Errorf("dataDir not initialized")
	}
	if a.manager != nil {
		// Running-task guard — refuse before decrypt so a huge archive doesn't
		// waste time if the user forgot to stop everything.
		tasks, taskErr := a.manager.GetAllTasks()
		if taskErr == nil {
			for _, t := range tasks {
				if t.Status != "" && t.Status != "stopped" {
					return nil, fmt.Errorf("cannot import while tasks are running — stop all tasks first (task %s is %s)", t.ID, t.Status)
				}
			}
		}
	}

	raw, err := os.ReadFile(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("read archive: %w", err)
	}
	summary, err := migrate.Stage(a.dataDir, string(raw), password, mode)
	if err != nil {
		return nil, err
	}
	return summary, nil
}

// SelectExportPath opens a Save As dialog for the Settings "Export" button
// and returns the chosen full path (empty string if the user cancelled).
// Defaults to "export-YYYY-MM-DD.eclipse" as the suggested filename.
func (a *App) SelectExportPath() (string, error) {
	suggested := fmt.Sprintf("export-%s.eclipse", time.Now().Format("2006-01-02"))
	return runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "Export Eclipse data",
		DefaultFilename: suggested,
		Filters: []runtime.FileFilter{
			{DisplayName: "Eclipse archive (*.eclipse)", Pattern: "*.eclipse"},
			{DisplayName: "All files (*.*)", Pattern: "*.*"},
		},
	})
}

// SelectImportPath opens an Open File dialog for the Settings "Import"
// button and returns the chosen path (empty string if cancelled).
func (a *App) SelectImportPath() (string, error) {
	return runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Import Eclipse data",
		Filters: []runtime.FileFilter{
			{DisplayName: "Eclipse archive (*.eclipse)", Pattern: "*.eclipse"},
			{DisplayName: "All files (*.*)", Pattern: "*.*"},
		},
	})
}

// RestartApp spawns a new Eclipse.exe detached from the current process,
// then exits the current one. Used after ImportAllData to trigger the
// deferred atomic swap. Mirrors the pattern used by the auto-updater.
//
// Returns nil if the spawn succeeded (and then the current process exits).
// Only returns non-nil if we couldn't even locate the executable.
func (a *App) RestartApp() error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate own executable: %w", err)
	}
	cmd := exec.Command(exePath)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("spawn restart: %w", err)
	}
	// Signal the frontend (fire-and-forget) and give it a moment to display
	// the "restarting..." state before the process dies.
	runtime.EventsEmit(a.ctx, "app:restarting", nil)
	go func() {
		time.Sleep(500 * time.Millisecond)
		os.Exit(0)
	}()
	return nil
}

// DownloadAndInstallUpdate downloads and installs an update
func (a *App) DownloadAndInstallUpdate() error {
	settings, err := a.loadBotSettings()
	if err != nil {
		return fmt.Errorf("failed to load settings: %w", err)
	}

	serverURL := settings.RailwayURL
	if serverURL == "" {
		serverURL = "https://target-server-backend-production.up.railway.app"
	}

	// Use build-time version if available, otherwise fall back to settings
	currentVersion := a.appVersion
	if currentVersion == "" || currentVersion == "dev" {
		currentVersion = settings.BotVersion
	}
	if currentVersion == "" {
		currentVersion = "0.0.0"
	}

	updaterInst := updater.NewUpdater(serverURL, currentVersion)

	// Try cached broadcast info first
	a.pendingUpdateMu.Lock()
	cached := a.pendingUpdate
	a.pendingUpdateMu.Unlock()

	var info *updater.VersionInfo
	if cached != nil && cached.LatestVersion != "" {
		// Verify cached version is actually newer than current
		cur, err1 := goversion.NewVersion(currentVersion)
		lat, err2 := goversion.NewVersion(cached.LatestVersion)
		if err1 == nil && err2 == nil && lat.GreaterThan(cur) {
			fmt.Printf("[updater] Using cached update info: v%s\n", cached.LatestVersion)
			info = cached
		}
	}
	if info == nil {
		// Fall back to server check
		fmt.Printf("[updater] No cached info, polling server...\n")
		var available bool
		info, available, err = updaterInst.CheckForUpdates()
		if err != nil || !available {
			return fmt.Errorf("no update available")
		}
	}

	// Emit progress events
	runtime.EventsEmit(a.ctx, "update:downloading", nil)

	updateFile, err := updaterInst.DownloadUpdate(info)
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}

	runtime.EventsEmit(a.ctx, "update:installing", nil)

	// Apply update (this will exit the app)
	return updaterInst.ApplyUpdate(updateFile)
}

// SubmitLicenseKey validates and saves a license key
func (a *App) SubmitLicenseKey(licenseKey string) error {
	// Disconnect existing connection if any (prevents duplicate connections).
	// userInitiated=true: user is entering a new license key, no probe should run.
	if a.serverClient != nil {
		a.serverClient.Disconnect(true)
		a.serverClient = nil
	}

	// Load current settings
	settingsPath := filepath.Join(a.dataDir, "config", "bot_settings.json")

	data, err := os.ReadFile(settingsPath)
	if err != nil {
		return fmt.Errorf("failed to read settings: %w", err)
	}

	var settings storage.BotSettings
	if err := json.Unmarshal(data, &settings); err != nil {
		return fmt.Errorf("failed to parse settings: %w", err)
	}

	// Update license key
	settings.LicenseKey = licenseKey
	if settings.ServerURL == "" {
		settings.ServerURL = "ws://localhost:8080/ws" // Local development server
	}

	// Validate with server
	status, err := a.validateLicense(&settings, false)
	if err != nil {
		return err
	}

	// NEW: Save last status code
	settings.LastLicenseStatusCode = status.StatusCode

	// Save settings
	data, err = json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal settings: %w", err)
	}

	if err := os.WriteFile(settingsPath, data, 0644); err != nil {
		return fmt.Errorf("failed to save settings: %w", err)
	}

	// Initialize manager NOW
	if err := a.initializeManager(); err != nil {
		return fmt.Errorf("failed to initialize bot: %w", err)
	}

	a.licenseInvalid = false
	runtime.EventsEmit(a.ctx, "license:validated", nil)
	return nil
}

// GetLicenseStatus returns current license validation state
// This allows frontend to check state on mount instead of relying on events
func (a *App) GetLicenseStatus() map[string]interface{} {
	// Check if server client exists and is connected
	if a.serverClient != nil && a.serverClient.IsConnected() {
		return map[string]interface{}{
			"validated": true,
			"required":  false,
		}
	}

	// Validation already ran and failed — tell frontend to show license dialog
	if a.licenseInvalid {
		return map[string]interface{}{
			"validated": false,
			"required":  true,
		}
	}

	// Check if license exists but not validated yet
	settings, err := a.loadBotSettings()
	if err != nil || settings.LicenseKey == "" {
		return map[string]interface{}{
			"validated": false,
			"required":  true,
		}
	}

	// License exists but not connected yet (still validating)
	return map[string]interface{}{
		"validated": false,
		"required":  false,
	}
}

// GetAppVersion returns the build-time app version
func (a *App) GetAppVersion() string {
	return a.appVersion
}

// GetAPIStatus returns current API availability status
func (a *App) GetAPIStatus() map[string]interface{} {
	if a.serverClient == nil {
		return map[string]interface{}{
			"available": false,
			"reason":    "server_not_connected",
		}
	}

	if !a.serverClient.IsConnected() {
		return map[string]interface{}{
			"available": false,
			"reason":    "server_disconnected",
		}
	}

	if !a.serverClient.IsAuthenticated() {
		return map[string]interface{}{
			"available": false,
			"reason":    "not_authenticated",
		}
	}

	apiKey, ok := a.serverClient.GetShapeAPIKey()
	if !ok {
		return map[string]interface{}{
			"available": false,
			"reason":    "api_not_enabled",
		}
	}

	// Mask API key for display (show only first 10 chars)
	maskedKey := apiKey
	if len(maskedKey) > 10 {
		maskedKey = maskedKey[:10] + "..."
	}

	return map[string]interface{}{
		"available":   true,
		"key_preview": maskedKey,
	}
}

// ===========================
// ACCOUNT METHODS
// ===========================

// GetAllAccounts retrieves all accounts
func (a *App) GetAllAccounts() []*storage.Account {
	accounts, err := a.manager.GetAllAccounts()
	if err != nil {
		fmt.Printf("GetAllAccounts error: %v\n", err)
		return []*storage.Account{}
	}
	return accounts
}

// CreateAccount creates a new account with proxy (no auto-login)
func (a *App) CreateAccount(email, password, loginProxy string) error {
	if _, err := a.manager.CreateAccountWithProxy(email, password, loginProxy); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
	return nil
}

// LoginAccount opens browser for manual login (cookies only, no cleanup)
func (a *App) LoginAccount(accountID string) error {
	// Launch manual login flow
	if err := a.manager.LoginAccount(accountID); err != nil {
		return err
	}

	// Emit event when login completes
	runtime.EventsEmit(a.ctx, "account:login:complete", accountID)
	runtime.EventsEmit(a.ctx, "otp:dismiss", accountID)
	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
	return nil
}

// RequestOTPLogin initiates OTP-based login for an account (sends code to email)
func (a *App) RequestOTPLogin(accountID string) error {
	// Get account email before launching browser (for event)
	account, err := a.manager.GetAccount(accountID)
	if err != nil {
		return err
	}

	if err := a.manager.RequestOTPLogin(context.Background(), accountID); err != nil {
		return err
	}

	// Notify OTP panel that a new request is pending
	runtime.EventsEmit(a.ctx, "otp:requested", map[string]interface{}{
		"accountID": accountID,
		"email":     account.Email,
	})

	// Auto-fetch OTP from IMAP if configured
	if a.imapSearcher != nil && a.imapSearcher.HasEnabledAccounts() {
		if account.Email != "" {
			runtime.EventsEmit(a.ctx, "otp:auto-fetch:started", accountID)
			go a.autoFetchOTP(accountID, account.Email)
		}
	}

	return nil
}

// autoFetchOTP polls IMAP accounts for a Target OTP code and auto-verifies if found
func (a *App) autoFetchOTP(accountID, targetEmail string) {
	resultCh := a.imapSearcher.StartOTPSearch(targetEmail)

	result, ok := <-resultCh
	if !ok || result.Code == "" {
		// Search timed out or failed
		runtime.EventsEmit(a.ctx, "otp:auto-fetch:failed", accountID)
		return
	}

	// Found code - auto-verify
	fmt.Printf("[IMAP] Auto-verifying OTP for %s with code %s\n", targetEmail, result.Code)
	if err := a.manager.VerifyOTPLogin(accountID, result.Code); err != nil {
		// "no pending OTP session" means user already entered manually - that's fine
		if strings.Contains(err.Error(), "no pending OTP session") {
			fmt.Printf("[IMAP] OTP session already consumed for %s (manual entry won)\n", targetEmail)
			return
		}
		fmt.Printf("[IMAP] Auto-verify failed for %s: %v\n", targetEmail, err)
		runtime.EventsEmit(a.ctx, "otp:auto-fetch:failed", accountID)
		return
	}

	runtime.EventsEmit(a.ctx, "otp:auto-fetch:success", map[string]interface{}{
		"accountID": accountID,
		"code":      result.Code,
	})
	runtime.EventsEmit(a.ctx, "account:login:complete", accountID)
	runtime.EventsEmit(a.ctx, "otp:dismiss", accountID)
	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
}

// VerifyOTPLogin verifies the OTP code and completes login
func (a *App) VerifyOTPLogin(accountID string, code string) error {
	if err := a.manager.VerifyOTPLogin(accountID, code); err != nil {
		return err
	}

	// Cancel any running IMAP auto-fetch for this account
	if a.imapSearcher != nil {
		account, err := a.manager.GetAccount(accountID)
		if err == nil {
			a.imapSearcher.CancelOTPSearch(account.Email)
		}
	}

	runtime.EventsEmit(a.ctx, "account:login:complete", accountID)
	runtime.EventsEmit(a.ctx, "otp:dismiss", accountID)
	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
	return nil
}

// CancelOTPLogin stops a single pending OTP login and closes the browser.
func (a *App) CancelOTPLogin(accountID string) error {
	// Cancel IMAP search for this account
	if a.imapSearcher != nil {
		account, err := a.manager.GetAccount(accountID)
		if err == nil {
			a.imapSearcher.CancelOTPSearch(account.Email)
		}
	}

	return a.manager.CancelOTPLogin(accountID)
}

// ---------- Request-based login (ClearCaptcha API) ----------

// requireShapeAPIAccess returns the ClearCaptcha API key if the current license
// has an API key provisioned and the api_harvester module is enabled.
func (a *App) requireShapeAPIAccess() (string, error) {
	if a.serverClient == nil {
		return "", fmt.Errorf("server client unavailable")
	}
	if !a.serverClient.IsModuleEnabled("api_harvester") {
		return "", fmt.Errorf("api harvester disabled — contact admin")
	}
	apiKey, ok := a.serverClient.GetShapeAPIKey()
	if !ok || apiKey == "" {
		return "", fmt.Errorf("ClearCaptcha API unavailable — contact admin")
	}
	fmt.Printf("[Request Login] Using ClearCaptcha key (len=%d, prefix=%s)\n", len(apiKey), maskKey(apiKey))
	return apiKey, nil
}

// GetModuleEnabled exposes the current server-side module flag state to the frontend.
// Used by the Harvesters page to render the API harvester toggle and the
// "disabled by admin" banner reactively. Returns false if the server client is
// not initialized (treat as gated-off).
func (a *App) GetModuleEnabled(name string) bool {
	if a.serverClient == nil {
		return false
	}
	return a.serverClient.IsModuleEnabled(name)
}

// maskKey returns the first 8 chars of a secret for safe logging.
func maskKey(key string) string {
	if len(key) <= 8 {
		return "****"
	}
	return key[:8] + "…"
}

// emitStatus sends a transient status update for an account (shown in the Status column).
func (a *App) emitStatus(accountID, status string) {
	runtime.EventsEmit(a.ctx, "account:status", map[string]interface{}{
		"accountID": accountID,
		"status":    status,
	})
}

// addAccountLog appends a timestamped entry to an account's log buffer and emits
// an account:log:append event so any open log modal updates live.
func (a *App) addAccountLog(accountID, level, msg string) {
	if accountID == "" {
		return
	}
	a.accountLogsMu.Lock()
	buf, ok := a.accountLogs[accountID]
	if !ok {
		buf = &accountLogBuffer{}
		a.accountLogs[accountID] = buf
	}
	a.accountLogsMu.Unlock()

	entry := logEntry{Timestamp: time.Now(), Level: level, Message: msg}
	buf.mu.Lock()
	buf.entries = append(buf.entries, entry)
	if len(buf.entries) > accountLogMaxEntries {
		buf.entries = buf.entries[len(buf.entries)-accountLogMaxEntries:]
	}
	buf.mu.Unlock()

	runtime.EventsEmit(a.ctx, "account:log:append", map[string]interface{}{
		"accountID": accountID,
		"ts":        entry.Timestamp,
		"level":     level,
		"msg":       msg,
	})
}

// clearAccountError signals the frontend to drop any sticky error badge for
// this account. Called when the user re-enqueues it for a new attempt.
func (a *App) clearAccountError(accountID string) {
	runtime.EventsEmit(a.ctx, "account:error:clear", accountID)
}

// emitLoginActiveSnapshot pushes the set of currently-running request-based
// logins to the frontend via the login:queue event.
func (a *App) emitLoginActiveSnapshot() {
	a.loginActiveMu.Lock()
	active := make(map[string]string, len(a.loginActive))
	for id, kind := range a.loginActive {
		active[id] = kind
	}
	a.loginActiveMu.Unlock()
	runtime.EventsEmit(a.ctx, "login:queue", map[string]interface{}{
		"running":     "",
		"runningKind": "",
		"queue":       []interface{}{},
		"active":      active,
	})
}

// startLoginTask registers a cancel func and launches fn in a goroutine.
// On completion it unregisters, emits a snapshot, and cancels the context.
func (a *App) startLoginTask(accountID, kind string, ctx context.Context, cancel context.CancelFunc, fn func(context.Context) error) {
	a.loginActiveMu.Lock()
	if old, ok := a.loginCancels[accountID]; ok {
		old() // cancel any in-progress login for this account
	}
	a.loginActive[accountID] = kind
	a.loginCancels[accountID] = cancel
	a.loginActiveMu.Unlock()
	a.clearAccountError(accountID)
	a.emitLoginActiveSnapshot()

	go func() {
		defer func() {
			a.loginActiveMu.Lock()
			delete(a.loginActive, accountID)
			delete(a.loginCancels, accountID)
			a.loginActiveMu.Unlock()
			cancel()
			a.emitLoginActiveSnapshot()
		}()
		if err := fn(ctx); err != nil {
			a.addAccountLog(accountID, "error", fmt.Sprintf("Finished with error: %v", err))
		} else {
			a.addAccountLog(accountID, "success", "Job complete")
			a.clearAccountError(accountID)
		}
	}()
}

// PasswordLoginAPI launches a request-based password login for the given account.
// Runs concurrently with other active logins; returns immediately after launching.
// When the local shape sidecar is ready it is used instead of ClearCaptcha.
func (a *App) PasswordLoginAPI(accountID string) error {
	sidecarReady := a.shapeSidecar != nil && a.shapeSidecar.IsReady()
	var apiKey string
	if !sidecarReady {
		key, err := a.requireShapeAPIAccess()
		if err != nil {
			return err
		}
		apiKey = key
	}
	account, err := a.manager.GetAccount(accountID)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.addAccountLog(accountID, "info", "Request password login started")
	a.startLoginTask(accountID, "request-password", ctx, cancel, func(ctx context.Context) error {
		statusFn := func(status string) {
			a.emitStatus(accountID, status)
			a.addAccountLog(accountID, "info", status)
		}
		err := a.manager.PasswordLoginAPI(ctx, accountID, apiKey, statusFn)

		// 2FA pivot: password accepted but Target requires email OTP.
		// The login.ErrPasswordNeedsOTP sentinel means the session has already
		// been stashed and the OTP has been sent. Hand off to the OTP verify path.
		if errors.Is(err, login.ErrPasswordNeedsOTP) {
			a.addAccountLog(accountID, "success", "Password accepted — 2FA OTP sent to email, waiting for code")
			runtime.EventsEmit(a.ctx, "otp:requested", map[string]interface{}{
				"accountID": accountID,
				"email":     account.Email,
				"source":    "api",
			})
			if a.imapSearcher != nil && a.imapSearcher.HasEnabledAccounts() && account.Email != "" {
				runtime.EventsEmit(a.ctx, "otp:auto-fetch:started", accountID)
				a.autoFetchOTPAPI(accountID, account.Email)
			}
			return nil
		}

		if err != nil {
			a.addAccountLog(accountID, "error", fmt.Sprintf("Password login failed: %v", err))
			a.emitStatus(accountID, "")
			fmt.Printf("[Request Login] Password login FAILED for %s: %v\n", accountID, err)
			return err
		}
		a.addAccountLog(accountID, "success", "Password login complete")
		runtime.EventsEmit(a.ctx, "account:login:complete", accountID)
		runtime.EventsEmit(a.ctx, "otp:dismiss", accountID)
		runtime.EventsEmit(a.ctx, "accounts:updated", nil)
		return nil
	})
	return nil
}

// RequestOTPLoginAPI launches the request-based OTP login flow (steps 0-5).
// Runs concurrently with other active logins; returns immediately after launching.
// When the local shape sidecar is ready it is used instead of ClearCaptcha.
func (a *App) RequestOTPLoginAPI(accountID string) error {
	// If the local sidecar is running we don't need a CC API key.
	sidecarReady := a.shapeSidecar != nil && a.shapeSidecar.IsReady()
	var apiKey string
	if !sidecarReady {
		key, err := a.requireShapeAPIAccess()
		if err != nil {
			return err
		}
		apiKey = key
	}
	account, err := a.manager.GetAccount(accountID)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.addAccountLog(accountID, "info", "Request OTP login started")
	a.startLoginTask(accountID, "request-otp", ctx, cancel, func(ctx context.Context) error {
		statusFn := func(status string) {
			a.emitStatus(accountID, status)
			a.addAccountLog(accountID, "info", status)
		}
		if err := a.manager.RequestOTPLoginAPI(ctx, accountID, apiKey, statusFn); err != nil {
			a.addAccountLog(accountID, "error", fmt.Sprintf("Request OTP failed: %v", err))
			a.emitStatus(accountID, "")
			fmt.Printf("[Request Login] FAILED for %s: %v\n", account.Email, err)
			return err
		}
		a.addAccountLog(accountID, "success", "OTP sent, waiting for code")
		runtime.EventsEmit(a.ctx, "otp:requested", map[string]interface{}{
			"accountID": accountID,
			"email":     account.Email,
			"source":    "api",
		})
		if a.imapSearcher != nil && a.imapSearcher.HasEnabledAccounts() && account.Email != "" {
			runtime.EventsEmit(a.ctx, "otp:auto-fetch:started", accountID)
			a.autoFetchOTPAPI(accountID, account.Email)
		}
		return nil
	})
	return nil
}

// autoFetchOTPAPI polls IMAP for the OTP code and verifies via the request-based flow.
func (a *App) autoFetchOTPAPI(accountID, targetEmail string) {
	resultCh := a.imapSearcher.StartOTPSearch(targetEmail)

	result, ok := <-resultCh
	if !ok || result.Code == "" {
		runtime.EventsEmit(a.ctx, "otp:auto-fetch:failed", accountID)
		return
	}

	fmt.Printf("[IMAP] Auto-verifying request-OTP for %s with code %s\n", targetEmail, result.Code)
	a.emitStatus(accountID, "verifying code...")
	if err := a.manager.VerifyOTPLoginAPI(accountID, result.Code); err != nil {
		if strings.Contains(err.Error(), "no pending") {
			fmt.Printf("[IMAP] Request-OTP session already consumed for %s (manual entry won)\n", targetEmail)
			return
		}
		fmt.Printf("[IMAP] Auto-verify failed for %s: %v\n", targetEmail, err)
		a.emitStatus(accountID, "")
		runtime.EventsEmit(a.ctx, "otp:auto-fetch:failed", accountID)
		return
	}

	runtime.EventsEmit(a.ctx, "otp:auto-fetch:success", map[string]interface{}{
		"accountID": accountID,
		"code":      result.Code,
	})
	runtime.EventsEmit(a.ctx, "account:login:complete", accountID)
	runtime.EventsEmit(a.ctx, "otp:dismiss", accountID)
	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
}

// VerifyOTPLoginAPI verifies the OTP code via the request-based flow.
func (a *App) VerifyOTPLoginAPI(accountID, code string) error {
	if err := a.manager.VerifyOTPLoginAPI(accountID, code); err != nil {
		return err
	}

	if a.imapSearcher != nil {
		account, err := a.manager.GetAccount(accountID)
		if err == nil {
			a.imapSearcher.CancelOTPSearch(account.Email)
		}
	}

	runtime.EventsEmit(a.ctx, "account:login:complete", accountID)
	runtime.EventsEmit(a.ctx, "otp:dismiss", accountID)
	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
	return nil
}

// CancelOTPLoginAPI cancels a running request-based OTP login.
func (a *App) CancelOTPLoginAPI(accountID string) error {
	if a.imapSearcher != nil {
		account, err := a.manager.GetAccount(accountID)
		if err == nil {
			a.imapSearcher.CancelOTPSearch(account.Email)
		}
	}
	a.loginActiveMu.Lock()
	if cancelFn, ok := a.loginCancels[accountID]; ok {
		cancelFn()
	}
	a.loginActiveMu.Unlock()
	a.addAccountLog(accountID, "warn", "Cancelled by user")
	_ = a.manager.CancelOTPLoginAPI(accountID)
	return nil
}

// CancelPasswordLoginAPI cancels a running request-based password login.
func (a *App) CancelPasswordLoginAPI(accountID string) error {
	a.loginActiveMu.Lock()
	if cancelFn, ok := a.loginCancels[accountID]; ok {
		cancelFn()
	}
	a.loginActiveMu.Unlock()
	a.addAccountLog(accountID, "warn", "Cancelled by user")
	return nil
}

// BulkRequestOTPLoginAPI launches a request-based OTP login for each account concurrently.
func (a *App) BulkRequestOTPLoginAPI(accountIDs []string) error {
	if len(accountIDs) == 0 {
		return fmt.Errorf("no accounts selected")
	}
	for _, id := range accountIDs {
		if err := a.RequestOTPLoginAPI(id); err != nil {
			return fmt.Errorf("enqueue %s: %w", id, err)
		}
	}
	return nil
}

// BulkPasswordLoginResult is returned from BulkPasswordLoginAPI so the frontend
// can show a summary of what was enqueued vs. what was skipped (e.g. accounts
// with no stored password). Mirrors BulkCreateTasksMatchProfileResult shape.
type BulkPasswordLoginResult struct {
	Enqueued int                      `json:"enqueued"`
	Skipped  []map[string]interface{} `json:"skipped"` // {email, reason}
}

// BulkPasswordLoginAPI launches a request-based password login for each account
// concurrently, pre-filtering out accounts with no saved password. Per-entry
// errors are collected into the result's Skipped list instead of aborting the batch.
func (a *App) BulkPasswordLoginAPI(accountIDs []string) (*BulkPasswordLoginResult, error) {
	if len(accountIDs) == 0 {
		return nil, fmt.Errorf("no accounts selected")
	}
	result := &BulkPasswordLoginResult{Skipped: []map[string]interface{}{}}
	for _, id := range accountIDs {
		account, err := a.manager.GetAccount(id)
		if err != nil {
			result.Skipped = append(result.Skipped, map[string]interface{}{
				"email":  id,
				"reason": fmt.Sprintf("account not found: %v", err),
			})
			continue
		}
		if strings.TrimSpace(account.Password) == "" {
			result.Skipped = append(result.Skipped, map[string]interface{}{
				"email":  account.Email,
				"reason": "no saved password",
			})
			continue
		}
		if err := a.PasswordLoginAPI(id); err != nil {
			result.Skipped = append(result.Skipped, map[string]interface{}{
				"email":  account.Email,
				"reason": fmt.Sprintf("enqueue failed: %v", err),
			})
			continue
		}
		result.Enqueued++
	}
	return result, nil
}

// MassOTPLogin initiates OTP login on multiple accounts concurrently (5 at a time).
// Requires IMAP to be configured for automatic code retrieval.
func (a *App) MassOTPLogin(accountIDs []string) error {
	if len(accountIDs) == 0 {
		return fmt.Errorf("no accounts selected")
	}

	if a.imapSearcher == nil || !a.imapSearcher.HasEnabledAccounts() {
		return fmt.Errorf("IMAP must be configured with enabled accounts for mass OTP login")
	}

	a.massOTPMu.Lock()
	if a.massOTPRunning {
		a.massOTPMu.Unlock()
		return fmt.Errorf("mass OTP login already running")
	}
	a.massOTPRunning = true
	ctx, cancel := context.WithCancel(context.Background())
	a.massOTPCancel = cancel
	a.massOTPCancels = make(map[string]context.CancelFunc)
	a.massOTPMu.Unlock()

	// Emit started event
	runtime.EventsEmit(a.ctx, "mass-otp:started", map[string]interface{}{
		"total":      len(accountIDs),
		"accountIDs": accountIDs,
	})

	// Mark all as queued
	for _, id := range accountIDs {
		runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
			"accountID": id,
			"status":    "queued",
		})
	}

	go a.runMassOTPLogin(ctx, accountIDs)
	return nil
}

// CancelMassOTPLogin stops any running mass OTP login process.
func (a *App) CancelMassOTPLogin() error {
	a.massOTPMu.Lock()
	defer a.massOTPMu.Unlock()

	if !a.massOTPRunning {
		return fmt.Errorf("no mass OTP login running")
	}

	if a.massOTPCancel != nil {
		a.massOTPCancel()
	}
	return nil
}

// CancelSingleMassOTPAccount stops a single account within a running mass OTP login.
func (a *App) CancelSingleMassOTPAccount(accountID string) error {
	a.massOTPMu.Lock()
	cancel, exists := a.massOTPCancels[accountID]
	if !exists {
		a.massOTPMu.Unlock()
		return fmt.Errorf("no mass OTP login running for this account")
	}
	cancel()
	delete(a.massOTPCancels, accountID)
	a.massOTPMu.Unlock()

	// Clean up browser session and IMAP search
	_ = a.manager.CancelOTPLogin(accountID)
	if a.imapSearcher != nil {
		account, err := a.manager.GetAccount(accountID)
		if err == nil {
			a.imapSearcher.CancelOTPSearch(account.Email)
		}
	}

	runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
		"accountID": accountID,
		"status":    "cancelled",
	})
	return nil
}

// runMassOTPLogin processes accounts through OTP login with a concurrency limit of 5.
func (a *App) runMassOTPLogin(ctx context.Context, accountIDs []string) {
	defer func() {
		a.massOTPMu.Lock()
		a.massOTPRunning = false
		a.massOTPCancel = nil
		a.massOTPCancels = nil
		a.massOTPMu.Unlock()
	}()

	const maxConcurrent = 5
	sem := make(chan struct{}, maxConcurrent)
	var wg sync.WaitGroup
	var mu sync.Mutex
	successCount, failCount, cancelCount := 0, 0, 0

	for i, accountID := range accountIDs {
		// Check cancellation
		select {
		case <-ctx.Done():
			remaining := len(accountIDs) - i
			for _, remainingID := range accountIDs[i:] {
				runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
					"accountID": remainingID,
					"status":    "cancelled",
				})
			}
			mu.Lock()
			cancelCount += remaining
			mu.Unlock()
			goto done
		default:
		}

		// Acquire semaphore slot
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			remaining := len(accountIDs) - i
			for _, remainingID := range accountIDs[i:] {
				runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
					"accountID": remainingID,
					"status":    "cancelled",
				})
			}
			mu.Lock()
			cancelCount += remaining
			mu.Unlock()
			goto done
		}

		// Per-account context derived from parent so individual cancellation works
		accountCtx, accountCancel := context.WithCancel(ctx)
		a.massOTPMu.Lock()
		a.massOTPCancels[accountID] = accountCancel
		a.massOTPMu.Unlock()

		wg.Add(1)
		go func(id string, aCtx context.Context) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				a.massOTPMu.Lock()
				delete(a.massOTPCancels, id)
				a.massOTPMu.Unlock()
			}()
			defer func() {
				if r := recover(); r != nil {
					fmt.Printf("[MassOTP] Recovered from panic for %s: %v\n", id, r)
					runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
						"accountID": id,
						"status":    "failed",
						"error":     fmt.Sprintf("panic: %v", r),
					})
					mu.Lock()
					failCount++
					mu.Unlock()
				}
			}()

			success := a.processSingleOTPLogin(aCtx, id)
			mu.Lock()
			if success {
				successCount++
			} else {
				select {
				case <-aCtx.Done():
					cancelCount++
				default:
					failCount++
				}
			}
			mu.Unlock()
		}(accountID, accountCtx)

		// Stagger launches by 3 seconds to avoid CPU/memory spikes
		if i < len(accountIDs)-1 {
			select {
			case <-time.After(3 * time.Second):
			case <-ctx.Done():
			}
		}
	}

done:
	wg.Wait()

	runtime.EventsEmit(a.ctx, "mass-otp:completed", map[string]interface{}{
		"total":     len(accountIDs),
		"success":   successCount,
		"failed":    failCount,
		"cancelled": cancelCount,
	})
	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
}

// processSingleOTPLogin handles the full OTP flow for one account: browser launch → IMAP fetch → verify.
func (a *App) processSingleOTPLogin(ctx context.Context, accountID string) bool {
	account, err := a.manager.GetAccount(accountID)
	if err != nil {
		runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
			"accountID": accountID,
			"status":    "failed",
			"error":     fmt.Sprintf("Account not found: %v", err),
		})
		return false
	}

	// Phase 1: Launch browser and get to OTP page
	runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
		"accountID": accountID,
		"email":     account.Email,
		"status":    "launching",
	})

	if err := a.manager.RequestOTPLogin(ctx, accountID); err != nil {
		// Check if this was a cancellation
		select {
		case <-ctx.Done():
			runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
				"accountID": accountID,
				"email":     account.Email,
				"status":    "cancelled",
			})
		default:
			runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
				"accountID": accountID,
				"email":     account.Email,
				"status":    "failed",
				"error":     fmt.Sprintf("Browser launch failed: %v", err),
			})
		}
		return false
	}

	// Phase 2: Wait for IMAP to find the OTP code
	runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
		"accountID": accountID,
		"email":     account.Email,
		"status":    "waiting_otp",
	})

	resultCh := a.imapSearcher.StartOTPSearch(account.Email)

	var code string
	select {
	case result, ok := <-resultCh:
		if ok && result.Code != "" {
			code = result.Code
		}
	case <-ctx.Done():
		a.imapSearcher.CancelOTPSearch(account.Email)
		_ = a.manager.CancelOTPLogin(accountID)
		runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
			"accountID": accountID,
			"email":     account.Email,
			"status":    "cancelled",
		})
		return false
	}

	if code == "" {
		runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
			"accountID": accountID,
			"email":     account.Email,
			"status":    "failed",
			"error":     "OTP code not found in email (timeout)",
		})
		return false
	}

	// Phase 3: Verify OTP code
	runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
		"accountID": accountID,
		"email":     account.Email,
		"status":    "verifying",
	})

	if err := a.manager.VerifyOTPLogin(accountID, code); err != nil {
		runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
			"accountID": accountID,
			"email":     account.Email,
			"status":    "failed",
			"error":     fmt.Sprintf("Verification failed: %v", err),
		})
		return false
	}

	runtime.EventsEmit(a.ctx, "mass-otp:status", map[string]interface{}{
		"accountID": accountID,
		"email":     account.Email,
		"status":    "success",
	})
	runtime.EventsEmit(a.ctx, "account:login:complete", accountID)
	runtime.EventsEmit(a.ctx, "otp:dismiss", accountID)
	return true
}

// UpdateAccountProxy updates the proxy for an account
func (a *App) UpdateAccountProxy(accountID, proxy string) error {
	// Load account and update proxy field
	account, err := a.manager.GetAccount(accountID)
	if err != nil {
		return err
	}

	account.LoginProxy = proxy

	if err := a.manager.UpdateAccount(account); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
	return nil
}

// UpdateTaskProxyGroup is a narrow setter used by the "Set Proxy Group" bulk
// action on the Tasks tab. Empty groupID = localhost (direct).
func (a *App) UpdateTaskProxyGroup(taskID, groupID string) error {
	if err := a.manager.UpdateTaskProxyGroup(taskID, groupID); err != nil {
		return err
	}
	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return nil
}

// UpdateAccountCredentials updates the email and/or password on an existing
// account. Empty string for either field means "leave unchanged" — the UI
// uses this so users can change the password without having to re-type the email.
func (a *App) UpdateAccountCredentials(accountID, email, password string) error {
	account, err := a.manager.GetAccount(accountID)
	if err != nil {
		return err
	}

	changed := false
	if email != "" && email != account.Email {
		account.Email = email
		changed = true
	}
	if password != "" {
		account.Password = password
		changed = true
	}

	if !changed {
		return nil
	}

	if err := a.manager.UpdateAccount(account); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
	return nil
}

// ClearAccountLogin clears login cookies for an account
func (a *App) ClearAccountLogin(accountID string) error {
	if err := a.manager.ClearAccountLogin(accountID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
	return nil
}

// DeleteAccount deletes an account and associated tasks
func (a *App) DeleteAccount(accountID string) error {
	if err := a.manager.DeleteAccount(accountID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
	return nil
}

// ValidateAccountCookies checks if account cookies are still valid
func (a *App) ValidateAccountCookies(accountID string) (bool, error) {
	// Load account
	account, err := a.manager.GetAccount(accountID)
	if err != nil {
		return false, err
	}

	// Check if cookies exist and status is logged_in
	return account.Status == "logged_in", nil
}

// ===========================
// PROFILE METHODS
// ===========================

// GetAllProfiles retrieves all profiles
func (a *App) GetAllProfiles() []*storage.Profile {
	profiles, err := a.manager.GetAllProfiles()
	if err != nil {
		fmt.Printf("GetAllProfiles error: %v\n", err)
		return []*storage.Profile{}
	}
	return profiles
}

// CreateProfile creates a new profile
func (a *App) CreateProfile(profileData map[string]string) error {
	if err := a.manager.CreateProfile(profileData); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "profiles:updated", nil)
	return nil
}

// UpdateProfile updates an existing profile
func (a *App) UpdateProfile(profileID string, profileData map[string]string) error {
	if err := a.manager.UpdateProfile(profileID, profileData); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "profiles:updated", nil)
	return nil
}

// DeleteProfile deletes a profile
func (a *App) DeleteProfile(profileID string) error {
	if err := a.manager.DeleteProfile(profileID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "profiles:updated", nil)
	return nil
}

// GetProfile retrieves a single profile by ID
func (a *App) GetProfile(profileID string) (*storage.Profile, error) {
	return a.manager.GetProfile(profileID)
}

// GetMasterAddressProfiles returns all profiles flagged as IsMasterAddress=true,
// formatted for the frontend dropdown (id, name, address summary).
func (a *App) GetMasterAddressProfiles() ([]map[string]interface{}, error) {
	profiles, err := a.manager.GetMasterAddressProfiles()
	if err != nil {
		return nil, err
	}
	result := make([]map[string]interface{}, 0, len(profiles))
	for _, p := range profiles {
		addr := p.ShippingAddress
		result = append(result, map[string]interface{}{
			"id":      p.ID,
			"name":    p.Name,
			"address": fmt.Sprintf("%s %s — %s, %s %s", addr.FirstName, addr.LastName, addr.AddressLine1, addr.City, addr.State),
		})
	}
	return result, nil
}

// ===========================
// TASK METHODS
// ===========================

// GetAllTasks retrieves all tasks
func (a *App) GetAllTasks() []*storage.Task {
	tasks, err := a.manager.GetAllTasks()
	if err != nil {
		fmt.Printf("GetAllTasks error: %v\n", err)
		return []*storage.Task{}
	}
	return tasks
}

// createTaskNoEvent is the internal worker for CreateTask. It does not emit tasks:updated,
// allowing bulk callers to batch many creations and emit a single event at the end.
func (a *App) createTaskNoEvent(accountID, profileID string, allowedSKUs []string, quantity int, maxCheckoutAttempts int, stopAfterSuccess bool, fastMode bool, proxyGroupID string, stopOnATC bool, rateLimitRetryPerProxy int, rateLimitProxySwitches int, rateLimitProxyGroupID string, shapeBlockMaxRetries int, changeAddressOnSubmit bool, masterAddressProfileID string) (string, error) {
	// Get the account to extract the email
	accounts, err := a.manager.GetAllAccounts()
	if err != nil {
		return "", err
	}

	var accountEmail string
	for _, acc := range accounts {
		if acc.ID == accountID {
			accountEmail = acc.Email
			break
		}
	}

	if accountEmail == "" {
		return "", fmt.Errorf("account not found")
	}

	task := a.manager.CreateTask(accountID)

	// Update task with profile and SKUs if needed
	if profileID != "" {
		if err := a.manager.LinkProfileToTask(task.ID, profileID); err != nil {
			return "", err
		}
	}

	if len(allowedSKUs) > 0 {
		if err := a.manager.UpdateTaskSKUs(task.ID, allowedSKUs); err != nil {
			return "", err
		}
	}

	// Set quantity (default to 1 if not valid)
	if quantity <= 0 {
		quantity = 1
	}
	if err := a.manager.UpdateTaskQuantity(task.ID, quantity); err != nil {
		return "", err
	}

	// Set max checkout attempts (0 = unlimited)
	if err := a.manager.UpdateTaskMaxCheckoutAttempts(task.ID, maxCheckoutAttempts); err != nil {
		return "", err
	}

	// Set stop after success flag
	if err := a.manager.UpdateTaskStopAfterSuccess(task.ID, stopAfterSuccess); err != nil {
		return "", err
	}

	// Set fast mode flag
	if err := a.manager.UpdateTaskFastMode(task.ID, fastMode); err != nil {
		return "", err
	}

	// Attach task proxy group (empty = localhost / direct)
	if err := a.manager.UpdateTaskProxyGroup(task.ID, proxyGroupID); err != nil {
		return "", err
	}

	// Set stop-on-ATC flag
	if err := a.manager.UpdateTaskStopOnATC(task.ID, stopOnATC); err != nil {
		return "", err
	}

	// Set 429 rate-limit retry configuration. 0 = unlimited; negative = use default.
	if rateLimitRetryPerProxy < 0 {
		rateLimitRetryPerProxy = 100
	}
	if rateLimitProxySwitches < 0 {
		rateLimitProxySwitches = 3
	}
	if err := a.manager.UpdateTaskRateLimitSettings(task.ID, rateLimitRetryPerProxy, rateLimitProxySwitches, rateLimitProxyGroupID); err != nil {
		return "", err
	}

	// Set shape block max retries. 0 = unlimited; negative = use default (5).
	if shapeBlockMaxRetries < 0 {
		shapeBlockMaxRetries = 5
	}
	if err := a.manager.UpdateTaskShapeBlockMaxRetries(task.ID, shapeBlockMaxRetries); err != nil {
		return "", err
	}

	// Set address redirect settings.
	if err := a.manager.UpdateTaskAddressRedirect(task.ID, changeAddressOnSubmit, masterAddressProfileID); err != nil {
		return "", err
	}

	return task.ID, nil
}

// CreateTask creates a new task with account + profile linked.
// Returns the created task's ID so callers (e.g. bulk-create) can add it to a task group.
func (a *App) CreateTask(accountID, profileID string, allowedSKUs []string, quantity int, maxCheckoutAttempts int, stopAfterSuccess bool, fastMode bool, proxyGroupID string, stopOnATC bool, rateLimitRetryPerProxy int, rateLimitProxySwitches int, rateLimitProxyGroupID string, shapeBlockMaxRetries int, changeAddressOnSubmit bool, masterAddressProfileID string) (string, error) {
	id, err := a.createTaskNoEvent(accountID, profileID, allowedSKUs, quantity, maxCheckoutAttempts, stopAfterSuccess, fastMode, proxyGroupID, stopOnATC, rateLimitRetryPerProxy, rateLimitProxySwitches, rateLimitProxyGroupID, shapeBlockMaxRetries, changeAddressOnSubmit, masterAddressProfileID)
	if err != nil {
		return "", err
	}
	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return id, nil
}

// createTestAndCancelTaskNoEvent creates a test_and_cancel task without emitting tasks:updated.
// Used by bulk callers that emit once at the end.
func (a *App) createTestAndCancelTaskNoEvent(accountID, profileID string, allowedSKUs []string, proxyGroupID string) (string, error) {
	taskID, err := a.createTaskNoEvent(accountID, profileID, allowedSKUs, 1, 0, false, false, proxyGroupID, false, 100, 3, "", 5, false, "")
	if err != nil {
		return "", err
	}
	if err := a.manager.SetTaskType(taskID, "test_and_cancel"); err != nil {
		return "", err
	}
	return taskID, nil
}

// CreateTestAndCancelTask creates a test_and_cancel task. Quantity is always 1.
func (a *App) CreateTestAndCancelTask(accountID, profileID string, allowedSKUs []string, proxyGroupID string) (string, error) {
	taskID, err := a.createTestAndCancelTaskNoEvent(accountID, profileID, allowedSKUs, proxyGroupID)
	if err != nil {
		return "", err
	}
	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return taskID, nil
}


// BulkUpdateProfileEmails assigns an email to each listed profile in one call.
// Used by the "Distribute emails" action on the Profiles tab. Returns the
// number of profiles successfully updated. Per-entry failures are logged but
// don't abort the batch.
func (a *App) BulkUpdateProfileEmails(profileEmails map[string]string) (int, error) {
	updated := 0
	for profileID, email := range profileEmails {
		if err := a.manager.UpdateProfileEmail(profileID, strings.TrimSpace(email)); err != nil {
			fmt.Printf("[BulkUpdateProfileEmails] %s: %v\n", profileID, err)
			continue
		}
		updated++
	}
	if updated > 0 {
		runtime.EventsEmit(a.ctx, "profiles:updated", nil)
	}
	return updated, nil
}

// BulkCreateTasksMatchProfileResult is returned to the frontend so it can show
// a clean summary of what was created vs what was skipped (and why).
type BulkCreateTasksMatchProfileResult struct {
	Created int                      `json:"created"`
	Skipped []map[string]interface{} `json:"skipped"` // {profileName, email, reason}
}

// BulkCreateTasksMatchProfile creates one checkout task per profile in the selected
// profile groups, pairing each profile with the account whose email matches the
// profile's Email field. Task configuration (SKUs, quantity, flags) is shared
// across all created tasks. Profiles with no Email or no matching account are
// skipped and reported back.
func (a *App) BulkCreateTasksMatchProfile(
	profileGroupIDs []string,
	allowedSKUs []string,
	quantity int,
	maxCheckoutAttempts int,
	stopAfterSuccess bool,
	fastMode bool,
	proxyGroupID string,
	taskGroupID string,
	rateLimitRetryPerProxy int,
	rateLimitProxySwitches int,
	rateLimitProxyGroupID string,
	shapeBlockMaxRetries int,
) (*BulkCreateTasksMatchProfileResult, error) {
	if len(profileGroupIDs) == 0 {
		return nil, fmt.Errorf("no profile groups selected")
	}

	result := &BulkCreateTasksMatchProfileResult{
		Skipped: []map[string]interface{}{},
	}

	// Preload accounts into an email index for O(1) matching.
	accounts, err := a.manager.GetAllAccounts()
	if err != nil {
		return nil, fmt.Errorf("failed to load accounts: %w", err)
	}
	accountByEmail := make(map[string]string, len(accounts))
	for _, acc := range accounts {
		if acc.Email != "" {
			accountByEmail[strings.ToLower(strings.TrimSpace(acc.Email))] = acc.ID
		}
	}

	// Preload profiles so we can resolve profile IDs → Profile structs.
	allProfiles, err := a.manager.GetAllProfiles()
	if err != nil {
		return nil, fmt.Errorf("failed to load profiles: %w", err)
	}
	profileByID := make(map[string]*storage.Profile, len(allProfiles))
	for _, p := range allProfiles {
		profileByID[p.ID] = p
	}

	// Gather the unique set of profile IDs across all selected groups.
	// The sentinel "__all__" means "every profile, ignore group membership" —
	// used by the UI's "All Profiles" entry so users who never bucketed their
	// profiles into groups can still use this feature.
	seenProfileIDs := make(map[string]bool)
	var orderedProfileIDs []string
	useAllProfiles := false
	for _, groupID := range profileGroupIDs {
		if groupID == "__all__" {
			useAllProfiles = true
			break
		}
	}
	if useAllProfiles {
		for _, p := range allProfiles {
			if seenProfileIDs[p.ID] {
				continue
			}
			seenProfileIDs[p.ID] = true
			orderedProfileIDs = append(orderedProfileIDs, p.ID)
		}
	} else {
		for _, groupID := range profileGroupIDs {
			ids, err := a.manager.ProfileGroupStorage.GetProfileIDs(groupID)
			if err != nil {
				continue
			}
			for _, pid := range ids {
				if seenProfileIDs[pid] {
					continue
				}
				seenProfileIDs[pid] = true
				orderedProfileIDs = append(orderedProfileIDs, pid)
			}
		}
	}

	if len(orderedProfileIDs) == 0 {
		return nil, fmt.Errorf("no profiles found in the selected groups")
	}

	for _, pid := range orderedProfileIDs {
		profile, ok := profileByID[pid]
		if !ok || profile == nil {
			result.Skipped = append(result.Skipped, map[string]interface{}{
				"profileName": pid,
				"email":       "",
				"reason":      "profile not found",
			})
			continue
		}

		email := strings.ToLower(strings.TrimSpace(profile.Email))
		if email == "" {
			result.Skipped = append(result.Skipped, map[string]interface{}{
				"profileName": profile.Name,
				"email":       "",
				"reason":      "profile has no email — edit the profile or re-import AYCD",
			})
			continue
		}

		accountID, ok := accountByEmail[email]
		if !ok {
			result.Skipped = append(result.Skipped, map[string]interface{}{
				"profileName": profile.Name,
				"email":       profile.Email,
				"reason":      "no account with this email",
			})
			continue
		}

		taskID, err := a.createTaskNoEvent(accountID, profile.ID, allowedSKUs, quantity, maxCheckoutAttempts, stopAfterSuccess, fastMode, proxyGroupID, false, rateLimitRetryPerProxy, rateLimitProxySwitches, rateLimitProxyGroupID, shapeBlockMaxRetries, false, "")
		if err != nil {
			result.Skipped = append(result.Skipped, map[string]interface{}{
				"profileName": profile.Name,
				"email":       profile.Email,
				"reason":      fmt.Sprintf("create failed: %v", err),
			})
			continue
		}
		// If a task group was supplied, add the freshly created task to it so
		// bulk-created tasks land in the user's currently-viewed group.
		if taskGroupID != "" && a.manager.TaskGroupStorage != nil {
			if err := a.manager.TaskGroupStorage.AddTask(taskGroupID, taskID); err != nil {
				fmt.Printf("[BulkCreateTasks] created task %s but failed to add to group %s: %v\n", taskID, taskGroupID, err)
			}
		}
		result.Created++
	}

	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	if taskGroupID != "" {
		runtime.EventsEmit(a.ctx, "task_groups:updated", nil)
	}
	return result, nil
}

// BulkCreateTestAndCancelTasksMatchProfile creates one test_and_cancel task per profile
// in the selected profile groups, pairing each with the matching account by email.
// Quantity is always 1. Skipped profiles are reported back in the result.
func (a *App) BulkCreateTestAndCancelTasksMatchProfile(
	profileGroupIDs []string,
	allowedSKUs []string,
	proxyGroupID string,
	taskGroupID string,
	stopAfterSuccess bool,
) (*BulkCreateTasksMatchProfileResult, error) {
	if len(profileGroupIDs) == 0 {
		return nil, fmt.Errorf("no profile groups selected")
	}

	result := &BulkCreateTasksMatchProfileResult{
		Skipped: []map[string]interface{}{},
	}

	accounts, err := a.manager.GetAllAccounts()
	if err != nil {
		return nil, fmt.Errorf("failed to load accounts: %w", err)
	}
	accountByEmail := make(map[string]string, len(accounts))
	for _, acc := range accounts {
		if acc.Email != "" {
			accountByEmail[strings.ToLower(strings.TrimSpace(acc.Email))] = acc.ID
		}
	}

	allProfiles, err := a.manager.GetAllProfiles()
	if err != nil {
		return nil, fmt.Errorf("failed to load profiles: %w", err)
	}
	profileByID := make(map[string]*storage.Profile, len(allProfiles))
	for _, p := range allProfiles {
		profileByID[p.ID] = p
	}

	seenProfileIDs := make(map[string]bool)
	var orderedProfileIDs []string
	useAllProfiles := false
	for _, groupID := range profileGroupIDs {
		if groupID == "__all__" {
			useAllProfiles = true
			break
		}
	}
	if useAllProfiles {
		for _, p := range allProfiles {
			if seenProfileIDs[p.ID] {
				continue
			}
			seenProfileIDs[p.ID] = true
			orderedProfileIDs = append(orderedProfileIDs, p.ID)
		}
	} else {
		for _, groupID := range profileGroupIDs {
			ids, err := a.manager.ProfileGroupStorage.GetProfileIDs(groupID)
			if err != nil {
				continue
			}
			for _, pid := range ids {
				if seenProfileIDs[pid] {
					continue
				}
				seenProfileIDs[pid] = true
				orderedProfileIDs = append(orderedProfileIDs, pid)
			}
		}
	}

	if len(orderedProfileIDs) == 0 {
		return nil, fmt.Errorf("no profiles found in the selected groups")
	}

	for _, pid := range orderedProfileIDs {
		profile, ok := profileByID[pid]
		if !ok || profile == nil {
			result.Skipped = append(result.Skipped, map[string]interface{}{
				"profileName": pid, "email": "", "reason": "profile not found",
			})
			continue
		}

		email := strings.ToLower(strings.TrimSpace(profile.Email))
		if email == "" {
			result.Skipped = append(result.Skipped, map[string]interface{}{
				"profileName": profile.Name, "email": "", "reason": "profile has no email",
			})
			continue
		}

		accountID, ok := accountByEmail[email]
		if !ok {
			result.Skipped = append(result.Skipped, map[string]interface{}{
				"profileName": profile.Name, "email": profile.Email, "reason": "no account with this email",
			})
			continue
		}

		taskID, err := a.createTestAndCancelTaskNoEvent(accountID, profile.ID, allowedSKUs, proxyGroupID)
		if err != nil {
			result.Skipped = append(result.Skipped, map[string]interface{}{
				"profileName": profile.Name, "email": profile.Email, "reason": fmt.Sprintf("create failed: %v", err),
			})
			continue
		}

		// Apply optional flags not in CreateTestAndCancelTask signature
		if stopAfterSuccess {
			_ = a.manager.UpdateTaskStopAfterSuccess(taskID, true)
		}

		if taskGroupID != "" && a.manager.TaskGroupStorage != nil {
			if err := a.manager.TaskGroupStorage.AddTask(taskGroupID, taskID); err != nil {
				fmt.Printf("[BulkCreateTestAndCancelTasks] created %s but failed to add to group %s: %v\n", taskID, taskGroupID, err)
			}
		}
		result.Created++
	}

	if taskGroupID != "" {
		runtime.EventsEmit(a.ctx, "task_groups:updated", nil)
	}
	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return result, nil
}

// CreateMonitorTask creates a new monitor task (serverside or local)
func (a *App) CreateMonitorTask(config map[string]interface{}) (string, error) {
	if a.manager == nil {
		return "", fmt.Errorf("manager not initialized")
	}

	// Parse task type and monitor mode
	monitorMode, ok := config["monitor_mode"].(string)
	if !ok || (monitorMode != "serverside" && monitorMode != "local") {
		return "", fmt.Errorf("invalid monitor_mode: must be 'serverside' or 'local'")
	}

	// Create task
	task := &storage.Task{
		ID:        fmt.Sprintf("monitor_%d", time.Now().UnixNano()),
		TaskType:  "monitor",
		Status:    "stopped",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	// Configure based on mode
	if monitorMode == "serverside" {
		task.MonitorConfig = &storage.MonitorConfig{
			Mode: "serverside",
		}
	} else if monitorMode == "local" {
		// Parse local monitor settings
		skusInterface, ok := config["skus"].([]interface{})
		if !ok {
			return "", fmt.Errorf("local monitor requires 'skus' array")
		}

		skus := make([]string, len(skusInterface))
		for i, sku := range skusInterface {
			skus[i] = sku.(string)
		}

		proxyGroupID, ok := config["proxy_group_id"].(string)
		if !ok || proxyGroupID == "" {
			return "", fmt.Errorf("local monitor requires 'proxy_group_id'")
		}

		monitorDelay := 2000
		if val, ok := config["monitor_delay"].(float64); ok && val > 0 {
			monitorDelay = int(val)
		}

		task.MonitorConfig = &storage.MonitorConfig{
			Mode:         "local",
			SKUs:         skus,
			ProxyGroupID: proxyGroupID,
			MonitorDelay: monitorDelay,
		}
	}

	// Save task
	if err := a.manager.GetTaskStorage().SaveTask(task); err != nil {
		return "", fmt.Errorf("failed to save task: %w", err)
	}

	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return task.ID, nil
}

// StartTask starts a task (performs cleanup & validation, then waits for stock)
func (a *App) StartTask(taskID string) error {
	if err := a.manager.StartTask(taskID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "task:status", map[string]interface{}{
		"taskID": taskID,
		"status": "waiting",
	})
	return nil
}

// StopTask stops a task
func (a *App) StopTask(taskID string) error {
	if err := a.manager.StopTask(taskID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "task:status", map[string]interface{}{
		"taskID": taskID,
		"status": "stopped",
	})
	return nil
}

// RestartTask stops a task (if running) then starts it fresh.
func (a *App) RestartTask(taskID string) error {
	if err := a.manager.RestartTask(taskID); err != nil {
		return err
	}
	runtime.EventsEmit(a.ctx, "task:status", map[string]interface{}{
		"taskID": taskID,
		"status": "waiting",
	})
	return nil
}

// ClearTaskCookies clears cookies from associated account
func (a *App) ClearTaskCookies(taskID string) error {
	return a.manager.ClearTaskCookies(taskID)
}

// UpdateTaskProfile links a different profile to a task
func (a *App) UpdateTaskProfile(taskID, profileID string) error {
	if err := a.manager.LinkProfileToTask(taskID, profileID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return nil
}

// UpdateTaskSKUList updates the allowed SKUs for a task
func (a *App) UpdateTaskSKUList(taskID string, skus []string) error {
	if err := a.manager.UpdateTaskSKUs(taskID, skus); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return nil
}

// UpdateTask updates account, profile, and SKUs for a task
func (a *App) UpdateTask(taskID, accountID, profileID string, allowedSKUs []string, quantity int, maxCheckoutAttempts int, stopAfterSuccess bool, fastMode bool, proxyGroupID string, stopOnATC bool, rateLimitRetryPerProxy int, rateLimitProxySwitches int, rateLimitProxyGroupID string, shapeBlockMaxRetries int, changeAddressOnSubmit bool, masterAddressProfileID string) error {
	err := a.manager.UpdateTask(taskID, accountID, profileID, allowedSKUs, quantity)
	if err != nil {
		return err
	}

	// Update max checkout attempts
	if err := a.manager.UpdateTaskMaxCheckoutAttempts(taskID, maxCheckoutAttempts); err != nil {
		return err
	}

	// Update stop after success flag
	if err := a.manager.UpdateTaskStopAfterSuccess(taskID, stopAfterSuccess); err != nil {
		return err
	}

	// Update fast mode flag
	if err := a.manager.UpdateTaskFastMode(taskID, fastMode); err != nil {
		return err
	}

	// Update proxy group (empty = localhost / direct)
	if err := a.manager.UpdateTaskProxyGroup(taskID, proxyGroupID); err != nil {
		return err
	}

	// Update stop-on-ATC flag
	if err := a.manager.UpdateTaskStopOnATC(taskID, stopOnATC); err != nil {
		return err
	}

	// Update 429 rate-limit retry configuration. 0 = unlimited; negative = use default.
	if rateLimitRetryPerProxy < 0 {
		rateLimitRetryPerProxy = 100
	}
	if rateLimitProxySwitches < 0 {
		rateLimitProxySwitches = 3
	}
	if err := a.manager.UpdateTaskRateLimitSettings(taskID, rateLimitRetryPerProxy, rateLimitProxySwitches, rateLimitProxyGroupID); err != nil {
		return err
	}

	// Update shape block max retries. 0 = unlimited; negative = use default (5).
	if shapeBlockMaxRetries < 0 {
		shapeBlockMaxRetries = 5
	}
	if err := a.manager.UpdateTaskShapeBlockMaxRetries(taskID, shapeBlockMaxRetries); err != nil {
		return err
	}

	// Update address redirect settings.
	if err := a.manager.UpdateTaskAddressRedirect(taskID, changeAddressOnSubmit, masterAddressProfileID); err != nil {
		return err
	}

	// Emit event to update frontend
	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return nil
}

// SetTaskType changes the task_type of a task (e.g. "checkout" ↔ "test_and_cancel").
func (a *App) SetTaskType(taskID, taskType string) error {
	if err := a.manager.SetTaskType(taskID, taskType); err != nil {
		return err
	}
	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return nil
}

// BulkUpdateTasks updates multiple tasks at once
func (a *App) BulkUpdateTasks(taskIDs []string, updates map[string]interface{}) error {
	if len(taskIDs) == 0 {
		return fmt.Errorf("no tasks selected")
	}

	successCount := 0
	errorCount := 0

	for _, taskID := range taskIDs {
		if err := a.manager.BulkUpdateTask(taskID, updates); err != nil {
			fmt.Printf("❌ Failed to update task %s: %v\n", taskID, err)
			errorCount++
		} else {
			successCount++
		}
	}

	// Emit event to update frontend
	runtime.EventsEmit(a.ctx, "tasks:updated", nil)

	if errorCount > 0 {
		return fmt.Errorf("updated %d tasks, failed %d", successCount, errorCount)
	}

	return nil
}

// BulkUpdateMonitorTasks updates monitor-specific fields on multiple monitor tasks.
func (a *App) BulkUpdateMonitorTasks(taskIDs []string, updates map[string]interface{}) error {
	if len(taskIDs) == 0 {
		return fmt.Errorf("no tasks selected")
	}

	successCount := 0
	errorCount := 0

	for _, taskID := range taskIDs {
		if err := a.manager.BulkUpdateMonitorTaskConfig(taskID, updates); err != nil {
			fmt.Printf("❌ Failed to update monitor task %s: %v\n", taskID, err)
			errorCount++
		} else {
			successCount++
		}
	}

	runtime.EventsEmit(a.ctx, "tasks:updated", nil)

	if errorCount > 0 {
		return fmt.Errorf("updated %d tasks, failed %d", successCount, errorCount)
	}
	return nil
}

// DeleteTask deletes a task
func (a *App) DeleteTask(taskID string) error {
	if taskID == "" {
		return fmt.Errorf("task ID is required")
	}

	// Call manager's DeleteTask method (will stop task if running)
	if err := a.manager.DeleteTask(taskID); err != nil {
		return err
	}

	// Emit update events
	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	runtime.EventsEmit(a.ctx, "task_groups:updated", nil)

	return nil
}

// ClearTaskData resets the preload state and checkout attempt counters for a task,
// forcing a full preload on the next start.
func (a *App) ClearTaskData(taskID string) error {
	if taskID == "" {
		return fmt.Errorf("task ID is required")
	}
	if err := a.manager.ClearTaskData(taskID); err != nil {
		return err
	}
	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return nil
}

// GetTaskLogs retrieves logs for a specific task
func (a *App) GetTaskLogs(taskID string) []string {
	logs := a.manager.GetTaskLogs(taskID)
	if logs == "" {
		return []string{}
	}
	// Split logs by newline to return array of log lines
	lines := []string{}
	for _, line := range strings.Split(logs, "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// StartAllTasks starts all tasks
func (a *App) StartAllTasks() error {
	if err := a.manager.StartAllTasks(); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return nil
}

// StopAllTasks stops all tasks
func (a *App) StopAllTasks() error {
	if err := a.manager.StopAllTasks(); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "tasks:updated", nil)
	return nil
}

// ===========================
// PROXY GROUP METHODS
// ===========================

// GetAllProxyGroups retrieves all proxy groups
func (a *App) GetAllProxyGroups() []*storage.ProxyGroup {
	if a.proxyGroupMgr == nil {
		return []*storage.ProxyGroup{}
	}
	return a.proxyGroupMgr.GetAll()
}

// CreateProxyGroup creates a new proxy group
func (a *App) CreateProxyGroup(name string) error {
	if a.proxyGroupMgr == nil {
		return fmt.Errorf("proxy group manager not initialized")
	}

	_, err := a.proxyGroupMgr.Create(name)
	if err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "proxy_groups:updated", nil)
	return nil
}

// AddProxyToGroup adds a proxy to a group
func (a *App) AddProxyToGroup(groupID, proxyString string) error {
	if a.proxyGroupMgr == nil {
		return fmt.Errorf("proxy group manager not initialized")
	}

	proxy, err := storage.ParseProxyString(proxyString)
	if err != nil {
		return err
	}

	if err := a.proxyGroupMgr.AddProxy(groupID, *proxy); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "proxy_groups:updated", nil)
	return nil
}

// BulkAddProxiesToGroup adds multiple proxies to a group from strings
func (a *App) BulkAddProxiesToGroup(groupID string, proxyStrings []string) error {
	if a.proxyGroupMgr == nil {
		return fmt.Errorf("proxy group manager not initialized")
	}

	proxies := make([]storage.Proxy, 0, len(proxyStrings))

	for _, proxyStr := range proxyStrings {
		proxy, err := storage.ParseProxyString(proxyStr)
		if err != nil {
			continue // Skip invalid (client-side already validated)
		}
		proxies = append(proxies, *proxy)
	}

	// Get existing proxies and append new ones
	group, err := a.proxyGroupMgr.Get(groupID)
	if err != nil {
		return err
	}

	allProxies := append(group.Proxies, proxies...)

	if err := a.proxyGroupMgr.SetProxies(groupID, allProxies); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "proxy_groups:updated", nil)
	return nil
}

// RemoveProxyFromGroup removes a proxy from a group
func (a *App) RemoveProxyFromGroup(groupID, host string, port int) error {
	if a.proxyGroupMgr == nil {
		return fmt.Errorf("proxy group manager not initialized")
	}

	if err := a.proxyGroupMgr.RemoveProxy(groupID, host, port); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "proxy_groups:updated", nil)
	return nil
}

// DeleteProxyGroup deletes a proxy group
func (a *App) DeleteProxyGroup(groupID string) error {
	if a.proxyGroupMgr == nil {
		return fmt.Errorf("proxy group manager not initialized")
	}

	if err := a.proxyGroupMgr.Delete(groupID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "proxy_groups:updated", nil)
	return nil
}

// ValidateProxyGroup validates all proxies in a proxy group
func (a *App) ValidateProxyGroup(groupID string) (map[string]interface{}, error) {
	if a.proxyGroupMgr == nil {
		return nil, fmt.Errorf("proxy group manager not initialized")
	}

	valid, invalid, err := a.proxyGroupMgr.ValidateProxyGroup(groupID)
	if err != nil {
		return nil, err
	}

	result := map[string]interface{}{
		"valid_count":     len(valid),
		"invalid_count":   len(invalid),
		"invalid_proxies": invalid,
	}

	return result, nil
}

// GetProxiesInGroup retrieves all proxies in a group
func (a *App) GetProxiesInGroup(groupID string) ([]storage.Proxy, error) {
	if a.proxyGroupMgr == nil {
		return nil, fmt.Errorf("proxy group manager not initialized")
	}

	return a.proxyGroupMgr.GetProxies(groupID)
}

// TestProxy tests connectivity through a proxy and returns TCP connect latency.
// Reports only the TCP connect time (1 RTT to proxy), matching Unknown Proxies methodology.
// The CONNECT handshake still runs to verify auth + destination reachability but is not timed.
func (a *App) TestProxy(host string, port int, username string, password string, testURL string) (map[string]interface{}, error) {
	proxyAddr := fmt.Sprintf("%s:%d", host, port)

	// Parse testURL to get the CONNECT target (e.g. "https://www.google.com" -> "www.google.com:443")
	parsed, err := url.Parse(testURL)
	if err != nil {
		return map[string]interface{}{"success": false, "error": "invalid test URL: " + err.Error()}, nil
	}
	targetHost := parsed.Hostname()
	if targetHost == "" {
		targetHost = testURL // bare hostname like "google.com"
	}
	targetPort := parsed.Port()
	if targetPort == "" {
		if parsed.Scheme == "http" {
			targetPort = "80"
		} else {
			targetPort = "443"
		}
	}
	targetAddr := targetHost + ":" + targetPort

	start := time.Now()

	// 1. TCP connect to proxy — this is the reported latency (matches Unknown Proxies methodology)
	conn, err := net.DialTimeout("tcp", proxyAddr, 10*time.Second)
	latency := time.Since(start).Milliseconds()

	if err != nil {
		return map[string]interface{}{"success": false, "error": "proxy connect failed: " + err.Error()}, nil
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))

	// 2. CONNECT handshake — verifies auth + destination reachability (not timed)
	connectReq := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n", targetAddr, targetAddr)
	if username != "" && password != "" {
		auth := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
		connectReq += "Proxy-Authorization: Basic " + auth + "\r\n"
	}
	connectReq += "\r\n"

	if _, err := conn.Write([]byte(connectReq)); err != nil {
		return map[string]interface{}{"success": false, "error": "write failed: " + err.Error()}, nil
	}

	// 3. Read CONNECT response status line
	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		return map[string]interface{}{"success": false, "error": "tunnel failed: " + err.Error()}, nil
	}

	// Parse "HTTP/1.1 200 Connection established"
	parts := strings.SplitN(strings.TrimSpace(statusLine), " ", 3)
	statusCode := 0
	if len(parts) >= 2 {
		fmt.Sscanf(parts[1], "%d", &statusCode)
	}

	success := statusCode >= 200 && statusCode < 300
	result := map[string]interface{}{
		"success":    success,
		"latency_ms": latency,
		"status":     statusCode,
	}
	if !success {
		result["error"] = fmt.Sprintf("proxy returned %s", strings.TrimSpace(statusLine))
	}

	return result, nil
}

// ===========================
// PROFILE GROUP METHODS
// ===========================

// GetAllProfileGroups retrieves all profile groups
func (a *App) GetAllProfileGroups() []*storage.ProfileGroup {
	if a.manager == nil || a.manager.ProfileGroupStorage == nil {
		return []*storage.ProfileGroup{}
	}
	return a.manager.ProfileGroupStorage.GetAll()
}

// CreateProfileGroup creates a new profile group
func (a *App) CreateProfileGroup(name string) error {
	if a.manager == nil || a.manager.ProfileGroupStorage == nil {
		return fmt.Errorf("profile group storage not initialized")
	}

	_, err := a.manager.ProfileGroupStorage.Create(name)
	if err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "profile_groups:updated", nil)
	return nil
}

// DeleteProfileGroup deletes a profile group
func (a *App) DeleteProfileGroup(groupID string) error {
	if a.manager == nil || a.manager.ProfileGroupStorage == nil {
		return fmt.Errorf("profile group storage not initialized")
	}

	if err := a.manager.ProfileGroupStorage.Delete(groupID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "profile_groups:updated", nil)
	return nil
}

// ImportAYCDProfiles imports profiles from an AYCD-format JSON string into a profile group.
// Returns the number of profiles successfully imported.
func (a *App) ImportAYCDProfiles(groupID, jsonContent string) (int, error) {
	type aycdAddress struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Phone    string `json:"phone"`
		Line1    string `json:"line1"`
		Line2    string `json:"line2"`
		PostCode string `json:"postCode"`
		City     string `json:"city"`
		Country  string `json:"country"`
		State    string `json:"state"`
	}
	type aycdPayment struct {
		NameOnCard   string `json:"nameOnCard"`
		CardType     string `json:"cardType"`
		CardNumber   string `json:"cardNumber"`
		CardExpMonth string `json:"cardExpMonth"`
		CardExpYear  string `json:"cardExpYear"`
		CardCvv      string `json:"cardCvv"`
	}
	type aycdProfile struct {
		Name            string      `json:"name"`
		BillingAddress  aycdAddress `json:"billingAddress"`
		ShippingAddress aycdAddress `json:"shippingAddress"`
		PaymentDetails  aycdPayment `json:"paymentDetails"`
	}

	var profiles []aycdProfile
	if err := json.Unmarshal([]byte(jsonContent), &profiles); err != nil {
		return 0, fmt.Errorf("invalid AYCD JSON: %w", err)
	}

	splitName := func(full string) (string, string) {
		parts := strings.SplitN(strings.TrimSpace(full), " ", 2)
		if len(parts) == 2 {
			return parts[0], parts[1]
		}
		return full, ""
	}

	stateAbbrev := map[string]string{
		"Alabama": "AL", "Alaska": "AK", "Arizona": "AZ", "Arkansas": "AR",
		"California": "CA", "Colorado": "CO", "Connecticut": "CT", "Delaware": "DE",
		"Florida": "FL", "Georgia": "GA", "Hawaii": "HI", "Idaho": "ID",
		"Illinois": "IL", "Indiana": "IN", "Iowa": "IA", "Kansas": "KS",
		"Kentucky": "KY", "Louisiana": "LA", "Maine": "ME", "Maryland": "MD",
		"Massachusetts": "MA", "Michigan": "MI", "Minnesota": "MN", "Mississippi": "MS",
		"Missouri": "MO", "Montana": "MT", "Nebraska": "NE", "Nevada": "NV",
		"New Hampshire": "NH", "New Jersey": "NJ", "New Mexico": "NM", "New York": "NY",
		"North Carolina": "NC", "North Dakota": "ND", "Ohio": "OH", "Oklahoma": "OK",
		"Oregon": "OR", "Pennsylvania": "PA", "Rhode Island": "RI", "South Carolina": "SC",
		"South Dakota": "SD", "Tennessee": "TN", "Texas": "TX", "Utah": "UT",
		"Vermont": "VT", "Virginia": "VA", "Washington": "WA", "West Virginia": "WV",
		"Wisconsin": "WI", "Wyoming": "WY", "District of Columbia": "DC",
	}
	toStateCode := func(state string) string {
		if len(state) == 2 {
			return strings.ToUpper(state)
		}
		if code, ok := stateAbbrev[state]; ok {
			return code
		}
		return state
	}

	// Preload existing profiles once so re-imports can upsert by name
	// (backfilling the Email field onto previously-imported AYCD profiles).
	existingProfiles, _ := a.manager.GetAllProfiles()
	existingByName := make(map[string]string, len(existingProfiles))
	for _, ep := range existingProfiles {
		existingByName[ep.Name] = ep.ID
	}

	imported := 0
	for _, p := range profiles {
		shipFirst, shipLast := splitName(p.ShippingAddress.Name)
		billFirst, billLast := splitName(p.BillingAddress.Name)

		// AYCD stores the account email on the shipping address. Fall back to
		// the billing address email if shipping is blank.
		email := strings.TrimSpace(p.ShippingAddress.Email)
		if email == "" {
			email = strings.TrimSpace(p.BillingAddress.Email)
		}

		profileData := map[string]string{
			"name":            p.Name,
			"email":           email,
			"ship_first_name": shipFirst,
			"ship_last_name":  shipLast,
			"ship_address1":   p.ShippingAddress.Line1,
			"ship_address2":   p.ShippingAddress.Line2,
			"ship_city":       p.ShippingAddress.City,
			"ship_state":      toStateCode(p.ShippingAddress.State),
			"ship_zip":        p.ShippingAddress.PostCode,
			"ship_phone":      p.ShippingAddress.Phone,
			"bill_first_name": billFirst,
			"bill_last_name":  billLast,
			"bill_address1":   p.BillingAddress.Line1,
			"bill_address2":   p.BillingAddress.Line2,
			"bill_city":       p.BillingAddress.City,
			"bill_state":      toStateCode(p.BillingAddress.State),
			"bill_zip":        p.BillingAddress.PostCode,
			"bill_phone":      p.BillingAddress.Phone,
			"card_number":     p.PaymentDetails.CardNumber,
			"card_name":       p.PaymentDetails.NameOnCard,
			"card_month":      p.PaymentDetails.CardExpMonth,
			"card_year":       p.PaymentDetails.CardExpYear,
			"card_cvv":        p.PaymentDetails.CardCvv,
			"card_type":       strings.ToLower(p.PaymentDetails.CardType),
		}

		var profileID string
		if existingID, ok := existingByName[p.Name]; ok {
			// Upsert: overwrite the existing profile so re-imports backfill fields
			// like Email without creating duplicates.
			if err := a.manager.UpdateProfile(existingID, profileData); err != nil {
				fmt.Printf("[Import] Failed to update profile '%s': %v\n", p.Name, err)
				continue
			}
			profileID = existingID
		} else {
			if err := a.manager.CreateProfile(profileData); err != nil {
				fmt.Printf("[Import] Failed to import profile '%s': %v\n", p.Name, err)
				continue
			}
			// Find the profile we just created by name (most recent match)
			allProfiles, _ := a.manager.GetAllProfiles()
			for i := len(allProfiles) - 1; i >= 0; i-- {
				if allProfiles[i].Name == p.Name {
					profileID = allProfiles[i].ID
					existingByName[p.Name] = profileID
					break
				}
			}
		}

		// Add to group if specified (idempotent — AddProfile should handle dupes)
		if groupID != "" && profileID != "" {
			_ = a.manager.ProfileGroupStorage.AddProfile(groupID, profileID)
		}

		imported++
	}

	runtime.EventsEmit(a.ctx, "profiles:updated", nil)
	runtime.EventsEmit(a.ctx, "profile_groups:updated", nil)
	return imported, nil
}

// BulkCreateAccounts imports accounts from a list of "email:password" lines.
// If groupID is non-empty, each newly created account is also added to that
// account group — so imports honor whichever group the user is viewing in the UI.
// Returns the number of accounts successfully created.
func (a *App) BulkCreateAccounts(lines string, groupID string) (int, error) {
	rows := strings.Split(strings.TrimSpace(lines), "\n")
	imported := 0
	for _, row := range rows {
		row = strings.TrimSpace(row)
		if row == "" {
			continue
		}
		parts := strings.SplitN(row, ":", 2)
		if len(parts) < 2 {
			fmt.Printf("[Import] Skipping invalid line (no colon): %s\n", row)
			continue
		}
		email := strings.TrimSpace(parts[0])
		password := strings.TrimSpace(parts[1])
		if email == "" {
			continue
		}

		accountID, err := a.manager.CreateAccountWithProxy(email, password, "localhost")
		if err != nil {
			fmt.Printf("[Import] Failed to create account '%s': %v\n", email, err)
			continue
		}
		if groupID != "" && a.manager.AccountGroupStorage != nil {
			if err := a.manager.AccountGroupStorage.AddAccount(groupID, accountID); err != nil {
				fmt.Printf("[Import] Created account '%s' but failed to add to group %s: %v\n", email, groupID, err)
			}
		}
		imported++
	}

	runtime.EventsEmit(a.ctx, "accounts:updated", nil)
	if groupID != "" {
		runtime.EventsEmit(a.ctx, "account_groups:updated", nil)
	}
	return imported, nil
}

// AddProfileToGroup adds a profile to a group
func (a *App) AddProfileToGroup(groupID, profileID string) error {
	if a.manager == nil || a.manager.ProfileGroupStorage == nil {
		return fmt.Errorf("profile group storage not initialized")
	}

	if err := a.manager.ProfileGroupStorage.AddProfile(groupID, profileID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "profile_groups:updated", nil)
	return nil
}

// RemoveProfileFromGroup removes a profile from a group
func (a *App) RemoveProfileFromGroup(groupID, profileID string) error {
	if a.manager == nil || a.manager.ProfileGroupStorage == nil {
		return fmt.Errorf("profile group storage not initialized")
	}

	if err := a.manager.ProfileGroupStorage.RemoveProfile(groupID, profileID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "profile_groups:updated", nil)
	return nil
}

// ===========================
// ACCOUNT GROUP METHODS
// ===========================

// GetAllAccountGroups retrieves all account groups
func (a *App) GetAllAccountGroups() []*storage.AccountGroup {
	if a.manager == nil || a.manager.AccountGroupStorage == nil {
		return []*storage.AccountGroup{}
	}
	return a.manager.AccountGroupStorage.GetAll()
}

// CreateAccountGroup creates a new account group
func (a *App) CreateAccountGroup(name string) error {
	if a.manager == nil || a.manager.AccountGroupStorage == nil {
		return fmt.Errorf("account group storage not initialized")
	}

	_, err := a.manager.AccountGroupStorage.Create(name)
	if err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "account_groups:updated", nil)
	return nil
}

// DeleteAccountGroup deletes an account group
func (a *App) DeleteAccountGroup(groupID string) error {
	if a.manager == nil || a.manager.AccountGroupStorage == nil {
		return fmt.Errorf("account group storage not initialized")
	}

	if err := a.manager.AccountGroupStorage.Delete(groupID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "account_groups:updated", nil)
	return nil
}

// AddAccountToGroup adds an account to a group
func (a *App) AddAccountToGroup(groupID, accountID string) error {
	if a.manager == nil || a.manager.AccountGroupStorage == nil {
		return fmt.Errorf("account group storage not initialized")
	}

	if err := a.manager.AccountGroupStorage.AddAccount(groupID, accountID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "account_groups:updated", nil)
	return nil
}

// RemoveAccountFromGroup removes an account from a group
func (a *App) RemoveAccountFromGroup(groupID, accountID string) error {
	if a.manager == nil || a.manager.AccountGroupStorage == nil {
		return fmt.Errorf("account group storage not initialized")
	}

	if err := a.manager.AccountGroupStorage.RemoveAccount(groupID, accountID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "account_groups:updated", nil)
	return nil
}

// ===========================
// TASK GROUP METHODS
// ===========================

// GetAllTaskGroups retrieves all task groups
func (a *App) GetAllTaskGroups() []*storage.TaskGroup {
	if a.manager == nil || a.manager.TaskGroupStorage == nil {
		return []*storage.TaskGroup{}
	}
	return a.manager.TaskGroupStorage.GetAll()
}

// CreateTaskGroup creates a new task group
func (a *App) CreateTaskGroup(name string) error {
	if a.manager == nil || a.manager.TaskGroupStorage == nil {
		return fmt.Errorf("task group storage not initialized")
	}

	_, err := a.manager.TaskGroupStorage.Create(name)
	if err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "task_groups:updated", nil)
	return nil
}

// DeleteTaskGroup deletes a task group
func (a *App) DeleteTaskGroup(groupID string) error {
	if a.manager == nil || a.manager.TaskGroupStorage == nil {
		return fmt.Errorf("task group storage not initialized")
	}

	if err := a.manager.TaskGroupStorage.Delete(groupID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "task_groups:updated", nil)
	return nil
}

// AddTaskToGroup adds a task to a group
func (a *App) AddTaskToGroup(groupID, taskID string) error {
	if a.manager == nil || a.manager.TaskGroupStorage == nil {
		return fmt.Errorf("task group storage not initialized")
	}

	if err := a.manager.TaskGroupStorage.AddTask(groupID, taskID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "task_groups:updated", nil)
	return nil
}

// RemoveTaskFromGroup removes a task from a group
func (a *App) RemoveTaskFromGroup(groupID, taskID string) error {
	if a.manager == nil || a.manager.TaskGroupStorage == nil {
		return fmt.Errorf("task group storage not initialized")
	}

	if err := a.manager.TaskGroupStorage.RemoveTask(groupID, taskID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "task_groups:updated", nil)
	return nil
}

// BulkMoveTasksToGroup removes each task from every group it currently belongs to,
// then adds all tasks to targetGroupID in one shot. Emits task_groups:updated once.
// Pass an empty targetGroupID to ungroup tasks without adding them anywhere.
func (a *App) BulkMoveTasksToGroup(targetGroupID string, taskIDs []string) error {
	if a.manager == nil || a.manager.TaskGroupStorage == nil {
		return fmt.Errorf("task group storage not initialized")
	}

	allGroups := a.manager.TaskGroupStorage.GetAll()

	for _, taskID := range taskIDs {
		for _, group := range allGroups {
			for _, gid := range group.TaskIDs {
				if gid == taskID {
					_ = a.manager.TaskGroupStorage.RemoveTask(group.ID, taskID)
					break
				}
			}
		}
		if targetGroupID != "" {
			if err := a.manager.TaskGroupStorage.AddTask(targetGroupID, taskID); err != nil {
				fmt.Printf("[BulkMoveTasksToGroup] failed to add task %s to group %s: %v\n", taskID, targetGroupID, err)
			}
		}
	}

	runtime.EventsEmit(a.ctx, "task_groups:updated", nil)
	return nil
}

// ===========================
// HARVESTER METHODS
// ===========================

// GetHarvesterConfigs returns configuration for all harvesters
func (a *App) GetHarvesterConfigs() []map[string]interface{} {
	settings := a.manager.GetBotSettings()

	return []map[string]interface{}{
		{
			"name":         "Go-Rod",
			"enabled":      settings.ActiveHarvester == "gorod",
			"proxyGroupID": settings.GoRodProxyGroupID,
		},
		{
			"name":         "ChromeDP",
			"enabled":      settings.ActiveHarvester == "chromedp",
			"proxyGroupID": settings.ChromeDPProxyGroupID,
		},
		{
			"name":         "Playwright",
			"enabled":      settings.ActiveHarvester == "playwright",
			"proxyGroupID": settings.PlaywrightProxyGroupID,
		},
		{
			"name":         "CDP",
			"enabled":      settings.ActiveHarvester == "cdp",
			"proxyGroupID": settings.CDPProxyGroupID,
		},
		{
			"name":         "Shape API",
			"enabled":      settings.ActiveHarvester == "api",
			"proxyGroupID": settings.ShapeAPIProxyGroupID,
			"apiKey":       settings.ShapeAPIKey,
		},
	}
}

// EnableHarvester enables a specific harvester (disables all others)
func (a *App) EnableHarvester(harvesterName, proxyGroupID string) error {
	// Check module permission BEFORE making any changes
	if harvesterName == "api" {
		if a.serverClient != nil && !a.serverClient.IsModuleEnabled("api_harvester") {
			return fmt.Errorf("API harvester module is not enabled for your license")
		}
	}

	settings := a.manager.GetBotSettings()

	// Stop any currently running harvester
	if settings.ActiveHarvester != "" && settings.ActiveHarvester != harvesterName {
		a.manager.StopHarvesters()
	}

	// Update settings
	settings.ActiveHarvester = harvesterName

	// SPECIAL CASE: API mode uses UseAPI boolean, not HarvesterEngine
	if harvesterName == "api" {
		settings.UseAPI = true
		// Don't set HarvesterEngine to "api" - leave it empty or at last value
		// HarvesterEngine is only for browser engines
		settings.ShapeAPIProxyGroupID = proxyGroupID
	} else {
		settings.UseAPI = false // Disable API mode when using browser harvesters
		settings.HarvesterEngine = harvesterName

		// Update proxy group for this harvester
		switch harvesterName {
		case "gorod":
			settings.GoRodProxyGroupID = proxyGroupID
		case "chromedp":
			settings.ChromeDPProxyGroupID = proxyGroupID
		case "playwright":
			settings.PlaywrightProxyGroupID = proxyGroupID
		case "cdp":
			settings.CDPProxyGroupID = proxyGroupID
		}
	}

	if err := a.manager.SaveBotSettings(settings.CheckoutQuantity, settings.MaxCheckoutAttempts); err != nil {
		return err
	}

	// Start the selected harvester
	if err := a.manager.StartHarvesters(); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "harvester:enabled", map[string]string{
		"harvester": harvesterName,
	})

	return nil
}

// DisableHarvester disables the current harvester
func (a *App) DisableHarvester() error {
	settings := a.manager.GetBotSettings()

	settings.ActiveHarvester = ""
	settings.UseAPI = false // Disable API mode

	if err := a.manager.StopHarvesters(); err != nil {
		return err
	}

	if err := a.manager.SaveBotSettings(settings.CheckoutQuantity, settings.MaxCheckoutAttempts); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "harvester:disabled", nil)
	return nil
}

// GetHarvesterStatus returns current harvester status
func (a *App) GetHarvesterStatus() map[string]interface{} {
	// Guard against calls before manager is initialized
	if a.manager == nil {
		return map[string]interface{}{
			"activeHarvester": "",
			"running":         false,
			"cookieCount":     0,
			"lastUpdate":      time.Now(),
		}
	}

	settings := a.manager.GetBotSettings()

	// Get cookie count from the cookie pool (where API harvester stores cookies)
	poolCount := 0
	if poolStats, err := a.manager.GetCookiePoolStats(); err == nil && poolStats != nil {
		poolCount = poolStats.Active
	}

	// Fall back to shapeCache count if pool is empty (legacy compat)
	if poolCount == 0 && a.shapeCache != nil {
		poolCount = a.shapeCache.Count()
	}

	result := map[string]interface{}{
		"activeHarvester":     settings.ActiveHarvester,
		"running":             settings.ActiveHarvester != "",
		"cookieCount":         poolCount,
		"lastUpdate":          time.Now(),
		"gatsbieProxyGroupId": settings.ShapeAPIProxyGroupID,
	}

	// Include API harvester stats if running
	if apiStats := a.manager.GetAPIHarvesterStats(); apiStats != nil {
		result["apiStats"] = apiStats
	}

	return result
}

// GetHarvesterLogs retrieves harvester logs
func (a *App) GetHarvesterLogs() []string {
	raw := a.manager.GetHarvesterLogs()
	if raw == "" {
		return []string{}
	}
	return strings.Split(raw, "\n")
}

// GetCleanupLogs retrieves rod profile cleanup logs
func (a *App) GetCleanupLogs() []string {
	raw := a.manager.GetCleanupLogs()
	if raw == "" {
		return []string{}
	}
	return strings.Split(raw, "\n")
}

// ===========================
// HARVESTER CONFIG METHODS (NEW)
// ===========================

// CreateHarvesterConfig creates a new harvester configuration
func (a *App) CreateHarvesterConfig(config storage.HarvesterConfig) (*storage.HarvesterConfig, error) {
	if a.harvesterConfigMgr == nil {
		return nil, fmt.Errorf("harvester config storage not initialized")
	}

	// Validate config
	if err := storage.ValidateHarvesterConfig(&config); err != nil {
		return nil, err
	}

	created, err := a.harvesterConfigMgr.Create(&config)
	if err != nil {
		return nil, err
	}

	runtime.EventsEmit(a.ctx, "harvester_configs:updated", nil)
	return created, nil
}

// GetAllHarvesterConfigs retrieves all harvester configurations
func (a *App) GetAllHarvesterConfigs() []*storage.HarvesterConfig {
	if a.harvesterConfigMgr == nil {
		return []*storage.HarvesterConfig{}
	}
	return a.harvesterConfigMgr.GetAll()
}

// GetHarvesterConfig retrieves a single harvester config by ID
func (a *App) GetHarvesterConfig(configID string) (*storage.HarvesterConfig, error) {
	if a.harvesterConfigMgr == nil {
		return nil, fmt.Errorf("harvester config storage not initialized")
	}
	return a.harvesterConfigMgr.Get(configID)
}

// UpdateHarvesterConfig updates an existing harvester configuration
func (a *App) UpdateHarvesterConfig(config storage.HarvesterConfig) error {
	if a.harvesterConfigMgr == nil {
		return fmt.Errorf("harvester config storage not initialized")
	}

	// Validate config
	if err := storage.ValidateHarvesterConfig(&config); err != nil {
		return err
	}

	if err := a.harvesterConfigMgr.Update(&config); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "harvester_configs:updated", nil)
	return nil
}

// DeleteHarvesterConfig deletes a harvester configuration
func (a *App) DeleteHarvesterConfig(configID string) error {
	if a.harvesterConfigMgr == nil {
		return fmt.Errorf("harvester config storage not initialized")
	}

	// Stop the harvester if it's running (try both types)
	if a.manager != nil {
		a.manager.StopHarvesterConfig(configID)
		a.manager.StopLoginHarvesterConfig(configID)
	}

	if err := a.harvesterConfigMgr.Delete(configID); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "harvester_configs:updated", nil)
	return nil
}

// GetHarvesterSettings returns global harvester settings
func (a *App) GetHarvesterSettings() map[string]interface{} {
	settings := a.manager.GetBotSettings()

	return map[string]interface{}{
		"maxCookies":               settings.MaxCookies,
		"cookieTtlSeconds":         settings.CookieTTLSeconds,
		"targetMonitor":            settings.TargetMonitor,
		"shapeApiHarvesterWorkers": settings.ShapeAPIHarvesterWorkers,
		"sidecarPoolSize":          settings.SidecarPoolSize,
	}
}

// SaveHarvesterSettings saves global harvester settings.
// maxCookies and cookieTtlSeconds have no upper bound — user sets them freely.
// shapeApiHarvesterWorkers is capped 1-10 because CC shape_cheap returns 500 at 7+
// concurrent (login flow's measured cap is 6, see internal/login/request_login.go:202).
// sidecarPoolSize is capped 1-20; applied on next app restart (sidecar init happens at startup).
func (a *App) SaveHarvesterSettings(maxCookies, cookieTtlSeconds, targetMonitor, shapeApiHarvesterWorkers, sidecarPoolSize int) error {
	settings := a.manager.GetBotSettings()

	if maxCookies < 1 {
		return fmt.Errorf("maxCookies must be >= 1")
	}
	if cookieTtlSeconds < 60 {
		return fmt.Errorf("cookieTtlSeconds must be >= 60 (1 minute)")
	}
	if targetMonitor < 0 {
		return fmt.Errorf("targetMonitor must be 0 (auto) or a positive monitor number")
	}
	if shapeApiHarvesterWorkers < 1 || shapeApiHarvesterWorkers > 10 {
		return fmt.Errorf("shapeApiHarvesterWorkers must be between 1 and 10 (CC shape_cheap fails at 7+, ceiling 10 leaves headroom)")
	}
	if sidecarPoolSize < 1 || sidecarPoolSize > 20 {
		return fmt.Errorf("sidecarPoolSize must be between 1 and 20")
	}

	settings.MaxCookies = maxCookies
	settings.CookieTTLSeconds = cookieTtlSeconds
	settings.TargetMonitor = targetMonitor
	settings.ShapeAPIHarvesterWorkers = shapeApiHarvesterWorkers
	settings.SidecarPoolSize = sidecarPoolSize

	if err := a.manager.SaveBotSettings(settings.CheckoutQuantity, settings.MaxCheckoutAttempts); err != nil {
		return err
	}

	runtime.EventsEmit(a.ctx, "harvester_settings:updated", nil)
	return nil
}

// GetAvailableMonitors returns list of available monitors
func (a *App) GetAvailableMonitors() []map[string]interface{} {
	screens, err := runtime.ScreenGetAll(a.ctx)
	if err != nil {
		fmt.Printf("Failed to get screens: %v\n", err)
		return []map[string]interface{}{}
	}

	monitors := make([]map[string]interface{}, len(screens))
	for i, screen := range screens {
		name := fmt.Sprintf("Monitor %d", i+1)
		if screen.IsPrimary {
			name += " (Primary)"
		}
		monitors[i] = map[string]interface{}{
			"id":        i + 1,
			"name":      name,
			"width":     screen.Size.Width,
			"height":    screen.Size.Height,
			"isPrimary": screen.IsPrimary,
		}
	}

	return monitors
}

// StartHarvesterConfig starts a specific harvester configuration
func (a *App) StartHarvesterConfig(configID string) error {
	if a.manager == nil {
		return fmt.Errorf("manager not initialized")
	}

	// Get the config
	config, err := a.harvesterConfigMgr.Get(configID)
	if err != nil {
		return err
	}

	// Route by config type
	if config.Type == "login" {
		if err := a.manager.StartLoginHarvesterConfig(config); err != nil {
			return err
		}
	} else if config.Type == "shape2" {
		if err := a.manager.StartShape2HarvesterConfig(config); err != nil {
			return err
		}
	} else if config.Type == "shape3" {
		if err := a.manager.StartShape3HarvesterConfig(config); err != nil {
			return err
		}
	} else {
		if err := a.manager.StartHarvesterConfig(config); err != nil {
			return err
		}
	}

	runtime.EventsEmit(a.ctx, "harvester:started", map[string]string{
		"configId": configID,
		"name":     config.Name,
	})

	return nil
}

// StopHarvesterConfig stops a specific harvester configuration
func (a *App) StopHarvesterConfig(configID string) error {
	if a.manager == nil {
		return fmt.Errorf("manager not initialized")
	}

	// Determine type from config; if config was deleted, try both
	config, err := a.harvesterConfigMgr.Get(configID)
	if err == nil && config.Type == "login" {
		if err := a.manager.StopLoginHarvesterConfig(configID); err != nil {
			return err
		}
	} else if err == nil && config.Type == "shape2" {
		if err := a.manager.StopShape2HarvesterConfig(configID); err != nil {
			return err
		}
	} else if err == nil && config.Type == "shape3" {
		if err := a.manager.StopShape3HarvesterConfig(configID); err != nil {
			return err
		}
	} else if err == nil {
		if err := a.manager.StopHarvesterConfig(configID); err != nil {
			return err
		}
	} else {
		// Config deleted — try all types
		a.manager.StopHarvesterConfig(configID)
		a.manager.StopLoginHarvesterConfig(configID)
		a.manager.StopShape2HarvesterConfig(configID)
		a.manager.StopShape3HarvesterConfig(configID)
	}

	runtime.EventsEmit(a.ctx, "harvester:stopped", map[string]string{
		"configId": configID,
	})

	return nil
}

// GetRunningHarvesters returns list of running harvester config IDs
func (a *App) GetRunningHarvesters() []string {
	if a.manager == nil {
		return []string{}
	}
	return a.manager.GetRunningHarvesterConfigs()
}

// StartLoginShapeHarvester starts the global login Shape harvest worker.
// proxyGroupID selects which proxy group to use (empty = no proxies).
// workerCount is clamped to [1,10].
func (a *App) StartLoginShapeHarvester(workerCount int, proxyGroupID string) error {
	if a.manager == nil {
		return fmt.Errorf("manager not initialized")
	}
	var proxyStrings []string
	if proxyGroupID != "" && a.manager.ProxyGroupStorage != nil {
		if group, err := a.manager.ProxyGroupStorage.Get(proxyGroupID); err == nil {
			for _, p := range group.Proxies {
				proxyStrings = append(proxyStrings, fmt.Sprintf("%s:%d:%s:%s",
					p.Host, p.Port, p.Username, p.Password))
			}
		}
	}
	return a.manager.StartLoginShapeHarvester(workerCount, proxyStrings)
}

// StopLoginShapeHarvester stops the global login Shape harvest worker.
func (a *App) StopLoginShapeHarvester() {
	if a.manager != nil {
		a.manager.StopLoginShapeHarvester()
	}
}

// GetLoginShapeStatus returns the token count and whether the harvester is running.
func (a *App) GetLoginShapeStatus() map[string]interface{} {
	if a.manager == nil {
		return map[string]interface{}{"running": false, "tokenCount": 0}
	}
	return map[string]interface{}{
		"running":    a.manager.LoginShapeHarvesterRunning(),
		"tokenCount": a.manager.GetLoginShapeTokenCount(),
	}
}

// ===========================
// SETTINGS METHODS
// ===========================

// GetBotSettings retrieves current bot settings
func (a *App) GetBotSettings() (*storage.BotSettings, error) {
	return a.manager.GetBotSettings(), nil
}

// SaveBotSettings saves bot settings
func (a *App) SaveBotSettings(settings storage.BotSettings) error {
	return a.manager.SaveFullBotSettings(&settings)
}

// GetWebhookConfig retrieves webhook configuration
func (a *App) GetWebhookConfig() (*storage.WebhookConfig, error) {
	return a.manager.GetWebhookConfig()
}

// SaveWebhook saves webhook URL and enabled status
func (a *App) SaveWebhook(url string, enabled bool) error {
	return a.manager.SaveWebhook(url, enabled)
}

// TestWebhook tests webhook by sending a test message
func (a *App) TestWebhook(url string) error {
	return a.manager.TestWebhook(url)
}

// GetRedisStatus returns Redis connection status
func (a *App) GetRedisStatus() map[string]interface{} {
	// TODO: Implement IsRedisConnected in GUIManager
	// For now, assume not connected
	return map[string]interface{}{
		"connected": false,
		"address":   "127.0.0.1:6379",
	}
}

// ===========================
// DASHBOARD METHODS
// ===========================

// GetDashboardStats returns dashboard statistics
func (a *App) GetDashboardStats() map[string]interface{} {
	tasks, _ := a.manager.GetAllTasks()

	active, waiting, running := 0, 0, 0
	for _, task := range tasks {
		switch task.Status {
		case "waiting":
			waiting++
			active++
		case "running":
			running++
			active++
		}
	}

	// Calculate total checkouts from task attempts
	totalCheckouts := 0
	for _, task := range tasks {
		for _, count := range task.CheckoutAttempts {
			totalCheckouts += count
		}
	}

	return map[string]interface{}{
		"activeTasks":    active,
		"waitingTasks":   waiting,
		"runningTasks":   running,
		"totalCheckouts": totalCheckouts,
		"failedTasks":    0,
		"pendingAlerts":  0,
	}
}

// GetGlobalLogs retrieves global bot logs
func (a *App) GetGlobalLogs() []string {
	logs := a.manager.GetGlobalLogs()
	if logs == "" {
		return []string{}
	}
	// Return as single string since GetGlobalLogs returns string
	return []string{logs}
}

// ===========================
// TOOLS METHODS
// ===========================

// ForcePingSKU manually triggers a stock alert for testing
// Supports multi-cart: ["sku1", "sku2"] triggers a single multi-cart checkout for all SKUs
func (a *App) ForcePingSKU(tcins []string) error {
	if len(tcins) == 0 {
		return fmt.Errorf("no SKUs provided")
	}

	if len(tcins) == 1 {
		// Single SKU - publish individual alert (existing behavior)
		alert := storage.StockAlert{
			SKU:       tcins[0],
			TCIN:      tcins[0],
			Title:     "Force Ping Item",
			Available: true,
			Timestamp: time.Now(),
			Source:    "force_ping",
		}
		a.alertManager.PublishAlert(alert)
		fmt.Printf("[Force Ping] Published alert for SKU %s to AlertManager\n", tcins[0])
	} else {
		// Multi-cart - publish single alert with all TCINs grouped
		productNames := make([]string, len(tcins))
		for i, tcin := range tcins {
			productNames[i] = fmt.Sprintf("Force Ping Item %d (%s)", i+1, tcin)
		}

		alert := storage.StockAlert{
			SKU:            tcins[0],
			TCIN:           tcins[0],
			Title:          fmt.Sprintf("Force Ping Multi-Cart (%d items)", len(tcins)),
			Available:      true,
			Timestamp:      time.Now(),
			Source:         "force_ping",
			MultiCartTCINs: tcins,
			MultiCartNames: productNames,
		}
		a.alertManager.PublishAlert(alert)
		fmt.Printf("[Force Ping] Published multi-cart alert for %d SKUs: %s\n",
			len(tcins), strings.Join(tcins, " + "))
	}

	fmt.Printf("   Each task will use its own configured quantity\n")
	return nil
}

// LaunchStealthTest runs the automated stealth test suite that checks for
// fingerprint leaks and automation detection flags.
// browserPath: path to browser exe (empty = default Rod browser)
// proxyAddr: host:port:user:pass or host:port (empty = no proxy)
func (a *App) LaunchStealthTest(browserPath, proxyAddr string) error {
	settings := a.manager.GetBotSettings()
	failCount, err := controller.RunStealthTestSuite(
		browserPath, proxyAddr,
		settings.UseExperimentalFingerprints,
		settings.UseMinimalStealth,
		a.exeDir,
		false,
	)
	if err != nil {
		return err
	}
	if failCount > 0 {
		return fmt.Errorf("stealth test suite: %d check(s) failed", failCount)
	}
	return nil
}

// SelectBrowserExecutable opens a file dialog for selecting a browser executable
func (a *App) SelectBrowserExecutable() (string, error) {
	selection, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select Browser Executable",
		Filters: []runtime.FileFilter{
			{
				DisplayName: "Executable Files (*.exe)",
				Pattern:     "*.exe",
			},
			{
				DisplayName: "All Files (*.*)",
				Pattern:     "*.*",
			},
		},
	})
	if err != nil {
		return "", err
	}
	return selection, nil
}

// CleanTempFolder performs immediate cleanup and returns stats
func (a *App) CleanTempFolder() map[string]interface{} {
	rodPath := filepath.Join(os.TempDir(), "rod", "user-data")

	entries, err := os.ReadDir(rodPath)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]interface{}{
				"status":  "empty",
				"message": "No rod profiles found - temp folder is already clean",
			}
		}
		return map[string]interface{}{
			"status":  "error",
			"message": fmt.Sprintf("Failed to read temp folder: %v", err),
		}
	}

	// Count only directories
	dirCount := 0
	for _, entry := range entries {
		if entry.IsDir() {
			dirCount++
		}
	}

	if dirCount == 0 {
		return map[string]interface{}{
			"status":  "empty",
			"message": "No rod profiles found - temp folder is already clean",
		}
	}

	// Return initial stats, actual cleanup happens async with progress events
	return map[string]interface{}{
		"status":  "started",
		"total":   dirCount,
		"message": fmt.Sprintf("Found %d profiles to clean", dirCount),
	}
}

// CleanTempFolderAsync performs cleanup with progress events
func (a *App) CleanTempFolderAsync() {
	rodPath := filepath.Join(os.TempDir(), "rod", "user-data")
	entries, err := os.ReadDir(rodPath)
	if err != nil {
		runtime.EventsEmit(a.ctx, "cleanup:complete", map[string]interface{}{
			"cleaned": 0,
			"skipped": 0,
			"message": "Failed to read temp folder",
		})
		return
	}

	// Filter to only directories
	var dirs []os.DirEntry
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, entry)
		}
	}

	total := len(dirs)
	cleaned := 0
	skipped := 0

	for i, entry := range dirs {
		profilePath := filepath.Join(rodPath, entry.Name())
		if err := os.RemoveAll(profilePath); err != nil {
			skipped++
		} else {
			cleaned++
		}

		// Emit progress event
		runtime.EventsEmit(a.ctx, "cleanup:progress", map[string]interface{}{
			"current": i + 1,
			"total":   total,
			"cleaned": cleaned,
			"skipped": skipped,
		})
	}

	// Emit completion event
	runtime.EventsEmit(a.ctx, "cleanup:complete", map[string]interface{}{
		"cleaned": cleaned,
		"skipped": skipped,
		"message": fmt.Sprintf("Cleaned %d profiles, skipped %d (in use)", cleaned, skipped),
	})
}

// FlushCookiePool removes all cookies from the pool and returns status.
func (a *App) FlushCookiePool() map[string]interface{} {
	count, err := a.manager.FlushCookiePool()
	if err != nil {
		return map[string]interface{}{"success": false, "error": err.Error(), "count": 0}
	}
	fmt.Printf("🗑️  Flushed %d cookies from pool\n", count)
	return map[string]interface{}{"success": true, "count": count}
}

// ============================================================================
// IMAP ACCOUNT MANAGEMENT
// ============================================================================

// imapProviderPresets maps provider names to host:port defaults
var imapProviderPresets = map[string][2]interface{}{
	"gmail":  {"imap.gmail.com", 993},
	"icloud": {"imap.mail.me.com", 993},
	"yahoo":  {"imap.mail.yahoo.com", 993},
}

// GetIMAPAccounts returns all configured IMAP accounts
func (a *App) GetIMAPAccounts() []storage.IMAPAccount {
	if a.imapStorage == nil {
		return []storage.IMAPAccount{}
	}
	accounts, err := a.imapStorage.LoadAccounts()
	if err != nil {
		fmt.Printf("[IMAP] Failed to load accounts: %v\n", err)
		return []storage.IMAPAccount{}
	}
	return accounts
}

// AddIMAPAccount adds a new IMAP account, tests the connection, and returns it
func (a *App) AddIMAPAccount(provider, email, password, host string, port int) (*storage.IMAPAccount, error) {
	if a.imapStorage == nil || a.imapSearcher == nil {
		return nil, fmt.Errorf("IMAP system not initialized")
	}

	// Resolve host/port from provider preset
	if provider != "custom" {
		if preset, ok := imapProviderPresets[provider]; ok {
			host = preset[0].(string)
			port = preset[1].(int)
		}
	}

	if host == "" || port == 0 {
		return nil, fmt.Errorf("IMAP host and port are required")
	}
	if email == "" || password == "" {
		return nil, fmt.Errorf("email and password are required")
	}

	account := storage.IMAPAccount{
		Email:    email,
		Password: password,
		Host:     host,
		Port:     port,
		Provider: provider,
		Enabled:  true,
		Status:   "untested",
	}

	// Test connection
	err := a.imapSearcher.TestConnection(account)
	if err != nil {
		account.Status = "error"
		account.LastError = err.Error()
	} else {
		account.Status = "connected"
		account.LastError = ""
	}
	account.LastChecked = time.Now()

	// Save regardless of test result (user can see the error)
	if err := a.imapStorage.AddAccount(account); err != nil {
		return nil, fmt.Errorf("failed to save IMAP account: %w", err)
	}

	// Reload to get the account with its generated ID
	accounts, _ := a.imapStorage.LoadAccounts()
	if len(accounts) > 0 {
		latest := accounts[len(accounts)-1]
		return &latest, nil
	}

	return &account, nil
}

// RemoveIMAPAccount removes an IMAP account by ID
func (a *App) RemoveIMAPAccount(id string) error {
	if a.imapStorage == nil {
		return fmt.Errorf("IMAP system not initialized")
	}
	return a.imapStorage.RemoveAccount(id)
}

// TestIMAPAccount tests an IMAP account's connection and returns (success, errorMessage)
func (a *App) TestIMAPAccount(id string) (bool, string) {
	if a.imapStorage == nil || a.imapSearcher == nil {
		return false, "IMAP system not initialized"
	}

	account, err := a.imapStorage.GetAccount(id)
	if err != nil {
		return false, err.Error()
	}

	testErr := a.imapSearcher.TestConnection(*account)
	if testErr != nil {
		account.Status = "error"
		account.LastError = testErr.Error()
	} else {
		account.Status = "connected"
		account.LastError = ""
	}
	account.LastChecked = time.Now()
	a.imapStorage.UpdateAccount(*account)

	if testErr != nil {
		return false, testErr.Error()
	}
	return true, ""
}

// ToggleIMAPAccount enables or disables an IMAP account
func (a *App) ToggleIMAPAccount(id string, enabled bool) error {
	if a.imapStorage == nil {
		return fmt.Errorf("IMAP system not initialized")
	}
	return a.imapStorage.ToggleAccount(id, enabled)
}

// ImportIMAPAccounts imports multiple IMAP accounts from email:password lines
func (a *App) ImportIMAPAccounts(provider, lines string) []map[string]interface{} {
	if a.imapStorage == nil || a.imapSearcher == nil {
		return []map[string]interface{}{{"email": "", "success": false, "error": "IMAP system not initialized"}}
	}

	// Resolve host/port from provider
	host := ""
	port := 993
	if provider != "custom" {
		if preset, ok := imapProviderPresets[provider]; ok {
			host = preset[0].(string)
			port = preset[1].(int)
		}
	}

	var results []map[string]interface{}
	lineList := strings.Split(strings.TrimSpace(lines), "\n")

	for _, line := range lineList {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			results = append(results, map[string]interface{}{
				"email":   line,
				"success": false,
				"error":   "invalid format (expected email:password)",
			})
			continue
		}

		email := strings.TrimSpace(parts[0])
		password := strings.TrimSpace(parts[1])

		account := storage.IMAPAccount{
			Email:    email,
			Password: password,
			Host:     host,
			Port:     port,
			Provider: provider,
			Enabled:  true,
			Status:   "untested",
		}

		// Test connection
		testErr := a.imapSearcher.TestConnection(account)
		if testErr != nil {
			account.Status = "error"
			account.LastError = testErr.Error()
		} else {
			account.Status = "connected"
			account.LastError = ""
		}
		account.LastChecked = time.Now()

		saveErr := a.imapStorage.AddAccount(account)
		if saveErr != nil {
			results = append(results, map[string]interface{}{
				"email":   email,
				"success": false,
				"error":   saveErr.Error(),
			})
		} else {
			results = append(results, map[string]interface{}{
				"email":   email,
				"success": testErr == nil,
				"error": func() string {
					if testErr != nil {
						return testErr.Error()
					}
					return ""
				}(),
			})
		}
	}

	return results
}

// StartATCSimulation enables the ATC retry simulation. Tasks started after this call
// will have a response interceptor that injects synthetic 429/401 errors in the
// configured sequence before letting a real Target request through.
func (a *App) StartATCSimulation(dcoPhase1, shapeBlocks, dcoPhase2 int) error {
	if a.manager == nil {
		return fmt.Errorf("manager not initialized")
	}
	return a.manager.StartATCSimulation(dcoPhase1, shapeBlocks, dcoPhase2)
}

// StopATCSimulation disables the ATC retry simulation immediately.
// Workers that had the interceptor attached stop injecting on their next call.
func (a *App) StopATCSimulation() {
	if a.manager != nil {
		a.manager.StopATCSimulation()
	}
}

// GetATCSimStatus returns the current simulation state for the GUI.
func (a *App) GetATCSimStatus() map[string]interface{} {
	if a.manager == nil {
		return map[string]interface{}{"enabled": false, "total_injected": 0}
	}
	return a.manager.GetATCSimStatus()
}
