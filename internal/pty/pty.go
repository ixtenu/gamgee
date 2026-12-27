//go:build unix

// Package pty manages Unix pseudo-terminals, child-process working directory
// inspection, and dumb-terminal output sanitization for Gamgee's shell windows.
package pty

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"
)

// ErrUnsupported is returned on platforms without PTY support.
var ErrUnsupported = errors.New("pty not supported on this platform")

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
	slaveName string
	cmd       *exec.Cmd
	pid       int

	mu     sync.Mutex
	closed bool
	eof    atomic.Bool

	waitOnce sync.Once
	waitCode int
	waitErr  error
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
	return &PTY{
		master:    master,
		slaveName: sname,
		cmd:       cmd,
		pid:       cmd.Process.Pid,
	}, nil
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

// Pid returns the child process ID.
func (p *PTY) Pid() int { return p.pid }

// Read reads output from the PTY master.
func (p *PTY) Read(b []byte) (int, error) {
	n, err := p.master.Read(b)
	if err != nil {
		p.eof.Store(true)
	}
	return n, err
}

// Write writes input to the PTY master.
func (p *PTY) Write(b []byte) (int, error) {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return 0, os.ErrClosed
	}
	return p.master.Write(b)
}

// SetSize updates the PTY window dimensions and delivers SIGWINCH to the
// foreground process group.
func (p *PTY) SetSize(cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return os.ErrClosed
	}
	return setWinsize(int(p.master.Fd()), cols, rows)
}

// EchoEnabled reports whether the PTY's ECHO flag is currently set.
func (p *PTY) EchoEnabled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return true
	}
	t, err := p.getTermios()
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
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	t, err := p.getTermios()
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
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0x7f
	}
	t, err := p.getTermios()
	if err != nil || ccDisabled(t.Cc[unix.VERASE]) {
		return 0x7f
	}
	return t.Cc[unix.VERASE]
}

// ForegroundPgid returns the PTY's foreground process group ID, or the child's
// own PID if unavailable.
func (p *PTY) ForegroundPgid() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return p.pid
	}
	if pgid, err := p.getPgrp(); err == nil && pgid > 0 {
		return pgid
	}
	return p.pid
}

// CWD inspects the OS for the current working directory of the PTY's foreground
// process group leader, falling back to the shell child process itself.
func (p *PTY) CWD() string {
	fg := p.ForegroundPgid()
	if fg > 0 && fg != p.pid {
		if dir := ProcessCWD(fg); dir != "" {
			return dir
		}
	}
	return ProcessCWD(p.pid)
}

// Interrupt delivers SIGINT to the PTY's foreground process group.  When ISIG
// is enabled, it writes the PTY's VINTR byte so the line discipline flushes any
// partial canonical input; otherwise it signals the foreground process group
// directly.
func (p *PTY) Interrupt() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return os.ErrClosed
	}
	t, err := p.getTermios()
	fg := p.pid
	if pg, perr := p.getPgrp(); perr == nil && pg > 0 {
		fg = pg
	}
	p.mu.Unlock()
	if err == nil && t.Lflag&unix.ISIG != 0 && !ccDisabled(t.Cc[unix.VINTR]) {
		_, werr := p.Write([]byte{t.Cc[unix.VINTR]})
		return werr
	}
	return unix.Kill(-fg, unix.SIGINT)
}

// SendEOF writes the PTY's VEOF byte.  When atLineStart is false, VEOF is sent
// twice so a canonical reader receives both the partial line and EOF.
func (p *PTY) SendEOF(atLineStart bool) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return os.ErrClosed
	}
	veof := byte(0x04)
	// c_cc[VEOF] is only meaningful in canonical mode; on System V /
	// Solaris / illumos, VEOF shares its slot with VMIN, so reading VEOF
	// while a raw-mode shell (such as ksh93) has cleared ICANON returns
	// VMIN (typically 0x01) instead of ^D.
	if t, err := p.getTermios(); err == nil && t.Lflag&unix.ICANON != 0 && !ccDisabled(t.Cc[unix.VEOF]) {
		veof = t.Cc[unix.VEOF]
	}
	p.mu.Unlock()
	if atLineStart {
		_, err := p.Write([]byte{veof})
		return err
	}
	_, err := p.Write([]byte{veof, veof})
	return err
}

// Hangup sends SIGHUP to the PTY's foreground process group and child process
// group, then closes the master file descriptor.
func (p *PTY) Hangup() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	fg := 0
	if pg, err := p.getPgrp(); err == nil && pg > 0 {
		fg = pg
	}
	p.closed = true
	err := p.master.Close()
	p.mu.Unlock()

	if fg > 0 && fg != p.pid {
		_ = unix.Kill(-fg, unix.SIGHUP)
	}
	if p.pid > 0 {
		_ = unix.Kill(-p.pid, unix.SIGHUP)
	}
	return err
}

// Close closes the PTY master file descriptor without explicitly signaling the
// child (closing the master still delivers SIGHUP via the kernel if the child
// has not exited).
func (p *PTY) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	err := p.master.Close()
	p.mu.Unlock()
	return err
}

// Wait waits for the child process to exit and returns its exit status (or
// 128+signal when terminated by a signal).  Subsequent calls return the cached
// result.
func (p *PTY) Wait() (int, error) {
	p.waitOnce.Do(func() {
		err := p.cmd.Wait()
		p.waitErr = err
		if p.cmd.ProcessState != nil {
			if ws, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus); ok {
				if ws.Signaled() {
					p.waitCode = 128 + int(ws.Signal())
					return
				}
				p.waitCode = ws.ExitStatus()
				return
			}
			p.waitCode = p.cmd.ProcessState.ExitCode()
			return
		}
		if err != nil {
			p.waitCode = 1
		}
	})
	return p.waitCode, p.waitErr
}
