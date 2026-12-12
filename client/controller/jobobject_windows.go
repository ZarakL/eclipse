//go:build windows
// +build windows

package controller

import (
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	jobObjectLimitKillOnJobClose         = uint32(0x00002000)
	jobObjectExtendedLimitInfoClass      = uint32(9)
)

type jobobjectBasicLimitInfo struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobobjectExtLimitInfo struct {
	BasicLimitInformation jobobjectBasicLimitInfo
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// newHarvesterJob creates a Windows Job Object with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE.
// Every process assigned to the job is killed automatically when the handle is closed —
// including Camoufox Firefox children that detach from the process tree.
// Returns 0 on failure (non-fatal; logging only).
func newHarvesterJob() uintptr {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		fmt.Printf("[JobObject] CreateJobObject: %v\n", err)
		return 0
	}

	info := jobobjectExtLimitInfo{}
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose

	if _, err := windows.SetInformationJobObject(
		job,
		jobObjectExtendedLimitInfoClass,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		fmt.Printf("[JobObject] SetInformationJobObject: %v\n", err)
		windows.CloseHandle(job)
		return 0
	}

	return uintptr(job)
}

// assignToJob adds the process with pid to the job object identified by jobHandle.
func assignToJob(jobHandle uintptr, pid int) {
	if jobHandle == 0 {
		return
	}
	ph, err := windows.OpenProcess(windows.PROCESS_ALL_ACCESS, false, uint32(pid))
	if err != nil {
		fmt.Printf("[JobObject] OpenProcess(pid=%d): %v\n", pid, err)
		return
	}
	defer windows.CloseHandle(ph)
	if err := windows.AssignProcessToJobObject(windows.Handle(jobHandle), ph); err != nil {
		fmt.Printf("[JobObject] AssignProcessToJobObject(pid=%d): %v\n", pid, err)
	}
}

// closeJob closes the job object handle.  All processes in the job are killed immediately.
func closeJob(jobHandle uintptr) {
	if jobHandle != 0 {
		windows.CloseHandle(windows.Handle(jobHandle))
	}
}

// sweepCamoufox kills any lingering camoufox.exe processes system-wide.
// Used as a last-resort sweep after the process tree and job handle are both closed.
func sweepCamoufox() {
	cmd := exec.Command("taskkill", "/F", "/IM", "camoufox.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, _ := cmd.CombinedOutput()
	if len(out) > 0 {
		fmt.Printf("[Harvest] camoufox sweep: %s\n", strings.TrimSpace(string(out)))
	}
}
