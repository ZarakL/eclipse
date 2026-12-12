//go:build embed_shape3

package embedded

import _ "embed"

// ChromeMonitorExe holds the chrome_monitor.exe binary bundled at CI build time.
// CI copies shared/pkg/monitor/dist/chrome_monitor.exe here before running wails build.
//
//go:embed chrome_monitor.exe
var ChromeMonitorExe []byte
