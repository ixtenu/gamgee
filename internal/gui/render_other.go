//go:build !nogui && !darwin

package gui

import (
	"image"

	"gioui.org/app"
	"gioui.org/io/event"
	"gioui.org/op"
)

type fallbackRenderer struct{}

func newFallbackRenderer() *fallbackRenderer                      { return nil }
func (*fallbackRenderer) viewEvent(*app.Window, event.Event) bool { return false }
func (*fallbackRenderer) draw(*app.Window, *op.Ops, image.Point)  {}
func (*fallbackRenderer) release(*app.Window)                     {}
