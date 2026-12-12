package logger

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"eclipse-gui/internal/cookies"
)

// OTPLogger provides thread-safe file logging for the OTP login flow
type OTPLogger struct {
	file      *os.File
	mu        sync.Mutex
	startTime time.Time
}

var (
	otpInstance *OTPLogger
	otpOnce    sync.Once
)

// InitOTPLogger initializes the global OTP logger singleton
func InitOTPLogger(dataDir string) error {
	var initErr error
	otpOnce.Do(func() {
		logsDir := filepath.Join(dataDir, "logs", "otp")
		if err := os.MkdirAll(logsDir, 0755); err != nil {
			initErr = fmt.Errorf("failed to create OTP logs directory: %w", err)
			return
		}

		timestamp := time.Now().Format("20060102_150405")
		logPath := filepath.Join(logsDir, fmt.Sprintf("otp_login_%s.log", timestamp))

		file, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			initErr = fmt.Errorf("failed to create OTP log file: %w", err)
			return
		}

		otpInstance = &OTPLogger{
			file:      file,
			startTime: time.Now(),
		}

		header := fmt.Sprintf(`================================================================================
OTP LOGIN LOG
================================================================================
Log File: %s
Session Start: %s
================================================================================

`, logPath, time.Now().Format("2006-01-02 15:04:05"))
		otpInstance.file.WriteString(header)
	})

	return initErr
}

// OTPLog writes a timestamped line to the OTP log file
func OTPLog(format string, args ...interface{}) {
	if otpInstance == nil {
		return
	}

	otpInstance.mu.Lock()
	defer otpInstance.mu.Unlock()

	line := fmt.Sprintf(format, args...)
	timestamp := time.Now().Format("2006-01-02 15:04:05")
	otpInstance.file.WriteString(fmt.Sprintf("[%s] %s\n", timestamp, line))
}

// OTPLogSessionStart writes a session header for a new OTP login attempt
func OTPLogSessionStart(email, cookieID, maskedProxy string, shapeCount, headerSetCount int, hasFingerprint bool) {
	if otpInstance == nil {
		return
	}

	otpInstance.mu.Lock()
	defer otpInstance.mu.Unlock()

	log := fmt.Sprintf(`
================================================================================
OTP LOGIN SESSION — %s
================================================================================
Started: %s
Cookie ID: %s
Proxy: %s
Shape headers: %d | Header sets: %d | Fingerprint: %v
================================================================================

`, email, time.Now().Format("2006-01-02 15:04:05"), cookieID, maskedProxy,
		shapeCount, headerSetCount, hasFingerprint)

	otpInstance.file.WriteString(log)
}

// OTPLogRequest logs full request details including headers in wire order
func OTPLogRequest(step string, method string, urlStr string, headers map[string]string, headerOrder []string, body []byte) {
	if otpInstance == nil {
		return
	}

	otpInstance.mu.Lock()
	defer otpInstance.mu.Unlock()

	var b strings.Builder

	b.WriteString(fmt.Sprintf("[%s] %s (%s)\n\n", time.Now().Format("2006-01-02 15:04:05"), step, method))
	b.WriteString(">> REQUEST\n")
	b.WriteString(fmt.Sprintf("   Method: %s\n", method))
	b.WriteString(fmt.Sprintf("   URL: %s\n", urlStr))

	// Log headers in wire order if provided, otherwise iterate map
	b.WriteString("   Headers (wire order):\n")
	if len(headerOrder) > 0 {
		for _, k := range headerOrder {
			if v, ok := headers[k]; ok {
				b.WriteString(fmt.Sprintf("     %s: %s\n", k, v))
			} else {
				// Try case-insensitive match
				for hk, hv := range headers {
					if strings.EqualFold(hk, k) {
						b.WriteString(fmt.Sprintf("     %s: %s\n", hk, hv))
						break
					}
				}
			}
		}
	} else {
		for k, v := range headers {
			b.WriteString(fmt.Sprintf("     %s: %s\n", k, v))
		}
	}

	// Log body
	if len(body) > 0 {
		b.WriteString("   Body:\n")
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, body, "   ", "  "); err == nil {
			b.WriteString("   ")
			b.WriteString(prettyJSON.String())
		} else {
			b.WriteString("   ")
			b.WriteString(string(body))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n")
	otpInstance.file.WriteString(b.String())
}

// OTPLogResponse logs full response details
func OTPLogResponse(step string, statusCode int, headers map[string][]string, body []byte, duration time.Duration) {
	if otpInstance == nil {
		return
	}

	otpInstance.mu.Lock()
	defer otpInstance.mu.Unlock()

	var b strings.Builder

	b.WriteString(fmt.Sprintf("<< RESPONSE (%dms)\n", duration.Milliseconds()))
	b.WriteString(fmt.Sprintf("   Status: %d\n", statusCode))

	// Log response headers
	if len(headers) > 0 {
		b.WriteString("   Headers:\n")
		for k, vals := range headers {
			b.WriteString(fmt.Sprintf("     %s: %s\n", k, strings.Join(vals, ", ")))
		}
	}

	// Log full response body (no truncation for file)
	if len(body) > 0 {
		b.WriteString("   Body:\n")
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, body, "   ", "  "); err == nil {
			b.WriteString("   ")
			b.WriteString(prettyJSON.String())
		} else {
			b.WriteString("   ")
			b.WriteString(string(body))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(strings.Repeat("-", 80))
	b.WriteString("\n\n")

	otpInstance.file.WriteString(b.String())
}

// OTPLogCookies logs cookie state for debugging
func OTPLogCookies(context string, cookieItems []cookies.CookieItem) {
	if otpInstance == nil {
		return
	}

	otpInstance.mu.Lock()
	defer otpInstance.mu.Unlock()

	var b strings.Builder
	timestamp := time.Now().Format("2006-01-02 15:04:05")
	b.WriteString(fmt.Sprintf("[%s] Cookies — %s (%d cookies)\n", timestamp, context, len(cookieItems)))
	for _, c := range cookieItems {
		preview := c.Value
		if len(preview) > 60 {
			preview = preview[:60] + "..."
		}
		b.WriteString(fmt.Sprintf("   %s (%s): %s\n", c.Name, c.Domain, preview))
	}
	b.WriteString("\n")

	otpInstance.file.WriteString(b.String())
}

// OTPLogShapeHeaders logs shape header details for a step
func OTPLogShapeHeaders(step string, headers map[string]string) {
	if otpInstance == nil {
		return
	}

	otpInstance.mu.Lock()
	defer otpInstance.mu.Unlock()

	var b strings.Builder
	timestamp := time.Now().Format("2006-01-02 15:04:05")
	b.WriteString(fmt.Sprintf("[%s] Shape Headers — %s\n", timestamp, step))
	for k, v := range headers {
		b.WriteString(fmt.Sprintf("   %s: %s\n", k, v))
	}
	b.WriteString("\n")

	otpInstance.file.WriteString(b.String())
}

// CloseOTPLogger closes the OTP log file
func CloseOTPLogger() {
	if otpInstance == nil {
		return
	}

	otpInstance.mu.Lock()
	defer otpInstance.mu.Unlock()

	if otpInstance.file != nil {
		footer := fmt.Sprintf(`================================================================================
OTP LOG SESSION END
================================================================================
Session End: %s
Total Session Duration: %.1fs
================================================================================
`, time.Now().Format("2006-01-02 15:04:05"), time.Since(otpInstance.startTime).Seconds())

		otpInstance.file.WriteString(footer)
		otpInstance.file.Close()
	}
}
