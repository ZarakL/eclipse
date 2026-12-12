package logger

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"eclipse-gui/internal/cookies"
)

// CheckoutLogger provides thread-safe logging for checkout attempts
type CheckoutLogger struct {
	file          *os.File
	mu            sync.Mutex
	startTime     time.Time
	attemptStarts map[string]time.Time // Track attempt start times for duration calculation
}

var (
	instance *CheckoutLogger
	once     sync.Once
)

// formatStatus renders an HTTP status code for log output, treating 0 as
// "no HTTP response received" (transport-layer failure: EOF, context
// deadline, connection refused, etc.). Real status codes render as their
// integer. Lets log readers distinguish "Target said 5xx" from "we never
// reached Target" — was previously conflated under a hardcoded 500.
func formatStatus(statusCode int) string {
	if statusCode == 0 {
		return "NO_RESPONSE"
	}
	return fmt.Sprintf("%d", statusCode)
}

// InitLogger initializes the global checkout logger instance
func InitLogger(dataDir string) error {
	var initErr error
	once.Do(func() {
		// Create logs directory if it doesn't exist
		logsDir := filepath.Join(dataDir, "logs", "checkout")
		if err := os.MkdirAll(logsDir, 0755); err != nil {
			initErr = fmt.Errorf("failed to create logs directory: %w", err)
			return
		}

		// Generate timestamp-based log filename
		timestamp := time.Now().Format("20060102_150405")
		logPath := filepath.Join(logsDir, fmt.Sprintf("checkout_attempts_%s.log", timestamp))

		// Create/open log file
		file, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			initErr = fmt.Errorf("failed to create log file: %w", err)
			return
		}

		instance = &CheckoutLogger{
			file:          file,
			startTime:     time.Now(),
			attemptStarts: make(map[string]time.Time),
		}

		// Write header
		instance.writeHeader(logPath)
	})

	return initErr
}

// writeHeader writes the log file header
func (cl *CheckoutLogger) writeHeader(logPath string) {
	header := fmt.Sprintf(`================================================================================
TARGET CHECKOUT BOT - CHECKOUT ATTEMPT LOG
================================================================================
Log File: %s
Session Start: %s
================================================================================

`, logPath, time.Now().Format("2006-01-02 15:04:05"))

	cl.file.WriteString(header)
}

// LogAttemptStart logs the beginning of a checkout attempt
func LogAttemptStart(taskEmail, sku, productName, proxyStr string) {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	attemptKey := fmt.Sprintf("%s:%s", taskEmail, sku)
	instance.attemptStarts[attemptKey] = time.Now()

	log := fmt.Sprintf(`================================================================================
🚀 CHECKOUT ATTEMPT STARTED
================================================================================
Timestamp: %s
Task: %s
SKU: %s
Product: %s
Proxy: %s
--------------------------------------------------------------------------------

`, time.Now().Format("2006-01-02 15:04:05"), taskEmail, sku, productName, proxyStr)

	instance.file.WriteString(log)
}

// LogShapeSource writes a single-line provenance record for the Shape header set
// that is about to be used on an ATC (or retry) request. Format is compact and
// greppable so post-mortem analysis can confirm (1) which harvester produced the
// set, (2) the pool cookie ID, (3) whether retries pulled fresh sets, and
// (4) whether the Cookie header was overlaid with the pool cookie's matching
// Shape session cookies.
//
// setSig is a short fingerprint like "A:…/C:AMDf6pmd/D:ADYAhICB/F:Awkw_Jmd".
// source is one of: shape-api-pool, cookie-pool, shape-api-ondemand,
// NO-POOL-SKIP (pool empty, task re-queued), or unknown.
// overlayKeys is the list of Shape session-cookie keys (e.g. "3YCzT93n,TealeafAkaSid")
// that were overlaid from the pool cookie onto the Cookie header, or "-" if none.
func LogShapeSource(taskEmail, source, cookieID string, poolActive, poolTotal int, setSig, overlayKeys string, attempt, maxAttempts int) {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	cookieDisplay := cookieID
	if len(cookieDisplay) > 8 {
		cookieDisplay = cookieDisplay[:8]
	}
	if cookieDisplay == "" {
		cookieDisplay = "-"
	}
	attemptDisplay := "-"
	if maxAttempts > 0 {
		attemptDisplay = fmt.Sprintf("%d/%d", attempt, maxAttempts)
	}
	if setSig == "" {
		setSig = "-"
	}
	if overlayKeys == "" {
		overlayKeys = "-"
	}

	line := fmt.Sprintf("%s - 🍪 [%s] ATC-SHAPE-SRC=%s  cookie=%s  pool=%d/%d  set_sig=%s  overlay=%s  attempt=%s\n",
		time.Now().Format("2006-01-02 15:04:05"),
		taskEmail, source, cookieDisplay, poolActive, poolTotal, setSig, overlayKeys, attemptDisplay)

	instance.file.WriteString(line)
}

// BuildSetSig returns a compact A:/C:/D:/F: fingerprint of a Shape header set
// for logging purposes. Case-insensitive lookup, takes first 8 chars of each.
//
// C/D/F identify the Shape session seed — identical across all cookies
// harvested from one browser session. A is the per-request signal (unique per
// pool cookie, unique per signed request), so including it is the fastest way
// to tell at a glance whether a retry pulled a genuinely different set.
func BuildSetSig(headers map[string]string) string {
	get := func(name string) string {
		for k, v := range headers {
			if strings.EqualFold(k, name) {
				if len(v) > 8 {
					return v[:8]
				}
				return v
			}
		}
		return "-"
	}
	return fmt.Sprintf("A:%s/C:%s/D:%s/F:%s",
		get("X-Gyjwza5z-A"),
		get("X-Gyjwza5z-C"),
		get("X-Gyjwza5z-D"),
		get("X-Gyjwza5z-F"))
}

// LogATCRequest logs an add-to-cart request
func LogATCRequest(taskEmail, sku, proxyStr string, payload map[string]interface{}, headers map[string]string) {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	// Format payload as pretty JSON
	payloadJSON, _ := json.MarshalIndent(payload, "", "  ")

	// Filter and format Shape headers
	shapeHeaders := ""
	for key, value := range headers {
		if len(key) > 10 && key[:11] == "x-gyjwza5z-" {
			shapeHeaders += fmt.Sprintf("  %s: %s\n", key, value)
		}
	}

	log := fmt.Sprintf(`📤 ADD TO CART REQUEST
Time: %s
Proxy: %s

URL: https://carts.target.com/web_checkouts/v1/cart_items?...
Method: POST

Shape Security Headers:
%s
Payload:
%s

`, time.Now().Format("2006-01-02 15:04:05"), proxyStr, shapeHeaders, string(payloadJSON))

	instance.file.WriteString(log)
}

// LogATCResponse logs an add-to-cart response
func LogATCResponse(taskEmail, sku, proxyStr string, statusCode int, body string, duration time.Duration, success bool) {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	result := "❌ FAILED"
	if success {
		result = "✅ SUCCESS"
	}

	// Truncate large response bodies
	displayBody := body
	if len(body) > 10000 {
		displayBody = body[:10000] + "\n... [TRUNCATED - Response too large]"
	}

	log := fmt.Sprintf(`📥 ADD TO CART RESPONSE
Time: %s
Proxy: %s
Duration: %dms
Status: %s
Result: %s

Response Body:
%s
--------------------------------------------------------------------------------

`, time.Now().Format("2006-01-02 15:04:05"), proxyStr, duration.Milliseconds(), formatStatus(statusCode), result, displayBody)

	instance.file.WriteString(log)
}

// LogCheckoutRequest logs a checkout step request (pre-checkout, CVV, submit, verify)
func LogCheckoutRequest(taskEmail, step, proxyStr string, payload map[string]interface{}, headers map[string]string) {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	// Format payload as pretty JSON (if present)
	payloadStr := "N/A"
	if payload != nil {
		payloadJSON, _ := json.MarshalIndent(payload, "", "  ")
		payloadStr = string(payloadJSON)
	}

	// Filter and format Shape headers
	shapeHeaders := ""
	for key, value := range headers {
		if len(key) > 10 && key[:11] == "x-gyjwza5z-" {
			shapeHeaders += fmt.Sprintf("  %s: %s\n", key, value)
		}
	}

	log := fmt.Sprintf(`📤 CHECKOUT REQUEST: %s
Time: %s
Proxy: %s

Shape Security Headers:
%s
Payload:
%s

`, step, time.Now().Format("2006-01-02 15:04:05"), proxyStr, shapeHeaders, payloadStr)

	instance.file.WriteString(log)
}

// LogCheckoutResponse logs a checkout step response
func LogCheckoutResponse(taskEmail, step, proxyStr string, statusCode int, body string, duration time.Duration, success bool) {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	result := "❌ FAILED"
	if success {
		result = "✅ SUCCESS"
	}

	// Truncate large response bodies
	displayBody := body
	if len(body) > 10000 {
		displayBody = body[:10000] + "\n... [TRUNCATED - Response too large]"
	}

	log := fmt.Sprintf(`📥 CHECKOUT RESPONSE: %s
Time: %s
Proxy: %s
Duration: %dms
Status: %s
Result: %s

Response Body:
%s
--------------------------------------------------------------------------------

`, step, time.Now().Format("2006-01-02 15:04:05"), proxyStr, duration.Milliseconds(), formatStatus(statusCode), result, displayBody)

	instance.file.WriteString(log)
}

// LogAttemptEnd logs the completion of a checkout attempt
func LogAttemptEnd(taskEmail, sku string, result string, orderID string, cancelReason string) {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	attemptKey := fmt.Sprintf("%s:%s", taskEmail, sku)
	startTime, exists := instance.attemptStarts[attemptKey]

	totalDuration := "N/A"
	if exists {
		duration := time.Since(startTime)
		totalDuration = fmt.Sprintf("%.1fs", duration.Seconds())
		delete(instance.attemptStarts, attemptKey)
	}

	emoji := "✅"
	if result == "CANCELLED" {
		emoji = "⚠️"
	} else if result == "FAILED" {
		emoji = "❌"
	}

	log := fmt.Sprintf(`================================================================================
%s CHECKOUT ATTEMPT %s
================================================================================
Timestamp: %s
Task: %s
SKU: %s
Result: %s
`, emoji, result, time.Now().Format("2006-01-02 15:04:05"), taskEmail, sku, result)

	if orderID != "" {
		log += fmt.Sprintf("Order ID: %s\n", orderID)
	}

	if cancelReason != "" {
		log += fmt.Sprintf("\nCancel Reason: %s\n", cancelReason)
	}

	log += fmt.Sprintf("\nTotal Duration: %s\n", totalDuration)
	log += "================================================================================\n\n\n"

	instance.file.WriteString(log)
}

// LogRateLimit429 writes the actual Target error key and code from the first
// 429 response body in a DCO retry cycle to the checkout log. Called once per
// cycle (attempt==1 only) so the log is clean — subsequent retries on the same
// proxy return the same body and don't need to be repeated.
func LogRateLimit429(taskEmail, label, proxy, errorKey, errorCode string) {
	if instance == nil {
		return
	}
	instance.mu.Lock()
	defer instance.mu.Unlock()

	line := fmt.Sprintf("%s - ⏳ [%s] 429 RATE LIMIT  endpoint=%s  proxy=%s  errorKey=%s  errorCode=%s\n",
		time.Now().Format("2006-01-02 15:04:05"),
		taskEmail, label, proxy, errorKey, errorCode)
	instance.file.WriteString(line)
}

// LogProxyRotation logs when a proxy is switched during retries
func LogProxyRotation(taskEmail, oldProxy, newProxy, reason string) {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	log := fmt.Sprintf(`
================================================================================
🔄 PROXY ROTATION
================================================================================
Timestamp: %s
Task: %s
Old Proxy: %s
New Proxy: %s
Reason: %s
================================================================================

`, time.Now().Format("2006-01-02 15:04:05"), taskEmail, oldProxy, newProxy, reason)

	instance.file.WriteString(log)
}

// LogDetailedRequest logs comprehensive request information including all headers
func LogDetailedRequest(requestType string, method, url string, headers http.Header, body []byte, cookie *cookies.Cookie, shapeHeaders map[string]string) {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	// Build log string
	var logBuilder strings.Builder

	logBuilder.WriteString("\n" + strings.Repeat("=", 80) + "\n")
	logBuilder.WriteString(fmt.Sprintf("🔍 CHECKOUT REQUEST: %s\n", requestType))
	logBuilder.WriteString(strings.Repeat("=", 80) + "\n\n")

	// Request line
	logBuilder.WriteString(fmt.Sprintf("Method: %s\n", method))
	logBuilder.WriteString(fmt.Sprintf("URL:    %s\n\n", url))

	// Group headers by category
	shapeHeadersFound := make(map[string]string)
	standardHeaders := make(map[string]string)

	for key, values := range headers {
		value := strings.Join(values, ", ")
		lowerKey := strings.ToLower(key)
		if strings.HasPrefix(lowerKey, "x-gyjwza5z-") {
			shapeHeadersFound[key] = value
		} else {
			standardHeaders[key] = value
		}
	}

	// Log Shape headers first (most important)
	logBuilder.WriteString("[Shape Security Headers]\n")
	logBuilder.WriteString(strings.Repeat("-", 80) + "\n")
	if len(shapeHeadersFound) > 0 {
		for key, value := range shapeHeadersFound {
			displayValue := value
			if len(value) > 100 {
				displayValue = value[:100] + "... (truncated)"
			}
			logBuilder.WriteString(fmt.Sprintf("  %-20s: %s\n", key, displayValue))
		}
	} else {
		logBuilder.WriteString("  ⚠️  NO SHAPE HEADERS FOUND!\n")
	}
	logBuilder.WriteString("\n")

	// Log standard headers
	logBuilder.WriteString("[Standard Headers]\n")
	logBuilder.WriteString(strings.Repeat("-", 80) + "\n")
	for key, value := range standardHeaders {
		displayValue := value
		// Redact sensitive data
		if strings.ToLower(key) == "cookie" {
			if len(value) > 50 {
				displayValue = value[:50] + "... [REDACTED]"
			}
		} else if len(value) > 200 {
			displayValue = value[:200] + "... (truncated)"
		}
		logBuilder.WriteString(fmt.Sprintf("  %-20s: %s\n", key, displayValue))
	}
	logBuilder.WriteString("\n")

	// Cookie info
	if cookie != nil {
		logBuilder.WriteString("[Cookie Pool Info]\n")
		logBuilder.WriteString(strings.Repeat("-", 80) + "\n")
		logBuilder.WriteString(fmt.Sprintf("  Cookie ID:     %s\n", cookie.ID))
		logBuilder.WriteString(fmt.Sprintf("  Age:           %s\n", cookie.GetAge()))
		// Calculate TTL remaining
		ttlRemaining := time.Duration(cookie.Metadata.ExpiresAt-time.Now().UnixMilli()) * time.Millisecond
		logBuilder.WriteString(fmt.Sprintf("  TTL Remaining: %s\n", ttlRemaining))
		logBuilder.WriteString(fmt.Sprintf("  Usage Count:   %d\n", cookie.Metadata.UsageCount))
		if cookie.HasProxy() {
			logBuilder.WriteString(fmt.Sprintf("  Proxy:         %s\n", cookie.GetProxyURL()))
		} else {
			logBuilder.WriteString("  Proxy:         None\n")
		}
		if cookie.Metadata.BrowserProfile != "" {
			logBuilder.WriteString(fmt.Sprintf("  Browser:       %s\n", cookie.Metadata.BrowserProfile))
		}
		logBuilder.WriteString("\n")
	}

	// Request body
	if body != nil && len(body) > 0 {
		logBuilder.WriteString("Request Body:\n")
		logBuilder.WriteString(strings.Repeat("-", 80) + "\n")
		// Try to pretty print JSON
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, body, "", "  "); err == nil {
			logBuilder.WriteString(prettyJSON.String())
		} else {
			// Not JSON, print raw
			bodyStr := string(body)
			if len(bodyStr) > 1000 {
				logBuilder.WriteString(bodyStr[:1000] + "\n... (truncated)")
			} else {
				logBuilder.WriteString(bodyStr)
			}
		}
		logBuilder.WriteString("\n\n")
	} else {
		logBuilder.WriteString("Request Body: (empty)\n\n")
	}

	logBuilder.WriteString(strings.Repeat("=", 80) + "\n")

	instance.file.WriteString(logBuilder.String())
}

// LogDetailedResponse logs comprehensive response information for debugging
func LogDetailedResponse(statusCode int, headers http.Header, body []byte, duration time.Duration) {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	var logBuilder strings.Builder

	logBuilder.WriteString("\n" + strings.Repeat("=", 80) + "\n")
	logBuilder.WriteString("📥 RESPONSE\n")
	logBuilder.WriteString(strings.Repeat("=", 80) + "\n\n")

	logBuilder.WriteString(fmt.Sprintf("Status:        %s\n", formatStatus(statusCode)))
	logBuilder.WriteString(fmt.Sprintf("Response Time: %s\n\n", duration))

	// Response headers
	if len(headers) > 0 {
		logBuilder.WriteString("Response Headers:\n")
		logBuilder.WriteString(strings.Repeat("-", 80) + "\n")
		for key, values := range headers {
			value := strings.Join(values, ", ")
			if len(value) > 200 {
				value = value[:200] + "... (truncated)"
			}
			logBuilder.WriteString(fmt.Sprintf("  %-20s: %s\n", key, value))
		}
		logBuilder.WriteString("\n")
	}

	// Response body
	if body != nil && len(body) > 0 {
		logBuilder.WriteString("Response Body:\n")
		logBuilder.WriteString(strings.Repeat("-", 80) + "\n")
		// Try to pretty print JSON
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, body, "", "  "); err == nil {
			logBuilder.WriteString(prettyJSON.String())
		} else {
			// Not JSON, print raw
			bodyStr := string(body)
			if len(bodyStr) > 1000 {
				logBuilder.WriteString(bodyStr[:1000] + "\n... (truncated)")
			} else {
				logBuilder.WriteString(bodyStr)
			}
		}
		logBuilder.WriteString("\n")
	}

	logBuilder.WriteString("\n" + strings.Repeat("=", 80) + "\n\n")

	instance.file.WriteString(logBuilder.String())
}

// LogDebugCookies logs cookie debug information to the file
func LogDebugCookies(taskEmail string, context string, authCookies interface{}) {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	timestamp := time.Now().Format("2006-01-02 15:04:05")

	// Use type assertion to extract cookie details
	var logMessage string
	switch v := authCookies.(type) {
	case map[string]string:
		logMessage = fmt.Sprintf("%s - 🍪 [%s] %s\n", timestamp, taskEmail, context)
		logMessage += fmt.Sprintf("   accessToken:  %s...%s\n",
			safeTruncate(v["accessToken"], 20),
			safeSuffix(v["accessToken"], 20))
		logMessage += fmt.Sprintf("   refreshToken: %s...%s\n",
			safeTruncate(v["refreshToken"], 20),
			safeSuffix(v["refreshToken"], 20))
		logMessage += fmt.Sprintf("   idToken:      %s...%s\n",
			safeTruncate(v["idToken"], 20),
			safeSuffix(v["idToken"], 20))
		logMessage += fmt.Sprintf("   visitorId:    %s\n", v["visitorId"])
	default:
		logMessage = fmt.Sprintf("%s - 🍪 [%s] %s: %v\n", timestamp, taskEmail, context, authCookies)
	}

	instance.file.WriteString(logMessage)
}

// safeTruncate returns the first maxLen characters of a string
func safeTruncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

// safeSuffix returns the last maxLen characters of a string
func safeSuffix(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[len(s)-maxLen:]
}

// LogEvent writes a plain timestamped message to the checkout log file.
// Used for post-checkout flows (address redirect, etc.) that aren't tied to a specific attempt.
func LogEvent(format string, args ...interface{}) {
	if instance == nil {
		return
	}
	instance.mu.Lock()
	defer instance.mu.Unlock()
	msg := fmt.Sprintf(format, args...)
	instance.file.WriteString(fmt.Sprintf("%s - %s\n", time.Now().Format("2006-01-02 15:04:05"), msg))
}

// Close closes the log file
func Close() {
	if instance == nil {
		return
	}

	instance.mu.Lock()
	defer instance.mu.Unlock()

	if instance.file != nil {
		footer := fmt.Sprintf(`================================================================================
SESSION END
================================================================================
Session End: %s
Total Session Duration: %.1fs
================================================================================
`, time.Now().Format("2006-01-02 15:04:05"), time.Since(instance.startTime).Seconds())

		instance.file.WriteString(footer)
		instance.file.Close()
	}
}
