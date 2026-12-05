//go:build !nogui && !((linux && !android) || freebsd || openbsd)

package gui

import "gioui.org/io/event"

// isX11 reports which window system e says the window is on.  Elsewhere than on
// Unix it is never X11.
func isX11(e event.Event) (x11, ok bool) { return false, false }
