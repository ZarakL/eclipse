package checkout

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	ClearCaptchaAPIURL = "http://api.clearcaptcha.com/captcha/shape_cheap"
	ShapeV2Script      = "https://assets.targetimg1.com/ssx/ssx.mod.js?async"
	ShapeV2Request     = "https://carts.target.com/web_checkouts/v1/cart_items?field_groups=CART%2CCART_ITEMS%2CSUMMARY&key=YOUR_API_KEY_HERE"
	DefaultTimeout     = 30
	DefaultUA          = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/135.0.0.0 Safari/537.36"
)

// ShapeAPIResult holds the rich result from a ClearCaptcha Shape API call.
type ShapeAPIResult struct {
	ShapeHeaders   map[string]string      // x-gyjwza5z-* headers (lowercase keys)
	DeviceInfo     map[string]interface{} // parsed device_info JSON from ClearCaptcha
	BrowserHeaders map[string]string      // user-agent, sec-ch-ua-*, accept-language
}

type ShapeAPIConfig struct {
	APIKey     string
	UserAgent  string
	Timeout    int
	ProductURL string // Target page URL for Shape challenge context (uri field)
	RequestURL string // API endpoint to protect (defaults to ShapeV2Request)
	Title      string // Page title matching the context URL; defaults to ATC homepage title
}

// ClearCaptcha shape_cheap request payload
type clearCaptchaRequest struct {
	Token     string              `json:"token"`
	URI       string              `json:"uri"`
	JSUrl     string              `json:"jsurl"`
	Proxy     string              `json:"proxy"`
	Title     string              `json:"title"`
	UserAgent string              `json:"user_agent,omitempty"`
	Payload   clearCaptchaPayload `json:"payload"`
}

type clearCaptchaPayload struct {
	URL    string `json:"url"`
	Method string `json:"method"`
}

// ClearCaptcha response — Data is map[string]interface{} because
// it contains both string shape headers AND a nested "headers" object.
type clearCaptchaResponse struct {
	Code int                    `json:"code"`
	Msg  string                 `json:"msg"`
	Data map[string]interface{} `json:"data"`
}

// GetShapeHeaders calls ClearCaptcha API to get Shape headers (with retries).
// Returns a ShapeAPIResult containing shape headers, device info, and browser headers.
// Respects ctx cancellation between retries and within each HTTP call.
func GetShapeHeaders(ctx context.Context, config ShapeAPIConfig, proxy string, maxRetries int) (*ShapeAPIResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var lastErr error

	for attempt := 1; attempt <= maxRetries; attempt++ {
		select {
		case <-ctx.Done():
			logAPICost(config.APIKey, false)
			return nil, ctx.Err()
		default:
		}

		result, err := callShapeAPI(ctx, config, proxy)
		if err == nil {
			logAPICost(config.APIKey, true)
			return result, nil
		}

		lastErr = err
		// Suppress the noisy retry log when the context was cancelled — that's
		// a clean shutdown signal (api_harvester Stop, login cancel, etc.), not
		// a real CC failure worth surfacing. The caller will see ctx.Err()
		// after the loop exits and handle it appropriately.
		if attempt < maxRetries && ctx.Err() == nil {
			fmt.Printf("[Shape API] attempt %d/%d failed: %v (retrying...)\n", attempt, maxRetries, err)
		}
	}

	logAPICost(config.APIKey, false)
	return nil, fmt.Errorf("shape API failed after %d attempts: %w", maxRetries, lastErr)
}

// callShapeAPI makes a single ClearCaptcha shape_cheap API call and returns a rich result.
func callShapeAPI(ctx context.Context, config ShapeAPIConfig, proxy string) (*ShapeAPIResult, error) {
	targetURL := config.ProductURL
	if targetURL == "" {
		targetURL = "https://www.target.com/"
	}

	requestURL := config.RequestURL
	if requestURL == "" {
		requestURL = ShapeV2Request
	}

	ua := config.UserAgent
	if ua == "" {
		ua = DefaultUA
	}

	title := config.Title
	if title == "" {
		title = "Target : Expect More. Pay Less."
	}

	// shape_cheap uses user:pass@host:port; callers pass ip:port:user:pass
	ccProxy := proxy
	if parts := strings.SplitN(proxy, ":", 4); len(parts) == 4 {
		ccProxy = parts[2] + ":" + parts[3] + "@" + parts[0] + ":" + parts[1]
	}

	payload := clearCaptchaRequest{
		Token:     config.APIKey,
		URI:       targetURL,
		JSUrl:     ShapeV2Script,
		Proxy:     ccProxy,
		Title:     title,
		UserAgent: ua,
		Payload: clearCaptchaPayload{
			URL:    requestURL,
			Method: "POST",
		},
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", ClearCaptchaAPIURL, bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")

	timeout := config.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	client := &http.Client{Timeout: time.Duration(timeout+5) * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	var result clearCaptchaResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	if result.Code != 200 {
		return nil, fmt.Errorf("shape API error: %d - %s", result.Code, result.Msg)
	}

	if len(result.Data) == 0 {
		return nil, fmt.Errorf("no data in response")
	}

	// Parse the response: separate shape headers from the nested "headers" metadata
	shapeHeaders := make(map[string]string)
	browserHeaders := make(map[string]string)
	var deviceInfo map[string]interface{}

	for key, value := range result.Data {
		switch v := value.(type) {
		case string:
			// String values are shape headers — normalize the key
			headerKey := key
			if !strings.HasPrefix(strings.ToLower(headerKey), "x-") {
				headerKey = "x-" + headerKey
			}
			shapeHeaders[headerKey] = v

		case map[string]interface{}:
			// The "headers" key contains browser fingerprint metadata
			if key == "headers" {
				for hk, hv := range v {
					if hk == "device_info" {
						if diStr, ok := hv.(string); ok {
							var di map[string]interface{}
							if json.Unmarshal([]byte(diStr), &di) == nil {
								deviceInfo = di
							}
						}
					} else if strVal, ok := hv.(string); ok {
						browserHeaders[hk] = strVal
					}
				}
			}
		}
	}

	if len(shapeHeaders) == 0 {
		return nil, fmt.Errorf("no shape headers in response")
	}

	return &ShapeAPIResult{
		ShapeHeaders:   shapeHeaders,
		DeviceInfo:     deviceInfo,
		BrowserHeaders: browserHeaders,
	}, nil
}

// logAPICost appends API call to cost log
func logAPICost(_ string, success bool) {
	logDir := "logs"
	os.MkdirAll(logDir, 0755)

	logFile := filepath.Join(logDir, "shape_api_costs.txt")

	timestamp := time.Now().Format("2006-01-02 15:04:05")
	status := "SUCCESS"
	if !success {
		status = "FAILED"
	}

	line := fmt.Sprintf("%s | %s | Cost: $0.06\n", timestamp, status)

	f, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()

	f.WriteString(line)
}
