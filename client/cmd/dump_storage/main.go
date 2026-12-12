package main

// SHAPE RESEARCH ONLY — DO NOT COMMIT
// Dumps localStorage/sessionStorage from Target login page
// to find where x-application-mouse-tool-key is stored

import (
	"fmt"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/stealth"
)

func main() {
	l := launcher.New().
		Bin(`C:\Users\zarak\AppData\Local\Aloha Mobile\Aloha\Application\aloha.exe`).
		Headless(false).
		Set("disable-blink-features", "AutomationControlled").
		Delete("enable-automation")

	controlURL, _ := l.Launch()
	browser := rod.New().ControlURL(controlURL)
	browser.Connect()
	defer browser.Close()

	page := stealth.MustPage(browser)

	// Clean tabs
	time.Sleep(2 * time.Second)
	pages, _ := browser.Pages()
	for _, p := range pages {
		if p.TargetID != page.TargetID {
			func() { defer func() { recover() }(); p.Close() }()
		}
	}

	page.Navigate("https://www.target.com")
	time.Sleep(8 * time.Second)

	page.Navigate("https://www.target.com/login?client_id=ecom-web-1.0.0&ui_namespace=ui-default&back_button_action=browser&keep_me_signed_in=true&kmsi_default=false&actions=create_session_request_username&signin_amr=true")
	time.Sleep(10 * time.Second)

	// Dump localStorage
	result, _ := page.Eval(`() => {
		var data = {};
		for (var i = 0; i < localStorage.length; i++) {
			var key = localStorage.key(i);
			var val = localStorage.getItem(key);
			data[key] = val.length > 200 ? val.substring(0, 200) + "..." : val;
		}
		return JSON.stringify(data);
	}`)
	fmt.Println("=== localStorage ===")
	if result != nil {
		fmt.Println(result.Value.String())
	}

	// Dump sessionStorage
	result2, _ := page.Eval(`() => {
		var data = {};
		for (var i = 0; i < sessionStorage.length; i++) {
			var key = sessionStorage.key(i);
			var val = sessionStorage.getItem(key);
			data[key] = val.length > 200 ? val.substring(0, 200) + "..." : val;
		}
		return JSON.stringify(data);
	}`)
	fmt.Println("\n=== sessionStorage ===")
	if result2 != nil {
		fmt.Println(result2.Value.String())
	}

	// Search for 128-char base64 strings that could be the mouse-tool-key
	result3, _ := page.Eval(`() => {
		var found = [];
		// localStorage
		for (var i = 0; i < localStorage.length; i++) {
			var k = localStorage.key(i);
			var v = localStorage.getItem(k);
			if (v && v.length >= 100 && v.length <= 150 && /^[A-Za-z0-9_-]+$/.test(v)) {
				found.push({source: "localStorage", key: k, value: v, length: v.length});
			}
		}
		// sessionStorage
		for (var i = 0; i < sessionStorage.length; i++) {
			var k = sessionStorage.key(i);
			var v = sessionStorage.getItem(k);
			if (v && v.length >= 100 && v.length <= 150 && /^[A-Za-z0-9_-]+$/.test(v)) {
				found.push({source: "sessionStorage", key: k, value: v, length: v.length});
			}
		}
		return JSON.stringify(found);
	}`)
	fmt.Println("\n=== Potential mouse-tool-key candidates ===")
	if result3 != nil {
		fmt.Println(result3.Value.String())
	}

	// Also check IndexedDB
	result4, _ := page.Eval(`() => {
		return new Promise((resolve) => {
			var dbs = [];
			var req = indexedDB.databases ? indexedDB.databases() : null;
			if (req) {
				req.then(function(databases) {
					resolve(JSON.stringify(databases.map(function(db) { return db.name; })));
				}).catch(function() { resolve("[]"); });
			} else {
				resolve("no indexedDB.databases()");
			}
		});
	}`)
	fmt.Println("\n=== IndexedDB databases ===")
	if result4 != nil {
		fmt.Println(result4.Value.String())
	}
}
