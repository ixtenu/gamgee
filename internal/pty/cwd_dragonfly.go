//go:build dragonfly

package pty

import (
	"bytes"
	"path"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ProcessCWD returns the current working directory of pid via DragonFly BSD's
// KERN_PROC_CWD sysctl, or "" if unavailable.
func ProcessCWD(pid int) string {
	if pid <= 0 {
		return ""
	}
	const (
		kernProc    = 14 // KERN_PROC from <sys/sysctl.h>
		kernProcCWD = 8  // KERN_PROC_CWD from <sys/sysctl.h>
	)
	mib := [4]int32{unix.CTL_KERN, kernProc, kernProcCWD, int32(pid)}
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
