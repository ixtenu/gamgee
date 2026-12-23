//go:build freebsd

package pty

import (
	"bytes"
	"path"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// ProcessCWD returns the current working directory of pid via FreeBSD's
// kern.proc.cwd sysctl (struct kinfo_file), or "" if unavailable.
func ProcessCWD(pid int) string {
	if pid <= 0 {
		return ""
	}
	raw, err := unix.SysctlRaw("kern.proc.cwd", pid)
	if err != nil {
		return ""
	}
	// struct kinfo_file ends with kf_path[PATH_MAX] (1024 bytes) at offset
	// 368 on FreeBSD.  Find the NUL-terminated absolute path there.
	const kfPathOff = 368
	if len(raw) <= kfPathOff {
		return ""
	}
	p := raw[kfPathOff:]
	if n := bytes.IndexByte(p, 0); n >= 0 {
		p = p[:n]
	}
	dir := string(p)
	if !path.IsAbs(dir) || !utf8.ValidString(dir) {
		return ""
	}
	return path.Clean(dir)
}
