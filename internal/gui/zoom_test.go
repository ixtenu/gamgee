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

	"gioui.org/f32"
	"gioui.org/font/gofont"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/unit"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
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

func TestPointerModifierChords(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	var content strings.Builder
	for i := 1; i <= 80; i++ {
		fmt.Fprintf(&content, "line %02d text\n", i)
	}
	if err := os.WriteFile("f.txt", []byte(content.String()), 0o666); err != nil {
		t.Fatal(err)
	}

	u := &ui{
		o: Options{
			Core:       core.Config{Files: []string{"f.txt"}},
			WheelLines: 5,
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
	fileFirstLine := func() string {
		for _, w := range u.term.Scene().Windows {
			if !w.Command && len(w.Lines) > 0 {
				return string(w.Lines[0].Runes)
			}
		}
		return ""
	}
	filePt := func() f32.Point {
		for _, w := range u.term.Scene().Windows {
			if !w.Command {
				return f32.Pt(float32(w.Text.Min.X+10), float32(w.Text.Min.Y+10))
			}
		}
		t.Fatal("no file window")
		return f32.Point{}
	}

	settle()
	u.term.Command("B f.txt")
	settle()

	pt := filePt()
	now := time.Second
	scroll := func(sx, sy float32, mods key.Modifiers) {
		now += 10 * time.Millisecond
		u.pointer(pointer.Event{
			Kind:      pointer.Scroll,
			Position:  pt,
			Scroll:    f32.Pt(sx, sy),
			Modifiers: mods,
			Time:      now,
		})
	}

	// Wayland: one C-scrollwheel notch up zooms by exactly 1 step even
	// though WheelLines is 5, without scrolling the file.
	scroll(0, -100, key.ModCtrl)
	settle()
	if u.fontStep != 1 {
		t.Fatalf("after Wayland C-wheel up: fontStep = %d, want 1", u.fontStep)
	}
	if got := fileFirstLine(); got != "line 01 text\n" {
		t.Errorf("C-wheel up scrolled file to %q", got)
	}

	// One C-scrollwheel notch down returns to step 0.
	scroll(0, 100, key.ModCtrl)
	settle()
	if u.fontStep != 0 {
		t.Fatalf("after Wayland C-wheel down: fontStep = %d, want 0", u.fontStep)
	}

	// Plain scrollwheel down scrolls by WheelLines (5 lines) and does not
	// change fontStep.
	scroll(0, 100, 0)
	settle()
	if u.fontStep != 0 {
		t.Fatalf("plain scroll changed fontStep to %d", u.fontStep)
	}
	if got := fileFirstLine(); got != "line 06 text\n" {
		t.Errorf("plain wheel down showed %q, want %q", got, "line 06 text\n")
	}

	// Unmodified horizontal scroll is ignored.
	scroll(100, 0, 0)
	settle()
	if got := fileFirstLine(); got != "line 06 text\n" {
		t.Errorf("horizontal scroll moved file to %q", got)
	}

	// X11: one notch arrives as two 10-unit events (press + release);
	// C-scrollwheel up must zoom by exactly 1 step.
	u.x11 = true
	scroll(0, -10, key.ModCtrl)
	scroll(0, -10, key.ModCtrl)
	settle()
	if u.fontStep != 1 {
		t.Fatalf("after X11 C-wheel up: fontStep = %d, want 1", u.fontStep)
	}
	scroll(0, 10, key.ModCtrl)
	scroll(0, 10, key.ModCtrl)
	settle()
	if u.fontStep != 0 {
		t.Fatalf("after X11 C-wheel down: fontStep = %d, want 0", u.fontStep)
	}
	u.x11 = false

	// Shift + right-click while holding button 1 must still trigger the
	// 1-2 cut chord (Shift is consumed for button-2 emulation).  First
	// click to focus the file window (at the exact same position as the
	// preceding C-wheel, with no pointer motion), then drag-select and
	// chord.
	u.term.Command("6")
	settle()
	now += 10 * time.Millisecond
	u.pointer(pointer.Event{Kind: pointer.Press, Position: pt, Buttons: pointer.ButtonPrimary, Time: now})
	now += 10 * time.Millisecond
	u.pointer(pointer.Event{Kind: pointer.Release, Position: pt, Time: now})
	settle()
	fileCurrent := false
	for _, w := range u.term.Scene().Windows {
		if !w.Command {
			fileCurrent = w.Current
		}
	}
	if !fileCurrent {
		t.Fatal("first click after C-wheel without moving pointer did not focus file window")
	}
	now += 600 * time.Millisecond // past double-click interval
	u.pointer(pointer.Event{
		Kind:     pointer.Press,
		Position: pt,
		Buttons:  pointer.ButtonPrimary,
		Time:     now,
	})
	// Drag to select 4 characters on the first visible line, then
	// Shift+Right-click.
	dragTo := f32.Pt(pt.X+float32(u.font.Advance([]rune{'M'})*4), pt.Y)
	now += 10 * time.Millisecond
	u.pointer(pointer.Event{
		Kind:     pointer.Drag,
		Position: dragTo,
		Buttons:  pointer.ButtonPrimary,
		Time:     now,
	})
	now += 10 * time.Millisecond
	u.pointer(pointer.Event{
		Kind:      pointer.Press,
		Position:  dragTo,
		Buttons:   pointer.ButtonPrimary | pointer.ButtonSecondary,
		Modifiers: key.ModShift,
		Time:      now,
	})
	now += 10 * time.Millisecond
	u.pointer(pointer.Event{
		Kind:     pointer.Release,
		Position: dragTo,
		Time:     now,
	})
	settle()
	if got := fileFirstLine(); got == "line 01 text\n" || !strings.Contains(got, "01 text\n") {
		t.Errorf("Shift+Right-click 1-2 chord cut unexpected text; first line = %q", got)
	}

	// Plain wheel scroll followed immediately by button 2 or 3 at the same
	// position (no pointer.Move) must register on the first press.
	scroll(0, 100, 0)
	settle()
	now += 10 * time.Millisecond
	u.pointer(pointer.Event{Kind: pointer.Press, Position: pt, Buttons: pointer.ButtonTertiary, Time: now})
	if m := u.term.Scene().Menu; m == nil || len(m.Items) == 0 || m.Items[0].Text != "cut" {
		t.Fatalf("first button-2 press after wheel scroll did not open menu 2: %+v", m)
	}
	off := f32.Pt(pt.X+300, pt.Y)
	now += 10 * time.Millisecond
	u.pointer(pointer.Event{Kind: pointer.Drag, Position: off, Buttons: pointer.ButtonTertiary, Time: now})
	now += 10 * time.Millisecond
	u.pointer(pointer.Event{Kind: pointer.Release, Position: off, Time: now})
	settle()

	scroll(0, -100, 0)
	settle()
	now += 10 * time.Millisecond
	u.pointer(pointer.Event{Kind: pointer.Press, Position: pt, Buttons: pointer.ButtonSecondary, Time: now})
	if m := u.term.Scene().Menu; m == nil || len(m.Items) == 0 || m.Items[0].Text != "new" {
		t.Fatalf("first button-3 press after wheel scroll did not open menu 3: %+v", m)
	}
	now += 10 * time.Millisecond
	u.pointer(pointer.Event{Kind: pointer.Drag, Position: off, Buttons: pointer.ButtonSecondary, Time: now})
	now += 10 * time.Millisecond
	u.pointer(pointer.Event{Kind: pointer.Release, Position: off, Time: now})
	settle()

	// Custom Shift-wheel chord receives Gio's Scroll.X when Shift is held
	// alone, and binding C-wheel up to none suppresses both zoom and scroll.
	tab := keys.Default()
	tab.BindChord(keys.Chord{Mods: keys.Shift, From: keys.B4, To: 0, Action: keys.Action{Command: keys.ZoomIn}})
	tab.BindChord(keys.Chord{Mods: keys.Ctrl, From: keys.B4, To: 0, Action: keys.Action{Command: keys.None}})
	u.term.SetKeys(tab)

	scroll(-100, 0, key.ModShift)
	settle()
	if u.fontStep != 1 {
		t.Fatalf("Shift-wheel via Scroll.X: fontStep = %d, want 1", u.fontStep)
	}

	beforeLine := fileFirstLine()
	scroll(0, -100, key.ModCtrl)
	settle()
	if u.fontStep != 1 || fileFirstLine() != beforeLine {
		t.Errorf("suppressed C-wheel up changed state: step=%d line=%q (want step=1 line=%q)",
			u.fontStep, fileFirstLine(), beforeLine)
	}
}
