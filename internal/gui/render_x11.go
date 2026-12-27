//go:build !nogui && ((linux && !android) || freebsd || openbsd) && !nox11 && !noopengl

package gui

/*
#cgo linux pkg-config: x11 egl
#cgo freebsd openbsd CFLAGS: -I/usr/X11R6/include -I/usr/local/include
#cgo freebsd openbsd LDFLAGS: -L/usr/X11R6/lib -L/usr/local/lib -lX11 -lEGL

#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <X11/Xlib.h>
#include <EGL/egl.h>
#include <EGL/eglext.h>

#ifndef EGL_GL_COLORSPACE_KHR
#define EGL_GL_COLORSPACE_KHR 0x309D
#endif
#ifndef EGL_GL_COLORSPACE_SRGB_KHR
#define EGL_GL_COLORSPACE_SRGB_KHR 0x3089
#endif

typedef struct {
	Display    *dpy;
	EGLDisplay  eglDisp;
	EGLContext  ctx;
	EGLSurface  surf;
	int         surfaceless;
} x11EGL;

static int x11MissingMITSHM(void) {
	XInitThreads();
	Display *dpy = XOpenDisplay(NULL);
	if (dpy == NULL) {
		return 0;
	}
	int op, ev, err;
	int has = XQueryExtension(dpy, "MIT-SHM", &op, &ev, &err);
	XCloseDisplay(dpy);
	return has ? 0 : 1;
}

static int eglHasExt(const char *exts, const char *want) {
	if (exts == NULL || want == NULL) {
		return 0;
	}
	size_t len = strlen(want);
	const char *p = exts;
	while ((p = strstr(p, want)) != NULL) {
		if ((p == exts || p[-1] == ' ') && (p[len] == '\0' || p[len] == ' ')) {
			return 1;
		}
		p += len;
	}
	return 0;
}

static x11EGL *x11EGLCreate(Display *gioDpy, Window win, int requireAlphaForSRGB,
	char *errBuf, size_t errCap) {
	// Ensure Gio's XCreateWindow / XMapWindow requests have been processed
	// by the server before our separate connection references win.
	XSync(gioDpy, False);

	Display *dpy = XOpenDisplay(XDisplayString(gioDpy));
	if (dpy == NULL) {
		snprintf(errBuf, errCap, "XOpenDisplay failed");
		return NULL;
	}

	EGLDisplay eglDisp = eglGetDisplay((EGLNativeDisplayType)dpy);
	if (eglDisp == EGL_NO_DISPLAY) {
		eglDisp = eglGetDisplay(EGL_DEFAULT_DISPLAY);
	}
	if (eglDisp == EGL_NO_DISPLAY) {
		snprintf(errBuf, errCap, "eglGetDisplay failed: 0x%x", eglGetError());
		XCloseDisplay(dpy);
		return NULL;
	}

	EGLint major = 0, minor = 0;
	if (!eglInitialize(eglDisp, &major, &minor)) {
		snprintf(errBuf, errCap, "eglInitialize failed: 0x%x", eglGetError());
		XCloseDisplay(dpy);
		return NULL;
	}

	const char *exts = eglQueryString(eglDisp, EGL_EXTENSIONS);
	int srgb = (major > 1 || minor >= 5 || eglHasExt(exts, "EGL_KHR_gl_colorspace"));
	int surfaceless = eglHasExt(exts, "EGL_KHR_surfaceless_context");

	EGLint attribs[16];
	int n = 0;
	attribs[n++] = EGL_RENDERABLE_TYPE; attribs[n++] = EGL_OPENGL_ES2_BIT;
	attribs[n++] = EGL_SURFACE_TYPE;    attribs[n++] = EGL_WINDOW_BIT;
	attribs[n++] = EGL_BLUE_SIZE;       attribs[n++] = 8;
	attribs[n++] = EGL_GREEN_SIZE;      attribs[n++] = 8;
	attribs[n++] = EGL_RED_SIZE;        attribs[n++] = 8;
	attribs[n++] = EGL_CONFIG_CAVEAT;   attribs[n++] = EGL_NONE;
	int alphaPos = n;
	if (srgb && requireAlphaForSRGB) {
		// Match Gio's workaround for Mesa drivers that crash if an sRGB
		// framebuffer is requested without alpha.
		attribs[n++] = EGL_ALPHA_SIZE; attribs[n++] = 8;
	}
	attribs[n++] = EGL_NONE;

	EGLConfig cfg = NULL;
	EGLint ncfg = 0;
	if (!eglChooseConfig(eglDisp, attribs, &cfg, 1, &ncfg)) {
		snprintf(errBuf, errCap, "eglChooseConfig failed: 0x%x", eglGetError());
		eglTerminate(eglDisp);
		XCloseDisplay(dpy);
		return NULL;
	}
	if (ncfg == 0 && srgb && requireAlphaForSRGB) {
		srgb = 0;
		attribs[alphaPos] = EGL_NONE;
		if (!eglChooseConfig(eglDisp, attribs, &cfg, 1, &ncfg)) {
			snprintf(errBuf, errCap, "eglChooseConfig failed: 0x%x", eglGetError());
			eglTerminate(eglDisp);
			XCloseDisplay(dpy);
			return NULL;
		}
	}
	if (ncfg == 0 && !eglHasExt(exts, "EGL_KHR_no_config_context")) {
		snprintf(errBuf, errCap, "eglChooseConfig returned no configs");
		eglTerminate(eglDisp);
		XCloseDisplay(dpy);
		return NULL;
	}

	EGLint ctxAttribs3[] = { EGL_CONTEXT_CLIENT_VERSION, 3, EGL_NONE };
	EGLContext ctx = eglCreateContext(eglDisp, cfg, EGL_NO_CONTEXT, ctxAttribs3);
	if (ctx == EGL_NO_CONTEXT) {
		EGLint ctxAttribs2[] = { EGL_CONTEXT_CLIENT_VERSION, 2, EGL_NONE };
		ctx = eglCreateContext(eglDisp, cfg, EGL_NO_CONTEXT, ctxAttribs2);
		if (ctx == EGL_NO_CONTEXT) {
			snprintf(errBuf, errCap, "eglCreateContext failed: 0x%x", eglGetError());
			eglTerminate(eglDisp);
			XCloseDisplay(dpy);
			return NULL;
		}
	}

	EGLSurface surf = EGL_NO_SURFACE;
	if (srgb) {
		EGLint srgbAttribs[] = {
			EGL_GL_COLORSPACE_KHR, EGL_GL_COLORSPACE_SRGB_KHR,
			EGL_NONE
		};
		surf = eglCreateWindowSurface(eglDisp, cfg, (EGLNativeWindowType)win, srgbAttribs);
	}
	if (surf == EGL_NO_SURFACE) {
		EGLint plainAttribs[] = { EGL_NONE };
		surf = eglCreateWindowSurface(eglDisp, cfg, (EGLNativeWindowType)win, plainAttribs);
	}
	if (surf == EGL_NO_SURFACE) {
		snprintf(errBuf, errCap, "eglCreateWindowSurface failed: 0x%x", eglGetError());
		eglDestroyContext(eglDisp, ctx);
		eglTerminate(eglDisp);
		XCloseDisplay(dpy);
		return NULL;
	}

	if (!eglMakeCurrent(eglDisp, surf, surf, ctx)) {
		snprintf(errBuf, errCap, "eglMakeCurrent failed: 0x%x", eglGetError());
		eglDestroySurface(eglDisp, surf);
		eglDestroyContext(eglDisp, ctx);
		eglTerminate(eglDisp);
		XCloseDisplay(dpy);
		return NULL;
	}
	eglSwapInterval(eglDisp, 1);
	eglMakeCurrent(eglDisp, EGL_NO_SURFACE, EGL_NO_SURFACE, EGL_NO_CONTEXT);

	x11EGL *e = calloc(1, sizeof(x11EGL));
	if (e == NULL) {
		snprintf(errBuf, errCap, "out of memory");
		eglDestroySurface(eglDisp, surf);
		eglDestroyContext(eglDisp, ctx);
		eglTerminate(eglDisp);
		XCloseDisplay(dpy);
		return NULL;
	}
	e->dpy = dpy;
	e->eglDisp = eglDisp;
	e->ctx = ctx;
	e->surf = surf;
	e->surfaceless = surfaceless;
	return e;
}

static int x11EGLSyncHeight(x11EGL *e) {
	EGLint h = 0;
	if (!eglQuerySurface(e->eglDisp, e->surf, EGL_HEIGHT, &h)) {
		return 0;
	}
	return (int)h;
}

static int x11EGLMakeCurrent(x11EGL *e) {
	return eglMakeCurrent(e->eglDisp, e->surf, e->surf, e->ctx) == EGL_TRUE;
}

static int x11IgnoreError(Display *dpy, XErrorEvent *ev) {
	(void)dpy;
	(void)ev;
	return 0;
}

static int x11EGLMakeCurrentForRelease(x11EGL *e, int viewGone) {
	if (e->surfaceless) {
		return eglMakeCurrent(e->eglDisp, EGL_NO_SURFACE, EGL_NO_SURFACE, e->ctx) == EGL_TRUE;
	}
	if (viewGone) {
		return 0;
	}
	int (*old)(Display *, XErrorEvent *) = NULL;
	if (e->dpy != NULL) {
		old = XSetErrorHandler(x11IgnoreError);
	}
	EGLBoolean ok = eglMakeCurrent(e->eglDisp, e->surf, e->surf, e->ctx);
	if (e->dpy != NULL) {
		XSync(e->dpy, False);
		XSetErrorHandler(old);
	}
	return ok == EGL_TRUE;
}

static void x11EGLReleaseCurrent(x11EGL *e) {
	eglMakeCurrent(e->eglDisp, EGL_NO_SURFACE, EGL_NO_SURFACE, EGL_NO_CONTEXT);
}

static EGLint x11EGLSwapAndRelease(x11EGL *e) {
	EGLint err = EGL_SUCCESS;
	if (!eglSwapBuffers(e->eglDisp, e->surf)) {
		err = eglGetError();
		if (err == EGL_SUCCESS) {
			err = EGL_BAD_SURFACE;
		}
	}
	eglMakeCurrent(e->eglDisp, EGL_NO_SURFACE, EGL_NO_SURFACE, EGL_NO_CONTEXT);
	return err;
}

static void x11EGLDestroy(x11EGL *e) {
	if (e == NULL) {
		return;
	}
	int (*old)(Display *, XErrorEvent *) = NULL;
	if (e->dpy != NULL) {
		old = XSetErrorHandler(x11IgnoreError);
	}
	eglWaitClient();
	eglMakeCurrent(e->eglDisp, EGL_NO_SURFACE, EGL_NO_SURFACE, EGL_NO_CONTEXT);
	if (e->surf != EGL_NO_SURFACE) {
		eglDestroySurface(e->eglDisp, e->surf);
	}
	if (e->ctx != EGL_NO_CONTEXT) {
		eglDestroyContext(e->eglDisp, e->ctx);
	}
	eglTerminate(e->eglDisp);
	if (e->dpy != NULL) {
		XSync(e->dpy, False);
		XCloseDisplay(e->dpy);
		XSetErrorHandler(old);
	}
	free(e);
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

// fallbackRenderer drives Gio's OpenGL renderer on a self-managed X11 EGL
// surface when the X server does not offer the MIT-SHM extension.
//
// In Mesa's X11 EGL swrast loader (src/egl/drivers/dri2/platform_x11.c),
// swrastGetDrawableInfo queries the resized window geometry without updating
// dri2_surf->base.Height, and the non-SHM presentation path (swrastPutImage2)
// clamps the copied height to that stale base.Height.  Because Gio's built-in
// X11 EGL context never calls eglQuerySurface, growing a window vertically past
// its initial height leaves the added strip unpainted.  Calling
// eglQuerySurface(EGL_HEIGHT) on resize updates base.Width and base.Height in
// Mesa's dri2_query_surface and avoids the bug.
type fallbackRenderer struct {
	egl  *C.x11EGL
	gpu  gpu.GPU
	size image.Point
}

func newFallbackRenderer() *fallbackRenderer {
	if waylandAvailable() {
		return nil
	}
	if C.x11MissingMITSHM() == 0 {
		return nil
	}
	return &fallbackRenderer{}
}

func (r *fallbackRenderer) viewEvent(w *app.Window, e event.Event) bool {
	xv, ok := e.(app.X11ViewEvent)
	if !ok {
		return false
	}
	if !xv.Valid() {
		r.release(w)
		return true
	}
	w.Run(func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		r.releaseLocked(false)
		var errBuf [256]C.char
		reqAlpha := C.int(0)
		if runtime.GOOS == "linux" {
			reqAlpha = 1
		}
		egl := C.x11EGLCreate((*C.Display)(xv.Display), C.Window(xv.Window), reqAlpha,
			&errBuf[0], C.size_t(len(errBuf)))
		if egl == nil {
			fmt.Fprintf(os.Stderr, "gamgee: failed to create X11 EGL context: %s\n",
				C.GoString(&errBuf[0]))
			return
		}
		r.egl = egl
		r.size = image.Point{}
	})
	return true
}

func (r *fallbackRenderer) draw(w *app.Window, ops *op.Ops, size image.Point) {
	if r == nil || size.X <= 0 || size.Y <= 0 {
		return
	}
	w.Run(func() {
		if r.egl == nil {
			return
		}
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if size != r.size {
			if h := int(C.x11EGLSyncHeight(r.egl)); h == size.Y {
				r.size = size
			}
		}
		if C.x11EGLMakeCurrent(r.egl) == 0 {
			fmt.Fprintf(os.Stderr, "gamgee: eglMakeCurrent failed: 0x%x\n", C.eglGetError())
			return
		}
		if r.gpu == nil {
			g, err := gpu.New(gpu.OpenGL{})
			if err != nil {
				C.x11EGLReleaseCurrent(r.egl)
				fmt.Fprintf(os.Stderr, "gamgee: X11 EGL renderer failed: %v\n", err)
				r.releaseLocked(false)
				return
			}
			r.gpu = g
		}
		r.gpu.Clear(color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF})
		if err := r.gpu.Frame(ops, gpu.OpenGLRenderTarget{}, size); err != nil {
			C.x11EGLReleaseCurrent(r.egl)
			fmt.Fprintf(os.Stderr, "gamgee: X11 EGL frame failed: %v\n", err)
			return
		}
		if err := C.x11EGLSwapAndRelease(r.egl); err != C.EGL_SUCCESS {
			fmt.Fprintf(os.Stderr, "gamgee: eglSwapBuffers failed: 0x%x\n", err)
		}
	})
}

func (r *fallbackRenderer) release(w *app.Window) {
	if r == nil || (r.egl == nil && r.gpu == nil) {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	r.releaseLocked(true)
}

func (r *fallbackRenderer) releaseLocked(viewGone bool) {
	if r.gpu != nil {
		gone := C.int(0)
		if viewGone {
			gone = 1
		}
		if r.egl != nil && C.x11EGLMakeCurrentForRelease(r.egl, gone) != 0 {
			r.gpu.Release()
			C.x11EGLReleaseCurrent(r.egl)
		}
		r.gpu = nil
	}
	if r.egl != nil {
		C.x11EGLDestroy(r.egl)
		r.egl = nil
	}
	r.size = image.Point{}
}
