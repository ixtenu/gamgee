//go:build windows

package rescue

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// lockInsideDir is false on Windows because Windows rejects renaming or
// deleting a directory while any file handle inside it is open.  Instead, the
// lock lives beside the directory in running/ as <name>.lock.
const lockInsideDir = false

// lockFile takes an exclusive lock on f without waiting for it.  The lock lasts
// until f is closed, or the process ends however it ends.
func lockFile(f *os.File) error {
	var ol windows.Overlapped
	return windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &ol,
	)
}

// probeLock reports whether f is free of an exclusive lock by briefly taking a
// non-blocking shared lock; the caller closes f right away.
func probeLock(f *os.File) error {
	var ol windows.Overlapped
	h := windows.Handle(f.Fd())
	if err := windows.LockFileEx(h, windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol); err != nil {
		return err
	}
	_ = windows.UnlockFileEx(h, 0, 1, 0, &ol)
	return nil
}

// defaultStateDir returns the default Windows state directory:
// %LOCALAPPDATA%\gamgee.
func defaultStateDir() (string, error) {
	if dir := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "gamgee"), nil
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "gamgee"), nil
}
