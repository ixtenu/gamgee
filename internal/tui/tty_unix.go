//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly || solaris || aix

package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"sync"
	"syscall"

	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/tty"
	"golang.org/x/sys/unix"
)

func newScreen() (tcell.Screen, error) {
	pt, err := newPollTty("/dev/tty")
	if err != nil {
		return nil, err
	}
	return tcell.NewTerminfoScreenFromTty(pt, tcell.OptControlStringLimit(0))
}

// pollTty implements tcell.Tty over a Unix terminal device using poll(2) (with
// select(2) fallback for macOS /dev/tty) and a wakeup pipe.  Unlike tcell's
// stock devTty, whose blocking Read on a closed /dev/tty fd can stay asleep on
// the kernel PTY waitqueue across Suspend/Resume on Linux and steal the first
// keystrokes after Resume, Drain and Stop wake any blocked Read immediately and
// wait for it to return before closing the descriptor.
type pollTty struct {
	dev string

	mu        sync.Mutex
	f         *os.File
	fd        int
	pipeR     int
	pipeW     int
	saved     *unix.Termios
	started   bool
	draining  bool
	useSelect bool
	sig       chan os.Signal

	readWG sync.WaitGroup
}

func newPollTty(dev string) (*pollTty, error) {
	fd, err := unix.Open(dev, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	orig, err := getTermios(fd)
	_ = unix.Close(fd)
	if err != nil {
		return nil, fmt.Errorf("not a terminal: %w", err)
	}
	return &pollTty{
		dev:   dev,
		fd:    -1,
		pipeR: -1,
		pipeW: -1,
		saved: orig,
	}, nil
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

func (t *pollTty) Start() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.started {
		return nil
	}

	fd, err := unix.Open(t.dev, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	orig, err := getTermios(fd)
	if err != nil {
		_ = unix.Close(fd)
		return errors.New("device is not a terminal")
	}
	raw := makeRawTermios(orig)
	if err := setTermiosFlush(fd, &raw); err != nil {
		_ = unix.Close(fd)
		return err
	}

	var fds [2]int
	syscall.ForkLock.RLock()
	err = unix.Pipe(fds[:])
	if err == nil {
		unix.CloseOnExec(fds[0])
		unix.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		for setTermios(fd, orig) == unix.EINTR {
		}
		_ = unix.Close(fd)
		return err
	}
	for _, pfd := range fds {
		_ = unix.SetNonblock(pfd, true)
	}

	t.f = os.NewFile(uintptr(fd), t.dev)
	t.fd = fd
	t.pipeR = fds[0]
	t.pipeW = fds[1]
	t.saved = orig
	t.started = true
	t.draining = false
	t.useSelect = false
	return nil
}

func (t *pollTty) isDraining() bool {
	t.mu.Lock()
	d := t.draining || !t.started
	t.mu.Unlock()
	return d
}

func (t *pollTty) Read(b []byte) (int, error) {
	t.mu.Lock()
	if !t.started || t.draining || t.fd < 0 || t.pipeR < 0 {
		t.mu.Unlock()
		return 0, os.ErrClosed
	}
	fd, pipeR := t.fd, t.pipeR
	useSelect := t.useSelect
	t.readWG.Add(1)
	t.mu.Unlock()
	defer t.readWG.Done()

	for {
		if t.isDraining() {
			return 0, os.ErrClosed
		}
		if useSelect {
			if err := t.waitSelect(fd, pipeR); err != nil {
				return 0, err
			}
		} else {
			fds := []unix.PollFd{
				{Fd: int32(fd), Events: unix.POLLIN},
				{Fd: int32(pipeR), Events: unix.POLLIN},
			}
			_, err := unix.Poll(fds, -1)
			if err != nil {
				if err == unix.EINTR {
					continue
				}
				return 0, err
			}
			if fds[1].Revents != 0 || t.isDraining() {
				return 0, os.ErrClosed
			}
			if fds[0].Revents&unix.POLLNVAL != 0 {
				// On macOS, poll(2) returns POLLNVAL for
				// /dev/tty; fall back to select(2).
				useSelect = true
				t.mu.Lock()
				t.useSelect = true
				t.mu.Unlock()
				continue
			}
			if fds[0].Revents&unix.POLLIN == 0 {
				if fds[0].Revents&(unix.POLLHUP|unix.POLLERR) != 0 {
					return 0, io.EOF
				}
				continue
			}
		}

		if t.isDraining() {
			return 0, os.ErrClosed
		}
		n, err := unix.Read(fd, b)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 {
			return 0, io.EOF
		}
		return n, nil
	}
}

func (t *pollTty) waitSelect(fd, pipeR int) error {
	if fd < 0 || fd >= unix.FD_SETSIZE || pipeR < 0 || pipeR >= unix.FD_SETSIZE {
		return os.ErrClosed
	}
	nfds := max(fd, pipeR) + 1
	for {
		if t.isDraining() {
			return os.ErrClosed
		}
		var rfds unix.FdSet
		rfds.Zero()
		rfds.Set(fd)
		rfds.Set(pipeR)
		_, err := unix.Select(nfds, &rfds, nil, nil, nil)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			if err == unix.EBADF {
				return os.ErrClosed
			}
			return err
		}
		if rfds.IsSet(pipeR) || t.isDraining() {
			return os.ErrClosed
		}
		if rfds.IsSet(fd) {
			return nil
		}
	}
}

func (t *pollTty) Write(b []byte) (int, error) {
	t.mu.Lock()
	f := t.f
	t.mu.Unlock()
	if f == nil {
		return 0, os.ErrClosed
	}
	return f.Write(b)
}

func (t *pollTty) Drain() error {
	t.mu.Lock()
	t.draining = true
	pipeW := t.pipeW
	t.mu.Unlock()
	if pipeW >= 0 {
		var b [1]byte
		_, _ = unix.Write(pipeW, b[:])
	}
	t.readWG.Wait()
	return nil
}

func (t *pollTty) Stop() error {
	t.mu.Lock()
	if !t.started {
		t.mu.Unlock()
		return nil
	}
	t.started = false
	t.draining = true
	f, fd, pipeR, pipeW, saved := t.f, t.fd, t.pipeR, t.pipeW, t.saved
	t.f = nil
	t.fd = -1
	t.pipeR = -1
	t.pipeW = -1
	t.mu.Unlock()

	if pipeW >= 0 {
		var b [1]byte
		_, _ = unix.Write(pipeW, b[:])
	}
	t.readWG.Wait()
	// Yield once while stopped so any goroutine spawned by tcell's
	// inputLoop just before Suspend exits on !started before Resume runs.
	runtime.Gosched()

	var restoreErr error
	if saved != nil && fd >= 0 {
		for {
			restoreErr = setTermios(fd, saved)
			if restoreErr != unix.EINTR {
				break
			}
		}
	}
	t.NotifyResize(nil)
	if pipeR >= 0 {
		_ = unix.Close(pipeR)
	}
	if pipeW >= 0 {
		_ = unix.Close(pipeW)
	}
	if f != nil {
		_ = f.Close()
	}
	return restoreErr
}

func (t *pollTty) Close() error {
	return t.Stop()
}

func (t *pollTty) WindowSize() (tty.WindowSize, error) {
	var size tty.WindowSize
	t.mu.Lock()
	fd := t.fd
	var ws *unix.Winsize
	var err error
	if fd >= 0 {
		ws, err = unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
	}
	t.mu.Unlock()
	if fd < 0 {
		tmp, oerr := unix.Open(t.dev, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
		if oerr != nil {
			return size, oerr
		}
		ws, err = unix.IoctlGetWinsize(tmp, unix.TIOCGWINSZ)
		_ = unix.Close(tmp)
	}
	if err != nil {
		return size, err
	}
	w := int(ws.Col)
	h := int(ws.Row)
	if w == 0 {
		w, _ = strconv.Atoi(os.Getenv("COLUMNS"))
	}
	if w == 0 {
		w = 80
	}
	if h == 0 {
		h, _ = strconv.Atoi(os.Getenv("LINES"))
	}
	if h == 0 {
		h = 25
	}
	size.Width = w
	size.Height = h
	size.PixelWidth = int(ws.Xpixel)
	size.PixelHeight = int(ws.Ypixel)
	return size, nil
}

func (t *pollTty) NotifyResize(resizeQ chan<- bool) {
	t.mu.Lock()
	sigQ := t.sig
	t.sig = nil
	if sigQ != nil {
		signal.Stop(sigQ)
		close(sigQ)
	}
	if resizeQ == nil {
		t.mu.Unlock()
		return
	}
	sigQ = make(chan os.Signal, 1)
	signal.Notify(sigQ, syscall.SIGWINCH)
	t.sig = sigQ
	t.mu.Unlock()

	go func() {
		for range sigQ {
			select {
			case resizeQ <- true:
			default:
			}
		}
	}()
}
