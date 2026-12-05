//go:build !nogui && ((linux && !android) || freebsd || openbsd)

package gui

import (
	"gioui.org/app"
	"gioui.org/io/event"
)

// isX11 reports which window system e says the window is on.  ok is false if e
// does not say.
func isX11(e event.Event) (x11, ok bool) {
	switch e.(type) {
	case app.X11ViewEvent:
		return true, true
	case app.WaylandViewEvent:
		return false, true
	}
	return false, false
}
