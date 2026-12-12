package controller

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"go.uber.org/zap"

	internalcleanup "eclipse-gui/internal/cleanup"
	"eclipse-gui/internal/cookies"
	"eclipse-gui/internal/embedded"
	"eclipse-gui/internal/harvester"
	"eclipse-gui/internal/logger"
	"eclipse-gui/internal/login"
	"eclipse-gui/internal/shape"
	"eclipse-gui/internal/proxy"
	"eclipse-gui/internal/screen"
	"eclipse-gui/internal/server"
	"eclipse-gui/internal/setup"
	"eclipse-gui/internal/storage"
	"eclipse-gui/internal/validator"
	"eclipse-gui/internal/webhook"
	"eclipse-gui/internal/worker"
	"eclipse/pkg/cleanup"
	"eclipse/pkg/monitor"
)

const (
	API_KEY = "YOUR_API_KEY_HERE"
)

type GUIManager struct {
	taskStorage         *storage.TaskStorage
	accountStorage      *storage.AccountStorage      // NEW - Account management
	profileStorage      *storage.ProfileStorage      // NEW - Profile management
	webhookStorage      *storage.WebhookStorage
	settingsStorage     *storage.BotSettingsStorage
	ProfileGroupStorage *storage.ProfileGroupStorage // Profile group management (exported)
	AccountGroupStorage *storage.AccountGroupStorage // Account group management (exported)
	TaskGroupStorage    *storage.TaskGroupStorage    // Task group management (exported)
	ProxyGroupStorage   *storage.ProxyGroupStorage   // Proxy group management (exported)
	botSettings         *storage.BotSettings
	accountSetup        *setup.AccountSetup
	profileSetup        *setup.ProfileSetup
	profileValidator    *validator.ProfileValidator  // Profile validation and sync
	cookiePool          cookies.CookiePoolInterface  // File-based cookie pool (JSON file)
	proxyManager        *proxy.ProxyManager          // Proxy rotation manager with cooldown
	serverClient        *server.ServerClient         // Server connection for remote alerts
	projectRoot         string // Deprecated: use dataDir instead
	dataDir             string // Where user data lives (config/, data/, logs/)
	exeDir              string // Where the executable lives (for harvester binaries)
	// Shape API config distributed from server (no local config)
	mu                  sync.RWMutex                 // Protect concurrent access

	// Task management
	tasksRunning   bool
	tasksWg        sync.WaitGroup
	taskContexts   map[string]context.CancelFunc // Per-task context tracking (taskID -> cancel function)
	taskContextsMu sync.RWMutex                  // Protects taskContexts map

	// Harvester management
	harvesterCmds    []*exec.Cmd       // Track all harvester processes (legacy mode)
	harvesterStatus  string            // "stopped" or "running"
	harvesterLogs    []string          // Store recent logs (max 1000 lines)
	logsMutex        sync.RWMutex      // Protect log access
	lastHarvestTimes map[int]time.Time // Track last successful harvest per harvester ID
	harvesterMutex   sync.RWMutex      // Protect harvest time access
	watchdogStopChan    chan bool // Signal to stop watchdog goroutine
	fileWatcherRunning  bool      // Track if harvest file watcher is running
	cleanupWorkerStop   chan bool // Signal to stop cookie cleanup worker
	cleanupWorkerActive bool      // Track if cleanup worker is running
	rodCleanupStop      chan bool // Signal to stop rod cleanup worker
	rodCleanupActive    bool      // Track if rod cleanup worker is running
	rodCleanupCancel    context.CancelFunc // Cancel pending rod cleanup goroutine
	profileCleaner      *internalcleanup.ProfileCleaner // Periodic profile cleanup service

	// Serializes concurrent token refresh calls so simultaneous task starts
	// don't all hammer /client_tokens from the same IP at the same instant.
	tokenRefreshMu sync.Mutex

	// API harvester (background ClearCaptcha loop)
	apiHarvester *APIHarvester

	// NEW: Per-config harvester tracking
	runningConfigs      map[string][]*exec.Cmd // configID -> list of processes
	runningConfigsMutex sync.RWMutex           // Protect runningConfigs map

	// Task logging
	taskLogs      map[string][]string           // taskID -> []log lines (max 500 per task)
	taskLoggers   map[string]*logger.TaskLogger // taskID -> task logger (persistent file logging)
	taskLogsMutex sync.RWMutex                  // Protect task log access

	// Cleanup logging (for Harvesters page)
	cleanupLogs      []string     // Store recent cleanup events (max 500 lines)
	cleanupLogsMutex sync.RWMutex // Protect cleanup log access

	// Global logging (for Dashboard)
	globalLogs      []string     // Store recent global events (max 1000 lines)
	globalLogsMutex sync.RWMutex // Protect global log access

	// File logging
	logFile  *os.File   // Log file handle for persistent logging
	logMutex sync.Mutex // Mutex for thread-safe file writes

	// Alert management (for monitor tasks)
	alertManager        *storage.AlertManager
	alertListenerActive bool
	alertListenerCancel context.CancelFunc
	alertListenerMutex  sync.RWMutex

	// Wails context for event emission
	ctx context.Context

	// Module permission enforcement - track which module each running task belongs to
	runningTaskModules   map[string]string // taskID -> module name
	runningTaskModulesMu sync.RWMutex

	// OTP login manager for request-based login
	otpLoginManager *login.OTPLoginManager

	// Request-based login manager (ClearCaptcha-backed HTTP flow)
	requestLoginManager *login.RequestLoginManager

	// Local shape sidecar (set by app after startup; nil if unavailable)
	shapeSidecar *shape.Sidecar

	// Browser-based OTP login sessions (accountID -> live browser)
	otpBrowserSessions   map[string]*otpBrowserSession
	otpBrowserSessionsMu sync.Mutex

	// Login harvester configs (captures Shape headers from login page context)
	runningLoginConfigs map[string]*LoginHarvester

	// Shape 2 ATC harvester configs (captures Shape headers from Add-to-Cart flow)
	runningShape2Configs map[string]*Shape2ATCHarvester

	// Shape 3 ATC harvester configs (Camoufox Firefox sidecar, one process per config)
	runningShape3Configs map[string]*exec.Cmd
	shape3JobHandles     map[string]uintptr // Windows Job Object handles, one per config

	// Login Shape harvester (Python Camoufox sidecar — global, not per-config)
	// Produces loginshape_h*.json files; pool feeds request_login.go getShape().
	loginShapePool      *login.LoginShapePool
	loginShapeCmd       *exec.Cmd
	loginShapeJobHandle uintptr // Windows Job Object handle for loginShapeCmd
	loginShapeMu        sync.Mutex

	// OOS-abort signaling for in-flight checkout tasks.
	// When a monitor reports a TCIN as OOS for 10+ continuous seconds, the abort
	// channel for every task currently checking out that TCIN is closed. The worker
	// detects the close at the next retry-loop boundary and returns ErrOOSAbort,
	// causing the manager to reset the task to waiting cleanly.
	oosAbortMu          sync.RWMutex
	activeCheckoutTCIN  map[string]string        // taskID → TCIN being checked out right now
	activeCheckoutAborts map[string]chan struct{} // taskID → channel closed on OOS abort

	// oosSince tracks when each TCIN first went OOS in the current monitor cycle.
	// Cleared on [INSTOCK]; enforces the 10-second persistence window before abort.
	oosSinceMu sync.Mutex
	oosSince   map[string]time.Time // TCIN → first OOS signal time

	// ATC retry simulation — injects synthetic 429/401 responses into the checkout
	// retry path so the logic can be exercised without a live drop. nil = disabled.
	simConfig *worker.ATCSimConfig
	simMu     sync.Mutex
}

// ensureDataDirectories creates all required data directories
func ensureDataDirectories(baseDir string) error {
	requiredDirs := []string{
		filepath.Join(baseDir, "data"),
		filepath.Join(baseDir, "data", "accounts"),
		filepath.Join(baseDir, "data", "profiles"),
		filepath.Join(baseDir, "data", "tasks"),
		filepath.Join(baseDir, "data", "proxies"),
		filepath.Join(baseDir, "data", "proxy_groups"),
		filepath.Join(baseDir, "data", "profile_groups"),
		filepath.Join(baseDir, "data", "account_groups"),
		filepath.Join(baseDir, "data", "task_groups"),
		filepath.Join(baseDir, "data", "harvester_configs"),
		filepath.Join(baseDir, "data", "temp"),
		filepath.Join(baseDir, "data", "cookies"),
		filepath.Join(baseDir, "logs"),
		filepath.Join(baseDir, "logs", "checkout"),
		filepath.Join(baseDir, "config"),
	}

	for _, dir := range requiredDirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
	}

	return nil
}

// NewGUIManager initializes the GUI manager with connections to storage and Redis
// dataDir is where user data lives (config/, data/, logs/)
// exeDir is where the executable lives (for harvester binaries, etc.)
func NewGUIManager(dataDir string, exeDir string) (*GUIManager, error) {
	// Ensure all data directories exist BEFORE initializing storage
	if err := ensureDataDirectories(dataDir); err != nil {
		return nil, fmt.Errorf("failed to initialize data directories: %w", err)
	}

	// Initialize storage managers (required) — all use dataDir
	taskStorage, err := storage.NewTaskStorage(dataDir)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize task storage: %w", err)
	}

	// Initialize account storage
	accountStorage, err := storage.NewAccountStorage(dataDir)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize account storage: %w", err)
	}

	// Initialize profile storage
	profileStorage, err := storage.NewProfileStorage(dataDir)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize profile storage: %w", err)
	}

	webhookStorage, err := storage.NewWebhookStorage(dataDir)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize webhook storage: %w", err)
	}

	settingsStorage, err := storage.NewBotSettingsStorage(dataDir)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize settings storage: %w", err)
	}

	// Initialize group storage layers
	profileGroupStorage, err := storage.NewProfileGroupStorage(dataDir)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize profile group storage: %w", err)
	}

	accountGroupStorage, err := storage.NewAccountGroupStorage(dataDir)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize account group storage: %w", err)
	}

	taskGroupStorage, err := storage.NewTaskGroupStorage(dataDir)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize task group storage: %w", err)
	}

	proxyGroupStorage, err := storage.NewProxyGroupStorage(filepath.Join(dataDir, "data"))
	if err != nil {
		return nil, fmt.Errorf("failed to initialize proxy group storage: %w", err)
	}

	// Load bot settings (creates default if missing)
	botSettings, err := settingsStorage.LoadSettings()
	if err != nil {
		return nil, fmt.Errorf("failed to load bot settings: %w", err)
	}

	// Initialize file-based cookie pool (single JSON file)
	zapLogger, _ := zap.NewProduction()
	cookieDataDir := filepath.Join(dataDir, "data")
	cookiePool, err := cookies.NewFileCookiePool(cookieDataDir, zapLogger)
	if err != nil {
		fmt.Printf("⚠️  Cookie pool initialization failed: %v\n", err)
		return nil, fmt.Errorf("failed to initialize cookie pool: %w", err)
	}
	fmt.Println("✅ File-based cookie pool initialized")

	// Initialize setup managers for task creation (accountSetup will be initialized later with logger)
	profileSetup := setup.NewProfileSetup(API_KEY)
	profileValidator := validator.NewProfileValidator(proxyGroupStorage)
	// logFunc will be wired after GUIManager is created (needs writeToLogFile)

	// Browser mutex for sequential login handling (will be set on accountSetup later)
	browserMutex := &sync.Mutex{}

	// Initialize proxy manager from proxy groups (GUI configuration)
	var proxyList []string
	var proxyGroupID string
	var proxyGroupSource string

	// Determine which proxy group to use based on bot settings
	// Priority: Shape API if enabled, otherwise active harvester
	if botSettings.UseAPI && botSettings.ShapeAPIProxyGroupID != "" {
		proxyGroupID = botSettings.ShapeAPIProxyGroupID
		proxyGroupSource = "Shape API"
	} else if botSettings.HarvesterEngine != "" {
		// Use active harvester's proxy group
		switch botSettings.HarvesterEngine {
		case "gorod":
			proxyGroupID = botSettings.GoRodProxyGroupID
			proxyGroupSource = "Go-Rod Harvester"
		case "chromedp":
			proxyGroupID = botSettings.ChromeDPProxyGroupID
			proxyGroupSource = "ChromeDP Harvester"
		case "playwright":
			proxyGroupID = botSettings.PlaywrightProxyGroupID
			proxyGroupSource = "Playwright Harvester"
		case "cdp":
			proxyGroupID = botSettings.CDPProxyGroupID
			proxyGroupSource = "CDP Harvester"
		case "api":
			proxyGroupID = botSettings.ShapeAPIProxyGroupID
			proxyGroupSource = "Shape API Harvester"
		}
	}

	// Purge pre-existing localhost cookies if proxies are configured
	// This handles cookies that were imported before the import-time filter was active
	if !botSettings.UseLocalhost && proxyGroupID != "" {
		purged, err := cookiePool.PurgeLocalhostCookies()
		if err != nil {
			fmt.Printf("⚠️  Failed to purge localhost cookies: %v\n", err)
		} else if purged > 0 {
			fmt.Printf("🧹 Purged %d pre-existing localhost cookies from pool (proxies configured)\n", purged)
		}
	}

	// Load proxies from proxy group
	if proxyGroupID != "" && proxyGroupStorage != nil {
		if group, err := proxyGroupStorage.Get(proxyGroupID); err == nil {
			// Convert storage.Proxy to string format (host:port:username:password)
			for _, p := range group.Proxies {
				proxyStr := fmt.Sprintf("%s:%d:%s:%s", p.Host, p.Port, p.Username, p.Password)
				proxyList = append(proxyList, proxyStr)
			}
			fmt.Printf("✅ Loaded %d proxies from proxy group '%s' (%s)\n",
				len(proxyList), group.Name, proxyGroupSource)
		} else {
			fmt.Printf("⚠️  Failed to load proxy group '%s': %v\n", proxyGroupID, err)
			fmt.Println("ℹ️  Proxy rotation disabled. Configure a proxy group in GUI settings.")
		}
	} else {
		fmt.Println("⚠️  No proxy group configured in GUI settings")
		fmt.Println("ℹ️  Proxy rotation disabled. Configure a proxy group in GUI settings.")
	}

	// Create proxy manager with 5-minute cooldown
	cooldownMinutes := 5 // Default cooldown (TODO: make configurable)
	proxyManager := proxy.NewProxyManager(proxyList, time.Duration(cooldownMinutes)*time.Minute)

	if len(proxyList) > 0 {
		fmt.Printf("✅ Proxy rotation enabled with %d-minute cooldown (%d proxies available)\n",
			cooldownMinutes, len(proxyList))
	} else {
		fmt.Println("⚠️  Proxy rotation disabled (no proxies configured in GUI)")
		fmt.Println("   💡 Tip: Configure a proxy group in Settings → Harvesters → Proxy Group")
	}

	// Create logs directory if it doesn't exist
	logsDir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logsDir, 0755); err != nil {
		fmt.Printf("⚠️  Failed to create logs directory: %v\n", err)
	}

	// Initialize OTP login file logger
	if err := logger.InitOTPLogger(dataDir); err != nil {
		fmt.Printf("⚠️  Failed to init OTP logger: %v\n", err)
	}

	// Create timestamped log file
	timestamp := time.Now().Format("2006-01-02_15-04-05")
	logFilePath := filepath.Join(logsDir, fmt.Sprintf("target_bot_%s.log", timestamp))

	var logFile *os.File
	logFile, err = os.Create(logFilePath)
	if err != nil {
		fmt.Printf("⚠️  Failed to create log file: %v\n", err)
		logFile = nil
	} else {
		fmt.Printf("📝 Logging to: %s\n", logFilePath)

		// Write header to log file
		fmt.Fprintf(logFile, "=== Target Bot Session Started: %s ===\n", time.Now().Format(time.RFC3339))
	}

	// Create logging wrapper for account setup (writes to global log file)
	setupLogger := func(format string, args ...interface{}) {
		if logFile != nil {
			timestamp := time.Now().Format("2006-01-02 15:04:05")
			logFile.WriteString(fmt.Sprintf("[%s] %s\n", timestamp, fmt.Sprintf(format, args...)))
		}
		fmt.Printf(format+"\n", args...)
	}

	// Initialize account setup with logger
	accountSetup := setup.NewAccountSetup(dataDir, setupLogger)
	accountSetup.SetBrowserMutex(browserMutex)
	accountSetup.SetGUIMode(true) // Skip terminal prompts in GUI
	// Proxy resolver is wired below once `manager` exists, because it closes over gm.

	manager := &GUIManager{
		taskStorage:         taskStorage,
		accountStorage:      accountStorage,      // NEW
		profileStorage:      profileStorage,      // NEW
		webhookStorage:      webhookStorage,
		settingsStorage:     settingsStorage,
		ProfileGroupStorage: profileGroupStorage, // Group management (exported)
		AccountGroupStorage: accountGroupStorage, // Group management (exported)
		TaskGroupStorage:    taskGroupStorage,    // Group management (exported)
		ProxyGroupStorage:   proxyGroupStorage,   // Proxy group management (exported)
		botSettings:         botSettings,
		accountSetup:        accountSetup,
		profileSetup:        profileSetup,
		profileValidator:    profileValidator,
		cookiePool:          cookiePool,
		proxyManager:        proxyManager,
		projectRoot:         dataDir, // Backwards compatibility
		dataDir:             dataDir,
		exeDir:              exeDir,
		tasksRunning:        false,
		taskContexts:        make(map[string]context.CancelFunc),
		harvesterStatus:     "stopped",
		taskLogs:            make(map[string][]string),
		taskLoggers:         make(map[string]*logger.TaskLogger),
		globalLogs:          make([]string, 0),
		logFile:             logFile,
		lastHarvestTimes:    make(map[int]time.Time),
		watchdogStopChan:    make(chan bool),
		runningConfigs:      make(map[string][]*exec.Cmd), // NEW: Per-config tracking
		runningLoginConfigs:  make(map[string]*LoginHarvester),  // Per-config login harvester tracking
		runningShape2Configs: make(map[string]*Shape2ATCHarvester), // Per-config Shape 2 ATC harvester tracking
		runningShape3Configs: make(map[string]*exec.Cmd), // Per-config Shape 3 Camoufox process
		shape3JobHandles:     make(map[string]uintptr),  // Windows Job Object handles
		runningTaskModules:   make(map[string]string),      // Module permission tracking
		otpLoginManager:      login.NewOTPLoginManager(),
		requestLoginManager:  login.NewRequestLoginManager(),
		otpBrowserSessions:   make(map[string]*otpBrowserSession),
		activeCheckoutTCIN:   make(map[string]string),
		activeCheckoutAborts: make(map[string]chan struct{}),
		oosSince:             make(map[string]time.Time),
	}

	// API key distributed from server - availability checked when needed
	// Don't check here to avoid race conditions (auth may not be complete yet)

	// Wire the proxy resolver into accountSetup so its manual-login fallback can
	// pull one concrete proxy from the account's attached group.
	accountSetup.SetProxyResolver(manager.resolveSingleProxy)

	// Wire the account saver so RefreshAccessToken can persist "expired" status
	// when re-login is required — the Accounts tab then shows the account needs
	// attention instead of a surprise browser popup.
	accountSetup.SetAccountSaver(manager.accountStorage.SaveAccount)

	// Wire profile validator logging to persistent log file
	profileValidator.SetLogFunc(func(format string, args ...interface{}) {
		line := fmt.Sprintf(format, args...)
		fmt.Println(line)
		manager.writeToLogFile(line)
	})

	// Reset any stale task statuses from previous session
	// This ensures tasks are in "stopped" state on GUI startup
	if err := taskStorage.ResetAllTaskStatuses(); err != nil {
		fmt.Printf("⚠️  Failed to reset task statuses: %v\n", err)
		// Non-fatal - continue initialization
	}

	return manager, nil
}

// SetContext sets the Wails runtime context for event emission
func (gm *GUIManager) SetContext(ctx context.Context) {
	gm.mu.Lock()
	defer gm.mu.Unlock()
	gm.ctx = ctx

	// Start background cookie cleanup worker (runs for entire GUI lifetime)
	go gm.startCookieCleanupWorker()

	// NOTE: KillZombieBrowsers() removed - it kills ALL browsers, not just harvester ones
	// Rod's browserInstance.MustClose() handles per-harvester cleanup safely
	// go gm.startRodCleanupWorker()  // DISABLED - causes race condition with harvester stop

	// Start periodic profile cleaner (independent of harvester lifecycle)
	zapLogger, _ := zap.NewProduction()
	gm.profileCleaner = internalcleanup.NewProfileCleaner(zapLogger, nil)
	gm.profileCleaner.LogCallback = func(msg string) {
		gm.addCleanupLog("%s", msg)
	}
	gm.profileCleaner.Start()
	gm.addCleanupLog("Profile cleanup service started (runs every 30 min)")
}

// SetServerClient sets the server client for receiving alerts
func (gm *GUIManager) SetServerClient(client *server.ServerClient) {
	gm.mu.Lock()
	gm.serverClient = client
	gm.mu.Unlock()

	if client != nil {
		client.SetModuleChangeCallback(gm.handleModuleChanged)
	}
}

// handleModuleChanged handles module enable/disable pushes from Railway.
// On disable: stops any running tasks/harvesters using the module, clears settings.
// On enable: emits the module:changed event so the frontend can unlock the toggle.
// Emits both module:changed (symmetric) AND module:disabled (legacy, disable only)
// for backward compat within this release.
func (gm *GUIManager) handleModuleChanged(moduleName string, enabled bool) {
	fmt.Printf("[GUIManager] Module '%s' changed -> enabled=%v\n", moduleName, enabled)

	// Always emit the symmetric event so the frontend can react to both enable and disable.
	gm.mu.RLock()
	ctx := gm.ctx
	gm.mu.RUnlock()

	if ctx != nil {
		runtime.EventsEmit(ctx, "module:changed", map[string]interface{}{
			"module":  moduleName,
			"enabled": enabled,
		})
	}

	// On enable, nothing else to do — we don't auto-start anything, the user
	// decides whether to turn the harvester back on manually. The frontend
	// picks up the :changed event and re-enables the toggle.
	if enabled {
		return
	}

	// --- Disable path — same logic as the previous handleModuleDisabled. ---

	// Find and stop affected running tasks.
	gm.runningTaskModulesMu.RLock()
	affectedTasks := []string{}
	for taskID, taskModule := range gm.runningTaskModules {
		if taskModule == moduleName {
			affectedTasks = append(affectedTasks, taskID)
		}
	}
	gm.runningTaskModulesMu.RUnlock()

	for _, taskID := range affectedTasks {
		gm.StopTask(taskID)

		if ctx != nil {
			runtime.EventsEmit(ctx, "module:disabled", map[string]interface{}{
				"taskID":  taskID,
				"module":  moduleName,
				"message": fmt.Sprintf("Task stopped: '%s' module has been disabled", moduleName),
			})
		}
	}

	// Stop API harvesters if api_harvester disabled.
	if moduleName == "api_harvester" {
		// Stop the background API harvester goroutine.
		gm.mu.Lock()
		if gm.apiHarvester != nil {
			gm.apiHarvester.Stop()
			gm.apiHarvester = nil
		}
		wasRunning := gm.harvesterStatus == "running" && gm.botSettings.UseAPI
		needsClear := gm.botSettings.ActiveHarvester == "api" || gm.botSettings.UseAPI
		gm.mu.Unlock()

		if wasRunning {
			gm.StopHarvesters()
		}

		// Always clear settings if API was active (regardless of harvesterStatus).
		if needsClear {
			gm.mu.Lock()
			gm.botSettings.ActiveHarvester = ""
			gm.botSettings.UseAPI = false
			gm.settingsStorage.SaveSettings(gm.botSettings)
			gm.mu.Unlock()
		}

		if ctx != nil {
			runtime.EventsEmit(ctx, "module:disabled", map[string]interface{}{
				"module":  moduleName,
				"message": "API harvesters stopped: module disabled",
			})
		}
	}
}

// SetAlertManager sets the alert manager for the GUI manager
func (gm *GUIManager) SetAlertManager(alertManager *storage.AlertManager) {
	gm.mu.Lock()
	defer gm.mu.Unlock()
	gm.alertManager = alertManager
}

// GetTaskStorage returns the task storage
func (gm *GUIManager) GetTaskStorage() *storage.TaskStorage {
	return gm.taskStorage
}

// startAlertListener starts listening for serverside alerts
func (gm *GUIManager) startAlertListener(ctx context.Context) error {
	gm.alertListenerMutex.Lock()
	defer gm.alertListenerMutex.Unlock()

	// Already listening
	if gm.alertListenerActive {
		return nil
	}

	// Check if server client exists and is connected
	if gm.serverClient == nil || !gm.serverClient.IsConnected() {
		return fmt.Errorf("server not connected")
	}

	// Use the task's context directly, no nested context needed
	go gm.listenForServersideAlerts(ctx)

	gm.alertListenerActive = true
	return nil
}

// stopAlertListener stops listening for serverside alerts
func (gm *GUIManager) stopAlertListener() {
	gm.alertListenerMutex.Lock()
	defer gm.alertListenerMutex.Unlock()

	if !gm.alertListenerActive {
		return
	}

	// The context cancellation is handled by the task's context
	// Just reset the active flag
	gm.alertListenerActive = false
}

// listenForServersideAlerts listens for alerts and publishes to AlertManager
func (gm *GUIManager) listenForServersideAlerts(ctx context.Context) {
	defer func() {
		// Reset active flag when goroutine exits
		gm.alertListenerMutex.Lock()
		gm.alertListenerActive = false
		gm.alertListenerMutex.Unlock()
	}()

	if gm.serverClient == nil {
		return
	}

	alertChan := gm.serverClient.GetAlertChannel()

	for {
		select {
		case <-ctx.Done():
			// Context cancelled - exit listener
			return

		case alert, ok := <-alertChan:
			if !ok {
				// Channel closed - exit listener
				return
			}

			// Convert to local alert
			localAlert := storage.StockAlert{
				SKU:       alert.SKU,
				TCIN:      alert.TCIN,
				Title:     alert.Title,
				Available: alert.Available,
				Timestamp: alert.Timestamp,
				Source:    "serverside",
			}

			// Publish to AlertManager
			if gm.alertManager != nil {
				gm.alertManager.PublishAlert(localAlert)
			}
		}
	}
}

// GetAllTasks loads all tasks from JSON files
func (gm *GUIManager) GetAllTasks() ([]*storage.Task, error) {
	gm.mu.RLock()
	defer gm.mu.RUnlock()

	tasks, err := gm.taskStorage.LoadAllTasks()
	if err != nil {
		return nil, fmt.Errorf("failed to load tasks: %w", err)
	}

	return tasks, nil
}

// GetTaskByID loads a specific task by ID
func (gm *GUIManager) GetTaskByID(id string) (*storage.Task, error) {
	gm.mu.RLock()
	defer gm.mu.RUnlock()

	task, err := gm.taskStorage.LoadTask(id)
	if err != nil {
		return nil, fmt.Errorf("failed to load task %s: %w", id, err)
	}

	return task, nil
}

// GetBotSettings returns the current bot settings
func (gm *GUIManager) GetBotSettings() *storage.BotSettings {
	gm.mu.RLock()
	defer gm.mu.RUnlock()

	return gm.botSettings
}

// GetAPIHarvesterStats returns stats from the API harvester, or nil if not running.
func (gm *GUIManager) GetAPIHarvesterStats() map[string]interface{} {
	gm.mu.RLock()
	h := gm.apiHarvester
	gm.mu.RUnlock()

	if h == nil {
		return nil
	}
	return h.GetStats()
}

// GetCookiePoolStats returns stats from the cookie pool.
func (gm *GUIManager) GetCookiePoolStats() (*cookies.PoolStats, error) {
	if gm.cookiePool == nil {
		return nil, fmt.Errorf("cookie pool not initialized")
	}
	return gm.cookiePool.GetPoolStats()
}

// FlushCookiePool removes all cookies from the pool and returns the count removed.
func (gm *GUIManager) FlushCookiePool() (int, error) {
	if gm.cookiePool == nil {
		return 0, fmt.Errorf("cookie pool not initialized")
	}
	return gm.cookiePool.FlushAll()
}

// loadProxiesForGroup loads proxies from a proxy group and formats as ip:port:user:pass strings.
func (gm *GUIManager) loadProxiesForGroup(groupID string) []string {
	if groupID == "" || gm.ProxyGroupStorage == nil {
		return nil
	}
	group, err := gm.ProxyGroupStorage.Get(groupID)
	if err != nil {
		fmt.Printf("[API Harvester] Failed to load proxy group %s: %v\n", groupID, err)
		return nil
	}
	var proxies []string
	for _, p := range group.Proxies {
		proxies = append(proxies, fmt.Sprintf("%s:%d:%s:%s", p.Host, p.Port, p.Username, p.Password))
	}
	return proxies
}

// GetProjectRoot returns the project root directory path
func (gm *GUIManager) GetProjectRoot() string {
	gm.mu.RLock()
	defer gm.mu.RUnlock()

	return gm.dataDir
}

// GetExeDir returns the directory where the executable lives
func (gm *GUIManager) GetExeDir() string {
	gm.mu.RLock()
	defer gm.mu.RUnlock()

	return gm.exeDir
}

// GetWebhookConfig loads the webhook configuration
func (gm *GUIManager) GetWebhookConfig() (*storage.WebhookConfig, error) {
	gm.mu.RLock()
	defer gm.mu.RUnlock()

	webhook, err := gm.webhookStorage.LoadWebhook()
	if err != nil {
		return nil, fmt.Errorf("failed to load webhook config: %w", err)
	}

	return webhook, nil
}

// GetTasksCount returns counts of tasks by status
func (gm *GUIManager) GetTasksCount() (total, active, waiting, running, stopped int, err error) {
	tasks, err := gm.GetAllTasks()
	if err != nil {
		return 0, 0, 0, 0, 0, err
	}

	total = len(tasks)
	for _, task := range tasks {
		switch task.Status {
		case "waiting":
			waiting++
			active++
		case "running":
			running++
			active++
		case "stopped":
			stopped++
		}
	}

	return total, active, waiting, running, stopped, nil
}

// SaveWebhook saves webhook configuration
func (gm *GUIManager) SaveWebhook(url string, enabled bool) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	if err := gm.webhookStorage.SaveWebhook(url, enabled); err != nil {
		return fmt.Errorf("failed to save webhook: %w", err)
	}

	return nil
}

// TestWebhook sends a test webhook to Discord
func (gm *GUIManager) TestWebhook(url string) error {
	// Import webhook package at the top if not already imported
	sender := webhook.NewSender(url)
	return sender.SendTestWebhook()
}

// SaveBotSettings saves bot settings
func (gm *GUIManager) SaveBotSettings(checkoutQty, maxAttempts int) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	gm.botSettings.CheckoutQuantity = checkoutQty
	gm.botSettings.MaxCheckoutAttempts = maxAttempts

	if err := gm.settingsStorage.SaveSettings(gm.botSettings); err != nil {
		return fmt.Errorf("failed to save bot settings: %w", err)
	}

	return nil
}

// SaveFullBotSettings saves the complete bot settings struct
func (gm *GUIManager) SaveFullBotSettings(settings *storage.BotSettings) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	gm.botSettings = settings

	if err := gm.settingsStorage.SaveSettings(gm.botSettings); err != nil {
		return fmt.Errorf("failed to save bot settings: %w", err)
	}

	return nil
}

// SaveHarvesterSettings saves harvester configuration (legacy - maintained for backward compatibility)
func (gm *GUIManager) SaveHarvesterSettings(count, interval, targetMonitor int) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	gm.botSettings.HarvesterCount = count
	gm.botSettings.HarvestInterval = interval
	gm.botSettings.TargetMonitor = targetMonitor

	if err := gm.settingsStorage.SaveSettings(gm.botSettings); err != nil {
		return fmt.Errorf("failed to save harvester settings: %w", err)
	}

	return nil
}

// SaveHarvesterSettingsWithEngine saves harvester configuration including engine type
func (gm *GUIManager) SaveHarvesterSettingsWithEngine(count, interval, targetMonitor int, engine string) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	gm.botSettings.HarvesterCount = count
	gm.botSettings.HarvestInterval = interval
	gm.botSettings.TargetMonitor = targetMonitor
	gm.botSettings.HarvesterEngine = engine

	if err := gm.settingsStorage.SaveSettings(gm.botSettings); err != nil {
		return fmt.Errorf("failed to save harvester settings: %w", err)
	}

	return nil
}

// SaveHarvesterSettingsWithAPI saves harvester configuration including engine and API mode
func (gm *GUIManager) SaveHarvesterSettingsWithAPI(count, interval, targetMonitor int, engine string, useAPI bool) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	gm.botSettings.HarvesterCount = count
	gm.botSettings.HarvestInterval = interval
	gm.botSettings.TargetMonitor = targetMonitor
	gm.botSettings.HarvesterEngine = engine
	gm.botSettings.UseAPI = useAPI

	if err := gm.settingsStorage.SaveSettings(gm.botSettings); err != nil {
		return fmt.Errorf("failed to save harvester settings: %w", err)
	}

	return nil
}

// ValidateProxyInput validates the proxy input format
func (gm *GUIManager) ValidateProxyInput(proxyInput string, useLocalhost bool) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	// Temporarily update settings for validation
	tempSettings := *gm.botSettings
	tempSettings.ProxyInput = proxyInput
	tempSettings.UseLocalhost = useLocalhost

	return tempSettings.ValidateProxyFormat()
}

// UpdateHarvesterProxySettings updates proxy configuration
func (gm *GUIManager) UpdateHarvesterProxySettings(proxyInput string, useLocalhost bool) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	// Validate first
	tempSettings := *gm.botSettings
	tempSettings.ProxyInput = proxyInput
	tempSettings.UseLocalhost = useLocalhost

	if err := tempSettings.ValidateProxyFormat(); err != nil {
		return err
	}

	// Update in-memory settings
	gm.botSettings.ProxyInput = proxyInput
	gm.botSettings.UseLocalhost = useLocalhost

	// Persist to JSON
	if err := gm.settingsStorage.SaveSettings(gm.botSettings); err != nil {
		return fmt.Errorf("failed to save settings: %w", err)
	}

	// Settings are automatically persisted to JSON file via settingsStorage
	fmt.Println("✅ Proxy settings updated successfully")
	return nil
}

// ForcePingSKU publishes a test stock alert (supports single or multi-cart via + syntax)
func (gm *GUIManager) ForcePingSKU(tcins []string) error {
	if len(tcins) == 0 {
		return fmt.Errorf("no SKUs provided")
	}

	gm.mu.Lock()
	defer gm.mu.Unlock()

	if gm.alertManager == nil {
		return fmt.Errorf("alert manager not initialized")
	}

	if len(tcins) == 1 {
		// Single SKU - publish individual alert
		alert := storage.StockAlert{
			SKU:       tcins[0],
			TCIN:      tcins[0],
			Title:     "Force Ping Test Product",
			Available: true,
			Timestamp: time.Now(),
			Source:    "force_ping",
		}
		gm.alertManager.PublishAlert(alert)
		gm.AddGlobalLog(fmt.Sprintf("🎯 Force Ping: TCIN %s (qty: task default)", tcins[0]))
	} else {
		// Multi-cart - publish single grouped alert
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
		gm.alertManager.PublishAlert(alert)
		gm.AddGlobalLog(fmt.Sprintf("🎯 Force Ping Multi-Cart: %s (qty: task default each)", strings.Join(tcins, " + ")))
	}

	return nil
}

// CreateTask creates a new task with the given account ID
func (gm *GUIManager) CreateTask(accountID string) *storage.Task {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	task := gm.taskStorage.CreateTask(accountID)
	// Persist to disk so subsequent LoadTask() calls can find it
	if err := gm.taskStorage.SaveTask(task); err != nil {
		fmt.Printf("⚠️  Failed to persist new task: %v\n", err)
	}
	return task
}

// CaptureLoginCookies is deprecated - use CreateAccount() from Accounts tab instead
// DEPRECATED: This method is part of the old task wizard workflow.
// Use the new workflow: Accounts tab → Log In → Profile tab → Tasks tab
func (gm *GUIManager) CaptureLoginCookies(email string, task *storage.Task) error {
	return fmt.Errorf("CaptureLoginCookies is deprecated - please use the Accounts tab to log in accounts")
}

// SetupTaskProfile is deprecated - use CreateProfile() from Profiles tab instead
// DEPRECATED: This method is part of the old task wizard workflow.
// Use the new workflow: Profiles tab → Create Profile → Tasks tab → Edit Profile
func (gm *GUIManager) SetupTaskProfile(task *storage.Task, profile map[string]string) error {
	return fmt.Errorf("SetupTaskProfile is deprecated - please use the Profiles tab to create profiles")
}

// IsRedisAvailable returns whether Redis is connected and available
func (gm *GUIManager) IsRedisAvailable() bool {
	// Redis is no longer required - always available
	return true
}

// StartAllTasks starts all task workers
func (gm *GUIManager) StartAllTasks() error {
	// No Redis check needed - file-based storage is always available

	gm.mu.Lock()
	defer gm.mu.Unlock()

	tasks, err := gm.taskStorage.LoadAllTasks()
	if err != nil {
		return fmt.Errorf("failed to load tasks: %w", err)
	}

	if len(tasks) == 0 {
		return fmt.Errorf("no tasks found - create tasks first")
	}

	// Validate and filter tasks
	fmt.Printf("📋 Found %d task(s)\n", len(tasks))
	activeTasks := []*storage.Task{}
	for _, task := range tasks {
		// Load Account for this task
		account, err := gm.accountStorage.LoadAccount(task.AccountID)
		if err != nil {
			fmt.Printf("⚠️  Skipping task - failed to load account: %v\n", err)
			continue
		}

		// Load Profile for this task
		profile, err := gm.profileStorage.LoadProfile(task.ProfileID)
		if err != nil {
			fmt.Printf("⚠️  Skipping task [%s] - failed to load profile: %v\n", account.Email, err)
			continue
		}

		// Check if task is already running
		gm.taskContextsMu.RLock()
		_, isRunning := gm.taskContexts[task.ID]
		gm.taskContextsMu.RUnlock()

		if isRunning {
			fmt.Printf("⏩ [%s] Already running - skipping\n", account.Email)
			continue
		}

		if err := gm.taskStorage.ValidateTask(task); err != nil {
			fmt.Printf("⚠️  Skipping task %s - %v\n", account.Email, err)
			continue
		}

		// Check and refresh token if expired/expiring
		fmt.Printf("🔐 [%s] Validating authentication tokens...\n", account.Email)
		if gm.accountSetup.IsTokenExpired(account) {
			fmt.Printf("⚠️  [%s] Token is expired or expiring soon - refreshing...\n", account.Email)

			// Load Shape headers (needed for refresh)
			shapeHeaders, err := gm.accountSetup.LoadShapeHeaders(account.Email)
			if err != nil {
				fmt.Printf("⚠️  [%s] No Shape headers found - will capture during refresh\n", account.Email)
				shapeHeaders = make(map[string]string)
			}

			// Refresh token using existing infrastructure
			if err := gm.accountSetup.RefreshAccessToken(account, shapeHeaders); err != nil {
				errMsg := fmt.Sprintf("Token refresh failed: %v", err)
				fmt.Printf("❌ [%s] %s - skipping task\n", account.Email, errMsg)
				gm.AddGlobalLog(fmt.Sprintf("❌ [%s] %s", account.Email, errMsg))
				continue
			}

			// Save account with refreshed tokens
			if err := gm.accountStorage.SaveAccount(account); err != nil {
				fmt.Printf("⚠️  [%s] Failed to save refreshed tokens: %v\n", account.Email, err)
			}

			fmt.Printf("✅ [%s] Token refreshed successfully\n", account.Email)

			// Check token scope to warn about potential profile validation issues
			scope, _ := validator.ParseTokenScope(account.AuthCookies.AccessToken)
			if scope != "" && !validator.HasMinimumScope(scope) {
				fmt.Printf("⚠️  [%s] WARNING: Token scope '%s' may be insufficient for full functionality\n",
					account.Email, scope)
				fmt.Printf("   If profile validation fails, try logging in again through Target's website\n")
			}
		} else {
			fmt.Printf("✅ [%s] Token is valid (not expired)\n", account.Email)
		}

		// Preload gate: only run profile sync + ATC preload when needed
		fingerprint1 := computeProfileFingerprint(task.AccountID, task.ProfileID, profile)
		if !task.PreloadComplete || task.PreloadProfileFingerprint != fingerprint1 {
			fmt.Printf("\n🔄 [%s] Running preload for profile: %s\n", account.Email, profile.Name)
			origShapeHeaders1 := account.ShapeHeaders
			if gm.cookiePool != nil {
				if sh, _, cid, _, shErr := gm.getShapeHeadersFromBank(); shErr == nil && len(sh) > 0 {
					account.ShapeHeaders = sh
					if cid != "" {
						gm.cookiePool.UnlockCookie(cid)
					}
				}
			}
			syncResult, err := gm.profileValidator.ValidateAndSyncProfileWithRetry(account, profile, task.ProxyGroupID)
			account.ShapeHeaders = origShapeHeaders1
			if err != nil || !syncResult.Success {
				if scopeErr, ok := err.(*validator.ScopeError); ok && scopeErr.IsScopeError() {
					account.Status = "needs_reauth"
					gm.accountStorage.SaveAccount(account)
					errMsg := fmt.Sprintf("OAuth Scope Issue: %s\n\n"+
						"Current scope: %s\n"+
						"Required scope: %s\n\n"+
						"⚠️  Please re-login this account to upgrade token permissions.\n"+
						"Click 'Log In' button for this account to refresh authentication.",
						scopeErr.Message, scopeErr.Current, scopeErr.Required)
					fmt.Printf("❌ [%s] %s\n", account.Email, errMsg)
					gm.AddGlobalLog(fmt.Sprintf("❌ [%s] Token scope insufficient - re-login required", account.Email))
					continue
				}
				if err != nil && strings.Contains(err.Error(), "_ERR_PATTERN_") {
					errMsg := fmt.Sprintf("Address validation failed during cleanup: %v\n\n"+
						"⚠️  This may indicate corrupted address data.\n"+
						"Try manually fixing the profile at Target's website or re-logging in.",
						err)
					fmt.Printf("❌ [%s] %s\n", account.Email, errMsg)
					gm.AddGlobalLog(fmt.Sprintf("❌ [%s] Address validation error - check profile data", account.Email))
					continue
				}
				errMsg := fmt.Sprintf("Profile validation failed: %v", err)
				if len(syncResult.Errors) > 0 {
					errMsg = fmt.Sprintf("Profile sync failed: %v", strings.Join(syncResult.Errors, "; "))
				}
				fmt.Printf("❌ %s - skipping task\n", errMsg)
				gm.AddGlobalLog(fmt.Sprintf("❌ [%s] %s", account.Email, errMsg))
				continue
			}
			if syncResult.ShippingAddressExists {
				gm.AddGlobalLog(fmt.Sprintf("✓ [%s] Shipping address verified/set", account.Email))
			}
			if syncResult.BillingAddressExists {
				gm.AddGlobalLog(fmt.Sprintf("✓ [%s] Billing address verified/set", account.Email))
			}
			if syncResult.PaymentMethodExists {
				gm.AddGlobalLog(fmt.Sprintf("✓ [%s] Payment method verified/set", account.Email))
			}
			if syncResult.ShippingAddressID != "" {
				task.PreloadShippingAddressID = syncResult.ShippingAddressID
			}
			if syncResult.BillingAddressID != "" {
				task.PreloadBillingAddressID = syncResult.BillingAddressID
			}
			task.PreloadComplete = true
			task.PreloadProfileFingerprint = fingerprint1
			if saveErr := gm.taskStorage.SaveTask(task); saveErr != nil {
				fmt.Printf("⚠️  [%s] Failed to save preload state: %v\n", account.Email, saveErr)
			}
		} else {
			fmt.Printf("✅ [%s] Preload up-to-date — skipping profile sync\n", account.Email)
			gm.AddGlobalLog(fmt.Sprintf("[%s] Preload up-to-date — skipping profile sync", account.Email))
		}

		// Update task status to waiting (only after successful validation)
		task.Status = "waiting"
		if err := gm.taskStorage.SaveTask(task); err != nil {
			fmt.Printf("⚠️  Failed to update task %s: %v\n", account.Email, err)
			continue
		}

		activeTasks = append(activeTasks, task)
		fmt.Printf("✅ Task %s set to WAITING\n\n", account.Email)
	}

	if len(activeTasks) == 0 {
		// Check if all tasks are already running
		gm.taskContextsMu.RLock()
		numRunning := len(gm.taskContexts)
		gm.taskContextsMu.RUnlock()

		if numRunning > 0 {
			return fmt.Errorf("all tasks are already running (%d active)", numRunning)
		}
		return fmt.Errorf("no valid tasks to start")
	}

	// Clear cached proxy/UA to force fresh assignment from proxiesMain.txt when tasks start
	for _, task := range activeTasks {
		task.Proxy = ""
		task.UserAgent = ""
	}
	fmt.Printf("🔄 Cleared cached proxies for %d task(s) - will reassign from proxiesMain.txt\n", len(activeTasks))

	// Do NOT clear existing task contexts - we're adding to them
	// (Individual tasks may already be running)

	gm.tasksRunning = true

	// Spawn worker goroutines with individual contexts
	fmt.Printf("🔄 Spawning %d task worker(s)...\n", len(activeTasks))
	for _, task := range activeTasks {
		// Load account to get email for logging
		account, err := gm.accountStorage.LoadAccount(task.AccountID)
		if err != nil {
			fmt.Printf("⚠️  Failed to load account for task - skipping worker spawn: %v\n", err)
			continue
		}

		// Create individual context for this task
		ctx, cancel := context.WithCancel(context.Background())

		// Store cancel function
		gm.taskContextsMu.Lock()
		gm.taskContexts[task.ID] = cancel
		gm.taskContextsMu.Unlock()

		gm.tasksWg.Add(1)
		go gm.spawnTaskWorker(ctx, task)
		fmt.Printf("   ✓ Worker started for %s\n", account.Email)
	}

	fmt.Println("\n✅ All tasks started successfully!")
	fmt.Printf("📊 Active Workers: %d\n", len(activeTasks))
	fmt.Println("📡 Listening for stock alerts from monitor...")

	// Log to global event log for Dashboard
	gm.AddGlobalLog(fmt.Sprintf("✅ Started %d task worker(s)", len(activeTasks)))

	return nil
}

// StartTask starts a single task by ID
func (gm *GUIManager) StartTask(taskID string) error {
	// NOTE: Lock removed to prevent deadlock. The helper functions (startCheckoutTask,
	// startMonitorTask) call IsRedisAvailable() which needs to acquire gm.mu.RLock().
	// All operations here are already thread-safe:
	// - Task running check uses taskContextsMu (separate lock)
	// - Task loading is file I/O (already thread-safe)
	// - Validation is pure logic (no shared state)
	// - Helper functions handle their own locking

	// Check if task is already running
	gm.taskContextsMu.RLock()
	_, isRunning := gm.taskContexts[taskID]
	gm.taskContextsMu.RUnlock()

	if isRunning {
		return fmt.Errorf("task is already running")
	}

	// Load the specific task
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	// Validate task references
	if err := gm.taskStorage.ValidateTask(task); err != nil {
		return fmt.Errorf("task validation failed: %w", err)
	}

	// ROUTE BASED ON TASK TYPE
	switch task.TaskType {
	case "monitor":
		return gm.startMonitorTask(task)
	case "checkout", "test_and_cancel":
		return gm.startCheckoutTask(task)
	default:
		return fmt.Errorf("unknown task type: %s", task.TaskType)
	}
}

// startMonitorTask starts a monitor task
func (gm *GUIManager) startMonitorTask(task *storage.Task) error {
	// Validate monitor config
	if task.MonitorConfig == nil {
		return fmt.Errorf("missing monitor configuration")
	}

	// Check module permission for serverside monitors
	if task.MonitorConfig.Mode == "serverside" {
		gm.mu.RLock()
		client := gm.serverClient
		gm.mu.RUnlock()

		if client == nil || !client.IsModuleEnabled("monitor") {
			return fmt.Errorf("serverside monitor module is not enabled for your license")
		}
	}

	// Create context
	ctx, cancel := context.WithCancel(context.Background())
	gm.taskContextsMu.Lock()
	gm.taskContexts[task.ID] = cancel
	gm.taskContextsMu.Unlock()

	// Route to appropriate monitor worker
	gm.tasksWg.Add(1)
	go func() {
		defer gm.tasksWg.Done()

		// Track module for serverside monitors (for remote disable enforcement)
		if task.MonitorConfig.Mode == "serverside" {
			gm.runningTaskModulesMu.Lock()
			gm.runningTaskModules[task.ID] = "monitor"
			gm.runningTaskModulesMu.Unlock()
			defer func() {
				gm.runningTaskModulesMu.Lock()
				delete(gm.runningTaskModules, task.ID)
				gm.runningTaskModulesMu.Unlock()
			}()
		}

		switch task.MonitorConfig.Mode {
		case "serverside":
			gm.runServersideMonitorTask(ctx, task)
		case "local":
			gm.runLocalMonitorTask(ctx, task)
		default:
			gm.logTaskEvent(task.ID, "❌ Unknown monitor mode: %s", task.MonitorConfig.Mode)
		}
	}()

	return nil
}

// startCheckoutTask starts a checkout task (existing logic)
func (gm *GUIManager) startCheckoutTask(task *storage.Task) error {
	// Checkout tasks require Redis
	if !gm.IsRedisAvailable() {
		return fmt.Errorf("Redis is not available")
	}

	// Validate account and profile exist
	if task.AccountID == "" {
		return fmt.Errorf("checkout task requires account")
	}

	// STEP 1: Load and validate account
	account, err := gm.accountStorage.LoadAccount(task.AccountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}

	msg := fmt.Sprintf("[%s] Validating authentication...", account.Email)
	fmt.Printf("🔐 %s\n", msg)
	gm.writeToLogFile(msg)

	// --- DIAGNOSTIC: Log account state after loading from disk ---
	gm.writeToLogFile(fmt.Sprintf("[%s][AUTH-DIAG] Account loaded from disk: AccountID=%s", account.Email, task.AccountID))
	gm.writeToLogFile(fmt.Sprintf("[%s][AUTH-DIAG] accessToken len=%d, refreshToken len=%d, idToken len=%d, visitorId=%s",
		account.Email, len(account.AuthCookies.AccessToken), len(account.AuthCookies.RefreshToken),
		len(account.AuthCookies.IDToken), account.AuthCookies.VisitorID))
	if len(account.AuthCookies.AccessToken) > 40 {
		gm.writeToLogFile(fmt.Sprintf("[%s][AUTH-DIAG] accessToken prefix: %.40s...", account.Email, account.AuthCookies.AccessToken))
	}
	gm.writeToLogFile(fmt.Sprintf("[%s][AUTH-DIAG] JWT: %s", account.Email, validator.FormatJWTDiagnostics(account.AuthCookies.AccessToken)))
	gm.writeToLogFile(fmt.Sprintf("[%s][AUTH-DIAG] ShapeHeaders=%d, AllCookies=%d", account.Email, len(account.ShapeHeaders), len(account.AllCookies)))

	// Check account status
	if account.Status != "logged_in" {
		return fmt.Errorf("account is not logged in (status: %s). Please log in via Accounts tab", account.Status)
	}

	// Check and refresh token if expired
	if gm.accountSetup.IsTokenExpired(account) {
		gm.writeToLogFile(fmt.Sprintf("[%s] Token expired, attempting refresh...", account.Email))
		shapeHeaders, _ := gm.accountSetup.LoadShapeHeaders(account.Email)
		if err := gm.accountSetup.RefreshAccessToken(account, shapeHeaders); err != nil {
			gm.writeToLogFile(fmt.Sprintf("[%s] Token refresh FAILED: %v", account.Email, err))
			return fmt.Errorf("token refresh failed: %w", err)
		}
		// Save refreshed tokens back to account
		gm.accountStorage.SaveAccount(account)
		gm.writeToLogFile(fmt.Sprintf("[%s] Token refreshed OK (prefix: %.20s...)", account.Email, account.AuthCookies.AccessToken))
	} else {
		gm.writeToLogFile(fmt.Sprintf("[%s] Token still valid (prefix: %.20s...)", account.Email, account.AuthCookies.AccessToken))
	}

	gm.writeToLogFile(fmt.Sprintf("[%s] Shape headers: %d keys, AllCookies: %d", account.Email, len(account.ShapeHeaders), len(account.AllCookies)))

	// STEP 2: Load and validate profile
	if task.ProfileID == "" {
		return fmt.Errorf("no profile linked to this task. Please link a profile via 'Edit Profile' button")
	}

	profile, err := gm.profileStorage.LoadProfile(task.ProfileID)
	if err != nil {
		return fmt.Errorf("failed to load profile: %w", err)
	}

	// STEP 3: Preload gate — only run profile sync + ATC preload when needed.
	// Normal restarts skip this entirely; only first-run or after "Clear task data" or
	// after a profile change triggers the full sequence.
	fingerprint := computeProfileFingerprint(task.AccountID, task.ProfileID, profile)
	needsPreload := !task.PreloadComplete || task.PreloadProfileFingerprint != fingerprint

	if needsPreload {
		msg = fmt.Sprintf("[%s] Running preload for profile: %s", account.Email, profile.Name)
		fmt.Printf("🔄 %s\n", msg)
		gm.writeToLogFile(msg)

		origShapeHeaders3 := account.ShapeHeaders
		if gm.cookiePool != nil {
			if sh, _, cid, _, shErr := gm.getShapeHeadersFromBank(); shErr == nil && len(sh) > 0 {
				account.ShapeHeaders = sh
				if cid != "" {
					gm.cookiePool.UnlockCookie(cid)
				}
			}
		}
		syncResult, err := gm.profileValidator.ValidateAndSyncProfileWithRetry(account, profile, task.ProxyGroupID)
		account.ShapeHeaders = origShapeHeaders3
		if err != nil || !syncResult.Success {
			gm.writeToLogFile(fmt.Sprintf("[%s] Profile sync FAILED: err=%v, errors=%v", account.Email, err, syncResult.Errors))
			if scopeErr, ok := err.(*validator.ScopeError); ok && scopeErr.IsScopeError() {
				account.Status = "needs_reauth"
				gm.accountStorage.SaveAccount(account)
				errMsg := fmt.Sprintf("OAuth Scope Issue: %s\n\n"+
					"Current scope: %s\n"+
					"Required scope: %s\n\n"+
					"⚠️  Please re-login this account to upgrade token permissions.\n"+
					"Click 'Log In' button for this account to refresh authentication.",
					scopeErr.Message, scopeErr.Current, scopeErr.Required)
				return fmt.Errorf("token scope insufficient: %s", errMsg)
			}
			if err != nil && strings.Contains(err.Error(), "_ERR_PATTERN_") {
				errMsg := fmt.Sprintf("Address validation failed during cleanup: %v\n\n"+
					"⚠️  This may indicate corrupted address data.\n"+
					"Try manually fixing the profile at Target's website or re-logging in.",
					err)
				return fmt.Errorf("address validation error: %s", errMsg)
			}
			errMsg := fmt.Sprintf("Profile validation failed: %v", err)
			if len(syncResult.Errors) > 0 {
				errMsg = fmt.Sprintf("Profile sync failed: %v", strings.Join(syncResult.Errors, "; "))
			}
			return fmt.Errorf("%s", errMsg)
		}

		if syncResult.ShippingAddressExists {
			fmt.Printf("✓ [%s] Shipping address verified/set\n", account.Email)
		}
		if syncResult.BillingAddressExists {
			fmt.Printf("✓ [%s] Billing address verified/set\n", account.Email)
		}
		if syncResult.PaymentMethodExists {
			fmt.Printf("✓ [%s] Payment method verified/set\n", account.Email)
		}

		// Persist address IDs first so clearCartAtTaskStart can pin the fulfillment field
		if syncResult.ShippingAddressID != "" {
			task.PreloadShippingAddressID = syncResult.ShippingAddressID
		}
		if syncResult.BillingAddressID != "" {
			task.PreloadBillingAddressID = syncResult.BillingAddressID
		}

		// Run full ATC preload: dummy ATC → pre_checkout → stale PI deletion → dummy deletion
		gm.logTaskEvent(task.ID, "🔄 [%s] Running ATC preload...", account.Email)
		if err := gm.clearCartAtTaskStart(task, task.PreloadShippingAddressID, task.PreloadBillingAddressID, profile.ShippingAddress.AddressLine1); err != nil {
			gm.logTaskEvent(task.ID, "⚠️  [%s] ATC preload failed (non-fatal): %v", account.Email, err)
		}
		task.PreloadComplete = true
		task.PreloadProfileFingerprint = fingerprint
		if saveErr := gm.taskStorage.SaveTask(task); saveErr != nil {
			gm.writeToLogFile(fmt.Sprintf("[%s] Failed to save preload state: %v", account.Email, saveErr))
		}
	} else {
		msg = fmt.Sprintf("[%s] Preload up-to-date — skipping profile sync", account.Email)
		fmt.Printf("✅ %s\n", msg)
		gm.writeToLogFile(msg)
	}

	// --- DIAGNOSTIC: Log account state AFTER validation (to detect if token was invalidated) ---
	gm.writeToLogFile(fmt.Sprintf("[%s][AUTH-DIAG-POST] JWT after validation: %s", account.Email, validator.FormatJWTDiagnostics(account.AuthCookies.AccessToken)))
	gm.writeToLogFile(fmt.Sprintf("[%s][AUTH-DIAG-POST] accessToken len=%d (same as before? check prefix)", account.Email, len(account.AuthCookies.AccessToken)))

	msg = fmt.Sprintf("[%s] Profile validated and synced for task %s", account.Email, task.ID)
	fmt.Printf("✅ %s\n", msg)
	gm.writeToLogFile(msg)

	// Clear cached proxy/UA
	task.Proxy = ""
	task.UserAgent = ""

	// Update status to waiting, clear any stale badge from a previous run
	task.Status = "waiting"
	task.StatusText = ""
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to update task: %w", err)
	}
	runtime.EventsEmit(gm.ctx, "tasks:updated", nil)

	// Create individual context for this task
	ctx, cancel := context.WithCancel(context.Background())

	// Store cancel function
	gm.taskContextsMu.Lock()
	gm.taskContexts[task.ID] = cancel
	gm.taskContextsMu.Unlock()

	// Create task logger for persistent logging
	taskLogger, err := logger.NewTaskLogger(task.ID, gm.dataDir)
	if err != nil {
		fmt.Printf("⚠️  Failed to create task logger: %v\n", err)
	} else {
		gm.taskLogsMutex.Lock()
		gm.taskLoggers[task.ID] = taskLogger
		gm.taskLogsMutex.Unlock()

		// Log task start
		taskLogger.LogEvent("🚀", "TASK STARTED", fmt.Sprintf("Task %s started for %s", task.ID, account.Email))
	}

	// Mark as running
	gm.tasksRunning = true

	// Spawn worker
	gm.tasksWg.Add(1)
	go gm.spawnTaskWorker(ctx, task)

	fmt.Printf("✅ Task started: %s (Profile: %s)\n", account.Email, profile.Name)
	gm.AddGlobalLog(fmt.Sprintf("✅ Started task: %s (Profile: %s)", account.Email, profile.Name))

	return nil
}

// setupProfileForAccount creates address and payment IDs for account if first time using profile
func (gm *GUIManager) setupProfileForAccount(account *storage.Account, profile *storage.Profile) error {
	needsSave := false

	// Check if shipping address ID exists for this account
	if profile.AddressIDs == nil {
		profile.AddressIDs = make(map[string]string)
	}

	if profile.AddressIDs[account.ID] == "" {
		fmt.Printf("   📍 Creating shipping address for account %s...\n", account.Email)

		// Load Shape headers
		shapeHeaders, err := gm.accountSetup.LoadShapeHeaders(account.Email)
		if err != nil {
			return fmt.Errorf("failed to load Shape headers: %w", err)
		}

		// Call Target API to create shipping address
		addressID, err := gm.profileSetup.CreateShippingAddress(account, profile, shapeHeaders)
		if err != nil {
			return fmt.Errorf("failed to create shipping address: %w", err)
		}

		// Store address ID in profile
		profile.AddressIDs[account.ID] = addressID
		needsSave = true
		fmt.Printf("   ✅ Shipping address created (ID: %s)\n", addressID)
	} else {
		fmt.Printf("   ✅ Shipping address already exists (ID: %s)\n", profile.AddressIDs[account.ID])
	}

	// Check if payment method ID exists for this account
	if profile.PaymentIDs == nil {
		profile.PaymentIDs = make(map[string]string)
	}

	if profile.PaymentIDs[account.ID] == "" {
		fmt.Printf("   💳 Creating payment method for account %s...\n", account.Email)

		// Load Shape headers
		shapeHeaders, err := gm.accountSetup.LoadShapeHeaders(account.Email)
		if err != nil {
			return fmt.Errorf("failed to load Shape headers: %w", err)
		}

		// Call Target API to create payment method
		paymentID, err := gm.profileSetup.CreatePaymentMethod(account, profile, shapeHeaders)
		if err != nil {
			return fmt.Errorf("failed to create payment method: %w", err)
		}

		// Store payment ID in profile
		profile.PaymentIDs[account.ID] = paymentID
		needsSave = true
		fmt.Printf("   ✅ Payment method created (ID: %s)\n", paymentID)
	} else {
		fmt.Printf("   ✅ Payment method already exists (ID: %s)\n", profile.PaymentIDs[account.ID])
	}

	// Save profile if IDs were added
	if needsSave {
		if err := gm.profileStorage.SaveProfile(profile); err != nil {
			return fmt.Errorf("failed to save profile with IDs: %w", err)
		}
		fmt.Printf("   💾 Profile updated with account-specific IDs\n")
	}

	return nil
}

// StopAllTasks stops all running task workers.
//
// Important: the mutex is released BEFORE the tasksWg.Wait() so other subsystems
// (and a concurrent `manager.Close()` call from the shutdown path) don't block on
// `gm.mu` during the 10-second worker drain. The `tasksRunning` flag is flipped to
// false up-front so any re-entrant call early-returns as a no-op — this prevents
// the double-wait scenario where `performShutdown` calls StopAllTasks and then
// `manager.Close()` tries to call it again.
func (gm *GUIManager) StopAllTasks() error {
	gm.mu.Lock()
	if !gm.tasksRunning {
		gm.mu.Unlock()
		return fmt.Errorf("no tasks are currently running")
	}

	// Flip the flag early so subsequent calls are no-ops.
	gm.tasksRunning = false

	fmt.Println("🛑 Stopping all tasks...")
	gm.mu.Unlock()

	// Cancel all individual task contexts (no manager mutex needed — taskContextsMu is fine-grained).
	gm.taskContextsMu.Lock()
	for _, cancel := range gm.taskContexts {
		cancel()
	}
	gm.taskContexts = make(map[string]context.CancelFunc)
	gm.taskContextsMu.Unlock()

	// Update all task statuses to stopped (including stale statuses).
	tasks, _ := gm.taskStorage.LoadAllTasks()
	fmt.Println("🔄 Resetting all task statuses to stopped...")
	for _, task := range tasks {
		if task.Status == "waiting" || task.Status == "running" {
			task.Status = "stopped"
			gm.taskStorage.SaveTask(task)
		}
	}

	// Wait for all workers to complete with a hard 10s cap.
	// The manager mutex is NOT held during the wait — see function doc.
	done := make(chan struct{})
	go func() {
		gm.tasksWg.Wait()
		close(done)
	}()

	select {
	case <-done:
		fmt.Println("✅ All workers stopped gracefully")
	case <-time.After(10 * time.Second):
		// Workers didn't exit — likely stuck in a non-cancellable HTTP call in
		// checkout_worker.go. The 15s shutdown watchdog in app.go beforeClose()
		// will force-kill the process if we're inside a shutdown flow. Outside
		// of shutdown, the leaked worker eventually finishes its HTTP timeout
		// and exits on its own.
		fmt.Println("⚠️  Timeout waiting for workers - leaving goroutines to drain; shutdown watchdog will force-exit if needed")
	}

	// Log to global event log for Dashboard.
	gm.AddGlobalLog("🛑 Stopped all tasks")

	return nil
}

// RestartTask stops a running task then starts it fresh, regardless of current state.
// Safe to call on already-stopped tasks — StopTask is a no-op in that case.
func (gm *GUIManager) RestartTask(taskID string) error {
	if err := gm.StopTask(taskID); err != nil {
		return fmt.Errorf("restart stop phase: %w", err)
	}
	return gm.StartTask(taskID)
}

// StopTask stops a single task by ID
func (gm *GUIManager) StopTask(taskID string) error {
	// NOTE: gm.mu.Lock() removed so bulk stops don't serialize on the manager-wide mutex.
	// Previously this lock was held across the full 5-second cancel-wait timeout, which
	// meant 50 parallel stops took 50 × 5s = 250s wall-clock (one timeout at a time).
	// All operations here are already thread-safe:
	// - taskContextsMu is a separate fine-grained lock for the context map
	// - cancel() is thread-safe (context.CancelFunc can be called from any goroutine)
	// - taskStorage.LoadTask / SaveTask is per-file disk I/O
	// - accountStorage.LoadAccount is per-file disk I/O
	// - taskLogsMutex has its own dedicated lock for the loggers map
	// Matches the same pattern StartTask already uses (see comment at ~line 1183).

	// Get the cancel function
	gm.taskContextsMu.Lock()
	cancel, exists := gm.taskContexts[taskID]
	gm.taskContextsMu.Unlock()

	if !exists {
		// Task not in memory (stale status) - just update status to stopped
		fmt.Printf("⚠️  Task %s not found in active contexts (stale status), resetting to stopped\n", taskID)
		task, err := gm.taskStorage.LoadTask(taskID)
		if err == nil {
			task.Status = "stopped"
			gm.taskStorage.SaveTask(task)
		}
		return nil
	}

	// Cancel the context
	cancel()

	// Wait for goroutine to cleanup (with timeout)
	timeout := time.After(5 * time.Second)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-timeout:
			// Timeout - force remove from map
			gm.taskContextsMu.Lock()
			delete(gm.taskContexts, taskID)
			gm.taskContextsMu.Unlock()

			fmt.Printf("⚠️  Task stop timeout - forced cleanup for %s\n", taskID)
			fmt.Printf("   This indicates the task goroutine is not responding to cancellation\n")
			fmt.Printf("   Possible causes:\n")
			fmt.Printf("   - Blocked network call without context check\n")
			fmt.Printf("   - Channel send/receive deadlock\n")
			fmt.Printf("   - Missing context.Done() checks in long-running operations\n")

		case <-ticker.C:
			// Check if task removed itself from map
			gm.taskContextsMu.RLock()
			_, stillExists := gm.taskContexts[taskID]
			gm.taskContextsMu.RUnlock()

			if !stillExists {
				// Task cleaned up successfully
				goto cleanup
			}
			continue
		}
		break
	}

cleanup:
	// Update task status
	task, err := gm.taskStorage.LoadTask(taskID)
	if err == nil {
		// Load account for logging
		account, err := gm.accountStorage.LoadAccount(task.AccountID)
		if err == nil {
			task.Status = "stopped"
			gm.taskStorage.SaveTask(task)
			fmt.Printf("🛑 Stopped task: %s\n", account.Email)
			gm.AddGlobalLog(fmt.Sprintf("🛑 Stopped task: %s", account.Email))

			// Close task logger
			gm.taskLogsMutex.Lock()
			if taskLogger, exists := gm.taskLoggers[taskID]; exists {
				taskLogger.LogEvent("🛑", "TASK STOPPED", fmt.Sprintf("Task %s stopped", taskID))
				taskLogger.Close()
				delete(gm.taskLoggers, taskID)
			}
			gm.taskLogsMutex.Unlock()
		}
	}

	// Check if any tasks are still running
	gm.taskContextsMu.RLock()
	stillRunning := len(gm.taskContexts) > 0
	gm.taskContextsMu.RUnlock()

	if !stillRunning {
		gm.tasksRunning = false
	}

	return nil
}

// stopTaskUnsafe stops a task without acquiring mutex (internal helper)
func (gm *GUIManager) stopTaskUnsafe(taskID string) error {
	// Get the cancel function
	gm.taskContextsMu.Lock()
	cancel, exists := gm.taskContexts[taskID]
	if !exists {
		gm.taskContextsMu.Unlock()
		// Task not running, that's ok
		return nil
	}

	// Remove from map and cancel
	delete(gm.taskContexts, taskID)
	gm.taskContextsMu.Unlock()

	// Cancel the task's context
	cancel()

	// Update task status
	task, err := gm.taskStorage.LoadTask(taskID)
	if err == nil {
		task.Status = "stopped"
		gm.taskStorage.SaveTask(task)
	}

	// Check if any tasks are still running
	gm.taskContextsMu.RLock()
	stillRunning := len(gm.taskContexts) > 0
	gm.taskContextsMu.RUnlock()

	if !stillRunning {
		gm.tasksRunning = false
	}

	return nil
}

// DeleteTask permanently deletes a task
func (gm *GUIManager) DeleteTask(taskID string) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	// Check if task exists
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found")
	}

	// Stop task if running
	gm.taskContextsMu.RLock()
	_, isRunning := gm.taskContexts[taskID]
	gm.taskContextsMu.RUnlock()

	if isRunning {
		if err := gm.stopTaskUnsafe(taskID); err != nil {
			return fmt.Errorf("failed to stop task before deletion: %w", err)
		}
	}

	// Remove from all task groups
	allGroups := gm.TaskGroupStorage.GetAll()
	for _, group := range allGroups {
		for _, tid := range group.TaskIDs {
			if tid == taskID {
				if err := gm.TaskGroupStorage.RemoveTask(group.ID, taskID); err != nil {
					// Log error but continue deletion
					fmt.Printf("⚠️  Warning: failed to remove task from group %s: %v\n", group.Name, err)
				}
			}
		}
	}

	// Delete task file from storage
	if err := gm.taskStorage.DeleteTask(taskID); err != nil {
		return fmt.Errorf("failed to delete task file: %w", err)
	}

	// Log deletion
	account, err := gm.accountStorage.LoadAccount(task.AccountID)
	if err == nil {
		fmt.Printf("🗑️  Deleted task: %s\n", account.Email)
		gm.AddGlobalLog(fmt.Sprintf("🗑️  Deleted task: %s", account.Email))
	}

	return nil
}

// ClearTaskCookies clears authentication cookies for a specific task
// This forces manual browser login on next task start while preserving
// all other task data (addresses, payment, proxy, SKUs)
func (gm *GUIManager) ClearTaskCookies(taskID string) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	// Load the task
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	// Load the account
	account, err := gm.accountStorage.LoadAccount(task.AccountID)
	if err != nil {
		return fmt.Errorf("account not found: %w", err)
	}

	// Step 1: Clear tokens from account
	account.AuthCookies.AccessToken = ""
	account.AuthCookies.RefreshToken = ""
	account.AuthCookies.IDToken = ""
	account.AuthCookies.ExpiresAt = "" // CRITICAL - triggers IsTokenExpired()
	account.Status = "logged_out"

	// Save updated account
	if err := gm.accountStorage.SaveAccount(account); err != nil {
		return fmt.Errorf("failed to save account: %w", err)
	}

	// Step 2: Clear any cached data (file-based storage is already updated in Step 1)
	fmt.Printf("   ✅ Cleared account data for %s\n", account.Email)

	fmt.Printf("✅ Cleared cookies for task %s (%s)\n", taskID, account.Email)
	fmt.Printf("   Manual browser login will be required on next task start\n")

	return nil
}

// UpdateTaskSKUs updates the allowed SKU list for a specific task
func (gm *GUIManager) UpdateTaskSKUs(taskID string, allowedSKUs []string) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	// Load the task
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	// Load account for logging
	account, err := gm.accountStorage.LoadAccount(task.AccountID)
	if err != nil {
		return fmt.Errorf("account not found: %w", err)
	}

	// Update AllowedSKUs
	task.AllowedSKUs = allowedSKUs

	// Save updated task
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}

	skuInfo := "all SKUs"
	if len(allowedSKUs) > 0 {
		skuInfo = fmt.Sprintf("%d SKUs: %v", len(allowedSKUs), allowedSKUs)
	}
	fmt.Printf("✅ Updated SKU list for task %s (%s) - monitoring %s\n",
		taskID, account.Email, skuInfo)

	return nil
}

// UpdateTaskQuantity updates the checkout quantity for a task
func (gm *GUIManager) UpdateTaskQuantity(taskID string, quantity int) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	// Load the task
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	// Validate quantity (must be at least 1)
	if quantity <= 0 {
		quantity = 1
	}

	// Update quantity
	task.Quantity = quantity

	// Save updated task
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}

	fmt.Printf("✅ Updated quantity for task %s - set to %d\n", taskID, quantity)
	return nil
}

// UpdateTaskMaxCheckoutAttempts updates the max checkout attempts for a task
func (gm *GUIManager) UpdateTaskMaxCheckoutAttempts(taskID string, maxAttempts int) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	// Load the task
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	// Update max checkout attempts (0 = unlimited)
	if maxAttempts < 0 {
		maxAttempts = 0
	}
	task.MaxCheckoutAttempts = maxAttempts

	// Save updated task
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}

	fmt.Printf("✅ Updated max checkout attempts for task %s - set to %d\n", taskID, maxAttempts)
	return nil
}

// UpdateTaskStopAfterSuccess updates the stop-after-success flag for a task
func (gm *GUIManager) UpdateTaskStopAfterSuccess(taskID string, stopAfterSuccess bool) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	// Load the task
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	// Update stop after success flag
	task.StopAfterSuccess = stopAfterSuccess

	// Save updated task
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}

	fmt.Printf("✅ Updated stop-after-success for task %s - set to %v\n", taskID, stopAfterSuccess)
	return nil
}

// UpdateTask updates account, profile, and SKUs for a task
func (gm *GUIManager) UpdateTask(taskID, accountID, profileID string, allowedSKUs []string, quantity int) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	// Load task
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("failed to load task: %w", err)
	}

	// Prevent editing running tasks
	if task.Status == "running" || task.Status == "waiting" {
		return fmt.Errorf("cannot edit task while running - stop task first")
	}

	// Validate new account exists
	newAccount, err := gm.accountStorage.LoadAccount(accountID)
	if err != nil {
		return fmt.Errorf("invalid account: %w", err)
	}

	// Validate new profile exists (if provided)
	if profileID != "" {
		_, err := gm.profileStorage.LoadProfile(profileID)
		if err != nil {
			return fmt.Errorf("invalid profile: %w", err)
		}
	}

	// Get old account for logging
	oldAccount, _ := gm.accountStorage.LoadAccount(task.AccountID)
	oldAccountEmail := "Unknown"
	if oldAccount != nil {
		oldAccountEmail = oldAccount.Email
	}

	// Update task fields
	task.AccountID = accountID
	task.ProfileID = profileID
	task.AllowedSKUs = allowedSKUs

	// Update quantity (default to 1 if invalid)
	if quantity <= 0 {
		quantity = 1
	}
	task.Quantity = quantity

	// Save task
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}

	fmt.Printf("✅ Updated task: %s → %s\n", oldAccountEmail, newAccount.Email)
	return nil
}

// BulkUpdateTask updates a single task with partial updates (for bulk operations)
func (gm *GUIManager) BulkUpdateTask(taskID string, updates map[string]interface{}) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("failed to load task: %w", err)
	}

	if task.Status == "running" || task.Status == "waiting" {
		return fmt.Errorf("cannot edit running task")
	}

	// Update only fields present in updates map
	if accountID, ok := updates["accountId"].(string); ok && accountID != "" {
		_, err := gm.accountStorage.LoadAccount(accountID)
		if err != nil {
			return fmt.Errorf("invalid account: %w", err)
		}
		task.AccountID = accountID
	}

	if profileID, ok := updates["profileId"].(string); ok && profileID != "" {
		_, err := gm.profileStorage.LoadProfile(profileID)
		if err != nil {
			return fmt.Errorf("invalid profile: %w", err)
		}
		task.ProfileID = profileID
	}

	if skus, ok := updates["allowedSKUs"].([]interface{}); ok && len(skus) > 0 {
		skuStrings := make([]string, len(skus))
		for i, s := range skus {
			if str, ok := s.(string); ok {
				skuStrings[i] = str
			}
		}
		task.AllowedSKUs = skuStrings
	}

	if quantity, ok := updates["quantity"].(int); ok && quantity > 0 {
		task.Quantity = quantity
	} else if quantity, ok := updates["quantity"].(float64); ok && quantity > 0 {
		task.Quantity = int(quantity)
	}

	if maxAttempts, ok := updates["maxCheckoutAttempts"].(float64); ok {
		task.MaxCheckoutAttempts = int(maxAttempts)
	}

	if proxyGroupID, ok := updates["proxyGroupID"].(string); ok {
		task.ProxyGroupID = proxyGroupID
	}

	if stopAfterSuccess, ok := updates["stopAfterSuccess"].(bool); ok {
		task.StopAfterSuccess = stopAfterSuccess
	}

	if fastMode, ok := updates["fastMode"].(bool); ok {
		task.FastMode = fastMode
	}

	if stopOnATC, ok := updates["stopOnATC"].(bool); ok {
		task.StopOnATC = stopOnATC
	}

	if v, ok := updates["rateLimitRetryPerProxy"].(float64); ok {
		task.RateLimitRetryPerProxy = int(v)
	}
	if v, ok := updates["rateLimitProxySwitches"].(float64); ok {
		task.RateLimitProxySwitches = int(v)
	}
	if rateLimitProxyGroupId, ok := updates["rateLimitProxyGroupId"].(string); ok {
		task.RateLimitProxyGroupID = rateLimitProxyGroupId
	}
	if v, ok := updates["shapeBlockMaxRetries"].(float64); ok {
		task.ShapeBlockMaxRetries = int(v)
	}

	return gm.taskStorage.SaveTask(task)
}

// BulkUpdateMonitorTaskConfig updates monitor-specific fields on a single monitor task.
func (gm *GUIManager) BulkUpdateMonitorTaskConfig(taskID string, updates map[string]interface{}) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("failed to load task: %w", err)
	}
	if task.TaskType != "monitor" {
		return fmt.Errorf("task %s is not a monitor task", taskID)
	}
	if task.Status == "running" || task.Status == "waiting" {
		return fmt.Errorf("cannot edit running task")
	}
	if task.MonitorConfig == nil {
		task.MonitorConfig = &storage.MonitorConfig{}
	}

	if skus, ok := updates["skus"].([]interface{}); ok && len(skus) > 0 {
		skuStrings := make([]string, 0, len(skus))
		for _, s := range skus {
			if str, ok := s.(string); ok && str != "" {
				skuStrings = append(skuStrings, str)
			}
		}
		if len(skuStrings) > 0 {
			task.MonitorConfig.SKUs = skuStrings
		}
	}
	if proxyGroupID, ok := updates["proxyGroupID"].(string); ok && proxyGroupID != "" {
		task.MonitorConfig.ProxyGroupID = proxyGroupID
	}
	if delay, ok := updates["monitorDelay"].(float64); ok && delay > 0 {
		task.MonitorConfig.MonitorDelay = int(delay)
	}

	return gm.taskStorage.SaveTask(task)
}

// LoadTask loads a task by ID (helper for UI)
func (gm *GUIManager) LoadTask(taskID string) (*storage.Task, error) {
	return gm.taskStorage.LoadTask(taskID)
}

// UpdateTaskFastMode updates the fast mode setting for a specific task
func (gm *GUIManager) UpdateTaskFastMode(taskID string, fastMode bool) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	// Load the task
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	// Load account for logging
	account, err := gm.accountStorage.LoadAccount(task.AccountID)
	if err != nil {
		return fmt.Errorf("account not found: %w", err)
	}

	// Update FastMode
	task.FastMode = fastMode

	// Save updated task
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}

	modeStatus := "disabled"
	if fastMode {
		modeStatus = "enabled (Buy Now - 53% faster)"
	}
	fmt.Printf("✅ Updated Fast Mode for task %s (%s) - %s\n",
		taskID, account.Email, modeStatus)

	return nil
}

// UpdateTaskStopOnATC updates the stop-on-ATC flag for a task.
// When set, the task stops after ATC (success → atc_success badge, failure → atc_failed badge).
func (gm *GUIManager) UpdateTaskStopOnATC(taskID string, stopOnATC bool) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	task.StopOnATC = stopOnATC

	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}

	fmt.Printf("✅ Updated StopOnATC for task %s - %v\n", taskID, stopOnATC)
	return nil
}

// UpdateTaskProxyGroup sets (or clears) the proxy group a checkout task pulls
// proxies from. Empty groupID means "localhost (direct)".
func (gm *GUIManager) UpdateTaskProxyGroup(taskID, groupID string) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	task.ProxyGroupID = groupID
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}

	if groupID == "" {
		fmt.Printf("✅ Task %s proxy group cleared (localhost/direct)\n", taskID)
	} else {
		fmt.Printf("✅ Task %s proxy group set to %s\n", taskID, groupID)
	}
	return nil
}

// UpdateTaskRateLimitSettings saves all three 429 retry config fields atomically.
func (gm *GUIManager) UpdateTaskRateLimitSettings(taskID string, retryPerProxy int, proxySwitches int, proxyGroupID string) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	task.RateLimitRetryPerProxy = retryPerProxy
	task.RateLimitProxySwitches = proxySwitches
	task.RateLimitProxyGroupID = proxyGroupID
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}
	return nil
}

// UpdateTaskShapeBlockMaxRetries saves the per-task shape block proxy rotation limit.
func (gm *GUIManager) UpdateTaskShapeBlockMaxRetries(taskID string, shapeBlockMaxRetries int) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	task.ShapeBlockMaxRetries = shapeBlockMaxRetries
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}
	return nil
}

// UpdateTaskAddressRedirect saves the change-address-on-submit settings for a task.
func (gm *GUIManager) UpdateTaskAddressRedirect(taskID string, changeAddressOnSubmit bool, masterAddressProfileID string) error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}

	task.ChangeAddressOnSubmit = changeAddressOnSubmit
	task.MasterAddressProfileID = masterAddressProfileID
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}
	fmt.Printf("✅ Updated AddressRedirect for task %s — enabled=%v profile=%s\n", taskID, changeAddressOnSubmit, masterAddressProfileID)
	return nil
}

// PickTaskProxy returns proxies[attempt % len(group)] from the task's proxy group.
// Pass rand.Int() for a random initial pick; pass an incrementing attempt counter
// for retry rotation. Wraps indefinitely — never errors from exhaustion.
// Returns empty string if the task has no proxy group (localhost/direct).
// Errors only if the group is explicitly set but empty / not found / unreadable.
func (gm *GUIManager) PickTaskProxy(task *storage.Task, attempt int) (string, error) {
	if task == nil || task.ProxyGroupID == "" {
		return "", nil
	}
	proxies, err := gm.resolveProxies("group:" + task.ProxyGroupID)
	if err != nil {
		return "", fmt.Errorf("proxy group not found or empty: %w", err)
	}
	if len(proxies) == 0 {
		return "", fmt.Errorf("proxy group empty")
	}
	if attempt < 0 {
		attempt = 0
	}
	return proxies[attempt%len(proxies)], nil
}

// ClearTaskData resets preload state and checkout attempt counters for a task,
// forcing a full preload (ValidateAndSyncProfile + ATC) on the next task start.
func (gm *GUIManager) ClearTaskData(taskID string) error {
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}
	task.PreloadComplete = false
	task.PreloadProfileFingerprint = ""
	task.ResetAllCheckoutAttempts()
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return err
	}

	// Surface in the log feed so the user can see preload will re-run next start.
	label := task.AccountID
	if account, accErr := gm.accountStorage.LoadAccount(task.AccountID); accErr == nil {
		label = account.Email
	}
	msg := fmt.Sprintf("🧹 [%s] Task data cleared — full preload will run on next start", label)
	fmt.Println(msg)
	gm.AddGlobalLog(msg)
	gm.writeToLogFile(msg)
	gm.logTaskEvent(task.ID, "🧹 [%s] Task data cleared — full preload will run on next start", label)
	return nil
}

// computeProfileFingerprint returns a string that changes whenever the profile's
// shipping address, billing address, or card changes. Used to detect profile edits
// between task runs so the preload can be re-triggered automatically.
func computeProfileFingerprint(accountID, profileID string, profile *storage.Profile) string {
	parts := []string{
		accountID,
		profileID,
		profile.ShippingAddress.AddressLine1,
		profile.ShippingAddress.City,
		profile.ShippingAddress.State,
		profile.ShippingAddress.ZipCode,
		profile.BillingAddress.AddressLine1,
		profile.BillingAddress.City,
		profile.BillingAddress.State,
		profile.BillingAddress.ZipCode,
		profile.CardInfo.CardNumber,
		profile.CardInfo.ExpiryMonth,
		profile.CardInfo.ExpiryYear,
	}
	return strings.Join(parts, "|")
}

// SetTaskType updates the task_type field for a task.
func (gm *GUIManager) SetTaskType(taskID, taskType string) error {
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}
	task.TaskType = taskType
	if err := gm.taskStorage.ValidateTask(task); err != nil {
		return fmt.Errorf("invalid task type: %w", err)
	}
	return gm.taskStorage.SaveTask(task)
}

// StartHarvesters starts N cookie harvester processes based on settings
func (gm *GUIManager) StartHarvesters() error {
	gm.mu.Lock()
	// Will manually unlock before starting watchdog (prevents deadlock)

	// Check if already running
	if gm.harvesterStatus == "running" {
		gm.mu.Unlock()
		return fmt.Errorf("harvesters are already running")
	}

	// Get harvester count from settings
	harvesterCount := gm.botSettings.HarvesterCount
	targetMonitor := gm.botSettings.TargetMonitor
	harvesterEngine := gm.botSettings.HarvesterEngine

	if harvesterCount < 1 || harvesterCount > 10 {
		harvesterCount = 3 // Fallback to default
	}

	// Special case: API harvester doesn't spawn processes
	// CHECK UseAPI BOOLEAN, NOT HarvesterEngine
	if gm.botSettings.UseAPI {
		// Check module permission for API harvester
		client := gm.serverClient
		if client != nil && !client.IsModuleEnabled("api_harvester") {
			gm.mu.Unlock()
			return fmt.Errorf("API harvester module is not enabled for your license")
		}

		fmt.Printf("[API Harvester] Starting ClearCaptcha Shape API harvester\n")

		// Load proxies from assigned proxy group
		proxies := gm.loadProxiesForGroup(gm.botSettings.ShapeAPIProxyGroupID)
		if len(proxies) == 0 {
			gm.mu.Unlock()
			return fmt.Errorf("no proxies in selected proxy group for API harvester")
		}
		fmt.Printf("[API Harvester] Loaded %d proxies from group %s\n", len(proxies), gm.botSettings.ShapeAPIProxyGroupID)

		// Create and start API harvester
		gm.apiHarvester = NewAPIHarvester(gm, gm.serverClient, proxies, gm.shapeSidecar)
		gm.apiHarvester.Start(context.Background())

		gm.harvesterStatus = "running"
		gm.AddGlobalLog("[API Harvester] Shape API harvester started")
		gm.mu.Unlock()
		return nil
	}

	// Select binary/script based on engine setting
	var harvesterPath string
	var isNodeScript bool

	switch harvesterEngine {
	case "playwright":
		harvesterPath = filepath.Join(gm.exeDir, "playwright_harvester", "shape_harvester_playwright.exe")
		fmt.Printf("🎭 Using Playwright+Patchright harvester (Experimental)\n")
		isNodeScript = false
		// Check if binary exists
		if _, err := os.Stat(harvesterPath); os.IsNotExist(err) {
			gm.mu.Unlock()
			return fmt.Errorf("harvester binary not found: %s\nMake sure the harvester is built and in the correct location", harvesterPath)
		}
	case "cdp":
		harvesterPath = filepath.Join(gm.exeDir, "cdp_harvester", "cdp_harvester.js")
		fmt.Printf("🌐 Using CDP chrome-remote-interface harvester (Experimental - CDP-Minimal)\n")
		isNodeScript = true
		// Check if script exists
		if _, err := os.Stat(harvesterPath); os.IsNotExist(err) {
			gm.mu.Unlock()
			return fmt.Errorf("harvester script not found: %s\nMake sure the harvester is built and in the correct location", harvesterPath)
		}
	case "chromedp":
		// Extract embedded harvester
		extractedPath, err := harvester.ExtractHarvester()
		if err != nil {
			gm.mu.Unlock()
			return fmt.Errorf("failed to extract embedded harvester: %w", err)
		}
		harvesterPath = extractedPath
		fmt.Printf("🔧 Using ChromeDP harvester (Embedded)\n")
		isNodeScript = false
	default: // "gorod"
		// Extract embedded harvester
		extractedPath, err := harvester.ExtractHarvester()
		if err != nil {
			gm.mu.Unlock()
			return fmt.Errorf("failed to extract embedded harvester: %w", err)
		}
		harvesterPath = extractedPath
		fmt.Printf("🚀 Using Go-Rod harvester (Embedded)\n")
		isNodeScript = false
	}

	// Verify binary path and log
	absPath, _ := filepath.Abs(harvesterPath)
	fileInfo, _ := os.Stat(harvesterPath)
	fmt.Printf("   📍 Binary path: %s\n", absPath)
	fmt.Printf("   📊 Binary size: %d bytes\n", fileInfo.Size())
	fmt.Printf("   ✅ Binary verified\n\n")

	fmt.Printf("🌱 Starting %d Shape cookie harvester(s)...\n", harvesterCount)
	fmt.Printf("   Binary: %s\n", harvesterPath)
	fmt.Printf("   Engine: %s\n", harvesterEngine)
	fmt.Printf("   Target Monitor: %d (0=auto, 1-3=specific)\n", targetMonitor)
	fmt.Println()

	// Load proxies from settings (NEW: Proxy Group integration)
	var proxies []string

	// Get active harvester's proxy group ID (declared outside if-else for later use in env vars)
	var proxyGroupID string
	switch gm.botSettings.HarvesterEngine {
	case "gorod":
		proxyGroupID = gm.botSettings.GoRodProxyGroupID
	case "chromedp":
		proxyGroupID = gm.botSettings.ChromeDPProxyGroupID
	case "playwright":
		proxyGroupID = gm.botSettings.PlaywrightProxyGroupID
	case "cdp":
		proxyGroupID = gm.botSettings.CDPProxyGroupID
	case "api":
		proxyGroupID = gm.botSettings.ShapeAPIProxyGroupID
	}

	if gm.botSettings.UseLocalhost {
		proxies = []string{}
		fmt.Println("🏠 Harvester Mode: LOCALHOST (no proxies)")
	} else {
		// Load from proxy group if assigned
		if proxyGroupID != "" && gm.ProxyGroupStorage != nil {
			if group, err := gm.ProxyGroupStorage.Get(proxyGroupID); err == nil {
				// Convert storage.Proxy to string format (host:port:username:password)
				for _, p := range group.Proxies {
					proxyStr := fmt.Sprintf("%s:%d:%s:%s", p.Host, p.Port, p.Username, p.Password)
					proxies = append(proxies, proxyStr)
				}
				fmt.Printf("🌐 Harvester Mode: PROXY GROUP '%s' (%d proxies from GUI settings)\n",
					group.Name, len(proxies))
			} else {
				fmt.Printf("⚠️  Failed to load proxy group '%s': %v\n", proxyGroupID, err)
			}
		}

		// Fallback: ProxyInput field
		if len(proxies) == 0 {
			proxies = gm.botSettings.ParseProxies()
			if len(proxies) > 0 {
				fmt.Printf("📝 Using proxies from ProxyInput field (%d proxies)\n", len(proxies))
			}
		}

		// Final fallback: proxiesMain.txt
		if len(proxies) == 0 {
			proxiesFile := filepath.Join(gm.dataDir, "proxiesMain.txt")
			if fileProxies, err := loadProxiesFromFile(proxiesFile); err == nil && len(fileProxies) > 0 {
				proxies = fileProxies
				fmt.Printf("📁 Using proxies from proxiesMain.txt (fallback - %d proxies)\n", len(fileProxies))
			} else {
				fmt.Println("🏠 Harvester Mode: LOCALHOST (no proxies configured)")
			}
		}
	}

	// Write proxies to proxiesMain.txt for harvester processes
	proxiesFile := filepath.Join(gm.dataDir, "proxiesMain.txt")
	if len(proxies) > 0 {
		if err := writeProxiesToFile(proxies, proxiesFile); err != nil {
			return fmt.Errorf("failed to write proxies to file: %w", err)
		}
		fmt.Printf("📝 Wrote %d proxies to proxiesMain.txt\n", len(proxies))
	} else {
		// Write placeholder so harvester binary can open the file
		// (binary uses PROXY_START_INDEX=-1 for localhost mode after loading)
		if err := writeProxiesToFile([]string{"127.0.0.1:0:placeholder:placeholder"}, proxiesFile); err != nil {
			return fmt.Errorf("failed to write placeholder proxies file: %w", err)
		}
	}

	// Distribute proxies evenly across harvesters
	proxyRanges := distributeProxies(proxies, harvesterCount)

	// Detect monitors
	monitors, err := screen.GetAllMonitors()
	if err != nil {
		fmt.Printf("⚠️  Warning: Could not detect monitors: %v\n", err)
		fmt.Println("   Using fallback positioning")
		monitors = nil
	} else {
		fmt.Printf("🖥️  Detected %d monitor(s):\n", len(monitors))
		for _, m := range monitors {
			fmt.Printf("   %s at (%d, %d)\n", m.Name, m.X, m.Y)
		}
	}

	// Initialize slice to track commands
	gm.harvesterCmds = make([]*exec.Cmd, 0, harvesterCount)

	// Initialize last harvest times for all harvesters
	gm.harvesterMutex.Lock()
	gm.lastHarvestTimes = make(map[int]time.Time)
	for i := 1; i <= harvesterCount; i++ {
		gm.lastHarvestTimes[i] = time.Now() // Give initial grace period
	}
	gm.harvesterMutex.Unlock()

	// Spawn N harvester processes
	for i := 1; i <= harvesterCount; i++ {
		proxyRange := proxyRanges[i-1]

		fmt.Printf("[Harvester #%d] Spawning process...\n", i)
		fmt.Printf("   Proxy Range: %d-%d (%d proxies)\n",
			proxyRange.StartIndex, proxyRange.EndIndex, proxyRange.Count)

		// Create command (Node.js script or binary)
		var cmd *exec.Cmd
		if isNodeScript {
			cmd = exec.Command("node", harvesterPath)
			cmd.Dir = filepath.Dir(harvesterPath) // Set working directory to script's directory
		} else {
			cmd = exec.Command(harvesterPath)
			cmd.Dir = gm.dataDir
		}

		// Build environment variables
		env := []string{
			fmt.Sprintf("HARVESTER_ID=%d", i),
			fmt.Sprintf("HARVESTER_TOTAL=%d", harvesterCount),
			fmt.Sprintf("PROXY_START_INDEX=%d", proxyRange.StartIndex),
			fmt.Sprintf("PROXY_END_INDEX=%d", proxyRange.EndIndex),
			fmt.Sprintf("TARGET_MONITOR=%d", targetMonitor),
			fmt.Sprintf("ECLIPSE_DATA_DIR=%s", gm.dataDir),
			fmt.Sprintf("ECLIPSE_EXE_DIR=%s", gm.exeDir),
		}

		// Pass proxy group ID for direct loading (eliminates proxiesMain.txt middleman)
		if proxyGroupID != "" {
			env = append(env, fmt.Sprintf("PROXY_GROUP_ID=%s", proxyGroupID))
		}

		// Add monitor bounds to environment
		if monitors != nil {
			for idx, m := range monitors {
				prefix := fmt.Sprintf("MONITOR_%d_", idx+1)
				env = append(env,
					fmt.Sprintf("%sX=%d", prefix, m.X),
					fmt.Sprintf("%sY=%d", prefix, m.Y),
					fmt.Sprintf("%sWIDTH=%d", prefix, m.Width),
					fmt.Sprintf("%sHEIGHT=%d", prefix, m.Height),
				)
			}
			env = append(env, fmt.Sprintf("MONITOR_COUNT=%d", len(monitors)))
		}

		// Pass configuration via environment variables
		cmd.Env = append(os.Environ(), env...)

		// Create pipes to capture output
		stdoutPipe, err := cmd.StdoutPipe()
		if err != nil {
			gm.mu.Unlock()
			return fmt.Errorf("failed to create stdout pipe for harvester #%d: %w", i, err)
		}
		stderrPipe, err := cmd.StderrPipe()
		if err != nil {
			gm.mu.Unlock()
			return fmt.Errorf("failed to create stderr pipe for harvester #%d: %w", i, err)
		}

		// Start the harvester process
		if err := cmd.Start(); err != nil {
			gm.mu.Unlock()
			return fmt.Errorf("failed to start harvester #%d: %w", i, err)
		}

		fmt.Printf("[Harvester #%d] ✅ Process spawned (PID: %d)\n", i, cmd.Process.Pid)
		fmt.Printf("[Harvester #%d] 📋 Command: %s\n", i, harvesterPath)
		fmt.Printf("[Harvester #%d] 🌍 Working dir: %s\n", i, cmd.Dir)
		fmt.Printf("[Harvester #%d] 🔍 Waiting for output...\n", i)

		// Capture logs in background (prefixed with harvester ID)
		go gm.captureLogsWithPrefix(i, stdoutPipe, stderrPipe)

		// Monitor process exit in background
		go gm.monitorHarvesterProcess(i, cmd)

		// Store command handle
		gm.harvesterCmds = append(gm.harvesterCmds, cmd)

		// Wait briefly and check if process immediately crashed
		time.Sleep(500 * time.Millisecond)

		// Check process status
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			exitCode := cmd.ProcessState.ExitCode()
			fmt.Printf("[Harvester #%d] ❌ IMMEDIATE EXIT - Process died right after spawn! Exit code: %d\n", i, exitCode)
			gm.AddGlobalLog(fmt.Sprintf("❌ Harvester #%d crashed immediately (exit %d)", i, exitCode))
		} else {
			fmt.Printf("[Harvester #%d] ✅ Process running, waiting for browser launch...\n", i)
		}
	}

	// Update status
	gm.harvesterStatus = "running"

	fmt.Printf("\n✅ All %d harvesters started successfully!\n", harvesterCount)
	gm.AddGlobalLog(fmt.Sprintf("🌱 %d harvesters started", harvesterCount))

	// Release mutex BEFORE starting watchdog (prevents deadlock)
	gm.mu.Unlock()

	// Start watchdog to monitor harvester health
	// (Called OUTSIDE mutex to prevent deadlock in checkHarvesterHealth)
	fmt.Println("👁️  Starting harvester watchdog (3-minute timeout)...")
	gm.startHarvesterWatchdog()
	fmt.Println("👁️  Watchdog running")

	// Start harvest file processor to import harvested cookies
	// Watch the directory relative to the harvester binary (where it actually saves files)
	watchDir := filepath.Join(filepath.Dir(harvesterPath), "data", "temp")
	gm.startHarvestFileWatcher(watchDir)

	return nil
}

// StopHarvesters stops all cookie harvester processes
func (gm *GUIManager) StopHarvesters() error {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	// If not running, just return success (idempotent behavior)
	if gm.harvesterStatus != "running" {
		return nil
	}

	// Stop API harvester if running
	if gm.apiHarvester != nil {
		gm.apiHarvester.Stop()
		gm.apiHarvester = nil
		gm.AddGlobalLog("[API Harvester] Shape API harvester stopped")
	}

	// If no browser harvester processes, we're done
	if len(gm.harvesterCmds) == 0 {
		gm.harvesterStatus = "stopped"
		return nil
	}

	fmt.Printf("⏹️  Stopping %d harvester(s)...\n", len(gm.harvesterCmds))

	// Send SIGTERM to all processes
	for i, cmd := range gm.harvesterCmds {
		if cmd.Process != nil {
			fmt.Printf("   Sending SIGTERM to Harvester #%d (PID %d)\n", i+1, cmd.Process.Pid)
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				fmt.Printf("⚠️  Failed to send SIGTERM: %v\n", err)
				fmt.Println("   Attempting force kill...")
				cmd.Process.Kill()
			}
		}
	}

	// Wait for all processes to exit (with timeout)
	done := make(chan struct{})
	go func() {
		for _, cmd := range gm.harvesterCmds {
			cmd.Wait()
		}
		close(done)
	}()

	select {
	case <-done:
		fmt.Println("✅ All harvesters stopped successfully")
	case <-time.After(5 * time.Second):
		fmt.Println("⚠️  Timeout waiting for graceful shutdown - force killing...")
		for _, cmd := range gm.harvesterCmds {
			if cmd.Process != nil {
				cmd.Process.Kill()
			}
		}
	}

	// Stop watchdog
	select {
	case gm.watchdogStopChan <- true:
	default:
	}

	// Clean up
	gm.harvesterCmds = nil
	gm.harvesterStatus = "stopped"
	gm.lastHarvestTimes = make(map[int]time.Time) // Reset harvest times
	gm.AddGlobalLog("⏹️  All harvesters stopped")

	// Clean up any orphaned Rod browser processes (won't affect user's regular Chrome)
	cleanup.KillRodBrowsersOnly()

	return nil
}

// ===========================
// NEW: Per-Config Harvester Management
// ===========================

// StartHarvesterConfig starts a harvester with a specific configuration
func (gm *GUIManager) StartHarvesterConfig(config *storage.HarvesterConfig) error {
	gm.runningConfigsMutex.Lock()
	defer gm.runningConfigsMutex.Unlock()

	// Check if already running
	if _, exists := gm.runningConfigs[config.ID]; exists {
		return fmt.Errorf("harvester config %s is already running", config.Name)
	}

	// Cleanup old rod profiles before starting new browsers
	// This clears any orphaned profiles from crashed sessions
	fmt.Println("🧹 Cleaning up old rod profiles before harvester start...")
	cleanup.CleanupRodProfiles(5 * time.Minute) // Clean profiles older than 5 minutes

	// Extract embedded harvester binary
	harvesterPath, err := harvester.ExtractHarvester()
	if err != nil {
		return fmt.Errorf("failed to extract embedded harvester: %w", err)
	}

	fmt.Printf("🚀 Starting harvester config: %s\n", config.Name)
	fmt.Printf("   Type: %s\n", config.Type)
	fmt.Printf("   Browsers: %d\n", len(config.Browsers))
	fmt.Printf("   Windows: %d\n", config.WindowCount)

	// Load proxies from proxy group
	var proxies []string
	if config.ProxyGroupID != "" && gm.ProxyGroupStorage != nil {
		if group, err := gm.ProxyGroupStorage.Get(config.ProxyGroupID); err == nil {
			for _, p := range group.Proxies {
				proxyStr := fmt.Sprintf("%s:%d:%s:%s", p.Host, p.Port, p.Username, p.Password)
				proxies = append(proxies, proxyStr)
			}
			fmt.Printf("   Proxy Group: %s (%d proxies)\n", group.Name, len(proxies))
		} else {
			fmt.Printf("⚠️  Failed to load proxy group: %v\n", err)
		}
	}

	// Ensure proxiesMain.txt exists for harvester binary
	proxiesFile := filepath.Join(gm.dataDir, "proxiesMain.txt")
	if len(proxies) > 0 {
		if err := writeProxiesToFile(proxies, proxiesFile); err != nil {
			return fmt.Errorf("failed to write proxies to file: %w", err)
		}
	} else {
		// Write placeholder so harvester binary can open the file
		// (binary uses PROXY_START_INDEX=-1 for localhost mode after loading)
		if err := writeProxiesToFile([]string{"127.0.0.1:0:placeholder:placeholder"}, proxiesFile); err != nil {
			return fmt.Errorf("failed to write placeholder proxies file: %w", err)
		}
	}

	// Prepare browser paths JSON for environment variable
	browserPathsJSON, err := json.Marshal(config.Browsers)
	if err != nil {
		return fmt.Errorf("failed to marshal browser paths: %w", err)
	}

	// Distribute proxies across windows
	windowCount := config.WindowCount
	if windowCount < 1 {
		windowCount = 3
	}

	proxyRanges := distributeProxies(proxies, windowCount)

	// Detect monitors for window positioning
	monitors, err := screen.GetAllMonitors()
	if err != nil {
		fmt.Printf("⚠️  Warning: Could not detect monitors: %v\n", err)
		monitors = nil
	}

	// Track commands for this config
	cmds := make([]*exec.Cmd, 0, windowCount)

	// Start harvester processes
	for i := 1; i <= windowCount; i++ {
		proxyRange := proxyRanges[i-1]

		cmd := exec.Command(harvesterPath)

		// Environment variables
		cmd.Env = append(os.Environ(),
			fmt.Sprintf("HARVESTER_ID=%d", i),
			fmt.Sprintf("HARVESTER_TOTAL=%d", windowCount),
			fmt.Sprintf("CONFIG_ID=%s", config.ID),
			fmt.Sprintf("CONFIG_NAME=%s", config.Name),
			fmt.Sprintf("PROXY_START_INDEX=%d", proxyRange.StartIndex),
			fmt.Sprintf("PROXY_END_INDEX=%d", proxyRange.EndIndex),
			fmt.Sprintf("PROXY_COUNT=%d", proxyRange.Count),
			fmt.Sprintf("TARGET_MONITOR=%d", gm.botSettings.TargetMonitor),
			fmt.Sprintf("BROWSER_PATHS=%s", string(browserPathsJSON)),
			fmt.Sprintf("COOKIE_TTL=%d", gm.botSettings.CookieTTLSeconds),
			fmt.Sprintf("MAX_COOKIES=%d", gm.botSettings.MaxCookies),
			fmt.Sprintf("ECLIPSE_DATA_DIR=%s", gm.dataDir),
			fmt.Sprintf("ECLIPSE_EXE_DIR=%s", gm.exeDir),
		)

		// Add PROXY_GROUP_ID if config has a proxy group
		if config.ProxyGroupID != "" {
			cmd.Env = append(cmd.Env, fmt.Sprintf("PROXY_GROUP_ID=%s", config.ProxyGroupID))
		}

		// Add monitor bounds to environment (required for TARGET_MONITOR to work)
		if monitors != nil {
			for idx, m := range monitors {
				prefix := fmt.Sprintf("MONITOR_%d_", idx+1)
				cmd.Env = append(cmd.Env,
					fmt.Sprintf("%sX=%d", prefix, m.X),
					fmt.Sprintf("%sY=%d", prefix, m.Y),
					fmt.Sprintf("%sWIDTH=%d", prefix, m.Width),
					fmt.Sprintf("%sHEIGHT=%d", prefix, m.Height),
				)
			}
			cmd.Env = append(cmd.Env, fmt.Sprintf("MONITOR_COUNT=%d", len(monitors)))
		}

		// Set working directory to data dir so harvester can find proxy groups, cookies, etc.
		cmd.Dir = gm.dataDir

		setCmdHideWindow(cmd)

		// Create pipes for stdout/stderr
		stdoutPipe, err := cmd.StdoutPipe()
		if err != nil {
			fmt.Printf("⚠️  Failed to create stdout pipe for window #%d: %v\n", i, err)
			continue
		}

		stderrPipe, err := cmd.StderrPipe()
		if err != nil {
			fmt.Printf("⚠️  Failed to create stderr pipe for window #%d: %v\n", i, err)
			continue
		}

		// Start the process
		if err := cmd.Start(); err != nil {
			fmt.Printf("❌ Failed to start window #%d: %v\n", i, err)
			continue
		}

		fmt.Printf("   ✅ Window #%d started (PID %d)\n", i, cmd.Process.Pid)

		// Capture logs
		go gm.captureConfigLogs(config.ID, i, stdoutPipe, stderrPipe)

		// Monitor process
		go gm.monitorConfigProcess(config.ID, i, cmd)

		cmds = append(cmds, cmd)
	}

	if len(cmds) == 0 {
		return fmt.Errorf("failed to start any harvester windows")
	}

	gm.runningConfigs[config.ID] = cmds
	gm.AddGlobalLog(fmt.Sprintf("🚀 Started harvester config: %s (%d windows)", config.Name, len(cmds)))

	// Start harvest file watcher (if not already running)
	if !gm.fileWatcherRunning {
		watchDir := filepath.Join(filepath.Dir(harvesterPath), "data", "temp")
		gm.startHarvestFileWatcher(watchDir)
		gm.fileWatcherRunning = true
	}

	return nil
}

// StopHarvesterConfig stops a specific harvester configuration
func (gm *GUIManager) StopHarvesterConfig(configID string) error {
	gm.runningConfigsMutex.Lock()
	defer gm.runningConfigsMutex.Unlock()

	cmds, exists := gm.runningConfigs[configID]
	if !exists {
		return nil // Not running, nothing to do
	}

	fmt.Printf("⏹️  Stopping harvester config: %s (%d processes)\n", configID, len(cmds))

	// Create stop file for graceful shutdown
	stopFile := filepath.Join(os.Getenv("TEMP"), ".eclipse_runtime", ".stop_"+configID)
	os.MkdirAll(filepath.Dir(stopFile), 0755)
	if err := os.WriteFile(stopFile, []byte("stop"), 0644); err != nil {
		fmt.Printf("⚠️  Failed to create stop file: %v\n", err)
	} else {
		fmt.Printf("   📄 Created stop file: %s\n", stopFile)
	}

	// Collect PIDs for force kill
	pids := make([]int, 0, len(cmds))
	for _, cmd := range cmds {
		if cmd.Process != nil {
			pids = append(pids, cmd.Process.Pid)
		}
	}

	// Wait for graceful shutdown (2 seconds max)
	done := make(chan struct{})
	go func() {
		for _, cmd := range cmds {
			cmd.Wait()
		}
		close(done)
	}()

	select {
	case <-done:
		fmt.Println("✅ Config stopped gracefully")
	case <-time.After(2 * time.Second):
		// Force kill process tree (kills harvester)
		fmt.Println("⚡ Force killing process tree...")
		for _, pid := range pids {
			killProcessTree(pid)
		}

		// ALSO kill Rod Chrome (separate process group - not child of harvester)
		// Rod spawns Chrome with CREATE_NEW_PROCESS_GROUP on Windows, so taskkill /T
		// doesn't kill it. We must kill Rod Chrome separately using PowerShell.
		fmt.Println("🔫 Killing Rod Chrome processes...")
		cleanup.KillRodBrowsersFast()

		// Wait a bit for processes to die
		select {
		case <-done:
			fmt.Println("✅ Config force-stopped")
		case <-time.After(3 * time.Second):
			fmt.Println("⚠️  Some processes may still be running")
		}
	}

	// Cleanup stop file
	os.Remove(stopFile)

	delete(gm.runningConfigs, configID)
	gm.AddGlobalLog(fmt.Sprintf("⏹️  Stopped harvester config: %s", configID))

	// Stop file watcher if no more harvesters of any type are running
	if len(gm.runningConfigs) == 0 && len(gm.runningLoginConfigs) == 0 && gm.fileWatcherRunning {
		if gm.watchdogStopChan != nil {
			select {
			case gm.watchdogStopChan <- true:
				fmt.Println("👁️ Harvest file watcher stopped (no harvesters running)")
			default:
				// Channel not ready, watcher may have already stopped
			}
		}
		gm.fileWatcherRunning = false
	}

	return nil
}

// killProcessTree is defined in killprocess_windows.go and killprocess_other.go

// GetRunningHarvesterConfigs returns list of running config IDs
func (gm *GUIManager) GetRunningHarvesterConfigs() []string {
	gm.runningConfigsMutex.RLock()
	defer gm.runningConfigsMutex.RUnlock()

	ids := make([]string, 0, len(gm.runningConfigs)+len(gm.runningLoginConfigs)+len(gm.runningShape2Configs)+len(gm.runningShape3Configs))
	for id := range gm.runningConfigs {
		ids = append(ids, id)
	}
	for id := range gm.runningLoginConfigs {
		ids = append(ids, id)
	}
	for id := range gm.runningShape2Configs {
		ids = append(ids, id)
	}
	for id := range gm.runningShape3Configs {
		ids = append(ids, id)
	}
	return ids
}

// captureConfigLogs captures logs from a config's harvester process
func (gm *GUIManager) captureConfigLogs(configID string, windowNum int, stdout, stderr io.Reader) {
	scanner := bufio.NewScanner(io.MultiReader(stdout, stderr))
	for scanner.Scan() {
		line := scanner.Text()
		prefixedLine := fmt.Sprintf("[%s-W%d] %s", configID[:8], windowNum, line)

		gm.logsMutex.Lock()
		gm.harvesterLogs = append(gm.harvesterLogs, prefixedLine)
		if len(gm.harvesterLogs) > 1000 {
			gm.harvesterLogs = gm.harvesterLogs[len(gm.harvesterLogs)-1000:]
		}
		gm.logsMutex.Unlock()

		// Also print to console for debugging (matches captureLogsWithPrefix behavior)
		fmt.Println(prefixedLine)

		// Write to log file
		gm.writeToLogFile(prefixedLine)

		// Check for harvest success
		if strings.Contains(line, "✅ HARVESTED:") || strings.Contains(line, "HARVEST SUCCESS") {
			fmt.Printf("🍪 [%s-W%d] %s\n", configID[:8], windowNum, line)
		}

		// Check for errors
		if strings.Contains(line, "ERROR") || strings.Contains(line, "FATAL") {
			fmt.Printf("🚨 [%s-W%d] %s\n", configID[:8], windowNum, line)
		}
	}
}

// monitorConfigProcess monitors a config's harvester process
func (gm *GUIManager) monitorConfigProcess(configID string, windowNum int, cmd *exec.Cmd) {
	startTime := time.Now()
	err := cmd.Wait()
	duration := time.Since(startTime)

	exitCode := 0
	if exitErr, ok := err.(*exec.ExitError); ok {
		exitCode = exitErr.ExitCode()
	}

	// Log exit info to harvesterLogs so the GUI log viewer can show it
	gm.logsMutex.Lock()
	if exitCode != 0 {
		gm.harvesterLogs = append(gm.harvesterLogs,
			fmt.Sprintf("[%s-W%d] CRASHED (exit code %d, ran %v)", configID[:8], windowNum, exitCode, duration.Round(time.Second)))
	} else {
		gm.harvesterLogs = append(gm.harvesterLogs,
			fmt.Sprintf("[%s-W%d] Exited cleanly (ran %v)", configID[:8], windowNum, duration.Round(time.Second)))
	}
	if len(gm.harvesterLogs) > 1000 {
		gm.harvesterLogs = gm.harvesterLogs[len(gm.harvesterLogs)-1000:]
	}
	gm.logsMutex.Unlock()

	if exitCode != 0 {
		fmt.Printf("⚠️  [%s] Window #%d crashed (exit %d, ran %v)\n",
			configID[:8], windowNum, exitCode, duration.Round(time.Second))
		gm.AddGlobalLog(fmt.Sprintf("⚠️ Config %s window #%d crashed", configID[:8], windowNum))
	} else {
		fmt.Printf("✅ [%s] Window #%d exited cleanly (ran %v)\n",
			configID[:8], windowNum, duration.Round(time.Second))
	}

	// Check if all windows for this config have stopped
	gm.runningConfigsMutex.Lock()
	defer gm.runningConfigsMutex.Unlock()

	cmds, exists := gm.runningConfigs[configID]
	if !exists {
		return
	}

	allStopped := true
	for _, c := range cmds {
		if c.ProcessState == nil || !c.ProcessState.Exited() {
			allStopped = false
			break
		}
	}

	if allStopped {
		delete(gm.runningConfigs, configID)
		fmt.Printf("ℹ️  [%s] All windows stopped - config removed from running list\n", configID[:8])
	}
}

// ProxyRange defines a range of proxy indices for a harvester
type ProxyRange struct {
	StartIndex int
	EndIndex   int
	Count      int
}

// distributeProxies evenly distributes proxies across N harvesters
func distributeProxies(proxies []string, harvesterCount int) []ProxyRange {
	ranges := make([]ProxyRange, harvesterCount)

	if len(proxies) == 0 {
		// No proxies - all harvesters use localhost
		for i := 0; i < harvesterCount; i++ {
			ranges[i] = ProxyRange{StartIndex: -1, EndIndex: -1, Count: 0}
		}
		return ranges
	}

	// Calculate base proxies per harvester and remainder
	baseCount := len(proxies) / harvesterCount
	remainder := len(proxies) % harvesterCount

	currentIndex := 0
	for i := 0; i < harvesterCount; i++ {
		// First 'remainder' harvesters get one extra proxy
		count := baseCount
		if i < remainder {
			count++
		}

		if count == 0 {
			// This harvester has no proxies (fewer proxies than harvesters)
			ranges[i] = ProxyRange{StartIndex: -1, EndIndex: -1, Count: 0}
		} else {
			ranges[i] = ProxyRange{
				StartIndex: currentIndex,
				EndIndex:   currentIndex + count - 1,
				Count:      count,
			}
			currentIndex += count
		}
	}

	return ranges
}

// loadProxiesFromFile loads proxy list from file
func loadProxiesFromFile(filePath string) ([]string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var proxies []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		proxies = append(proxies, line)
	}

	return proxies, scanner.Err()
}

// writeProxiesToFile writes proxy list to a file in the format expected by harvester
func writeProxiesToFile(proxies []string, filePath string) error {
	// Create or truncate file
	file, err := os.Create(filePath)
	if err != nil {
		return fmt.Errorf("failed to create file: %w", err)
	}
	defer file.Close()

	// Write each proxy on a new line
	for _, proxy := range proxies {
		if _, err := file.WriteString(proxy + "\n"); err != nil {
			return fmt.Errorf("failed to write proxy: %w", err)
		}
	}

	return nil
}

// startHarvesterWatchdog starts a goroutine that monitors harvester health
// and auto-restarts harvesters that haven't harvested in 3 minutes
func (gm *GUIManager) startHarvesterWatchdog() {
	go func() {
		ticker := time.NewTicker(30 * time.Second) // Check every 30 seconds
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				gm.checkHarvesterHealth()
			case <-gm.watchdogStopChan:
				fmt.Println("🛑 Harvester watchdog stopped")
				return
			}
		}
	}()
	fmt.Println("👁️  Harvester watchdog started (3-minute timeout)")
}

// checkHarvesterHealth checks if any harvester is hung and restarts it
func (gm *GUIManager) checkHarvesterHealth() {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	if gm.harvesterStatus != "running" || len(gm.harvesterCmds) == 0 {
		return
	}

	now := time.Now()
	staleThreshold := 3 * time.Minute

	for i, cmd := range gm.harvesterCmds {
		if cmd == nil || cmd.Process == nil {
			continue
		}

		harvesterID := i + 1

		gm.harvesterMutex.RLock()
		lastHarvest, exists := gm.lastHarvestTimes[harvesterID]
		gm.harvesterMutex.RUnlock()

		// If no harvest recorded yet, give it initial grace period
		if !exists {
			continue
		}

		timeSinceHarvest := now.Sub(lastHarvest)

		// Check if harvester is stale (no harvest in 3 minutes)
		if timeSinceHarvest > staleThreshold {
			fmt.Printf("\n⚠️  Harvester #%d is HUNG (no harvest for %v) - restarting...\n",
				harvesterID, timeSinceHarvest.Round(time.Second))
			gm.AddGlobalLog(fmt.Sprintf("⚠️ Harvester #%d hung (%v idle) - auto-restarting",
				harvesterID, timeSinceHarvest.Round(time.Second)))

			// Kill the hung process
			if err := cmd.Process.Kill(); err != nil {
				fmt.Printf("⚠️  Failed to kill Harvester #%d: %v\n", harvesterID, err)
			} else {
				fmt.Printf("   ✅ Killed hung process (PID %d)\n", cmd.Process.Pid)
			}

			// Wait briefly for process to die
			time.Sleep(1 * time.Second)

			// Restart the harvester
			if err := gm.restartHarvester(harvesterID); err != nil {
				fmt.Printf("❌ Failed to restart Harvester #%d: %v\n", harvesterID, err)
				gm.AddGlobalLog(fmt.Sprintf("❌ Harvester #%d restart failed: %v", harvesterID, err))
			} else {
				fmt.Printf("✅ Harvester #%d restarted successfully\n", harvesterID)
				gm.AddGlobalLog(fmt.Sprintf("✅ Harvester #%d restarted", harvesterID))
			}
		}
	}
}

// restartHarvester restarts a specific harvester by ID
func (gm *GUIManager) restartHarvester(harvesterID int) error {
	// Get harvester configuration
	harvesterCount := gm.botSettings.HarvesterCount
	targetMonitor := gm.botSettings.TargetMonitor
	harvesterEngine := gm.botSettings.HarvesterEngine

	// Select binary/script based on engine setting
	var harvesterPath string
	var isNodeScript bool

	switch harvesterEngine {
	case "playwright":
		harvesterPath = filepath.Join(gm.exeDir, "playwright_harvester", "shape_harvester_playwright.exe")
		isNodeScript = false
	case "cdp":
		harvesterPath = filepath.Join(gm.exeDir, "cdp_harvester", "cdp_harvester.js")
		isNodeScript = true
	case "chromedp":
		// Extract embedded harvester
		extractedPath, err := harvester.ExtractHarvester()
		if err != nil {
			return fmt.Errorf("failed to extract embedded harvester: %w", err)
		}
		harvesterPath = extractedPath
		isNodeScript = false
	default: // "gorod"
		// Extract embedded harvester
		extractedPath, err := harvester.ExtractHarvester()
		if err != nil {
			return fmt.Errorf("failed to extract embedded harvester: %w", err)
		}
		harvesterPath = extractedPath
		isNodeScript = false
	}

	// Get active harvester's proxy group ID
	var proxyGroupID string
	switch harvesterEngine {
	case "gorod":
		proxyGroupID = gm.botSettings.GoRodProxyGroupID
	case "chromedp":
		proxyGroupID = gm.botSettings.ChromeDPProxyGroupID
	case "playwright":
		proxyGroupID = gm.botSettings.PlaywrightProxyGroupID
	case "cdp":
		proxyGroupID = gm.botSettings.CDPProxyGroupID
	case "api":
		proxyGroupID = gm.botSettings.ShapeAPIProxyGroupID
	}

	// Load proxies from settings
	var proxies []string
	if gm.botSettings.UseLocalhost {
		proxies = []string{}
	} else {
		proxies = gm.botSettings.ParseProxies()
		if len(proxies) == 0 {
			proxiesFile := filepath.Join(gm.dataDir, "proxiesMain.txt")
			if fileProxies, err := loadProxiesFromFile(proxiesFile); err == nil && len(fileProxies) > 0 {
				proxies = fileProxies
			}
		}
	}

	// Distribute proxies evenly
	proxyRanges := distributeProxies(proxies, harvesterCount)
	proxyRange := proxyRanges[harvesterID-1]

	// Detect monitors
	monitors, _ := screen.GetAllMonitors()

	// Create command
	var cmd *exec.Cmd
	if isNodeScript {
		cmd = exec.Command("node", harvesterPath)
		cmd.Dir = filepath.Dir(harvesterPath)
	} else {
		cmd = exec.Command(harvesterPath)
		cmd.Dir = gm.dataDir
	}

	// Build environment variables
	env := []string{
		fmt.Sprintf("HARVESTER_ID=%d", harvesterID),
		fmt.Sprintf("HARVESTER_TOTAL=%d", harvesterCount),
		fmt.Sprintf("PROXY_START_INDEX=%d", proxyRange.StartIndex),
		fmt.Sprintf("PROXY_END_INDEX=%d", proxyRange.EndIndex),
		fmt.Sprintf("TARGET_MONITOR=%d", targetMonitor),
	}

	// Pass proxy group ID for direct loading (eliminates proxiesMain.txt middleman)
	if proxyGroupID != "" {
		env = append(env, fmt.Sprintf("PROXY_GROUP_ID=%s", proxyGroupID))
	}

	// Add monitor bounds
	if monitors != nil {
		for idx, m := range monitors {
			prefix := fmt.Sprintf("MONITOR_%d_", idx+1)
			env = append(env,
				fmt.Sprintf("%sX=%d", prefix, m.X),
				fmt.Sprintf("%sY=%d", prefix, m.Y),
				fmt.Sprintf("%sWIDTH=%d", prefix, m.Width),
				fmt.Sprintf("%sHEIGHT=%d", prefix, m.Height),
			)
		}
		env = append(env, fmt.Sprintf("MONITOR_COUNT=%d", len(monitors)))
	}

	cmd.Env = append(os.Environ(), env...)

	// Create pipes to capture output
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("failed to create stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("failed to create stderr pipe: %w", err)
	}

	// Start the harvester process
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start process: %w", err)
	}

	fmt.Printf("   🔄 Restarted (PID: %d)\n", cmd.Process.Pid)

	// Capture logs in background
	go gm.captureLogsWithPrefix(harvesterID, stdoutPipe, stderrPipe)

	// Monitor process exit in background
	go gm.monitorHarvesterProcess(harvesterID, cmd)

	// Update command handle
	gm.harvesterCmds[harvesterID-1] = cmd

	// Reset last harvest time to give fresh start
	gm.harvesterMutex.Lock()
	gm.lastHarvestTimes[harvesterID] = time.Now()
	gm.harvesterMutex.Unlock()

	return nil
}

// captureLogsWithPrefix captures logs from a specific harvester with ID prefix
func (gm *GUIManager) captureLogsWithPrefix(harvesterID int, stdout, stderr io.Reader) {
	scanner := bufio.NewScanner(io.MultiReader(stdout, stderr))
	for scanner.Scan() {
		line := scanner.Text()

		// Prefix with harvester ID
		prefixedLine := fmt.Sprintf("[H%d] %s", harvesterID, line)

		// Detect successful harvest (update timestamp)
		if strings.Contains(line, "✅ Harvest successful") ||
			strings.Contains(line, "Shape headers captured") ||
			strings.Contains(line, "Cookie saved to Redis") {
			gm.harvesterMutex.Lock()
			gm.lastHarvestTimes[harvesterID] = time.Now()
			gm.harvesterMutex.Unlock()
		}

		// Detect and highlight errors
		if strings.Contains(line, "❌") ||
			strings.Contains(line, "ERROR") ||
			strings.Contains(line, "FATAL") ||
			strings.Contains(line, "panic") ||
			strings.Contains(line, "failed") {
			fmt.Printf("\n🚨 [H%d] ERROR DETECTED: %s\n\n", harvesterID, line)
			gm.AddGlobalLog(fmt.Sprintf("🚨 H%d ERROR: %s", harvesterID, line))
		}

		// Detect browser-related messages
		if strings.Contains(line, "browser") ||
			strings.Contains(line, "Chrome") ||
			strings.Contains(line, "Launching") ||
			strings.Contains(line, "Starting") {
			fmt.Printf("ℹ️  [H%d] BROWSER: %s\n", harvesterID, line)
		}

		// Store log line
		gm.logsMutex.Lock()
		gm.harvesterLogs = append(gm.harvesterLogs, prefixedLine)

		// Keep only last 1000 lines
		if len(gm.harvesterLogs) > 1000 {
			gm.harvesterLogs = gm.harvesterLogs[len(gm.harvesterLogs)-1000:]
		}
		gm.logsMutex.Unlock()

		// Also print to console for debugging
		fmt.Println(prefixedLine)

		// Write to log file
		gm.writeToLogFile(prefixedLine)
	}
}

// writeToLogFile writes a log line to the persistent log file with timestamp
func (gm *GUIManager) writeToLogFile(logLine string) {
	if gm.logFile == nil {
		return
	}

	gm.logMutex.Lock()
	defer gm.logMutex.Unlock()

	timestamp := time.Now().Format("2006-01-02 15:04:05")
	_, err := fmt.Fprintf(gm.logFile, "%s - %s\n", timestamp, logLine)
	if err != nil {
		// Don't crash on log write errors, just print to console
		fmt.Printf("⚠️  Failed to write to log file: %v\n", err)
	}
}

// monitorHarvesterProcess monitors a harvester process and handles exit
func (gm *GUIManager) monitorHarvesterProcess(harvesterID int, cmd *exec.Cmd) {
	startTime := time.Now()
	err := cmd.Wait()
	duration := time.Since(startTime)

	gm.mu.Lock()
	defer gm.mu.Unlock()

	// Get exit code
	exitCode := 0
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}

	if err != nil {
		fmt.Printf("\n⚠️  Harvester #%d process CRASHED\n", harvesterID)
		fmt.Printf("   Runtime: %v\n", duration)
		fmt.Printf("   Exit code: %d\n", exitCode)
		fmt.Printf("   Error: %v\n", err)
		gm.AddGlobalLog(fmt.Sprintf("⚠️ Harvester #%d crashed (exit %d, ran %v)", harvesterID, exitCode, duration.Round(time.Second)))
	} else {
		fmt.Printf("\n✅ Harvester #%d process exited cleanly\n", harvesterID)
		fmt.Printf("   Runtime: %v\n", duration)
		fmt.Printf("   Exit code: %d\n", exitCode)
		gm.AddGlobalLog(fmt.Sprintf("⏹️ Harvester #%d stopped (ran %v)", harvesterID, duration.Round(time.Second)))
	}

	// Check if all harvesters have stopped
	allStopped := true
	for _, c := range gm.harvesterCmds {
		if c.ProcessState == nil {
			allStopped = false
			break
		}
	}

	if allStopped {
		gm.harvesterStatus = "stopped"
		gm.harvesterCmds = nil
	}
}

// abortCheckoutsForTCIN closes the OOS abort channel for every checkout task
// currently processing the given TCIN. Called after the 10-second OOS window elapses.
func (gm *GUIManager) abortCheckoutsForTCIN(tcin string) {
	gm.oosAbortMu.RLock()
	defer gm.oosAbortMu.RUnlock()
	for taskID, activeTCIN := range gm.activeCheckoutTCIN {
		if activeTCIN == tcin {
			if ch, ok := gm.activeCheckoutAborts[taskID]; ok {
				select {
				case <-ch:
					// already closed — no-op
				default:
					close(ch)
				}
			}
		}
	}
}

// logTaskEvent logs an event for a specific task and prints to console
func (gm *GUIManager) logTaskEvent(taskID string, format string, args ...interface{}) {
	message := fmt.Sprintf(format, args...)
	gm.AddTaskLog(taskID, message)
	fmt.Println(message)       // Still print to console for debugging
	gm.writeToLogFile(message) // Write to file
}

// containsAnySKU checks if any of the alert TCINs are in the task's allowed SKU list
// Returns true if match found, false otherwise
// Returns true immediately if task has no SKU filter (empty/nil AllowedSKUs)
func containsAnySKU(alertTCINs []string, allowedSKUs []string) bool {
	// No filter = allow all
	if len(allowedSKUs) == 0 {
		return true
	}

	// For small lists (typical case), nested loop is fastest
	// For larger lists (50+), consider using map for O(1) lookup
	for _, alertTCIN := range alertTCINs {
		for _, allowedSKU := range allowedSKUs {
			if alertTCIN == allowedSKU {
				return true // Match found
			}
		}
	}

	return false // No match
}

// spawnTaskWorker creates a worker goroutine that listens for stock alerts
func (gm *GUIManager) spawnTaskWorker(ctx context.Context, task *storage.Task) {
	defer gm.tasksWg.Done()
	// Remove this task from gm.taskContexts when the goroutine exits so StopTask's
	// 100ms poll loop can detect clean exits instead of always timing out at 5s.
	// Matches the pattern runServersideMonitorTask and runLocalMonitorTask already use.
	// Covers all exit paths: successful shutdown, LoadAccount error, LoadProfile error,
	// and any panic/recover inside runTaskWorkerServerMode.
	defer func() {
		gm.taskContextsMu.Lock()
		delete(gm.taskContexts, task.ID)
		gm.taskContextsMu.Unlock()
	}()

	// Load Account and Profile for this task
	account, err := gm.accountStorage.LoadAccount(task.AccountID)
	if err != nil {
		gm.logTaskEvent(task.ID, "❌ Failed to load account: %v", err)
		return
	}

	profile, err := gm.profileStorage.LoadProfile(task.ProfileID)
	if err != nil {
		gm.logTaskEvent(task.ID, "❌ [%s] Failed to load profile: %v", account.Email, err)
		return
	}

	// Start task worker (uses AlertManager for alerts from any source)
	gm.runTaskWorkerServerMode(ctx, task, account, profile)
}

// runServersideMonitorTask runs a serverside monitor task
func (gm *GUIManager) runServersideMonitorTask(ctx context.Context, task *storage.Task) {
	defer gm.stopAlertListener()
	defer func() {
		// Remove from contexts map when goroutine exits
		gm.taskContextsMu.Lock()
		delete(gm.taskContexts, task.ID)
		gm.taskContextsMu.Unlock()
	}()

	gm.logTaskEvent(task.ID, "🌐 Starting serverside monitor task...")

	// Check if server is connected (should already be from app startup)
	if gm.serverClient == nil || !gm.serverClient.IsConnected() {
		gm.logTaskEvent(task.ID, "❌ Server not connected (license authentication failed)")
		task.Status = "stopped"
		gm.taskStorage.SaveTask(task)
		return
	}

	// Start listening for alerts (this is the task-based behavior)
	if err := gm.startAlertListener(ctx); err != nil {
		gm.logTaskEvent(task.ID, "❌ Failed to start alert listener: %v", err)
		task.Status = "stopped"
		gm.taskStorage.SaveTask(task)
		return
	}

	gm.logTaskEvent(task.ID, "✅ Now listening to serverside monitor alerts")
	task.Status = "running"
	gm.taskStorage.SaveTask(task)

	// Wait for context cancellation (task stop)
	<-ctx.Done()

	gm.logTaskEvent(task.ID, "🛑 Serverside monitor task stopping...")
	task.Status = "stopped"
	gm.taskStorage.SaveTask(task)
}

// runLocalMonitorTask runs an embedded local monitor
func (gm *GUIManager) runLocalMonitorTask(ctx context.Context, task *storage.Task) {
	defer func() {
		// Remove from contexts map when goroutine exits
		gm.taskContextsMu.Lock()
		delete(gm.taskContexts, task.ID)
		gm.taskContextsMu.Unlock()
	}()

	gm.logTaskEvent(task.ID, "🖥️  Starting local monitor task...")

	config := task.MonitorConfig
	if config == nil {
		gm.logTaskEvent(task.ID, "❌ Missing monitor configuration")
		task.Status = "stopped"
		gm.taskStorage.SaveTask(task)
		return
	}

	// Load proxy group
	proxyGroup, err := gm.ProxyGroupStorage.Get(config.ProxyGroupID)
	if err != nil {
		gm.logTaskEvent(task.ID, "❌ Failed to load proxy group: %v", err)
		gm.logTaskEvent(task.ID, "💡 Tip: Edit task to select a valid proxy group")
		task.Status = "stopped"
		gm.taskStorage.SaveTask(task)
		return
	}

	// Validate proxies in group
	if len(proxyGroup.Proxies) == 0 {
		gm.logTaskEvent(task.ID, "❌ Proxy group '%s' has no proxies", proxyGroup.Name)
		task.Status = "stopped"
		gm.taskStorage.SaveTask(task)
		return
	}

	// Filter out invalid proxies
	validProxies := make([]storage.Proxy, 0, len(proxyGroup.Proxies))
	for i, p := range proxyGroup.Proxies {
		if err := storage.ValidateProxy(&p); err != nil {
			gm.logTaskEvent(task.ID, "⚠️  Skipping invalid proxy %d (%s:%d): %v", i, p.Host, p.Port, err)
		} else {
			validProxies = append(validProxies, p)
		}
	}

	if len(validProxies) == 0 {
		gm.logTaskEvent(task.ID, "❌ No valid proxies in group '%s'", proxyGroup.Name)
		task.Status = "stopped"
		gm.taskStorage.SaveTask(task)
		return
	}

	if len(validProxies) < len(proxyGroup.Proxies) {
		gm.logTaskEvent(task.ID, "⚠️  Using %d valid proxies (skipped %d invalid)", len(validProxies), len(proxyGroup.Proxies)-len(validProxies))
	}

	// Convert proxies to string format (use validProxies instead of proxyGroup.Proxies)
	proxyStrings := make([]string, len(validProxies))
	for i, p := range validProxies {
		proxyStrings[i] = storage.FormatProxyString(&p)
	}

	// Create alert publisher callback
	alertPublisher := func(alert monitor.StockAlert) {
		// Convert to local storage alert type
		localAlert := storage.StockAlert{
			SKU:       alert.SKU,
			TCIN:      alert.TCIN,
			Title:     alert.Title,
			Available: alert.Available,
			Timestamp: alert.Timestamp,
			Source:    alert.Source,
		}
		// Publish to AlertManager
		if gm.alertManager != nil {
			gm.alertManager.PublishAlert(localAlert)
		}
	}

	delay := config.MonitorDelay
	if delay <= 0 {
		delay = 2000
	}

	gm.logTaskEvent(task.ID, "📊 Monitor settings: %d SKUs, %dms sweep interval, %d proxies",
		len(config.SKUs), delay, len(validProxies))

	// Compute hash of the current proxy list to detect changes between restarts.
	h := md5.New()
	for _, p := range proxyStrings {
		h.Write([]byte(p))
	}
	currentProxyHash := hex.EncodeToString(h.Sum(nil))

	// Carry over the last working proxy if the list hasn't changed.
	resumeProxy := ""
	if config.LastWorkingProxy != "" && config.ProxyListHash == currentProxyHash {
		resumeProxy = config.LastWorkingProxy
	}
	// Always persist the current hash so it's ready for next restart.
	config.ProxyListHash = currentProxyHash
	gm.taskStorage.SaveTask(task)

	inStockSet := map[string]bool{}
	singular := len(config.SKUs) == 1

	updateBadge := func(colorKey, text string) {
		newText := colorKey + "|" + text
		if task.StatusText == newText {
			return
		}
		task.StatusText = newText
		gm.taskStorage.SaveTask(task)
		runtime.EventsEmit(gm.ctx, "tasks:updated", nil)
	}

	chromeMonitorExe, _ := embedded.ChromeMonitorPath()

	monitorConfig := &monitor.LocalMonitorConfig{
		TaskID:               task.ID,
		SKUs:                 config.SKUs,
		ProxyGroupID:         config.ProxyGroupID,
		Proxies:              proxyStrings,
		MonitorDelay:         delay,
		ChromePath:           gm.getOTPBrowserPath(),
		ChromeMonitorExePath: chromeMonitorExe,
		ResumeProxy:          resumeProxy,
		AlertPublisher:       alertPublisher,
		LogLine: func(line string) {
			switch {
			case strings.HasPrefix(line, "[SWEEPING]"):
				updateBadge("amber", "Scraping")
				return // badge-only

			case strings.HasPrefix(line, "[STATUS] "):
				if len(inStockSet) > 0 {
					if len(inStockSet) == 1 {
						updateBadge("green", "Product In Stock")
					} else {
						updateBadge("green", "Products In Stock")
					}
				} else if singular {
					updateBadge("red", "Product OOS")
				} else {
					updateBadge("red", "Products OOS")
				}
				return // badge-only

			case strings.HasPrefix(line, "[PRODUCT] "):
				rest := strings.TrimPrefix(line, "[PRODUCT] ")
				parts := strings.SplitN(rest, "|", 3)
				if len(parts) == 3 && task.MonitorConfig != nil {
					tcin := strings.TrimSpace(parts[0])
					name := strings.TrimSpace(parts[1])
					imgURL := strings.TrimSpace(parts[2])
					if task.MonitorConfig.ProductInfos == nil {
						task.MonitorConfig.ProductInfos = make(map[string]storage.ProductInfo)
					}
					task.MonitorConfig.ProductInfos[tcin] = storage.ProductInfo{Name: name, ImageURL: imgURL}
					gm.taskStorage.SaveTask(task)
					runtime.EventsEmit(gm.ctx, "tasks:updated", nil)
				}
				return // don't log

			case strings.HasPrefix(line, "[INSTOCK] "):
				rest := strings.TrimPrefix(line, "[INSTOCK] ")
				tcin := rest
				if idx := strings.Index(rest, "|"); idx > 0 {
					tcin = rest[:idx]
				}
				tcin = strings.TrimSpace(tcin)
				inStockSet[tcin] = true
				task.InStockTCINs = mapKeys(inStockSet)
				// Cancel any pending OOS abort timer for this TCIN.
				gm.oosSinceMu.Lock()
				delete(gm.oosSince, tcin)
				gm.oosSinceMu.Unlock()
				gm.logTaskEvent(task.ID, "%s", line)
				if len(inStockSet) == 1 {
					updateBadge("green", "Product In Stock")
				} else {
					updateBadge("green", "Products In Stock")
				}
				return

			case strings.HasPrefix(line, "[OOS] "):
				tcin := strings.TrimSpace(strings.TrimPrefix(line, "[OOS] "))
				delete(inStockSet, tcin)
				task.InStockTCINs = mapKeys(inStockSet)
				if gm.alertManager != nil {
					gm.alertManager.MarkOOS(tcin)
				}
				// Start the 10-second OOS persistence window. Only one timer per TCIN
				// — if the TCIN is already tracked as OOS, skip (timer already running).
				gm.oosSinceMu.Lock()
				if _, alreadyTracked := gm.oosSince[tcin]; !alreadyTracked {
					gm.oosSince[tcin] = time.Now()
					oosStart := gm.oosSince[tcin]
					gm.oosSinceMu.Unlock()
					go func(t string, since time.Time) {
						timer := time.NewTimer(10 * time.Second)
						defer timer.Stop()
						select {
						case <-timer.C:
							// Verify the TCIN is still OOS (not cancelled by an [INSTOCK] signal).
							gm.oosSinceMu.Lock()
							current, still := gm.oosSince[t]
							gm.oosSinceMu.Unlock()
							if still && current == since {
								gm.abortCheckoutsForTCIN(t)
							}
						case <-ctx.Done():
						}
					}(tcin, oosStart)
				} else {
					gm.oosSinceMu.Unlock()
				}
				gm.logTaskEvent(task.ID, "%s", line)
				if len(inStockSet) > 0 {
					if len(inStockSet) == 1 {
						updateBadge("green", "Product In Stock")
					} else {
						updateBadge("green", "Products In Stock")
					}
				} else if singular {
					updateBadge("red", "Product OOS")
				} else {
					updateBadge("red", "Products OOS")
				}
				return

			case strings.HasPrefix(line, "[INFO] Testing proxy "):
				ip := strings.TrimPrefix(line, "[INFO] Testing proxy ")
				ip = strings.TrimSuffix(ip, "...")
				updateBadge("gray", "Scanning: "+ip)
				gm.logTaskEvent(task.ID, "%s", line)
				return

			case strings.HasPrefix(line, "[PROXY_SWITCH] none ->"):
				rest := strings.TrimPrefix(line, "[PROXY_SWITCH] none -> ")
				if idx := strings.Index(rest, " "); idx > 0 {
					rest = rest[:idx]
				}
				updateBadge("gray", "Live: "+rest)
				gm.logTaskEvent(task.ID, "%s", line)
				return

			case strings.HasPrefix(line, "[PROXY_SWITCH] Locked in "):
				ip := strings.TrimSpace(strings.TrimPrefix(line, "[PROXY_SWITCH] Locked in "))
				updateBadge("gray", "Live: "+ip)
				gm.logTaskEvent(task.ID, "%s", line)
				return

			case strings.HasPrefix(line, "[PROXY_READY] "):
				proxyStr := strings.TrimSpace(strings.TrimPrefix(line, "[PROXY_READY] "))
				if task.MonitorConfig != nil && proxyStr != "" {
					task.MonitorConfig.LastWorkingProxy = proxyStr
					task.MonitorConfig.ProxyListHash = currentProxyHash
					gm.taskStorage.SaveTask(task)
				}
				return // internal protocol, don't log

			case strings.HasPrefix(line, "[PROXY_SWITCH] ") && strings.Contains(line, " -> "):
				rest := strings.TrimPrefix(line, "[PROXY_SWITCH] ")
				if idx := strings.Index(rest, " -> "); idx > 0 {
					rest = rest[idx+4:]
				}
				if idx := strings.Index(rest, " "); idx > 0 {
					rest = rest[:idx]
				}
				updateBadge("gray", "Scanning: "+rest)
				gm.logTaskEvent(task.ID, "%s", line)
				return
			}

			// All other lines: log verbatim
			gm.logTaskEvent(task.ID, "%s", line)
		},
	}

	localMonitor, err := monitor.NewLocalMonitor(monitorConfig)
	if err != nil {
		gm.logTaskEvent(task.ID, "❌ Failed to create local monitor: %v", err)
		task.Status = "stopped"
		gm.taskStorage.SaveTask(task)
		return
	}

	task.Status = "running"
	gm.taskStorage.SaveTask(task)
	runtime.EventsEmit(gm.ctx, "tasks:updated", nil)

	gm.logTaskEvent(task.ID, "✅ Chrome monitor started — monitoring %d SKUs every %dms", len(config.SKUs), delay)

	localMonitor.Start(ctx)

	// Wait for context cancellation (Stop button or Eclipse close)
	<-ctx.Done()

	gm.logTaskEvent(task.ID, "🛑 Local monitor stopping...")

	localMonitor.Stop()

	// Clear cached in-stock state so restarted tasks don't get stale replays.
	gm.alertManager.ClearInStock(config.SKUs)

	// Clear OOS timer entries for this monitor's SKUs so stale timers can't
	// fire after the monitor has stopped.
	gm.oosSinceMu.Lock()
	for _, tcin := range config.SKUs {
		delete(gm.oosSince, tcin)
	}
	gm.oosSinceMu.Unlock()

	gm.logTaskEvent(task.ID, "✅ Local monitor stopped cleanly")

	task.Status = "stopped"
	task.StatusText = ""
	task.InStockTCINs = nil
	gm.taskStorage.SaveTask(task)
	runtime.EventsEmit(gm.ctx, "tasks:updated", nil)
}

// runTaskWorkerServerMode runs task worker using server WebSocket alerts
func (gm *GUIManager) runTaskWorkerServerMode(ctx context.Context, task *storage.Task, account *storage.Account, profile *storage.Profile) {
	gm.logTaskEvent(task.ID, "🔄 [%s] Worker started - server mode (24/7 monitoring)", account.Email)

	// Perform authentication check (same as local mode)
	if err := gm.validateAndRefreshAccount(ctx, task, account); err != nil {
		gm.logTaskEvent(task.ID, "❌ [%s] Authentication failed: %v", account.Email, err)
		return
	}

	// Clear any leftover cart items (step 1 only — no ATC preload writes)
	gm.logTaskEvent(task.ID, "🗑️  [%s] Clearing cart at task start...", account.Email)
	if err := gm.clearCartOnly(task); err != nil {
		gm.logTaskEvent(task.ID, "⚠️  [%s] Cart clear failed (non-fatal): %v", account.Email, err)
	}

	// Subscribe to AlertManager (receives alerts from both serverside and local monitors)
	alertChan := gm.alertManager.Subscribe(task.ID, task.AllowedSKUs)
	defer gm.alertManager.Unsubscribe(task.ID)

	gm.logTaskEvent(task.ID, "✅ [%s] Subscribed to alerts - waiting for monitor tasks", account.Email)

	// Token refresh timer — fires relative to actual token expiry, not a fixed interval.
	// This prevents all tasks started simultaneously from refreshing at the same second.
	initialRefreshDelay := tokenRefreshDelay(account)
	refreshTimer := time.NewTimer(initialRefreshDelay)
	defer refreshTimer.Stop()

	gm.logTaskEvent(task.ID, "⏰ [%s] Next token refresh in %s", account.Email, initialRefreshDelay.Round(time.Second))

	// Worker loop
	for {
		select {
		case <-ctx.Done():
			gm.logTaskEvent(task.ID, "🛑 [%s] Worker stopping (shutdown signal)", account.Email)
			return

		case <-refreshTimer.C:
			// Proactive token refresh — reschedule based on new expiry after each cycle
			nextDelay := gm.refreshTokenPeriodically(ctx, task, account)
			refreshTimer.Reset(nextDelay)
			gm.logTaskEvent(task.ID, "⏰ [%s] Next token refresh in %s", account.Email, nextDelay.Round(time.Second))

		case alert, ok := <-alertChan:
			if !ok {
				// Channel closed - exit
				gm.logTaskEvent(task.ID, "🛑 [%s] Alert channel closed", account.Email)
				return
			}

			// Check if this is a multi-cart force ping (sku1+sku2+sku3 syntax)
			if len(alert.MultiCartTCINs) > 1 {
				gm.logTaskEvent(task.ID, "📢 [%s] Multi-cart force ping received: %s",
					account.Email, strings.Join(alert.MultiCartTCINs, " + "))

				// Set task status to running
				task.Status = "running"
				gm.taskStorage.SaveTask(task)

				// Build multi-cart alert struct for executeCheckoutFlow
				multiCartData := struct {
					TCINs        []string
					ProductNames []string
					Quantities   []int
					BypassLimit  bool
					ForcePing    bool
					IsMultiCart  bool
				}{
					TCINs:        alert.MultiCartTCINs,
					ProductNames: alert.MultiCartNames,
					Quantities:   make([]int, len(alert.MultiCartTCINs)),
					BypassLimit:  false,
					ForcePing:    false,
					IsMultiCart:  true,
				}
				for i := range multiCartData.Quantities {
					multiCartData.Quantities[i] = 1 // Tasks override with their own Quantity field
				}

				if gm.executeCheckoutFlow(ctx, task, account, profile, multiCartData) {
					return
				}
				continue
			}

			// Single SKU alert (existing behavior)
			gm.logTaskEvent(task.ID, "📢 [%s] Stock alert received: %s from %s monitor",
				account.Email, alert.TCIN, alert.Source)

			// Check if task should respond to this TCIN (skip for force pings — they hit all tasks)
			if alert.Source != "force_ping" && !task.ContainsTCIN(alert.TCIN) {
				gm.logTaskEvent(task.ID, "   ⏭️  [%s] Ignoring alert (TCIN not in allowed list)", account.Email)
				continue
			}

			gm.logTaskEvent(task.ID, "   ✅ [%s] Processing alert (TCIN match)", account.Email)

			// Convert storage.StockAlert to server.StockAlert for backward compatibility
			serverAlert := server.StockAlert{
				SKU:       alert.SKU,
				TCIN:      alert.TCIN,
				Title:     alert.Title,
				Available: alert.Available,
				Timestamp: alert.Timestamp,
			}

			// Execute checkout using existing checkout logic
			if gm.executeServerAlert(ctx, task, account, profile, serverAlert) {
				return // Exit worker loop immediately — no more alerts processed
			}
		}
	}
}


// getShapeHeadersFromBank retrieves fresh Shape cookies from the cookie pool.
// Returns: (shapeHeaders, proxyAddr, cookieID, source, error)
// `source` is the pool-origin tag from cookie.Metadata.Source (e.g. "shape-api"
// for ClearCaptcha, "shape2-atc" for the browser harvester). Used by the
// checkout_attempts log so each ATC line shows which harvester produced the set.
func (gm *GUIManager) getShapeHeadersFromBank() (map[string]string, string, string, string, error) {
	if gm.cookiePool == nil {
		return nil, "", "", "", fmt.Errorf("cookie pool not initialized")
	}

	// Prefer API cookies first, then fall back to any cookie (browser-harvested)
	cookie, err := gm.cookiePool.GetBestCookieBySource("shape-api")
	if err != nil || cookie == nil {
		cookie, err = gm.cookiePool.GetBestCookie()
	}
	if err != nil {
		return nil, "", "", "", fmt.Errorf("failed to get cookie from pool: %w", err)
	}
	if cookie == nil {
		return nil, "", "", "", fmt.Errorf("cookie pool empty")
	}

	// Extract Shape headers from ShapeData field
	shapeHeaders := make(map[string]string)
	if cookie.ShapeData != nil && len(cookie.ShapeData) > 0 {
		for key, value := range cookie.ShapeData {
			if strValue, ok := value.(string); ok {
				shapeHeaders[key] = strValue
			}
		}
	}

	// Extract proxy information from cookie
	var proxyAddr string
	if cookie.Proxy != nil {
		// Format proxy as host:port:user:pass or host:port
		if cookie.Proxy.Username != "" && cookie.Proxy.Password != "" {
			proxyAddr = fmt.Sprintf("%s:%s:%s:%s",
				cookie.Proxy.Host, cookie.Proxy.Port,
				cookie.Proxy.Username, cookie.Proxy.Password)
		} else {
			proxyAddr = fmt.Sprintf("%s:%s",
				cookie.Proxy.Host, cookie.Proxy.Port)
		}
	}

	if len(shapeHeaders) == 0 {
		return nil, "", "", "", fmt.Errorf("cookie has no Shape headers")
	}

	source := cookie.Metadata.Source
	if source == "" {
		source = "unknown"
	}
	return shapeHeaders, proxyAddr, cookie.ID, source, nil
}

// clearCartOnly removes existing items from the cart without touching payment/address endpoints.
// Called on every normal task restart so leftover items from a previous run are cleaned up
// without triggering profile-write rate limits.
func (gm *GUIManager) clearCartOnly(task *storage.Task) error {
	account, err := gm.accountStorage.LoadAccount(task.AccountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}

	client := &http.Client{Timeout: 30 * time.Second}

	setHeaders := func(req *http.Request) {
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://www.target.com")
		req.Header.Set("Referer", "https://www.target.com/cart")
		req.Header.Set("sec-ch-ua-mobile", "?0")
		req.Header.Set("sec-ch-ua-platform", `"Windows"`)
		req.Header.Set("sec-fetch-dest", "empty")
		req.Header.Set("sec-fetch-mode", "cors")
		req.Header.Set("sec-fetch-site", "same-site")
		req.Header.Set("x-application-name", "web")
		req.Header.Set("Cookie", account.BuildFullCookieHeader())
	}

	getReq, err := http.NewRequest("GET",
		fmt.Sprintf("https://carts.target.com/web_checkouts/v1/lite_carts?cart_type=REGULAR&key=%s&client_feature=header", API_KEY),
		nil)
	if err != nil {
		return fmt.Errorf("failed to create GET cart request: %w", err)
	}
	setHeaders(getReq)

	getResp, err := client.Do(getReq)
	if err != nil {
		return fmt.Errorf("failed to GET cart: %w", err)
	}
	getBody, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()

	if getResp.StatusCode != http.StatusOK {
		if getResp.StatusCode == 404 {
			gm.logTaskEvent(task.ID, "   ℹ️  [%s] No existing cart", account.Email)
		} else {
			return fmt.Errorf("GET cart returned status %d: %s", getResp.StatusCode, string(getBody))
		}
		return nil
	}

	var cartResp struct {
		CartItems []struct {
			CartItemID string `json:"cart_item_id"`
			TCIN       string `json:"tcin"`
			Quantity   int    `json:"quantity"`
		} `json:"cart_items"`
	}
	if err := json.Unmarshal(getBody, &cartResp); err == nil && len(cartResp.CartItems) > 0 {
		gm.logTaskEvent(task.ID, "   🗑️  [%s] Clearing %d existing item(s)...", account.Email, len(cartResp.CartItems))
		for i, item := range cartResp.CartItems {
			delURL := fmt.Sprintf(
				"https://carts.target.com/web_checkouts/v1/cart_items/%s?cart_type=REGULAR&field_groups=ADDRESSES%%2CCART%%2CCART_ITEMS%%2CFINANCE_PROVIDERS%%2CPROMOTION_CODES%%2CSUMMARY&key=%s",
				item.CartItemID, API_KEY)
			const maxRetries = 10
			for attempt := 1; attempt <= maxRetries; attempt++ {
				delReq, _ := http.NewRequest("DELETE", delURL, nil)
				setHeaders(delReq)
				delResp, err := client.Do(delReq)
				if err != nil {
					if attempt < maxRetries {
						time.Sleep(2 * time.Second)
						continue
					}
					return fmt.Errorf("failed to delete cart item %d (TCIN: %s): %v", i+1, item.TCIN, err)
				}
				delBody, _ := io.ReadAll(delResp.Body)
				delResp.Body.Close()
				if delResp.StatusCode == http.StatusOK || delResp.StatusCode == 404 {
					gm.logTaskEvent(task.ID, "   ✅ [%s] Removed item %d/%d (TCIN: %s)", account.Email, i+1, len(cartResp.CartItems), item.TCIN)
					break
				}
				if attempt == maxRetries {
					return fmt.Errorf("failed to delete cart item %d (TCIN: %s) after %d attempts: status %d %s",
						i+1, item.TCIN, maxRetries, delResp.StatusCode, string(delBody))
				}
				time.Sleep(2 * time.Second)
			}
		}
	}
	return nil
}

// clearCartAtTaskStart clears stale cart items and payment instructions at task start.
// Uses the Shikari preload pattern: clear items → ATC dummy SKU → pre_checkout → delete PI → delete dummy.
// shippingAddressID, when non-empty, is included as a fulfillment pin on the dummy ATC so the
// cart session caches the current profile address before the real checkout starts.
func (gm *GUIManager) clearCartAtTaskStart(task *storage.Task, shippingAddressID, billingAddressID, expectedShippingLine1 string) error {
	account, err := gm.accountStorage.LoadAccount(task.AccountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}

	const dummySKU = "84081853"

	client := &http.Client{Timeout: 30 * time.Second}

	setHeaders := func(req *http.Request) {
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://www.target.com")
		req.Header.Set("Referer", "https://www.target.com/cart")
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36")
		req.Header.Set("sec-ch-ua", `"Chromium";v="124", "Google Chrome";v="124", "Not_A Brand";v="99"`)
		req.Header.Set("sec-ch-ua-mobile", "?0")
		req.Header.Set("sec-ch-ua-platform", `"Windows"`)
		req.Header.Set("sec-fetch-dest", "empty")
		req.Header.Set("sec-fetch-mode", "cors")
		req.Header.Set("sec-fetch-site", "same-site")
		req.Header.Set("x-application-name", "web")
		req.Header.Set("Cookie", account.BuildFullCookieHeader())
	}

	// ── Step 1: GET lite_carts, clear any existing items ─────────────────────
	getReq, err := http.NewRequest("GET",
		fmt.Sprintf("https://carts.target.com/web_checkouts/v1/lite_carts?cart_type=REGULAR&key=%s&client_feature=header", API_KEY),
		nil)
	if err != nil {
		return fmt.Errorf("failed to create GET cart request: %w", err)
	}
	setHeaders(getReq)

	getResp, err := client.Do(getReq)
	if err != nil {
		return fmt.Errorf("failed to GET cart: %w", err)
	}
	getBody, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()

	if getResp.StatusCode != http.StatusOK {
		if getResp.StatusCode == 404 {
			gm.logTaskEvent(task.ID, "   ℹ️  [%s] No existing cart", account.Email)
		} else {
			return fmt.Errorf("GET cart returned status %d: %s", getResp.StatusCode, string(getBody))
		}
	} else {
		var cartResp struct {
			CartItems []struct {
				CartItemID string `json:"cart_item_id"`
				TCIN       string `json:"tcin"`
				Quantity   int    `json:"quantity"`
			} `json:"cart_items"`
		}
		if err := json.Unmarshal(getBody, &cartResp); err == nil && len(cartResp.CartItems) > 0 {
			gm.logTaskEvent(task.ID, "   🗑️  [%s] Clearing %d existing item(s)...", account.Email, len(cartResp.CartItems))
			for i, item := range cartResp.CartItems {
				delURL := fmt.Sprintf(
					"https://carts.target.com/web_checkouts/v1/cart_items/%s?cart_type=REGULAR&field_groups=ADDRESSES%%2CCART%%2CCART_ITEMS%%2CFINANCE_PROVIDERS%%2CPROMOTION_CODES%%2CSUMMARY&key=%s",
					item.CartItemID, API_KEY)
				const maxRetries = 10
				success := false
				for attempt := 1; attempt <= maxRetries; attempt++ {
					delReq, _ := http.NewRequest("DELETE", delURL, nil)
					setHeaders(delReq)
					delResp, err := client.Do(delReq)
					if err != nil {
						if attempt < maxRetries {
							time.Sleep(2 * time.Second)
							continue
						}
						return fmt.Errorf("failed to delete cart item %d (TCIN: %s): %v", i+1, item.TCIN, err)
					}
					delBody, _ := io.ReadAll(delResp.Body)
					delResp.Body.Close()
					if delResp.StatusCode == http.StatusOK || delResp.StatusCode == 404 {
						gm.logTaskEvent(task.ID, "   ✅ [%s] Removed item %d/%d (TCIN: %s)", account.Email, i+1, len(cartResp.CartItems), item.TCIN)
						success = true
						break
					}
					if attempt == maxRetries {
						return fmt.Errorf("failed to delete cart item %d (TCIN: %s) after %d attempts: status %d %s",
							i+1, item.TCIN, maxRetries, delResp.StatusCode, string(delBody))
					}
					time.Sleep(2 * time.Second)
				}
				if !success {
					return fmt.Errorf("failed to delete cart item %d (TCIN: %s)", i+1, item.TCIN)
				}
			}
		}
	}

	// ── Step 2: ATC dummy SKU (no Shape needed) ───────────────────────────────
	gm.logTaskEvent(task.ID, "   🔄 [%s] Preload: ATC dummy SKU...", account.Email)
	cartItemFields := map[string]interface{}{
		"tcin":            dummySKU,
		"quantity":        1,
		"item_channel_id": "10",
	}
	if shippingAddressID != "" {
		cartItemFields["fulfillment"] = map[string]interface{}{
			"fulfillment_type": "SHIPPING",
			"address_id":       shippingAddressID,
		}
		gm.logTaskEvent(task.ID, "   📍 [%s] Preload: pinning fulfillment to address %s", account.Email, shippingAddressID)
	}
	atcPayload, _ := json.Marshal(map[string]interface{}{
		"cart_type":        "REGULAR",
		"channel_id":       "10",
		"shopping_context": "DIGITAL",
		"cart_item":        cartItemFields,
	})
	atcURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart_items?field_groups=CART%%2CCART_ITEMS%%2CSUMMARY&key=%s", API_KEY)
	var atcResult struct {
		CartID     string `json:"cart_id"`
		CartItemID string `json:"cart_item_id"`
	}
	atcOK := false
	for attempt := 1; attempt <= 3; attempt++ {
		atcReq, err := http.NewRequest("POST", atcURL, bytes.NewReader(atcPayload))
		if err != nil {
			gm.logTaskEvent(task.ID, "   ⚠️  [%s] Preload ATC req failed: %v (skipping PI reset)", account.Email, err)
			return nil
		}
		setHeaders(atcReq)

		atcResp, err := client.Do(atcReq)
		if err != nil {
			if attempt < 3 {
				gm.logTaskEvent(task.ID, "   ⚠️  [%s] Preload ATC attempt %d/3 failed: %v — retrying...", account.Email, attempt, err)
				time.Sleep(500 * time.Millisecond)
				continue
			}
			gm.logTaskEvent(task.ID, "   ⚠️  [%s] Preload ATC failed after 3 attempts: %v (skipping PI reset)", account.Email, err)
			return nil
		}
		atcBody, _ := io.ReadAll(atcResp.Body)
		atcResp.Body.Close()

		if atcResp.StatusCode == 201 {
			json.Unmarshal(atcBody, &atcResult)
			atcOK = true
			break
		}
		if attempt < 3 {
			gm.logTaskEvent(task.ID, "   ⚠️  [%s] Preload ATC attempt %d/3 status %d — retrying...", account.Email, attempt, atcResp.StatusCode)
			time.Sleep(500 * time.Millisecond)
		} else {
			gm.logTaskEvent(task.ID, "   ⚠️  [%s] Preload ATC status %d after 3 attempts (skipping PI reset)", account.Email, atcResp.StatusCode)
			gm.logTaskEvent(task.ID, "   🔍 [%s] Preload ATC last response headers: %v", account.Email, atcResp.Header)
			gm.logTaskEvent(task.ID, "   🔍 [%s] Preload ATC last response body: %s", account.Email, string(atcBody))
		}
	}
	if !atcOK {
		return nil
	}
	gm.logTaskEvent(task.ID, "   ✅ [%s] Preload ATC ok", account.Email)

	// ── Step 2.5: PATCH cart to update selected_profile_address_id ────────────
	// Including ADDRESSES in field_groups so Target refreshes the cart-level address copy.
	// Returns 403 in most cases (cart session locked), kept as a probe.
	if shippingAddressID != "" {
		gm.logTaskEvent(task.ID, "   🔄 [%s] Preload: PATCH cart address → %s...", account.Email, shippingAddressID)
		patchBody, _ := json.Marshal(map[string]interface{}{
			"cart_type":                   "REGULAR",
			"channel_id":                  "10",
			"selected_profile_address_id": shippingAddressID,
		})
		patchURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart?cart_type=REGULAR&field_groups=ADDRESSES%%2CCART%%2CCART_ITEMS%%2CSUMMARY&key=%s", API_KEY)
		patchReq, err := http.NewRequest("PATCH", patchURL, bytes.NewReader(patchBody))
		if err == nil {
			setHeaders(patchReq)
			patchResp, err := client.Do(patchReq)
			if err != nil {
				gm.logTaskEvent(task.ID, "   ⚠️  [%s] Cart PATCH failed: %v", account.Email, err)
			} else {
				patchRespBody, _ := io.ReadAll(patchResp.Body)
				patchResp.Body.Close()
				var patchResult struct {
					Cart struct {
						SelectedProfileAddressID string `json:"selected_profile_address_id"`
					} `json:"cart"`
					SelectedProfileAddressID string `json:"selected_profile_address_id"`
				}
				json.Unmarshal(patchRespBody, &patchResult)
				resolvedAddr := patchResult.SelectedProfileAddressID
				if resolvedAddr == "" {
					resolvedAddr = patchResult.Cart.SelectedProfileAddressID
				}
				if resolvedAddr == "" {
					resolvedAddr = "(not in response)"
				}
				gm.logTaskEvent(task.ID, "   🔍 [%s] Cart PATCH status %d → selected_profile_address_id: %s",
					account.Email, patchResp.StatusCode, resolvedAddr)
			}
		}
	}

	// ── Step 2.75: PATCH cart item fulfillment to refresh cart address copy ───
	// Equivalent to Shikari's "Adding shipping address" step after ATC.
	// Target maintains a denormalized address copy per cart that only refreshes
	// when explicitly told which address to use via cart_items PATCH.
	if atcResult.CartItemID != "" && shippingAddressID != "" {
		gm.logTaskEvent(task.ID, "   🔄 [%s] Preload: PATCH cart item %s fulfillment → %s...", account.Email, atcResult.CartItemID, shippingAddressID)
		patchItemPayload, _ := json.Marshal(map[string]interface{}{
			"cart_type":  "REGULAR",
			"channel_id": "10",
			"cart_item": map[string]interface{}{
				"fulfillment": map[string]interface{}{
					"address_id":       shippingAddressID,
					"fulfillment_type": "SHIPPING",
				},
			},
		})
		patchItemURL := fmt.Sprintf("https://carts.target.com/web_checkouts/v1/cart_items/%s?field_groups=CART%%2CCART_ITEMS%%2CSUMMARY&key=%s", atcResult.CartItemID, API_KEY)
		patchItemReq, err := http.NewRequest("PATCH", patchItemURL, bytes.NewReader(patchItemPayload))
		if err == nil {
			setHeaders(patchItemReq)
			patchItemResp, err := client.Do(patchItemReq)
			if err != nil {
				gm.logTaskEvent(task.ID, "   ⚠️  [%s] Cart item PATCH failed: %v", account.Email, err)
			} else {
				patchItemBody, _ := io.ReadAll(patchItemResp.Body)
				patchItemResp.Body.Close()
				var patchItemResult struct {
					CartItem struct {
						Fulfillment struct {
							AddressID string `json:"address_id"`
						} `json:"fulfillment"`
					} `json:"cart_item"`
					Fulfillment struct {
						AddressID string `json:"address_id"`
					} `json:"fulfillment"`
				}
				json.Unmarshal(patchItemBody, &patchItemResult)
				resolvedItemAddr := patchItemResult.CartItem.Fulfillment.AddressID
				if resolvedItemAddr == "" {
					resolvedItemAddr = patchItemResult.Fulfillment.AddressID
				}
				if resolvedItemAddr == "" {
					resolvedItemAddr = "(not in response)"
				}
				gm.logTaskEvent(task.ID, "   🔍 [%s] Cart item PATCH status %d → fulfillment address: %s",
					account.Email, patchItemResp.StatusCode, resolvedItemAddr)
			}
		}
	}

	// ── Step 3: pre_checkout → surface stale PIs and verify cart address ──────
	// Use billing address ID for selected_profile_address_id when available.
	// The billing address is freshly created by the validator so it has no stale
	// cart-level snapshot; Target creates a fresh copy → correct address data.
	// Fall back to shipping address ID if billing is not set.
	preCartAddrID := billingAddressID
	if preCartAddrID == "" {
		preCartAddrID = shippingAddressID
	}
	gm.logTaskEvent(task.ID, "   🔄 [%s] Preload: pre_checkout (addr: %s)...", account.Email, preCartAddrID)
	preCheckoutBody := map[string]interface{}{
		"cart_type":  "REGULAR",
		"channel_id": "10",
	}
	if preCartAddrID != "" {
		preCheckoutBody["selected_profile_address_id"] = preCartAddrID
	}
	prePayload, _ := json.Marshal(preCheckoutBody)
	preReq, err := http.NewRequest("POST",
		fmt.Sprintf("https://carts.target.com/web_checkouts/v1/pre_checkout?cart_type=REGULAR&field_groups=ADDRESSES%%2CPAYMENT_INSTRUCTIONS&key=%s", API_KEY),
		bytes.NewReader(prePayload))
	if err != nil {
		gm.logTaskEvent(task.ID, "   ⚠️  [%s] Preload pre_checkout req failed: %v", account.Email, err)
	} else {
		setHeaders(preReq)
		preResp, err := client.Do(preReq)
		if err != nil {
			gm.logTaskEvent(task.ID, "   ⚠️  [%s] Preload pre_checkout failed: %v", account.Email, err)
		} else {
			preBody, _ := io.ReadAll(preResp.Body)
			preResp.Body.Close()

			var preResult struct {
				SelectedProfileAddressID string `json:"selected_profile_address_id"`
				PaymentInstructions      []struct {
					PaymentInstructionID string `json:"payment_instruction_id"`
					CardType             string `json:"card_type"`
					CardNumber           string `json:"card_number"`
				} `json:"payment_instructions"`
				Addresses []struct {
					ProfileAddressID string `json:"profile_address_id"`
					AddressLine1     string `json:"address_line1"`
					AddressLine2     string `json:"address_line2"`
					AddressType      string `json:"address_type"`
					Selected         bool   `json:"selected"`
				} `json:"addresses"`
			}
			json.Unmarshal(preBody, &preResult)
			if preResult.SelectedProfileAddressID != "" {
				gm.logTaskEvent(task.ID, "   🔍 [%s] Preload pre_checkout selected_profile_address_id: %s",
					account.Email, preResult.SelectedProfileAddressID)
			}
			var cartShippingLine1 string
			for _, addr := range preResult.Addresses {
				if addr.AddressType == "SHIPPING" || addr.AddressType == "BOTH" || addr.Selected {
					gm.logTaskEvent(task.ID, "   🔍 [%s] Preload cart shipping addr: %q (profile_id: %s, type: %s)",
						account.Email, addr.AddressLine1, addr.ProfileAddressID, addr.AddressType)
					if cartShippingLine1 == "" {
						cartShippingLine1 = addr.AddressLine1
					}
				}
			}

			// Log stale cart address detection. Target ignores selected_profile_address_id
			// in the pre_checkout body and always uses the cart's own baked-in address,
			// so address overrides are ineffective. The only fix is to delete the cart
			// session (step 5.5 below) so the next checkout ATC creates a fresh one.
			if expectedShippingLine1 != "" && cartShippingLine1 != "" &&
				!strings.EqualFold(cartShippingLine1, expectedShippingLine1) {
				gm.logTaskEvent(task.ID, "   ⚠️  [%s] Cart address stale (%q ≠ expected %q) — will attempt cart DELETE to force fresh session",
					account.Email, cartShippingLine1, expectedShippingLine1)
			}

			if preResp.StatusCode == 201 && len(preResult.PaymentInstructions) > 0 {
				// ── Step 4: DELETE each stale PI ─────────────────────────────
				gm.logTaskEvent(task.ID, "   🗑️  [%s] Preload: deleting %d stale PI(s)...", account.Email, len(preResult.PaymentInstructions))
				for _, pi := range preResult.PaymentInstructions {
					piDelURL := fmt.Sprintf(
						"https://carts.target.com/checkout_payments/v1/payment_instructions/%s?cart_id=%s&key=%s",
						pi.PaymentInstructionID, atcResult.CartID, API_KEY)
					for attempt := 1; attempt <= 3; attempt++ {
						piReq, _ := http.NewRequest("DELETE", piDelURL, nil)
						setHeaders(piReq)
						piResp, err := client.Do(piReq)
						if err != nil {
							if attempt < 3 {
								time.Sleep(500 * time.Millisecond)
								continue
							}
							gm.logTaskEvent(task.ID, "   ⚠️  [%s] PI DELETE failed: %v", account.Email, err)
							break
						}
						io.Copy(io.Discard, piResp.Body)
						piResp.Body.Close()
						if piResp.StatusCode == 204 || piResp.StatusCode == http.StatusOK || piResp.StatusCode == 404 {
							gm.logTaskEvent(task.ID, "   ✅ [%s] PI cleared (%s %s)", account.Email, pi.CardType, pi.CardNumber)
							break
						}
						if attempt < 3 {
							time.Sleep(500 * time.Millisecond)
						}
					}
				}
			} else {
				gm.logTaskEvent(task.ID, "   ✅ [%s] Preload: no stale PIs found", account.Email)
			}
		}
	}

	// ── Step 5: DELETE dummy item ──────────────────────────────────────────────
	if atcResult.CartItemID != "" {
		dummyDelURL := fmt.Sprintf(
			"https://carts.target.com/web_checkouts/v1/cart_items/%s?cart_type=REGULAR&field_groups=ADDRESSES%%2CCART%%2CCART_ITEMS%%2CFINANCE_PROVIDERS%%2CPROMOTION_CODES%%2CSUMMARY&key=%s",
			atcResult.CartItemID, API_KEY)
		dummyReq, _ := http.NewRequest("DELETE", dummyDelURL, nil)
		setHeaders(dummyReq)
		dummyResp, err := client.Do(dummyReq)
		if err != nil {
			gm.logTaskEvent(task.ID, "   ⚠️  [%s] Preload dummy DELETE failed: %v", account.Email, err)
		} else {
			io.Copy(io.Discard, dummyResp.Body)
			dummyResp.Body.Close()
			gm.logTaskEvent(task.ID, "   ✅ [%s] Preload complete — cart and PIs cleared", account.Email)
		}
	}

	// Note: DELETE /cart (session destroy) requires Shape auth and cannot be done here.
	// The checkout worker's clearCart() handles this right before ATC, where Shape is available.
	return nil
}

// tokenRefreshDelay returns how long to wait before the next proactive refresh.
// It targets 15 minutes before the token's ExpiresAt, plus a random jitter of
// 0-120 s so simultaneous task starts don't all hit /client_tokens at once.
// Returns 0 (refresh immediately) when the token is already in or past the window.
func tokenRefreshDelay(account *storage.Account) time.Duration {
	if account.AuthCookies.ExpiresAt == "" {
		return 0
	}
	expiresAt, err := time.Parse(time.RFC3339, account.AuthCookies.ExpiresAt)
	if err != nil {
		return 0
	}
	// Refresh 15 minutes before expiry
	delay := time.Until(expiresAt) - 15*time.Minute
	if delay <= 0 {
		return 0
	}
	// Spread concurrent refreshes over a 2-minute window
	jitter := time.Duration(rand.Intn(121)) * time.Second
	return delay + jitter
}

// validateAndRefreshAccount checks and refreshes account tokens if needed
func (gm *GUIManager) validateAndRefreshAccount(ctx context.Context, task *storage.Task, account *storage.Account) error {
	// Validate/refresh token
	gm.logTaskEvent(task.ID, "🔐 [%s] Validating authentication tokens...", account.Email)
	if gm.accountSetup.IsTokenExpired(account) {
		gm.logTaskEvent(task.ID, "🔄 [%s] Token expired - refreshing...", account.Email)
		gm.tokenRefreshMu.Lock()
		err := gm.accountSetup.RefreshAccessToken(account, account.ShapeHeaders)
		gm.tokenRefreshMu.Unlock()
		if err != nil {
			return fmt.Errorf("token refresh failed: %w", err)
		}
		gm.accountStorage.SaveAccount(account)
		gm.logTaskEvent(task.ID, "✅ [%s] Token refreshed (expires: %s)", account.Email, account.AuthCookies.ExpiresAt)
	} else {
		gm.logTaskEvent(task.ID, "✅ [%s] Token valid (expires: %s)", account.Email, account.AuthCookies.ExpiresAt)
	}

	return nil
}

// refreshTokenPeriodically handles proactive token refresh for task workers.
// Returns the duration until the next refresh should fire.
func (gm *GUIManager) refreshTokenPeriodically(ctx context.Context, task *storage.Task, account *storage.Account) time.Duration {
	gm.logTaskEvent(task.ID, "⏰ [%s] Proactive token refresh triggered", account.Email)

	if gm.accountSetup.IsTokenExpired(account) {
		gm.logTaskEvent(task.ID, "🔄 [%s] Refreshing token...", account.Email)

		taskLogger := func(format string, args ...interface{}) {
			gm.logTaskEvent(task.ID, format, args...)
		}

		// Serialize concurrent refresh calls so simultaneous task startups don't
		// pile onto /client_tokens from the same IP and get rate-limited.
		gm.tokenRefreshMu.Lock()
		originalLogger := gm.accountSetup.LogFunc
		gm.accountSetup.LogFunc = taskLogger
		err := gm.accountSetup.RefreshAccessToken(account, account.ShapeHeaders)
		gm.accountSetup.LogFunc = originalLogger
		gm.tokenRefreshMu.Unlock()

		if err != nil {
			gm.logTaskEvent(task.ID, "❌ [%s] Token refresh failed: %v — retrying in 10 min", account.Email, err)
			return 10 * time.Minute
		}

		gm.logTaskEvent(task.ID, "✅ [%s] Token refreshed (expires: %s)", account.Email, account.AuthCookies.ExpiresAt)
		if err := gm.accountStorage.SaveAccount(account); err != nil {
			gm.logTaskEvent(task.ID, "⚠️  Failed to save updated account: %v", err)
		}
	} else {
		gm.logTaskEvent(task.ID, "✓ [%s] Token still valid (expires: %s)", account.Email, account.AuthCookies.ExpiresAt)
	}

	return tokenRefreshDelay(account)
}

// executeServerAlert processes a stock alert from the server and executes checkout
func (gm *GUIManager) executeServerAlert(ctx context.Context, task *storage.Task, account *storage.Account, profile *storage.Profile, alert server.StockAlert) (shouldStop bool) {
	// Update task status to running
	task.Status = "running"
	gm.taskStorage.SaveTask(task)

	// Convert server alert to format expected by checkout logic
	// The existing checkout logic expects the multi-cart format
	multiCartAlert := struct {
		TCINs        []string
		ProductNames []string
		Quantities   []int
		BypassLimit  bool
		ForcePing    bool
		IsMultiCart  bool
	}{
		TCINs:        []string{alert.TCIN},
		ProductNames: []string{alert.Title},
		Quantities:   []int{1},
		BypassLimit:  false,
		ForcePing:    false,
		IsMultiCart:  false,
	}

	// Execute checkout using the existing checkout worker logic
	// This will handle Shape headers, cart operations, and placement
	// NOTE: Attempt tracking is now done in executeCheckoutFlow to avoid duplicate increments
	return gm.executeCheckoutFlow(ctx, task, account, profile, multiCartAlert)
}

// executeCheckoutFlow handles the full checkout process (reuse existing logic)
func (gm *GUIManager) executeCheckoutFlow(ctx context.Context, task *storage.Task, account *storage.Account, profile *storage.Profile, alert interface{}) (shouldStop bool) {
	gm.logTaskEvent(task.ID, "🚀 [%s] Executing checkout flow...", account.Email)

	// Parse alert structure (expects anonymous struct with TCINs, ProductNames, etc.)
	var multiCartAlert struct {
		TCINs        []string
		ProductNames []string
		Quantities   []int
		BypassLimit  bool
		ForcePing    bool
		IsMultiCart  bool
	}

	// Type assertion to extract alert data
	switch a := alert.(type) {
	case storage.StockAlert:
		// Convert StockAlert to multiCartAlert format
		multiCartAlert.TCINs = []string{a.TCIN}
		multiCartAlert.ProductNames = []string{a.Title}
		multiCartAlert.Quantities = []int{1}
		multiCartAlert.BypassLimit = false
		multiCartAlert.ForcePing = false
		multiCartAlert.IsMultiCart = false
	default:
		// Assume it's already in the multiCartAlert format (anonymous struct)
		// Try to convert using reflection-free approach via interface{}
		alertData, ok := a.(struct {
			TCINs        []string
			ProductNames []string
			Quantities   []int
			BypassLimit  bool
			ForcePing    bool
			IsMultiCart  bool
		})
		if !ok {
			gm.logTaskEvent(task.ID, "❌ [%s] Unknown alert type: %T", account.Email, a)
			return
		}
		multiCartAlert = alertData
	}

	// Validate alert has TCINs
	if len(multiCartAlert.TCINs) == 0 {
		gm.logTaskEvent(task.ID, "❌ [%s] No TCINs in alert", account.Email)
		return
	}

	firstTCIN := multiCartAlert.TCINs[0]

	// Try to acquire checkout lock (prevents concurrent checkouts for same TCIN)
	if !task.TryStartCheckout(firstTCIN) {
		gm.logTaskEvent(task.ID, "⏭️  [%s] Skipping - checkout already in progress for %s",
			account.Email, firstTCIN)
		return
	}
	defer task.FinishCheckout(firstTCIN)

	// Get current attempt state
	currentAttempts := task.GetAttemptCount(firstTCIN)
	lastAttemptTime, hasTimestamp := task.GetAttemptTime(firstTCIN)

	// Check if Force Ping (bypass all limits)
	if multiCartAlert.ForcePing {
		gm.logTaskEvent(task.ID, "🔓 [%s] FORCE PING: Bypassing attempt limits and cooldowns", account.Email)
		currentAttempts = 0
	} else if task.MaxCheckoutAttempts > 0 && currentAttempts >= task.MaxCheckoutAttempts {
		// Check if cooldown expired (5 minutes)
		if hasTimestamp {
			timeSinceLastAttempt := time.Since(lastAttemptTime)
			cooldownDuration := 5 * time.Minute

			if timeSinceLastAttempt >= cooldownDuration {
				// Cooldown expired - RESET
				gm.logTaskEvent(task.ID, "🔄 [%s] Cooldown expired for %s - resetting attempts",
					account.Email, firstTCIN)
				task.ResetCheckoutAttemptsAndTime(firstTCIN)
				currentAttempts = 0
			} else {
				// Still in cooldown - BLOCK
				remainingCooldown := cooldownDuration - timeSinceLastAttempt
				gm.logTaskEvent(task.ID, "⚠️  [%s] Max checkout attempts reached for %s (%d/%d)",
					account.Email, firstTCIN, currentAttempts, task.MaxCheckoutAttempts)
				gm.logTaskEvent(task.ID, "   Cooldown: %.0f seconds remaining until reset",
					remainingCooldown.Seconds())
				return
			}
		} else {
			// No timestamp (legacy) - just block
			gm.logTaskEvent(task.ID, "⏭️  [%s] Skipping checkout - reached attempt limit: %d/%d",
				account.Email, currentAttempts, task.MaxCheckoutAttempts)
			return
		}
	}

	// Increment attempt counter AND record timestamp
	task.IncrementAttemptCount(firstTCIN)
	task.SetAttemptTime(firstTCIN, time.Now())
	attemptCount := task.GetAttemptCount(firstTCIN)

	productDesc := ""
	if len(multiCartAlert.ProductNames) > 0 {
		productDesc = multiCartAlert.ProductNames[0]
	}
	if multiCartAlert.IsMultiCart && len(multiCartAlert.TCINs) > 1 {
		productDesc = fmt.Sprintf("multi-cart (%d items)", len(multiCartAlert.TCINs))
	}

	gm.logTaskEvent(task.ID, "📊 [%s] Checkout attempt #%d for %s", account.Email, attemptCount, productDesc)

	// Save task with updated attempt count; clear any stale badge from the previous run
	task.Status = "running"
	task.StatusText = ""
	gm.taskStorage.SaveTask(task)
	runtime.EventsEmit(gm.ctx, "tasks:updated", nil)

	// Get Shape headers from cookie pool (API cookies preferred, then browser cookies)
	var shapeHeaders map[string]string
	var cookieIDFromBank string

	gm.logTaskEvent(task.ID, "🍪 [%s] Pulling Shape cookie from pool...", account.Email)
	proxyFromCookie := ""
	var bankErr error
	var cookieSource string
	shapeHeaders, proxyFromCookie, cookieIDFromBank, cookieSource, bankErr = gm.getShapeHeadersFromBank()
	if bankErr != nil {
		// No fallback to account.ShapeHeaders — those are login-origin and will 401 Shape every time.
		// Re-queue the task so it picks up on the next alert with a fresh pool pull.
		gm.logTaskEvent(task.ID, "⚠️  [%s] Cookie pool empty (%v) — skipping ATC; task re-queued to waiting",
			account.Email, bankErr)
		// Emit a one-line marker into the checkout_attempts log so post-mortem can
		// see the pool-empty skip alongside request/response blocks.
		logger.LogShapeSource(account.Email, "NO-POOL-SKIP", "", 0, 0, "", "", 0, 0)
		task.Status = "waiting"
		gm.taskStorage.SaveTask(task)
		return
	}

	// Cookie is used for its Shape headers, but its harvest proxy is NOT
	// used for routing anymore — the task's ProxyGroupID decides the outbound
	// proxy. `proxyFromCookie` is kept for diagnostic logging only.
	taskProxy, proxyErr := gm.PickTaskProxy(task, rand.Int())
	if proxyErr != nil {
		gm.logTaskEvent(task.ID, "❌ [%s] %v", account.Email, proxyErr)
		task.Status = "waiting"
		gm.taskStorage.SaveTask(task)
		return
	}
	task.AssignedProxy = taskProxy

	if task.ProxyGroupID == "" {
		gm.logTaskEvent(task.ID, "🌐 [%s] Outbound: localhost (direct)", account.Email)
	} else {
		maskedTask := proxy.MaskProxy(taskProxy)
		if proxyFromCookie != "" && proxyFromCookie != taskProxy {
			maskedCookie := proxy.MaskProxy(proxyFromCookie)
			gm.logTaskEvent(task.ID, "🌐 [%s] Cookie harvested on %s, task outbound proxy %s",
				account.Email, maskedCookie, maskedTask)
		} else {
			gm.logTaskEvent(task.ID, "🌐 [%s] Task outbound proxy: %s", account.Email, maskedTask)
		}
	}

	if err := gm.taskStorage.SaveTask(task); err != nil {
		gm.logTaskEvent(task.ID, "⚠️  [%s] Failed to save task with assigned proxy: %v",
			account.Email, err)
	}

	shapeCount := 0
	for key := range shapeHeaders {
		if strings.HasPrefix(strings.ToLower(key), "x-gyjwza5z-") {
			shapeCount++
		}
	}
	gm.logTaskEvent(task.ID, "✅ [%s] Shape cookie retrieved (%d headers, source: %s, cookie: %s)",
		account.Email, shapeCount, cookieSource, cookieIDFromBank)

	if err := gm.assignTaskProxyAndUA(task); err != nil {
		gm.logTaskEvent(task.ID, "❌ [%s] Failed to assign proxy/UA: %v", account.Email, err)
		task.Status = "waiting"
		gm.taskStorage.SaveTask(task)
		return
	}

	// Execute checkout
	if len(multiCartAlert.TCINs) == 1 {
		gm.logTaskEvent(task.ID, "🛒 [%s] Starting checkout for TCIN %s...", account.Email, multiCartAlert.TCINs[0])
	} else {
		tcinsStr := strings.Join(multiCartAlert.TCINs, ", ")
		gm.logTaskEvent(task.ID, "🛒 [%s] Starting multi-cart checkout for TCINs: %s...", account.Email, tcinsStr)
	}

	// Load webhook config
	webhookConfig, _ := gm.webhookStorage.LoadWebhook()
	var webhookURL string
	if webhookConfig != nil && webhookConfig.Enabled {
		webhookURL = webhookConfig.URL
	}

	// Create checkout worker with proxy manager for rotation
	checkoutWorker := worker.NewCheckoutWorker(gm.dataDir, webhookURL, gm.cookiePool, gm.proxyManager, gm.botSettings, gm.serverClient)
	checkoutWorker.SetProfileLoader(gm.profileStorage.LoadProfile)

	// Attach simulation interceptor if sim mode is currently enabled.
	// Workers started while sim is off get no interceptor; sim applies only to
	// tasks started after enabling, so existing tasks are never retroactively affected.
	gm.simMu.Lock()
	if gm.simConfig != nil && gm.simConfig.Enabled {
		checkoutWorker.SetSimConfig(gm.simConfig)
	}
	gm.simMu.Unlock()

	// Wire real-time status badge updates into the checkout worker.
	// Same pattern as the monitor task's updateBadge closure: write StatusText,
	// persist the task, then emit the Wails event so the frontend re-fetches.
	checkoutWorker.SetStatusCallback(func(colorKey, text string) {
		newText := colorKey + "|" + text
		if task.StatusText == newText {
			return
		}
		task.StatusText = newText
		gm.taskStorage.SaveTask(task)
		runtime.EventsEmit(gm.ctx, "tasks:updated", nil)
	})

	// Register an OOS abort channel for this checkout flow. If firstTCIN stays
	// out of stock for 10+ seconds while this flow is running, abortCheckoutsForTCIN
	// closes the channel, the worker detects it at the next retry boundary, and
	// returns ErrOOSAbort so the task resets to waiting cleanly.
	oosAbortCh := make(chan struct{})
	gm.oosAbortMu.Lock()
	gm.activeCheckoutTCIN[task.ID] = firstTCIN
	gm.activeCheckoutAborts[task.ID] = oosAbortCh
	gm.oosAbortMu.Unlock()
	defer func() {
		gm.oosAbortMu.Lock()
		delete(gm.activeCheckoutTCIN, task.ID)
		delete(gm.activeCheckoutAborts, task.ID)
		gm.oosAbortMu.Unlock()
	}()
	checkoutWorker.SetOOSAbortCh(oosAbortCh)

	// Attach the task's proxy group to the worker so retries rotate through it.
	// Empty list means localhost (direct) — the worker handles this naturally.
	if task.ProxyGroupID != "" {
		taskProxies, proxyListErr := gm.resolveProxies("group:" + task.ProxyGroupID)
		if proxyListErr != nil {
			gm.logTaskEvent(task.ID, "❌ [%s] %v", account.Email, proxyListErr)
			task.Status = "waiting"
			gm.taskStorage.SaveTask(task)
			return
		}
		checkoutWorker.SetTaskProxyList(taskProxies)
	}

	// Attach the 429 rate-limit proxy list. Falls back to the task's main proxy
	// group when no dedicated list is configured.
	rlGroupID := task.RateLimitProxyGroupID
	if rlGroupID == "" {
		rlGroupID = task.ProxyGroupID
	}
	if rlGroupID != "" {
		rlProxies, rlErr := gm.resolveProxies("group:" + rlGroupID)
		if rlErr == nil {
			checkoutWorker.SetRateLimitProxies(rlProxies)
		} else {
			gm.logTaskEvent(task.ID, "⚠️ [%s] Failed to load 429 proxy list (%s): %v — falling back to task proxies", account.Email, rlGroupID, rlErr)
		}
	}

	// Init per-task TLS client (Chrome JA3 + proxy lock-in).
	// Must be called after SetTaskProxyList so task.AssignedProxy reflects the correct first proxy.
	checkoutWorker.InitTaskTLSClient(task.AssignedProxy)

	// Shape 3 cookies are Firefox-harvested — switch TLS to Firefox_135 so the
	// JA4 fingerprint, UA, and absence of sec-ch-ua headers all match the harvest session.
	if cookieSource == "shape3-atc" {
		checkoutWorker.ApplyFirefoxTLS(task.AssignedProxy)
	}

	// Build product URLs array
	productURLs := make([]string, len(multiCartAlert.TCINs))
	for i, tcin := range multiCartAlert.TCINs {
		productURLs[i] = fmt.Sprintf("https://www.target.com/p/A-%s", tcin)
	}

	// Log global event for force ping
	if multiCartAlert.ForcePing {
		if len(multiCartAlert.ProductNames) > 0 {
			gm.AddGlobalLog(fmt.Sprintf("🎯 Force Ping executing for %s (bypassing limits)", multiCartAlert.ProductNames[0]))
		} else {
			gm.AddGlobalLog("🎯 Force Ping executing (bypassing limits)")
		}
	}

	// Execute checkout with automatic retry logic
	// Use quantities from alert, or default to CheckoutQuantity if not specified
	// test_and_cancel always uses qty=1 regardless of alert or settings
	quantities := multiCartAlert.Quantities
	if task.TaskType == "test_and_cancel" {
		quantities = make([]int, len(multiCartAlert.TCINs))
		for i := range quantities {
			quantities[i] = 1
		}
	} else if len(quantities) == 0 || quantities[0] == 0 {
		// Use default quantity for all items
		quantities = make([]int, len(multiCartAlert.TCINs))
		for i := range quantities {
			quantities[i] = gm.botSettings.CheckoutQuantity
		}
	}

	cookieID := cookieIDFromBank // Use cookie ID from bank for deletion on failure

	// Pass arrays directly to ExecuteCheckoutWithRetry (no wrapping needed).
	// cookieSource is the pool-origin tag (shape-api / shape2-atc) from the
	// initial pool pull — threaded through so the first ATC's log line is
	// tagged correctly before any retry would update it.
	err := checkoutWorker.ExecuteCheckoutWithRetry(account, profile, task, multiCartAlert.TCINs, multiCartAlert.ProductNames, productURLs, quantities, cookieID, shapeHeaders, cookieSource)

	// The checkout worker consumed at least one pool cookie (success deletes
	// the used cookie; Shape-block deletes the burned cookie; either way the
	// pool size changed). Nudge the frontend now so the count reflects reality
	// within ~HTTP-RTT instead of waiting up to 30s for the cleanup worker tick.
	gm.emitCookieCountUpdate()

	// OOS abort: item went OOS for 10+ seconds mid-checkout.
	// Show the "Item OOS" badge briefly, then reset to waiting so the task is
	// immediately ready for the next restock ping.
	if errors.Is(err, worker.ErrOOSAbort) {
		gm.logTaskEvent(task.ID, "⏸️  [%s] Item OOS — checkout interrupted, returning to waiting", account.Email)
		task.StatusText = "amber|Item OOS"
		gm.taskStorage.SaveTask(task)
		runtime.EventsEmit(gm.ctx, "tasks:updated", nil)
		time.Sleep(800 * time.Millisecond)
		task.Status = "waiting"
		task.StatusText = ""
		gm.taskStorage.SaveTask(task)
		runtime.EventsEmit(gm.ctx, "tasks:updated", nil)
		return false
	}

	// Shape block retries exhausted — stop the task with a persistent red badge.
	// Do NOT call StopTask: the goroutine exits on return true and its defer cleans up
	// taskContexts; a StopTask call would race and overwrite the badge we just set.
	if err != nil && strings.Contains(err.Error(), "shape_blocked_max_retries") {
		gm.logTaskEvent(task.ID, "🛡️  [%s] Shape blocked — retries exhausted, stopping task", account.Email)
		task.Status = "stopped"
		task.StatusText = "red|Shape Retries Exhausted"
		gm.taskStorage.SaveTask(task)
		runtime.EventsEmit(gm.ctx, "tasks:updated", nil)
		return true
	}

	// Stop on ATC: ErrATCOnlyComplete means all ATCs succeeded; any other error means ATC failed.
	// Either way the task stops and gets a terminal status badge — no checkout was attempted.
	// Do NOT call StopTask here: the goroutine will exit on return true and its defer removes
	// the entry from taskContexts. A StopTask call would race with that exit and reset the
	// status to "stopped", overwriting the badge we just set.
	if task.StopOnATC {
		if errors.Is(err, worker.ErrATCOnlyComplete) {
			gm.logTaskEvent(task.ID, "✅ [%s] ATC ONLY: cart added successfully", account.Email)
			task.Status = "atc_success"
		} else {
			gm.logTaskEvent(task.ID, "❌ [%s] ATC ONLY: failed — %v", account.Email, err)
			task.Status = "atc_failed"
		}
		task.StatusText = ""
		gm.taskStorage.SaveTask(task)
		runtime.EventsEmit(gm.ctx, "tasks:updated", nil)
		return true
	}

	if err == nil {
		gm.logTaskEvent(task.ID, "✅ [%s] Checkout completed successfully!", account.Email)

		// test_and_cancel: immediately cancel the confirmed order
		if task.TaskType == "test_and_cancel" {
			refID := checkoutWorker.LastReferenceID()
			if refID == "" {
				// No order ID — can't cancel; log and fall through to waiting.
				gm.logTaskEvent(task.ID, "⚠️  [%s] No order reference ID captured — returning to waiting", account.Email)
			} else {
				gm.logTaskEvent(task.ID, "🗑️  [%s] Cancelling order %s...", account.Email, refID)
				if cancelErr := checkoutWorker.CancelOrder(account, refID); cancelErr != nil {
					gm.logTaskEvent(task.ID, "❌ [%s] Cancel failed: %v", account.Email, cancelErr)
					task.Status = "stopped"
					task.StatusText = "red|Manual Cancellation Failed"
					gm.taskStorage.SaveTask(task)
					runtime.EventsEmit(gm.ctx, "tasks:updated", nil)
					return true
				} else {
					gm.logTaskEvent(task.ID, "✅ [%s] Successfully cancelled order %s", account.Email, refID)
					skuDisplay := strings.Join(multiCartAlert.TCINs, " + ")
					productDisplay := strings.Join(multiCartAlert.ProductNames, " + ")
					imageURL := ""
					if task.MonitorConfig != nil && len(multiCartAlert.TCINs) > 0 {
						info := task.MonitorConfig.ProductInfos[multiCartAlert.TCINs[0]]
						imageURL = info.ImageURL
					}
					checkoutWorker.SendCancelledWebhook(account.Email, refID, skuDisplay, productDisplay, profile.Name, len(quantities), imageURL)
					// Stop with a persistent badge — do NOT call StopTask (race condition).
					task.Status = "stopped"
					task.StatusText = "green|Order Canceled: Manual Cancel"
					gm.taskStorage.SaveTask(task)
					runtime.EventsEmit(gm.ctx, "tasks:updated", nil)
					return true
				}
			}
		}

		// Check if task should stop after success
		if task.StopAfterSuccess {
			gm.logTaskEvent(task.ID, "🛑 [%s] Stopping task (StopAfterSuccess enabled, order was placed)", account.Email)
			// Prevent the next Subscribe (on manual restart) from replaying the stale monitor
			// in-stock entry and immediately re-triggering checkout without a new force ping.
			if gm.alertManager != nil {
				gm.alertManager.MarkSkipNextReplay(task.ID)
			}
			// Stop task asynchronously to avoid blocking
			go func() {
				time.Sleep(500 * time.Millisecond) // Brief delay for logs to complete
				gm.StopTask(task.ID)
			}()
			return true
		}
	} else {
		// For test_and_cancel: if Target auto-cancelled the placed order, surface the reason.
		if strings.Contains(err.Error(), "order_placed_but_cancelled:") && (task.TaskType == "test_and_cancel" || task.StopAfterSuccess) {
			rawReason := strings.TrimPrefix(err.Error(), "order_placed_but_cancelled: ")
			if rawReason == "" {
				rawReason = "Unknown"
			}
			// cancelReason format: "CODE | Description | Details" — extract human-readable part
			displayReason := rawReason
			parts := strings.SplitN(rawReason, " | ", 3)
			if len(parts) >= 3 && parts[2] != "" {
				displayReason = strings.TrimPrefix(parts[2], "Policy - ")
			} else if len(parts) >= 2 && parts[1] != "" {
				displayReason = parts[1]
			}
			gm.logTaskEvent(task.ID, "🚫 [%s] Order auto-cancelled by Target: %s", account.Email, rawReason)
			// Prevent stale monitor in-stock replay from triggering immediate checkout on restart.
			if gm.alertManager != nil {
				gm.alertManager.MarkSkipNextReplay(task.ID)
			}
			task.Status = "stopped"
			task.StatusText = fmt.Sprintf("amber|Order Canceled: %s", displayReason)
			gm.taskStorage.SaveTask(task)
			runtime.EventsEmit(gm.ctx, "tasks:updated", nil)
			return true
		}
		gm.logTaskEvent(task.ID, "❌ [%s] Checkout failed: %v", account.Email, err)
	}

	// Reset task status back to waiting, clear stage badge
	task.Status = "waiting"
	task.StatusText = ""
	gm.taskStorage.SaveTask(task)
	runtime.EventsEmit(gm.ctx, "tasks:updated", nil)

	gm.logTaskEvent(task.ID, "🔄 [%s] Ready for next alert...", account.Email)
	return false
}

// GetHarvesterStatus returns current harvester status and cookie count
func (gm *GUIManager) GetHarvesterStatus() (status string, cookieCount int64, lastUpdate string, err error) {
	gm.mu.RLock()
	defer gm.mu.RUnlock()

	// Get process status
	status = gm.harvesterStatus

	// Get cookie count from pool
	if gm.cookiePool == nil {
		return status, 0, "N/A (cookie pool not initialized)", nil
	}

	stats, err := gm.cookiePool.GetPoolStats()
	if err != nil {
		return status, 0, "", fmt.Errorf("failed to get pool stats: %w", err)
	}

	// Report Active (non-expired, usable) cookies, matching app.go:GetHarvesterStatus
	// and emitCookieCountUpdate so all three reporters agree on the number.
	cookieCount = int64(stats.Active)

	// Format last update time
	if stats.LastUpdated > 0 {
		t := time.UnixMilli(stats.LastUpdated)
		lastUpdate = t.Format("2006-01-02 15:04:05")
	} else {
		lastUpdate = "Never"
	}

	return status, cookieCount, lastUpdate, nil
}

// GetCookieQualityStats returns quality distribution of cookies
func (gm *GUIManager) GetCookieQualityStats() (total, high, medium, low int64, err error) {
	gm.mu.RLock()
	defer gm.mu.RUnlock()

	// Get stats from cookie pool
	stats, err := gm.cookiePool.GetPoolStats()
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("failed to get pool stats: %w", err)
	}

	// Convert to int64 and return
	return int64(stats.Total),
		int64(stats.QualityDistribution.High),
		int64(stats.QualityDistribution.Medium),
		int64(stats.QualityDistribution.Low),
		nil
}

// emitCookieCountUpdate broadcasts the current cookie count to the frontend
func (gm *GUIManager) emitCookieCountUpdate() {
	if gm.ctx == nil {
		fmt.Println("⚠️  emitCookieCountUpdate: context is nil, skipping")
		return
	}

	stats, err := gm.cookiePool.GetPoolStats()
	if err != nil {
		fmt.Printf("⚠️  emitCookieCountUpdate: failed to get stats: %v\n", err)
		return
	}

	// Frontend reads `cookieCount` as the top-of-GUI display and the Harvesters
	// tab header. That should be the count of USABLE cookies (non-expired,
	// active) to match what harvesters/ATC actually see. `activeCount` and
	// `expiredCount` are sent separately for any tab that wants to break it
	// down. Initial fetch (app.go:GetHarvesterStatus) already returns
	// poolStats.Active as cookieCount — keeping this consistent so the display
	// doesn't jitter between the initial load value and the first event.
	// int values (not int64) so Wails serializes them as plain JS numbers in
	// the JSON payload without any chance of bigint wrapping for small counts.
	payload := map[string]interface{}{
		"cookieCount":  stats.Active,
		"activeCount":  stats.Active,
		"totalCount":   stats.Total,
		"expiredCount": stats.Expired,
	}
	fmt.Printf("📡 Emitting harvester:cookies_updated active=%d total=%d expired=%d\n",
		stats.Active, stats.Total, stats.Expired)
	runtime.EventsEmit(gm.ctx, "harvester:cookies_updated", payload)
}

// startCookieCleanupWorker runs a background goroutine that periodically cleans up
// expired cookies and enforces pool limits. Runs for entire GUI lifetime.
func (gm *GUIManager) startCookieCleanupWorker() {
	gm.mu.Lock()
	if gm.cleanupWorkerActive {
		gm.mu.Unlock()
		return // Already running
	}
	gm.cleanupWorkerStop = make(chan bool)
	gm.cleanupWorkerActive = true
	gm.mu.Unlock()

	fmt.Println("🧹 Cookie cleanup worker started")

	// Run initial cleanup immediately
	gm.enforcePoolLimits()

	// Emit initial cookie stats to frontend
	gm.emitCookieCountUpdate()

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			removed := gm.enforcePoolLimits()
			if removed > 0 {
				// Emit updated count to frontend
				gm.emitCookieCountUpdate()
			}
		case <-gm.cleanupWorkerStop:
			fmt.Println("🛑 Cookie cleanup worker stopped")
			gm.mu.Lock()
			gm.cleanupWorkerActive = false
			gm.mu.Unlock()
			return
		}
	}
}

// startRodCleanupWorker runs continuous background cleanup of old rod browser profiles.
// Runs for ENTIRE GUI lifetime, cleaning every 2 minutes regardless of harvester state.
// This prevents the temp directory from filling up during 24/7 operation.
func (gm *GUIManager) startRodCleanupWorker() {
	gm.mu.Lock()
	if gm.rodCleanupActive {
		gm.mu.Unlock()
		return
	}
	gm.rodCleanupStop = make(chan bool)
	gm.rodCleanupActive = true
	gm.mu.Unlock()

	fmt.Println("🧹 Rod profile cleanup worker started (runs every 2 minutes)")

	// Kill any zombie browser processes from previous crashed sessions
	fmt.Println("🔪 Killing zombie browser processes from previous sessions...")
	cleanup.KillZombieBrowsers()
	time.Sleep(500 * time.Millisecond) // Give OS time to release handles

	// Initial cleanup - remove any orphaned profiles from previous sessions
	cleanup.CleanupRodProfiles(5 * time.Minute)

	ticker := time.NewTicker(2 * time.Minute) // Cleanup every 2 minutes
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			// Clean profiles older than 5 minutes (active browsers are newer)
			cleanup.CleanupRodProfiles(5 * time.Minute)
		case <-gm.rodCleanupStop:
			fmt.Println("🛑 Rod profile cleanup worker stopped")
			cleanup.CleanupRodProfiles(0) // Final cleanup - remove ALL
			gm.mu.Lock()
			gm.rodCleanupActive = false
			gm.mu.Unlock()
			return
		}
	}
}

// enforcePoolLimits applies TTL and max count limits to the cookie pool.
// Returns the number of cookies removed.
func (gm *GUIManager) enforcePoolLimits() int {
	settings := gm.GetBotSettings()
	if settings == nil {
		return 0
	}

	// Use configurable settings (with defaults if not set)
	ttlSeconds := settings.CookieTTLSeconds
	if ttlSeconds == 0 {
		ttlSeconds = 14400 // Default 4 hours
	}

	maxCookies := settings.MaxCookies
	if maxCookies == 0 {
		maxCookies = 50 // Default
	}

	removed, err := gm.cookiePool.CleanupWithSettings(ttlSeconds, maxCookies)
	if err != nil {
		fmt.Printf("⚠️ Cookie cleanup error: %v\n", err)
		return 0
	}

	if removed > 0 {
		fmt.Printf("🧹 Cleaned up %d cookies (TTL: %ds, Max: %d)\n", removed, ttlSeconds, maxCookies)
	}

	return removed
}

// captureLogs reads stdout/stderr from harvester process and stores in memory
func (gm *GUIManager) captureLogs(stdout, stderr io.Reader) {
	scanner := bufio.NewScanner(io.MultiReader(stdout, stderr))
	for scanner.Scan() {
		line := scanner.Text()

		// Store log line
		gm.logsMutex.Lock()
		gm.harvesterLogs = append(gm.harvesterLogs, line)

		// Keep only last 1000 lines
		if len(gm.harvesterLogs) > 1000 {
			gm.harvesterLogs = gm.harvesterLogs[len(gm.harvesterLogs)-1000:]
		}
		gm.logsMutex.Unlock()

		// Also print to console for debugging
		fmt.Println(line)
	}
}

// GetHarvesterLogs returns recent harvester logs (last 100 lines)
func (gm *GUIManager) GetHarvesterLogs() string {
	gm.logsMutex.RLock()
	defer gm.logsMutex.RUnlock()

	if len(gm.harvesterLogs) == 0 {
		return "No logs available yet. Harvester logs will appear here when harvesters are running."
	}

	// Return last 100 lines
	start := len(gm.harvesterLogs) - 100
	if start < 0 {
		start = 0
	}

	return strings.Join(gm.harvesterLogs[start:], "\n")
}

// addCleanupLog appends a cleanup event to the cleanup log buffer
func (gm *GUIManager) addCleanupLog(format string, args ...interface{}) {
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
	gm.cleanupLogsMutex.Lock()
	gm.cleanupLogs = append(gm.cleanupLogs, line)
	if len(gm.cleanupLogs) > 500 {
		gm.cleanupLogs = gm.cleanupLogs[len(gm.cleanupLogs)-500:]
	}
	gm.cleanupLogsMutex.Unlock()
}

// GetCleanupLogs returns recent cleanup log lines as a single string
func (gm *GUIManager) GetCleanupLogs() string {
	gm.cleanupLogsMutex.RLock()
	defer gm.cleanupLogsMutex.RUnlock()
	if len(gm.cleanupLogs) == 0 {
		return ""
	}
	start := len(gm.cleanupLogs) - 100
	if start < 0 {
		start = 0
	}
	return strings.Join(gm.cleanupLogs[start:], "\n")
}

// AddTaskLog appends a log line for a specific task
func (gm *GUIManager) AddTaskLog(taskID string, line string) {
	gm.taskLogsMutex.Lock()
	defer gm.taskLogsMutex.Unlock()

	if gm.taskLogs == nil {
		gm.taskLogs = make(map[string][]string)
	}

	if gm.taskLogs[taskID] == nil {
		gm.taskLogs[taskID] = []string{}
	}

	gm.taskLogs[taskID] = append(gm.taskLogs[taskID], line)

	// Keep only last 500 lines per task in memory
	if len(gm.taskLogs[taskID]) > 500 {
		gm.taskLogs[taskID] = gm.taskLogs[taskID][len(gm.taskLogs[taskID])-500:]
	}

	// Write to persistent file logger
	if taskLogger, exists := gm.taskLoggers[taskID]; exists {
		taskLogger.Log(line)
	}
}

// GetTaskLogs retrieves recent log lines for a task (last 1000 lines from persistent file)
func (gm *GUIManager) GetTaskLogs(taskID string) string {
	gm.taskLogsMutex.RLock()
	defer gm.taskLogsMutex.RUnlock()

	// Try to read from persistent file logger first
	if taskLogger, exists := gm.taskLoggers[taskID]; exists {
		logs, err := taskLogger.GetRecentLogs(1000)
		if err == nil && len(logs) > 0 {
			return strings.Join(logs, "\n")
		}
	}

	// Fallback to in-memory logs
	logs, exists := gm.taskLogs[taskID]
	if !exists || len(logs) == 0 {
		return "No logs available yet.\n\nLogs will appear here when this task receives a stock alert and attempts checkout."
	}

	// Return last 100 lines from memory
	start := len(logs) - 100
	if start < 0 {
		start = 0
	}

	return strings.Join(logs[start:], "\n")
}

// AddGlobalLog appends a global event to the log (for Dashboard)
func (gm *GUIManager) AddGlobalLog(message string) {
	gm.globalLogsMutex.Lock()
	defer gm.globalLogsMutex.Unlock()

	timestamp := time.Now().Format("15:04:05")
	line := fmt.Sprintf("[%s] %s", timestamp, message)

	gm.globalLogs = append(gm.globalLogs, line)

	// Keep only last 1000 lines
	if len(gm.globalLogs) > 1000 {
		gm.globalLogs = gm.globalLogs[len(gm.globalLogs)-1000:]
	}

	// Also print to console
	fmt.Println(line)

	// Write to file
	gm.writeToLogFile(line)
}

// GetGlobalLogs returns recent global logs (last 100 lines)
func (gm *GUIManager) GetGlobalLogs() string {
	gm.globalLogsMutex.RLock()
	defer gm.globalLogsMutex.RUnlock()

	if len(gm.globalLogs) == 0 {
		return "No system events yet.\n\nGlobal events (tasks, harvesters) will appear here."
	}

	// Return last 100 lines
	start := len(gm.globalLogs) - 100
	if start < 0 {
		start = 0
	}

	return strings.Join(gm.globalLogs[start:], "\n")
}

// Close closes connections and stops all tasks/harvesters
func (gm *GUIManager) Close() error {
	// Cancel any pending rod cleanup goroutine from StopHarvesterConfig
	if gm.rodCleanupCancel != nil {
		gm.rodCleanupCancel()
	}

	// Stop cookie cleanup worker
	if gm.cleanupWorkerActive {
		select {
		case gm.cleanupWorkerStop <- true:
		default:
		}
	}

	// Stop rod cleanup worker first (triggers final cleanup of ALL profiles)
	if gm.rodCleanupActive {
		select {
		case gm.rodCleanupStop <- true:
		default:
		}
	}

	// Stop periodic profile cleaner
	if gm.profileCleaner != nil {
		gm.profileCleaner.Stop()
	}

	// Stop tasks if running
	if gm.tasksRunning {
		gm.StopAllTasks()
	}

	// Stop harvesters if running
	if gm.harvesterStatus == "running" {
		gm.StopHarvesters()
	}

	// Stop all Shape 3 Camoufox harvesters (their browsers must die before Eclipse exits)
	gm.runningConfigsMutex.Lock()
	shape3IDs := make([]string, 0, len(gm.runningShape3Configs))
	for id := range gm.runningShape3Configs {
		shape3IDs = append(shape3IDs, id)
	}
	gm.runningConfigsMutex.Unlock()
	for _, id := range shape3IDs {
		_ = gm.StopShape3HarvesterConfig(id)
	}

	// Stop login Shape harvester
	gm.StopLoginShapeHarvester()

	// Close OTP logger
	logger.CloseOTPLogger()

	// Close log file
	if gm.logFile != nil {
		// Write footer to log file
		fmt.Fprintf(gm.logFile, "=== Target Bot Session Ended: %s ===\n", time.Now().Format(time.RFC3339))
		gm.logFile.Close()
		fmt.Println("📝 Log file closed")
	}

	// Close cookie pool if needed
	if gm.cookiePool != nil {
		return gm.cookiePool.Close()
	}
	return nil
}

// PublishStockAlert publishes a stock alert using AlertManager
func (gm *GUIManager) PublishStockAlert(ctx context.Context, alertJSON string) error {
	// Parse alert JSON and publish via AlertManager
	var alertData map[string]interface{}
	if err := json.Unmarshal([]byte(alertJSON), &alertData); err != nil {
		return fmt.Errorf("failed to parse alert JSON: %w", err)
	}

	// Extract SKU and other fields
	sku, _ := alertData["sku"].(string)
	productName, _ := alertData["productName"].(string)

	// Create and publish alert
	alert := storage.StockAlert{
		SKU:       sku,
		TCIN:      sku,
		Title:     productName,
		Available: true,
		Timestamp: time.Now(),
		Source:    "manager",
	}

	if gm.alertManager != nil {
		gm.alertManager.PublishAlert(alert)
	}

	return nil
}

// Shape API config is now distributed from server (no local config needed)

// assignTaskProxyAndUA assigns user-agent to task
// NOTE: Proxy assignment is now handled dynamically by ProxyManager at checkout time
func (gm *GUIManager) assignTaskProxyAndUA(task *storage.Task) error {
	// Skip if user-agent already assigned
	if task.UserAgent != "" {
		return nil
	}

	// Load account for logging
	account, err := gm.accountStorage.LoadAccount(task.AccountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}

	// Assign user-agent (use default Chrome UA)
	task.UserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

	fmt.Printf("✅ [%s] Assigned UA: %s\n", account.Email, task.UserAgent[:50]+"...")

	// task.Proxy is no longer assigned here - proxies are dynamically assigned
	// by ProxyManager during checkout to enable rotation and cooldown

	return nil
}

// ============================================================================
// ACCOUNT MANAGEMENT (NEW - Phase 2)
// ============================================================================

// GetAllAccounts loads all accounts from storage
func (gm *GUIManager) GetAllAccounts() ([]*storage.Account, error) {
	return gm.accountStorage.LoadAllAccounts()
}

// GetAccount loads a single account by ID
func (gm *GUIManager) GetAccount(accountID string) (*storage.Account, error) {
	return gm.accountStorage.LoadAccount(accountID)
}

// CreateAccountWithProxy creates a new account with proxy configuration.
// The account starts as "logged_out" — the user chooses how to log in (Manual or OTP).
// Returns the new account's ID so callers can add it to a group after creation.
func (gm *GUIManager) CreateAccountWithProxy(email, password, loginProxy string) (string, error) {
	// Validate proxy format
	if loginProxy != "localhost" && loginProxy != "" {
		parts := strings.Split(loginProxy, ":")
		if len(parts) != 4 {
			return "", fmt.Errorf("invalid proxy format - expected host:port:user:pass or 'localhost'")
		}
	}

	// Create account
	account := gm.accountStorage.CreateAccount(email)
	account.Password = password     // Optional, stored for reference
	account.LoginProxy = loginProxy // Set proxy configuration

	// Save account (initially logged_out status)
	if err := gm.accountStorage.SaveAccount(account); err != nil {
		return "", fmt.Errorf("failed to save account: %w", err)
	}

	return account.ID, nil
}

// UpdateAccount updates an existing account's information
func (gm *GUIManager) UpdateAccount(account *storage.Account) error {
	return gm.accountStorage.SaveAccount(account)
}

// LoginAccount opens browser for manual login and captures cookies
func (gm *GUIManager) LoginAccount(accountID string) error {
	// Load account
	account, err := gm.accountStorage.LoadAccount(accountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}

	// Capture login cookies with proxy (opens browser, using default browser if configured)
	browserPath := gm.getOTPBrowserPath()
	resolvedProxy, err := gm.resolveSingleProxy(account.LoginProxy)
	if err != nil {
		return fmt.Errorf("failed to resolve login proxy: %w", err)
	}
	if err := gm.accountSetup.CaptureLoginCookiesWithProxy(account, resolvedProxy, browserPath); err != nil {
		return fmt.Errorf("failed to capture login cookies: %w", err)
	}

	// Reload shape headers from disk — JS writes them during login, but Go's
	// in-memory account still has empty ShapeHeaders at this point
	if diskAccount, reloadErr := gm.accountStorage.LoadAccount(accountID); reloadErr == nil {
		if len(diskAccount.ShapeHeaders) > 0 && len(account.ShapeHeaders) == 0 {
			account.ShapeHeaders = diskAccount.ShapeHeaders
			account.ShapeHeadersSource = diskAccount.ShapeHeadersSource
		}
	}

	// Update account status and save
	account.Status = "logged_in"
	account.LastLoginAt = time.Now()
	if err := gm.accountStorage.SaveAccount(account); err != nil {
		return fmt.Errorf("failed to save account after login: %w", err)
	}

	return nil
}

// ClearAccountLogin clears authentication cookies and sets status to logged_out
func (gm *GUIManager) ClearAccountLogin(accountID string) error {
	// Load account
	account, err := gm.accountStorage.LoadAccount(accountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}

	// Clear cookies
	account.AuthCookies = storage.AuthCookies{}
	account.ShapeHeaders = make(map[string]string)
	account.Status = "logged_out"

	// Save account
	if err := gm.accountStorage.SaveAccount(account); err != nil {
		return fmt.Errorf("failed to save account: %w", err)
	}

	return nil
}

// DeleteAccount deletes an account and all associated tasks
func (gm *GUIManager) DeleteAccount(accountID string) error {
	// Load account first
	account, err := gm.accountStorage.LoadAccount(accountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}

	// Find and delete all tasks associated with this account
	tasks, err := gm.taskStorage.LoadAllTasks()
	if err != nil {
		return fmt.Errorf("failed to load tasks: %w", err)
	}

	// Prevent deleting account with running tasks
	for _, task := range tasks {
		if task.AccountID == accountID {
			if task.Status == "running" || task.Status == "waiting" {
				return fmt.Errorf("cannot delete account with running tasks - stop all tasks first")
			}
		}
	}

	deletedTaskCount := 0
	for _, task := range tasks {
		if task.AccountID == accountID {
			if err := gm.taskStorage.DeleteTask(task.ID); err != nil {
				fmt.Printf("⚠️  Warning: Failed to delete task %s: %v\n", task.ID, err)
			} else {
				deletedTaskCount++
			}
		}
	}

	// Delete account
	if err := gm.accountStorage.DeleteAccount(accountID); err != nil {
		return fmt.Errorf("failed to delete account: %w", err)
	}

	fmt.Printf("✅ Deleted account %s and %d associated task(s)\n", account.Email, deletedTaskCount)
	return nil
}

// RequestOTPLogin launches a browser-based OTP login for an account (Phase 1).
// The browser handles the entire auth flow natively — no header replay needed.
func (gm *GUIManager) RequestOTPLogin(ctx context.Context, accountID string) error {
	account, err := gm.accountStorage.LoadAccount(accountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}

	// Close any existing session for this account
	gm.otpBrowserSessionsMu.Lock()
	if old, exists := gm.otpBrowserSessions[accountID]; exists {
		old.close()
		delete(gm.otpBrowserSessions, accountID)
	}
	gm.otpBrowserSessionsMu.Unlock()

	// Get browser path
	browserPath := gm.getOTPBrowserPath()

	// Resolve account's login proxy — pulls one concrete proxy from the account's
	// attached group (if LoginProxy is "group:<id>"), or returns the literal proxy,
	// or "localhost" for empty/localhost input.
	proxyAddr, err := gm.resolveSingleProxy(account.LoginProxy)
	if err != nil {
		return fmt.Errorf("failed to resolve login proxy: %w", err)
	}
	if proxyAddr == "localhost" {
		proxyAddr = "" // startOTPBrowserSession treats empty as no proxy
	}

	// Launch browser and navigate to OTP page
	session, err := startOTPBrowserSession(ctx, account.Email, browserPath, proxyAddr, gm.botSettings.UseExperimentalFingerprints, gm.botSettings.UseMinimalStealth, gm.botSettings.ShinobiMode, gm.exeDir)
	if err != nil {
		return fmt.Errorf("browser OTP login failed: %w", err)
	}
	session.accountID = accountID

	// Store session and start 10-minute timeout
	ctx, cancel := context.WithCancel(context.Background())
	session.cancel = cancel

	gm.otpBrowserSessionsMu.Lock()
	gm.otpBrowserSessions[accountID] = session
	gm.otpBrowserSessionsMu.Unlock()

	go func() {
		select {
		case <-time.After(10 * time.Minute):
			gm.otpBrowserSessionsMu.Lock()
			if s, ok := gm.otpBrowserSessions[accountID]; ok && s == session {
				fmt.Printf("[OTP Browser] Session timed out for %s, closing browser\n", account.Email)
				s.close()
				delete(gm.otpBrowserSessions, accountID)
			}
			gm.otpBrowserSessionsMu.Unlock()
		case <-ctx.Done():
		}
	}()

	return nil // OTP sent — frontend will show code modal
}

// CancelOTPLogin stops a pending OTP login session and closes the browser cleanly.
func (gm *GUIManager) CancelOTPLogin(accountID string) error {
	gm.otpBrowserSessionsMu.Lock()
	session, exists := gm.otpBrowserSessions[accountID]
	if !exists {
		gm.otpBrowserSessionsMu.Unlock()
		return fmt.Errorf("no pending OTP session for this account")
	}
	delete(gm.otpBrowserSessions, accountID)
	gm.otpBrowserSessionsMu.Unlock()

	if session.cancel != nil {
		session.cancel()
	}
	session.close()
	fmt.Printf("[OTP Browser] Session cancelled for account %s\n", accountID)
	return nil
}

// VerifyOTPLogin enters the OTP code in the browser and completes login (Phase 2)
func (gm *GUIManager) VerifyOTPLogin(accountID string, code string) error {
	gm.otpBrowserSessionsMu.Lock()
	session, exists := gm.otpBrowserSessions[accountID]
	if !exists {
		gm.otpBrowserSessionsMu.Unlock()
		return fmt.Errorf("no pending OTP session for this account")
	}
	delete(gm.otpBrowserSessions, accountID)
	gm.otpBrowserSessionsMu.Unlock()

	// Cancel the timeout goroutine
	if session.cancel != nil {
		session.cancel()
	}
	defer session.close()

	// Enter code and complete login in browser
	accessToken, refreshToken, idToken, visitorID, allCookies, deviceFingerprint, err := session.enterOTPAndComplete(code)
	if err != nil {
		return fmt.Errorf("OTP verification failed: %w", err)
	}

	if accessToken == "" {
		return fmt.Errorf("login completed but no accessToken found in cookies")
	}

	// Load and update account
	account, err := gm.accountStorage.LoadAccount(accountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}

	account.AuthCookies = storage.AuthCookies{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		IDToken:      idToken,
		VisitorID:    visitorID,
		ExpiresAt:    time.Now().Add(4 * time.Hour).Format(time.RFC3339),
		ExpiresIn:    14400,
	}
	account.AllCookies = allCookies
	account.DeviceFingerprint = deviceFingerprint
	account.Status = "logged_in"
	account.LastLoginAt = time.Now()

	if err := gm.accountStorage.SaveAccount(account); err != nil {
		return fmt.Errorf("failed to save account: %w", err)
	}

	fmt.Printf("[OTP Browser] Login successful for %s\n", account.Email)
	return nil
}

// ---------- Request-based login (ClearCaptcha API) ----------

// applyRequestLoginResult copies a RequestLoginResult onto an account and persists it.
// Validates token scope (ecom.med required) before saving — rejects degraded tokens
// the same way controller/otp_browser.go:914-921 does.
func (gm *GUIManager) applyRequestLoginResult(account *storage.Account, result *login.RequestLoginResult) error {
	// Validate token scope before writing anything
	scope, scopeErr := validator.ParseTokenScope(result.AccessToken)
	if scopeErr != nil {
		fmt.Printf("[Request Login] WARNING: could not parse token scope: %v\n", scopeErr)
	} else if !validator.HasMinimumScope(scope) {
		fmt.Printf("[Request Login] Token has degraded scope '%s' (need ecom.med) — rejecting\n", scope)
		return fmt.Errorf("request login produced degraded token (scope: %s) — session not upgraded", scope)
	} else {
		fmt.Printf("[Request Login] Token scope validated: %s\n", scope)
	}

	expiresIn := result.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 14400
	}
	account.AuthCookies = storage.AuthCookies{
		AccessToken:  result.AccessToken,
		RefreshToken: result.RefreshToken,
		IDToken:      result.IDToken,
		VisitorID:    result.VisitorID,
		ExpiresAt:    time.Now().Add(time.Duration(expiresIn) * time.Second).Format(time.RFC3339),
		ExpiresIn:    expiresIn,
	}
	if len(result.AllCookies) > 0 {
		account.AllCookies = result.AllCookies
	}
	if len(result.DeviceInfo) > 0 {
		account.DeviceFingerprint = result.DeviceInfo
	}
	// If Target forced a password reset during VerifyOTP, the old stored
	// password is now invalid. Persist the new one so subsequent password-based
	// logins work.
	if result.NewPassword != "" {
		fmt.Printf("[Request Login] Target reset password for %s — overwriting account.password\n", account.Email)
		account.Password = result.NewPassword
	}
	account.Status = "logged_in"
	account.LastLoginAt = time.Now()
	fmt.Printf("[Request Login] Saving account %s — all_cookies=%d, device_fingerprint=%d fields\n",
		account.Email, len(account.AllCookies), len(account.DeviceFingerprint))
	return gm.accountStorage.SaveAccount(account)
}

// resolveProxies converts an account's LoginProxy into a list of proxy strings.
// If LoginProxy is "group:<id>", it loads all proxies from that group.
// Otherwise it returns a single-element list with the literal proxy string.
func (gm *GUIManager) resolveProxies(loginProxy string) ([]string, error) {
	if strings.HasPrefix(loginProxy, "group:") {
		groupID := strings.TrimPrefix(loginProxy, "group:")
		if gm.ProxyGroupStorage == nil {
			return nil, fmt.Errorf("proxy group storage not available")
		}
		group, err := gm.ProxyGroupStorage.Get(groupID)
		if err != nil {
			return nil, fmt.Errorf("proxy group not found: %w", err)
		}
		if len(group.Proxies) == 0 {
			return nil, fmt.Errorf("proxy group '%s' is empty", group.Name)
		}
		var proxies []string
		for _, p := range group.Proxies {
			if p.Username != "" && p.Password != "" {
				proxies = append(proxies, fmt.Sprintf("%s:%d:%s:%s", p.Host, p.Port, p.Username, p.Password))
			} else {
				proxies = append(proxies, fmt.Sprintf("%s:%d", p.Host, p.Port))
			}
		}
		fmt.Printf("[Request Login] Resolved proxy group '%s' → %d proxies\n", group.Name, len(proxies))
		return proxies, nil
	}
	if loginProxy == "" || loginProxy == "localhost" {
		return []string{"localhost"}, nil
	}
	return []string{loginProxy}, nil
}

// resolveSingleProxy returns a single concrete proxy for subsystems that only need one
// upstream (manual login, OTP browser). If LoginProxy is "group:<id>", picks a random
// proxy from the account's attached list. Returns "localhost" for empty/localhost input
// (caller should treat as no-proxy).
func (gm *GUIManager) resolveSingleProxy(loginProxy string) (string, error) {
	if loginProxy == "" || loginProxy == "localhost" {
		return "localhost", nil
	}
	if !strings.HasPrefix(loginProxy, "group:") {
		return loginProxy, nil
	}
	proxies, err := gm.resolveProxies(loginProxy)
	if err != nil {
		return "", err
	}
	return proxies[rand.Intn(len(proxies))], nil
}

// PasswordLoginAPI runs the synchronous 3-step request-based password login.
func (gm *GUIManager) PasswordLoginAPI(ctx context.Context, accountID, apiKey string, statusFn login.StatusFunc) error {
	account, err := gm.accountStorage.LoadAccount(accountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}
	if account.Password == "" {
		return fmt.Errorf("account has no saved password")
	}
	proxies, err := gm.resolveProxies(account.LoginProxy)
	if err != nil {
		return err
	}

	// Select shape source: pool tokens (harvester) > local sidecar > ClearCaptcha.
	var pwGen login.ShapeGenerator
	if gm.requestLoginManager.LoginPool == nil && gm.shapeSidecar != nil && gm.shapeSidecar.IsReady() {
		pwGen = shape.NewSidecarGenerator(gm.shapeSidecar)
	}

	result, err := gm.requestLoginManager.DoPasswordLogin(ctx, accountID, account.Email, account.Password, proxies, apiKey, pwGen, statusFn)
	if err != nil {
		// Surface ErrPasswordNeedsOTP verbatim so the caller can pivot to the OTP flow.
		return err
	}
	if err := gm.applyRequestLoginResult(account, result); err != nil {
		return fmt.Errorf("failed to save account: %w", err)
	}
	fmt.Printf("[Request Login] Password login successful for %s\n", account.Email)
	return nil
}

// RequestOTPLoginAPI runs steps 0-5 of the request-based OTP flow and stores
// the session keyed by accountID. The caller must subsequently call
// VerifyOTPLoginAPI once the code arrives (via IMAP auto-fetch or manual entry).
func (gm *GUIManager) RequestOTPLoginAPI(ctx context.Context, accountID, apiKey string, statusFn login.StatusFunc) error {
	account, err := gm.accountStorage.LoadAccount(accountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}
	proxies, err := gm.resolveProxies(account.LoginProxy)
	if err != nil {
		return err
	}

	// Select shape source: pool tokens (harvester) > local sidecar > ClearCaptcha.
	var gen login.ShapeGenerator
	if gm.requestLoginManager.LoginPool == nil && gm.shapeSidecar != nil && gm.shapeSidecar.IsReady() {
		gen = shape.NewSidecarGenerator(gm.shapeSidecar)
	}

	if err := gm.requestLoginManager.RequestOTP(ctx, accountID, account.Email, proxies, apiKey, gen, statusFn); err != nil {
		return err
	}
	fmt.Printf("[Request Login] OTP sent for %s\n", account.Email)
	return nil
}

// SetShapeSidecar injects the local shape sidecar so RequestOTPLoginAPI can use it
// when the login shape pool is not active.
func (gm *GUIManager) SetShapeSidecar(s *shape.Sidecar) {
	gm.shapeSidecar = s
}

// VerifyOTPLoginAPI finishes the request-based OTP flow (steps 6-10) with the
// provided code and persists the login result onto the account.
func (gm *GUIManager) VerifyOTPLoginAPI(accountID, code string) error {
	account, err := gm.accountStorage.LoadAccount(accountID)
	if err != nil {
		return fmt.Errorf("failed to load account: %w", err)
	}

	result, err := gm.requestLoginManager.VerifyOTP(context.Background(), accountID, code)
	if err != nil {
		return err
	}
	if err := gm.applyRequestLoginResult(account, result); err != nil {
		return fmt.Errorf("failed to save account: %w", err)
	}
	fmt.Printf("[Request Login] OTP verification successful for %s\n", account.Email)
	return nil
}

// CancelOTPLoginAPI drops any pending request-based OTP session for the given account.
func (gm *GUIManager) CancelOTPLoginAPI(accountID string) error {
	return gm.requestLoginManager.CancelOTP(accountID)
}

// getOTPBrowserPath returns the browser executable path for OTP login sessions.
// Priority: settings default_browser_path > system Chrome > running harvester config > empty (Rod auto-detect).
func (gm *GUIManager) getOTPBrowserPath() string {
	// 1. User-configured default browser path from Settings
	if gm.botSettings != nil && gm.botSettings.DefaultBrowserPath != "" {
		if _, err := os.Stat(gm.botSettings.DefaultBrowserPath); err == nil {
			return gm.botSettings.DefaultBrowserPath
		}
	}
	// 2. System Chrome
	chromePaths := []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
	}
	for _, p := range chromePaths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	// 3. Running login harvester config's first browser
	gm.runningConfigsMutex.RLock()
	defer gm.runningConfigsMutex.RUnlock()
	for _, lh := range gm.runningLoginConfigs {
		if len(lh.browserPaths) > 0 {
			return lh.browserPaths[0]
		}
	}
	return "" // Rod auto-detects Chrome
}

// ============================================================================
// LOGIN HARVESTER MANAGEMENT
// ============================================================================

// StartLoginHarvesterConfig starts a login harvester for a specific config.
func (gm *GUIManager) StartLoginHarvesterConfig(config *storage.HarvesterConfig) error {
	gm.runningConfigsMutex.Lock()
	defer gm.runningConfigsMutex.Unlock()

	if _, exists := gm.runningLoginConfigs[config.ID]; exists {
		return fmt.Errorf("login harvester config %s is already running", config.ID)
	}

	var browserPaths []string
	var proxyAddrs []string
	windowCount := 1

	for _, b := range config.Browsers {
		if b.Path != "" {
			browserPaths = append(browserPaths, b.Path)
		}
	}
	if config.WindowCount > 0 {
		windowCount = config.WindowCount
	}

	// Load proxies from proxy group if configured
	if config.ProxyGroupID != "" {
		group, err := gm.ProxyGroupStorage.Get(config.ProxyGroupID)
		if err == nil && group != nil {
			for _, p := range group.Proxies {
				if p.Username != "" && p.Password != "" {
					proxyAddrs = append(proxyAddrs, fmt.Sprintf("%s:%d:%s:%s", p.Host, p.Port, p.Username, p.Password))
				} else {
					proxyAddrs = append(proxyAddrs, fmt.Sprintf("%s:%d", p.Host, p.Port))
				}
			}
		}
	}

	tempDir := filepath.Join(gm.dataDir, "data", "temp")

	// Resolve monitor bounds for window positioning
	var monBounds []monitorBound
	if monitors, err := screen.GetAllMonitors(); err == nil {
		for _, m := range monitors {
			monBounds = append(monBounds, monitorBound{X: m.X, Y: m.Y, Width: m.Width, Height: m.Height})
		}
	}

	// Read settings with defaults
	cookieTTL := gm.botSettings.CookieTTLSeconds
	if cookieTTL == 0 {
		cookieTTL = 14400
	}
	maxCookies := gm.botSettings.MaxCookies
	targetMonitor := gm.botSettings.TargetMonitor

	lh := NewLoginHarvester(browserPaths, proxyAddrs, windowCount, tempDir,
		cookieTTL, maxCookies, targetMonitor, monBounds, gm.cookiePool,
		gm.botSettings.UseExperimentalFingerprints, gm.botSettings.UseMinimalStealth, gm.exeDir)
	if err := lh.Start(); err != nil {
		return err
	}

	gm.runningLoginConfigs[config.ID] = lh

	// Start harvest file watcher to import login_h*.json files into cookie pool
	if !gm.fileWatcherRunning {
		gm.startHarvestFileWatcher(tempDir)
		gm.fileWatcherRunning = true
	}

	return nil
}

// StopLoginHarvesterConfig stops a specific login harvester config.
func (gm *GUIManager) StopLoginHarvesterConfig(configID string) error {
	gm.runningConfigsMutex.Lock()
	defer gm.runningConfigsMutex.Unlock()

	lh, exists := gm.runningLoginConfigs[configID]
	if !exists {
		return nil // not running, no error
	}

	lh.Stop()
	delete(gm.runningLoginConfigs, configID)

	// Stop file watcher if no harvesters of any type are running
	if len(gm.runningLoginConfigs) == 0 && len(gm.runningShape2Configs) == 0 && len(gm.runningConfigs) == 0 && gm.fileWatcherRunning {
		if gm.watchdogStopChan != nil {
			select {
			case gm.watchdogStopChan <- true:
				fmt.Println("👁️ Harvest file watcher stopped (no harvesters running)")
			default:
			}
		}
		gm.fileWatcherRunning = false
	}

	return nil
}

// ============================================================================
// SHAPE 2 ATC HARVESTER MANAGEMENT
// ============================================================================

// StartShape2HarvesterConfig starts a Shape 2 ATC harvester for a specific config.
func (gm *GUIManager) StartShape2HarvesterConfig(config *storage.HarvesterConfig) error {
	gm.runningConfigsMutex.Lock()
	defer gm.runningConfigsMutex.Unlock()

	if _, exists := gm.runningShape2Configs[config.ID]; exists {
		return fmt.Errorf("shape2 ATC harvester config %s is already running", config.ID)
	}

	var browserPaths []string
	var proxyAddrs []string
	windowCount := 1

	for _, b := range config.Browsers {
		if b.Path != "" {
			browserPaths = append(browserPaths, b.Path)
		}
	}
	if config.WindowCount > 0 {
		windowCount = config.WindowCount
	}

	if config.ProxyGroupID != "" {
		group, err := gm.ProxyGroupStorage.Get(config.ProxyGroupID)
		if err == nil && group != nil {
			for _, p := range group.Proxies {
				if p.Username != "" && p.Password != "" {
					proxyAddrs = append(proxyAddrs, fmt.Sprintf("%s:%d:%s:%s", p.Host, p.Port, p.Username, p.Password))
				} else {
					proxyAddrs = append(proxyAddrs, fmt.Sprintf("%s:%d", p.Host, p.Port))
				}
			}
		}
	}

	tempDir := filepath.Join(gm.dataDir, "data", "temp")

	var monBounds []monitorBound
	if monitors, err := screen.GetAllMonitors(); err == nil {
		for _, m := range monitors {
			monBounds = append(monBounds, monitorBound{X: m.X, Y: m.Y, Width: m.Width, Height: m.Height})
		}
	}

	cookieTTL := gm.botSettings.CookieTTLSeconds
	if cookieTTL == 0 {
		cookieTTL = 14400
	}
	maxCookies := gm.botSettings.MaxCookies
	targetMonitor := gm.botSettings.TargetMonitor

	sh := NewShape2ATCHarvester(browserPaths, proxyAddrs, windowCount, tempDir,
		cookieTTL, maxCookies, targetMonitor, monBounds, gm.cookiePool,
		gm.botSettings.UseExperimentalFingerprints, gm.botSettings.UseMinimalStealth,
		gm.botSettings.ShinobiMode, gm.exeDir)
	if err := sh.Start(); err != nil {
		return err
	}

	gm.runningShape2Configs[config.ID] = sh

	if !gm.fileWatcherRunning {
		gm.startHarvestFileWatcher(tempDir)
		gm.fileWatcherRunning = true
	}

	return nil
}

// StopShape2HarvesterConfig stops a specific Shape 2 ATC harvester config.
func (gm *GUIManager) StopShape2HarvesterConfig(configID string) error {
	gm.runningConfigsMutex.Lock()
	defer gm.runningConfigsMutex.Unlock()

	sh, exists := gm.runningShape2Configs[configID]
	if !exists {
		return nil
	}

	sh.Stop()
	delete(gm.runningShape2Configs, configID)

	if len(gm.runningLoginConfigs) == 0 && len(gm.runningShape2Configs) == 0 && len(gm.runningConfigs) == 0 && gm.fileWatcherRunning {
		if gm.watchdogStopChan != nil {
			select {
			case gm.watchdogStopChan <- true:
				fmt.Println("Harvest file watcher stopped (no harvesters running)")
			default:
			}
		}
		gm.fileWatcherRunning = false
	}

	return nil
}

// ============================================================================
// PROFILE MANAGEMENT (NEW - Phase 3)
// ============================================================================

// GetAllProfiles loads all profiles from storage
func (gm *GUIManager) GetAllProfiles() ([]*storage.Profile, error) {
	return gm.profileStorage.LoadAllProfiles()
}

// GetProfile loads a single profile by ID
func (gm *GUIManager) GetProfile(profileID string) (*storage.Profile, error) {
	return gm.profileStorage.LoadProfile(profileID)
}

// GetMasterAddressProfiles returns all profiles flagged as master addresses.
func (gm *GUIManager) GetMasterAddressProfiles() ([]*storage.Profile, error) {
	all, err := gm.profileStorage.LoadAllProfiles()
	if err != nil {
		return nil, err
	}
	var result []*storage.Profile
	for _, p := range all {
		if p.IsMasterAddress {
			result = append(result, p)
		}
	}
	return result, nil
}

// CreateProfile creates a new profile from form data
func (gm *GUIManager) CreateProfile(data map[string]string) error {
	// Create profile
	profile := gm.profileStorage.CreateProfile(data["name"])

	// Email (optional — used by "Match profile to account" task mode)
	profile.Email = data["email"]

	// Populate shipping address
	profile.ShippingAddress.FirstName = data["ship_first_name"]
	profile.ShippingAddress.LastName = data["ship_last_name"]
	profile.ShippingAddress.AddressLine1 = data["ship_address1"]
	profile.ShippingAddress.AddressLine2 = data["ship_address2"]
	profile.ShippingAddress.City = data["ship_city"]
	profile.ShippingAddress.State = data["ship_state"]
	profile.ShippingAddress.ZipCode = data["ship_zip"]
	profile.ShippingAddress.PhoneNumber = data["ship_phone"]
	profile.ShippingAddress.Country = "US"

	// Populate billing address
	profile.BillingAddress.FirstName = data["bill_first_name"]
	profile.BillingAddress.LastName = data["bill_last_name"]
	profile.BillingAddress.AddressLine1 = data["bill_address1"]
	profile.BillingAddress.AddressLine2 = data["bill_address2"]
	profile.BillingAddress.City = data["bill_city"]
	profile.BillingAddress.State = data["bill_state"]
	profile.BillingAddress.ZipCode = data["bill_zip"]
	profile.BillingAddress.Phone = data["bill_phone"]
	profile.BillingAddress.Country = "US"

	// Populate card info
	profile.CardInfo.CardNumber = data["card_number"]
	profile.CardInfo.CardName = data["card_name"]
	profile.CardInfo.ExpiryMonth = data["card_month"]
	profile.CardInfo.ExpiryYear = data["card_year"]
	profile.CardInfo.CVV = data["card_cvv"]
	profile.CardInfo.CardType = data["card_type"]

	profile.IsMasterAddress = data["is_master_address"] == "true"

	// Save profile
	if err := gm.profileStorage.SaveProfile(profile); err != nil {
		return fmt.Errorf("failed to save profile: %w", err)
	}

	fmt.Printf("✅ Created profile: %s (ID: %s)\n", profile.Name, profile.ID)
	return nil
}

// UpdateProfile updates an existing profile from form data
func (gm *GUIManager) UpdateProfile(profileID string, data map[string]string) error {
	// Load existing profile
	profile, err := gm.profileStorage.LoadProfile(profileID)
	if err != nil {
		return fmt.Errorf("failed to load profile: %w", err)
	}

	// Update profile name
	profile.Name = data["name"]
	profile.Email = data["email"]

	// Update shipping address
	profile.ShippingAddress.FirstName = data["ship_first_name"]
	profile.ShippingAddress.LastName = data["ship_last_name"]
	profile.ShippingAddress.AddressLine1 = data["ship_address1"]
	profile.ShippingAddress.AddressLine2 = data["ship_address2"]
	profile.ShippingAddress.City = data["ship_city"]
	profile.ShippingAddress.State = data["ship_state"]
	profile.ShippingAddress.ZipCode = data["ship_zip"]
	profile.ShippingAddress.PhoneNumber = data["ship_phone"]

	// Update billing address
	profile.BillingAddress.FirstName = data["bill_first_name"]
	profile.BillingAddress.LastName = data["bill_last_name"]
	profile.BillingAddress.AddressLine1 = data["bill_address1"]
	profile.BillingAddress.AddressLine2 = data["bill_address2"]
	profile.BillingAddress.City = data["bill_city"]
	profile.BillingAddress.State = data["bill_state"]
	profile.BillingAddress.ZipCode = data["bill_zip"]
	profile.BillingAddress.Phone = data["bill_phone"]

	// Update card info
	profile.CardInfo.CardNumber = data["card_number"]
	profile.CardInfo.CardName = data["card_name"]
	profile.CardInfo.ExpiryMonth = data["card_month"]
	profile.CardInfo.ExpiryYear = data["card_year"]
	profile.CardInfo.CVV = data["card_cvv"]
	profile.CardInfo.CardType = data["card_type"]

	profile.IsMasterAddress = data["is_master_address"] == "true"

	// Save updated profile
	if err := gm.profileStorage.SaveProfile(profile); err != nil {
		return fmt.Errorf("failed to save profile: %w", err)
	}

	fmt.Printf("✅ Updated profile: %s (ID: %s)\n", profile.Name, profile.ID)
	return nil
}

// UpdateProfileEmail is a narrow setter used by the "Distribute emails" bulk
// action. It loads the profile, overwrites only the Email field, and saves.
func (gm *GUIManager) UpdateProfileEmail(profileID, email string) error {
	profile, err := gm.profileStorage.LoadProfile(profileID)
	if err != nil {
		return fmt.Errorf("failed to load profile: %w", err)
	}
	profile.Email = email
	if err := gm.profileStorage.SaveProfile(profile); err != nil {
		return fmt.Errorf("failed to save profile: %w", err)
	}
	return nil
}

// DeleteProfile deletes a profile by ID
// WARNING: Tasks using this profile will lose their profile reference
func (gm *GUIManager) DeleteProfile(profileID string) error {
	// Load profile first
	profile, err := gm.profileStorage.LoadProfile(profileID)
	if err != nil {
		return fmt.Errorf("failed to load profile: %w", err)
	}

	// Check if any tasks are using this profile
	tasks, err := gm.taskStorage.LoadAllTasks()
	if err != nil {
		return fmt.Errorf("failed to load tasks: %w", err)
	}

	// Prevent deleting profile with running tasks
	for _, task := range tasks {
		if task.ProfileID == profileID {
			if task.Status == "running" || task.Status == "waiting" {
				return fmt.Errorf("cannot delete profile used by running tasks - stop all tasks first")
			}
		}
	}

	tasksUsingProfile := 0
	for _, task := range tasks {
		if task.ProfileID == profileID {
			// Clear profile reference from task
			task.ProfileID = ""
			if err := gm.taskStorage.SaveTask(task); err != nil {
				fmt.Printf("⚠️  Warning: Failed to clear profile from task %s: %v\n", task.ID, err)
			} else {
				tasksUsingProfile++
			}
		}
	}

	// Delete profile
	if err := gm.profileStorage.DeleteProfile(profileID); err != nil {
		return fmt.Errorf("failed to delete profile: %w", err)
	}

	fmt.Printf("✅ Deleted profile %s (cleared reference from %d task(s))\n", profile.Name, tasksUsingProfile)
	return nil
}

// LinkProfileToTask links a profile to a task by updating the task's ProfileID
func (gm *GUIManager) LinkProfileToTask(taskID string, profileID string) error {
	// Load task
	task, err := gm.taskStorage.LoadTask(taskID)
	if err != nil {
		return fmt.Errorf("failed to load task: %w", err)
	}

	// Verify profile exists
	profile, err := gm.profileStorage.LoadProfile(profileID)
	if err != nil {
		return fmt.Errorf("failed to load profile: %w", err)
	}

	// Update task
	task.ProfileID = profileID
	if err := gm.taskStorage.SaveTask(task); err != nil {
		return fmt.Errorf("failed to save task: %w", err)
	}

	// Resolve account email
	accountEmail := "(Unknown)"
	if account, err := gm.accountStorage.LoadAccount(task.AccountID); err == nil {
		accountEmail = account.Email
	}

	fmt.Printf("✅ Linked profile '%s' to task for account %s\n", profile.Name, accountEmail)
	return nil
}

// ── Shape 3 Camoufox harvester ────────────────────────────────────────────────

// shape3WorkerCmd holds the resolved command and args to spawn the Shape 3 worker.
type shape3WorkerCmd struct {
	exe  string   // executable path (python.exe or shape3_worker.exe)
	args []string // prefix args before the worker's own flags (e.g. ["shape3_worker.py"])
}

// findShape3Worker locates the worker executable (or Python dev fallback).
// Production: shape3_worker.exe is embedded in Eclipse.exe and extracted to
//
//	%LOCALAPPDATA%\Eclipse\shape3_worker.exe on first use / when updated.
//
// Development: .venv/Scripts/python.exe + shape3_worker.py in the source tree.
func findShape3Worker() (*shape3WorkerCmd, error) {
	// Production path: extract from embedded bytes (no-op when already current).
	if path, err := embedded.Shape3WorkerPath(); err != nil {
		return nil, fmt.Errorf("shape3 worker extraction failed: %w", err)
	} else if path != "" {
		return &shape3WorkerCmd{exe: path}, nil
	}

	// Development fallback: compiled exe in dist/
	devExes := []string{
		filepath.Join("..", "..", "..", "shape3_harvester", "dist", "shape3_worker.exe"),
	}
	for _, c := range devExes {
		if _, err2 := os.Stat(c); err2 == nil {
			abs, _ := filepath.Abs(c)
			return &shape3WorkerCmd{exe: abs}, nil
		}
	}

	// Dev fallback: raw Python script via the venv interpreter.
	// Lets `wails dev` work before PyInstaller is run.
	scriptDirs := []string{
		filepath.Join("..", "..", "..", "shape3_harvester"),
		filepath.Join("..", "..", "shape3_harvester"),
	}
	venvPython := filepath.Join("..", "..", "..", "shape3_harvester", ".venv", "Scripts", "python.exe")
	for _, dir := range scriptDirs {
		script := filepath.Join(dir, "shape3_worker.py")
		if _, err2 := os.Stat(script); err2 == nil {
			// Try venv python first, then system python
			pythonCandidates := []string{
				filepath.Join(dir, ".venv", "Scripts", "python.exe"),
				venvPython,
				"python",
			}
			for _, py := range pythonCandidates {
				absScript, _ := filepath.Abs(script)
				if py == "python" {
					return &shape3WorkerCmd{exe: py, args: []string{absScript}}, nil
				}
				if _, err3 := os.Stat(py); err3 == nil {
					absPy, _ := filepath.Abs(py)
					return &shape3WorkerCmd{exe: absPy, args: []string{absScript}}, nil
				}
			}
		}
	}

	return nil, fmt.Errorf("shape3_worker not found — run build_shape3_worker.bat and place shape3_worker.exe next to eclipse.exe")
}

// StartShape3HarvesterConfig starts a Shape 3 Camoufox harvest process.
// One subprocess handles all workers internally via asyncio coroutines.
func (gm *GUIManager) StartShape3HarvesterConfig(config *storage.HarvesterConfig) error {
	gm.runningConfigsMutex.Lock()
	defer gm.runningConfigsMutex.Unlock()

	if _, exists := gm.runningShape3Configs[config.ID]; exists {
		return fmt.Errorf("shape3 harvester config %s is already running", config.Name)
	}

	workerCmd, err := findShape3Worker()
	if err != nil {
		return err
	}
	fmt.Printf("[Shape3] Worker: %s %v\n", workerCmd.exe, workerCmd.args)

	// Collect proxy strings from the proxy group.
	var proxies []string
	if config.ProxyGroupID != "" && gm.ProxyGroupStorage != nil {
		if group, err2 := gm.ProxyGroupStorage.Get(config.ProxyGroupID); err2 == nil {
			for _, p := range group.Proxies {
				proxies = append(proxies, fmt.Sprintf("%s:%d:%s:%s",
					p.Host, p.Port, p.Username, p.Password))
			}
			fmt.Printf("[Shape3] Proxy group: %s (%d proxies)\n", group.Name, len(proxies))
		}
	}

	// Resolve settings for TTL.
	cookieTTL := 14400
	if gm.botSettings != nil && gm.botSettings.CookieTTLSeconds > 0 {
		cookieTTL = gm.botSettings.CookieTTLSeconds
	}

	windowCount := config.WindowCount
	if windowCount < 1 {
		windowCount = 1
	}
	peakConcurrent := windowCount
	if peakConcurrent > 5 {
		peakConcurrent = 5 // proven safe ceiling from testing
	}

	// Write proxy list to a temp file to avoid Windows command-line length limits.
	// (10k proxies joined inline = ~300k chars, well over the 32767 limit.)
	var proxiesFileArg string
	if len(proxies) > 0 {
		proxyFilePath := filepath.Join(gm.dataDir, "data", fmt.Sprintf("shape3_proxies_%s.txt", config.ID))
		if err2 := os.WriteFile(proxyFilePath, []byte(strings.Join(proxies, "\n")), 0644); err2 != nil {
			return fmt.Errorf("failed to write proxy list file: %w", err2)
		}
		proxiesFileArg = proxyFilePath
	}

	// First-run setup: if Firefox is not installed, run --setup synchronously.
	// This downloads ~100MB to AppData once. Progress goes to stdout so the
	// Harvesters log viewer shows it.
	checkArgs := append(workerCmd.args, "--check")
	checkCmd := exec.Command(workerCmd.exe, checkArgs...)
	if checkCmd.Run() != nil {
		fmt.Printf("[Shape3] Firefox not installed — running first-time setup (downloads ~100MB)...\n")
		setupArgs := append(workerCmd.args, "--setup")
		setupCmd := exec.Command(workerCmd.exe, setupArgs...)
		setupCmd.Stdout = os.Stdout
		setupCmd.Stderr = os.Stderr
		if err2 := setupCmd.Run(); err2 != nil {
			return fmt.Errorf("shape3 first-time Firefox setup failed: %w", err2)
		}
		fmt.Printf("[Shape3] Firefox setup complete.\n")
	}

	// Use the same temp directory as Shape 2 so the existing file watcher picks up the files.
	tempDir := filepath.Join(gm.dataDir, "data", "temp")
	if err2 := os.MkdirAll(tempDir, 0755); err2 != nil {
		return fmt.Errorf("failed to create temp dir: %w", err2)
	}

	workerArgs := append(workerCmd.args,
		"--workers", fmt.Sprintf("%d", windowCount),
		"--peak-concurrent", fmt.Sprintf("%d", peakConcurrent),
		"--temp-dir", tempDir,
		"--cookie-ttl-seconds", fmt.Sprintf("%d", cookieTTL),
		"--captures-per-session", "5",
	)
	if proxiesFileArg != "" {
		workerArgs = append(workerArgs, "--proxy-file", proxiesFileArg)
	}

	cmd := exec.Command(workerCmd.exe, workerArgs...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err2 := cmd.Start(); err2 != nil {
		return fmt.Errorf("failed to start shape3 worker: %w", err2)
	}

	// Attach a Windows Job Object so every descendant (Camoufox Firefox) is killed
	// automatically when we close the handle — including processes that detach from
	// the tree and survive taskkill /T.
	if jobHandle := newHarvesterJob(); jobHandle != 0 {
		assignToJob(jobHandle, cmd.Process.Pid)
		gm.shape3JobHandles[config.ID] = jobHandle
	}

	gm.runningShape3Configs[config.ID] = cmd
	fmt.Printf("[Shape3] Started config %s (%d workers, PID %d)\n",
		config.Name, windowCount, cmd.Process.Pid)

	// Ensure harvest file watcher is running.
	if !gm.fileWatcherRunning {
		gm.startHarvestFileWatcher(tempDir)
		gm.fileWatcherRunning = true
	}

	return nil
}

// StopShape3HarvesterConfig stops a specific Shape 3 harvest config.
func (gm *GUIManager) StopShape3HarvesterConfig(configID string) error {
	gm.runningConfigsMutex.Lock()
	defer gm.runningConfigsMutex.Unlock()

	cmd, exists := gm.runningShape3Configs[configID]
	if !exists {
		return nil
	}

	if cmd.Process != nil {
		killProcessTree(cmd.Process.Pid)
	}
	// Close the Job Object handle — kills any Camoufox Firefox children that survived the tree kill.
	if jobHandle, ok := gm.shape3JobHandles[configID]; ok {
		closeJob(jobHandle)
		delete(gm.shape3JobHandles, configID)
	}
	delete(gm.runningShape3Configs, configID)
	fmt.Printf("[Shape3] Stopped config %s\n", configID)
	sweepCamoufox()

	if len(gm.runningLoginConfigs) == 0 && len(gm.runningShape2Configs) == 0 &&
		len(gm.runningShape3Configs) == 0 && len(gm.runningConfigs) == 0 && gm.fileWatcherRunning {
		if gm.watchdogStopChan != nil {
			select {
			case gm.watchdogStopChan <- true:
				fmt.Println("Harvest file watcher stopped (no harvesters running)")
			default:
			}
		}
		gm.fileWatcherRunning = false
	}

	return nil
}

// ── Login Shape harvester (global, not per-config) ────────────────────────────

type loginWorkerCmd struct {
	exe  string
	args []string
}

// findLoginWorker locates login_harvest_worker.exe or falls back to Python.
func findLoginWorker() (*loginWorkerCmd, error) {
	if path, err := embedded.LoginWorkerPath(); err != nil {
		return nil, fmt.Errorf("login worker extraction failed: %w", err)
	} else if path != "" {
		return &loginWorkerCmd{exe: path}, nil
	}

	devExes := []string{
		filepath.Join("..", "..", "..", "shape3_harvester", "dist", "login_harvest_worker.exe"),
	}
	for _, c := range devExes {
		if _, err2 := os.Stat(c); err2 == nil {
			abs, _ := filepath.Abs(c)
			return &loginWorkerCmd{exe: abs}, nil
		}
	}

	scriptDirs := []string{
		filepath.Join("..", "..", "..", "shape3_harvester"),
		filepath.Join("..", "..", "shape3_harvester"),
	}
	venvPython := filepath.Join("..", "..", "..", "shape3_harvester", ".venv", "Scripts", "python.exe")
	for _, dir := range scriptDirs {
		script := filepath.Join(dir, "login_harvest_worker.py")
		if _, err2 := os.Stat(script); err2 == nil {
			pythonCandidates := []string{
				filepath.Join(dir, ".venv", "Scripts", "python.exe"),
				venvPython,
				"python",
			}
			for _, py := range pythonCandidates {
				absScript, _ := filepath.Abs(script)
				if py == "python" {
					return &loginWorkerCmd{exe: py, args: []string{absScript}}, nil
				}
				if _, err3 := os.Stat(py); err3 == nil {
					absPy, _ := filepath.Abs(py)
					return &loginWorkerCmd{exe: absPy, args: []string{absScript}}, nil
				}
			}
		}
	}

	return nil, fmt.Errorf("login_harvest_worker not found — run build_login_harvest_worker.bat")
}

// StartLoginShapeHarvester starts the global login Shape harvest worker.
// workerCount is clamped to [1, 10]. proxyStrings is host:port:user:pass lines.
func (gm *GUIManager) StartLoginShapeHarvester(workerCount int, proxyStrings []string) error {
	gm.loginShapeMu.Lock()
	defer gm.loginShapeMu.Unlock()

	if gm.loginShapeCmd != nil && gm.loginShapeCmd.Process != nil {
		return fmt.Errorf("login shape harvester already running")
	}

	if workerCount < 1 {
		workerCount = 1
	}
	if workerCount > 10 {
		workerCount = 10
	}

	workerCmd, err := findLoginWorker()
	if err != nil {
		return err
	}

	// Firefox check / first-time setup
	checkArgs := append(workerCmd.args, "--check")
	checkCmd := exec.Command(workerCmd.exe, checkArgs...)
	if checkCmd.Run() != nil {
		fmt.Printf("[LoginShape] Firefox not installed — running first-time setup...\n")
		setupArgs := append(workerCmd.args, "--setup")
		setupCmd := exec.Command(workerCmd.exe, setupArgs...)
		setupCmd.Stdout = os.Stdout
		setupCmd.Stderr = os.Stderr
		if err2 := setupCmd.Run(); err2 != nil {
			return fmt.Errorf("login shape first-time Firefox setup failed: %w", err2)
		}
		fmt.Printf("[LoginShape] Firefox setup complete.\n")
	}

	tempDir := filepath.Join(gm.dataDir, "data", "temp")
	if err2 := os.MkdirAll(tempDir, 0755); err2 != nil {
		return fmt.Errorf("failed to create temp dir: %w", err2)
	}

	var proxyFileArg string
	if len(proxyStrings) > 0 {
		proxyFilePath := filepath.Join(gm.dataDir, "data", "loginshape_proxies.txt")
		if err2 := os.WriteFile(proxyFilePath, []byte(strings.Join(proxyStrings, "\n")), 0644); err2 != nil {
			return fmt.Errorf("failed to write proxy list: %w", err2)
		}
		proxyFileArg = proxyFilePath
	}

	workerArgs := append(workerCmd.args,
		"--workers", fmt.Sprintf("%d", workerCount),
		"--peak-concurrent", fmt.Sprintf("%d", workerCount),
		"--temp-dir", tempDir,
	)
	if proxyFileArg != "" {
		workerArgs = append(workerArgs, "--proxy-file", proxyFileArg)
	}

	cmd := exec.Command(workerCmd.exe, workerArgs...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err2 := cmd.Start(); err2 != nil {
		return fmt.Errorf("failed to start login shape worker: %w", err2)
	}

	if jobHandle := newHarvesterJob(); jobHandle != 0 {
		assignToJob(jobHandle, cmd.Process.Pid)
		gm.loginShapeJobHandle = jobHandle
	}

	pool := login.NewLoginShapePool()
	gm.loginShapePool = pool
	gm.loginShapeCmd = cmd
	if gm.requestLoginManager != nil {
		gm.requestLoginManager.LoginPool = pool
	}

	fmt.Printf("[LoginShape] Started (%d workers, PID %d)\n", workerCount, cmd.Process.Pid)

	if !gm.fileWatcherRunning {
		gm.startHarvestFileWatcher(tempDir)
		gm.fileWatcherRunning = true
	}

	return nil
}

// StopLoginShapeHarvester kills the login shape harvest worker and clears the pool.
func (gm *GUIManager) StopLoginShapeHarvester() {
	gm.loginShapeMu.Lock()
	defer gm.loginShapeMu.Unlock()

	if gm.loginShapeCmd != nil && gm.loginShapeCmd.Process != nil {
		killProcessTree(gm.loginShapeCmd.Process.Pid)
		closeJob(gm.loginShapeJobHandle)
		gm.loginShapeJobHandle = 0
		gm.loginShapeCmd = nil
		fmt.Println("[LoginShape] Stopped")
		sweepCamoufox()
	}

	if gm.requestLoginManager != nil {
		gm.requestLoginManager.LoginPool = nil
	}
	gm.loginShapePool = nil
}

// GetLoginShapeTokenCount returns the number of tokens currently in the pool.
func (gm *GUIManager) GetLoginShapeTokenCount() int {
	gm.loginShapeMu.Lock()
	pool := gm.loginShapePool
	gm.loginShapeMu.Unlock()
	if pool == nil {
		return 0
	}
	return pool.Len()
}

// LoginShapeHarvesterRunning reports whether the harvest process is active.
func (gm *GUIManager) LoginShapeHarvesterRunning() bool {
	gm.loginShapeMu.Lock()
	defer gm.loginShapeMu.Unlock()
	return gm.loginShapeCmd != nil && gm.loginShapeCmd.Process != nil
}

// mapKeys returns the keys of a map[string]bool as a sorted slice.
func mapKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// StartATCSimulation enables the ATC retry simulation for tasks started after this call.
// dcoPhase1: DCO (per-proxy) exhaustions injected before the first shape block
// shapeBlocks: AUTH_DENIED 401 injections (force proxy+cookie rotation each time)
// dcoPhase2: DCO exhaustions injected after the shape block(s)
// After all phases a real Target request is allowed through.
func (gm *GUIManager) StartATCSimulation(dcoPhase1, shapeBlocks, dcoPhase2 int) error {
	gm.simMu.Lock()
	defer gm.simMu.Unlock()
	if gm.simConfig == nil {
		gm.simConfig = &worker.ATCSimConfig{}
	}
	gm.simConfig.DCOPhase1Count = dcoPhase1
	gm.simConfig.ShapeBlockCount = shapeBlocks
	gm.simConfig.DCOPhase2Count = dcoPhase2
	gm.simConfig.ResetInjected()
	gm.simConfig.Enabled = true
	fmt.Printf("[SIM-ATC] Simulation ENABLED — DCO-phase1=%d, shape-blocks=%d, DCO-phase2=%d\n",
		dcoPhase1, shapeBlocks, dcoPhase2)
	return nil
}

// StopATCSimulation disables the sim. Workers with an interceptor attached check
// Enabled on every call, so this takes effect immediately on running tasks too.
func (gm *GUIManager) StopATCSimulation() {
	gm.simMu.Lock()
	defer gm.simMu.Unlock()
	if gm.simConfig != nil {
		gm.simConfig.Enabled = false
		fmt.Printf("[SIM-ATC] Simulation DISABLED — all tasks returning to normal\n")
	}
}

// GetATCSimStatus returns current sim state for the GUI status display.
func (gm *GUIManager) GetATCSimStatus() map[string]interface{} {
	gm.simMu.Lock()
	defer gm.simMu.Unlock()
	if gm.simConfig == nil || !gm.simConfig.Enabled {
		return map[string]interface{}{
			"enabled":        false,
			"total_injected": 0,
			"dco_phase1":     0,
			"shape_blocks":   0,
			"dco_phase2":     0,
		}
	}
	return map[string]interface{}{
		"enabled":        true,
		"total_injected": gm.simConfig.TotalInjected(),
		"dco_phase1":     gm.simConfig.DCOPhase1Count,
		"shape_blocks":   gm.simConfig.ShapeBlockCount,
		"dco_phase2":     gm.simConfig.DCOPhase2Count,
	}
}
