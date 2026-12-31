//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly || solaris

package lineedit

import (
	"io"
	"math"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	enableBracketedPaste  = "\x1b[?2004h"
	disableBracketedPaste = "\x1b[?2004l"
)

// IsTerminal reports whether fd refers to a terminal device.
func IsTerminal(fd uintptr) bool {
	_, err := getTermios(int(fd))
	return err == nil
}

type unixTTY struct {
	in    *os.File
	out   *os.File
	inFd  int
	outFd int

	pipeR int
	pipeW int

	orig      *unix.Termios
	rawActive bool
	useSelect bool

	sigCh    chan os.Signal
	stopSig  chan struct{}
	sigDone  chan struct{}
	stop     <-chan struct{}
	resized  atomic.Bool
	resumed  atomic.Bool
	fatalSig atomic.Int32
}

func newUnixTTY(in, out *os.File) ttyBackend {
	if in == nil || out == nil {
		return nil
	}
	var fds [2]int
	syscall.ForkLock.RLock()
	err := unix.Pipe(fds[:])
	if err == nil {
		unix.CloseOnExec(fds[0])
		unix.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil
	}
	for _, fd := range fds {
		_ = unix.SetNonblock(fd, true)
	}
	return &unixTTY{
		in:    in,
		out:   out,
		inFd:  int(in.Fd()),
		outFd: int(out.Fd()),
		pipeR: fds[0],
		pipeW: fds[1],
	}
}

func ioctlPgrp32(v int) int {
	if v64 := int64(v); v64 > math.MaxInt32 && v64&0xffffffff == 0 {
		return int(v64 >> 32)
	}
	return v
}

func (t *unixTTY) close() error {
	if t.rawActive {
		t.leaveRaw()
	}
	var firstErr error
	if t.pipeR >= 0 {
		if err := unix.Close(t.pipeR); err != nil && firstErr == nil {
			firstErr = err
		}
		t.pipeR = -1
	}
	if t.pipeW >= 0 {
		if err := unix.Close(t.pipeW); err != nil && firstErr == nil {
			firstErr = err
		}
		t.pipeW = -1
	}
	return firstErr
}

func (t *unixTTY) width() int {
	ws, err := unix.IoctlGetWinsize(t.outFd, unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 {
		ws, err = unix.IoctlGetWinsize(t.inFd, unix.TIOCGWINSZ)
	}
	if err != nil || ws.Col == 0 {
		return defaultCols
	}
	return int(ws.Col)
}

func (t *unixTTY) setStop(stop <-chan struct{}) {
	t.stop = stop
}

func (t *unixTTY) stopped() bool {
	if t.stop == nil {
		return false
	}
	select {
	case <-t.stop:
		return true
	default:
		return false
	}
}

func makeRawTermios(orig *unix.Termios) unix.Termios {
	raw := *orig
	raw.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP |
		unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	raw.Oflag &^= unix.OPOST
	raw.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cflag &^= unix.CSIZE | unix.PARENB
	raw.Cflag |= unix.CS8
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	return raw
}

// waitForeground stops the process group with SIGTTOU while it is in the
// background so getTermios does not snapshot another foreground process's
// (such as a shell's) raw terminal settings.
func (t *unixTTY) waitForeground() error {
	if signal.Ignored(unix.SIGTTOU) {
		return nil
	}
	pgrp, err := unix.Getpgid(0)
	if err != nil {
		return nil
	}
	for {
		if t.stopped() {
			return ErrStopped
		}
		fg, err := unix.IoctlGetInt(t.inFd, unix.TIOCGPGRP)
		if err != nil {
			return nil
		}
		if fg = ioctlPgrp32(fg); fg <= 0 || fg == pgrp {
			return nil
		}
		contCh := make(chan os.Signal, 1)
		signal.Notify(contCh, unix.SIGCONT)
		_ = unix.Kill(0, unix.SIGTTOU)
		timer := time.NewTimer(suspendFallback)
		select {
		case <-contCh:
			timer.Stop()
			signal.Stop(contCh)
		case <-t.stop:
			timer.Stop()
			signal.Stop(contCh)
			return ErrStopped
		case <-timer.C:
			signal.Stop(contCh)
			// If SIGTTOU was discarded (orphaned process group), do not
			// spin: let setTermios fail with EIO per POSIX.
			return nil
		}
	}
}

func (t *unixTTY) enterRaw() error {
	// Register signal handling before switching the terminal into raw mode
	// so a termination signal or SIGSTOP/SIGCONT arriving right after
	// setTermios cannot bypass cooked-mode restoration or miss resuming raw
	// mode.
	t.resized.Store(false)
	t.resumed.Store(false)
	t.fatalSig.Store(0)
	t.drainPipe()

	t.sigCh = make(chan os.Signal, 8)
	t.stopSig = make(chan struct{})
	t.sigDone = make(chan struct{})
	if t.stop != nil {
		signal.Notify(t.sigCh, unix.SIGWINCH, unix.SIGCONT)
	} else {
		signal.Notify(t.sigCh, unix.SIGWINCH, unix.SIGCONT, unix.SIGTERM, unix.SIGHUP, unix.SIGINT)
	}
	go t.watchSignals()

	abort := func(err error) error {
		signal.Stop(t.sigCh)
		close(t.stopSig)
		<-t.sigDone
		t.sigCh = nil
		if s := t.fatalSig.Swap(0); s != 0 {
			sig := syscall.Signal(s)
			signal.Reset(sig)
			_ = unix.Kill(os.Getpid(), sig)
			return io.EOF
		}
		return err
	}

	var orig *unix.Termios
	for {
		if t.stopped() {
			return abort(ErrStopped)
		}
		if err := t.waitForeground(); err != nil {
			return abort(err)
		}
		var err error
		orig, err = getTermios(t.inFd)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return abort(err)
		}
		t.resumed.Store(false)
		raw := makeRawTermios(orig)
		if err := setTermios(t.inFd, &raw); err != nil {
			if err == unix.EINTR {
				// On FreeBSD, macOS, and OpenBSD, a SIGTTOU stop
				// followed by fg interrupts tcsetattr with EINTR.
				// Re-check foreground ownership and re-read orig.
				continue
			}
			return abort(err)
		}
		break
	}
	t.orig = orig
	t.rawActive = true
	_, _ = t.out.WriteString(enableBracketedPaste)
	return nil
}

// reenterRaw restores raw mode and bracketed paste after an external stop
// (such as SIGSTOP) and SIGCONT, reusing the original cooked settings saved
// in t.orig rather than overwriting them.
func (t *unixTTY) reenterRaw() error {
	for {
		if t.stopped() {
			return ErrStopped
		}
		if err := t.waitForeground(); err != nil {
			return err
		}
		orig := t.orig
		if orig == nil {
			var err error
			orig, err = getTermios(t.inFd)
			if err != nil {
				if err == unix.EINTR {
					continue
				}
				return err
			}
			t.orig = orig
		}
		t.resumed.Store(false)
		raw := makeRawTermios(orig)
		if err := setTermios(t.inFd, &raw); err != nil {
			if err == unix.EINTR {
				continue
			}
			return err
		}
		break
	}
	_, _ = t.out.WriteString(enableBracketedPaste)
	return nil
}

func (t *unixTTY) leaveRaw() {
	if !t.rawActive {
		return
	}
	if t.sigCh != nil {
		signal.Stop(t.sigCh)
		close(t.stopSig)
		<-t.sigDone
		t.sigCh = nil
	}
	t.drainPipe()
	if t.stopped() {
		if pgrp, err := unix.Getpgid(0); err == nil {
			if fg, err := unix.IoctlGetInt(t.inFd, unix.TIOCGPGRP); err == nil {
				if fg = ioctlPgrp32(fg); fg > 0 && fg != pgrp {
					t.rawActive = false
					return
				}
			}
		}
	}
	_, _ = t.out.WriteString(disableBracketedPaste)
	if t.orig != nil {
		for setTermios(t.inFd, t.orig) == unix.EINTR {
		}
	}
	t.rawActive = false
}

func (t *unixTTY) watchSignals() {
	defer close(t.sigDone)
	var b [1]byte
	for {
		select {
		case sig := <-t.sigCh:
			switch sig {
			case unix.SIGWINCH:
				t.resized.Store(true)
			case unix.SIGCONT:
				t.resumed.Store(true)
			default:
				if s, ok := sig.(syscall.Signal); ok {
					t.fatalSig.CompareAndSwap(0, int32(s))
				}
			}
			_, _ = unix.Write(t.pipeW, b[:])
		case <-t.stop:
			_, _ = unix.Write(t.pipeW, b[:])
			return
		case <-t.stopSig:
			return
		}
	}
}

func (t *unixTTY) drainPipe() {
	if t.pipeR < 0 {
		return
	}
	var buf [64]byte
	for {
		n, err := unix.Read(t.pipeR, buf[:])
		if n <= 0 || err != nil {
			break
		}
	}
}

func (t *unixTTY) poll(timeout time.Duration) error {
	if t.useSelect {
		return t.pollSelect(timeout)
	}
	var deadline time.Time
	if timeout >= 0 {
		deadline = time.Now().Add(timeout)
	}
	for {
		if err := t.checkSignals(); err != nil {
			return err
		}
		ms := -1
		if timeout >= 0 {
			rem := time.Until(deadline)
			if rem <= 0 {
				return errTimeout
			}
			ms = int(rem.Milliseconds())
			if ms == 0 {
				ms = 1
			}
		}
		fds := []unix.PollFd{
			{Fd: int32(t.inFd), Events: unix.POLLIN},
			{Fd: int32(t.pipeR), Events: unix.POLLIN},
		}
		n, err := unix.Poll(fds, ms)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return err
		}
		if fds[1].Revents != 0 {
			t.drainPipe()
			if err := t.checkSignals(); err != nil {
				return err
			}
		}
		if n == 0 {
			return errTimeout
		}
		if fds[0].Revents&unix.POLLIN != 0 {
			return nil
		}
		if fds[0].Revents&(unix.POLLHUP|unix.POLLERR) != 0 {
			return ErrStopped
		}
		if fds[0].Revents&unix.POLLNVAL != 0 {
			// On macOS, poll(2) returns POLLNVAL for /dev/tty; fall back
			// to select(2), which supports /dev/tty (and still returns
			// EBADF if the descriptor is actually invalid).
			t.useSelect = true
			if timeout >= 0 {
				rem := time.Until(deadline)
				if rem <= 0 {
					return errTimeout
				}
				return t.pollSelect(rem)
			}
			return t.pollSelect(-1)
		}
	}
}

func (t *unixTTY) pollSelect(timeout time.Duration) error {
	if t.inFd < 0 || t.inFd >= unix.FD_SETSIZE || t.pipeR < 0 || t.pipeR >= unix.FD_SETSIZE {
		return ErrStopped
	}
	var deadline time.Time
	if timeout >= 0 {
		deadline = time.Now().Add(timeout)
	}
	nfds := max(t.inFd, t.pipeR) + 1
	for {
		if err := t.checkSignals(); err != nil {
			return err
		}
		var tv *unix.Timeval
		if timeout >= 0 {
			rem := time.Until(deadline)
			if rem <= 0 {
				return errTimeout
			}
			v := unix.NsecToTimeval(max(rem.Nanoseconds(), int64(time.Microsecond)))
			tv = &v
		}
		var rfds unix.FdSet
		rfds.Zero()
		rfds.Set(t.inFd)
		rfds.Set(t.pipeR)
		n, err := unix.Select(nfds, &rfds, nil, nil, tv)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			if err == unix.EBADF {
				return ErrStopped
			}
			return err
		}
		if rfds.IsSet(t.pipeR) {
			t.drainPipe()
			if err := t.checkSignals(); err != nil {
				return err
			}
		}
		if n == 0 {
			return errTimeout
		}
		if rfds.IsSet(t.inFd) {
			return nil
		}
	}
}

func (t *unixTTY) checkSignals() error {
	if t.stopped() {
		return ErrStopped
	}
	if s := t.fatalSig.Swap(0); s != 0 {
		sig := syscall.Signal(s)
		t.leaveRaw()
		signal.Reset(sig)
		_ = unix.Kill(os.Getpid(), sig)
		return io.EOF
	}
	if t.resumed.Swap(false) {
		if err := t.reenterRaw(); err != nil {
			return err
		}
		return errResumed
	}
	if t.resized.Swap(false) {
		return errResize
	}
	return nil
}

const suspendFallback = 100 * time.Millisecond

// canSuspend reports whether SIGTSTP can stop this process.  It returns false
// when SIGTSTP is ignored or when this process group is led by the session
// leader (for example, "xterm -e gamgee -d"), which is an orphaned process
// group where Unix silently discards SIGTSTP.
func canSuspend() bool {
	if signal.Ignored(unix.SIGTSTP) {
		return false
	}
	sid, err := unix.Getsid(0)
	if err != nil {
		return true
	}
	pgid, err := unix.Getpgid(0)
	return err != nil || sid != pgid
}

// suspend calls before, restores cooked mode, stops the process group with
// SIGTSTP, and re-enters raw mode once resumed by SIGCONT.  It reports whether
// the process attempted to suspend (false when job control is unavailable).
func (t *unixTTY) suspend(before func()) (bool, error) {
	if !canSuspend() {
		return false, nil
	}
	if before != nil {
		before()
	}
	t.leaveRaw()
	contCh := make(chan os.Signal, 1)
	signal.Notify(contCh, unix.SIGCONT)
	// Signal the entire process group (0), matching terminal ^Z so a parent
	// wrapper in the same job stops with gamgee.
	_ = unix.Kill(0, unix.SIGTSTP)
	timer := time.NewTimer(suspendFallback)
	select {
	case <-contCh:
	case <-t.stop:
	case <-timer.C:
	}
	timer.Stop()
	signal.Stop(contCh)
	return true, t.enterRaw()
}
