//go:build !nogui

package main

import (
	"io"
	"os"
	"runtime"

	"github.com/ixtenu/gamgee/internal/config"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/gui"
)

func defaultHasGUI() bool {
	switch runtime.GOOS {
	case "darwin", "windows":
		return os.Getenv("SSH_TTY") == "" && os.Getenv("SSH_CONNECTION") == ""
	case "linux", "freebsd", "openbsd", "netbsd", "dragonfly":
		return os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("DISPLAY") != ""
	default:
		return true
	}
}

func rungui(c uiConfig, stderr io.Writer) int {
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
	th := gui.ThemeFromColors(f.Colors)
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
