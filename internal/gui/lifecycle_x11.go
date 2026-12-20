//go:build !nogui && ((linux && !android) || freebsd || openbsd) && !nox11

package gui

/*
#cgo linux pkg-config: x11
#cgo freebsd openbsd CFLAGS: -I/usr/X11R6/include -I/usr/local/include
#cgo freebsd openbsd LDFLAGS: -L/usr/X11R6/lib -L/usr/local/lib -lX11

#include <stddef.h>
#include <stdlib.h>
#include <X11/Xlib.h>

extern void gamgeeOnXIOError(char *display);

static int gamgeeXIOErrorHandler(Display *dpy) {
	gamgeeOnXIOError(dpy ? DisplayString(dpy) : NULL);
	return 0;
}

static XIOErrorHandler gamgeeSetXIOErrorHandler(void) {
	return XSetIOErrorHandler(gamgeeXIOErrorHandler);
}

static void gamgeeRestoreXIOErrorHandler(XIOErrorHandler prev) {
	XSetIOErrorHandler(prev);
}

static void gamgeeTriggerXIOErrorForTest(char *display) {
	gamgeeOnXIOError(display);
}
*/
import "C"

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/event"
)

var (
	xioMu        sync.Mutex
	xioTermFunc  func()
	xioInstalled bool
	xioPrev      C.XIOErrorHandler

	// xioHandleMu serializes fatal Xlib I/O errors across threads so a
	// second thread hitting _XIOError while the first is still saving
	// blocks until the process exits rather than returning to Xlib's
	// exit(1).
	xioHandleMu sync.Mutex

	// Replaced by tests.
	xioStderr io.Writer = os.Stderr
	xioExit             = os.Exit
)

// installTerminateHandler registers fn to run synchronously if the X11 server
// connection breaks, so the host can save unwritten changes before the process
// exits.  The Xlib I/O error handler itself is installed lazily when the first
// valid X11ViewEvent arrives, after Gio has called XInitThreads and only when
// running on X11 rather than Wayland.
func installTerminateHandler(fn func()) func() {
	xioMu.Lock()
	xioTermFunc = fn
	xioMu.Unlock()
	return func() {
		xioMu.Lock()
		xioTermFunc = nil
		if xioInstalled {
			C.gamgeeRestoreXIOErrorHandler(xioPrev)
			xioInstalled = false
			xioPrev = nil
		}
		xioMu.Unlock()
	}
}

func newWindowClosedChan() <-chan struct{} { return nil }

// onPlatformViewEvent installs the Xlib I/O error handler on the first valid
// X11ViewEvent, which arrives after Gio calls XInitThreads and before the first
// FrameEvent starts the host.
func onPlatformViewEvent(_ *app.Window, e event.Event) {
	v, ok := e.(app.X11ViewEvent)
	if !ok || !v.Valid() {
		return
	}
	xioMu.Lock()
	defer xioMu.Unlock()
	if !xioInstalled {
		xioPrev = C.gamgeeSetXIOErrorHandler()
		xioInstalled = true
	}
}

func isDiscreteScroll(time.Duration) bool { return false }

func handleXIOError(display string) {
	xioHandleMu.Lock()
	defer xioHandleMu.Unlock()

	if display != "" {
		fmt.Fprintf(xioStderr, "gamgee: X connection to %s broken\n", display)
	} else {
		fmt.Fprintf(xioStderr, "gamgee: X connection broken\n")
	}

	xioMu.Lock()
	fn := xioTermFunc
	xioMu.Unlock()
	if fn != nil {
		fn()
	}

	// Exit directly rather than returning to Xlib, which would invoke libc
	// exit(1) and run C/C++ atexit destructors (such as Mesa/LLVM) from
	// inside an Xlib/EGL call frame.  Because os.Exit does not run defers,
	// xioHandleMu stays held until the process exits.
	xioExit(1)
}

func triggerXIOErrorForTest(display string) {
	if display == "" {
		C.gamgeeTriggerXIOErrorForTest(nil)
		return
	}
	c := C.CString(display)
	defer C.free(unsafe.Pointer(c))
	C.gamgeeTriggerXIOErrorForTest(c)
}
