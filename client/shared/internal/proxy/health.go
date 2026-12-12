package proxy

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const (
	// TEST_TCIN is a known-good product that should always return 200 OK
	TEST_TCIN = "10805587"
)

var (
	// ErrProxyBlocked indicates the proxy is blocked by Target
	ErrProxyBlocked = errors.New("proxy blocked by Target")
)

// TestProxyHealth checks if a proxy is working by testing with known-good TCIN
func TestProxyHealth(proxy *Proxy, apiURL string) error {
	// Build test URL with known-good TCIN
	testURL := buildTestURL(apiURL)

	// Create HTTP client with proxy
	proxyURL, err := url.Parse(proxy.FormatURL())
	if err != nil {
		return fmt.Errorf("invalid proxy URL: %w", err)
	}

	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
	}

	// Make test request
	req, err := http.NewRequest("GET", testURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create test request: %w", err)
	}

	// Add minimal headers
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := client.Do(req)
	if err != nil {
		return ErrProxyBlocked
	}
	defer resp.Body.Close()

	// Read and discard body
	io.Copy(io.Discard, resp.Body)

	// Check status code
	if resp.StatusCode == 404 || resp.StatusCode >= 500 {
		return ErrProxyBlocked
	}

	if resp.StatusCode != 200 {
		return fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	return nil
}

// buildTestURL constructs the API URL for health check
func buildTestURL(baseURL string) string {
	// Replace TCIN placeholder with test TCIN
	// This assumes the URL has a TCIN parameter that can be replaced
	return fmt.Sprintf("%s&tcin=%s", baseURL, TEST_TCIN)
}
