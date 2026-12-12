package setup

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	cookiefarmer "eclipse-gui/internal/cookiefarmer"
	"eclipse-gui/internal/storage"
)

// LogFunc is a logging callback function
type LogFunc func(format string, args ...interface{})

// ProxyResolver resolves an account's LoginProxy ("group:<id>" or literal
// host:port:user:pass or "localhost"/"") into a single concrete proxy string.
// Wired from the controller so this package doesn't depend on ProxyGroupStorage.
type ProxyResolver func(loginProxy string) (string, error)

// AccountSaver persists an account back to storage. Wired from the controller
// so this package doesn't depend on AccountStorage. Used to mark an account
// expired when token refresh fails and user must re-login.
type AccountSaver func(account *storage.Account) error

// AccountSetup handles manual login capture via Node.js script
type AccountSetup struct {
	scriptPath    string
	projectRoot   string
	browserMutex  *sync.Mutex   // Ensures sequential browser login (one at a time)
	isGUI         bool          // Skip terminal prompts when true (GUI mode)
	LogFunc       LogFunc       // Optional logging callback for file/task logging
	ProxyResolver ProxyResolver // Resolves group-based proxies before subprocess launch
	AccountSaver  AccountSaver  // Persists account mutations (expired status on refresh failure)
}

// safeTruncate safely truncates a string to maxLen characters
func safeTruncate(s string, maxLen int) string {
	if s == "" {
		return "N/A"
	}
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

// NewAccountSetup creates a new account setup manager
func NewAccountSetup(projectRoot string, logFunc LogFunc) *AccountSetup {
	return &AccountSetup{
		scriptPath:   "", // Will use embedded binary from cookiefarmer package
		projectRoot:  projectRoot,
		browserMutex: &sync.Mutex{},
		isGUI:        true,
		LogFunc:      logFunc,
	}
}

// SetBrowserMutex sets the browser mutex for sequential login handling
func (as *AccountSetup) SetBrowserMutex(mutex *sync.Mutex) {
	as.browserMutex = mutex
}

// SetGUIMode configures whether to skip terminal prompts
func (as *AccountSetup) SetGUIMode(enabled bool) {
	as.isGUI = enabled
}

// SetProxyResolver wires in the group-aware proxy resolver. Called from the
// controller immediately after NewAccountSetup so the manual-login fallback at
// RefreshAccessToken can resolve "group:<id>" before launching the subprocess.
func (as *AccountSetup) SetProxyResolver(r ProxyResolver) {
	as.ProxyResolver = r
}

// SetAccountSaver wires in the account-persistence callback. Used by
// RefreshAccessToken to flip an account to "expired" when re-login is required.
func (as *AccountSetup) SetAccountSaver(s AccountSaver) {
	as.AccountSaver = s
}

// log outputs a message using the logging callback if available, otherwise falls back to fmt.Printf
func (as *AccountSetup) log(format string, args ...interface{}) {
	if as.LogFunc != nil {
		as.LogFunc(format, args...)
	} else {
		fmt.Printf(format+"\n", args...)
	}
}

// CaptureLoginCookiesWithProxy launches the manual login script with proxy configuration and captures authentication cookies.
// browserPath is optional — if non-empty, it is passed as --browser to the capture-login binary.
func (as *AccountSetup) CaptureLoginCookiesWithProxy(account *storage.Account, loginProxy string, browserPath string) error {
	// Lock to ensure only one browser opens at a time (prevents credential mix-ups)
	if as.browserMutex != nil {
		as.browserMutex.Lock()
		defer as.browserMutex.Unlock()
	}

	email := account.Email

	as.log("\n╔════════════════════════════════════════════════════════════╗")
	as.log("║   🔐 MANUAL LOGIN REQUIRED FOR: %-25s ║", email)
	if loginProxy != "" && loginProxy != "localhost" {
		as.log("║   🔌 Login Proxy: %-38s ║", loginProxy)
	} else {
		as.log("║   🏠 Login Proxy: localhost (no proxy)                    ║")
	}
	as.log("╚════════════════════════════════════════════════════════════╝")
	as.log("\n⚠️  Multiple account logins will be processed ONE BY ONE")
	as.log("⚠️  This prevents credential mix-ups between accounts\n")

	// Wait for user confirmation before opening browser (CLI only)
	if !as.isGUI {
		as.log("⏸️  Press Enter when ready to open browser for this account...")
		bufio.NewReader(os.Stdin).ReadBytes('\n')
	}

	as.log("\n╔══════════════════════════════════════════════════════════╗")
	as.log("║                                                          ║")
	as.log("║   🔐 MANUAL LOGIN REQUIRED FOR: %-25s ║", email)
	as.log("║   📍 Browser will open automatically                     ║")
	as.log("║   ⏰ Please complete login within 10 minutes             ║")
	as.log("║                                                          ║")
	as.log("╚══════════════════════════════════════════════════════════╝\n")

	// Get embedded capture-login executable
	captureLoginPath, err := cookiefarmer.GetCaptureLoginPath()
	if err != nil {
		return fmt.Errorf("failed to extract capture-login: %w", err)
	}

	// Execute bundled capture-login binary (no "node" command needed)
	args := []string{email}
	if loginProxy != "" && loginProxy != "localhost" {
		args = append(args, "--proxy", loginProxy)
	}
	if browserPath != "" {
		args = append(args, "--browser", browserPath)
	}
	cmd := exec.Command(captureLoginPath, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	// Set working directory to project root where account files are located
	cmd.Dir = as.projectRoot

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("manual login script failed: %w", err)
	}

	as.log("")
	as.log("✅ Manual login completed")
	as.log("📥 Loading captured cookies from file...")

	// Load cookies from JSON file (saved by Node.js script)
	// The script should save to: data/temp/account_<email>_capture.json
	captureFile := filepath.Join(as.projectRoot, "data", "temp", fmt.Sprintf("account_%s_capture.json", email))

	// Wait a moment for file to be written
	time.Sleep(1 * time.Second)

	cookiesJSON, err := os.ReadFile(captureFile)
	if err != nil {
		return fmt.Errorf("failed to load cookies from file: %w", err)
	}

	// Clean up temp file after reading
	defer os.Remove(captureFile)

	// Parse account data
	var accountData struct {
		Email   string `json:"email"`
		Tokens  struct {
			AccessToken   string `json:"accessToken"`
			AccessTokenID string `json:"accessTokenId"`
			TransactionID string `json:"transactionId"`
			VisitorID     string `json:"visitorId"`
			RefreshToken  string `json:"refreshToken"`  // 90-day session token
			IDToken       string `json:"idToken"`       // Identity verification token
			ExpiresIn     int    `json:"expiresIn"`
			ExpiresAt     string `json:"expiresAt"`
		} `json:"tokens"`
		DeviceFingerprint map[string]interface{} `json:"device_fingerprint"` // Device fingerprint captured from browser
		Cookies           []interface{}          `json:"cookies"`
		CapturedAt        string                 `json:"capturedAt"`
		ExpiresAt         string                 `json:"expiresAt"`
		Source            string                 `json:"source"`
	}

	if err := json.Unmarshal([]byte(cookiesJSON), &accountData); err != nil {
		return fmt.Errorf("failed to parse account data: %w", err)
	}

	// Populate account with auth tokens
	account.AuthCookies = storage.AuthCookies{
		AccessToken:   accountData.Tokens.AccessToken,
		AccessTokenID: accountData.Tokens.AccessTokenID,
		TransactionID: accountData.Tokens.TransactionID,
		VisitorID:     accountData.Tokens.VisitorID,
		RefreshToken:  accountData.Tokens.RefreshToken,
		IDToken:       accountData.Tokens.IDToken,
		ExpiresIn:     accountData.Tokens.ExpiresIn,
		ExpiresAt:     accountData.Tokens.ExpiresAt,
	}

	// Load device fingerprint if present (required for token refresh with ecom.med scope)
	if accountData.DeviceFingerprint != nil && len(accountData.DeviceFingerprint) > 0 {
		account.DeviceFingerprint = accountData.DeviceFingerprint
		as.log("📊 Device fingerprint loaded (%d fields)", len(accountData.DeviceFingerprint))
	} else {
		as.log("⚠️  No device fingerprint in captured data - token refresh may fail")
	}

	// Load all cookies if present (required for token refresh with ecom.med scope)
	// HAR analysis shows browser sends 42+ cookies, not just 5 auth cookies
	if accountData.Cookies != nil && len(accountData.Cookies) > 0 {
		allCookies := make([]map[string]interface{}, 0, len(accountData.Cookies))
		for _, cookie := range accountData.Cookies {
			if cookieMap, ok := cookie.(map[string]interface{}); ok {
				allCookies = append(allCookies, cookieMap)
			}
		}
		account.AllCookies = allCookies
		as.log("🍪 All cookies loaded (%d cookies for token refresh)", len(allCookies))
	} else {
		as.log("⚠️  No cookies in captured data - token refresh may use auth_cookies only")
	}

	// Update account status and login timestamp
	account.Status = "logged_in"
	account.LastLoginAt = time.Now()

	as.log("✅ Tokens loaded successfully")
	as.log("   Access Token: %s...", safeTruncate(account.AuthCookies.AccessToken, 30))
	as.log("   Refresh Token: %s...", safeTruncate(account.AuthCookies.RefreshToken, 30))
	as.log("   ID Token: %s...", safeTruncate(account.AuthCookies.IDToken, 30))
	as.log("   Access Token ID: %s", account.AuthCookies.AccessTokenID)
	as.log("   Transaction ID: %s", account.AuthCookies.TransactionID)
	as.log("   Visitor ID: %s", account.AuthCookies.VisitorID)
	as.log("   Expires In: %d seconds (4 hours)", account.AuthCookies.ExpiresIn)
	as.log("   Expires At: %s", account.AuthCookies.ExpiresAt)
	as.log("")

	return nil
}

// LoadShapeHeaders loads Shape Security headers captured during manual login from file
func (as *AccountSetup) LoadShapeHeaders(email string) (map[string]string, error) {
	// Load Shape headers from temp file (saved by Node.js script)
	shapeFile := filepath.Join(as.projectRoot, "shared", "data", "temp", fmt.Sprintf("account_%s_shape.json", email))

	headersJSON, err := os.ReadFile(shapeFile)
	if err != nil {
		return nil, fmt.Errorf("no Shape headers found for account (may not have been captured during login)")
	}

	// Clean up temp file after reading
	defer os.Remove(shapeFile)

	var headers map[string]string
	if err := json.Unmarshal(headersJSON, &headers); err != nil {
		return nil, fmt.Errorf("failed to parse Shape headers: %w", err)
	}

	return headers, nil
}

// TryRefreshWithCookies attempts to refresh access token using session cookies
// without requiring password re-entry. Uses the refreshToken cookie (90-day expiry).
// Retries up to 5 times with 2-second delays between attempts.
func (as *AccountSetup) TryRefreshWithCookies(account *storage.Account) error {
	const maxRetries = 5
	const retryDelay = 2 * time.Second

	var lastErr error
	var lastResponse string

	for attempt := 1; attempt <= maxRetries; attempt++ {
		as.log("🔄 [Attempt %d/%d] Trying cookie-based token refresh for %s", attempt, maxRetries, account.Email)

		// Use embedded refresh-token binary (works on all PCs, no Node.js required)
		refreshTokenPath, err := cookiefarmer.GetRefreshTokenPath()
		if err != nil {
			as.log("   ❌ Failed to extract refresh-token binary: %v", err)
			return fmt.Errorf("failed to extract refresh-token binary: %w", err)
		}
		as.log("   ✅ Using embedded refresh-token binary")

		cmd := exec.Command(refreshTokenPath, account.Email)

		// Set working directory to project root so script can find data/accounts/
		cmd.Dir = as.projectRoot

		// Capture stdout and stderr separately
		var stdoutBuf, stderrBuf bytes.Buffer
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf

		// Log the exact command being executed
		as.log("   🔧 [DEBUG] Executing: %s %s", refreshTokenPath, account.Email)
		as.log("   🔧 [DEBUG] Working directory: %s", as.projectRoot)

		// Run the command
		err = cmd.Run()
		if err != nil {
			lastErr = fmt.Errorf("cookie refresh script failed: %w", err)
			lastResponse = fmt.Sprintf("STDOUT: %s | STDERR: %s", stdoutBuf.String(), stderrBuf.String())

			if attempt < maxRetries {
				as.log("⚠️  [Attempt %d/%d] Cookie refresh failed: %v", attempt, maxRetries, lastErr)
				as.log("   📄 Response: %s", lastResponse)
				as.log("   Retrying in 2s...")
				time.Sleep(retryDelay)
				continue
			} else {
				as.log("❌ [Attempt %d/%d] Cookie refresh failed: %v", attempt, maxRetries, lastErr)
				as.log("   📄 Response: %s", lastResponse)
				as.log("   All retry attempts exhausted")
				break
			}
		}

		// Parse stderr for debug logs
		if stderrBuf.Len() > 0 {
			stderrLines := strings.Split(stderrBuf.String(), "\n")
			for _, line := range stderrLines {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				// Try to parse as JSON
				var debugInfo map[string]interface{}
				if err := json.Unmarshal([]byte(line), &debugInfo); err == nil {
					if stage, ok := debugInfo["stage"].(string); ok {
						switch stage {
						case "INPUT_COOKIES":
							as.log("   🔍 [%s] Refresh Input: refreshToken=%v, idToken=%v, totalCookies=%v",
								account.Email,
								debugInfo["inputRefreshToken"],
								debugInfo["inputIdToken"],
								debugInfo["totalCookiesLoaded"])
						case "OUTPUT_COOKIES":
							as.log("   🔍 [%s] Refresh Output: refreshToken=%v (changed=%v), idToken=%v (changed=%v)",
								account.Email,
								debugInfo["outputRefreshToken"],
								debugInfo["refreshTokenChanged"],
								debugInfo["outputIdToken"],
								debugInfo["idTokenChanged"])
						case "NEW_ACCESS_TOKEN":
							as.log("   🔍 [%s] New Access Token: %v...%v (visitorId=%v)",
								account.Email,
								debugInfo["accessTokenPrefix"],
								debugInfo["accessTokenSuffix"],
								debugInfo["visitorId"])
						case "REDIS_UPDATE":
							as.log("   🔍 [%s] %v", account.Email, debugInfo["message"])
						case "REDIS_UPDATE_ERROR":
							as.log("   ⚠️  [%s] Redis update error: %v", account.Email, debugInfo["error"])
						}
					}
				}
			}
		}

		// Extract JSON from last line of stdout (Puppeteer may output warnings before JSON)
		outputStr := stdoutBuf.String()
		lines := strings.Split(strings.TrimSpace(outputStr), "\n")
		jsonLine := ""
		for i := len(lines) - 1; i >= 0; i-- {
			trimmed := strings.TrimSpace(lines[i])
			if len(trimmed) > 0 && trimmed[0] == '{' {
				jsonLine = trimmed
				break
			}
		}

		if jsonLine == "" {
			lastErr = fmt.Errorf("no JSON output found in script response")
			lastResponse = fmt.Sprintf("Output: %s", outputStr)

			if attempt < maxRetries {
				as.log("⚠️  [Attempt %d/%d] Cookie refresh failed: %v", attempt, maxRetries, lastErr)
				as.log("   📄 Response: %s", lastResponse)
				as.log("   Retrying in 2s...")
				time.Sleep(retryDelay)
				continue
			} else {
				as.log("❌ [Attempt %d/%d] Cookie refresh failed: %v", attempt, maxRetries, lastErr)
				as.log("   📄 Response: %s", lastResponse)
				as.log("   All retry attempts exhausted")
				break
			}
		}

		// Parse JSON output
		var refreshResult struct {
			Success       bool   `json:"success"`
			AccessToken   string `json:"accessToken"`
			AccessTokenID string `json:"accessTokenId"`
			TransactionID string `json:"transactionId"`
			VisitorID     string `json:"visitorId"`
			RefreshToken  string `json:"refreshToken"`
			IDToken       string `json:"idToken"`
			ExpiresIn     int    `json:"expiresIn"`
			ExpiresAt     string `json:"expiresAt"`
			RefreshedAt   string `json:"refreshedAt"`
			Error         string `json:"error"`
			StatusCode    int    `json:"statusCode"`
		}

		if err := json.Unmarshal([]byte(jsonLine), &refreshResult); err != nil {
			lastErr = fmt.Errorf("failed to parse refresh result: %w", err)
			lastResponse = jsonLine

			if attempt < maxRetries {
				as.log("⚠️  [Attempt %d/%d] Cookie refresh failed: %v", attempt, maxRetries, lastErr)
				as.log("   📄 Response: %s", lastResponse)
				as.log("   Retrying in 2s...")
				time.Sleep(retryDelay)
				continue
			} else {
				as.log("❌ [Attempt %d/%d] Cookie refresh failed: %v", attempt, maxRetries, lastErr)
				as.log("   📄 Response: %s", lastResponse)
				as.log("   All retry attempts exhausted")
				break
			}
		}

		if !refreshResult.Success {
			// Enhanced error message with status code if available
			if refreshResult.StatusCode > 0 {
				lastErr = fmt.Errorf("refresh failed (HTTP %d): %s", refreshResult.StatusCode, refreshResult.Error)
			} else {
				lastErr = fmt.Errorf("cookie refresh failed: %s", refreshResult.Error)
			}
			lastResponse = jsonLine

			if attempt < maxRetries {
				as.log("⚠️  [Attempt %d/%d] Cookie refresh failed: %v", attempt, maxRetries, lastErr)
				as.log("   📄 Response: %s", lastResponse)
				as.log("   Retrying in 2s...")
				time.Sleep(retryDelay)
				continue
			} else {
				as.log("❌ [Attempt %d/%d] Cookie refresh failed: %v", attempt, maxRetries, lastErr)
				as.log("   📄 Response: %s", lastResponse)
				as.log("   All retry attempts exhausted")
				break
			}
		}

		// Check if token is actually new (different from current)
		if refreshResult.AccessToken == account.AuthCookies.AccessToken {
			as.log("ℹ️  Token refresh returned same token (current token still valid)")
			if attempt > 1 {
				as.log("✅ Token refresh succeeded after %d attempts", attempt)
			} else {
				as.log("✅ Token refresh succeeded on first attempt")
			}
			return nil // Not an error - token is still valid
		}

		// Update account with new token
		oldTokenPreview := safeTruncate(account.AuthCookies.AccessToken, 30)
		account.AuthCookies = storage.AuthCookies{
			AccessToken:   refreshResult.AccessToken,
			AccessTokenID: refreshResult.AccessTokenID,
			TransactionID: refreshResult.TransactionID,
			VisitorID:     refreshResult.VisitorID,
			RefreshToken:  refreshResult.RefreshToken,
			IDToken:       refreshResult.IDToken,
			ExpiresIn:     refreshResult.ExpiresIn,
			ExpiresAt:     refreshResult.ExpiresAt,
		}

		if attempt > 1 {
			as.log("✅ Token refresh succeeded after %d attempts", attempt)
		} else {
			as.log("✅ Token refresh succeeded on first attempt")
		}
		as.log("   Old token: %s...", oldTokenPreview)
		as.log("   New token: %s...", safeTruncate(account.AuthCookies.AccessToken, 30))
		as.log("   Refresh token: %s...", safeTruncate(account.AuthCookies.RefreshToken, 30))
		as.log("   ID token: %s...", safeTruncate(account.AuthCookies.IDToken, 30))
		as.log("   Expires at: %s", account.AuthCookies.ExpiresAt)

		// Sync new refresh token to AllCookies to prevent stale token on next refresh
		// The Node.js script already does this to the file, but Go may overwrite the file
		// with its in-memory version later, so we must sync here too
		if refreshResult.RefreshToken != "" && len(account.AllCookies) > 0 {
			for i, cookie := range account.AllCookies {
				if name, ok := cookie["name"].(string); ok && name == "refreshToken" {
					account.AllCookies[i]["value"] = refreshResult.RefreshToken
					as.log("   🔄 Synced refresh token to AllCookies")
					break
				}
			}
		}

		// Also sync idToken if present
		if refreshResult.IDToken != "" && len(account.AllCookies) > 0 {
			for i, cookie := range account.AllCookies {
				if name, ok := cookie["name"].(string); ok && name == "idToken" {
					account.AllCookies[i]["value"] = refreshResult.IDToken
					break
				}
			}
		}

		// Also sync accessToken to AllCookies
		if refreshResult.AccessToken != "" && len(account.AllCookies) > 0 {
			for i, cookie := range account.AllCookies {
				if name, ok := cookie["name"].(string); ok && name == "accessToken" {
					account.AllCookies[i]["value"] = refreshResult.AccessToken
					as.log("   🔄 Synced access token to AllCookies")
					break
				}
			}
		}

		// Decode and verify sut field in new token
		if account.AuthCookies.AccessToken != "" {
			parts := strings.Split(account.AuthCookies.AccessToken, ".")
			if len(parts) == 3 {
				payload, err := base64.RawURLEncoding.DecodeString(parts[1])
				if err == nil {
					var claims map[string]interface{}
					if err := json.Unmarshal(payload, &claims); err == nil {
						if sut, ok := claims["sut"].(string); ok {
							sutStatus := map[string]string{
								"R": "Registered (Checkout enabled) ✅",
								"G": "Guest (Checkout disabled) ❌",
							}[sut]
							as.log("   🔍 [SUT CHECK] %s = %s", sut, sutStatus)

							if sut != "R" {
								as.log("   ⚠️⚠️⚠️  WARNING: Token refresh LOST checkout permissions!")
								as.log("   ⚠️⚠️⚠️  sut field changed to 'G' (Guest)")
								as.log("   ⚠️⚠️⚠️  Checkout will FAIL with INVALID_GUEST_STATUS")
							}
						}
					}
				}
			}
		}

		return nil
	}

	// If we get here, all retries failed
	return fmt.Errorf("cookie refresh failed after %d attempts: %w", maxRetries, lastErr)
}

// RefreshAccessToken refreshes the access token, trying cookie-based refresh first,
// falling back to manual login if necessary.
func (as *AccountSetup) RefreshAccessToken(account *storage.Account, shapeHeaders map[string]string) error {
	as.log("🔄 ═══════════════════════════════════════════════════════")
	as.log("🔄 TOKEN REFRESH INITIATED for %s", account.Email)
	as.log("🔄 ═══════════════════════════════════════════════════════")

	// Log current token status
	as.log("   📊 Current accessTokenId: %s", account.AuthCookies.AccessTokenID)
	as.log("   📊 Current expiresAt: %s", account.AuthCookies.ExpiresAt)

	// Try cookie-based refresh first (using 90-day refreshToken cookie)
	as.log("   🎯 ATTEMPTING: Cookie-based refresh (up to 5 retries)")

	refreshErr := as.TryRefreshWithCookies(account)
	if refreshErr == nil {
		as.log("   ✅ SUCCESS: Token refresh completed (no password required)")
		as.log("   📊 New accessTokenId: %s", account.AuthCookies.AccessTokenID)
		as.log("🔄 ═══════════════════════════════════════════════════════")
		return nil
	}

	// Cookie refresh exhausted. Do NOT force a browser popup on the user — mark
	// the account expired and surface a clear error telling them to re-login
	// from the Accounts tab. Task operator logs this and skips the task.
	as.log("   ❌ FAILED: All cookie refresh attempts exhausted")
	as.log("   📝 Final error: %v", refreshErr)
	as.log("   ⚠️  Account marked as expired — open the Accounts tab and click Login for %s", account.Email)

	account.Status = "expired"
	if as.AccountSaver != nil {
		if saveErr := as.AccountSaver(account); saveErr != nil {
			as.log("   ⚠️  Failed to persist expired status: %v", saveErr)
		}
	}

	as.log("🔄 ═══════════════════════════════════════════════════════")
	return fmt.Errorf("account %s needs re-login — open the Accounts tab and click Login (cookie refresh failed: %w)", account.Email, refreshErr)
}

// IsTokenExpired checks if the access token is expired or expiring soon (within 30 minutes)
func (as *AccountSetup) IsTokenExpired(account *storage.Account) bool {
	if account.AuthCookies.ExpiresAt == "" {
		// No expiry timestamp, assume expired
		return true
	}

	expiresAt, err := time.Parse(time.RFC3339, account.AuthCookies.ExpiresAt)
	if err != nil {
		// Invalid timestamp, assume expired
		return true
	}

	// Add 30 minute buffer - refresh if token expires in next 30 minutes
	// This ensures proactive refresh before operations start
	bufferTime := 30 * time.Minute
	return time.Now().After(expiresAt.Add(-bufferTime))
}

// ValidateTokenExpiry checks if access token is expired or expiring soon
func (as *AccountSetup) ValidateTokenExpiry(account *storage.Account) (bool, error) {
	if as.IsTokenExpired(account) {
		return false, fmt.Errorf("token is expired or expiring soon")
	}
	return true, nil
}

func splitToken(token string) []string {
	result := []string{}
	current := ""
	for _, char := range token {
		if char == '.' {
			result = append(result, current)
			current = ""
		} else {
			current += string(char)
		}
	}
	if current != "" {
		result = append(result, current)
	}
	return result
}
