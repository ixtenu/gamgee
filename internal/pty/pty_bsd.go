//go:build openbsd || netbsd

package pty

import (
	"bytes"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ptmgetOpenBSD matches struct ptmget from <sys/tty.h> on OpenBSD.
type ptmgetOpenBSD struct {
	cfd int32
	sfd int32
	cn  [16]byte
	sn  [16]byte
}

// ptmgetNetBSD matches struct ptmget from <sys/ttycom.h> on NetBSD 7.0+
// (cn and sn are PATH_MAX = 1024 bytes each, avoiding COMPAT_60).
type ptmgetNetBSD struct {
	cfd int32
	sfd int32
	cn  [1024]byte
	sn  [1024]byte
}

func cString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}

func openPTY() (master, slave *os.File, err error) {
	pfd, err := unix.Open("/dev/ptm", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	defer unix.Close(pfd)

	var cfd, sfd int
	var cname, sname string
	var errno syscall.Errno
	syscall.ForkLock.RLock()
	if runtime.GOOS == "netbsd" {
		var ptm ptmgetNetBSD
		// TIOCPTMGET = _IOR('t', 70, struct ptmget) = 0x48087446.
		// Computed directly because x/sys/unix has the stale COMPAT_60 value
		// on some NetBSD architectures.
		ioctl := uintptr(0x40000000) | (unsafe.Sizeof(ptm) << 16) | (uintptr('t') << 8) | 70
		_, _, errno = unix.Syscall(unix.SYS_IOCTL, uintptr(pfd), ioctl, uintptr(unsafe.Pointer(&ptm)))
		if errno == 0 {
			cfd, sfd = int(ptm.cfd), int(ptm.sfd)
			cname, sname = cString(ptm.cn[:]), cString(ptm.sn[:])
		}
	} else {
		var ptm ptmgetOpenBSD
		// PTMGET = _IOR('t', 1, struct ptmget) = 0x40287401.
		ioctl := uintptr(0x40000000) | (unsafe.Sizeof(ptm) << 16) | (uintptr('t') << 8) | 1
		_, _, errno = unix.Syscall(unix.SYS_IOCTL, uintptr(pfd), ioctl, uintptr(unsafe.Pointer(&ptm)))
		if errno == 0 {
			cfd, sfd = int(ptm.cfd), int(ptm.sfd)
			cname, sname = cString(ptm.cn[:]), cString(ptm.sn[:])
		}
	}
	if errno == 0 {
		unix.CloseOnExec(cfd)
		unix.CloseOnExec(sfd)
	}
	syscall.ForkLock.RUnlock()
	if errno != 0 {
		return nil, nil, errno
	}
	return os.NewFile(uintptr(cfd), cname), os.NewFile(uintptr(sfd), sname), nil
}

func getTermios(fd int) (*unix.Termios, error) {
	return unix.IoctlGetTermios(fd, unix.TIOCGETA)
}

func setTermios(fd int, t *unix.Termios) error {
	return unix.IoctlSetTermios(fd, unix.TIOCSETA, t)
}

func getPgrp(fd int) (int, error) {
	v, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	return ioctlPgrp32(v), err
}
