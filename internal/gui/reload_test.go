//go:build !nogui

package gui

import (
	"errors"
	"image"
	"image/color"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/font/gofont"
	"gioui.org/unit"

	"github.com/ixtenu/gamgee/internal/config"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/link"
)

func TestReloadDisplayConfig(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("one\ntwo\nthree\nfour\nfive\nsix\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var nextHost core.HostConfig
	var nextDisp DisplayConfig
	var nextErr error

	u := &ui{
		o: Options{
			Core: core.Config{Files: []string{"f.txt"}},
			ReloadConfig: func() (core.HostConfig, DisplayConfig, error) {
				mu.Lock()
				defer mu.Unlock()
				return nextHost, nextDisp, nextErr
			},
		},
		shaper:      NewShaper(false, gofont.Collection()),
		fontCatalog: func() *fontCatalog { return collectionFontCatalog(gofont.Collection()) },
		link:        link.New(nil),
		size:        image.Pt(900, 400),
		stop:        make(chan struct{}),
		hostDone:    make(chan struct{}),
	}
	u.paint.Theme = DefaultTheme()
	u.initFont(collectionFontCatalog(gofont.Collection()))
	u.setMetric(unit.Metric{PxPerDp: 1, PxPerSp: 1})
	u.start()
	t.Cleanup(func() {
		u.stopHost()
		select {
		case <-u.hostDone:
		case <-time.After(10 * time.Second):
			t.Error("host did not exit")
		}
	})

	settle := func() {
		t.Helper()
		for {
			u.link.WaitIdle()
			if !u.serve() {
				break
			}
		}
	}
	cmdText := func() string {
		var b strings.Builder
		for _, w := range u.term.Scene().Windows {
			if w.Command {
				for _, l := range w.Lines {
					b.WriteString(string(l.Runes))
				}
			}
		}
		return b.String()
	}

	settle()
	u.term.Command("B f.txt")
	settle()

	baseHeight := u.font.LineHeight()
	if advI, advW := u.font.Advance([]rune{'i'}), u.font.Advance([]rune{'W'}); advI != advW {
		t.Fatalf("initial Go Mono not monospaced: i=%d W=%d", advI, advW)
	}

	// Reload colors, proportional Go font at 24pt, wheel lines,
	// focus-follows-mouse, and a custom key binding.
	fg := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	bg := []color.NRGBA{{R: 0x10, G: 0x20, B: 0x30, A: 0xFF}}
	cmdFG := color.NRGBA{R: 0xFF, G: 0xE0, B: 0xA0, A: 0xFF}
	cmdBG := color.NRGBA{R: 0x08, G: 0x18, B: 0x28, A: 0xFF}
	cmdBord := color.NRGBA{R: 0x40, G: 0x60, B: 0x80, A: 0xFF}
	menuBG := color.NRGBA{R: 0x10, G: 0x28, B: 0x18, A: 0xFF}
	menuBord := color.NRGBA{R: 0x30, G: 0x70, B: 0x40, A: 0xFF}
	dark := ThemeFromColors(config.Colors{
		Foreground: &fg,
		Background: bg,
		Command:    config.ColorSet{Foreground: &cmdFG, Background: &cmdBG, Border: &cmdBord},
		Menu:       config.ColorSet{Background: &menuBG, Border: &menuBord},
	})
	customKeys := keys.Default()
	f8, _ := keys.ParseKey("F8")
	customKeys.Bind(f8, keys.Action{Command: keys.Cmd, Arg: "o"})

	mu.Lock()
	nextHost = core.HostConfig{}
	nextDisp = DisplayConfig{
		Keys:              customKeys,
		Theme:             &dark,
		FontFamily:        "Go",
		FontSize:          24,
		WheelLines:        7,
		DoubleClick:       1000,
		FocusFollowsMouse: true,
	}
	nextErr = nil
	mu.Unlock()

	u.term.Command("C")
	settle()

	if u.paint.Theme.Text != fg || len(u.paint.Theme.Back) != 1 || u.paint.Theme.Back[0] != bg[0] ||
		u.paint.Theme.CmdText != cmdFG || u.paint.Theme.CmdBack != cmdBG || u.paint.Theme.CmdBorder != cmdBord ||
		u.paint.Theme.MenuText != fg || u.paint.Theme.MenuBack != menuBG || u.paint.Theme.MenuBorder != menuBord {
		t.Errorf("theme did not update: %+v", u.paint.Theme)
	}
	if u.font.LineHeight() <= baseHeight {
		t.Errorf("font LineHeight = %d, want > %d for 24pt", u.font.LineHeight(), baseHeight)
	}
	if advI, advW := u.font.Advance([]rune{'i'}), u.font.Advance([]rune{'W'}); advI >= advW {
		t.Errorf("reloaded Go font not proportional: i=%d W=%d", advI, advW)
	}
	// Check that open file windows reflowed to the new line height.
	checkedLines := false
	for _, w := range u.term.Scene().Windows {
		if !w.Command && len(w.Lines) >= 2 {
			if dy := w.Lines[1].Y - w.Lines[0].Y; dy != u.font.LineHeight() {
				t.Errorf("file window line spacing = %d, want %d", dy, u.font.LineHeight())
			}
			checkedLines = true
		}
	}
	if !checkedLines {
		t.Errorf("file window did not show >= 2 lines after font reload")
	}
	u.x11 = true
	if got := u.wheelLines(20, false); got != 7 {
		t.Errorf("wheelLines(20, false) on X11 = %d, want 7", got)
	}
	if u.o.DoubleClick != 1000 {
		t.Errorf("DoubleClick = %d, want 1000", u.o.DoubleClick)
	}
	if !u.o.FocusFollowsMouse {
		t.Errorf("FocusFollowsMouse = false, want true")
	}
	if !u.term.Key(f8) {
		t.Errorf("F8 not bound after reload")
	}
	settle()
	if !strings.Contains(cmdText(), "tab=8 ") {
		t.Errorf("F8 -> o did not print options in command window: %q", cmdText())
	}

	// An error on reload reports ?error and leaves display state untouched.
	mu.Lock()
	nextDisp = DisplayConfig{FontFamily: "Go Mono", FontSize: 10, WheelLines: 1}
	nextErr = errors.New("config.toml: bad syntax")
	mu.Unlock()

	prevHeight := u.font.LineHeight()
	u.term.Command("C")
	settle()

	if !strings.Contains(cmdText(), "?config.toml: bad syntax") {
		t.Errorf("command window missing reload error: %q", cmdText())
	}
	if u.paint.Theme.Text != fg || u.font.LineHeight() != prevHeight || u.o.WheelLines != 7 || u.o.DoubleClick != 1000 || !u.o.FocusFollowsMouse {
		t.Errorf("failed reload modified display state: theme=%v height=%d wheel=%d dclick=%d focus=%v",
			u.paint.Theme.Text, u.font.LineHeight(), u.o.WheelLines, u.o.DoubleClick, u.o.FocusFollowsMouse)
	}

	// Reloading a missing font warns in the command window and falls back
	// to monospaced Go Mono; nil Theme and Keys reset to defaults.
	mu.Lock()
	nextHost = core.HostConfig{}
	nextDisp = DisplayConfig{FontFamily: "NoSuchFontXYZ"}
	nextErr = nil
	mu.Unlock()

	u.term.Command("C")
	settle()

	if !strings.Contains(cmdText(), `?warning: font "NoSuchFontXYZ" is not installed; using Go Mono`) {
		t.Errorf("command window missing font warning: %q", cmdText())
	}
	if advI, advW := u.font.Advance([]rune{'i'}), u.font.Advance([]rune{'W'}); advI != advW {
		t.Errorf("fallback font not monospaced: i=%d W=%d", advI, advW)
	}
	if u.font.LineHeight() != baseHeight {
		t.Errorf("reset font LineHeight = %d, want %d", u.font.LineHeight(), baseHeight)
	}
	if u.paint.Theme.Text != DefaultTheme().Text || u.paint.Theme.CmdText != DefaultTheme().CmdText ||
		u.paint.Theme.CmdBack != DefaultTheme().CmdBack || u.paint.Theme.MenuBack != DefaultTheme().MenuBack {
		t.Errorf("theme did not reset to DefaultTheme: %+v", u.paint.Theme)
	}
	if u.term.Key(f8) {
		t.Errorf("F8 remained bound after resetting to default keys")
	}
	if got := u.wheelLines(20, false); got != defaultWheelLines {
		t.Errorf("wheelLines(20, false) after reset = %d, want %d", got, defaultWheelLines)
	}
	if u.o.DoubleClick != 0 {
		t.Errorf("DoubleClick after reset = %d, want 0", u.o.DoubleClick)
	}
}
