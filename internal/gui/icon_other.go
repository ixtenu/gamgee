//go:build !nogui && !windows && !(((linux && !android) || freebsd || openbsd) && !nox11)

package gui

import (
	"gioui.org/app"
	"gioui.org/io/event"
)

// setIcon does nothing where the window does not set its own icon: on Wayland
// and macOS the icon comes from the desktop entry or application bundle.
func setIcon(*app.Window, event.Event) bool { return false }
