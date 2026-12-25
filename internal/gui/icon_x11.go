//go:build !nogui && ((linux && !android) || freebsd || openbsd) && !nox11

package gui

/*
#cgo linux pkg-config: x11
#cgo freebsd openbsd CFLAGS: -I/usr/X11R6/include -I/usr/local/include
#cgo freebsd openbsd LDFLAGS: -L/usr/X11R6/lib -L/usr/local/lib -lX11

#include <stdlib.h>
#include <X11/Xlib.h>
#include <X11/Xatom.h>
*/
import "C"

import (
	"image"
	"image/color"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/event"

	"github.com/ixtenu/gamgee/internal/desktop"
)

// iconLargest is the largest size of the icon the window offers on X11.  A
// window manager scales the nearest; larger ones would only make the property
// bigger.
const iconLargest = 128

// setIcon gives the window its icon, if e says that the window is on X11.
// There the window manager takes it from the window's _NET_WM_ICON, which Gio
// does not set.  On Wayland the compositor finds it through the desktop entry
// that the window's app_id names, so nothing need be done.
//
// Gio has had Xlib made safe for threads, and calls it on this goroutine in any
// case.
func setIcon(_ *app.Window, e event.Event) bool {
	v, ok := e.(app.X11ViewEvent)
	if !ok || !v.Valid() {
		return false
	}
	dpy := (*C.Display)(v.Display)
	name := C.CString("_NET_WM_ICON")
	defer C.free(unsafe.Pointer(name))
	prop := C.XInternAtom(dpy, name, C.False)
	// Xlib takes each value of a property of format 32 as a C long,
	// whatever the size of a long.
	vals := netWMIcon(desktop.Icons(iconLargest))
	data := make([]C.ulong, len(vals))
	for i, v := range vals {
		data[i] = C.ulong(v)
	}
	C.XChangeProperty(dpy, C.Window(v.Window), prop, C.XA_CARDINAL, 32, C.PropModeReplace,
		(*C.uchar)(unsafe.Pointer(&data[0])), C.int(len(data)))
	C.XFlush(dpy)
	return true
}

// netWMIcon returns images as _NET_WM_ICON holds them: for each, its width and
// height, then its pixels row by row as 0xAARRGGBB, not premultiplied.
func netWMIcon(ms []image.Image) []uint32 {
	var vals []uint32
	for _, m := range ms {
		r := m.Bounds()
		vals = append(vals, uint32(r.Dx()), uint32(r.Dy()))
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				c := color.NRGBAModel.Convert(m.At(x, y)).(color.NRGBA)
				vals = append(vals, uint32(c.A)<<24|uint32(c.R)<<16|uint32(c.G)<<8|uint32(c.B))
			}
		}
	}
	return vals
}
