//go:build windows

package controller

import (
	"context"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32                       = syscall.NewLazyDLL("user32.dll")
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procShowWindow               = user32.NewProc("ShowWindow")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procCreateToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32First           = kernel32.NewProc("Process32FirstW")
	procProcess32Next            = kernel32.NewProc("Process32NextW")
)

const (
	swHide             = 0
	swShow             = 5
	th32csSnapProcess  = 0x00000002
	maxPath            = 260
)

// Shared state for the reusable EnumWindows callback.
// Go has a hard limit of ~2000 syscall.NewCallback calls per process lifetime,
// so we create the callback ONCE and reuse it on every poll.
// enumMu serializes access when multiple shinobi watchers poll concurrently.
var (
	enumMu         sync.Mutex
	enumPidSet     map[uint32]bool
	enumHandles    []syscall.Handle
	enumCallbackFn = syscall.NewCallback(func(hwnd syscall.Handle, lparam uintptr) uintptr {
		visible, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
		if visible == 0 {
			return 1
		}
		var windowPID uint32
		procGetWindowThreadProcessId.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&windowPID)))
		if enumPidSet[windowPID] {
			enumHandles = append(enumHandles, hwnd)
		}
		return 1
	})
)

// processEntry32 matches the Windows PROCESSENTRY32W struct layout
type processEntry32 struct {
	Size              uint32
	CntUsage          uint32
	ProcessID         uint32
	DefaultHeapID     uintptr
	ModuleID          uint32
	CntThreads        uint32
	ParentProcessID   uint32
	PriorityClassBase int32
	Flags             uint32
	ExeFile           [maxPath]uint16
}

// getProcessTree returns the given PID and all descendant PIDs (children, grandchildren, etc.)
func getProcessTree(rootPID int) []int {
	snapshot, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snapshot == uintptr(syscall.InvalidHandle) {
		return []int{rootPID}
	}
	defer syscall.CloseHandle(syscall.Handle(snapshot))

	// Build parent->children map
	children := make(map[uint32][]uint32)
	var entry processEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))

	ret, _, _ := procProcess32First.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	if ret == 0 {
		return []int{rootPID}
	}

	for {
		children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry.ProcessID)
		entry.Size = uint32(unsafe.Sizeof(entry))
		ret, _, _ = procProcess32Next.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
		if ret == 0 {
			break
		}
	}

	// BFS from rootPID to collect all descendants
	var pids []int
	queue := []uint32{uint32(rootPID)}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		pids = append(pids, int(current))
		queue = append(queue, children[current]...)
	}

	return pids
}

// findVisibleWindowsByPIDs returns all visible top-level windows belonging to any of the given PIDs.
// Uses a pre-allocated callback to avoid hitting Go's 2000 syscall.NewCallback limit.
// NOT safe for concurrent use — callers must serialize access (shinobi watchers run sequentially per browser).
func findVisibleWindowsByPIDs(pids []int) []syscall.Handle {
	enumMu.Lock()
	defer enumMu.Unlock()

	enumPidSet = make(map[uint32]bool, len(pids))
	for _, p := range pids {
		enumPidSet[uint32(p)] = true
	}
	enumHandles = enumHandles[:0]

	procEnumWindows.Call(enumCallbackFn, 0)

	result := make([]syscall.Handle, len(enumHandles))
	copy(result, enumHandles)
	return result
}

// hideWindowsByPID hides all visible windows belonging to a process and its children
func hideWindowsByPID(pid int) {
	pids := getProcessTree(pid)
	handles := findVisibleWindowsByPIDs(pids)
	for _, hwnd := range handles {
		procShowWindow.Call(uintptr(hwnd), swHide)
	}
	if len(handles) > 0 {
		fmt.Printf("[Shinobi] Hidden %d window(s) across %d process(es)\n", len(handles), len(pids))
	}
}

// showWindowsByPID shows all windows belonging to a process and its children
func showWindowsByPID(pid int) {
	pids := getProcessTree(pid)
	pidSet := make(map[uint32]bool, len(pids))
	for _, p := range pids {
		pidSet[uint32(p)] = true
	}

	var handles []syscall.Handle
	callback := syscall.NewCallback(func(hwnd syscall.Handle, lparam uintptr) uintptr {
		var windowPID uint32
		procGetWindowThreadProcessId.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&windowPID)))
		if pidSet[windowPID] {
			handles = append(handles, hwnd)
		}
		return 1
	})
	procEnumWindows.Call(callback, 0)

	for _, hwnd := range handles {
		procShowWindow.Call(uintptr(hwnd), swShow)
	}
	if len(handles) > 0 {
		fmt.Printf("[Shinobi] Shown %d window(s)\n", len(handles))
	}
}

// setCmdHideWindow hides the console window for a subprocess on Windows.
func setCmdHideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// startShinobiWatcher continuously hides any new visible windows that Chrome spawns.
// Runs until the context is cancelled (when the browser session closes).
func startShinobiWatcher(ctx context.Context, pid int) {
	// Initial hide after Chrome finishes launching
	time.Sleep(300 * time.Millisecond)
	hideWindowsByPID(pid)

	// Keep watching for new windows (Chrome spawns child processes over time)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pids := getProcessTree(pid)
			handles := findVisibleWindowsByPIDs(pids)
			for _, hwnd := range handles {
				procShowWindow.Call(uintptr(hwnd), swHide)
			}
		}
	}
}
