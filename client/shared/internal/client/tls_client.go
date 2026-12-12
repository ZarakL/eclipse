package client

import (
	"fmt"
	"io"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

// TargetClient wraps the tls-client for Target API requests
type TargetClient struct {
	client  tls_client.HttpClient
	proxy   string
	headers map[string]string
}

// NewTargetClient creates a new Target API client with TLS fingerprinting
func NewTargetClient(proxyURL string, headers map[string]string) (*TargetClient, error) {
	// Create TLS client with Chrome 120 profile
	jar := tls_client.NewCookieJar()

	options := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(30),
		tls_client.WithClientProfile(profiles.Chrome_120),
		tls_client.WithNotFollowRedirects(),
		tls_client.WithCookieJar(jar),
	}

	// Add proxy if provided
	if proxyURL != "" {
		options = append(options, tls_client.WithProxyUrl(proxyURL))
	}

	client, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), options...)
	if err != nil {
		return nil, fmt.Errorf("failed to create TLS client: %w", err)
	}

	return &TargetClient{
		client:  client,
		proxy:   proxyURL,
		headers: headers,
	}, nil
}

// Get makes a GET request with configured headers
func (tc *TargetClient) Get(url string) (*Response, error) {
	start := time.Now()

	// Create request
	req, err := fhttp.NewRequest("GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Set headers
	for key, value := range tc.headers {
		req.Header.Set(key, value)
	}

	// Make request
	resp, err := tc.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}

	// Read body
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	return &Response{
		StatusCode: resp.StatusCode,
		Status:     resp.Status,
		Headers:    resp.Header,
		Body:       body,
		Duration:   time.Since(start),
	}, nil
}

// Response wraps HTTP response data
type Response struct {
	StatusCode int
	Status     string
	Headers    map[string][]string
	Body       []byte
	Duration   time.Duration
}

// Close is a no-op for compatibility
func (tc *TargetClient) Close() error {
	// tls-client doesn't have explicit close
	return nil
}
