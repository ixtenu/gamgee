//go:build nogui

package main

import (
	"fmt"
	"io"
)

func defaultHasGUI() bool { return false }

func rungui(c uiConfig, stderr io.Writer) int {
	fmt.Fprintf(stderr, "gamgee: built without the graphical interface; use -t for text mode or -d for line-editor mode\n")
	return 2
}
