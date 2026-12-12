package shape

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"strings"
)

// SidecarGenerator generates Shape security headers using the local sidecar process.
// It implements the login.ShapeGenerator interface via duck typing.
type SidecarGenerator struct {
	sidecar *Sidecar
}

// NewSidecarGenerator wraps a Sidecar for use as a ShapeGenerator.
func NewSidecarGenerator(s *Sidecar) *SidecarGenerator {
	return &SidecarGenerator{sidecar: s}
}

// GetShape fetches a fresh bootstrap (cached, direct connection), then calls the
// local sidecar to generate Shape security headers for targetURL.
// Returns the Shape headers and a device_info map derived from the sidecar's
// randomized browser fingerprint (gpu, screen, hwConc, devMem, tzOff).
func (g *SidecarGenerator) GetShape(ctx context.Context, proxyStr, targetURL string) (map[string]string, map[string]interface{}, error) {
	if !g.sidecar.IsReady() {
		return nil, nil, fmt.Errorf("local shape sidecar not ready")
	}

	boot, err := Fetch(ctx, proxyStr)
	if err != nil {
		return nil, nil, fmt.Errorf("bootstrap fetch: %w", err)
	}

	hdrs, fp, err := g.sidecar.GenerateHeaders(ctx, boot.BootText, boot.SeedJsText, boot.Nonce, targetURL)
	if err != nil {
		return nil, nil, fmt.Errorf("sidecar generate: %w", err)
	}
	return hdrs, fpToDeviceInfo(fp), nil
}

// GetShapeSeeded is like GetShape but uses a fixed seed so all calls within
// the same login session produce identical browser fingerprints. This prevents
// Target from seeing different GPU/screen/canvas values in preauth vs
// credential_validations for the same session.
func (g *SidecarGenerator) GetShapeSeeded(ctx context.Context, proxyStr, targetURL string, seed uint32) (map[string]string, map[string]interface{}, error) {
	if !g.sidecar.IsReady() {
		return nil, nil, fmt.Errorf("local shape sidecar not ready")
	}
	boot, err := Fetch(ctx, proxyStr)
	if err != nil {
		return nil, nil, fmt.Errorf("bootstrap fetch: %w", err)
	}
	hdrs, fp, err := g.sidecar.GenerateHeaders(ctx, boot.BootText, boot.SeedJsText, boot.Nonce, targetURL, seed)
	if err != nil {
		return nil, nil, fmt.Errorf("sidecar generate: %w", err)
	}
	return hdrs, fpToDeviceInfo(fp), nil
}

// fpToDeviceInfo converts the sidecar's browser fingerprint (returned as JSON
// {gpu, screen, hwConc, devMem, tzOff}) to a device_info map using the same
// field names that buildDeviceInfo in request_login.go expects.
// Fields that buildDeviceInfo always overrides (user_agent, language,
// timezone_offset, navigator_platform, navigator_languages) are omitted here
// so the caller's US-locale enforcement still applies.
func fpToDeviceInfo(fp map[string]interface{}) map[string]interface{} {
	if len(fp) == 0 {
		return nil
	}

	screen := "1920x1080"
	if s, ok := fp["screen"].(string); ok && s != "" {
		screen = s
	}
	parts := strings.SplitN(screen, "x", 2)
	w, h := 1920, 1080
	if len(parts) == 2 {
		_, _ = fmt.Sscanf(parts[0], "%d", &w)
		_, _ = fmt.Sscanf(parts[1], "%d", &h)
	}

	hwConc := "8"
	if v, ok := fp["hwConc"].(float64); ok {
		hwConc = fmt.Sprintf("%d", int(v))
	}

	devMem := "8"
	if v, ok := fp["devMem"].(float64); ok {
		devMem = fmt.Sprintf("%d", int(v))
	}

	gpu, _ := fp["gpu"].(string)

	// Canvas varies per GPU+screen combo so each randomized fingerprint gets a unique hash.
	sum := md5.Sum([]byte(gpu + screen))
	canvas := hex.EncodeToString(sum[:])

	// Construct a plausible WebGL renderer string from the GPU name.
	webgl, webglVendor := "unknown", "unknown"
	if gpu != "" {
		webgl = "ANGLE (" + gpu + ")"
		webglVendor = "Google Inc. (" + gpu + ")"
	}

	return map[string]interface{}{
		"canvas":                    canvas,
		"webgl":                     webgl,
		"webgl_vendor":              webglVendor,
		"color_depth":               "24",
		"device_memory":             devMem,
		"pixel_ratio":               "1",
		"hardware_concurrency":      hwConc,
		"resolution":                fmt.Sprintf("[%d,%d]", w, h),
		"available_resolution":      fmt.Sprintf("[%d,%d]", w, h-40),
		"session_storage":           "1",
		"local_storage":             "1",
		"indexed_db":                "1",
		"add_behavior":              "false",
		"open_database":             "false",
		"cpu_class":                 "unknown",
		"do_not_track":              "unknown",
		"regular_plugins":           `["PDF Viewer::Portable Document Format::application/pdf~pdf,text/pdf~pdf"]`,
		"adblock":                   "false",
		"has_lied_languages":        "false",
		"has_lied_resolution":       "false",
		"has_lied_os":               "false",
		"has_lied_browser":          "false",
		"touch_support":             "[0,false,false]",
		"js_fonts":                  `["Arial","Arial Black","Calibri","Courier New","Georgia","Segoe UI","Tahoma","Times New Roman","Verdana"]`,
		"navigator_vendor":          "Google Inc.",
		"navigator_webdriver":       "false",
		"navigator_app_name":        "Netscape",
		"navigator_app_code_name":   "Mozilla",
		"navigator_cookies_enabled": "true",
		"navigator_java_enabled":    "false",
		"browser_name":              "Chrome",
		"browser_version":           "136",
		"cpu_architecture":          "amd64",
		"device_vendor":             "unknown",
		"device_model":              "unknown",
		"device_type":               "desktop",
		"engine_name":               "Blink",
		"engine_version":            "136",
		"os_name":                   "Windows",
		"os_version":                "10",
	}
}
