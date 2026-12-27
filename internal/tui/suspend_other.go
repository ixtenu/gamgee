//go:build !unix

package tui

import (
	"os"

	"github.com/gdamore/tcell/v3"
)

func notifyCONT() (chan os.Signal, func())    { return nil, func() {} }
func canSuspend() bool                        { return false }
func stopWithTSTP(chan os.Signal)             {}
func waitForeground(chan os.Signal) os.Signal { return nil }
func drainSignals(chan os.Signal)             {}
func resumeScreen(s tcell.Screen) error       { return s.Resume() }
