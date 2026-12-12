//go:build !windows
// +build !windows

package controller

import (
	"fmt"
	"os/exec"
	"strconv"
)

// killProcessTree forcefully kills a process and all its children
func killProcessTree(pid int) {
	cmd := exec.Command("pkill", "-9", "-P", strconv.Itoa(pid))
	cmd.Run() // Kill children first
	exec.Command("kill", "-9", strconv.Itoa(pid)).Run() // Then kill parent
	fmt.Printf("   🔫 Killed process tree (PID %d)\n", pid)
}
