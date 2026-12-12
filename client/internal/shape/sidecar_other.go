//go:build !windows

package shape

import "os/exec"

func hideWindow(cmd *exec.Cmd) {}
