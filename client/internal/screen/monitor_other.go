//go:build !windows
// +build !windows

package screen

import "fmt"

// Monitor represents a display monitor (shared type for cross-platform compilation)
type Monitor struct {
	Index     int
	Name      string
	X         int32
	Y         int32
	Width     int32
	Height    int32
	IsPrimary bool
}

// FormatMonitorName formats monitor name for display
func FormatMonitorName(m Monitor) string {
	primary := ""
	if m.IsPrimary {
		primary = " (Primary)"
	}
	return fmt.Sprintf("Screen #%d (%dx%d)%s", m.Index, m.Width, m.Height, primary)
}

func GetAllMonitors() ([]Monitor, error) {
	return nil, fmt.Errorf("monitor detection only supported on Windows")
}

func GetMonitorByIndex(index int) (*Monitor, error) {
	return nil, fmt.Errorf("monitor detection only supported on Windows")
}

func GetPrimaryMonitor() (*Monitor, error) {
	return nil, fmt.Errorf("monitor detection only supported on Windows")
}
