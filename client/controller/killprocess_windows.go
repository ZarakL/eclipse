//go:build windows
// +build windows

package controller

import (
	"fmt"
	"os/exec"
	"strconv"
	"syscall"
)

// killProcessTree forcefully kills a process and all its children
func killProcessTree(pid int) {
	cmd := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		fmt.Printf("⚠️  Failed to kill process tree %d: %v\n", pid, err)
	} else {
		fmt.Printf("   🔫 Killed process tree (PID %d)\n", pid)
	}
}
