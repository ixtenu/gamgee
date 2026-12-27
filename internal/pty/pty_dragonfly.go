//go:build dragonfly

package pty

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// fiodnameArgs matches struct fiodname_args from <sys/filio.h> on
// DragonFly BSD.
type fiodnameArgs struct {
	Name *byte
	Len  uint32
}

func openPTY() (master, slave *os.File, err error) {
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	master = os.NewFile(uintptr(mfd), "/dev/ptmx")
	var buf [128]byte
	arg := fiodnameArgs{Name: &buf[0], Len: uint32(len(buf))}
	// FIODNAME = _IOW('f', 120, struct fiodname_args)
	fiodname := uintptr(0x80000000) | (unsafe.Sizeof(arg) << 16) | (uintptr('f') << 8) | 120
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(mfd), fiodname, uintptr(unsafe.Pointer(&arg))); errno != 0 {
		master.Close()
		return nil, nil, errno
	}
	n := bytes.IndexByte(buf[:], 0)
	if n <= 0 {
		master.Close()
		return nil, nil, errors.New("empty pty device name")
	}
	// FIODNAME reports the master device as "ptm/<N>"; the corresponding
	// slave device is "/dev/pts/<N>", matching DragonFly libc's ptsname(3).
	rest, ok := strings.CutPrefix(string(buf[:n]), "ptm/")
	if !ok || rest == "" {
		master.Close()
		return nil, nil, errors.New("unexpected pty device name")
	}
	sname := "/dev/pts/" + rest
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
