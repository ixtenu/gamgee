//go:build openbsd || netbsd

package pty

import (
	"bytes"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ptmget matches struct ptmget from <sys/tty.h> on OpenBSD and NetBSD.
type ptmget struct {
	cfd int32
	sfd int32
	cn  [16]byte
	sn  [16]byte
}

func openPTY() (master, slave *os.File, err error) {
	pfd, err := unix.Open("/dev/ptm", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	defer unix.Close(pfd)
	var ptm ptmget
	// PTMGET is _IOR('t', 1, struct ptmget) on OpenBSD and _IOR('t', 70, ...)
	// on NetBSD.
	num := uintptr(1)
	if runtime.GOOS == "netbsd" {
		num = 70
	}
	ptmgetIoctl := uintptr(0x40000000) | (unsafe.Sizeof(ptm) << 16) | (uintptr('t') << 8) | num
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(pfd), ptmgetIoctl, uintptr(unsafe.Pointer(&ptm))); errno != 0 {
		return nil, nil, errno
	}
	unix.CloseOnExec(int(ptm.cfd))
	unix.CloseOnExec(int(ptm.sfd))
	cname := string(ptm.cn[:max(bytes.IndexByte(ptm.cn[:], 0), 0)])
	sname := string(ptm.sn[:max(bytes.IndexByte(ptm.sn[:], 0), 0)])
	return os.NewFile(uintptr(ptm.cfd), cname), os.NewFile(uintptr(ptm.sfd), sname), nil
}

func getTermios(fd int) (*unix.Termios, error) {
	return unix.IoctlGetTermios(fd, unix.TIOCGETA)
}

func setTermios(fd int, t *unix.Termios) error {
	return unix.IoctlSetTermios(fd, unix.TIOCSETA, t)
}

func getPgrp(fd int) (int, error) {
	return unix.IoctlGetInt(fd, unix.TIOCGPGRP)
}
