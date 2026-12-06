//go:build !nogui

package main

import (
	"io"

	"github.com/ixtenu/gamgee/internal/gui"
)

func rungui(c guiConfig, stderr io.Writer) int {
	o := gui.Options{
		Core:              c.core,
		Keys:              c.file.Keys,
		FontFamily:        c.file.Font.Family,
		FontSize:          float32(c.file.Font.Size),
		WheelLines:        c.file.WheelLines,
		FocusFollowsMouse: c.file.FocusFollowsMouse,
		LogInput:          c.logInput,
		Commands:          c.commands,
	}
	th := gui.ThemeFromColors(c.file.Colors.Foreground, c.file.Colors.Background, c.file.Colors.Border)
	o.Theme = &th
	gui.Main(o) // does not return
	return 0
}
