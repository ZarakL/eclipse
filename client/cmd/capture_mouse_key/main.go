package main

// SHAPE RESEARCH ONLY — DO NOT COMMIT
// Captures x-application-mouse-tool-key from the login page.
// Uses minimal browser interaction — just loads the login page and captures
// the key from the first GSP request.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	"github.com/go-rod/stealth"
)

func main() {
	fmt.Println("=== Mouse-Tool-Key Capture ===\n")

	l := launcher.New().
		Bin(`C:\Users\zarak\AppData\Local\Aloha Mobile\Aloha\Application\aloha.exe`).
		Headless(false).
		Set("disable-blink-features", "AutomationControlled").
		Delete("enable-automation").
		Set("disable-infobars")

	controlURL, _ := l.Launch()
	browser := rod.New().ControlURL(controlURL)
	browser.Connect()
	defer browser.Close()
	page := stealth.MustPage(browser)

	// Clean Aloha tabs
	time.Sleep(2 * time.Second)
	pages, _ := browser.Pages()
	for _, p := range pages {
		if p.TargetID != page.TargetID {
			func() { defer func() { recover() }(); p.Close() }()
		}
	}

	// Enable network monitoring BEFORE navigating
	proto.NetworkEnable{}.Call(page)

	var mouseToolKey string
	requestURLs := make(map[proto.NetworkRequestID]string)

	go page.EachEvent(
		func(e *proto.NetworkRequestWillBeSent) {
			requestURLs[e.RequestID] = e.Request.URL
		},
		func(e *proto.NetworkRequestWillBeSentExtraInfo) {
			if mouseToolKey != "" {
				return // Already captured
			}
			url := requestURLs[e.RequestID]
			if !strings.Contains(url, "gsp.target.com") {
				return
			}

			for k, v := range e.Headers {
				ks := strings.ToLower(fmt.Sprintf("%v", k))
				if ks == "x-application-mouse-tool-key" {
					mouseToolKey = fmt.Sprintf("%v", v)
					fmt.Printf("[CAPTURED] mouse-tool-key from %s\n", url[:min(80, len(url))])
					fmt.Printf("  Value: %s\n", mouseToolKey)
					fmt.Printf("  Length: %d\n", len(mouseToolKey))
				}
			}
		},
	)()

	// Navigate to homepage first
	fmt.Println("Navigating to Target homepage...")
	page.Navigate("https://www.target.com")
	time.Sleep(8 * time.Second)

	// Navigate to login page — this triggers session_validations which carries the key
	fmt.Println("Navigating to login page...")
	page.Navigate("https://www.target.com/login?client_id=ecom-web-1.0.0&ui_namespace=ui-default&back_button_action=browser&keep_me_signed_in=true&kmsi_default=false&actions=create_session_request_username&signin_amr=true")
	time.Sleep(15 * time.Second)

	if mouseToolKey != "" {
		fmt.Printf("\n=== SUCCESS ===\n")
		fmt.Printf("mouse-tool-key: %s\n", mouseToolKey)

		// Save it
		data := map[string]string{"x-application-mouse-tool-key": mouseToolKey}
		jsonData, _ := json.MarshalIndent(data, "", "  ")
		os.WriteFile("mouse_tool_key.json", jsonData, 0644)
		fmt.Println("Saved to mouse_tool_key.json")

		// Also save alongside the otp session data
		os.WriteFile("otp_session_mouse_key.json", jsonData, 0644)
	} else {
		fmt.Println("\nFAILED to capture mouse-tool-key")
		fmt.Println("The key may not be generated on fresh browser profiles.")
		fmt.Println("Try navigating manually to see if GSP requests appear.")
	}

	browser.Close()
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
