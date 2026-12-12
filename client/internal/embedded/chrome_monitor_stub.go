//go:build !embed_shape3

package embedded

// ChromeMonitorExe is nil in dev builds.
// findChromeMonitor falls back to the Python script via wails dev.
var ChromeMonitorExe []byte
