//go:build unix

package rescue

import (
	"os"
	"syscall"
)

// lockFile takes an exclusive lock on f without waiting for it.  The lock lasts
// until f is closed, or the process ends however it ends.
func lockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// probeLock reports whether f is free of an exclusive lock by briefly taking a
// non-blocking shared lock; the caller closes f right away.
func probeLock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
}
