//go:build freebsd

package pty

import (
	"bytes"
	"errors"
	"os"
	"time"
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

// initMasterFD leaves the PTY master blocking on FreeBSD.  When a session
// leader exits while another descriptor still holds the slave open (either the
// parent before slave.Close or a background child), FreeBSD's exit1 skips
// ttydev_close/tty_drain and calls VOP_REVOKE -> tty_flush, discarding any
// unread bytes in ttyoutq.  Waiting in unix.Poll on a non-blocking master must
// re-acquire a Go P before calling unix.Read, letting VOP_REVOKE wipe queued
// output under scheduler contention; a blocking read stays inside ptsdev_read
// and copies output out inside the kernel first.
func initMasterFD(int) error { return nil }

func (p *PTY) writeMasterNonblock(mfd int, b []byte) (int, error) {
	p.nbMu.Lock()
	defer p.nbMu.Unlock()
	if err := unix.SetNonblock(mfd, true); err != nil {
		return 0, err
	}
	n, err := unix.Write(mfd, b)
	_ = unix.SetNonblock(mfd, false)
	return n, err
}

// unblockMasterRead revokes the slave PTY so a blocking ptsdev_read returns
// EOF immediately.  Caller must hold p.mu while p.master is still open, which
// guarantees the pts device name cannot be reassigned yet.
func (p *PTY) unblockMasterRead() {
	if p.slaveName != "" {
		_ = unix.Revoke(p.slaveName)
	}
}

// scheduleExitUnblock arms a fallback timer to revoke the slave if the direct
// child exited without triggering VOP_REVOKE (for example, after detaching from
// its controlling terminal) while a background process still holds the slave
// open.  Caller must hold p.mu.
func (p *PTY) scheduleExitUnblock() {
	if p.closed || p.eof.Load() {
		return
	}
	p.exitTimer = time.AfterFunc(exitDrainTimeout, func() {
		p.mu.Lock()
		if !p.closed && !p.eof.Load() {
			p.unblockMasterRead()
		}
		p.mu.Unlock()
	})
}
