//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || solaris || windows)

package lineedit

import "os"

// IsTerminal reports whether fd refers to a terminal device.
func IsTerminal(fd uintptr) bool {
	return false
}

func newUnixTTY(in, out *os.File) ttyBackend {
	return nil
}
