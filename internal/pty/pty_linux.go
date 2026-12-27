//go:build linux

package pty

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func openPTY() (master, slave *os.File, err error) {
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	master = os.NewFile(uintptr(mfd), "/dev/ptmx")
	if err := unix.IoctlSetPointerInt(mfd, unix.TIOCSPTLCK, 0); err != nil {
		master.Close()
		return nil, nil, err
	}
	n, err := unix.IoctlGetUint32(mfd, unix.TIOCGPTN)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	sname := fmt.Sprintf("/dev/pts/%d", n)
	sfd, err := unix.Open(sname, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	slave = os.NewFile(uintptr(sfd), sname)
	return master, slave, nil
}

func getTermios(fd int) (*unix.Termios, error) {
	return unix.IoctlGetTermios(fd, unix.TCGETS)
}

func setTermios(fd int, t *unix.Termios) error {
	return unix.IoctlSetTermios(fd, unix.TCSETS, t)
}

func getPgrp(fd int) (int, error) {
	v, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	return ioctlPgrp32(v), err
}

// flushSlaveInput discards unread bytes queued on the slave side of the PTY so
// a subsequent non-blocking VINTR write reaches the line discipline instead of
// stalling behind a full n_tty read buffer.
func (p *PTY) flushSlaveInput() bool {
	if p.eof.Load() || p.slaveName == "" {
		return false
	}
	sfd, err := unix.Open(p.slaveName, unix.O_RDONLY|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	err = unix.IoctlSetInt(sfd, unix.TCFLSH, unix.TCIFLUSH)
	_ = unix.Close(sfd)
	return err == nil
}
