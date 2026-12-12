//go:build windows

package console

import (
	"os"
	"syscall"
)

// platformHook redirects the Win32 STD_ERROR_HANDLE to our stderr pipe so that
// Go runtime panic dumps — which go through the low-level OS handle rather
// than os.Stderr — still flow through our capture pipe. Mirrors the legacy
// behavior from error_log_windows.go:setupErrorLog.
func platformHook() {
	w, ok := os.Stderr, true
	_ = ok
	if w == nil {
		return
	}
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel32.NewProc("SetStdHandle")
	// STD_ERROR_HANDLE == -12  (unsigned underflow on uintptr)
	const stdErrorHandle = ^uintptr(11)
	_, _, _ = proc.Call(stdErrorHandle, uintptr(w.Fd()))
}
