//go:build !nogui && !darwin

package gui

import (
	"time"

	"gioui.org/app"
	"gioui.org/io/event"
)

func installTerminateHandler(func()) func()        { return func() {} }
func newWindowClosedChan() <-chan struct{}         { return nil }
func onPlatformViewEvent(*app.Window, event.Event) {}
func isDiscreteScroll(time.Duration) bool          { return false }
