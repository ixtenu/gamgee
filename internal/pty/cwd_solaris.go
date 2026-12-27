//go:build solaris

package pty

import (
	"fmt"
	"os"
	"path"
	"unicode/utf8"
)

// ProcessCWD returns the current working directory of pid via illumos/Solaris
// procfs (/proc/<pid>/path/cwd), or "" if unavailable.
func ProcessCWD(pid int) string {
	if pid <= 0 {
		return ""
	}
	dir, err := os.Readlink(fmt.Sprintf("/proc/%d/path/cwd", pid))
	if err != nil || !path.IsAbs(dir) || !utf8.ValidString(dir) {
		return ""
	}
	return path.Clean(dir)
}
