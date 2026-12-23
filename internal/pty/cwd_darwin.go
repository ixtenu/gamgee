//go:build darwin

package pty

import (
	"bytes"
	"path"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ProcessCWD returns the current working directory of pid using XNU's
// proc_info(PROC_INFO_CALL_PIDINFO, PROC_PIDVNODEPATHINFO) syscall, or "" if
// unavailable.
func ProcessCWD(pid int) string {
	if pid <= 0 {
		return ""
	}
	const (
		procInfoCallPidinfo  = 2
		procPidVnodePathInfo = 9
		vnodeInfoSize        = 152  // sizeof(struct vnode_info)
		maxPathLen           = 1024 // MAXPATHLEN
		vnodePathInfoSize    = 2 * (vnodeInfoSize + maxPathLen)
	)
	var buf [vnodePathInfoSize]byte
	r1, _, errno := unix.Syscall6(
		unix.SYS_PROC_INFO,
		procInfoCallPidinfo,
		uintptr(pid),
		procPidVnodePathInfo,
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if errno != 0 || int(r1) < vnodeInfoSize+2 {
		return ""
	}
	raw := buf[vnodeInfoSize : vnodeInfoSize+maxPathLen]
	n := bytes.IndexByte(raw, 0)
	if n <= 0 {
		return ""
	}
	dir := string(raw[:n])
	if !path.IsAbs(dir) || !utf8.ValidString(dir) {
		return ""
	}
	return path.Clean(dir)
}
