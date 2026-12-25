//go:build !nogui && ((linux && !android) || freebsd || openbsd) && !nox11

package gui

/*
#cgo linux pkg-config: x11
#cgo freebsd openbsd CFLAGS: -I/usr/X11R6/include -I/usr/local/include
#cgo freebsd openbsd LDFLAGS: -L/usr/X11R6/lib -L/usr/local/lib -lX11

#include <pthread.h>
#include <stddef.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <X11/Xatom.h>
#include <X11/Xlib.h>

#define XDND_VERSION 5
#define XDND_MAX_BYTES (16 * 1024 * 1024)
#define XDND_MAX_DISPLAYS 16

enum {
	XDND_EV_NONE        = 0,
	XDND_EV_HANDLED     = 1,
	XDND_EV_DATA        = 2,
	XDND_EV_INCR_START  = 3,
	XDND_EV_INCR_CHUNK  = 4,
	XDND_EV_DROP_FAILED = 5,
};

typedef struct {
	Display *dpy;
	Window   targetWin;
	Window   proxyWin;

	Atom xdndAware;
	Atom xdndProxy;
	Atom xdndEnter;
	Atom xdndPosition;
	Atom xdndStatus;
	Atom xdndLeave;
	Atom xdndDrop;
	Atom xdndFinished;
	Atom xdndSelection;
	Atom xdndTypeList;
	Atom xdndActionCopy;
	Atom uriList;
	Atom incr;
	Atom dataProp;

	int    active;
	Window srcWin;
	Window replyWin;
	int    version;
	int    accepts;

	int    pendingDrop;
	Window dropSrc;
	Window dropReplyWin;
	int    dropVersion;
	int    incrMode;
} xdndState;

static pthread_mutex_t xdndErrMu = PTHREAD_MUTEX_INITIALIZER;
static Display *xdndDisplays[XDND_MAX_DISPLAYS];
static int xdndErrInstalled = 0;
static XErrorHandler xdndPrevErrHandler = NULL;

// xdndErrorHandler ignores transient X protocol errors (such as BadWindow when
// a drag source vanishes mid-drag) on our dedicated XDND display connections
// while chaining all errors on Gio's display to the previous handler.
static int xdndErrorHandler(Display *dpy, XErrorEvent *ev) {
	int ours = 0;
	XErrorHandler prev = NULL;
	pthread_mutex_lock(&xdndErrMu);
	for (int i = 0; i < XDND_MAX_DISPLAYS; i++) {
		if (xdndDisplays[i] == dpy) {
			ours = 1;
			break;
		}
	}
	prev = xdndPrevErrHandler;
	pthread_mutex_unlock(&xdndErrMu);
	if (ours) {
		return 0;
	}
	if (prev != NULL) {
		return prev(dpy, ev);
	}
	return 0;
}

static void xdndRegisterDisplay(Display *dpy) {
	pthread_mutex_lock(&xdndErrMu);
	if (!xdndErrInstalled) {
		xdndPrevErrHandler = XSetErrorHandler(xdndErrorHandler);
		xdndErrInstalled = 1;
	}
	for (int i = 0; i < XDND_MAX_DISPLAYS; i++) {
		if (xdndDisplays[i] == NULL) {
			xdndDisplays[i] = dpy;
			break;
		}
	}
	pthread_mutex_unlock(&xdndErrMu);
}

static void xdndUnregisterDisplay(Display *dpy) {
	pthread_mutex_lock(&xdndErrMu);
	for (int i = 0; i < XDND_MAX_DISPLAYS; i++) {
		if (xdndDisplays[i] == dpy) {
			xdndDisplays[i] = NULL;
			break;
		}
	}
	pthread_mutex_unlock(&xdndErrMu);
}

static xdndState *xdndCreate(Display *gioDpy, Window targetWin) {
	// Ensure Gio's XCreateWindow / XMapWindow requests have been processed
	// before our separate connection references targetWin.
	XSync(gioDpy, False);

	Display *dpy = XOpenDisplay(XDisplayString(gioDpy));
	if (dpy == NULL) {
		return NULL;
	}
	xdndRegisterDisplay(dpy);

	xdndState *st = calloc(1, sizeof(xdndState));
	if (st == NULL) {
		xdndUnregisterDisplay(dpy);
		XCloseDisplay(dpy);
		return NULL;
	}
	st->dpy = dpy;
	st->targetWin = targetWin;
	st->proxyWin = XCreateSimpleWindow(dpy, DefaultRootWindow(dpy), 0, 0, 1, 1, 0, 0, 0);
	XSelectInput(dpy, st->proxyWin, PropertyChangeMask);

	st->xdndAware      = XInternAtom(dpy, "XdndAware", False);
	st->xdndProxy      = XInternAtom(dpy, "XdndProxy", False);
	st->xdndEnter      = XInternAtom(dpy, "XdndEnter", False);
	st->xdndPosition   = XInternAtom(dpy, "XdndPosition", False);
	st->xdndStatus     = XInternAtom(dpy, "XdndStatus", False);
	st->xdndLeave      = XInternAtom(dpy, "XdndLeave", False);
	st->xdndDrop       = XInternAtom(dpy, "XdndDrop", False);
	st->xdndFinished   = XInternAtom(dpy, "XdndFinished", False);
	st->xdndSelection  = XInternAtom(dpy, "XdndSelection", False);
	st->xdndTypeList   = XInternAtom(dpy, "XdndTypeList", False);
	st->xdndActionCopy = XInternAtom(dpy, "XdndActionCopy", False);
	st->uriList        = XInternAtom(dpy, "text/uri-list", False);
	st->incr           = XInternAtom(dpy, "INCR", False);
	st->dataProp       = XInternAtom(dpy, "GAMGEE_XDND_DATA", False);

	// Per XDND spec, set XdndAware and XdndProxy on the proxy window first
	// so a source inspecting targetWin never sees an uninitialized proxy.
	Atom ver = XDND_VERSION;
	Window proxy = st->proxyWin;
	XChangeProperty(dpy, proxy, st->xdndAware, XA_ATOM, 32, PropModeReplace,
		(unsigned char *)&ver, 1);
	XChangeProperty(dpy, proxy, st->xdndProxy, XA_WINDOW, 32, PropModeReplace,
		(unsigned char *)&proxy, 1);
	XChangeProperty(dpy, targetWin, st->xdndAware, XA_ATOM, 32, PropModeReplace,
		(unsigned char *)&ver, 1);
	XChangeProperty(dpy, targetWin, st->xdndProxy, XA_WINDOW, 32, PropModeReplace,
		(unsigned char *)&proxy, 1);
	XFlush(dpy);
	return st;
}

static int xdndFD(xdndState *st) {
	return ConnectionNumber(st->dpy);
}

static void xdndFlush(xdndState *st) {
	XFlush(st->dpy);
}

static void xdndDestroy(xdndState *st, int broken) {
	if (st == NULL) {
		return;
	}
	if (!broken && st->dpy != NULL) {
		if (st->proxyWin != None) {
			XDestroyWindow(st->dpy, st->proxyWin);
		}
		XFlush(st->dpy);
		XCloseDisplay(st->dpy);
	}
	if (st->dpy != NULL) {
		xdndUnregisterDisplay(st->dpy);
	}
	free(st);
}

static void xdndSendStatus(xdndState *st, Window src, Window replyWin, int accept) {
	XEvent ev;
	memset(&ev, 0, sizeof(ev));
	ev.xclient.type = ClientMessage;
	ev.xclient.window = src;
	ev.xclient.message_type = st->xdndStatus;
	ev.xclient.format = 32;
	ev.xclient.data.l[0] = (long)replyWin;
	ev.xclient.data.l[1] = accept ? 1 : 0;
	ev.xclient.data.l[2] = 0;
	ev.xclient.data.l[3] = 0;
	ev.xclient.data.l[4] = accept ? (long)st->xdndActionCopy : (long)None;
	XSendEvent(st->dpy, src, False, 0, &ev);
	XFlush(st->dpy);
}

static void xdndSendFinished(xdndState *st, Window src, Window replyWin, int version, int accepted) {
	if (version < 2 || src == None) {
		return;
	}
	XEvent ev;
	memset(&ev, 0, sizeof(ev));
	ev.xclient.type = ClientMessage;
	ev.xclient.window = src;
	ev.xclient.message_type = st->xdndFinished;
	ev.xclient.format = 32;
	ev.xclient.data.l[0] = (long)replyWin;
	if (version >= 5) {
		ev.xclient.data.l[1] = accepted ? 1 : 0;
		ev.xclient.data.l[2] = accepted ? (long)st->xdndActionCopy : (long)None;
	}
	XSendEvent(st->dpy, src, False, 0, &ev);
	XFlush(st->dpy);
}

static void xdndFinishPending(xdndState *st, int accepted) {
	if (!st->pendingDrop) {
		return;
	}
	xdndSendFinished(st, st->dropSrc, st->dropReplyWin, st->dropVersion, accepted);
	st->pendingDrop = 0;
	st->incrMode = 0;
	st->dropSrc = None;
	st->dropReplyWin = None;
}

static int xdndSourceHasURIList(xdndState *st, Window src) {
	Atom actualType = None;
	int actualFormat = 0;
	unsigned long nitems = 0, bytesAfter = 0;
	unsigned char *prop = NULL;
	long offset = 0;
	int found = 0;

	for (;;) {
		if (XGetWindowProperty(st->dpy, src, st->xdndTypeList, offset, 1024,
				False, AnyPropertyType, &actualType, &actualFormat,
				&nitems, &bytesAfter, &prop) != Success || prop == NULL) {
			break;
		}
		if (actualFormat == 32 && actualType == XA_ATOM) {
			Atom *atoms = (Atom *)prop;
			for (unsigned long i = 0; i < nitems; i++) {
				if (atoms[i] == st->uriList) {
					found = 1;
					break;
				}
			}
		}
		XFree(prop);
		prop = NULL;
		if (found || bytesAfter == 0 || nitems == 0) {
			break;
		}
		offset += (long)nitems;
	}
	return found;
}

// xdndReadProp reads propAtom from proxyWin and deletes it.  Returns 1 if the
// property signals an INCR transfer, 0 on success (with *outBuf/*outLen set;
// *outLen == 0 marks the end of an INCR stream), or -1 on error.
static int xdndReadProp(xdndState *st, Atom propAtom, char **outBuf, size_t *outLen) {
	*outBuf = NULL;
	*outLen = 0;
	Atom actualType = None;
	int actualFormat = 0;
	unsigned long nitems = 0, bytesAfter = 0;
	unsigned char *prop = NULL;

	size_t cap = 0, len = 0;
	char *buf = NULL;
	long offset = 0;

	for (;;) {
		if (XGetWindowProperty(st->dpy, st->proxyWin, propAtom, offset, 65536,
				False, AnyPropertyType, &actualType, &actualFormat,
				&nitems, &bytesAfter, &prop) != Success) {
			free(buf);
			XDeleteProperty(st->dpy, st->proxyWin, propAtom);
			XFlush(st->dpy);
			return -1;
		}
		if (offset == 0 && actualType == st->incr) {
			if (prop != NULL) {
				XFree(prop);
			}
			XDeleteProperty(st->dpy, st->proxyWin, propAtom);
			XFlush(st->dpy);
			return 1;
		}
		if (actualType == None || actualFormat != 8) {
			if (prop != NULL) {
				XFree(prop);
			}
			free(buf);
			XDeleteProperty(st->dpy, st->proxyWin, propAtom);
			XFlush(st->dpy);
			return -1;
		}
		if (nitems > 0 && prop != NULL) {
			if (len + nitems > XDND_MAX_BYTES) {
				XFree(prop);
				free(buf);
				XDeleteProperty(st->dpy, st->proxyWin, propAtom);
				XFlush(st->dpy);
				return -1;
			}
			if (len + nitems > cap) {
				size_t newCap = cap ? cap * 2 : 4096;
				while (newCap < len + nitems) {
					newCap *= 2;
				}
				char *nb = realloc(buf, newCap);
				if (nb == NULL) {
					XFree(prop);
					free(buf);
					XDeleteProperty(st->dpy, st->proxyWin, propAtom);
					XFlush(st->dpy);
					return -1;
				}
				buf = nb;
				cap = newCap;
			}
			memcpy(buf + len, prop, nitems);
			len += nitems;
		}
		if (prop != NULL) {
			XFree(prop);
			prop = NULL;
		}
		if (bytesAfter == 0 || nitems == 0) {
			break;
		}
		offset += (long)(nitems / 4);
	}
	XDeleteProperty(st->dpy, st->proxyWin, propAtom);
	XFlush(st->dpy);
	*outBuf = buf;
	*outLen = len;
	return 0;
}

static int xdndNextEvent(xdndState *st, char **outBuf, size_t *outLen) {
	*outBuf = NULL;
	*outLen = 0;
	if (XPending(st->dpy) == 0) {
		return XDND_EV_NONE;
	}
	XEvent ev;
	XNextEvent(st->dpy, &ev);

	switch (ev.type) {
	case ClientMessage: {
		Atom mt = ev.xclient.message_type;
		if (mt == st->xdndEnter) {
			Window src = (Window)ev.xclient.data.l[0];
			unsigned long flags = (unsigned long)ev.xclient.data.l[1];
			int ver = (int)((flags >> 24) & 0xff);
			int more = (int)(flags & 1);
			int hasURI = 0;
			for (int i = 2; i <= 4; i++) {
				if ((Atom)ev.xclient.data.l[i] == st->uriList) {
					hasURI = 1;
					break;
				}
			}
			if (!hasURI && more && src != None) {
				hasURI = xdndSourceHasURIList(st, src);
			}
			st->active = 1;
			st->srcWin = src;
			st->replyWin = ev.xclient.window ? ev.xclient.window : st->targetWin;
			st->version = ver;
			st->accepts = hasURI;
			return XDND_EV_HANDLED;
		}
		if (mt == st->xdndPosition) {
			Window src = (Window)ev.xclient.data.l[0];
			Window replyWin = ev.xclient.window ? ev.xclient.window :
				(st->replyWin ? st->replyWin : st->targetWin);
			int accept = st->active && st->srcWin == src && st->accepts;
			xdndSendStatus(st, src, replyWin, accept);
			return XDND_EV_HANDLED;
		}
		if (mt == st->xdndLeave) {
			Window src = (Window)ev.xclient.data.l[0];
			if (st->active && st->srcWin == src) {
				st->active = 0;
				st->srcWin = None;
				st->accepts = 0;
			}
			return XDND_EV_HANDLED;
		}
		if (mt == st->xdndDrop) {
			Window src = (Window)ev.xclient.data.l[0];
			Time ts = (st->version >= 1) ? (Time)ev.xclient.data.l[2] : CurrentTime;
			Window replyWin = ev.xclient.window ? ev.xclient.window :
				(st->replyWin ? st->replyWin : st->targetWin);
			int ver = st->version;
			int accept = st->active && st->srcWin == src && st->accepts;
			st->active = 0;
			st->srcWin = None;
			st->accepts = 0;
			if (!accept) {
				xdndSendFinished(st, src, replyWin, ver, 0);
				return XDND_EV_HANDLED;
			}
			if (st->pendingDrop) {
				xdndFinishPending(st, 0);
			}
			st->pendingDrop = 1;
			st->dropSrc = src;
			st->dropReplyWin = replyWin;
			st->dropVersion = ver;
			st->incrMode = 0;
			XDeleteProperty(st->dpy, st->proxyWin, st->dataProp);
			XConvertSelection(st->dpy, st->xdndSelection, st->uriList,
				st->dataProp, st->proxyWin, ts);
			XFlush(st->dpy);
			return XDND_EV_HANDLED;
		}
		return XDND_EV_HANDLED;
	}
	case SelectionNotify: {
		if (!st->pendingDrop ||
			ev.xselection.selection != st->xdndSelection ||
			ev.xselection.requestor != st->proxyWin) {
			return XDND_EV_HANDLED;
		}
		if (ev.xselection.property == None) {
			xdndFinishPending(st, 0);
			return XDND_EV_DROP_FAILED;
		}
		int rc = xdndReadProp(st, ev.xselection.property, outBuf, outLen);
		if (rc == 1) {
			st->incrMode = 1;
			return XDND_EV_INCR_START;
		}
		if (rc < 0) {
			xdndFinishPending(st, 0);
			return XDND_EV_DROP_FAILED;
		}
		xdndFinishPending(st, 1);
		return XDND_EV_DATA;
	}
	case PropertyNotify: {
		if (!st->pendingDrop || !st->incrMode ||
			ev.xproperty.window != st->proxyWin ||
			ev.xproperty.atom != st->dataProp ||
			ev.xproperty.state != PropertyNewValue) {
			return XDND_EV_HANDLED;
		}
		int rc = xdndReadProp(st, st->dataProp, outBuf, outLen);
		if (rc != 0) {
			xdndFinishPending(st, 0);
			return XDND_EV_DROP_FAILED;
		}
		if (*outLen == 0) {
			xdndFinishPending(st, 1);
		}
		return XDND_EV_INCR_CHUNK;
	}
	}
	return XDND_EV_HANDLED;
}
*/
import "C"

import (
	"os"
	"sync"
	"time"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/event"
	"golang.org/x/sys/unix"
)

const (
	xdndDropTimeout = 5 * time.Second
	xdndMaxIncrSize = 16 * 1024 * 1024
)

// fileDropper implements XDND v5 on X11 using an unmapped proxy window
// (XdndProxy) on a dedicated X11 connection, so Gio's own XNextEvent loop never
// drops or races with XDND ClientMessage and SelectionNotify events.
type fileDropper struct {
	onDrop func([]dropItem)

	mu    sync.Mutex
	wakeW *os.File
	done  chan struct{}
}

func newFileDropper(onDrop func([]dropItem)) *fileDropper {
	return &fileDropper{onDrop: onDrop}
}

func (d *fileDropper) viewEvent(_ *app.Window, e event.Event) bool {
	if d == nil {
		return false
	}
	v, ok := e.(app.X11ViewEvent)
	if !ok {
		return false
	}
	d.close()
	if !v.Valid() {
		return true
	}
	st := C.xdndCreate((*C.Display)(v.Display), C.Window(v.Window))
	if st == nil {
		return true
	}
	wakeR, wakeW, err := os.Pipe()
	if err != nil {
		C.xdndDestroy(st, 0)
		return true
	}
	done := make(chan struct{})
	d.mu.Lock()
	d.wakeW = wakeW
	d.done = done
	d.mu.Unlock()
	go d.loop(st, wakeR, done)
	return true
}

func (d *fileDropper) close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	wakeW := d.wakeW
	done := d.done
	d.wakeW = nil
	d.done = nil
	d.mu.Unlock()
	if wakeW != nil {
		wakeW.Close()
	}
	if done != nil {
		<-done
	}
}

func (d *fileDropper) loop(st *C.xdndState, wakeR *os.File, done chan struct{}) {
	defer close(done)
	defer wakeR.Close()

	broken := false
	defer func() {
		b := C.int(0)
		if broken {
			b = 1
		}
		C.xdndDestroy(st, b)
	}()

	hostname, _ := os.Hostname()
	x11fd := int32(C.xdndFD(st))
	wakefd := int32(wakeR.Fd())

	var (
		incrBuf  []byte
		deadline time.Time
	)

	deliver := func(raw []byte) {
		if d.onDrop == nil {
			return
		}
		if items := parseURIList(raw, hostname); len(items) > 0 {
			d.onDrop(items)
		}
	}

	for {
		// Drain every event already buffered inside Xlib before polling the
		// socket, because XGetWindowProperty and XSync can read ahead.
		for {
			var cbuf *C.char
			var clen C.size_t
			ev := C.xdndNextEvent(st, &cbuf, &clen)
			if ev == C.XDND_EV_NONE {
				break
			}
			var data []byte
			if cbuf != nil {
				if clen > 0 {
					data = C.GoBytes(unsafe.Pointer(cbuf), C.int(clen))
				}
				C.free(unsafe.Pointer(cbuf))
			}
			switch ev {
			case C.XDND_EV_DATA:
				incrBuf = nil
				deadline = time.Time{}
				deliver(data)
			case C.XDND_EV_INCR_START:
				incrBuf = incrBuf[:0]
				deadline = time.Now().Add(xdndDropTimeout)
			case C.XDND_EV_INCR_CHUNK:
				if len(data) == 0 {
					payload := incrBuf
					incrBuf = nil
					deadline = time.Time{}
					deliver(payload)
				} else if len(incrBuf)+len(data) > xdndMaxIncrSize {
					incrBuf = nil
					deadline = time.Time{}
					C.xdndFinishPending(st, 0)
				} else {
					incrBuf = append(incrBuf, data...)
					deadline = time.Now().Add(xdndDropTimeout)
				}
			case C.XDND_EV_DROP_FAILED:
				incrBuf = nil
				deadline = time.Time{}
			default:
				if st.pendingDrop != 0 && deadline.IsZero() {
					deadline = time.Now().Add(xdndDropTimeout)
				}
			}
		}

		if st.pendingDrop != 0 && !deadline.IsZero() && !time.Now().Before(deadline) {
			incrBuf = nil
			deadline = time.Time{}
			C.xdndFinishPending(st, 0)
		}

		C.xdndFlush(st)

		timeout := -1
		if st.pendingDrop != 0 && !deadline.IsZero() {
			ms := int(time.Until(deadline).Milliseconds())
			if ms < 1 {
				ms = 1
			}
			timeout = ms
		}

		pollfds := []unix.PollFd{
			{Fd: x11fd, Events: unix.POLLIN},
			{Fd: wakefd, Events: unix.POLLIN},
		}
		_, err := unix.Poll(pollfds, timeout)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			broken = true
			return
		}
		if pollfds[1].Revents != 0 {
			return
		}
		if pollfds[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
			broken = true
			return
		}
	}
}
