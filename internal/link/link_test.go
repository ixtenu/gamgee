package link

import (
	"io"
	"sync/atomic"
	"testing"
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
