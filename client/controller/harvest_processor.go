package controller

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"eclipse-gui/internal/cookies"
)

// shape3OwnedCookieNames mirrors worker.shapeOwnedCookieNames — cookies that
// are bound to the Shape JS session and must be overlaid onto the account jar.
var shape3OwnedCookieNames = map[string]bool{
	"3YCzT93n":      true,
	"TealeafAkaSid": true,
	"ak_bmsc":       true,
	"bm_sv":         true,
	"bm_sz":         true,
	"_abck":         true,
}

// HarvestFileData represents the JSON structure from harvesters
type HarvestFileData struct {
	ID                  string                     `json:"id"`
	Fingerprint         map[string]interface{}     `json:"fingerprint"`
	Proxy               interface{}                `json:"proxy"`
	ShapeData           map[string]interface{}     `json:"shapeData"`
	HeaderSets          []map[string]interface{}   `json:"headerSets"`
	DeviceInfo          map[string]interface{}     `json:"deviceInfo"`
	Cookies             []map[string]interface{}   `json:"cookies"`
	// Raw Cookie header from the intercepted ATC POST (shape3 only).
	// Shape-owned cookies are extracted from this string for the overlay —
	// same source the working standalone test (eclipse_helpers.py) used.
	RequestCookieHeader string                     `json:"requestCookieHeader"`
	Metadata            struct {
		CreatedAt      int64  `json:"createdAt"`
		ExpiresAt      int64  `json:"expiresAt"`
		Source         string `json:"source"`
		HarvesterID    int    `json:"harvesterID"`
		ProxyUsed      string `json:"proxyUsed"`
		BrowserProfile string `json:"browserProfile"`
	} `json:"metadata"`
	Browser string `json:"browser"`
}

// startHarvestFileWatcher starts monitoring for new harvest files in the given directory
func (gm *GUIManager) startHarvestFileWatcher(watchDir string) {
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				gm.processHarvestFiles(watchDir)
			case <-gm.watchdogStopChan:
				fmt.Println("🛑 Harvest file watcher stopped")
				return
			}
		}
	}()

	fmt.Printf("👁️ Harvest file watcher started (watching: %s)\n", watchDir)
}

// processHarvestFiles scans temp directory for new harvest files
func (gm *GUIManager) processHarvestFiles(tempDir string) {
	files, err := os.ReadDir(tempDir)
	if err != nil {
		// Directory might not exist yet
		return
	}

	for _, file := range files {
		if file.IsDir() {
			continue
		}

		// Only process harvest files (ATC: harvest_h*, Login: login_h*, Shape2: shape2_h*, Shape3: shape3_h*, LoginShape: loginshape_h*)
		isHarvest := strings.HasPrefix(file.Name(), "harvest_h") && strings.HasSuffix(file.Name(), ".json")
		isLogin := strings.HasPrefix(file.Name(), "login_h") && strings.HasSuffix(file.Name(), ".json")
		isShape2 := strings.HasPrefix(file.Name(), "shape2_h") && strings.HasSuffix(file.Name(), ".json")
		isShape3 := strings.HasPrefix(file.Name(), "shape3_h") && strings.HasSuffix(file.Name(), ".json")
		isLoginShape := strings.HasPrefix(file.Name(), "loginshape_h") && strings.HasSuffix(file.Name(), ".json")
		if !isHarvest && !isLogin && !isShape2 && !isShape3 && !isLoginShape {
			continue
		}

		filePath := filepath.Join(tempDir, file.Name())
		if isLoginShape {
			if err := gm.importLoginShapeFile(filePath); err != nil {
				fmt.Printf("⚠️ Failed to import login shape %s: %v\n", file.Name(), err)
			}
			continue
		}
		if err := gm.importHarvestFile(filePath); err != nil {
			fmt.Printf("⚠️ Failed to import %s: %v\n", file.Name(), err)
		}
	}
}

// importHarvestFile reads a harvest file and adds cookie to pool
func (gm *GUIManager) importHarvestFile(filePath string) error {
	// Read file
	data, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("read failed: %w", err)
	}

	// Parse JSON
	var harvestData HarvestFileData
	if err := json.Unmarshal(data, &harvestData); err != nil {
		return fmt.Errorf("parse failed: %w", err)
	}

	// Parse proxy information from harvest data
	var proxyData *cookies.ProxyData
	if harvestData.Proxy != nil {
		// Try to parse proxy from interface{} (could be map or struct)
		if proxyMap, ok := harvestData.Proxy.(map[string]interface{}); ok {
			proxyData = &cookies.ProxyData{}
			if host, ok := proxyMap["host"].(string); ok {
				proxyData.Host = host
			}
			if port, ok := proxyMap["port"].(string); ok {
				proxyData.Port = port
			}
			if username, ok := proxyMap["username"].(string); ok {
				proxyData.Username = username
			}
			if password, ok := proxyMap["password"].(string); ok {
				proxyData.Password = password
			}
		}
	}

	// Parse fingerprint data from harvest file
	var fingerprintData *cookies.FingerprintData
	if harvestData.Fingerprint != nil {
		fingerprintData = &cookies.FingerprintData{}

		// Extract user_agent
		if ua, ok := harvestData.Fingerprint["user_agent"].(string); ok {
			fingerprintData.UserAgent = ua
		}

		// Extract headers map
		if headers, ok := harvestData.Fingerprint["headers"].(map[string]interface{}); ok {
			fingerprintData.Headers = make(map[string]string)
			for k, v := range headers {
				if strVal, ok := v.(string); ok {
					fingerprintData.Headers[k] = strVal
				}
			}
		}

		// Extract navigator data
		if nav, ok := harvestData.Fingerprint["navigator"].(map[string]interface{}); ok {
			if platform, ok := nav["platform"].(string); ok {
				fingerprintData.Navigator.Platform = platform
			}
			if lang, ok := nav["language"].(string); ok {
				fingerprintData.Navigator.Language = lang
			}
		}

		// Extract screen data
		if screen, ok := harvestData.Fingerprint["screen"].(map[string]interface{}); ok {
			if w, ok := screen["width"].(float64); ok {
				fingerprintData.Screen.Width = int(w)
			}
			if h, ok := screen["height"].(float64); ok {
				fingerprintData.Screen.Height = int(h)
			}
		}
	}

	// Parse header sets (multiple shape header captures for per-step replay)
	var headerSets []map[string]string
	if len(harvestData.HeaderSets) > 0 {
		for _, set := range harvestData.HeaderSets {
			strSet := make(map[string]string)
			for k, v := range set {
				if s, ok := v.(string); ok {
					strSet[k] = s
				}
			}
			if len(strSet) > 0 {
				headerSets = append(headerSets, strSet)
			}
		}
		fmt.Printf("   Parsed %d header sets from harvest %s\n", len(headerSets), harvestData.ID)
	}

	// Convert to Cookie struct
	cookie := &cookies.Cookie{
		ID:                 harvestData.ID,
		ShapeData:          harvestData.ShapeData,
		HeaderSets:         headerSets,
		CapturedDeviceInfo: harvestData.DeviceInfo,
		Proxy:              proxyData,       // Store proxy information with cookie
		Fingerprint:        fingerprintData, // Store fingerprint data for header consistency
		Metadata: cookies.CookieMetadata{
			CreatedAt:      harvestData.Metadata.CreatedAt,
			ExpiresAt:      harvestData.Metadata.ExpiresAt,
			QualityScore:   1.0, // Default quality for fresh cookies
			UsageCount:     0,
			Source:         harvestData.Metadata.Source,
			BrowserProfile: harvestData.Browser,
			IsActive:       true,
		},
	}

	// Parse shape-owned cookies from the raw request Cookie header (shape3 only).
	// This is the exact Cookie string Camoufox sent with the intercepted ATC POST —
	// Shape JS bound its tokens to these values, so the overlay must use them.
	// Takes priority over Cookies[] (browser jar snapshot) for shape-owned names.
	if harvestData.RequestCookieHeader != "" {
		for _, tok := range strings.Split(harvestData.RequestCookieHeader, ";") {
			tok = strings.TrimSpace(tok)
			idx := strings.IndexByte(tok, '=')
			if idx < 0 {
				continue
			}
			name := strings.TrimSpace(tok[:idx])
			value := strings.TrimSpace(tok[idx+1:])
			if shape3OwnedCookieNames[name] && value != "" {
				cookie.Cookies = append(cookie.Cookies, cookies.CookieItem{
					Name:  name,
					Value: value,
				})
			}
		}
		if len(cookie.Cookies) > 0 {
			fmt.Printf("🍪 Parsed %d shape-owned cookies from request Cookie header for %s\n",
				len(cookie.Cookies), harvestData.ID)
		}
	}

	// Parse browser cookies from harvest (for session replay during OTP login)
	if len(harvestData.Cookies) > 0 {
		for _, c := range harvestData.Cookies {
			item := cookies.CookieItem{}
			if name, ok := c["name"].(string); ok {
				item.Name = name
			}
			if value, ok := c["value"].(string); ok {
				item.Value = value
			}
			if domain, ok := c["domain"].(string); ok {
				item.Domain = domain
			}
			if path, ok := c["path"].(string); ok {
				item.Path = path
			}
			if expires, ok := c["expires"].(float64); ok {
				item.Expires = int64(expires)
			}
			if httpOnly, ok := c["httpOnly"].(bool); ok {
				item.HttpOnly = httpOnly
			}
			if secure, ok := c["secure"].(bool); ok {
				item.Secure = secure
			}
			if sameSite, ok := c["sameSite"].(string); ok {
				item.SameSite = sameSite
			}
			if item.Name != "" {
				cookie.Cookies = append(cookie.Cookies, item)
			}
		}
		fmt.Printf("🍪 Parsed %d browser cookies from harvest %s\n", len(cookie.Cookies), harvestData.ID)
	}

	// Store in cookie pool
	if err := gm.cookiePool.StoreCookie(cookie); err != nil {
		return fmt.Errorf("store failed: %w", err)
	}

	// Enforce pool limits (TTL + max count) after import
	go gm.enforcePoolLimits()

	// Emit cookie count update event to frontend for real-time updates
	gm.emitCookieCountUpdate()

	// Delete file after successful import
	if err := os.Remove(filePath); err != nil {
		fmt.Printf("⚠️ Failed to delete processed file %s: %v\n", filePath, err)
	} else {
		fmt.Printf("✅ Imported harvest: %s (harvester #%d, proxy: %s)\n",
			harvestData.ID, harvestData.Metadata.HarvesterID, harvestData.Metadata.ProxyUsed)
	}

	return nil
}
