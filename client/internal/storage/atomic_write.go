package storage

import (
	"os"
	"path/filepath"
)

// writeFileAtomic writes data to path using a write-to-tmp → fsync → rename
// sequence so a process kill mid-write never leaves a zeroed or partial file.
// The tmp file is created in the same directory so the rename is same-filesystem
// and therefore atomic on both Windows and POSIX.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()

	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err = tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err = os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
