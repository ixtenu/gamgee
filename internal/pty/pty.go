//go:build unix

// Package pty manages Unix pseudo-terminals, child-process working directory
// inspection, and dumb-terminal output sanitization for Gamgee's shell windows.
package pty

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// exitDrainTimeout is how long Read keeps waiting for trailing PTY output
// after the direct child process exits when a background process still holds
// the slave open.
const exitDrainTimeout = 75 * time.Millisecond

// ErrUnsupported is returned on platforms without PTY support.
var ErrUnsupported = errors.New("pty not supported on this platform")

// ErrWriteCanceled is returned by Write when an in-flight write is canceled by
// Interrupt.
var ErrWriteCanceled = errors.New("pty write canceled")

// StartConfig describes a child process to start attached to a new PTY.
type StartConfig struct {
	Path string
	Args []string
	Dir  string
	Env  []string
	Cols int
	Rows int
}

// PTY is a running child process attached to a pseudo-terminal master.
type PTY struct {
	master    *os.File
	mfd       int
	slaveName string
	cmd       *exec.Cmd
	pid       int

	closeR int
	closeW int
	intrR  int
	intrW  int
	exitR  int
	exitW  int

	mu       sync.Mutex
	cond     *sync.Cond
	closed   bool
	inUse    int
	eof      atomic.Bool
	exitAt   atomic.Int64
	writeMu  sync.Mutex
	writeGen atomic.Uint64
	writing  atomic.Int32

	exited   chan struct{}
	waitCode int
	waitErr  error
}

func makeNonblockPipe() (r, w int, err error) {
	var fds [2]int
	if err := unix.Pipe(fds[:]); err != nil {
		return -1, -1, err
	}
	unix.CloseOnExec(fds[0])
	unix.CloseOnExec(fds[1])
	if err := unix.SetNonblock(fds[0], true); err != nil {
		_ = unix.Close(fds[0])
		_ = unix.Close(fds[1])
		return -1, -1, err
	}
	if err := unix.SetNonblock(fds[1], true); err != nil {
		_ = unix.Close(fds[0])
		_ = unix.Close(fds[1])
		return -1, -1, err
	}
	return fds[0], fds[1], nil
}

// Start allocates a PTY, configures its terminal attributes for dumb-terminal
// line discipline, and starts the process described by cfg.
func Start(cfg StartConfig) (*PTY, error) {
	master, slave, err := openPTY()
	if err != nil {
		return nil, err
	}
	if err := initSlaveTermios(int(slave.Fd())); err != nil {
		master.Close()
		slave.Close()
		return nil, err
	}
	cols, rows := cfg.Cols, cfg.Rows
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	_ = setWinsize(int(slave.Fd()), cols, rows)

	mfd := int(master.Fd())
	if err := unix.SetNonblock(mfd, true); err != nil {
		master.Close()
		slave.Close()
		return nil, err
	}
	closeR, closeW, err := makeNonblockPipe()
	if err != nil {
		master.Close()
		slave.Close()
		return nil, err
	}
	intrR, intrW, err := makeNonblockPipe()
	if err != nil {
		_ = unix.Close(closeR)
		_ = unix.Close(closeW)
		master.Close()
		slave.Close()
		return nil, err
	}
	exitR, exitW, err := makeNonblockPipe()
	if err != nil {
		_ = unix.Close(closeR)
		_ = unix.Close(closeW)
		_ = unix.Close(intrR)
		_ = unix.Close(intrW)
		master.Close()
		slave.Close()
		return nil, err
	}

	cmd := &exec.Cmd{
		Path:   cfg.Path,
		Args:   cfg.Args,
		Dir:    cfg.Dir,
		Env:    cfg.Env,
		Stdin:  slave,
		Stdout: slave,
		Stderr: slave,
		SysProcAttr: &syscall.SysProcAttr{
			Setsid:  true,
			Setctty: true,
			Ctty:    0,
		},
	}
	if err := cmd.Start(); err != nil {
		_ = unix.Close(closeR)
		_ = unix.Close(closeW)
		_ = unix.Close(intrR)
		_ = unix.Close(intrW)
		_ = unix.Close(exitR)
		_ = unix.Close(exitW)
		master.Close()
		slave.Close()
		return nil, err
	}
	sname := slave.Name()
	// Close the parent's copy of the slave asynchronously so a fast child
	// that writes output and exits before this line cannot make our close
	// the last close of the slave and block in the kernel's TTY drain wait
	// (e.g., NetBSD's 5-second ttywait timeout) before the caller starts
	// reading from master.
	go slave.Close()
	p := &PTY{
		master:    master,
		mfd:       mfd,
		slaveName: sname,
		cmd:       cmd,
		pid:       cmd.Process.Pid,
		closeR:    closeR,
		closeW:    closeW,
		intrR:     intrR,
		intrW:     intrW,
		exitR:     exitR,
		exitW:     exitW,
		exited:    make(chan struct{}),
	}
	p.cond = sync.NewCond(&p.mu)
	go p.reap()
	return p, nil
}

func initSlaveTermios(fd int) error {
	t, err := getTermios(fd)
	if err != nil {
		return err
	}
	t.Iflag |= unix.ICRNL
	t.Oflag &^= unix.ONLCR
	t.Lflag |= unix.ICANON | unix.ECHO | unix.ISIG
	t.Cc[unix.VINTR] = 0x03
	t.Cc[unix.VEOF] = 0x04
	t.Cc[unix.VERASE] = 0x7f
	return setTermios(fd, t)
}

func setWinsize(fd, cols, rows int) error {
	cols = min(max(cols, 1), 65535)
	rows = min(max(rows, 1), 65535)
	return unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{
		Row: uint16(rows),
		Col: uint16(cols),
	})
}

func (p *PTY) acquireFD() (int, bool) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return -1, false
	}
	p.inUse++
	fd := p.mfd
	p.mu.Unlock()
	return fd, true
}

func (p *PTY) releaseFD() {
	p.mu.Lock()
	p.inUse--
	if p.inUse == 0 && p.closed {
		p.cond.Broadcast()
	}
	p.mu.Unlock()
}

// WriteGen returns the current write-cancellation generation.  Passing it to
// WriteChecked or SendEOFChecked aborts the operation if Interrupt has since
// incremented the generation.
func (p *PTY) WriteGen() uint64 { return p.writeGen.Load() }

func (p *PTY) cancelWrites() bool {
	p.writeGen.Add(1)
	active := p.writing.Load() > 0
	p.mu.Lock()
	if !p.closed && p.intrW >= 0 {
		_, _ = unix.Write(p.intrW, []byte{1})
	}
	p.mu.Unlock()
	return active
}

// Pid returns the child process ID.
func (p *PTY) Pid() int { return p.pid }

// Read reads output from the PTY master.
func (p *PTY) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	mfd, ok := p.acquireFD()
	if !ok {
		p.eof.Store(true)
		return 0, os.ErrClosed
	}
	defer p.releaseFD()

	hup := false
	for {
		n, err := unix.Read(mfd, b)
		if n > 0 {
			return n, nil
		}
		if err == nil {
			p.eof.Store(true)
			return 0, io.EOF
		}
		if err == unix.EINTR {
			continue
		}
		if err != unix.EAGAIN && err != unix.EWOULDBLOCK {
			p.eof.Store(true)
			return 0, err
		}
		if hup {
			p.eof.Store(true)
			return 0, io.EOF
		}
		timeout := -1
		var fds []unix.PollFd
		if exitNano := p.exitAt.Load(); exitNano != 0 {
			rem := time.Until(time.Unix(0, exitNano).Add(exitDrainTimeout))
			if rem <= 0 {
				p.eof.Store(true)
				return 0, io.EOF
			}
			timeout = max(int(rem.Milliseconds()), 1)
			fds = []unix.PollFd{
				{Fd: int32(mfd), Events: unix.POLLIN},
				{Fd: int32(p.closeR), Events: unix.POLLIN},
			}
		} else {
			fds = []unix.PollFd{
				{Fd: int32(mfd), Events: unix.POLLIN},
				{Fd: int32(p.closeR), Events: unix.POLLIN},
				{Fd: int32(p.exitR), Events: unix.POLLIN},
			}
		}
		for {
			_, perr := unix.Poll(fds, timeout)
			if perr == unix.EINTR {
				if timeout > 0 {
					rem := time.Until(time.Unix(0, p.exitAt.Load()).Add(exitDrainTimeout))
					if rem <= 0 {
						break
					}
					timeout = max(int(rem.Milliseconds()), 1)
				}
				continue
			}
			if perr != nil {
				p.eof.Store(true)
				return 0, perr
			}
			break
		}
		if fds[1].Revents != 0 {
			p.eof.Store(true)
			return 0, os.ErrClosed
		}
		hup = fds[0].Revents&unix.POLLIN == 0 && fds[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0
	}
}

// Write writes input to the PTY master.  It may be canceled mid-write by
// Interrupt or unblocked by Close or Hangup.
func (p *PTY) Write(b []byte) (int, error) {
	return p.WriteChecked(p.writeGen.Load(), b)
}

// WriteChecked writes input to the PTY master unless Interrupt has advanced
// the write generation past gen.
func (p *PTY) WriteChecked(gen uint64, b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	p.writing.Add(1)
	defer p.writing.Add(-1)

	p.writeMu.Lock()
	defer p.writeMu.Unlock()

	if p.writeGen.Load() != gen {
		return 0, ErrWriteCanceled
	}
	mfd, ok := p.acquireFD()
	if !ok {
		return 0, os.ErrClosed
	}
	defer p.releaseFD()

	written := 0
	rem := b
	hup := false
	for len(rem) > 0 {
		if p.writeGen.Load() != gen {
			return written, ErrWriteCanceled
		}
		n, err := unix.Write(mfd, rem)
		if n > 0 {
			written += n
			rem = rem[n:]
			hup = false
			if len(rem) == 0 {
				return written, nil
			}
		}
		if err == unix.EINTR {
			continue
		}
		if err != nil && err != unix.EAGAIN && err != unix.EWOULDBLOCK {
			return written, err
		}
		if hup {
			return written, unix.EIO
		}
		if p.writeGen.Load() != gen {
			return written, ErrWriteCanceled
		}
		fds := []unix.PollFd{
			{Fd: int32(mfd), Events: unix.POLLOUT},
			{Fd: int32(p.closeR), Events: unix.POLLIN},
			{Fd: int32(p.intrR), Events: unix.POLLIN},
		}
		for {
			_, perr := unix.Poll(fds, -1)
			if perr == unix.EINTR {
				continue
			}
			if perr != nil {
				return written, perr
			}
			break
		}
		if fds[1].Revents != 0 {
			return written, os.ErrClosed
		}
		if fds[2].Revents != 0 {
			var drain [64]byte
			for {
				if _, derr := unix.Read(p.intrR, drain[:]); derr != nil {
					break
				}
			}
			if p.writeGen.Load() != gen {
				return written, ErrWriteCanceled
			}
		}
		hup = fds[0].Revents&unix.POLLOUT == 0 && fds[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0
	}
	return written, nil
}

// SetSize updates the PTY window dimensions and delivers SIGWINCH to the
// foreground process group.
func (p *PTY) SetSize(cols, rows int) error {
	mfd, ok := p.acquireFD()
	if !ok {
		return os.ErrClosed
	}
	defer p.releaseFD()
	return setWinsize(mfd, cols, rows)
}

// EchoEnabled reports whether the PTY's ECHO flag is currently set.
func (p *PTY) EchoEnabled() bool {
	mfd, ok := p.acquireFD()
	if !ok {
		return true
	}
	defer p.releaseFD()
	t, err := p.getTermiosFD(mfd)
	if err != nil {
		return true
	}
	return t.Lflag&unix.ECHO != 0
}

// PasswordMode reports whether the PTY appears to be waiting for hidden input
// such as a password or passphrase.  Standard password readers (sudo, ssh,
// passwd, getpass, stty -echo) keep ICANON enabled while clearing ECHO.  Raw
// password readers (such as Go's x/term.ReadPassword or bash's read -s) clear
// both ICANON and ECHO, which otherwise looks identical to GNU readline sitting
// at a shell prompt; for that case, promptHint must be true (indicating that
// the most recent prompt line ended with a password/passphrase colon prompt).
func (p *PTY) PasswordMode(promptHint bool) bool {
	mfd, ok := p.acquireFD()
	if !ok {
		return false
	}
	defer p.releaseFD()
	t, err := p.getTermiosFD(mfd)
	if err != nil {
		return false
	}
	if t.Lflag&unix.ECHO != 0 {
		return false
	}
	if t.Lflag&unix.ICANON != 0 {
		return true
	}
	return promptHint
}

// ccDisabled reports whether c is a disabled termios c_cc entry: 0 on Linux or
// _POSIX_VDISABLE (0xff) on BSD and macOS (for example, FreeBSD sh's libedit
// sets VEOF to 0xff while waiting at an interactive prompt).
func ccDisabled(c byte) bool {
	return c == 0 || c == 0xff
}

// EraseByte returns the PTY's configured VERASE character (defaulting to DEL).
func (p *PTY) EraseByte() byte {
	mfd, ok := p.acquireFD()
	if !ok {
		return 0x7f
	}
	defer p.releaseFD()
	t, err := p.getTermiosFD(mfd)
	if err != nil || ccDisabled(t.Cc[unix.VERASE]) {
		return 0x7f
	}
	return t.Cc[unix.VERASE]
}

// ForegroundPgid returns the PTY's foreground process group ID, or the child's
// own PID if unavailable.
func (p *PTY) ForegroundPgid() int {
	mfd, ok := p.acquireFD()
	if !ok {
		return p.pid
	}
	defer p.releaseFD()
	if pgid, err := p.getPgrpFD(mfd); err == nil && pgid > 0 {
		return pgid
	}
	return p.pid
}

// CWD inspects the OS for the current working directory of the PTY's foreground
// process group leader, falling back to the shell child process itself.
func (p *PTY) CWD() string {
	if p.exitAt.Load() != 0 {
		return ""
	}
	fg := p.ForegroundPgid()
	if fg > 0 && fg != p.pid {
		if dir := ProcessCWD(fg); dir != "" {
			return dir
		}
	}
	return ProcessCWD(p.pid)
}

// Interrupt delivers SIGINT to the PTY's foreground process group without
// blocking behind a stalled Write.  It cancels any in-flight Write first; when
// ISIG is enabled and no write was active, it writes the PTY's VINTR byte
// non-blockingly (flushing unread slave input where supported so VINTR is not
// stranded behind a full input buffer), falling back to signaling the
// foreground process group directly if a write was active or the write fails.
func (p *PTY) Interrupt() error {
	wasWriting := p.cancelWrites()

	mfd, ok := p.acquireFD()
	if !ok {
		return os.ErrClosed
	}
	defer p.releaseFD()

	t, err := p.getTermiosFD(mfd)
	fg := p.pid
	if pg, perr := p.getPgrpFD(mfd); perr == nil && pg > 0 {
		fg = pg
	}
	if err == nil && t.Lflag&unix.ISIG != 0 && !ccDisabled(t.Cc[unix.VINTR]) {
		if t.Lflag&unix.NOFLSH == 0 {
			p.flushSlaveInput()
		}
		if !wasWriting {
			if _, werr := unix.Write(mfd, []byte{t.Cc[unix.VINTR]}); werr == nil {
				return nil
			}
		}
	}
	kerr := unix.Kill(-fg, unix.SIGINT)
	if kerr != nil && err == nil && t.Lflag&unix.ISIG != 0 && !ccDisabled(t.Cc[unix.VINTR]) {
		if _, werr := unix.Write(mfd, []byte{t.Cc[unix.VINTR]}); werr == nil {
			return nil
		}
	}
	return kerr
}

// SendEOF writes the PTY's VEOF byte.  When atLineStart is false, VEOF is sent
// twice so a canonical reader receives both the partial line and EOF.
func (p *PTY) SendEOF(atLineStart bool) error {
	return p.SendEOFChecked(p.writeGen.Load(), atLineStart)
}

// SendEOFChecked writes the PTY's VEOF byte unless Interrupt has advanced the
// write generation past gen.
func (p *PTY) SendEOFChecked(gen uint64, atLineStart bool) error {
	mfd, ok := p.acquireFD()
	if !ok {
		return os.ErrClosed
	}
	veof := byte(0x04)
	// c_cc[VEOF] is only meaningful in canonical mode; on System V /
	// Solaris / illumos, VEOF shares its slot with VMIN, so reading VEOF
	// while a raw-mode shell (such as ksh93) has cleared ICANON returns
	// VMIN (typically 0x01) instead of ^D.
	if t, err := p.getTermiosFD(mfd); err == nil && t.Lflag&unix.ICANON != 0 && !ccDisabled(t.Cc[unix.VEOF]) {
		veof = t.Cc[unix.VEOF]
	}
	p.releaseFD()
	if atLineStart {
		_, err := p.WriteChecked(gen, []byte{veof})
		return err
	}
	_, err := p.WriteChecked(gen, []byte{veof, veof})
	return err
}

func (p *PTY) closeMaster(hangup bool) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	fg := 0
	if hangup {
		if pg, err := p.getPgrpFD(p.mfd); err == nil && pg > 0 {
			fg = pg
		}
	}
	p.closed = true
	_ = unix.Close(p.closeW)
	p.closeW = -1
	for p.inUse > 0 {
		p.cond.Wait()
	}
	err := p.master.Close()
	_ = unix.Close(p.closeR)
	_ = unix.Close(p.intrR)
	_ = unix.Close(p.intrW)
	_ = unix.Close(p.exitR)
	if p.exitW >= 0 {
		_ = unix.Close(p.exitW)
		p.exitW = -1
	}
	p.closeR, p.intrR, p.intrW, p.exitR = -1, -1, -1, -1
	p.mu.Unlock()

	if hangup && p.exitAt.Load() == 0 {
		if fg > 0 && fg != p.pid {
			_ = unix.Kill(-fg, unix.SIGHUP)
		}
		if p.pid > 0 {
			_ = unix.Kill(-p.pid, unix.SIGHUP)
		}
	}
	return err
}

// Hangup sends SIGHUP to the PTY's foreground process group and child process
// group, then closes the master file descriptor.
func (p *PTY) Hangup() error {
	return p.closeMaster(true)
}

// Close closes the PTY master file descriptor without explicitly signaling the
// child (closing the master still delivers SIGHUP via the kernel if the child
// has not exited).
func (p *PTY) Close() error {
	return p.closeMaster(false)
}

func (p *PTY) reap() {
	err := p.cmd.Wait()
	p.waitErr = err
	if p.cmd.ProcessState != nil {
		if ws, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus); ok {
			if ws.Signaled() {
				p.waitCode = 128 + int(ws.Signal())
			} else {
				p.waitCode = ws.ExitStatus()
			}
		} else {
			p.waitCode = p.cmd.ProcessState.ExitCode()
		}
	} else if err != nil {
		p.waitCode = 1
	}
	p.exitAt.Store(time.Now().UnixNano())
	close(p.exited)

	p.mu.Lock()
	if p.exitW >= 0 {
		_ = unix.Close(p.exitW)
		p.exitW = -1
	}
	p.mu.Unlock()
}

// Wait waits for the child process to exit and returns its exit status (or
// 128+signal when terminated by a signal).  Subsequent calls return the cached
// result.
func (p *PTY) Wait() (int, error) {
	<-p.exited
	return p.waitCode, p.waitErr
}
