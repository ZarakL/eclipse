package fingerprint

import (
	"encoding/json"
	"fmt"
	"time"

	bf "github.com/yourneighborhoodchef/browserforge/fingerprint"
)

// Fingerprint represents a complete browser fingerprint
type Fingerprint struct {
	ID         string                 `json:"id"`
	UserAgent  string                 `json:"user_agent"`
	Navigator  NavigatorFingerprint   `json:"navigator"`
	Screen     ScreenFingerprint      `json:"screen"`
	WebGL      WebGLFingerprint       `json:"webgl"`
	Canvas     string                 `json:"canvas"`
	Fonts      []string               `json:"fonts"`
	Headers    map[string]string      `json:"headers"`
	Raw        map[string]interface{} `json:"raw"`
	CreatedAt  time.Time              `json:"created_at"`
}

type NavigatorFingerprint struct {
	UserAgent           string   `json:"user_agent"`
	AppVersion          string   `json:"app_version"`
	Platform            string   `json:"platform"`
	Vendor              string   `json:"vendor"`
	Language            string   `json:"language"`
	Languages           []string `json:"languages"`
	HardwareConcurrency int      `json:"hardware_concurrency"`
	DeviceMemory        int      `json:"device_memory"`
	MaxTouchPoints      int      `json:"max_touch_points"`
	SecChUa             string   `json:"sec_ch_ua"`
	SecChUaMobile       string   `json:"sec_ch_ua_mobile"`
	SecChUaPlatform     string   `json:"sec_ch_ua_platform"`
}

type ScreenFingerprint struct {
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	AvailWidth  int     `json:"avail_width"`
	AvailHeight int     `json:"avail_height"`
	ColorDepth  int     `json:"color_depth"`
	PixelDepth  int     `json:"pixel_depth"`
	PixelRatio  float64 `json:"pixel_ratio"`
}

type WebGLFingerprint struct {
	Vendor                 string `json:"vendor"`
	Renderer               string `json:"renderer"`
	UnmaskedVendor         string `json:"unmasked_vendor"`
	UnmaskedRenderer       string `json:"unmasked_renderer"`
	ShadingLanguageVersion string `json:"shading_language_version"`
}

// Generator wraps the browserforge fingerprint generator
type Generator struct {
	gen *bf.Generator
}

// NewGenerator creates a new fingerprint generator
func NewGenerator() (*Generator, error) {
	gen, err := bf.New()
	if err != nil {
		return nil, fmt.Errorf("failed to create browserforge generator: %w", err)
	}

	return &Generator{gen: gen}, nil
}

// Generate creates a new browser fingerprint
func (g *Generator) Generate() (*Fingerprint, error) {
	// Generate fingerprint using browserforge
	fp, err := g.gen.Generate()
	if err != nil {
		return nil, fmt.Errorf("failed to generate fingerprint: %w", err)
	}

	// Convert browserforge fingerprint to our format
	result := &Fingerprint{
		ID:        fmt.Sprintf("fp_%d", time.Now().UnixNano()),
		UserAgent: fp.Headers["User-Agent"],
		Navigator: NavigatorFingerprint{
			UserAgent:           fp.Headers["User-Agent"],
			AppVersion:          fp.Navigator.AppVersion,
			Platform:            fp.Navigator.Platform,
			Vendor:              fp.Navigator.Vendor,
			Language:            fp.Navigator.Language,
			Languages:           fp.Navigator.Languages,
			HardwareConcurrency: fp.Navigator.HardwareConcurrency,
			DeviceMemory:        safeInt(fp.Navigator.DeviceMemory),
			MaxTouchPoints:      fp.Navigator.MaxTouchPoints,
			SecChUa:             fp.Headers["sec-ch-ua"],
			SecChUaMobile:       fp.Headers["sec-ch-ua-mobile"],
			SecChUaPlatform:     fp.Headers["sec-ch-ua-platform"],
		},
		Screen: ScreenFingerprint{
			Width:       fp.Screen.Width,
			Height:      fp.Screen.Height,
			AvailWidth:  fp.Screen.AvailWidth,
			AvailHeight: fp.Screen.AvailHeight,
			ColorDepth:  fp.Screen.ColorDepth,
			PixelDepth:  fp.Screen.PixelDepth,
			PixelRatio:  1.0,
		},
		WebGL: WebGLFingerprint{
			Vendor:   fp.WebGL.Vendor,
			Renderer: fp.WebGL.Renderer,
		},
		Canvas:    "", // Canvas is a struct in browserforge
		Fonts:     fp.Fonts,
		Headers:   fp.Headers,
		CreatedAt: time.Now(),
	}

	// Store raw fingerprint
	rawData, _ := json.Marshal(fp)
	json.Unmarshal(rawData, &result.Raw)

	return result, nil
}

// Helper function to safely handle DeviceMemory which might be a pointer
func safeInt(i interface{}) int {
	switch v := i.(type) {
	case int:
		return v
	case *int:
		if v == nil {
			return 0
		}
		return *v
	default:
		return 0
	}
}
