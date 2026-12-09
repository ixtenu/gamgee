//go:build !nogui

package gui

import (
	"errors"
	"fmt"
	"image"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/font/gofont"
	"gioui.org/io/key"
	"gioui.org/unit"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/link"
)

func TestFontZoom(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	var content strings.Builder
	for i := 1; i <= 120; i++ {
		fmt.Fprintf(&content, "line %03d of the zoomed file with enough characters\n", i)
	}
	if err := os.WriteFile("f.txt", []byte(content.String()), 0o666); err != nil {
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
		size:        image.Pt(900, 700),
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
	press := func(name key.Name, mods key.Modifiers) {
		u.key(key.Event{Name: name, Modifiers: mods, State: key.Press})
	}
	fileWindow := func() (r image.Rectangle, lines int, spacing int) {
		for _, w := range u.term.Scene().Windows {
			if !w.Command {
				sp := 0
				if len(w.Lines) >= 2 {
					sp = w.Lines[1].Y - w.Lines[0].Y
				}
				return w.R, len(w.Lines), sp
			}
		}
		return image.Rectangle{}, 0, 0
	}
	cmdRect := func() image.Rectangle {
		for _, w := range u.term.Scene().Windows {
			if w.Command {
				return w.R
			}
		}
		return image.Rectangle{}
	}

	settle()
	u.term.Command("B f.txt")
	settle()

	baseSize := u.fontSize()
	baseHeight := u.font.LineHeight()
	baseCmdR := cmdRect()
	baseFileR, baseLines, baseSpacing := fileWindow()
	if baseSpacing != baseHeight {
		t.Fatalf("initial file line spacing = %d, want %d", baseSpacing, baseHeight)
	}

	// Ctrl+Shift+= arrives from Gio as "+" with ModCtrl|ModShift on US
	// keyboards; it must match the default C-+ binding.
	press("+", key.ModCtrl|key.ModShift)
	settle()
	h1 := u.font.LineHeight()
	if h1 <= baseHeight {
		t.Fatalf("after C-S-+: LineHeight = %d, want > %d", h1, baseHeight)
	}
	if _, _, sp := fileWindow(); sp != h1 {
		t.Errorf("after C-S-+: file line spacing = %d, want %d", sp, h1)
	}

	// C-= (without Shift) also zooms in.
	press("=", key.ModCtrl)
	settle()
	h2 := u.font.LineHeight()
	if h2 <= h1 {
		t.Fatalf("after C-=: LineHeight = %d, want > %d", h2, h1)
	}

	// Unshifted C-+ (such as numpad + or non-US layouts) also zooms in.
	press("+", key.ModCtrl)
	settle()
	h3 := u.font.LineHeight()
	if h3 <= h2 {
		t.Fatalf("after C-+: LineHeight = %d, want > %d", h3, h2)
	}

	// Three C-- presses return to the exact starting size and line height.
	for range 3 {
		press("-", key.ModCtrl)
	}
	settle()
	if u.fontSize() != baseSize || u.font.LineHeight() != baseHeight {
		t.Fatalf("after 3x C--: size=%v height=%d, want size=%v height=%d",
			u.fontSize(), u.font.LineHeight(), baseSize, baseHeight)
	}

	// Zooming out exposes more lines of the file, fetching unloaded text
	// from the host as needed.
	press("-", key.ModCtrl)
	press("-", key.ModCtrl)
	settle()
	if u.font.LineHeight() >= baseHeight {
		t.Fatalf("after 2x C--: LineHeight = %d, want < %d", u.font.LineHeight(), baseHeight)
	}
	if _, smallLines, sp := fileWindow(); smallLines <= baseLines || sp != u.font.LineHeight() {
		t.Errorf("after 2x C--: lines=%d (want > %d), spacing=%d (want %d)",
			smallLines, baseLines, sp, u.font.LineHeight())
	}

	// C-0 (including shifted C-S-0 on AZERTY-like layouts) resets to the
	// configured size.
	press("0", key.ModCtrl|key.ModShift)
	settle()
	if u.fontSize() != baseSize || u.font.LineHeight() != baseHeight {
		t.Fatalf("after C-S-0: size=%v height=%d, want size=%v height=%d",
			u.fontSize(), u.font.LineHeight(), baseSize, baseHeight)
	}

	// Queued zoom actions execute in order within a single batch:
	// +1, +1, reset, +1 leaves the font at step +1.
	press("+", key.ModCtrl)
	press("+", key.ModCtrl)
	press("0", key.ModCtrl)
	press("+", key.ModCtrl)
	settle()
	if u.fontStep != 1 || u.font.LineHeight() != h1 {
		t.Fatalf("after batch (+,+,0,+): step=%d height=%d, want step=1 height=%d",
			u.fontStep, u.font.LineHeight(), h1)
	}

	// Clamping at maxFontSize does not accumulate extra steps, and
	// preserves window rectangles when resetting back down.
	for range 50 {
		press("+", key.ModCtrl)
	}
	settle()
	if u.fontSize() != maxFontSize {
		t.Fatalf("max clamped fontSize = %v, want %v", u.fontSize(), float32(maxFontSize))
	}
	press("-", key.ModCtrl)
	settle()
	if u.fontSize() >= maxFontSize {
		t.Fatalf("single C-- after max clamp left fontSize = %v, want < %v", u.fontSize(), float32(maxFontSize))
	}
	press("0", key.ModCtrl)
	settle()
	if gotCmd := cmdRect(); gotCmd != baseCmdR {
		t.Errorf("command window rect changed after max zoom and reset: %v, want %v", gotCmd, baseCmdR)
	}
	if gotFile, _, _ := fileWindow(); gotFile != baseFileR {
		t.Errorf("file window rect changed after max zoom and reset: %v, want %v", gotFile, baseFileR)
	}

	// Clamping at minFontSize does not accumulate extra steps either.
	for range 50 {
		press("-", key.ModCtrl)
	}
	settle()
	if u.fontSize() != minFontSize {
		t.Fatalf("min clamped fontSize = %v, want %v", u.fontSize(), float32(minFontSize))
	}
	press("+", key.ModCtrl)
	settle()
	if u.fontSize() <= minFontSize {
		t.Fatalf("single C-+ after min clamp left fontSize = %v, want > %v", u.fontSize(), float32(minFontSize))
	}

	// Running C with the same configured size (default 12pt) resets the
	// runtime zoom back to the configured size.
	press("0", key.ModCtrl)
	press("+", key.ModCtrl)
	press("+", key.ModCtrl)
	settle()
	if u.font.LineHeight() == baseHeight {
		t.Fatal("expected zoomed font before C")
	}
	mu.Lock()
	nextHost = core.HostConfig{}
	nextDisp = DisplayConfig{}
	nextErr = nil
	mu.Unlock()
	u.term.Command("C")
	settle()
	if u.fontStep != 0 || u.font.LineHeight() != baseHeight {
		t.Fatalf("C with unchanged config left step=%d height=%d, want step=0 height=%d",
			u.fontStep, u.font.LineHeight(), baseHeight)
	}

	// Running C with a new configured size (18pt) applies it and makes it
	// the new target for C-0.
	mu.Lock()
	nextHost = core.HostConfig{}
	nextDisp = DisplayConfig{FontSize: 18}
	nextErr = nil
	mu.Unlock()
	u.term.Command("C")
	settle()
	h18 := u.font.LineHeight()
	if h18 <= baseHeight {
		t.Fatalf("after C to 18pt: LineHeight = %d, want > %d", h18, baseHeight)
	}
	press("+", key.ModCtrl)
	settle()
	h18Zoom := u.font.LineHeight()
	if h18Zoom <= h18 {
		t.Fatalf("after C-+ from 18pt: LineHeight = %d, want > %d", h18Zoom, h18)
	}

	// A failed C leaves the zoomed font intact.
	mu.Lock()
	nextDisp = DisplayConfig{FontSize: 10}
	nextErr = errors.New("config.toml: bad syntax")
	mu.Unlock()
	u.term.Command("C")
	settle()
	if u.font.LineHeight() != h18Zoom || u.fontStep != 1 {
		t.Fatalf("failed C changed zoom: step=%d height=%d, want step=1 height=%d",
			u.fontStep, u.font.LineHeight(), h18Zoom)
	}

	// C-0 resets to the reloaded 18pt size, not the original 12pt default.
	press("0", key.ModCtrl)
	settle()
	if u.fontSize() != 18 || u.font.LineHeight() != h18 {
		t.Fatalf("C-0 after reload to 18pt: size=%v height=%d, want size=18 height=%d",
			u.fontSize(), u.font.LineHeight(), h18)
	}
}
