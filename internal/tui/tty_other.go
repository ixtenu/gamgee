//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || solaris || aix)

package tui

import "github.com/gdamore/tcell/v3"

func newScreen() (tcell.Screen, error) {
	return tcell.NewScreen(tcell.OptControlStringLimit(0))
}
