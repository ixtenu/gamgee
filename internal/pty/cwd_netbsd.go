//go:build netbsd

package pty

import (
	"bytes"
	"path"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ProcessCWD returns the current working directory of pid via NetBSD's
// KERN_PROC_ARGS / KERN_PROC_CWD sysctl, or "" if unavailable.
func ProcessCWD(pid int) string {
	if pid <= 0 {
		return ""
	}
	const (
		kernProcArgs = 48 // KERN_PROC_ARGS from <sys/sysctl.h>
		kernProcCWD  = 6  // KERN_PROC_CWD from <sys/sysctl.h>
	)
	mib := [4]int32{unix.CTL_KERN, kernProcArgs, int32(pid), kernProcCWD}
	var buf [4096]byte
	n := uintptr(len(buf))
	_, _, errno := unix.Syscall6(
		unix.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])),
		uintptr(len(mib)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&n)),
		0,
		0,
	)
	if errno != 0 || n == 0 {
		return ""
	}
	if n > uintptr(len(buf)) {
		n = uintptr(len(buf))
	}
	p := buf[:n]
	if i := bytes.IndexByte(p, 0); i >= 0 {
		p = p[:i]
	}
	dir := string(p)
	if !path.IsAbs(dir) || !utf8.ValidString(dir) {
		return ""
	}
	return path.Clean(dir)
}
