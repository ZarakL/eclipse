//go:build !windows
// +build !windows

package cleanup

// KillRodBrowsersFast is a no-op on non-Windows platforms.
func KillRodBrowsersFast() {}

// KillRodBrowsersOnly is a no-op on non-Windows platforms.
func KillRodBrowsersOnly() {}
