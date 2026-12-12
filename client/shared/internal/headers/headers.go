package headers

import (
	"fmt"
	"math/rand"
	"sync"
	"time"
)

// BrowserProfile represents a unique browser fingerprint
type BrowserProfile struct {
	UserAgent          string
	SecCHUA            string
	SecCHUAMobile      string
	SecCHUAPlatform    string
	ViewportWidth      int
	ViewportHeight     int
	AcceptLanguage     string
	HeaderProbability  float64 // 0.6-0.7 for optional headers
	BrowserType        string  // "chrome", "safari", "samsung", "firefox", "edge"
}

// GlobalProfilePool is the shared pool of pre-generated profiles
var GlobalProfilePool *ProfilePool

// ProfilePool manages a pool of browser profiles using sync.Pool for efficiency
type ProfilePool struct {
	pool     *sync.Pool
	profiles []*BrowserProfile
	size     int
	mu       sync.RWMutex
}

// InitProfilePool creates a new profile pool with the specified size
func InitProfilePool(size int) {
	GlobalProfilePool = &ProfilePool{
		size:     size,
		profiles: make([]*BrowserProfile, size),
		pool:     &sync.Pool{},
	}

	// Pre-generate all profiles
	for i := 0; i < size; i++ {
		GlobalProfilePool.profiles[i] = generateRandomProfile()
	}

	// Configure sync.Pool to return profiles from our pre-generated list
	GlobalProfilePool.pool.New = func() interface{} {
		idx := rand.Intn(size)
		return GlobalProfilePool.profiles[idx]
	}
}

// GetProfile retrieves a random profile from the pool
func (pp *ProfilePool) GetProfile() *BrowserProfile {
	profile := pp.pool.Get().(*BrowserProfile)
	// Return to pool for reuse
	pp.pool.Put(profile)
	return profile
}

// ResetProfilePool regenerates all profiles (called when proxy blocked)
func (pp *ProfilePool) ResetProfilePool() {
	pp.mu.Lock()
	defer pp.mu.Unlock()

	for i := 0; i < pp.size; i++ {
		pp.profiles[i] = generateRandomProfile()
	}
}

// generateRandomProfile creates a unique browser profile
func generateRandomProfile() *BrowserProfile {
	// Randomly select browser type (weighted distribution)
	browserTypes := []string{"chrome", "chrome", "chrome", "safari", "safari", "samsung", "firefox", "edge"}
	browserType := browserTypes[rand.Intn(len(browserTypes))]

	switch browserType {
	case "chrome":
		return generateChromeProfile()
	case "safari":
		return generateSafariProfile()
	case "samsung":
		return generateSamsungProfile()
	case "firefox":
		return generateFirefoxProfile()
	case "edge":
		return generateEdgeProfile()
	default:
		return generateChromeProfile()
	}
}

// generateChromeProfile creates an Android Chrome profile
func generateChromeProfile() *BrowserProfile {
	version := 130 + rand.Intn(11) // 130-140
	androidVersion := 8 + rand.Intn(10) // Android 8-17
	buildNumber := rand.Intn(9000) + 1000

	// Android device models
	devices := []string{
		"SM-G960F", "SM-G973F", "SM-G980F", "SM-G990F", // Samsung Galaxy
		"Pixel 3", "Pixel 4", "Pixel 5", "Pixel 6", "Pixel 7", // Google Pixel
		"ONEPLUS A6003", "ONEPLUS A6013", // OnePlus
	}
	device := devices[rand.Intn(len(devices))]

	ua := fmt.Sprintf("Mozilla/5.0 (Linux; Android %d; %s Build/RP1A.%d) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%d.0.0.0 Mobile Safari/537.36",
		androidVersion, device, buildNumber, version)

	secCHUA := fmt.Sprintf("\"Chromium\";v=\"%d\", \"Google Chrome\";v=\"%d\", \"Not=A?Brand\";v=\"24\"", version, version)

	return &BrowserProfile{
		UserAgent:         ua,
		SecCHUA:           secCHUA,
		SecCHUAMobile:     "?1",
		SecCHUAPlatform:   "\"Android\"",
		ViewportWidth:     360 + rand.Intn(80), // 360-439
		ViewportHeight:    640 + rand.Intn(276), // 640-915
		AcceptLanguage:    "en-US,en;q=0.9",
		HeaderProbability: 0.6 + rand.Float64()*0.1, // 0.6-0.7
		BrowserType:       "chrome",
	}
}

// generateSafariProfile creates an iOS Safari profile
func generateSafariProfile() *BrowserProfile {
	iosVersion := 15 + rand.Float64()*2.4 // iOS 15.0-17.4

	ua := fmt.Sprintf("Mozilla/5.0 (iPhone; CPU iPhone OS %.0f_%.0f like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/%.1f Mobile/15E148 Safari/604.1",
		iosVersion, (iosVersion-float64(int(iosVersion)))*10, iosVersion)

	return &BrowserProfile{
		UserAgent:         ua,
		SecCHUA:           "", // Safari doesn't send these
		SecCHUAMobile:     "?1",
		SecCHUAPlatform:   "\"iOS\"",
		ViewportWidth:     375 + rand.Intn(40), // 375-414
		ViewportHeight:    667 + rand.Intn(250), // 667-916
		AcceptLanguage:    "en-US,en;q=0.9",
		HeaderProbability: 0.65 + rand.Float64()*0.05,
		BrowserType:       "safari",
	}
}

// generateSamsungProfile creates a Samsung Internet profile
func generateSamsungProfile() *BrowserProfile {
	version := 20 + rand.Intn(7) // 20-26
	androidVersion := 11 + rand.Intn(4) // Android 11-14

	devices := []string{
		"SM-G991B", "SM-G996B", "SM-G998B", // Galaxy S21 series
		"SM-S901B", "SM-S906B", "SM-S908B", // Galaxy S22 series
	}
	device := devices[rand.Intn(len(devices))]

	ua := fmt.Sprintf("Mozilla/5.0 (Linux; Android %d; %s) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/%d.0 Chrome/106.0.0.0 Mobile Safari/537.36",
		androidVersion, device, version)

	return &BrowserProfile{
		UserAgent:         ua,
		SecCHUA:           fmt.Sprintf("\"Chromium\";v=\"106\", \"Samsung Internet\";v=\"%d\", \"Not=A?Brand\";v=\"24\"", version),
		SecCHUAMobile:     "?1",
		SecCHUAPlatform:   "\"Android\"",
		ViewportWidth:     360 + rand.Intn(80),
		ViewportHeight:    640 + rand.Intn(276),
		AcceptLanguage:    "en-US,en;q=0.9",
		HeaderProbability: 0.6 + rand.Float64()*0.1,
		BrowserType:       "samsung",
	}
}

// generateFirefoxProfile creates an Android Firefox profile
func generateFirefoxProfile() *BrowserProfile {
	version := 115 + rand.Intn(16) // 115-130
	androidVersion := 10 + rand.Intn(5) // Android 10-14

	ua := fmt.Sprintf("Mozilla/5.0 (Android %d; Mobile; rv:%d.0) Gecko/%d.0 Firefox/%d.0",
		androidVersion, version, version, version)

	return &BrowserProfile{
		UserAgent:         ua,
		SecCHUA:           "", // Firefox doesn't send these
		SecCHUAMobile:     "?1",
		SecCHUAPlatform:   "\"Android\"",
		ViewportWidth:     360 + rand.Intn(80),
		ViewportHeight:    640 + rand.Intn(276),
		AcceptLanguage:    "en-US,en;q=0.9,en-GB;q=0.8",
		HeaderProbability: 0.65 + rand.Float64()*0.05,
		BrowserType:       "firefox",
	}
}

// generateEdgeProfile creates an Edge Mobile profile
func generateEdgeProfile() *BrowserProfile {
	version := 120 + rand.Intn(11) // 120-130
	androidVersion := 10 + rand.Intn(5)

	ua := fmt.Sprintf("Mozilla/5.0 (Linux; Android %d) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%d.0.0.0 Mobile Safari/537.36 EdgA/%d.0.0.0",
		androidVersion, version, version)

	return &BrowserProfile{
		UserAgent:         ua,
		SecCHUA:           fmt.Sprintf("\"Chromium\";v=\"%d\", \"Microsoft Edge\";v=\"%d\", \"Not=A?Brand\";v=\"24\"", version, version),
		SecCHUAMobile:     "?1",
		SecCHUAPlatform:   "\"Android\"",
		ViewportWidth:     360 + rand.Intn(80),
		ViewportHeight:    640 + rand.Intn(276),
		AcceptLanguage:    "en-US,en;q=0.9",
		HeaderProbability: 0.6 + rand.Float64()*0.1,
		BrowserType:       "edge",
	}
}

// BuildHeaders constructs HTTP headers with probabilistic inclusion
func BuildHeaders(profile *BrowserProfile, tcin, storeID, lat, long, state, zip string) map[string]string {
	headers := make(map[string]string)

	// Core headers (always present)
	headers["accept"] = "application/json"
	headers["user-agent"] = profile.UserAgent
	headers["referer"] = fmt.Sprintf("https://www.target.com/p/A-%s", tcin)
	headers["origin"] = "https://www.target.com"

	// Probabilistic headers (60-70% chance)
	prob := profile.HeaderProbability

	if rand.Float64() < prob {
		headers["accept-language"] = profile.AcceptLanguage
	}

	if rand.Float64() < prob {
		headers["accept-encoding"] = "gzip, deflate, br"
	}

	if rand.Float64() < prob {
		headers["cache-control"] = "no-cache"
	}

	if rand.Float64() < prob {
		headers["pragma"] = "no-cache"
	}

	// Sec-Fetch headers (modern browsers)
	if rand.Float64() < prob {
		headers["sec-fetch-dest"] = "empty"
		headers["sec-fetch-mode"] = "cors"
		headers["sec-fetch-site"] = "same-site"
	}

	// Chrome/Edge/Samsung specific headers
	if profile.BrowserType == "chrome" || profile.BrowserType == "edge" || profile.BrowserType == "samsung" {
		if profile.SecCHUA != "" && rand.Float64() < prob {
			headers["sec-ch-ua"] = profile.SecCHUA
			headers["sec-ch-ua-mobile"] = profile.SecCHUAMobile
			headers["sec-ch-ua-platform"] = profile.SecCHUAPlatform
		}
	}

	// Viewport hint (sometimes)
	if rand.Float64() < 0.3 {
		headers["viewport-width"] = fmt.Sprintf("%d", profile.ViewportWidth)
	}

	// Connection hints (sometimes)
	if rand.Float64() < 0.4 {
		connectionTypes := []string{"4g", "3g", "wifi"}
		headers["downlink"] = fmt.Sprintf("%.1f", 1.5+rand.Float64()*8.5) // 1.5-10 Mbps
		headers["ect"] = connectionTypes[rand.Intn(len(connectionTypes))]
		headers["rtt"] = fmt.Sprintf("%d", 50+rand.Intn(150)) // 50-200ms
	}

	return headers
}

func init() {
	// Seed random number generator
	rand.Seed(time.Now().UnixNano())
}
