//go:build !nogui && ((linux && !android) || freebsd || openbsd) && !nox11

package gui

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/app"
)

func TestX11IOErrorHandler(t *testing.T) {
	var buf bytes.Buffer
	var mu sync.Mutex
	var exits []int

	origStderr, origExit := xioStderr, xioExit
	xioStderr = &buf
	xioExit = func(code int) {
		mu.Lock()
		exits = append(exits, code)
		mu.Unlock()
	}
	t.Cleanup(func() {
		xioStderr = origStderr
		xioExit = origExit
	})

	called := 0
	cleanup := installTerminateHandler(func() { called++ })
	defer cleanup()

	// Wayland and invalid X11 view events must not install the Xlib
	// handler.
	onPlatformViewEvent(nil, app.WaylandViewEvent{})
	onPlatformViewEvent(nil, app.X11ViewEvent{})
	if xioInstalled {
		t.Fatal("Xlib I/O error handler installed without a valid X11ViewEvent")
	}

	onPlatformViewEvent(nil, app.X11ViewEvent{Window: 1})
	if !xioInstalled {
		t.Fatal("Xlib I/O error handler not installed on valid X11ViewEvent")
	}

	triggerXIOErrorForTest(":42")
	if called != 1 {
		t.Fatalf("terminate handler called %d times, want 1", called)
	}
	if len(exits) != 1 || exits[0] != 1 {
		t.Fatalf("exit calls = %v, want [1]", exits)
	}
	if got := buf.String(); got != "gamgee: X connection to :42 broken\n" {
		t.Errorf("stderr = %q, want %q", got, "gamgee: X connection to :42 broken\n")
	}

	buf.Reset()
	exits = nil
	cleanup()
	if xioInstalled {
		t.Fatal("Xlib I/O error handler still marked installed after cleanup")
	}

	// After cleanup, the terminate callback is cleared, and an empty
	// display name uses the generic message.
	triggerXIOErrorForTest("")
	if called != 1 {
		t.Fatalf("terminate handler called %d times after cleanup, want 1", called)
	}
	if len(exits) != 1 || exits[0] != 1 {
		t.Fatalf("exit calls = %v, want [1]", exits)
	}
	if got := buf.String(); got != "gamgee: X connection broken\n" {
		t.Errorf("stderr = %q, want %q", got, "gamgee: X connection broken\n")
	}
}

func TestX11IOErrorSerializesConcurrentCalls(t *testing.T) {
	var buf bytes.Buffer
	origStderr, origExit := xioStderr, xioExit
	xioStderr = &buf

	inSave := make(chan struct{})
	finishSave := make(chan struct{})
	var saveOnce sync.Once
	var saved bool
	exitBeforeSave := make(chan bool, 2)

	var mu sync.Mutex
	xioExit = func(int) {
		mu.Lock()
		exitBeforeSave <- !saved
		mu.Unlock()
	}
	t.Cleanup(func() {
		xioStderr = origStderr
		xioExit = origExit
	})

	cleanup := installTerminateHandler(func() {
		saveOnce.Do(func() {
			close(inSave)
			<-finishSave
			mu.Lock()
			saved = true
			mu.Unlock()
		})
	})
	defer cleanup()

	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		triggerXIOErrorForTest(":7")
	}()
	<-inSave

	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		triggerXIOErrorForTest(":7")
	}()

	select {
	case <-exitBeforeSave:
		t.Fatal("second Xlib I/O error exited before first finished saving")
	case <-time.After(20 * time.Millisecond):
	}

	close(finishSave)
	<-done1
	<-done2

	for i := range 2 {
		if <-exitBeforeSave {
			t.Errorf("exit %d ran before save completed", i+1)
		}
	}
	if !strings.Contains(buf.String(), "gamgee: X connection to :7 broken\n") {
		t.Errorf("stderr = %q, want display message", buf.String())
	}
}
