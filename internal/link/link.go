// Package link joins the host (package core) and a terminal inside one process.
// It carries the bytes of sam's protocol in both directions and can tell when
// the host has nothing left to do, which lets tests wait for a command to
// finish instead of sleeping.
package link

import (
	"errors"
	"io"
	"os"
	"sync"
	"time"
)

// ErrWake is returned by a wakeable host Read when Wake interrupts an idle
// wait with no terminal bytes queued.
var ErrWake = errors.New("wake")

// A Link is a two-way byte stream between the host, which runs on its own
// goroutine and blocks in Read, and a terminal, which never blocks.
type Link struct {
	notify func()

	mu       sync.Mutex
	cond     sync.Cond // signaled when toHost, reading, closed, woken, or done changes
	toHost   []byte    // sent by the terminal, not yet read by the host
	toTerm   []byte    // written by the host, not yet received by the terminal
	reading  bool      // the host is blocked in Read
	closed   bool      // the terminal has closed the link
	done     bool      // the host has finished
	wakeable bool      // Read may return ErrWake when woken is set
	woken    bool      // Wake was called since the last ErrWake

	deadline time.Time   // when a Read that waits gives up; zero if never
	timer    *time.Timer // wakes a Read that waits at the deadline
}

// New returns a link.  If notify is not nil it is called, on the host's
// goroutine, whenever there may be something new for the terminal: bytes to
// receive, or the host becoming idle or finishing.  It must not block and must
// not call back into the link.
func New(notify func()) *Link {
	l := &Link{notify: notify}
	l.cond.L = &l.mu
	return l
}

func (l *Link) wake() {
	if l.notify != nil {
		l.notify()
	}
}

// Host returns the host's end of the link.  Read blocks until the terminal has
// sent something and returns io.EOF once the link is closed.  The end also has
// a SetReadDeadline method, as a net.Conn has.
func (l *Link) Host() io.ReadWriter { return host{l} }

type host struct{ l *Link }

func (h host) Read(p []byte) (int, error) {
	l := h.l
	if len(p) == 0 {
		return 0, nil
	}
	l.mu.Lock()
	for len(l.toHost) == 0 && !l.closed && !l.expired() && !(l.wakeable && l.woken) {
		l.reading = true
		l.cond.Broadcast()
		l.mu.Unlock()
		l.wake() // the host has become idle
		l.mu.Lock()
		for len(l.toHost) == 0 && !l.closed && !l.expired() && !(l.wakeable && l.woken) {
			l.cond.Wait()
		}
		l.reading = false
	}
	if len(l.toHost) == 0 {
		closed := l.closed
		wake := l.wakeable && l.woken
		if wake {
			l.woken = false
		}
		l.mu.Unlock()
		if closed {
			return 0, io.EOF
		}
		if wake {
			return 0, ErrWake
		}
		return 0, os.ErrDeadlineExceeded
	}
	n := copy(p, l.toHost)
	l.toHost = l.toHost[n:]
	if len(l.toHost) == 0 {
		l.toHost = nil
	}
	l.mu.Unlock()
	return n, nil
}

// SetReadDeadline has a Read that is waiting for the terminal give up at t,
// returning os.ErrDeadlineExceeded.  The zero time means never.
func (h host) SetReadDeadline(t time.Time) error {
	l := h.l
	l.mu.Lock()
	defer l.mu.Unlock()
	l.deadline = t
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if !t.IsZero() {
		l.timer = time.AfterFunc(time.Until(t), func() {
			l.mu.Lock()
			l.cond.Broadcast()
			l.mu.Unlock()
		})
	}
	return nil
}

// SetWakeable enables or disables returning ErrWake from Read when Wake has
// been called.  Pending wakes recorded while wakeable is false are retained
// until the next wakeable Read.
func (h host) SetWakeable(on bool) {
	l := h.l
	l.mu.Lock()
	l.wakeable = on
	if on && l.woken {
		l.cond.Broadcast()
	}
	l.mu.Unlock()
}

// Wake interrupts an idle wakeable host Read (returning ErrWake) so the host
// can process asynchronous events such as shell window output.  It may be
// called from any goroutine and does not block.
func (h host) Wake() { h.l.Wake() }

// Wake interrupts an idle wakeable host Read.  It does not block.
func (l *Link) Wake() {
	l.mu.Lock()
	l.woken = true
	l.cond.Broadcast()
	l.mu.Unlock()
}

// HasInput reports whether terminal bytes are queued for the host or the link
// has been closed.
func (l *Link) HasInput() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.toHost) > 0 || l.closed
}

func (h host) HasInput() bool { return h.l.HasInput() }

// expired reports whether the deadline has passed.
func (l *Link) expired() bool {
	return !l.deadline.IsZero() && !time.Now().Before(l.deadline)
}

func (h host) Write(p []byte) (int, error) {
	l := h.l
	l.mu.Lock()
	l.toTerm = append(l.toTerm, p...)
	l.mu.Unlock()
	l.wake()
	return len(p), nil
}

// Send queues bytes for the host.  It does not block.
func (l *Link) Send(p []byte) {
	if len(p) == 0 {
		return
	}
	l.mu.Lock()
	l.toHost = append(l.toHost, p...)
	l.cond.Broadcast()
	l.mu.Unlock()
}

// Recv returns the bytes the host has written since the last call, or nil.
func (l *Link) Recv() []byte {
	l.mu.Lock()
	p := l.toTerm
	l.toTerm = nil
	l.mu.Unlock()
	return p
}

// Close tells the host that there is no more input.
func (l *Link) Close() {
	l.mu.Lock()
	l.closed = true
	l.cond.Broadcast()
	l.mu.Unlock()
}

// Done records that the host has finished and will not read or write again.
// Whoever runs the host calls it when the host returns.
func (l *Link) Done() {
	l.mu.Lock()
	l.done = true
	l.cond.Broadcast()
	l.mu.Unlock()
	l.wake()
}

// Finished reports whether the host has finished.
func (l *Link) Finished() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.done
}

// Idle reports whether the host is waiting for the terminal with nothing left
// to read, or has finished.  Bytes it wrote may still be waiting for Recv.
func (l *Link) Idle() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.idle()
}

func (l *Link) idle() bool {
	return l.done || l.reading && len(l.toHost) == 0 && !(l.wakeable && l.woken)
}

// WaitIdle blocks until Idle would report true.
func (l *Link) WaitIdle() {
	l.mu.Lock()
	for !l.idle() {
		l.cond.Wait()
	}
	l.mu.Unlock()
}
