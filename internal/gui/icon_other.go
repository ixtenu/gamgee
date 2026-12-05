//go:build !nogui && !(((linux && !android) || freebsd || openbsd) && !nox11)

package gui

import "gioui.org/io/event"

// setIcon does nothing where there is no X11: elsewhere the icon comes from the
// desktop entry, or the program's package, not from the window.
func setIcon(e event.Event) {}
