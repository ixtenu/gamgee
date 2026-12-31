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
// hangup without setting O_NONBLOCK on standard input.  A single demand-driven
// reader goroutine performs poll/select and Read so that if VINTR (^C) flushes
// the kernel TTY input buffer between poll returning POLLIN and Read starting,
// Read still returns ErrInterrupt immediately without hanging or leaving two
// concurrent readers on standard input.
type pollReader struct {
	f         *os.File
	fd        int
	pipeR     int
	pipeW     int
	stop      <-chan struct{}
	intr      <-chan struct{}
	useSelect atomic.Bool

	reqCh    chan struct{}
	resCh    chan pollRes
	closedCh chan struct{}
	inFlight bool
	pending  []byte

	mu     sync.Mutex
	closed bool
}

type pollRes struct {
	data []byte
	err  error
}

var errPollWake = errors.New("poll wakeup")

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
	r := &pollReader{
		f:        f,
		fd:       int(f.Fd()),
		pipeR:    fds[0],
		pipeW:    fds[1],
		stop:     stop,
		intr:     intr,
		reqCh:    make(chan struct{}, 1),
		resCh:    make(chan pollRes, 1),
		closedCh: make(chan struct{}),
	}
	go r.loop()
	return r, nil
}

func (r *pollReader) wake() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.pipeW < 0 {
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
	pipeW := r.pipeW
	close(r.closedCh)
	if pipeW >= 0 {
		var b [1]byte
		_, _ = unix.Write(pipeW, b[:])
	}
	r.mu.Unlock()
	return nil
}

func (r *pollReader) isClosed() bool {
	select {
	case <-r.closedCh:
		return true
	default:
		return false
	}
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

func (r *pollReader) loop() {
	defer func() {
		r.mu.Lock()
		pipeR, pipeW := r.pipeR, r.pipeW
		r.pipeR, r.pipeW = -1, -1
		r.mu.Unlock()
		if pipeR >= 0 {
			_ = unix.Close(pipeR)
		}
		if pipeW >= 0 {
			_ = unix.Close(pipeW)
		}
	}()
	buf := make([]byte, 4096)
	for {
		select {
		case <-r.closedCh:
			return
		case <-r.reqCh:
		}
		res := r.readOnce(buf)
		if r.isClosed() {
			return
		}
		select {
		case r.resCh <- res:
		case <-r.closedCh:
			return
		}
	}
}

func (r *pollReader) readOnce(buf []byte) pollRes {
	for {
		if r.isClosed() || r.stopped() || len(r.intr) > 0 {
			return pollRes{err: errPollWake}
		}
		if r.useSelect.Load() {
			if err := r.waitSelect(); err != nil {
				return pollRes{err: err}
			}
			if r.isClosed() || r.stopped() || len(r.intr) > 0 {
				return pollRes{err: errPollWake}
			}
			n, err := r.f.Read(buf)
			if errors.Is(err, syscall.EIO) {
				return pollRes{err: core.ErrStopped}
			}
			if n > 0 {
				return pollRes{data: append([]byte(nil), buf[:n]...), err: err}
			}
			return pollRes{err: err}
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
			return pollRes{err: err}
		}
		if fds[1].Revents != 0 {
			r.drainPipe()
			return pollRes{err: errPollWake}
		}
		if fds[0].Revents&unix.POLLIN != 0 {
			if r.isClosed() || r.stopped() || len(r.intr) > 0 {
				return pollRes{err: errPollWake}
			}
			n, err := r.f.Read(buf)
			if errors.Is(err, syscall.EIO) {
				return pollRes{err: core.ErrStopped}
			}
			if n == 0 && errors.Is(err, io.EOF) && fds[0].Revents&(unix.POLLHUP|unix.POLLERR) != 0 {
				return pollRes{err: core.ErrStopped}
			}
			if n > 0 {
				return pollRes{data: append([]byte(nil), buf[:n]...), err: err}
			}
			return pollRes{err: err}
		}
		if fds[0].Revents&(unix.POLLHUP|unix.POLLERR) != 0 {
			return pollRes{err: core.ErrStopped}
		}
		if fds[0].Revents&unix.POLLNVAL != 0 {
			// On macOS, poll(2) returns POLLNVAL for /dev/tty;
			// fall back to select(2).
			r.useSelect.Store(true)
		}
	}
}

func (r *pollReader) Read(p []byte) (int, error) {
	if len(r.pending) > 0 {
		if r.stopped() {
			r.pending = nil
			return 0, core.ErrStopped
		}
		if r.interrupted() {
			r.pending = nil
			return 0, core.ErrInterrupt
		}
		n := copy(p, r.pending)
		r.pending = r.pending[n:]
		return n, nil
	}
	for {
		if r.stopped() {
			return 0, core.ErrStopped
		}
		if r.interrupted() {
			return 0, core.ErrInterrupt
		}
		if !r.inFlight {
			r.inFlight = true
			r.reqCh <- struct{}{}
		}
		select {
		case <-r.stop:
			return 0, core.ErrStopped
		case <-r.intr:
			// Discard any pre-interrupt chunk already queued in
			// resCh.
			select {
			case <-r.resCh:
				r.inFlight = false
			default:
			}
			return 0, core.ErrInterrupt
		case res := <-r.resCh:
			r.inFlight = false
			if r.stopped() {
				return 0, core.ErrStopped
			}
			if r.interrupted() {
				return 0, core.ErrInterrupt
			}
			if len(res.data) > 0 {
				n := copy(p, res.data)
				if n < len(res.data) {
					r.pending = res.data[n:]
				}
				return n, nil
			}
			if errors.Is(res.err, errPollWake) {
				continue
			}
			if res.err != nil {
				return 0, res.err
			}
		}
	}
}

func (r *pollReader) waitSelect() error {
	if r.fd < 0 || r.fd >= unix.FD_SETSIZE || r.pipeR < 0 || r.pipeR >= unix.FD_SETSIZE {
		return core.ErrStopped
	}
	nfds := max(r.fd, r.pipeR) + 1
	for {
		if r.isClosed() || r.stopped() || len(r.intr) > 0 {
			return errPollWake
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
			return errPollWake
		}
		if rfds.IsSet(r.fd) {
			return nil
		}
	}
}
