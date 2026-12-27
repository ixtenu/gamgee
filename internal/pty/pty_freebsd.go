//go:build freebsd

package pty

import (
	"bytes"
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

type fiodgnameArg struct {
	Len int32
	Buf *byte
}

func openPTY() (master, slave *os.File, err error) {
	mfd, _, errno := unix.Syscall(unix.SYS_POSIX_OPENPT, uintptr(unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC), 0, 0)
	if errno != 0 {
		return nil, nil, errno
	}
	master = os.NewFile(mfd, "ptmx")
	var buf [128]byte
	arg := fiodgnameArg{Len: int32(len(buf)), Buf: &buf[0]}
	// FIODGNAME = _IOW('f', 120, struct fiodgname_arg)
	fiodgname := uintptr(0x80000000) | (unsafe.Sizeof(arg) << 16) | (uintptr('f') << 8) | 120
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, mfd, fiodgname, uintptr(unsafe.Pointer(&arg))); errno != 0 {
		master.Close()
		return nil, nil, errno
	}
	n := bytes.IndexByte(buf[:], 0)
	if n <= 0 {
		master.Close()
		return nil, nil, errors.New("empty pty slave name")
	}
	sname := "/dev/" + string(buf[:n])
	sfd, err := unix.Open(sname, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	slave = os.NewFile(uintptr(sfd), sname)
	return master, slave, nil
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
