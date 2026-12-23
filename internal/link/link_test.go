package link

import (
	"errors"
	"io"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// TestEcho runs a host that answers every byte it reads with two, and checks
// that WaitIdle returns only once the host has caught up.
func TestEcho(t *testing.T) {
	var wakes atomic.Int32
	l := New(func() { wakes.Add(1) })
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer l.Done()
		h := l.Host()
		buf := make([]byte, 16)
		for {
			n, err := h.Read(buf)
			if err != nil {
				if err != io.EOF {
					t.Errorf("Read: %v", err)
				}
				return
			}
			for _, c := range buf[:n] {
				h.Write([]byte{c, c})
			}
		}
	}()

	for i := range 200 {
		c := byte('a' + i%26)
		l.Send([]byte{c, c, c})
		l.WaitIdle()
		if !l.Idle() {
			t.Fatal("not idle after WaitIdle")
		}
		got := string(l.Recv())
		want := string([]byte{c, c, c, c, c, c})
		if got != want {
			t.Fatalf("round %d: received %q, want %q", i, got, want)
		}
	}
	if l.Recv() != nil {
		t.Error("Recv returned bytes when none were written")
	}
	if wakes.Load() == 0 {
		t.Error("notify was never called")
	}
	if l.Finished() {
		t.Error("Finished before the host returned")
	}
	l.Close()
	<-done
	l.WaitIdle() // must not block once the host has finished
	if !l.Finished() {
		t.Error("not Finished after the host returned")
	}
}

func TestSendEmpty(t *testing.T) {
	l := New(nil)
	l.Send(nil)
	l.Close()
	if n, err := l.Host().Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Errorf("Read after Close = %d, %v; want 0, EOF", n, err)
	}
}

// TestDeadline checks that a Read waiting for the terminal gives up at the
// deadline, that bytes already sent are read whatever the deadline, and that a
// cleared deadline waits again.
func TestDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := New(nil)
		h := l.Host().(interface {
			io.Reader
			SetReadDeadline(time.Time) error
		})
		buf := make([]byte, 4)

		start := time.Now()
		h.SetReadDeadline(start.Add(2 * time.Second))
		if n, err := h.Read(buf); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("Read = %d, %v; want 0, deadline exceeded", n, err)
		}
		if d := time.Since(start); d != 2*time.Second {
			t.Errorf("Read gave up after %v, want 2s", d)
		}

		// Past the deadline, what is there is still read.
		l.Send([]byte("ab"))
		if n, err := h.Read(buf); n != 2 || err != nil {
			t.Errorf("Read = %d, %v; want 2, nil", n, err)
		}

		h.SetReadDeadline(time.Time{})
		go func() {
			time.Sleep(time.Hour)
			l.Send([]byte("c"))
		}()
		if n, err := h.Read(buf); n != 1 || err != nil || time.Since(start) < time.Hour {
			t.Errorf("Read = %d, %v after %v; want 1, nil after an hour", n, err, time.Since(start))
		}

		// Closing ends a Read with a deadline with EOF.
		h.SetReadDeadline(time.Now().Add(time.Hour))
		go func() {
			time.Sleep(time.Minute)
			l.Close()
		}()
		if n, err := h.Read(buf); n != 0 || err != io.EOF {
			t.Errorf("Read after Close = %d, %v; want 0, EOF", n, err)
		}
		h.SetReadDeadline(time.Time{})
	})
}

func TestWake(t *testing.T) {
	l := New(nil)
	h := l.Host().(interface {
		io.Reader
		SetWakeable(bool)
		Wake()
	})
	buf := make([]byte, 8)

	// A wake before SetWakeable(true) is retained until a wakeable Read.
	h.Wake()
	h.SetWakeable(true)
	if n, err := h.Read(buf); n != 0 || !errors.Is(err, ErrWake) {
		t.Fatalf("Read after prior Wake = %d, %v; want 0, ErrWake", n, err)
	}

	// Queued terminal bytes take precedence over Wake.
	l.Send([]byte("hi"))
	h.Wake()
	if n, err := h.Read(buf); n != 2 || err != nil || string(buf[:n]) != "hi" {
		t.Fatalf("Read with bytes+Wake = %d, %v, %q; want 2, nil, \"hi\"", n, err, buf[:n])
	}
	// The retained wake fires on the next idle Read.
	if n, err := h.Read(buf); n != 0 || !errors.Is(err, ErrWake) {
		t.Fatalf("Read for retained Wake = %d, %v; want 0, ErrWake", n, err)
	}

	// Wake unblocks a blocked wakeable Read.
	done := make(chan error, 1)
	go func() {
		_, err := h.Read(buf)
		done <- err
	}()
	l.WaitIdle()
	h.Wake()
	if err := <-done; !errors.Is(err, ErrWake) {
		t.Fatalf("blocked Read after Wake = %v; want ErrWake", err)
	}

	// Close takes precedence over Wake once closed.
	h.Wake()
	l.Close()
	if n, err := h.Read(buf); n != 0 || err != io.EOF {
		t.Fatalf("Read after Close = %d, %v; want 0, EOF", n, err)
	}
}
