//go:build windows
// +build windows

package cleanup

import (
	"context"
	"log"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// KillRodBrowsersFast kills Rod Chrome processes using PowerShell (faster than WMIC).
// Returns quickly (<1 second) compared to WMIC (2-5 seconds).
// This is used for instant browser cleanup when stopping harvesters.
func KillRodBrowsersFast() {
	// PowerShell with Get-CimInstance is much faster than WMIC
	psScript := `
$procs = Get-CimInstance Win32_Process -Filter "Name='chrome.exe'" -ErrorAction SilentlyContinue
foreach ($p in $procs) {
    if ($p.CommandLine -like '*\rod\*') {
        Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue
    }
}
`
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", psScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	if err := cmd.Run(); err != nil {
		if ctx.Err() != context.DeadlineExceeded {
			log.Printf("   Rod browser cleanup: %v", err)
		}
	} else {
		log.Println("   🔫 Killed Rod Chrome processes")
	}
}

// KillRodBrowsersOnly kills only Chrome processes spawned by Rod (identified by
// their user-data-dir containing "rod"). This preserves the user's regular Chrome tabs.
// Has a 5-second timeout to prevent blocking.
func KillRodBrowsersOnly() {
	// Use WMIC (faster than Get-CimInstance) with timeout
	// WMIC output format: Node,CommandLine,ProcessId
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Get Chrome processes with their PIDs and command lines
	cmd := exec.CommandContext(ctx, "wmic", "process", "where", "name='chrome.exe'",
		"get", "ProcessId,CommandLine", "/format:csv")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			log.Printf("Warning: KillRodBrowsersOnly timed out")
		}
		return // No Chrome processes or error
	}

	// Parse output and kill Rod processes
	killed := 0
	lines := strings.Split(string(output), "\n")
	for _, line := range lines {
		if !strings.Contains(line, "\\rod\\") {
			continue
		}
		// Extract PID from CSV line: Node,CommandLine,ProcessId
		parts := strings.Split(line, ",")
		if len(parts) < 3 {
			continue
		}
		pidStr := strings.TrimSpace(parts[len(parts)-1])
		pid, err := strconv.Atoi(pidStr)
		if err != nil || pid <= 0 {
			continue
		}

		// Kill the process
		killCmd := exec.Command("taskkill", "/F", "/PID", strconv.Itoa(pid))
		killCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if killCmd.Run() == nil {
			killed++
		}
	}

	if killed > 0 {
		log.Printf("Cleaned up %d orphaned Rod browser process(es)", killed)
	}
}
