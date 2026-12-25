//go:build windows

package lineedit

import (
	"os"

	"golang.org/x/sys/windows"
)

// IsTerminal reports whether fd refers to a Windows console handle.
func IsTerminal(fd uintptr) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(fd), &mode) == nil
}

func newUnixTTY(in, out *os.File) ttyBackend {
	return nil
}
