//go:build ignore
// +build ignore

// Probe CC engine to find what URL/method combinations it can compute for.
// Run: go run ./cmd/test-otp-reset/probe.go --cc-key <key>
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"eclipse-gui/internal/checkout"
)

func main() {
	ccKey := flag.String("cc-key", "", "CC API key")
	proxy := flag.String("proxy", "localhost", "proxy")
	flag.Parse()
	if *ccKey == "" {
		fmt.Fprintln(os.Stderr, "--cc-key required")
		os.Exit(2)
	}

	seed, err := checkout.FetchSeedData(nil, *proxy, "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/135.0.0.0 Safari/537.36")
	if err != nil {
		fmt.Fprintf(os.Stderr, "fetch seed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("seed fetched (len=%d)\n", len(seed.SeedContent))

	cases := []struct {
		name   string
		url    string
		method string
	}{
		{"baseline_v1_preauth_POST", "https://gsp.target.com/gsp/authentications/v1/passwordless_preauthentications", "POST"},
		{"baseline_v1_secure_verify_POST", "https://gsp.target.com/gsp/authentications/v1/secure_code_verifications", "POST"},
		{"target_v2_reset_PUT", "https://gsp.target.com/gsp/authentications/v2/reset_password", "PUT"},
		{"target_v2_reset_POST", "https://gsp.target.com/gsp/authentications/v2/reset_password", "POST"},
		{"target_v1_reset_PUT", "https://gsp.target.com/gsp/authentications/v1/reset_password", "PUT"},
		{"target_v1_reset_POST", "https://gsp.target.com/gsp/authentications/v1/reset_password", "POST"},
		{"target_v2_without_protocol_PUT", "gsp.target.com/gsp/authentications/v2/reset_password", "PUT"},
	}

	for _, c := range cases {
		fmt.Printf("\n=== %s: %s %s ===\n", c.name, c.method, c.url)
		start := time.Now()
		err := probeCC(*ccKey, *proxy, seed, c.url, c.method)
		elapsed := time.Since(start)
		if err != nil {
			fmt.Printf("FAIL (%.1fs): %v\n", elapsed.Seconds(), err)
		} else {
			fmt.Printf("OK (%.1fs)\n", elapsed.Seconds())
		}
	}
}

func probeCC(key, proxyStr string, seed *checkout.SeedData, targetURL, method string) error {
	payload := map[string]interface{}{
		"token":        key,
		"uri":          "https://www.target.com/login?client_id=ecom-web-1.0.0&ui_namespace=ui-default&back_button_action=browser&keep_me_signed_in=true&kmsi_default=false&actions=create_session_signin&signin_amr=true",
		"jsurl":        "https://assets.targetimg1.com/ssx/ssx.mod.js?async",
		"jscontent":    seed.JSContent,
		"seed_url":     seed.SeedURL,
		"seed_content": seed.SeedContent,
		"header_key":   "gyjwza5z",
		"payload": map[string]string{
			"url":    targetURL,
			"method": method,
		},
		"proxy":      proxyStr,
		"user_agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/135.0.0.0 Safari/537.36",
	}
	jsonBody, _ := json.Marshal(payload)

	req, _ := http.NewRequest("POST", "http://api.clearcaptcha.com/captcha/shape", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	var parsed struct {
		Code int                    `json:"code"`
		Msg  string                 `json:"msg"`
		Data map[string]interface{} `json:"data"`
	}
	_ = json.Unmarshal(raw, &parsed)
	if parsed.Code != 200 {
		return fmt.Errorf("code=%d msg=%s", parsed.Code, parsed.Msg)
	}
	// count shape headers
	count := 0
	for k, v := range parsed.Data {
		if _, ok := v.(string); ok {
			if strings.HasPrefix(strings.ToLower(k), "gyjwza") || strings.HasPrefix(strings.ToLower(k), "x-gyjwza") {
				count++
			}
		}
	}
	fmt.Printf("  shape headers returned: %d\n", count)
	return nil
}
