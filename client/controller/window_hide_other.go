//go:build !windows

package controller

import (
	"context"
	"os/exec"
)

func hideWindowsByPID(pid int)                         {}
func showWindowsByPID(pid int)                         {}
func startShinobiWatcher(ctx context.Context, pid int) {}
func setCmdHideWindow(cmd *exec.Cmd)                   {}
