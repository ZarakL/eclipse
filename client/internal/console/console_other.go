//go:build !windows

package console

// platformHook is a no-op on non-Windows platforms; the os.Stderr replacement
// done in Init() is sufficient because Go's panic writer on POSIX systems
// goes through os.Stderr.
func platformHook() {}
