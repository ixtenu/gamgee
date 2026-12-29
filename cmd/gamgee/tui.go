package main

import (
	"fmt"
	"io"
	"os"

	"github.com/ixtenu/gamgee/internal/config"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/lineedit"
	"github.com/ixtenu/gamgee/internal/tui"
)

func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	return ok && f != nil && lineedit.IsTerminal(f.Fd())
}

func runtui(c uiConfig, stderr io.Writer) int {
	if os.Getenv("TERM") == "dumb" {
		fmt.Fprintf(stderr, "gamgee: text-mode interface is not supported on TERM=dumb; use -d for line-editor mode\n")
		return 1
	}
	if !isTerminal(c.stdin) || !isTerminal(c.stdout) {
		fmt.Fprintf(stderr, "gamgee: text-mode interface requires a terminal; use -d for line-editor mode\n")
		return 1
	}
	dc := tuiDisplayConfig(c.file)
	o := tui.Options{
		Core:              c.core,
		Keys:              dc.Keys,
		WheelLines:        dc.WheelLines,
		DoubleClick:       dc.DoubleClick,
		FocusFollowsMouse: dc.FocusFollowsMouse,
		LogInput:          c.logInput,
		Commands:          c.commands,
		QuietCommands:     c.quietCommands,
		Stderr:            stderr,
	}
	if c.logInput {
		if f, ok := stderr.(*os.File); ok && !lineedit.IsTerminal(f.Fd()) {
			o.LogWriter = f
		}
	}
	if c.reload != nil {
		o.ReloadConfig = func() (core.HostConfig, tui.DisplayConfig, error) {
			f, warnings, err := c.reload()
			if err != nil {
				return core.HostConfig{}, tui.DisplayConfig{}, err
			}
			return hostConfig(f, warnings), tuiDisplayConfig(f), nil
		}
	}
	return tui.Run(o)
}

func tuiDisplayConfig(f *config.Config) tui.DisplayConfig {
	return tui.DisplayConfig{
		Keys:              f.Keys,
		WheelLines:        f.WheelLines,
		DoubleClick:       f.DoubleClick,
		FocusFollowsMouse: f.FocusFollowsMouse,
	}
}
