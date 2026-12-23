//go:build linux

package pty

import (
	"fmt"
	"os"
	"path"
	"unicode/utf8"
)

// ProcessCWD returns the current working directory of pid, or "" if it cannot
// be read or is not valid UTF-8.
func ProcessCWD(pid int) string {
	if pid <= 0 {
		return ""
	}
	dir, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
	if err != nil || !path.IsAbs(dir) || !utf8.ValidString(dir) {
		return ""
	}
	return path.Clean(dir)
}
