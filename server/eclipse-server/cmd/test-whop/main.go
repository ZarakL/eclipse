package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/joho/godotenv"
)

func main() {
	// Load .env from current directory (should be eclipse-server/)
	err := godotenv.Load(".env")
	if err != nil {
		fmt.Printf("⚠️  Warning: Could not load .env file: %v\n", err)
		fmt.Println("Trying to load WHOP_API_KEY from environment...\n")
	}

	apiKey := os.Getenv("WHOP_API_KEY")
	if apiKey == "" {
		fmt.Println("❌ Error: WHOP_API_KEY not found in environment or .env file")
		fmt.Println("\nPlease ensure:")
		fmt.Println("  1. The .env file exists at eclipse-server/.env")
		fmt.Println("  2. It contains: WHOP_API_KEY=your_key_here")
		fmt.Println("  3. Or set the environment variable: export WHOP_API_KEY=your_key_here")
		os.Exit(1)
	}

	if len(os.Args) < 2 {
		fmt.Println("Usage: go run main.go <license-key>")
		os.Exit(1)
	}

	licenseKey := os.Args[1]
	hardwareID := "test-hardware-id-12345"

	fmt.Println("============================================")
	fmt.Println("Whop API Tester")
	fmt.Println("============================================")
	fmt.Printf("License Key: %s\n", licenseKey[:15]+"...")
	fmt.Printf("Test Hardware ID: %s\n\n", hardwareID)

	// Test 1: GET request
	testGetMembership(apiKey, licenseKey, hardwareID)

	fmt.Println()

	// Test 2: POST request
	testValidateLicense(apiKey, licenseKey, hardwareID)
}

func testGetMembership(apiKey, licenseKey, hardwareID string) {
	fmt.Println("--------------------------------------------")
	fmt.Println("TEST 1: GET /memberships/{key} (Read-Only)")
	fmt.Println("--------------------------------------------")

	url := fmt.Sprintf("https://api.whop.com/api/v2/memberships/%s", licenseKey)
	fmt.Printf("URL: %s\n", url)
	fmt.Println("Method: GET")
	apiKeyPreview := apiKey
	if len(apiKey) > 7 {
		apiKeyPreview = apiKey[:7]
	}
	fmt.Printf("Authorization: Bearer %s***\n\n", apiKeyPreview)

	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", apiKey))

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Printf("❌ Error: %v\n", err)
		return
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	fmt.Println("Response:")
	fmt.Printf("  Status: %s\n", resp.Status)
	fmt.Println("  Headers:")
	fmt.Printf("    Content-Type: %s\n\n", resp.Header.Get("Content-Type"))

	// Pretty print JSON
	var prettyJSON bytes.Buffer
	json.Indent(&prettyJSON, body, "  ", "  ")
	fmt.Println("  Body:")
	fmt.Println(prettyJSON.String())

	// Parse and highlight metadata
	var membership map[string]interface{}
	json.Unmarshal(body, &membership)

	if metadata, ok := membership["metadata"]; ok {
		fmt.Println("\n  📝 Metadata field:")
		metaJSON, _ := json.MarshalIndent(metadata, "    ", "  ")
		fmt.Printf("    %s\n", string(metaJSON))

		if metaMap, ok := metadata.(map[string]interface{}); ok {
			if hwid, exists := metaMap["hardware_id"]; exists {
				fmt.Printf("    ✅ hardware_id exists: %v\n", hwid)
			} else {
				fmt.Println("    ⚠️  hardware_id NOT found in metadata")
			}
		} else if metadata == nil {
			fmt.Println("    ⚠️  metadata is NULL")
		}
	} else {
		fmt.Println("\n  ⚠️  No metadata field in response")
	}
}

func testValidateLicense(apiKey, licenseKey, hardwareID string) {
	fmt.Println("--------------------------------------------")
	fmt.Println("TEST 2: POST /validate_license (With Metadata)")
	fmt.Println("--------------------------------------------")

	url := fmt.Sprintf("https://api.whop.com/api/v2/memberships/%s/validate_license", licenseKey)
	fmt.Printf("URL: %s\n", url)
	fmt.Println("Method: POST")
	apiKeyPreview := apiKey
	if len(apiKey) > 7 {
		apiKeyPreview = apiKey[:7]
	}
	fmt.Printf("Authorization: Bearer %s***\n", apiKeyPreview)

	reqBody := map[string]interface{}{
		"metadata": map[string]string{
			"hardware_id": hardwareID,
		},
	}
	bodyJSON, _ := json.Marshal(reqBody)
	fmt.Printf("Body: %s\n\n", string(bodyJSON))

	req, _ := http.NewRequest("POST", url, bytes.NewBuffer(bodyJSON))
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", apiKey))
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Printf("❌ Error: %v\n", err)
		return
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	fmt.Println("Response:")
	fmt.Printf("  Status: %s\n", resp.Status)
	fmt.Println("  Headers:")
	fmt.Printf("    Content-Type: %s\n\n", resp.Header.Get("Content-Type"))

	// Pretty print JSON
	var prettyJSON bytes.Buffer
	json.Indent(&prettyJSON, body, "  ", "  ")
	fmt.Println("  Body:")
	fmt.Println(prettyJSON.String())

	// Parse and highlight metadata
	var membership map[string]interface{}
	json.Unmarshal(body, &membership)

	if metadata, ok := membership["metadata"]; ok {
		fmt.Println("\n  📝 Metadata field:")
		metaJSON, _ := json.MarshalIndent(metadata, "    ", "  ")
		fmt.Printf("    %s\n", string(metaJSON))

		if metaMap, ok := metadata.(map[string]interface{}); ok {
			if hwid, exists := metaMap["hardware_id"]; exists {
				fmt.Printf("    ✅ hardware_id exists: %v\n", hwid)
				if hwid == hardwareID {
					fmt.Println("    ✅ hardware_id MATCHES our test HWID")
				} else {
					fmt.Println("    ⚠️  hardware_id DOES NOT match our test HWID")
				}
			} else {
				fmt.Println("    ⚠️  hardware_id NOT found in metadata")
			}
		} else if metadata == nil {
			fmt.Println("    ⚠️  metadata is NULL")
		}
	} else {
		fmt.Println("\n  ⚠️  No metadata field in response")
	}

	fmt.Println("\n============================================")
}
