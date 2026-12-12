package server

import (
	"bytes"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/denisbrodbeck/machineid"
	"github.com/gorilla/websocket"
)

// Message types for WebSocket communication
const (
	MsgTypeAuth               = "auth"
	MsgTypeAuthResponse       = "auth_response"
	MsgTypeHeartbeat          = "heartbeat"
	MsgTypeStockAlert         = "stock_alert"
	MsgTypeVersionCheck       = "version_check"
	MsgTypeMetrics            = "metrics"
	MsgTypeSubscribe          = "subscribe"
	MsgTypeUnsubscribe        = "unsubscribe"
	MsgTypeUpdateNotification = "update_notification"
)

// WebSocket timeouts
const (
	pongWait       = 60 * time.Second // Time to wait for pong response (match server timeout)
	pingPeriod     = 25 * time.Second // Send pings at this interval (< Railway's 30s idle timeout)
	wsWriteTimeout = 10 * time.Second

	// Railway re-validation interval
	revalidationInterval = 60 * time.Second
)

// Message represents a WebSocket message
type Message struct {
	Type       string                 `json:"type"`
	Data       map[string]interface{} `json:"data,omitempty"`
	LicenseKey string                 `json:"license_key,omitempty"`
	Timestamp  time.Time              `json:"timestamp"`
}

// StockAlert represents a stock availability alert from server
type StockAlert struct {
	SKU       string    `json:"sku"`
	TCIN      string    `json:"tcin"`
	Title     string    `json:"title"`
	Available bool      `json:"available"`
	Timestamp time.Time `json:"timestamp"`
}

// LicenseStatus represents the license validation response
type LicenseStatus struct {
	Valid      bool      `json:"valid"`
	Status     string    `json:"status"` // "active", "expired", "invalid"
	StatusCode int       `json:"status_code"`
	ExpiresAt  time.Time `json:"expires_at"`
	Message    string    `json:"message"`
	MemberID   string    `json:"member_id"`
}

// APIConfig contains Shape API configuration from server
type APIConfig struct {
	ShapeAPIKey         string `json:"gatsbie_api_key"`          // ClearCaptcha token (JSON key kept for server compat)
	ShapeEnabled        bool   `json:"gatsbie_enabled"`          // Whether Shape API is enabled (JSON key kept for server compat)
	ShapeAPICookieLimit int    `json:"shape_api_cookie_limit"`   // Server-controlled pool limit for API cookies
	TMXSolverURL        string `json:"tmx_solver_url"`           // TMX fraud session solver endpoint
}

// RailwayValidateRequest is the request body for Railway validation
type RailwayValidateRequest struct {
	LicenseKey string `json:"license_key"`
	HardwareID string `json:"hardware_id"`
	IsSavedKey bool   `json:"is_saved_key"`
}

// RailwayValidateResponse is the response from Railway validation
type RailwayValidateResponse struct {
	Valid       bool                   `json:"valid"`
	Status      string                 `json:"status"`
	StatusCode  int                    `json:"status_code"`
	MemberID    string                 `json:"member_id,omitempty"`
	Message     string                 `json:"message"`
	Token       string                 `json:"token,omitempty"`
	TokenExpiry int64                  `json:"token_expires_at,omitempty"`
	Modules     map[string]bool        `json:"modules,omitempty"`
	APIConfig   map[string]interface{} `json:"api_config,omitempty"`
}

// UpdateInfo represents available update information
type UpdateInfo struct {
	Available          bool   `json:"available"`
	Version            string `json:"version"`
	Required           bool   `json:"required"`
	DownloadURL        string `json:"download_url"`
	DownloadURLWindows string `json:"download_url_windows"`
	DownloadURLMacOS   string `json:"download_url_macos"`
	SHA512Windows      string `json:"sha512_windows"`
	SHA512MacOS        string `json:"sha512_macos"`
	Changelog          string `json:"changelog"`
}

// BotMetrics represents metrics sent to server
type BotMetrics struct {
	TaskRuns        int       `json:"task_runs"`
	CheckoutSuccess int       `json:"checkout_success"`
	CheckoutFailed  int       `json:"checkout_failed"`
	Errors          int       `json:"errors"`
	Timestamp       time.Time `json:"timestamp"`
}

// ServerClient manages WebSocket connections to both Railway and Windows servers
type ServerClient struct {
	// Windows server (stock alerts only - no auth needed)
	windowsURL  string          // WebSocket URL for Windows server (e.g., wss://eclipse.monkeyluvr.com/ws)
	windowsConn *websocket.Conn // WebSocket connection to Windows server
	windowsConnected bool

	// Railway server (updates, auth, announcements)
	railwayURL      string          // Railway base URL (e.g., https://your-app.up.railway.app)
	railwayConn     *websocket.Conn // WebSocket connection to Railway
	railwayConnected bool

	licenseKey            string
	alertChannel          chan StockAlert
	updateChannel         chan UpdateInfo
	authResponseChan      chan *LicenseStatus
	authenticated         bool
	reconnecting          bool
	intentionalDisconnect bool
	mutex                 sync.RWMutex
	stopWindowsPinger     chan bool
	stopRailwayPinger     chan bool
	stopReconnect         chan bool
	stopRevalidation      chan bool
	onDisconnect          func()
	currentVersion        string

	// Token from Railway validation
	currentToken       string
	tokenExpiry        int64
	tokenMutex         sync.RWMutex

	// Module permissions from Railway
	modules      map[string]bool
	modulesMutex sync.RWMutex

	// API configuration from server (in-memory only)
	apiConfig      *APIConfig
	apiConfigMutex sync.RWMutex

	// Write mutexes for thread-safe websocket writes
	windowsWriteMu sync.Mutex
	railwayWriteMu sync.Mutex

	// Pinger state
	pingerRunning bool

	// Module change notification callback
	onModuleChange    func(moduleName string, enabled bool)
	moduleChangeMutex sync.RWMutex

	// License-revalidation warning callbacks — invoked from StartPeriodicRevalidation
	// when a single invalid response comes back but we haven't crossed the disconnect
	// threshold yet. app.go wires these to Wails events so the UI can show a warning
	// badge without actually disconnecting / stopping tasks.
	onLicenseWarning      func(count, max int, message string)
	onLicenseWarningClear func()
	// onLicenseRestored fires when the backgroundLicenseProbe successfully
	// reconnects after a 3-strike hard-disconnect. Tasks remain stopped — the
	// callback is for UI notification only.
	onLicenseRestored    func(message string)
	warningCallbackMutex sync.RWMutex

	// stopProbe signals the backgroundLicenseProbe goroutine to exit.
	// Populated on spawn, closed on user logout / app shutdown.
	stopProbe chan bool
}

// NewServerClient creates a new server client
// windowsURL: WebSocket URL for Windows server (e.g., wss://eclipse.monkeyluvr.com/ws)
// licenseKey: User's license key
// currentVersion: Current bot version for update checks
func NewServerClient(windowsURL, licenseKey, currentVersion string) *ServerClient {
	return &ServerClient{
		windowsURL:        windowsURL,
		licenseKey:        licenseKey,
		currentVersion:    currentVersion,
		alertChannel:      make(chan StockAlert, 100),
		updateChannel:     make(chan UpdateInfo, 10),
		authResponseChan:  make(chan *LicenseStatus, 1),
		stopWindowsPinger: make(chan bool, 1),
		stopRailwayPinger: make(chan bool, 1),
		stopReconnect:     make(chan bool, 1),
		stopRevalidation:  make(chan bool, 1),
		modules:           make(map[string]bool),
	}
}

// SetRailwayURL sets the Railway API URL for validation
// Call this before Connect() to enable Railway validation mode
func (c *ServerClient) SetRailwayURL(railwayURL string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.railwayURL = railwayURL
}

// GetHardwareID generates a unique hardware ID for license binding
// Combines machine ID with platform info to create a consistent identifier
func GetHardwareID() (string, error) {
	machineID, err := machineid.ID()
	if err != nil {
		return "", fmt.Errorf("failed to get machine ID: %w", err)
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	hash := md5.Sum([]byte(machineID + platform))
	return fmt.Sprintf("%x", hash), nil
}

// ValidateWithRailway validates license with Railway API and returns token
// This should be called before ConnectWithToken
func (c *ServerClient) ValidateWithRailway(isSavedKey bool) (*RailwayValidateResponse, error) {
	c.mutex.RLock()
	railwayURL := c.railwayURL
	licenseKey := c.licenseKey
	c.mutex.RUnlock()

	if railwayURL == "" {
		return nil, fmt.Errorf("Railway URL not set")
	}

	// Generate hardware ID
	hardwareID, err := GetHardwareID()
	if err != nil {
		return nil, fmt.Errorf("failed to get hardware ID: %w", err)
	}

	// Build request
	reqBody := RailwayValidateRequest{
		LicenseKey: licenseKey,
		HardwareID: hardwareID,
		IsSavedKey: isSavedKey,
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	// Make HTTP request to Railway
	validateURL := strings.TrimSuffix(railwayURL, "/") + "/api/validate"

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Post(validateURL, "application/json", bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, fmt.Errorf("Railway request failed: %w", err)
	}
	defer resp.Body.Close()

	// Route server-side errors (5xx) through the error path so the revalidation
	// loop treats them as transient instead of parsing whatever body the backend
	// happened to send as an authoritative license state.
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("Railway server error: HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	var validateResp RailwayValidateResponse
	if err := json.Unmarshal(body, &validateResp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	// Store token and config if validation successful
	if validateResp.Valid {
		c.tokenMutex.Lock()
		c.currentToken = validateResp.Token
		c.tokenExpiry = validateResp.TokenExpiry
		c.tokenMutex.Unlock()

		c.modulesMutex.Lock()
		c.modules = validateResp.Modules
		c.modulesMutex.Unlock()

		// Parse and store API config
		if validateResp.APIConfig != nil {
			apiConfig := &APIConfig{}
			if key, ok := validateResp.APIConfig["gatsbie_api_key"].(string); ok {
				apiConfig.ShapeAPIKey = key
			}
			if enabled, ok := validateResp.APIConfig["gatsbie_enabled"].(bool); ok {
				apiConfig.ShapeEnabled = enabled
			}
			if limit, ok := validateResp.APIConfig["shape_api_cookie_limit"].(float64); ok {
				apiConfig.ShapeAPICookieLimit = int(limit)
			}
			if tmxURL, ok := validateResp.APIConfig["tmx_solver_url"].(string); ok {
				apiConfig.TMXSolverURL = tmxURL
			}

			c.apiConfigMutex.Lock()
			c.apiConfig = apiConfig
			c.apiConfigMutex.Unlock()
		}
	}

	return &validateResp, nil
}

// ConnectWithToken establishes WebSocket connections to both Railway and Windows servers
// Call ValidateWithRailway first to get a token, then call this method
func (c *ServerClient) ConnectWithToken() error {
	c.mutex.Lock()
	if c.windowsConnected && c.railwayConnected {
		c.mutex.Unlock()
		return fmt.Errorf("already connected")
	}
	c.intentionalDisconnect = false
	c.mutex.Unlock()

	c.tokenMutex.RLock()
	token := c.currentToken
	c.tokenMutex.RUnlock()

	if token == "" {
		return fmt.Errorf("no token available - call ValidateWithRailway first")
	}

	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}

	// 1. Connect to Railway WebSocket (for updates and announcements)
	c.mutex.RLock()
	railwayURL := c.railwayURL
	c.mutex.RUnlock()

	if railwayURL != "" {
		railwayWsURL := strings.Replace(strings.Replace(railwayURL, "https://", "wss://", 1), "http://", "ws://", 1)
		railwayWsURL = strings.TrimSuffix(railwayWsURL, "/") + "/ws?token=" + url.QueryEscape(token)

		railwayConn, _, err := dialer.Dial(railwayWsURL, nil)
		if err != nil {
			fmt.Printf("[ServerClient] Failed to connect to Railway WebSocket: %v\n", err)
			// Continue anyway - Railway WS is optional, stock alerts are more important
		} else {
			c.mutex.Lock()
			c.railwayConn = railwayConn
			c.railwayConnected = true
			c.mutex.Unlock()

			// Set up ping/pong handlers for Railway
			railwayConn.SetReadDeadline(time.Now().Add(pongWait))
			railwayConn.SetPongHandler(func(string) error {
				railwayConn.SetReadDeadline(time.Now().Add(pongWait))
				return nil
			})

			fmt.Printf("[ServerClient] Connected to Railway WebSocket: %s\n", railwayWsURL)

			// Start Railway message listener (for updates)
			go c.listenForRailwayMessages()
		}
	}

	// 2. Connect to Windows server WebSocket (for stock alerts - NO AUTH NEEDED)
	c.mutex.RLock()
	windowsURL := c.windowsURL
	c.mutex.RUnlock()

	if windowsURL != "" {
		windowsConn, _, err := dialer.Dial(windowsURL, nil)
		if err != nil {
			return fmt.Errorf("failed to connect to Windows server: %w", err)
		}

		c.mutex.Lock()
		c.windowsConn = windowsConn
		c.windowsConnected = true
		c.authenticated = true // Validated with Railway already
		c.mutex.Unlock()

		// Set up ping/pong handlers for Windows
		windowsConn.SetReadDeadline(time.Now().Add(pongWait))
		windowsConn.SetPongHandler(func(string) error {
			windowsConn.SetReadDeadline(time.Now().Add(pongWait))
			return nil
		})

		fmt.Printf("[ServerClient] Connected to Windows server: %s\n", windowsURL)

		// Start Windows message listener (for stock alerts)
		go c.listenForWindowsMessages()
	}

	// Start ping keepalive for both connections
	c.StartPinger()

	return nil
}

// listenForRailwayMessages listens for messages from Railway WebSocket (updates, announcements)
func (c *ServerClient) listenForRailwayMessages() {
	for {
		c.mutex.RLock()
		if !c.railwayConnected {
			c.mutex.RUnlock()
			return
		}
		conn := c.railwayConn
		c.mutex.RUnlock()

		var msg Message
		if err := conn.ReadJSON(&msg); err != nil {
			fmt.Printf("[ServerClient] Railway read error: %v\n", err)
			c.handleRailwayDisconnect()
			return
		}

		// Handle Railway messages (updates, license status, announcements)
		c.handleRailwayMessage(msg)
	}
}

// handleRailwayMessage processes messages from Railway WebSocket
func (c *ServerClient) handleRailwayMessage(msg Message) {
	switch msg.Type {
	case MsgTypeUpdateNotification:
		// Railway's broadcast handler wraps the payload in a nested "data" object
		// (see eclipse-railway/handlers/broadcast.go). The feature_update and
		// config_update handlers already unwrap it; this one was missed, which
		// silently dropped every live update push to connected clients.
		data, ok := msg.Data["data"].(map[string]interface{})
		if !ok {
			// Fallback: older format where fields are at the top level.
			data = msg.Data
		}

		version, ok := data["version"].(string)
		if !ok {
			return
		}

		required, _ := data["required"].(bool)
		changelog, _ := data["changelog"].(string)
		downloadURL, _ := data["download_url_windows"].(string)
		if downloadURL == "" {
			downloadURL, _ = data["download_url"].(string)
		}

		downloadURLMacOS, _ := data["download_url_macos"].(string)
		sha512Windows, _ := data["sha512_windows"].(string)
		sha512MacOS, _ := data["sha512_macos"].(string)

		fmt.Printf("[ServerClient] Update available from Railway: v%s\n", version)

		updateInfo := UpdateInfo{
			Available:          true,
			Version:            version,
			Required:           required,
			DownloadURL:        downloadURL,
			DownloadURLWindows: downloadURL,
			DownloadURLMacOS:   downloadURLMacOS,
			SHA512Windows:      sha512Windows,
			SHA512MacOS:        sha512MacOS,
			Changelog:          changelog,
		}

		select {
		case c.updateChannel <- updateInfo:
		default:
		}

	case "connected":
		fmt.Printf("[ServerClient] Railway WebSocket connected message received\n")

	case "license_status":
		// License status change from Railway
		valid, _ := msg.Data["valid"].(bool)
		message, _ := msg.Data["message"].(string)
		fmt.Printf("[ServerClient] License status from Railway: valid=%v, message=%s\n", valid, message)

	case "announcement":
		// Server announcement
		message, _ := msg.Data["message"].(string)
		fmt.Printf("[ServerClient] Announcement from Railway: %s\n", message)

	case "feature_update":
		// Feature flag changed by admin
		data, ok := msg.Data["data"].(map[string]interface{})
		if !ok {
			// Try direct access (older format)
			data = msg.Data
		}
		feature, _ := data["feature"].(string)
		enabled, _ := data["enabled"].(bool)

		if feature != "" {
			c.modulesMutex.Lock()
			oldEnabled := c.modules[feature]
			c.modules[feature] = enabled
			c.modulesMutex.Unlock()

			fmt.Printf("[ServerClient] Feature '%s' changed to: %v\n", feature, enabled)

			// Notify manager on ANY transition (enable OR disable) so the UI
			// can react immediately. The manager decides what to do based on
			// module name and new state.
			if oldEnabled != enabled {
				c.moduleChangeMutex.RLock()
				callback := c.onModuleChange
				c.moduleChangeMutex.RUnlock()

				if callback != nil {
					go callback(feature, enabled)
				}
			}
		}

	case "config_update":
		// Server pushed a config value change (e.g., cookie limit)
		data, ok := msg.Data["data"].(map[string]interface{})
		if !ok {
			data = msg.Data
		}
		c.apiConfigMutex.Lock()
		if c.apiConfig == nil {
			c.apiConfig = &APIConfig{}
		}
		if limit, ok := data["shape_api_cookie_limit"].(float64); ok {
			c.apiConfig.ShapeAPICookieLimit = int(limit)
			fmt.Printf("[ServerClient] Cookie limit updated to: %d\n", int(limit))
		}
		if tmxURL, ok := data["tmx_solver_url"].(string); ok {
			c.apiConfig.TMXSolverURL = tmxURL
			fmt.Printf("[ServerClient] TMX solver URL updated\n")
		}
		c.apiConfigMutex.Unlock()

	default:
		fmt.Printf("[ServerClient] Unknown Railway message type: %s\n", msg.Type)
	}
}

// handleRailwayDisconnect handles Railway WebSocket disconnection
func (c *ServerClient) handleRailwayDisconnect() {
	c.mutex.Lock()
	if !c.railwayConnected {
		c.mutex.Unlock()
		return
	}
	c.railwayConnected = false
	if c.railwayConn != nil {
		c.railwayConn.Close()
		c.railwayConn = nil
	}
	c.mutex.Unlock()

	fmt.Printf("[ServerClient] Railway WebSocket disconnected\n")

	// Railway disconnect is not critical - stock alerts still work via Windows server
	// Try to reconnect in background
	if !c.intentionalDisconnect {
		go c.attemptRailwayReconnect()
	}
}

// attemptRailwayReconnect attempts to reconnect to Railway WebSocket
func (c *ServerClient) attemptRailwayReconnect() {
	backoff := 5 * time.Second
	maxBackoff := 60 * time.Second

	for attempt := 1; ; attempt++ {
		c.mutex.RLock()
		if c.intentionalDisconnect || c.railwayConnected {
			c.mutex.RUnlock()
			return
		}
		railwayURL := c.railwayURL
		c.mutex.RUnlock()

		c.tokenMutex.RLock()
		token := c.currentToken
		c.tokenMutex.RUnlock()

		if railwayURL == "" || token == "" {
			return
		}

		fmt.Printf("[ServerClient] Railway reconnection attempt %d\n", attempt)

		railwayWsURL := strings.Replace(strings.Replace(railwayURL, "https://", "wss://", 1), "http://", "ws://", 1)
		railwayWsURL = strings.TrimSuffix(railwayWsURL, "/") + "/ws?token=" + url.QueryEscape(token)

		dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
		conn, _, err := dialer.Dial(railwayWsURL, nil)
		if err != nil {
			fmt.Printf("[ServerClient] Railway reconnect failed: %v\n", err)
			time.Sleep(backoff)
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		c.mutex.Lock()
		c.railwayConn = conn
		c.railwayConnected = true
		c.mutex.Unlock()

		conn.SetReadDeadline(time.Now().Add(pongWait))
		conn.SetPongHandler(func(string) error {
			conn.SetReadDeadline(time.Now().Add(pongWait))
			return nil
		})

		fmt.Printf("[ServerClient] Railway WebSocket reconnected\n")
		go c.listenForRailwayMessages()
		return
	}
}

// listenForWindowsMessages listens for messages from Windows server (stock alerts)
func (c *ServerClient) listenForWindowsMessages() {
	for {
		c.mutex.RLock()
		if !c.windowsConnected {
			c.mutex.RUnlock()
			return
		}
		conn := c.windowsConn
		c.mutex.RUnlock()

		var msg Message
		if err := conn.ReadJSON(&msg); err != nil {
			fmt.Printf("[ServerClient] Windows read error: %v\n", err)
			c.handleWindowsDisconnect()
			return
		}

		// Handle Windows server messages (stock alerts)
		c.handleWindowsMessage(msg)
	}
}

// handleWindowsMessage processes messages from Windows server
func (c *ServerClient) handleWindowsMessage(msg Message) {
	switch msg.Type {
	case MsgTypeStockAlert:
		var alert StockAlert
		data, _ := json.Marshal(msg.Data)
		if err := json.Unmarshal(data, &alert); err != nil {
			fmt.Printf("[ServerClient] Failed to parse stock alert: %v\n", err)
			return
		}

		select {
		case c.alertChannel <- alert:
			fmt.Printf("[ServerClient] Received stock alert: %s\n", alert.SKU)
		default:
			fmt.Printf("[ServerClient] Alert channel full, dropping alert for %s\n", alert.SKU)
		}

	case "connected":
		fmt.Printf("[ServerClient] Windows server connected message received\n")

	default:
		fmt.Printf("[ServerClient] Windows server message: %s\n", msg.Type)
	}
}

// handleWindowsDisconnect handles Windows server WebSocket disconnection
func (c *ServerClient) handleWindowsDisconnect() {
	c.mutex.Lock()
	if !c.windowsConnected {
		c.mutex.Unlock()
		return
	}
	shouldReconnect := !c.intentionalDisconnect
	c.windowsConnected = false
	c.authenticated = false
	c.pingerRunning = false // Reset so StartPinger() works on reconnect
	if c.windowsConn != nil {
		c.windowsConn.Close()
		c.windowsConn = nil
	}
	c.mutex.Unlock()

	select {
	case c.stopWindowsPinger <- true:
	default:
	}

	fmt.Printf("[ServerClient] Windows server disconnected\n")

	if c.onDisconnect != nil {
		c.onDisconnect()
	}

	if shouldReconnect {
		go c.attemptWindowsReconnect()
	}
}

// Connect establishes WebSocket connection to Windows server only (legacy mode, no Railway)
func (c *ServerClient) Connect() error {
	c.mutex.Lock()
	if c.windowsConnected {
		c.mutex.Unlock()
		return fmt.Errorf("already connected")
	}
	c.intentionalDisconnect = false
	windowsURL := c.windowsURL
	c.mutex.Unlock()

	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}

	conn, _, err := dialer.Dial(windowsURL, nil)
	if err != nil {
		return fmt.Errorf("failed to connect to server: %w", err)
	}

	c.mutex.Lock()
	c.windowsConn = conn
	c.windowsConnected = true
	c.mutex.Unlock()

	conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})

	fmt.Printf("[ServerClient] Connected to %s\n", windowsURL)

	go c.listenForWindowsMessages()

	return nil
}

// attemptWindowsReconnect attempts to reconnect to Windows server
func (c *ServerClient) attemptWindowsReconnect() {
	c.mutex.Lock()
	if c.reconnecting {
		c.mutex.Unlock()
		return
	}
	c.reconnecting = true
	c.mutex.Unlock()

	defer func() {
		c.mutex.Lock()
		c.reconnecting = false
		c.mutex.Unlock()
	}()

	backoff := 5 * time.Second
	maxBackoff := 60 * time.Second

	for attempt := 1; ; attempt++ {
		select {
		case <-c.stopReconnect:
			fmt.Printf("[ServerClient] Windows reconnection stopped\n")
			return
		default:
		}

		c.mutex.RLock()
		if c.intentionalDisconnect || c.windowsConnected {
			c.mutex.RUnlock()
			return
		}
		windowsURL := c.windowsURL
		railwayURL := c.railwayURL
		c.mutex.RUnlock()

		fmt.Printf("[ServerClient] Windows reconnection attempt %d (backoff: %s)\n", attempt, backoff)

		// If Railway mode, revalidate first to ensure license is still valid
		if railwayURL != "" {
			resp, err := c.ValidateWithRailway(true)
			if err != nil {
				fmt.Printf("[ServerClient] Railway revalidation failed: %v\n", err)
				time.Sleep(backoff)
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
				continue
			}
			if !resp.Valid {
				fmt.Printf("[ServerClient] License no longer valid: %s\n", resp.Message)
				return
			}
		}

		// Connect to Windows server (no auth needed)
		dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
		conn, _, err := dialer.Dial(windowsURL, nil)
		if err != nil {
			fmt.Printf("[ServerClient] Windows reconnect failed: %v\n", err)
			select {
			case <-c.stopReconnect:
				return
			case <-time.After(backoff):
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		c.mutex.Lock()
		c.windowsConn = conn
		c.windowsConnected = true
		c.authenticated = true
		c.mutex.Unlock()

		conn.SetReadDeadline(time.Now().Add(pongWait))
		conn.SetPongHandler(func(string) error {
			conn.SetReadDeadline(time.Now().Add(pongWait))
			return nil
		})

		fmt.Printf("[ServerClient] Windows server reconnected\n")

		go c.listenForWindowsMessages()
		c.StartPinger()

		if railwayURL != "" {
			// Stop old revalidation goroutine before starting a new one
			select {
			case c.stopRevalidation <- true:
			default:
			}
			c.StartPeriodicRevalidation()
		}

		return
	}
}

// Authenticate sends authentication request with license key and hardware ID (legacy mode)
// NOTE: This is legacy - prefer using ValidateWithRailway + ConnectWithToken for new code
func (c *ServerClient) Authenticate(isSavedKey bool) (*LicenseStatus, error) {
	c.mutex.RLock()
	if !c.windowsConnected {
		c.mutex.RUnlock()
		return nil, fmt.Errorf("not connected to server")
	}
	c.mutex.RUnlock()

	// Drain any stale auth responses from previous connections
drainLoop:
	for {
		select {
		case <-c.authResponseChan:
			fmt.Printf("[ServerClient] Drained stale auth response\n")
		default:
			break drainLoop
		}
	}

	// Generate hardware ID for license binding
	hardwareID, err := GetHardwareID()
	if err != nil {
		return nil, fmt.Errorf("failed to get hardware ID: %w", err)
	}

	msg := Message{
		Type:       MsgTypeAuth,
		LicenseKey: c.licenseKey,
		Data: map[string]interface{}{
			"hardware_id":  hardwareID,
			"is_saved_key": isSavedKey,
		},
		Timestamp: time.Now(),
	}

	if err := c.sendWindowsMessage(msg); err != nil {
		return nil, fmt.Errorf("failed to send auth message: %w", err)
	}

	// Wait for response from handleMessage (with timeout)
	select {
	case status := <-c.authResponseChan:
		if !status.Valid {
			// Return status even on failure so caller can check StatusCode
			return status, fmt.Errorf("authentication failed: %s", status.Message)
		}

		c.mutex.Lock()
		c.authenticated = true
		c.mutex.Unlock()

		fmt.Printf("[ServerClient] Authenticated successfully (expires: %s)\n", status.ExpiresAt.Format("2006-01-02"))
		return status, nil

	case <-time.After(10 * time.Second):
		return nil, fmt.Errorf("authentication timeout")
	}
}

// StartPeriodicRevalidation starts background revalidation with Railway.
// Call this after successful Railway validation and WebSocket connection.
//
// Resilience: a single invalid response from Railway no longer immediately
// disconnects. We require maxInvalidBeforeDisconnect consecutive invalid
// responses before treating the license as actually revoked. Known transient
// backend-error phrases ("internal server error", "timeout", etc.) are treated
// as equivalent to network errors — logged, warned about via the license
// warning callback, but don't count toward the disconnect threshold. During
// the retry window all tasks, harvesters, cookie pool, and WebSocket
// connections stay alive — only the counter advances.
func (c *ServerClient) StartPeriodicRevalidation() {
	c.stopRevalidation = make(chan bool, 1)
	ticker := time.NewTicker(revalidationInterval)

	fmt.Printf("[ServerClient] Periodic revalidation started (interval: %s)\n", revalidationInterval)

	go func() {
		defer ticker.Stop()

		const maxInvalidBeforeDisconnect = 3
		invalidCount := 0

		// emitWarning fires the license:warning callback under lock.
		emitWarning := func(count int, message string) {
			c.warningCallbackMutex.RLock()
			cb := c.onLicenseWarning
			c.warningCallbackMutex.RUnlock()
			if cb != nil {
				cb(count, maxInvalidBeforeDisconnect, message)
			}
		}
		// emitClear fires the license:warning:clear callback under lock.
		emitClear := func() {
			c.warningCallbackMutex.RLock()
			cb := c.onLicenseWarningClear
			c.warningCallbackMutex.RUnlock()
			if cb != nil {
				cb()
			}
		}

		// isTransientBackendError returns true for Railway response messages
		// that clearly indicate a server-side glitch rather than a real
		// license-invalidation reason. These are logged + warned but do NOT
		// count toward the disconnect threshold.
		isTransientBackendError := func(msg string) bool {
			m := strings.ToLower(msg)
			return strings.Contains(m, "internal server error") ||
				strings.Contains(m, "timeout") ||
				strings.Contains(m, "temporarily unavailable") ||
				strings.Contains(m, "service unavailable") ||
				strings.Contains(m, "bad gateway") ||
				strings.Contains(m, "gateway timeout")
		}

		for {
			select {
			case <-ticker.C:
				c.mutex.RLock()
				railwayURL := c.railwayURL
				c.mutex.RUnlock()

				if railwayURL == "" {
					continue // No Railway URL, skip revalidation
				}

				// Revalidate with Railway (silently in background)
				resp, err := c.ValidateWithRailway(true)
				if err != nil {
					// Network / HTTP 5xx / parse errors → treat as transient,
					// show warning badge without advancing the disconnect counter.
					fmt.Printf("[ServerClient] ⚠️ Revalidation error: %v\n", err)
					emitWarning(invalidCount, fmt.Sprintf("Revalidation error: %v", err))
					continue
				}

				if !resp.Valid {
					// Known backend-error message → treat as transient.
					if isTransientBackendError(resp.Message) {
						fmt.Printf("[ServerClient] ⚠️ Railway transient error in validate response: %s — not counting against invalid streak\n", resp.Message)
						emitWarning(invalidCount, fmt.Sprintf("Railway backend: %s", resp.Message))
						continue
					}

					invalidCount++
					fmt.Printf("[ServerClient] ⚠️ Revalidation returned invalid (%d/%d): %s\n",
						invalidCount, maxInvalidBeforeDisconnect, resp.Message)
					emitWarning(invalidCount, resp.Message)

					if invalidCount >= maxInvalidBeforeDisconnect {
						fmt.Printf("[ServerClient] ❌ License invalidated after %d consecutive failures: %s\n",
							invalidCount, resp.Message)
						// Disconnect only after crossing the threshold.
						// userInitiated=false triggers backgroundLicenseProbe for auto-recovery.
						go c.Disconnect(false)
						return
					}
					continue
				}

				// Success — reset counter, clear any warning we may have emitted.
				if invalidCount > 0 {
					fmt.Printf("[ServerClient] ✅ Revalidation recovered after %d invalid response(s)\n", invalidCount)
					invalidCount = 0
					emitClear()
				}

			case <-c.stopRevalidation:
				fmt.Printf("[ServerClient] Periodic revalidation stopped\n")
				return
			}
		}
	}()
}

// backgroundLicenseProbe runs after a non-user-initiated disconnect (e.g. the
// 3-strike revalidation threshold). Every probeInterval minutes it calls
// ValidateWithRailway; on success it re-establishes the full session
// (WebSockets, pingers, revalidation loop) and exits. Tasks and harvesters
// are NOT auto-restarted — the onLicenseRestored callback fires so the UI
// can notify the user, and they resume manually.
//
// Exits when: (a) probe succeeds and session is re-initialized, (b) stopProbe
// channel receives a signal (user logout / app shutdown), or (c) licenseKey
// / railwayURL becomes empty (indicates user explicitly cleared state).
func (c *ServerClient) backgroundLicenseProbe() {
	const probeInterval = 5 * time.Minute

	c.mutex.Lock()
	// Guard against duplicate probes — if one is already running, don't start another.
	if c.stopProbe != nil {
		c.mutex.Unlock()
		return
	}
	c.stopProbe = make(chan bool, 1)
	stopCh := c.stopProbe
	c.mutex.Unlock()

	fmt.Printf("[ServerClient] 🔄 Background license probe started (interval: %s)\n", probeInterval)

	// Clear stopProbe on exit so a future disconnect can spawn a fresh probe.
	defer func() {
		c.mutex.Lock()
		c.stopProbe = nil
		c.mutex.Unlock()
	}()

	ticker := time.NewTicker(probeInterval)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			fmt.Printf("[ServerClient] 🔄 Background license probe stopped (user action)\n")
			return

		case <-ticker.C:
			c.mutex.RLock()
			licenseKey := c.licenseKey
			railwayURL := c.railwayURL
			c.mutex.RUnlock()

			if licenseKey == "" || railwayURL == "" {
				fmt.Printf("[ServerClient] 🔄 Background license probe: license/URL cleared, exiting\n")
				return
			}

			fmt.Printf("[ServerClient] 🔄 Background license probe: checking Railway...\n")
			resp, err := c.ValidateWithRailway(true)
			if err != nil {
				fmt.Printf("[ServerClient] 🔄 Background probe error (will retry in %s): %v\n", probeInterval, err)
				continue
			}
			if !resp.Valid {
				fmt.Printf("[ServerClient] 🔄 Background probe: still invalid (will retry in %s): %s\n", probeInterval, resp.Message)
				continue
			}

			// License is valid again — re-establish the session.
			fmt.Printf("[ServerClient] ✅ Background probe: license valid, reconnecting...\n")

			// Clear the intentional-disconnect flag so ConnectWithToken
			// doesn't early-out. ValidateWithRailway above has already
			// refreshed the token + apiConfig.
			c.mutex.Lock()
			c.intentionalDisconnect = false
			c.mutex.Unlock()

			if err := c.ConnectWithToken(); err != nil {
				fmt.Printf("[ServerClient] 🔄 Background probe: reconnect failed (will retry in %s): %v\n", probeInterval, err)
				// Reset the flag so the next probe tick can try again.
				c.mutex.Lock()
				c.intentionalDisconnect = true
				c.mutex.Unlock()
				continue
			}

			// Restart pingers and the normal revalidation loop.
			c.StartPinger()
			c.StartPeriodicRevalidation()

			fmt.Printf("[ServerClient] ✅ Session restored via background probe — tasks and harvesters remain stopped, user can resume manually\n")

			// Notify the UI via callback.
			c.warningCallbackMutex.RLock()
			cb := c.onLicenseRestored
			c.warningCallbackMutex.RUnlock()
			if cb != nil {
				cb("Session restored automatically. Tasks and harvesters remain stopped — resume them when ready.")
			}

			return // probe succeeded, exit goroutine
		}
	}
}

// StartPinger starts sending WebSocket ping frames to keep connections alive
func (c *ServerClient) StartPinger() {
	// Guard against duplicate calls
	c.mutex.Lock()
	if c.pingerRunning {
		c.mutex.Unlock()
		return // Already running
	}
	c.pingerRunning = true
	c.mutex.Unlock()

	// Start Windows server pinger
	c.stopWindowsPinger = make(chan bool, 1)
	windowsTicker := time.NewTicker(pingPeriod)

	fmt.Printf("[ServerClient] Ping keepalive started (interval: %s)\n", pingPeriod)

	go func() {
		defer windowsTicker.Stop()
		for {
			select {
			case <-windowsTicker.C:
				c.mutex.RLock()
				if !c.windowsConnected {
					c.mutex.RUnlock()
					return
				}
				conn := c.windowsConn
				c.mutex.RUnlock()

				c.windowsWriteMu.Lock()
				conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
				err := conn.WriteMessage(websocket.PingMessage, nil)
				c.windowsWriteMu.Unlock()
				if err != nil {
					fmt.Printf("[ServerClient] Windows ping failed: %v\n", err)
					go c.handleWindowsDisconnect()
					return
				}
			case <-c.stopWindowsPinger:
				fmt.Printf("[ServerClient] Windows ping keepalive stopped\n")
				return
			}
		}
	}()

	// Start Railway pinger unconditionally - it checks connection status on each tick
	// This ensures pings start even if Railway connects after initial setup
	c.stopRailwayPinger = make(chan bool, 1)
	railwayTicker := time.NewTicker(pingPeriod)

	go func() {
		defer railwayTicker.Stop()
		for {
			select {
			case <-railwayTicker.C:
				c.mutex.RLock()
				if !c.railwayConnected {
					c.mutex.RUnlock()
					continue // Skip this tick, Railway not connected yet
				}
				conn := c.railwayConn
				c.mutex.RUnlock()

				if conn != nil {
					c.railwayWriteMu.Lock()
					conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
					err := conn.WriteMessage(websocket.PingMessage, nil)
					c.railwayWriteMu.Unlock()
					if err != nil {
						fmt.Printf("[ServerClient] Railway ping failed: %v\n", err)
						go c.handleRailwayDisconnect()
						return
					}
				}
			case <-c.stopRailwayPinger:
				fmt.Printf("[ServerClient] Railway ping keepalive stopped\n")
				return
			}
		}
	}()
}

// StopHeartbeat stops all heartbeat/pinger goroutines
func (c *ServerClient) StopHeartbeat() {
	select {
	case c.stopWindowsPinger <- true:
	default:
	}
	select {
	case c.stopRailwayPinger <- true:
	default:
	}
}

// sendHeartbeat sends a heartbeat message to Windows server (legacy compatibility)
func (c *ServerClient) sendHeartbeat() error {
	c.mutex.RLock()
	if !c.windowsConnected || !c.authenticated {
		c.mutex.RUnlock()
		return fmt.Errorf("not connected or not authenticated")
	}
	conn := c.windowsConn
	c.mutex.RUnlock()

	msg := Message{
		Type:       MsgTypeHeartbeat,
		LicenseKey: c.licenseKey,
		Timestamp:  time.Now(),
	}

	c.windowsWriteMu.Lock()
	conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	err := conn.WriteJSON(msg)
	c.windowsWriteMu.Unlock()

	if err != nil {
		fmt.Printf("[ServerClient] Heartbeat send failed: %v\n", err)
		go c.handleWindowsDisconnect()
		return err
	}

	return nil
}

// SubscribeToAlerts subscribes to stock alerts from Windows server
func (c *ServerClient) SubscribeToAlerts(skus []string) error {
	c.mutex.RLock()
	if !c.windowsConnected || !c.authenticated {
		c.mutex.RUnlock()
		return fmt.Errorf("not connected or not authenticated")
	}
	c.mutex.RUnlock()

	msg := Message{
		Type:       MsgTypeSubscribe,
		LicenseKey: c.licenseKey,
		Data: map[string]interface{}{
			"skus": skus,
		},
		Timestamp: time.Now(),
	}

	if err := c.sendWindowsMessage(msg); err != nil {
		return fmt.Errorf("failed to subscribe to alerts: %w", err)
	}

	fmt.Printf("[ServerClient] Subscribed to %d SKUs\n", len(skus))
	return nil
}

// UnsubscribeFromAlerts unsubscribes from stock alerts
func (c *ServerClient) UnsubscribeFromAlerts() error {
	c.mutex.RLock()
	if !c.windowsConnected {
		c.mutex.RUnlock()
		return fmt.Errorf("not connected to server")
	}
	c.mutex.RUnlock()

	msg := Message{
		Type:       MsgTypeUnsubscribe,
		LicenseKey: c.licenseKey,
		Timestamp:  time.Now(),
	}

	return c.sendWindowsMessage(msg)
}

// GetAlertChannel returns the channel for receiving stock alerts
func (c *ServerClient) GetAlertChannel() <-chan StockAlert {
	return c.alertChannel
}

// GetUpdateChannel returns channel for update notifications
func (c *ServerClient) GetUpdateChannel() <-chan UpdateInfo {
	return c.updateChannel
}

// GetAPIConfig returns the current API configuration from server
// Returns nil if not connected or no config received
func (c *ServerClient) GetAPIConfig() *APIConfig {
	c.apiConfigMutex.RLock()
	defer c.apiConfigMutex.RUnlock()
	return c.apiConfig
}

// GetShapeAPIKey safely retrieves ClearCaptcha API token from server config
// Returns (key, ok) where ok indicates if Shape API is available
func (c *ServerClient) GetShapeAPIKey() (string, bool) {
	c.apiConfigMutex.RLock()
	defer c.apiConfigMutex.RUnlock()

	if c.apiConfig == nil {
		return "", false
	}

	if !c.apiConfig.ShapeEnabled {
		return "", false
	}

	if c.apiConfig.ShapeAPIKey == "" {
		return "", false
	}

	return c.apiConfig.ShapeAPIKey, true
}

// GetTMXSolverURL returns the TMX fraud session solver URL from server config.
// Returns (url, true) when configured; ("", false) when not set.
func (c *ServerClient) GetTMXSolverURL() (string, bool) {
	c.apiConfigMutex.RLock()
	defer c.apiConfigMutex.RUnlock()

	if c.apiConfig == nil || c.apiConfig.TMXSolverURL == "" {
		return "", false
	}
	return c.apiConfig.TMXSolverURL, true
}

// GetShapeAPICookieLimit returns the server-controlled cookie pool limit.
// Returns 50 as a sensible default if not configured.
func (c *ServerClient) GetShapeAPICookieLimit() int {
	c.apiConfigMutex.RLock()
	defer c.apiConfigMutex.RUnlock()
	if c.apiConfig == nil || c.apiConfig.ShapeAPICookieLimit <= 0 {
		return 50
	}
	return c.apiConfig.ShapeAPICookieLimit
}

// IsAPIAvailable checks if Shape API is currently available
func (c *ServerClient) IsAPIAvailable() bool {
	if !c.IsConnected() || !c.IsAuthenticated() {
		return false
	}

	_, ok := c.GetShapeAPIKey()
	return ok
}

// IsModuleEnabled checks if a specific module is enabled for this license
func (c *ServerClient) IsModuleEnabled(moduleName string) bool {
	c.modulesMutex.RLock()
	defer c.modulesMutex.RUnlock()

	enabled, exists := c.modules[moduleName]
	return exists && enabled
}

// GetModules returns all module permissions
func (c *ServerClient) GetModules() map[string]bool {
	c.modulesMutex.RLock()
	defer c.modulesMutex.RUnlock()

	// Return a copy
	modules := make(map[string]bool)
	for k, v := range c.modules {
		modules[k] = v
	}
	return modules
}

// SendMetrics sends bot metrics to Railway server (if connected)
func (c *ServerClient) SendMetrics(metrics BotMetrics) error {
	c.mutex.RLock()
	if !c.railwayConnected {
		c.mutex.RUnlock()
		// Not an error - Railway connection is optional
		return nil
	}
	c.mutex.RUnlock()

	msg := Message{
		Type:       MsgTypeMetrics,
		LicenseKey: c.licenseKey,
		Data: map[string]interface{}{
			"task_runs":        metrics.TaskRuns,
			"checkout_success": metrics.CheckoutSuccess,
			"checkout_failed":  metrics.CheckoutFailed,
			"errors":           metrics.Errors,
		},
		Timestamp: time.Now(),
	}

	return c.sendRailwayMessage(msg)
}

// CheckForUpdates checks if a new version is available (via Railway)
func (c *ServerClient) CheckForUpdates() (*UpdateInfo, error) {
	c.mutex.RLock()
	if !c.railwayConnected {
		c.mutex.RUnlock()
		// Railway not connected - return no updates (updates come via Railway WebSocket)
		return &UpdateInfo{Available: false}, nil
	}
	c.mutex.RUnlock()

	msg := Message{
		Type:       MsgTypeVersionCheck,
		LicenseKey: c.licenseKey,
		Data: map[string]interface{}{
			"current_version": c.currentVersion,
		},
		Timestamp: time.Now(),
	}

	if err := c.sendRailwayMessage(msg); err != nil {
		return nil, fmt.Errorf("failed to check for updates: %w", err)
	}

	// Updates are broadcast via WebSocket - check the update channel
	return &UpdateInfo{Available: false}, nil
}

// Disconnect closes both WebSocket connections
// Disconnect tears down the session and stops all goroutines. If userInitiated
// is false (i.e. the disconnect was triggered by the 3-strike revalidation
// threshold or a similar automatic trigger), a background probe goroutine is
// spawned that polls Railway every 5 minutes and, on recovery, re-establishes
// the session automatically. Tasks and harvesters are NOT auto-restarted —
// the user must resume them manually.
func (c *ServerClient) Disconnect(userInitiated bool) error {
	c.mutex.Lock()

	if !c.windowsConnected && !c.railwayConnected {
		c.mutex.Unlock()
		return nil
	}

	// Set intentional disconnect flag to prevent reconnection
	c.intentionalDisconnect = true
	c.windowsConnected = false
	c.railwayConnected = false
	c.authenticated = false
	c.pingerRunning = false // Reset pinger flag so it can start again on reconnect
	licenseKey := c.licenseKey
	railwayURL := c.railwayURL

	c.mutex.Unlock()

	// Clear API config (security: don't keep API key in memory after disconnect)
	c.apiConfigMutex.Lock()
	c.apiConfig = nil
	c.apiConfigMutex.Unlock()

	// Clear token
	c.tokenMutex.Lock()
	c.currentToken = ""
	c.tokenExpiry = 0
	c.tokenMutex.Unlock()

	// Stop pingers
	select {
	case c.stopWindowsPinger <- true:
	default:
	}
	select {
	case c.stopRailwayPinger <- true:
	default:
	}

	// Stop revalidation
	select {
	case c.stopRevalidation <- true:
	default:
	}

	// Stop reconnection
	select {
	case c.stopReconnect <- true:
	default:
	}

	// Stop background license probe if running (only relevant on user-initiated
	// disconnect — auto disconnects want the probe to run).
	if userInitiated {
		c.mutex.RLock()
		probeCh := c.stopProbe
		c.mutex.RUnlock()
		if probeCh != nil {
			select {
			case probeCh <- true:
			default:
			}
		}
	}

	// Close connections
	c.mutex.Lock()
	if c.windowsConn != nil {
		c.windowsConn.Close()
		c.windowsConn = nil
	}
	if c.railwayConn != nil {
		c.railwayConn.Close()
		c.railwayConn = nil
	}
	c.mutex.Unlock()

	fmt.Printf("[ServerClient] Disconnected from all servers\n")

	// Trigger disconnect callback
	if c.onDisconnect != nil {
		c.onDisconnect()
	}

	// If this was an automatic disconnect (revalidation hit 3-strike threshold,
	// not a user logout), spawn a background probe that polls Railway every 5
	// minutes and auto-reconnects when the license comes back. Requires a
	// valid licenseKey + railwayURL in memory — if either was cleared for any
	// reason, skip the probe and fall back to the old "user must restart"
	// behavior.
	if !userInitiated && licenseKey != "" && railwayURL != "" {
		go c.backgroundLicenseProbe()
	}

	return nil
}

// IsConnected returns connection status (Windows server for stock alerts)
func (c *ServerClient) IsConnected() bool {
	c.mutex.RLock()
	defer c.mutex.RUnlock()

	return c.windowsConnected
}

// IsRailwayConnected returns Railway WebSocket connection status
func (c *ServerClient) IsRailwayConnected() bool {
	c.mutex.RLock()
	defer c.mutex.RUnlock()

	return c.railwayConnected
}

// IsAuthenticated returns authentication status
func (c *ServerClient) IsAuthenticated() bool {
	c.mutex.RLock()
	defer c.mutex.RUnlock()

	return c.authenticated
}

// SetOnDisconnect sets callback for disconnect events
func (c *ServerClient) SetOnDisconnect(callback func()) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	c.onDisconnect = callback
}

// SetModuleChangeCallback registers a callback for module permission changes
func (c *ServerClient) SetModuleChangeCallback(callback func(moduleName string, enabled bool)) {
	c.moduleChangeMutex.Lock()
	defer c.moduleChangeMutex.Unlock()
	c.onModuleChange = callback
}

// SetLicenseWarningHandler registers a callback fired when the periodic
// revalidation loop sees an invalid response that hasn't yet crossed the
// disconnect threshold. Use this to drive a UI warning badge. callback is
// invoked with the current invalid-streak count and the Railway message.
func (c *ServerClient) SetLicenseWarningHandler(callback func(count, max int, message string)) {
	c.warningCallbackMutex.Lock()
	defer c.warningCallbackMutex.Unlock()
	c.onLicenseWarning = callback
}

// SetLicenseWarningClearHandler registers a callback fired when revalidation
// recovers after one or more invalid responses (the warning should be cleared
// from the UI because we're back to healthy).
func (c *ServerClient) SetLicenseWarningClearHandler(callback func()) {
	c.warningCallbackMutex.Lock()
	defer c.warningCallbackMutex.Unlock()
	c.onLicenseWarningClear = callback
}

// SetLicenseRestoredHandler registers a callback fired when the background
// probe successfully re-establishes the server session after a hard disconnect.
// The message describes what was restored so the UI can show a friendly toast.
func (c *ServerClient) SetLicenseRestoredHandler(callback func(message string)) {
	c.warningCallbackMutex.Lock()
	defer c.warningCallbackMutex.Unlock()
	c.onLicenseRestored = callback
}

// sendWindowsMessage sends a message to Windows server
func (c *ServerClient) sendWindowsMessage(msg Message) error {
	c.mutex.RLock()
	conn := c.windowsConn
	c.mutex.RUnlock()

	if conn == nil {
		return fmt.Errorf("Windows connection is nil")
	}

	c.windowsWriteMu.Lock()
	defer c.windowsWriteMu.Unlock()
	return conn.WriteJSON(msg)
}

// sendRailwayMessage sends a message to Railway server
func (c *ServerClient) sendRailwayMessage(msg Message) error {
	c.mutex.RLock()
	conn := c.railwayConn
	c.mutex.RUnlock()

	if conn == nil {
		return fmt.Errorf("Railway connection is nil")
	}

	c.railwayWriteMu.Lock()
	defer c.railwayWriteMu.Unlock()
	return conn.WriteJSON(msg)
}

