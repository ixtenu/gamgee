package term_test

import (
	"fmt"
	"image"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/term"
)

// TestClickAfterWheel checks that pressing button 1, 2, or 3 immediately after
// using the scroll wheel—without moving the pointer in between—registers on the
// first click, for both scrolling and modifier-qualified wheel chords, as well
// as custom chords ending with all buttons released.
func TestClickAfterWheel(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	var content strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&content, "line %02d text\n", i)
	}
	if err := os.WriteFile("f.txt", []byte(content.String()), 0o666); err != nil {
		t.Fatal(err)
	}

	var zooms []int
	s := &session{
		t:      t,
		size:   image.Pt(40, 15),
		msec:   1000,
		future: time.Now(),
		onZoom: func(d int) { zooms = append(zooms, d) },
	}
	s.start([]string{"f.txt"})
	defer s.stop()
	// Move focus to ~~sam~~ so f.txt starts unfocused for the first wheel test.
	ck, _ := keys.ParseKey("C-k")
	s.term.Key(ck)
	s.settle()

	fileWin := func() term.Window {
		t.Helper()
		for _, w := range s.term.Scene().Windows {
			if !w.Command {
				return w
			}
		}
		t.Fatal("no file window")
		return term.Window{}
	}
	wheel := func(pt image.Point, b int, mods keys.Mod, n int) {
		for range n {
			s.mouseMod(pt, b, mods)
			s.mouseMod(pt, 0, mods)
		}
	}

	w := fileWin()
	pt := w.Text.Min.Add(image.Pt(5, 2))

	// Scroll down over unfocused f.txt, then press button 1 at the exact
	// same point without moving: the first click must focus f.txt.
	wheel(pt, keys.B5, 0, 3)
	if w := fileWin(); w.Current {
		t.Fatal("wheel scroll focused f.txt unexpectedly")
	}
	if got := string(fileWin().Lines[0].Runes); got != "line 04 text\n" {
		t.Fatalf("after wheel down: first line = %q, want %q", got, "line 04 text\n")
	}
	s.mouse(pt, keys.B1)
	s.mouse(pt, 0)
	if !fileWin().Current {
		t.Fatal("first button-1 click after wheel down did not focus f.txt")
	}

	// Scroll down again while f.txt is current, then click button 1 without
	// moving: the first click must move the cursor to pt.
	wheel(pt, keys.B5, 0, 2)
	s.mouse(pt, keys.B1)
	s.mouse(pt, 0)
	if w := fileWin(); !w.Tick || w.TickAt != pt {
		t.Fatalf("after wheel down + B1: tick=%v at %v, want true at %v", w.Tick, w.TickAt, pt)
	}

	// Scroll up, then click button 1 at a different line by first moving,
	// scrolling, and clicking without moving after the scroll.
	pt2 := w.Text.Min.Add(image.Pt(3, 4))
	s.mouse(pt2, 0)
	wheel(pt2, keys.B4, 0, 2)
	s.mouse(pt2, keys.B1)
	s.mouse(pt2, 0)
	if w := fileWin(); !w.Tick || w.TickAt != pt2 {
		t.Fatalf("after wheel up + B1: tick=%v at %v, want true at %v", w.Tick, w.TickAt, pt2)
	}

	// Wheel down then button 2 at the same point opens the button-2 menu on
	// the first press.
	wheel(pt2, keys.B5, 0, 1)
	s.mouse(pt2, keys.B2)
	if m := s.term.Scene().Menu; m == nil || len(m.Items) == 0 || m.Items[0].Text != "cut" {
		t.Fatalf("first button-2 press after wheel down did not open menu 2: %+v", m)
	}
	s.mouse(pt2.Add(image.Pt(20, 0)), keys.B2) // move off menu, then release to cancel
	s.mouse(pt2.Add(image.Pt(20, 0)), 0)

	// Wheel up then button 3 at the same point opens the button-3 menu on
	// the first press.
	s.mouse(pt, 0)
	wheel(pt, keys.B4, 0, 1)
	s.mouse(pt, keys.B3)
	if m := s.term.Scene().Menu; m == nil || len(m.Items) == 0 || m.Items[0].Text != "new" {
		t.Fatalf("first button-3 press after wheel up did not open menu 3: %+v", m)
	}
	s.mouse(pt.Add(image.Pt(20, 0)), keys.B3) // move off menu, then release to cancel
	s.mouse(pt.Add(image.Pt(20, 0)), 0)

	// Ctrl+wheel (ZoomIn) then button 1 at the same point registers.
	s.mouse(pt, 0)
	wheel(pt, keys.B4, keys.Ctrl, 1)
	if len(zooms) != 1 || zooms[0] != 1 {
		t.Fatalf("Ctrl+wheel up zooms = %v, want [1]", zooms)
	}
	s.mouse(pt, keys.B1)
	s.mouse(pt, 0)
	if w := fileWin(); !w.Tick || w.TickAt != pt {
		t.Fatalf("after Ctrl+wheel + B1: tick=%v at %v, want true at %v", w.Tick, w.TickAt, pt)
	}

	// A custom chord ending with all buttons up (B3 -> 0) also leaves the
	// next stationary click working.
	tab := keys.Default()
	tab.BindChord(keys.Chord{
		From:   keys.B3,
		To:     0,
		Action: keys.Action{Command: keys.ZoomOut},
	})
	s.term.SetKeys(tab)
	zooms = nil
	outside := pt2.Add(image.Pt(20, 0))
	s.mouse(pt2, 0)
	s.mouse(pt2, keys.B3)
	s.mouse(outside, keys.B3) // move off menu 3 so releasing B3 cancels it
	s.mouse(outside, 0)
	if len(zooms) != 1 || zooms[0] != -1 {
		t.Fatalf("custom B3->0 chord zooms = %v, want [-1]", zooms)
	}
	s.mouse(outside, keys.B1)
	s.mouse(outside, 0)
	wantTick := image.Pt(w.Text.Min.X+len("line 04 text"), outside.Y)
	if w := fileWin(); !w.Tick || w.TickAt != wantTick {
		t.Fatalf("after custom release chord + B1: tick=%v at %v, want true at %v", w.Tick, w.TickAt, wantTick)
	}

	// Multi-button chords (1-2 cut) still ignore remaining held buttons
	// until every button is released.
	s.term.SetKeys(nil)
	s.msec += 1000
	a := w.Text.Min
	b := a.Add(image.Pt(4, 0))
	c := a.Add(image.Pt(8, 0))
	s.mouse(a, 0)
	s.mouse(a, keys.B1)
	s.mouse(b, keys.B1)
	s.mouse(b, keys.B1|keys.B2)
	s.mouse(b, keys.B1) // B1 still held: must not start a new selection
	s.mouse(c, keys.B1)
	if w := fileWin(); len(w.Selection) != 0 || !w.Tick || w.TickAt != a {
		t.Fatalf("while B1 held after 1-2 chord: sel=%v tick=%v at %v, want tick at %v", w.Selection, w.Tick, w.TickAt, a)
	}
	s.mouse(c, 0) // all buttons up: next click works immediately
	s.mouse(c, keys.B1)
	s.mouse(c, 0)
	if w := fileWin(); !w.Tick || w.TickAt != c {
		t.Fatalf("after releasing 1-2 chord + B1: tick=%v at %v, want true at %v", w.Tick, w.TickAt, c)
	}
}

// TestWheelFocusFollowsMouse checks that with focus-follows-mouse enabled, a
// wheel-release chord arriving with a changed pointer position does not steal
// focus on the chord event itself, while an immediate stationary button-1 click
// afterward does focus the window.
func TestWheelFocusFollowsMouse(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("one\ntwo\nthree\nfour\nfive\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	s := &session{
		t:                 t,
		size:              image.Pt(40, 15),
		msec:              1000,
		future:            time.Now(),
		focusFollowsMouse: true,
	}
	s.start([]string{"f.txt"})
	defer s.stop()

	var cmdPt, filePt image.Point
	for _, w := range s.term.Scene().Windows {
		if w.Command {
			cmdPt = w.Text.Min
		} else {
			filePt = w.Text.Min.Add(image.Pt(2, 1))
		}
	}
	cmdCurrent := func() bool {
		for _, w := range s.term.Scene().Windows {
			if w.Command {
				return w.Current
			}
		}
		return false
	}

	// Focus the command window, then deliver a wheel-down press and a
	// wheel-down release at a different point inside f.txt: neither event
	// may steal focus from the command window.
	s.mouse(cmdPt, 0)
	if !cmdCurrent() {
		t.Fatal("hovering command window did not make it current")
	}
	s.mouse(filePt, keys.B5)
	s.mouse(filePt.Add(image.Pt(1, 0)), 0)
	if !cmdCurrent() {
		t.Fatal("wheel release chord stole focus under focus-follows-mouse")
	}

	// Clicking button 1 at that same point without moving focuses f.txt.
	p := filePt.Add(image.Pt(1, 0))
	s.mouse(p, keys.B1)
	s.mouse(p, 0)
	if cmdCurrent() {
		t.Fatal("stationary button-1 click after wheel did not focus f.txt")
	}
}

// TestScrollbarShortWindow checks that middle-clicking the scrollbar of a
// window shorter than Metrics.MinThumb clamps to the top of the file instead
// of computing a negative offset that wraps uint32 to EOF.
func TestScrollbarShortWindow(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	var content strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&content, "line %02d text\n", i)
	}
	if err := os.WriteFile("f.txt", []byte(content.String()), 0o666); err != nil {
		t.Fatal(err)
	}

	s := &session{
		t:      t,
		size:   image.Pt(40, 8),
		msec:   1000,
		future: time.Now(),
	}
	s.start([]string{"f.txt"})
	defer s.stop()
	// Set MinThumb larger than the file window's scrollbar height.
	met := term.CellMetrics
	met.MinThumb = 10
	s.term.SetMetrics(met)
	s.term.Command("B f.txt")
	s.settle()

	fileWin := func() term.Window {
		t.Helper()
		for _, w := range s.term.Scene().Windows {
			if !w.Command {
				return w
			}
		}
		t.Fatal("no file window")
		return term.Window{}
	}
	w := fileWin()
	if w.Scroll.Dy() >= met.MinThumb {
		t.Fatalf("scrollbar height = %d, want < MinThumb (%d)", w.Scroll.Dy(), met.MinThumb)
	}
	// Focus f.txt first so button 2 in the scrollbar scrolls it.
	s.mouse(w.Text.Min, keys.B1)
	s.mouse(w.Text.Min, 0)
	top := w.Scroll.Min
	s.mouse(top, keys.B2)
	s.mouse(top, 0)
	s.settle()
	lines := fileWin().Lines
	if len(lines) == 0 || string(lines[0].Runes) != "line 01 text\n" {
		t.Errorf("after button-2 scroll at top of short bar: lines = %+v, want first line %q", lines, "line 01 text\n")
	}
}
