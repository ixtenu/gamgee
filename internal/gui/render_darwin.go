//go:build !nogui && darwin

package gui

/*
#cgo CFLAGS: -DGL_SILENCE_DEPRECATION -Wno-deprecated-declarations -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework OpenGL -framework QuartzCore

#import <AppKit/AppKit.h>
#import <OpenGL/OpenGL.h>
#import <OpenGL/gl3.h>
#import <QuartzCore/QuartzCore.h>
#import <dispatch/dispatch.h>
#include <CoreFoundation/CoreFoundation.h>

static CFTypeRef softGLCreateContext(void) {
	@autoreleasepool {
		NSOpenGLPixelFormatAttribute attr[] = {
			NSOpenGLPFAOpenGLProfile, NSOpenGLProfileVersion3_2Core,
			NSOpenGLPFAColorSize,     24,
			NSOpenGLPFADoubleBuffer,
			0
		};
		NSOpenGLPixelFormat *pf = [[NSOpenGLPixelFormat alloc] initWithAttributes:attr];
		if (pf == nil) {
			return NULL;
		}
		NSOpenGLContext *ctx = [[NSOpenGLContext alloc] initWithFormat:pf shareContext:nil];
		return CFBridgingRetain(ctx);
	}
}

static void softGLAttachView(CFTypeRef ctxRef, CFTypeRef viewRef) {
	@autoreleasepool {
		NSOpenGLContext *ctx = (__bridge NSOpenGLContext *)ctxRef;
		NSView *view = (__bridge NSView *)viewRef;
		// Gio's default macOS build backs GioView with a CAMetalLayer;
		// replace it with a plain CALayer (keeping GioView as delegate
		// so displayLayer: still drives frames) so NSOpenGLContext can
		// draw into the view.
		if ([view.layer isKindOfClass:[CAMetalLayer class]]) {
			CALayer *layer = [CALayer layer];
			layer.frame = view.bounds;
			layer.autoresizingMask = kCALayerHeightSizable | kCALayerWidthSizable;
			layer.needsDisplayOnBoundsChange = YES;
			layer.delegate = view.layer.delegate;
			view.layer = layer;
		}
		[view setWantsBestResolutionOpenGLSurface:YES];
		[ctx setView:view];
	}
}

static void softGLUpdate(CFTypeRef ctxRef) {
	@autoreleasepool {
		NSOpenGLContext *ctx = (__bridge NSOpenGLContext *)ctxRef;
		[ctx update];
	}
}

static void softGLLock(CFTypeRef ctxRef) {
	@autoreleasepool {
		NSOpenGLContext *ctx = (__bridge NSOpenGLContext *)ctxRef;
		CGLLockContext([ctx CGLContextObj]);
		[ctx makeCurrentContext];
	}
}

static void softGLFlushAndUnlock(CFTypeRef ctxRef) {
	@autoreleasepool {
		NSOpenGLContext *ctx = (__bridge NSOpenGLContext *)ctxRef;
		[ctx flushBuffer];
		[NSOpenGLContext clearCurrentContext];
		CGLUnlockContext([ctx CGLContextObj]);
	}
}

static void softGLUnlock(CFTypeRef ctxRef) {
	@autoreleasepool {
		NSOpenGLContext *ctx = (__bridge NSOpenGLContext *)ctxRef;
		[NSOpenGLContext clearCurrentContext];
		CGLUnlockContext([ctx CGLContextObj]);
	}
}

static void softGLReleaseContext(CFTypeRef ctxRef) {
	@autoreleasepool {
		[NSOpenGLContext clearCurrentContext];
		if (ctxRef == NULL) {
			return;
		}
		if ([NSThread isMainThread]) {
			NSOpenGLContext *ctx = (__bridge NSOpenGLContext *)ctxRef;
			[ctx clearDrawable];
			CFRelease(ctxRef);
			return;
		}
		// -[NSOpenGLContext clearDrawable] touches the attached NSView
		// and must run on AppKit's main thread.  Transfer ownership of
		// ctxRef to the main queue so release cannot deadlock if the
		// main thread is currently inside gio_onDestroy.
		dispatch_async(dispatch_get_main_queue(), ^{
			@autoreleasepool {
				NSOpenGLContext *ctx = (__bridge NSOpenGLContext *)ctxRef;
				[ctx clearDrawable];
				CFRelease(ctxRef);
			}
		});
	}
}
*/
import "C"

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"runtime"

	"gioui.org/app"
	"gioui.org/gpu"
	"gioui.org/io/event"
	"gioui.org/op"
)

// fallbackRenderer drives Gio's OpenGL renderer on an NSOpenGLContext that
// allows macOS's software OpenGL renderer when no Metal or hardware-accelerated
// OpenGL device exists (for example, inside a virtual machine).  Without it,
// Gio v0.10.3 hits a typed-nil panic on Darwin when context creation fails.
type fallbackRenderer struct {
	ctx  C.CFTypeRef
	gpu  gpu.GPU
	size image.Point
}

func newFallbackRenderer() *fallbackRenderer {
	if !darwinNeedsSoftwareRenderer() {
		return nil
	}
	return &fallbackRenderer{}
}

func (r *fallbackRenderer) viewEvent(w *app.Window, e event.Event) bool {
	av, ok := e.(app.AppKitViewEvent)
	if !ok {
		return false
	}
	if !av.Valid() {
		if r.ctx != 0 || r.gpu != nil {
			w.Run(r.releaseLocked)
		}
		return true
	}
	w.Run(func() {
		r.releaseLocked()
		ctx := C.softGLCreateContext()
		if ctx == 0 {
			fmt.Fprintf(os.Stderr, "gamgee: failed to create software OpenGL context\n")
			return
		}
		C.softGLAttachView(ctx, C.CFTypeRef(av.View))
		r.ctx = ctx
		r.size = image.Point{}
	})
	return true
}

func (r *fallbackRenderer) draw(w *app.Window, ops *op.Ops, size image.Point) {
	if r == nil || size.X <= 0 || size.Y <= 0 {
		return
	}
	w.Run(func() {
		if r.ctx == 0 {
			return
		}
		if size != r.size {
			C.softGLUpdate(r.ctx)
			r.size = size
		}
		C.softGLLock(r.ctx)
		if r.gpu == nil {
			g, err := gpu.New(gpu.OpenGL{})
			if err != nil {
				C.softGLUnlock(r.ctx)
				fmt.Fprintf(os.Stderr, "gamgee: software OpenGL renderer failed: %v\n", err)
				r.releaseLocked()
				return
			}
			r.gpu = g
		}
		r.gpu.Clear(color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF})
		if err := r.gpu.Frame(ops, gpu.OpenGLRenderTarget{}, size); err != nil {
			C.softGLUnlock(r.ctx)
			fmt.Fprintf(os.Stderr, "gamgee: software OpenGL frame failed: %v\n", err)
			return
		}
		C.softGLFlushAndUnlock(r.ctx)
	})
}

func (r *fallbackRenderer) release(w *app.Window) {
	if r == nil || (r.ctx == 0 && r.gpu == nil) {
		return
	}
	// DestroyEvent arrives while gio_onDestroy is tearing down the view,
	// so w.Run cannot be used safely here; release directly on a locked
	// thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	r.releaseLocked()
}

func (r *fallbackRenderer) releaseLocked() {
	if r.gpu != nil {
		if r.ctx != 0 {
			C.softGLLock(r.ctx)
			r.gpu.Release()
			C.softGLUnlock(r.ctx)
		}
		r.gpu = nil
	}
	if r.ctx != 0 {
		C.softGLReleaseContext(r.ctx)
		r.ctx = 0
	}
	r.size = image.Point{}
}
