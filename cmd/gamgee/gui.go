//go:build !nogui

package main

import (
	"io"

	"github.com/ixtenu/gamgee/internal/config"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/gui"
)

func rungui(c guiConfig, stderr io.Writer) int {
	dc := displayConfig(c.file)
	o := gui.Options{
		Core:              c.core,
		Keys:              dc.Keys,
		Theme:             dc.Theme,
		FontFamily:        dc.FontFamily,
		FontSize:          dc.FontSize,
		WheelLines:        dc.WheelLines,
		DoubleClick:       dc.DoubleClick,
		FocusFollowsMouse: dc.FocusFollowsMouse,
		LogInput:          c.logInput,
		Commands:          c.commands,
		QuietCommands:     c.quietCommands,
		WindowSize:        c.windowSize,
	}
	if c.reload != nil {
		o.ReloadConfig = func() (core.HostConfig, gui.DisplayConfig, error) {
			f, warnings, err := c.reload()
			if err != nil {
				return core.HostConfig{}, gui.DisplayConfig{}, err
			}
			return hostConfig(f, warnings), displayConfig(f), nil
		}
	}
	gui.Main(o) // does not return
	return 0
}

func displayConfig(f *config.Config) gui.DisplayConfig {
	th := gui.ThemeFromColors(f.Colors.Foreground, f.Colors.Background, f.Colors.Border)
	return gui.DisplayConfig{
		Keys:              f.Keys,
		Theme:             &th,
		FontFamily:        f.Font.Family,
		FontSize:          float32(f.Font.Size),
		WheelLines:        f.WheelLines,
		DoubleClick:       f.DoubleClick,
		FocusFollowsMouse: f.FocusFollowsMouse,
	}
}
