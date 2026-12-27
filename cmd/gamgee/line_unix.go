//go:build unix

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/lineedit"
)

// lineStopTimeout is how long interactive line-editor mode waits, after
// SIGHUP or SIGTERM arrives, for the host to finish saving unwritten changes.
var lineStopTimeout = 30 * time.Second

// lineSaveIdle is the idle interval for periodic rescue saves in interactive
// line-editor mode.  It is a variable so tests can shorten it.
var lineSaveIdle = saveIdle

// exitProcess terminates the process when waiting for a shutdown save times
// out or a second termination signal arrives.  Tests may override it.
var exitProcess = os.Exit

// setupInteractiveLine configures interactive terminal handling for line-editor
// mode (-d): signal handling (SIGHUP and SIGTERM save unwritten changes and
// exit; SIGINT interrupts the running command), periodic rescue saving when
// line editing is active, and a startup notice for unclaimed saves.  For
// non-terminal (piped or redirected) input, it does nothing.
func setupInteractiveLine(cfg *core.Config, stdin io.Reader, stdout, stderr io.Writer) (io.Reader, func(), func() os.Signal) {
	inFile, ok := stdin.(*os.File)
	if !ok || !lineedit.IsTerminal(inFile.Fd()) {
		return stdin, func() {}, nil
	}

	stop := make(chan struct{})
	intr := make(chan struct{}, 1)
	cfg.Stop = stop
	cfg.Interrupt = intr
	cfg.NotifySaves = true

	var ed *lineReaderAdapter
	var pr *pollReader
	if ed = openLineEditor(stdin, stdout, stderr); ed != nil {
		ed.ed.SetStop(stop)
		cfg.LineReader = ed
		cfg.SaveIdle = lineSaveIdle
	} else {
		if r, err := newPollReader(inFile, stop, intr); err == nil {
			pr = r
			stdin = pr
		}
	}

	// Ignore SIGPIPE so a broken pipe on stdout or stderr returns EPIPE
	// instead of killing an interactive session, while leaving SIGPIPE at
	// its default disposition in child shell commands.
	pipeCh := make(chan os.Signal, 1)
	signal.Notify(pipeCh, syscall.SIGPIPE)

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)

	runDone := make(chan struct{})
	sigDone := make(chan struct{})
	var stopSig atomic.Int32

	go func() {
		defer close(sigDone)
		for {
			select {
			case sig := <-sigCh:
				if sig == syscall.SIGINT {
					select {
					case intr <- struct{}{}:
					default:
					}
					if pr != nil {
						pr.wake()
					}
					continue
				}
				if s, ok := sig.(syscall.Signal); ok {
					stopSig.Store(int32(s))
				}
				close(stop)
				if pr != nil {
					pr.wake()
				}
				timer := time.NewTimer(lineStopTimeout)
				defer timer.Stop()
				select {
				case <-runDone:
					return
				case <-timer.C:
					fmt.Fprintf(stderr, "gamgee: gave up waiting for unwritten changes to be saved\n")
					exitProcess(1)
					return
				}
			case <-runDone:
				return
			}
		}
	}()

	var stopOnce sync.Once
	stopWatcher := func() {
		stopOnce.Do(func() {
			signal.Stop(sigCh)
			signal.Stop(pipeCh)
			close(runDone)
			<-sigDone
		})
	}

	finish := func() os.Signal {
		stopWatcher()
		if s := stopSig.Load(); s != 0 {
			return syscall.Signal(s)
		}
		return nil
	}

	cleanup := func() {
		stopWatcher()
		if ed != nil {
			_ = ed.Close()
		}
		if pr != nil {
			_ = pr.Close()
		}
	}

	return stdin, cleanup, finish
}

// pollReader wraps an interactive TTY file (such as under TERM=dumb, where
// lineedit is disabled) so blocking reads wake up on stop, interrupt, or TTY
// hangup without setting O_NONBLOCK on standard input.
type pollReader struct {
	f         *os.File
	fd        int
	pipeR     int
	pipeW     int
	stop      <-chan struct{}
	intr      <-chan struct{}
	useSelect bool

	mu     sync.Mutex
	closed bool
}

func newPollReader(f *os.File, stop, intr <-chan struct{}) (*pollReader, error) {
	var fds [2]int
	syscall.ForkLock.RLock()
	err := unix.Pipe(fds[:])
	if err == nil {
		unix.CloseOnExec(fds[0])
		unix.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	for _, fd := range fds {
		_ = unix.SetNonblock(fd, true)
	}
	return &pollReader{
		f:     f,
		fd:    int(f.Fd()),
		pipeR: fds[0],
		pipeW: fds[1],
		stop:  stop,
		intr:  intr,
	}, nil
}

func (r *pollReader) wake() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	var b [1]byte
	_, _ = unix.Write(r.pipeW, b[:])
}

func (r *pollReader) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	pipeR, pipeW := r.pipeR, r.pipeW
	r.pipeR, r.pipeW = -1, -1
	r.mu.Unlock()

	var firstErr error
	if pipeR >= 0 {
		if err := unix.Close(pipeR); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if pipeW >= 0 {
		if err := unix.Close(pipeW); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (r *pollReader) stopped() bool {
	select {
	case <-r.stop:
		return true
	default:
		return false
	}
}

func (r *pollReader) interrupted() bool {
	select {
	case <-r.intr:
		return true
	default:
		return false
	}
}

func (r *pollReader) drainPipe() {
	var buf [64]byte
	for {
		n, err := unix.Read(r.pipeR, buf[:])
		if n <= 0 || err != nil {
			return
		}
	}
}

func (r *pollReader) Read(p []byte) (int, error) {
	for {
		if r.stopped() {
			return 0, core.ErrStopped
		}
		if r.interrupted() {
			return 0, core.ErrInterrupt
		}
		if r.useSelect {
			if err := r.waitSelect(); err != nil {
				return 0, err
			}
			n, err := r.f.Read(p)
			if errors.Is(err, syscall.EIO) {
				return 0, core.ErrStopped
			}
			return n, err
		}
		fds := []unix.PollFd{
			{Fd: int32(r.fd), Events: unix.POLLIN},
			{Fd: int32(r.pipeR), Events: unix.POLLIN},
		}
		_, err := unix.Poll(fds, -1)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return 0, err
		}
		if fds[1].Revents != 0 {
			r.drainPipe()
			if r.stopped() {
				return 0, core.ErrStopped
			}
			if r.interrupted() {
				return 0, core.ErrInterrupt
			}
		}
		if fds[0].Revents&unix.POLLIN != 0 {
			n, err := r.f.Read(p)
			if errors.Is(err, syscall.EIO) {
				return 0, core.ErrStopped
			}
			if n == 0 && errors.Is(err, io.EOF) && fds[0].Revents&(unix.POLLHUP|unix.POLLERR) != 0 {
				return 0, core.ErrStopped
			}
			return n, err
		}
		if fds[0].Revents&(unix.POLLHUP|unix.POLLERR) != 0 {
			return 0, core.ErrStopped
		}
		if fds[0].Revents&unix.POLLNVAL != 0 {
			// On macOS, poll(2) returns POLLNVAL for /dev/tty; fall back
			// to select(2).
			r.useSelect = true
		}
	}
}

func (r *pollReader) waitSelect() error {
	if r.fd < 0 || r.fd >= unix.FD_SETSIZE || r.pipeR < 0 || r.pipeR >= unix.FD_SETSIZE {
		return core.ErrStopped
	}
	nfds := max(r.fd, r.pipeR) + 1
	for {
		if r.stopped() {
			return core.ErrStopped
		}
		if r.interrupted() {
			return core.ErrInterrupt
		}
		var rfds unix.FdSet
		rfds.Zero()
		rfds.Set(r.fd)
		rfds.Set(r.pipeR)
		_, err := unix.Select(nfds, &rfds, nil, nil, nil)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			if err == unix.EBADF {
				return core.ErrStopped
			}
			return err
		}
		if rfds.IsSet(r.pipeR) {
			r.drainPipe()
			if r.stopped() {
				return core.ErrStopped
			}
			if r.interrupted() {
				return core.ErrInterrupt
			}
		}
		if rfds.IsSet(r.fd) {
			return nil
		}
	}
}
