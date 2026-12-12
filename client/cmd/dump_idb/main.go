package main

// SHAPE RESEARCH ONLY — DO NOT COMMIT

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
		Headless(false).Set("disable-blink-features", "AutomationControlled").Delete("enable-automation")
	controlURL, _ := l.Launch()
	browser := rod.New().ControlURL(controlURL)
	browser.Connect()
	defer browser.Close()
	page := stealth.MustPage(browser)
	time.Sleep(2 * time.Second)
	pages, _ := browser.Pages()
	for _, p := range pages {
		if p.TargetID != page.TargetID {
			func() { defer func() { recover() }(); p.Close() }()
		}
	}
	page.Navigate("https://www.target.com/login?client_id=ecom-web-1.0.0&ui_namespace=ui-default&back_button_action=browser&keep_me_signed_in=true&kmsi_default=false&actions=create_session_request_username&signin_amr=true")
	time.Sleep(12 * time.Second)

	// Dump IndexedDB 'tgt' database
	result, _ := page.Eval(`() => {
		return new Promise((resolve) => {
			var req = indexedDB.open("tgt");
			req.onsuccess = function(e) {
				var db = e.target.result;
				var storeNames = Array.from(db.objectStoreNames);
				var data = {stores: storeNames, contents: {}};
				var remaining = storeNames.length;
				if (remaining === 0) { resolve(JSON.stringify(data)); return; }
				storeNames.forEach(function(name) {
					var tx = db.transaction(name, "readonly");
					var store = tx.objectStore(name);
					var getAll = store.getAll();
					var getAllKeys = store.getAllKeys();
					getAll.onsuccess = function() {
						getAllKeys.onsuccess = function() {
							var items = {};
							for (var i = 0; i < getAllKeys.result.length; i++) {
								var k = String(getAllKeys.result[i]);
								var v = getAll.result[i];
								if (typeof v === "string" && v.length > 200) v = v.substring(0,200) + "...";
								else if (typeof v === "object") v = JSON.stringify(v).substring(0,300);
								items[k] = v;
							}
							data.contents[name] = items;
							remaining--;
							if (remaining === 0) resolve(JSON.stringify(data));
						};
					};
				});
			};
			req.onerror = function() { resolve("error opening tgt"); };
		});
	}`)

	fmt.Println("=== IndexedDB 'tgt' ===")
	if result != nil {
		s := result.Value.String()
		if len(s) > 5000 {
			s = s[:5000] + "..."
		}
		fmt.Println(s)
	}
}
