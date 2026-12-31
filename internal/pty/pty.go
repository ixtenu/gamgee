//go:build unix

// Package pty manages Unix pseudo-terminals, child-process working directory
// inspection, and dumb-terminal output sanitization for Gamgee's shell windows.
package pty

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"runtime"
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

// readBufLimit caps how much unread master output Start's background reader
// buffers before pausing master reads to apply backpressure to the child.
const readBufLimit = 256 * 1024

// On macOS, XNU's 4.4BSD ptcwrite does not apply backpressure once the slave
// restores ICANON while unread bytes from a prior raw-mode read (such as
// bash/readline exiting a line) remain in t_rawq with t_canq empty; instead
// ttyinput silently drops bytes past TTYHOG (1024).  Pacing larger writes into
// small newline-aligned chunks lets the slave drain t_rawq across ICANON
// transitions without overflowing TTYHOG.
const (
	darwinWriteChunk = 256
	darwinWriteDelay = 15 * time.Millisecond
)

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

	mu        sync.Mutex
	cond      *sync.Cond
	closed    bool
	inUse     int
	eof       atomic.Bool
	exitAt    atomic.Pointer[time.Time]
	exitTimer *time.Timer
	writeMu   sync.Mutex
	nbMu      sync.Mutex
	writeGen  atomic.Uint64
	writing   atomic.Int32

	readMu     sync.Mutex
	readCond   *sync.Cond
	readBuf    []byte
	readOff    int
	readErr    error
	readClosed bool

	exited   chan struct{}
	waitCode int
	waitErr  error
}

func makeNonblockPipe() (r, w int, err error) {
	var fds [2]int
	syscall.ForkLock.RLock()
	err = unix.Pipe(fds[:])
	if err == nil {
		unix.CloseOnExec(fds[0])
		unix.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return -1, -1, err
	}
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

// ioctlPgrp32 extracts the 32-bit pid_t returned by unix.IoctlGetInt(...,
// unix.TIOCGPGRP).  unix.IoctlGetInt passes &int (64 bits on 64-bit
// platforms), so on 64-bit big-endian architectures a non-zero 32-bit pid_t
// lands in the upper 32 bits while the low 32 bits remain zero.
func ioctlPgrp32(v int) int {
	if v64 := int64(v); v64 > math.MaxInt32 && v64&0xffffffff == 0 {
		return int(v64 >> 32)
	}
	return v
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
	if err := initMasterFD(mfd); err != nil {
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

	p := &PTY{
		master:    master,
		mfd:       mfd,
		slaveName: slave.Name(),
		closeR:    closeR,
		closeW:    closeW,
		intrR:     intrR,
		intrW:     intrW,
		exitR:     exitR,
		exitW:     exitW,
		exited:    make(chan struct{}),
	}
	p.cond = sync.NewCond(&p.mu)
	p.readCond = sync.NewCond(&p.readMu)

	// Start draining the PTY master before spawning the child so output
	// from a fast-exiting session leader is read before FreeBSD's
	// VOP_REVOKE on exit can flush unread bytes in the kernel queue.
	pumpReady := make(chan struct{})
	go p.pumpRead(pumpReady)
	<-pumpReady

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
		_ = p.Close()
		_ = slave.Close()
		return nil, err
	}
	p.cmd = cmd
	p.pid = cmd.Process.Pid
	if runtime.GOOS == "netbsd" {
		// On NetBSD, if a fast child writes more than readBufLimit and
		// exits before Read drains it, a synchronous last close of
		// slave can block in the kernel's 5-second ttywait drain wait.
		go slave.Close()
	} else {
		// Close slave synchronously so the parent stops holding a
		// reference to the controlling TTY as quickly as possible (on
		// FreeBSD, holding slave across a session leader's exit lets
		// VOP_REVOKE discard queued output).
		_ = slave.Close()
	}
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

func (p *PTY) appendRead(data []byte) {
	p.readMu.Lock()
	if !p.readClosed {
		p.readBuf = append(p.readBuf, data...)
	}
	p.readCond.Broadcast()
	p.readMu.Unlock()
}

func (p *PTY) finishRead(err error) {
	p.eof.Store(true)
	p.readMu.Lock()
	if p.readErr == nil {
		p.readErr = err
	}
	p.readCond.Broadcast()
	p.readMu.Unlock()
}

// pumpRead drains the PTY master into p.readBuf until EOF, an I/O error, or
// Close/Hangup, pausing while readBuf holds at least readBufLimit unread bytes.
func (p *PTY) pumpRead(ready chan<- struct{}) {
	mfd, ok := p.acquireFD()
	if !ok {
		close(ready)
		p.finishRead(os.ErrClosed)
		return
	}
	defer p.releaseFD()

	var tmp [16384]byte
	hup := false
	close(ready)
	for {
		n, err := unix.Read(mfd, tmp[:])
		if n > 0 {
			hup = false
			p.appendRead(tmp[:n])
			p.readMu.Lock()
			for len(p.readBuf)-p.readOff >= readBufLimit && !p.readClosed {
				p.readCond.Wait()
			}
			closed := p.readClosed
			p.readMu.Unlock()
			if closed {
				p.finishRead(os.ErrClosed)
				return
			}
			continue
		}
		if err == nil {
			p.finishRead(io.EOF)
			return
		}
		if err == unix.EINTR {
			p.readMu.Lock()
			closed := p.readClosed
			p.readMu.Unlock()
			if closed {
				p.finishRead(os.ErrClosed)
				return
			}
			continue
		}
		if err != unix.EAGAIN && err != unix.EWOULDBLOCK {
			p.finishRead(err)
			return
		}
		if hup {
			p.finishRead(io.EOF)
			return
		}
		timeout := -1
		var fds []unix.PollFd
		if exitAt := p.exitAt.Load(); exitAt != nil {
			rem := time.Until(exitAt.Add(exitDrainTimeout))
			if rem <= 0 {
				p.finishRead(io.EOF)
				return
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
					rem := time.Until(p.exitAt.Load().Add(exitDrainTimeout))
					if rem <= 0 {
						break
					}
					timeout = max(int(rem.Milliseconds()), 1)
				}
				continue
			}
			if perr != nil {
				p.finishRead(perr)
				return
			}
			break
		}
		if fds[1].Revents != 0 {
			p.finishRead(os.ErrClosed)
			return
		}
		hup = fds[0].Revents&unix.POLLIN == 0 && fds[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0
	}
}

// Read reads output from the PTY master.
func (p *PTY) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	p.readMu.Lock()
	defer p.readMu.Unlock()
	for len(p.readBuf)-p.readOff == 0 && p.readErr == nil && !p.readClosed {
		p.readCond.Wait()
	}
	if p.readClosed {
		return 0, os.ErrClosed
	}
	if avail := len(p.readBuf) - p.readOff; avail > 0 {
		n := copy(b, p.readBuf[p.readOff:])
		p.readOff += n
		if p.readOff == len(p.readBuf) {
			p.readBuf = p.readBuf[:0]
			p.readOff = 0
		} else if p.readOff >= cap(p.readBuf)/2 {
			rem := copy(p.readBuf, p.readBuf[p.readOff:])
			p.readBuf = p.readBuf[:rem]
			p.readOff = 0
		}
		p.readCond.Broadcast()
		return n, nil
	}
	return 0, p.readErr
}

// Write writes input to the PTY master.  It may be canceled mid-write by
// Interrupt or unblocked by Close or Hangup.
func (p *PTY) Write(b []byte) (int, error) {
	return p.WriteChecked(p.writeGen.Load(), b)
}

// writeChunk returns the prefix of rem to send in one write when chunking is
// enabled (limit > 0).  It caps each write at limit bytes and, when a newline
// falls within that prefix, ends immediately after the last newline so the
// slave finishes line-mode transitions before trailing lines arrive.
func writeChunk(rem []byte, limit int) []byte {
	if limit <= 0 || len(rem) <= limit {
		return rem
	}
	chunk := rem[:limit]
	if nl := bytes.LastIndexByte(chunk, '\n'); nl >= 0 {
		return chunk[:nl+1]
	}
	return chunk
}

func (p *PTY) drainIntr() {
	var drain [64]byte
	for {
		if _, err := unix.Read(p.intrR, drain[:]); err != nil {
			break
		}
	}
}

func (p *PTY) waitWritePace(gen uint64, d time.Duration) error {
	deadline := time.Now().Add(d)
	fds := []unix.PollFd{
		{Fd: int32(p.closeR), Events: unix.POLLIN},
		{Fd: int32(p.intrR), Events: unix.POLLIN},
	}
	for {
		if p.writeGen.Load() != gen {
			return ErrWriteCanceled
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil
		}
		timeout := max(int(rem.Milliseconds()), 1)
		_, err := unix.Poll(fds, timeout)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if fds[0].Revents != 0 {
			return os.ErrClosed
		}
		if fds[1].Revents != 0 {
			p.drainIntr()
			if p.writeGen.Load() != gen {
				return ErrWriteCanceled
			}
			continue
		}
		return nil
	}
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

	chunkLimit := 0
	var chunkDelay time.Duration
	if runtime.GOOS == "darwin" {
		chunkLimit = darwinWriteChunk
		chunkDelay = darwinWriteDelay
	}
	written := 0
	rem := b
	hup := false
	for len(rem) > 0 {
		if p.writeGen.Load() != gen {
			return written, ErrWriteCanceled
		}
		chunk := writeChunk(rem, chunkLimit)
		n, err := p.writeMasterNonblock(mfd, chunk)
		if n > 0 {
			written += n
			rem = rem[n:]
			hup = false
			if len(rem) == 0 {
				return written, nil
			}
			if chunkDelay > 0 && n == len(chunk) {
				if perr := p.waitWritePace(gen, chunkDelay); perr != nil {
					return written, perr
				}
				continue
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
			p.drainIntr()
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
	if p.exitAt.Load() != nil {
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
	fg := 0
	if pg, perr := p.getPgrpFD(mfd); perr == nil && pg > 0 {
		fg = pg
	}
	if fg == 0 && p.exitAt.Load() == nil {
		fg = p.pid
	}
	if err == nil && t.Lflag&unix.ISIG != 0 && !ccDisabled(t.Cc[unix.VINTR]) {
		if t.Lflag&unix.NOFLSH == 0 {
			p.flushSlaveInput()
		}
		if !wasWriting {
			if _, werr := p.writeMasterNonblock(mfd, []byte{t.Cc[unix.VINTR]}); werr == nil {
				return nil
			}
		}
	}
	if fg <= 0 || (fg == p.pid && p.exitAt.Load() != nil) {
		return nil
	}
	kerr := unix.Kill(-fg, unix.SIGINT)
	if kerr != nil && err == nil && t.Lflag&unix.ISIG != 0 && !ccDisabled(t.Cc[unix.VINTR]) {
		if _, werr := p.writeMasterNonblock(mfd, []byte{t.Cc[unix.VINTR]}); werr == nil {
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
	p.readMu.Lock()
	p.readClosed = true
	p.readBuf = nil
	p.readOff = 0
	p.readCond.Broadcast()
	p.readMu.Unlock()
	if p.exitTimer != nil {
		p.exitTimer.Stop()
		p.exitTimer = nil
	}
	p.unblockMasterRead()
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

	if hangup && p.exitAt.Load() == nil {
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
	now := time.Now()
	p.exitAt.Store(&now)
	close(p.exited)

	p.mu.Lock()
	if p.exitW >= 0 {
		_ = unix.Close(p.exitW)
		p.exitW = -1
	}
	p.scheduleExitUnblock()
	p.mu.Unlock()
}

// Wait waits for the child process to exit and returns its exit status (or
// 128+signal when terminated by a signal).  Subsequent calls return the cached
// result.
func (p *PTY) Wait() (int, error) {
	<-p.exited
	return p.waitCode, p.waitErr
}
