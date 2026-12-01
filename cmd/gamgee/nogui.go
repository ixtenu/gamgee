//go:build nogui

package main

import (
	"fmt"
	"io"
)

func rungui(c guiConfig, stderr io.Writer) int {
	fmt.Fprintf(stderr, "gamgee: built without the graphical interface; use -d for line-editor mode\n")
	return 2
}
