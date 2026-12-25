//go:build !nogui && !windows && !darwin && !(((linux && !android) || freebsd || openbsd) && !nox11)

package gui

import (
	"gioui.org/app"
	"gioui.org/io/event"
)

type fileDropper struct{}

func newFileDropper(func([]dropItem)) *fileDropper { return nil }

func (*fileDropper) viewEvent(*app.Window, event.Event) bool { return false }

func (*fileDropper) close() {}
