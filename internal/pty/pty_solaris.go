//go:build solaris

package pty

import (
	"fmt"
	"os"
	"os/user"
	"runtime"
	"strconv"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// STREAMS ioctl commands from <sys/stropts.h>.
	iPush = ('S' << 8) | 2 // I_PUSH
	iStr  = ('S' << 8) | 8 // I_STR

	// Pseudo-terminal manager commands from <sys/ptms.h>.
	isPtm   = ('P' << 8) | 1 // ISPTM
	unlkPt  = ('P' << 8) | 2 // UNLKPT
	ownerPt = ('P' << 8) | 5 // OWNERPT
)

// ptOwn matches struct pt_own from <sys/ptms.h>.
type ptOwn struct {
	ruid uint32
	rgid uint32
}

var (
	ttyGIDOnce sync.Once
	ttyGIDVal  uint32
)

func ttyGID() uint32 {
	ttyGIDOnce.Do(func() {
		ttyGIDVal = uint32(os.Getgid())
		if g, err := user.LookupGroup("tty"); err == nil {
			if n, err := strconv.ParseUint(g.Gid, 10, 32); err == nil {
				ttyGIDVal = uint32(n)
			}
		}
	})
	return ttyGIDVal
}

func openPTY() (master, slave *os.File, err error) {
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	master = os.NewFile(uintptr(mfd), "/dev/ptmx")

	// Verify the cloned device is a ptm manager (ISPTM), grant ownership to
	// the calling user and the "tty" group (OWNERPT), and unlock the slave
	// (UNLKPT), matching libc's grantpt(3C) and unlockpt(3C).
	if _, err := unix.IoctlSetStrioctlRetInt(mfd, iStr, &unix.Strioctl{Cmd: isPtm}); err != nil {
		master.Close()
		return nil, nil, err
	}
	own := ptOwn{ruid: uint32(os.Getuid()), rgid: ttyGID()}
	_, err = unix.IoctlSetStrioctlRetInt(mfd, iStr, &unix.Strioctl{
		Cmd: ownerPt,
		Len: int32(unsafe.Sizeof(own)),
		Dp:  (*int8)(unsafe.Pointer(&own)),
	})
	runtime.KeepAlive(&own)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	if _, err := unix.IoctlSetStrioctlRetInt(mfd, iStr, &unix.Strioctl{Cmd: unlkPt}); err != nil {
		master.Close()
		return nil, nil, err
	}

	var st unix.Stat_t
	if err := unix.Fstat(mfd, &st); err != nil {
		master.Close()
		return nil, nil, err
	}
	sname := fmt.Sprintf("/dev/pts/%d", unix.Minor(st.Rdev))
	sfd, err := unix.Open(sname, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	// Push the STREAMS terminal emulation, line discipline, and BSD
	// compatibility modules onto the slave stream so TCGETS/TCSETS,
	// TIOCGWINSZ/TIOCSWINSZ, and TIOCGPGRP work on the subsidiary device.
	for _, mod := range []string{"ptem", "ldterm", "ttcompat"} {
		if err := unix.IoctlSetString(sfd, iPush, mod); err != nil {
			unix.Close(sfd)
			master.Close()
			return nil, nil, err
		}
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

// On Solaris/illumos STREAMS PTYs, ptem and ldterm live on the slave stream, so
// TCGETS and TIOCGPGRP fail on the master fd.  Briefly open the slave device
// (without holding it across child exit, which would suppress master EOF) to
// inspect the live line discipline and foreground process group.
func (p *PTY) probeSlave() (int, error) {
	if p.eof.Load() || p.slaveName == "" {
		return -1, os.ErrClosed
	}
	return unix.Open(p.slaveName, unix.O_RDONLY|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
}

func (p *PTY) getTermiosFD(_ int) (*unix.Termios, error) {
	fd, err := p.probeSlave()
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	return getTermios(fd)
}

func (p *PTY) getPgrpFD(_ int) (int, error) {
	fd, err := p.probeSlave()
	if err != nil {
		return 0, err
	}
	defer unix.Close(fd)
	return getPgrp(fd)
}
