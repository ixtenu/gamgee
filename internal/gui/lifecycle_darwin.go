//go:build !nogui && darwin

package gui

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit

#import <AppKit/AppKit.h>

extern void gamgeeOnAppTerminate(void);
extern void gamgeeOnWindowClose(void);
extern void gamgeeOnScrollEvent(double ts, int discrete);

// GamgeeSilentResponder absorbs unhandled doCommandBySelector: calls that
// bubble up from GioView's interpretKeyEvents:.  Gio's gio_onCommandBySelector
// ignores Control-modified and function keys and lets them fall through to
// [super doCommandBySelector:], which would otherwise call NSBeep() before
// Gio delivers the key.Event to Gamgee.
@interface GamgeeSilentResponder : NSResponder
@end

@implementation GamgeeSilentResponder
- (void)doCommandBySelector:(SEL)selector {
	(void)selector;
}
@end

static id gamgeeTermObserver;
static id gamgeeCloseObserver;
static id gamgeeScrollMonitor;
static GamgeeSilentResponder *gamgeeSilentResponder;

static void gamgeeInstallTerminateObserver(void) {
	@autoreleasepool {
		if (gamgeeTermObserver != nil) {
			return;
		}
		gamgeeTermObserver = [[NSNotificationCenter defaultCenter]
			addObserverForName:NSApplicationWillTerminateNotification
			            object:nil
			             queue:nil
			        usingBlock:^(NSNotification *note) {
			            (void)note;
			            gamgeeOnAppTerminate();
			        }];
	}
}

static void gamgeeInstallScrollMonitor(void) {
	@autoreleasepool {
		if (gamgeeScrollMonitor != nil) {
			return;
		}
		gamgeeScrollMonitor = [NSEvent
			addLocalMonitorForEventsMatchingMask:NSEventMaskScrollWheel
			                             handler:^NSEvent *(NSEvent *event) {
			    int discrete = (!event.hasPreciseScrollingDeltas &&
			        event.phase == NSEventPhaseNone &&
			        event.momentumPhase == NSEventPhaseNone) ? 1 : 0;
			    gamgeeOnScrollEvent([event timestamp], discrete);
			    return event;
			}];
	}
}

static void gamgeeSilenceWindow(NSWindow *win) {
	if (gamgeeSilentResponder == nil) {
		gamgeeSilentResponder = [[GamgeeSilentResponder alloc] init];
	}
	if (win.nextResponder != gamgeeSilentResponder) {
		[gamgeeSilentResponder setNextResponder:win.nextResponder];
		[win setNextResponder:gamgeeSilentResponder];
	}
}

static void gamgeeAttachWindow(CFTypeRef viewRef) {
	@autoreleasepool {
		NSView *view = (__bridge NSView *)viewRef;
		NSWindow *win = view.window;
		if (win == nil) {
			return;
		}
		gamgeeSilenceWindow(win);
		gamgeeInstallScrollMonitor();
		if (gamgeeCloseObserver != nil) {
			[[NSNotificationCenter defaultCenter] removeObserver:gamgeeCloseObserver];
			gamgeeCloseObserver = nil;
		}
		gamgeeCloseObserver = [[NSNotificationCenter defaultCenter]
			addObserverForName:NSWindowWillCloseNotification
			            object:win
			             queue:nil
			        usingBlock:^(NSNotification *note) {
			            (void)note;
			            gamgeeOnWindowClose();
			        }];
	}
}

static void gamgeeSetIconPNG(const void *bytes, size_t len) {
	@autoreleasepool {
		NSData *data = [NSData dataWithBytes:bytes length:len];
		NSImage *img = [[NSImage alloc] initWithData:data];
		if (img != nil) {
			[NSApp setApplicationIconImage:img];
		}
	}
}

static void gamgeePostTerminateForTest(void) {
	@autoreleasepool {
		[[NSNotificationCenter defaultCenter]
			postNotificationName:NSApplicationWillTerminateNotification
			              object:nil];
	}
}
*/
import "C"

import (
	"bytes"
	"image/png"
	"sync"
	"time"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/event"

	"github.com/ixtenu/gamgee/internal/desktop"
)

type scrollSample struct {
	t        time.Duration
	discrete bool
}

var (
	termMu   sync.Mutex
	termFunc func()

	closeOnce      sync.Once
	windowClosedCh chan struct{}

	scrollMu   sync.Mutex
	scrollRing [32]scrollSample
	scrollHead int

	darwinIconOnce sync.Once
)

// installTerminateHandler registers fn to run synchronously if macOS terminates
// the application via Cmd+Q or the Quit menu item (which calls [NSApp
// terminate:] without delivering ClosingEvent or DestroyEvent to Gio).
func installTerminateHandler(fn func()) func() {
	termMu.Lock()
	termFunc = fn
	termMu.Unlock()
	C.gamgeeInstallTerminateObserver()
	return func() {
		termMu.Lock()
		termFunc = nil
		termMu.Unlock()
	}
}

func postTerminateForTest() {
	C.gamgeePostTerminateForTest()
}

// recordScrollEvent stores whether the macOS scroll-wheel NSEvent at timestamp
// ts came from a discrete notched wheel rather than a trackpad or Magic Mouse.
// Gio's os_macos.go converts [event timestamp] to time.Duration with the same
// formula, allowing pointer() to match each scroll event by e.Time.
func recordScrollEvent(ts float64, discrete bool) {
	t := time.Duration(ts*float64(time.Second) + .5)
	scrollMu.Lock()
	scrollRing[scrollHead] = scrollSample{t: t, discrete: discrete}
	scrollHead = (scrollHead + 1) % len(scrollRing)
	scrollMu.Unlock()
}

// isDiscreteScroll reports whether the macOS scroll event with timestamp t came
// from a discrete mouse wheel rather than a precise trackpad or gesture device.
func isDiscreteScroll(t time.Duration) bool {
	if t == 0 {
		return false
	}
	scrollMu.Lock()
	defer scrollMu.Unlock()
	for i := 1; i <= len(scrollRing); i++ {
		idx := (scrollHead - i + len(scrollRing)) % len(scrollRing)
		if scrollRing[idx].t == t {
			return scrollRing[idx].discrete
		}
	}
	return false
}

// newWindowClosedChan returns a channel closed when macOS posts
// NSWindowWillCloseNotification for the editor's window.  Gio v0.10.3 retains
// its NSWindow on macOS without releasing it on performClose:, so GioView's
// dealloc (and therefore DestroyEvent) never runs when the window closes.
func newWindowClosedChan() <-chan struct{} {
	windowClosedCh = make(chan struct{})
	return windowClosedCh
}

// onPlatformViewEvent configures macOS window hooks (window-close observation,
// key-beep silencing, scroll-wheel classification, and the Dock icon) when the
// AppKit view attaches to its window.
func onPlatformViewEvent(w *app.Window, e event.Event) {
	av, ok := e.(app.AppKitViewEvent)
	if !ok || !av.Valid() {
		return
	}
	w.Run(func() {
		C.gamgeeAttachWindow(C.CFTypeRef(av.View))
	})
	darwinIconOnce.Do(func() {
		ms := desktop.Icons(512)
		if len(ms) == 0 {
			return
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, ms[len(ms)-1]); err != nil || buf.Len() == 0 {
			return
		}
		b := buf.Bytes()
		w.Run(func() {
			C.gamgeeSetIconPNG(unsafe.Pointer(&b[0]), C.size_t(len(b)))
		})
	})
}
