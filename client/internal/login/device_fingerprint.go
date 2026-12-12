package login

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"math/rand"
	"strings"
	"time"
)

// DeviceFingerprintGenerator generates consistent device fingerprints
type DeviceFingerprintGenerator struct {
	seed int64 // Seed for consistent generation per account
}

// NewDeviceFingerprintGenerator creates a new generator with a seed based on email
func NewDeviceFingerprintGenerator(email string) *DeviceFingerprintGenerator {
	// Use email hash as seed for consistency
	hash := md5.Sum([]byte(email))
	seed := int64(hash[0])<<56 | int64(hash[1])<<48 | int64(hash[2])<<40 | int64(hash[3])<<32

	return &DeviceFingerprintGenerator{
		seed: seed,
	}
}

// Generate creates a consistent device fingerprint for the account
func (g *DeviceFingerprintGenerator) Generate() DeviceInfo {
	rng := rand.New(rand.NewSource(g.seed))

	// Pick consistent values based on seed
	userAgents := []string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/144.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36",
	}

	resolutions := []string{
		"[1920,1080]",
		"[1920,1200]",
		"[2560,1440]",
		"[1680,1050]",
		"[1366,768]",
	}

	deviceMemories := []string{"4", "8", "16", "32"}
	hardwareConcurrencies := []string{"4", "8", "12", "16"}

	userAgent := userAgents[rng.Intn(len(userAgents))]
	resolution := resolutions[rng.Intn(len(resolutions))]
	deviceMemory := deviceMemories[rng.Intn(len(deviceMemories))]
	hardwareConcurrency := hardwareConcurrencies[rng.Intn(len(hardwareConcurrencies))]

	// Generate consistent canvas hash
	canvasData := fmt.Sprintf("%s-%s-%d", userAgent, resolution, g.seed)
	canvasHash := md5.Sum([]byte(canvasData))
	canvas := hex.EncodeToString(canvasHash[:])

	// Full font list matching real browser fingerprints (48 fonts from HAR captures)
	fonts := []string{
		"Arial", "Arial Black", "Arial Narrow", "Book Antiqua",
		"Bookman Old Style", "Calibri", "Cambria", "Cambria Math",
		"Century", "Century Gothic", "Century Schoolbook",
		"Comic Sans MS", "Consolas", "Courier", "Courier New",
		"Georgia", "Helvetica", "Impact", "Lucida Bright",
		"Lucida Calligraphy", "Lucida Console", "Lucida Fax",
		"Lucida Handwriting", "Lucida Sans", "Lucida Sans Typewriter",
		"Lucida Sans Unicode", "Microsoft Sans Serif",
		"Monotype Corsiva", "MS Gothic", "MS PGothic",
		"MS Reference Sans Serif", "MS Sans Serif", "MS Serif",
		"Palatino Linotype", "Segoe Print", "Segoe Script",
		"Segoe UI", "Segoe UI Light", "Segoe UI Semibold",
		"Segoe UI Symbol", "Tahoma", "Times", "Times New Roman",
		"Trebuchet MS", "Verdana", "Wingdings", "Wingdings 2", "Wingdings 3",
	}

	return DeviceInfo{
		UserAgent:           userAgent,
		Canvas:              canvas,
		ColorDepth:          "24",
		DeviceMemory:        deviceMemory,
		HardwareConcurrency: hardwareConcurrency,
		Resolution:          resolution,
		TimezoneOffset:      "360", // Central Time (adjust as needed)
		JSFonts:             fonts,
		Platform:            g.getPlatformFromUserAgent(userAgent),
		Language:            "en-US",
		CustomFields:        make(map[string]string),
	}
}

// getPlatformFromUserAgent extracts platform from user agent
func (g *DeviceFingerprintGenerator) getPlatformFromUserAgent(ua string) string {
	if strings.Contains(ua, "Windows") {
		return "Win32"
	} else if strings.Contains(ua, "Macintosh") {
		return "MacIntel"
	}
	return "Linux x86_64"
}

// ToJSONMap converts DeviceInfo to map for API payloads
func (d *DeviceInfo) ToJSONMap() map[string]interface{} {
	return map[string]interface{}{
		"user_agent":           d.UserAgent,
		"canvas":               d.Canvas,
		"color_depth":          d.ColorDepth,
		"device_memory":        d.DeviceMemory,
		"hardware_concurrency": d.HardwareConcurrency,
		"resolution":           d.Resolution,
		"timezone_offset":      d.TimezoneOffset,
		"js_fonts":             d.JSFonts,
		"platform":             d.Platform,
		"language":             d.Language,
		"visitor_id":           "", // Will be filled after first login
		"tealeaf_id":           "", // Will be filled by Shape
	}
}

// GenerateVisitorID creates a new Target visitor ID
func GenerateVisitorID() string {
	// Target visitor ID format: 019A5CA084A202019E77E3DEE31B5854 (32 hex chars)
	timestamp := time.Now().UnixNano() / 1000000 // milliseconds
	random := rand.New(rand.NewSource(timestamp))

	bytes := make([]byte, 16)
	for i := range bytes {
		bytes[i] = byte(random.Intn(256))
	}

	return fmt.Sprintf("%X", bytes)
}
