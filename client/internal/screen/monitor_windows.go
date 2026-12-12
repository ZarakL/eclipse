//go:build windows
// +build windows

package screen

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	user32                  = syscall.NewLazyDLL("user32.dll")
	procEnumDisplayMonitors = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW     = user32.NewProc("GetMonitorInfoW")
)

type MONITORINFO struct {
	CBSize    uint32
	RCMonitor [4]int32 // left, top, right, bottom of monitor
	RCWork    [4]int32 // left, top, right, bottom of work area
	DWFlags   uint32   // MONITORINFOF_PRIMARY = 0x00000001
}

type Monitor struct {
	Index     int
	Name      string
	X         int32
	Y         int32
	Width     int32
	Height    int32
	IsPrimary bool
}

// GetAllMonitors returns all detected monitors
func GetAllMonitors() ([]Monitor, error) {
	var monitors []Monitor

	callback := syscall.NewCallback(func(hMonitor uintptr, hdcMonitor uintptr, lprcMonitor uintptr, dwData uintptr) uintptr {
		monitorsPtr := (*[]Monitor)(unsafe.Pointer(dwData))

		mi := MONITORINFO{
			CBSize: uint32(unsafe.Sizeof(MONITORINFO{})),
		}

		ret, _, _ := procGetMonitorInfoW.Call(hMonitor, uintptr(unsafe.Pointer(&mi)))
		if ret != 0 {
			monitor := Monitor{
				Index:     len(*monitorsPtr) + 1,
				X:         mi.RCMonitor[0],
				Y:         mi.RCMonitor[1],
				Width:     mi.RCMonitor[2] - mi.RCMonitor[0],
				Height:    mi.RCMonitor[3] - mi.RCMonitor[1],
				IsPrimary: (mi.DWFlags & 1) != 0,
			}
			monitor.Name = FormatMonitorName(monitor)
			*monitorsPtr = append(*monitorsPtr, monitor)
		}

		return 1 // Continue enumeration
	})

	procEnumDisplayMonitors.Call(0, 0, callback, uintptr(unsafe.Pointer(&monitors)))

	if len(monitors) == 0 {
		return nil, fmt.Errorf("no monitors detected")
	}

	return monitors, nil
}

// GetMonitorByIndex returns monitor by index (1-based)
func GetMonitorByIndex(index int) (*Monitor, error) {
	monitors, err := GetAllMonitors()
	if err != nil {
		return nil, err
	}

	if index < 1 || index > len(monitors) {
		return nil, fmt.Errorf("monitor index %d out of range (1-%d)", index, len(monitors))
	}

	return &monitors[index-1], nil
}

// GetPrimaryMonitor returns the primary monitor
func GetPrimaryMonitor() (*Monitor, error) {
	monitors, err := GetAllMonitors()
	if err != nil {
		return nil, err
	}

	for i := range monitors {
		if monitors[i].IsPrimary {
			return &monitors[i], nil
		}
	}

	return &monitors[0], nil
}

// FormatMonitorName formats monitor name for display
func FormatMonitorName(m Monitor) string {
	primary := ""
	if m.IsPrimary {
		primary = " (Primary)"
	}
	return fmt.Sprintf("Screen #%d (%dx%d)%s", m.Index, m.Width, m.Height, primary)
}
