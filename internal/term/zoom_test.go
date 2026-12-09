package term_test

import (
	"fmt"
	"image"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/term"
)

type scalableMeasurer struct {
	w, h int
}

func (m *scalableMeasurer) Advance([]rune) int { return m.w }
func (m *scalableMeasurer) LineHeight() int    { return m.h }

func TestZoomCommands(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("hello world\nsecond line\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	var got []int
	tab := keys.Default()
	tab.BindChord(keys.Chord{
		From:   keys.B2,
		To:     keys.B2 | keys.B1,
		Action: keys.Action{Command: keys.ZoomIn},
	})
	s := &session{
		t:      t,
		size:   image.Pt(40, 12),
		msec:   1000,
		future: time.Now(),
		keys:   tab,
		onZoom: func(delta int) {
			got = append(got, delta)
		},
	}
	s.start([]string{"f.txt"})
	defer s.stop()
	s.term.Command("b f.txt")
	s.settle()

	for _, w := range s.term.Scene().Windows {
		if !w.Command {
			s.mouse(w.Text.Min, keys.B1)
			s.mouse(w.Text.Min, 0)
			break
		}
	}

	// Default key bindings call Config.Zoom with +1, +1, -1, and 0.
	for _, name := range []string{"C-+", "C-=", "C--", "C-0"} {
		k, err := keys.ParseKey(name)
		if err != nil {
			t.Fatal(err)
		}
		if !s.term.Key(k) {
			t.Fatalf("default key %s was not bound", name)
		}
	}
	s.settle()
	if want := []int{1, 1, -1, 0}; !slices.Equal(got, want) {
		t.Errorf("zoom deltas = %v, want %v", got, want)
	}

	// Zooming while typing preserves the unflushed typing run and selection
	// so Escape selects everything typed before and after zooming.
	got = nil
	s.term.Type("ab")
	s.term.Key(keys.Key{Mods: keys.Ctrl, Name: "+"})
	s.term.Type("cd")
	s.term.Key(keys.Key{Name: "Escape"})
	s.settle()
	if want := []int{1}; !slices.Equal(got, want) {
		t.Errorf("mid-typing zoom deltas = %v, want %v", got, want)
	}
	if first := fileFirstLine(t, s.term.Scene()); first != "abcdhello world\n" {
		t.Errorf("first line = %q, want %q", first, "abcdhello world\n")
	}
	// Cutting the Escape selection should remove "abcd", leaving
	// "hello world\n".
	s.term.Key(keys.Key{Mods: keys.Ctrl, Name: "X"})
	s.settle()
	if first := fileFirstLine(t, s.term.Scene()); first != "hello world\n" {
		t.Errorf("after cutting Escape selection, first line = %q, want %q", first, "hello world\n")
	}

	// A chord bound to a zoom command also invokes Config.Zoom.
	got = nil
	pt := s.term.Scene().Windows[0].Text.Min
	s.mouse(pt, keys.B2)
	s.mouse(pt, keys.B2|keys.B1)
	s.mouse(pt, 0)
	if want := []int{1}; !slices.Equal(got, want) {
		t.Errorf("chord zoom deltas = %v, want %v", got, want)
	}

	// Default C-scrollwheel chords invoke Config.Zoom with +1 and -1, even
	// when the pointer is outside any window, and WheelScrolls reports
	// false for them while reporting true for unmodified wheel events.
	if !s.term.WheelScrolls(0, 0, keys.B4) || !s.term.WheelScrolls(0, 0, keys.B5) {
		t.Errorf("WheelScrolls(0, 0, B4/B5) = false, want true")
	}
	if s.term.WheelScrolls(keys.Ctrl, 0, keys.B4) || s.term.WheelScrolls(keys.Ctrl, 0, keys.B5) {
		t.Errorf("WheelScrolls(Ctrl, 0, B4/B5) = true, want false")
	}
	if !s.term.WheelScrolls(keys.Alt, 0, keys.B4) {
		t.Errorf("WheelScrolls(Alt, 0, B4) = false, want fallback true")
	}
	got = nil
	outside := image.Pt(-1, -1)
	s.mouseMod(outside, keys.B4, keys.Ctrl)
	s.mouseMod(outside, 0, keys.Ctrl)
	s.mouseMod(outside, keys.B5, keys.Ctrl)
	s.mouseMod(outside, 0, keys.Ctrl)
	if want := []int{1, -1}; !slices.Equal(got, want) {
		t.Errorf("C-scrollwheel zoom deltas = %v, want %v", got, want)
	}
}

func TestZoomNilCallback(t *testing.T) {
	s := newTypingSession(t, image.Pt(40, 12), "hello\n")
	for _, name := range []string{"C-+", "C--", "C-0"} {
		k, _ := keys.ParseKey(name)
		if !s.term.Key(k) {
			t.Fatalf("key %s not bound", name)
		}
	}
	s.settle()
	if msg := s.term.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}
}

// TestFontChangePreservesLayout checks that changing the Measurer's font size
// via SetMetrics keeps every window's rectangle unchanged even when the font
// becomes taller than a window, and fetches newly exposed lines when the font
// shrinks.
func TestFontChangePreservesLayout(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	var b strings.Builder
	for i := 1; i <= 80; i++ {
		fmt.Fprintf(&b, "line %02d with some text to exceed one block\n", i)
	}
	if err := os.WriteFile("long.txt", []byte(b.String()), 0o666); err != nil {
		t.Fatal(err)
	}

	meas := &scalableMeasurer{w: 1, h: 2}
	s := &session{
		t:        t,
		size:     image.Pt(60, 30),
		msec:     1000,
		future:   time.Now(),
		measurer: meas,
	}
	s.start([]string{"long.txt"})
	defer s.stop()
	s.term.Command("b long.txt")
	s.settle()

	windowRects := func() (cmdR, fileR image.Rectangle, fileLines int) {
		for _, w := range s.term.Scene().Windows {
			if w.Command {
				cmdR = w.R
			} else {
				fileR = w.R
				fileLines = len(w.Lines)
			}
		}
		return cmdR, fileR, fileLines
	}

	cmdBefore, fileBefore, linesBefore := windowRects()
	if cmdBefore.Empty() || fileBefore.Empty() {
		t.Fatalf("missing initial windows: cmd=%v file=%v", cmdBefore, fileBefore)
	}

	// Make the font taller than the command window.  Window rectangles must
	// not be blown up to cover the whole screen.
	meas.w, meas.h = 4, cmdBefore.Dy()+10
	s.term.SetMetrics(term.CellMetrics)
	s.settle()
	if msg := s.term.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}
	cmdBig, fileBig, _ := windowRects()
	if cmdBig != cmdBefore || fileBig != fileBefore {
		t.Fatalf("huge font changed window rectangles: cmd %v->%v, file %v->%v",
			cmdBefore, cmdBig, fileBefore, fileBig)
	}

	// Shrink the font to half its starting height so more lines fit; the
	// terminal must fetch the newly exposed text from the host and keep the
	// original rectangles.
	meas.w, meas.h = 1, 1
	s.term.SetMetrics(term.CellMetrics)
	s.settle()
	if msg := s.term.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}
	cmdSmall, fileSmall, linesSmall := windowRects()
	if cmdSmall != cmdBefore || fileSmall != fileBefore {
		t.Fatalf("small font changed window rectangles: cmd %v->%v, file %v->%v",
			cmdBefore, cmdSmall, fileBefore, fileSmall)
	}
	if linesSmall <= linesBefore {
		t.Errorf("smaller font showed %d lines, want > %d", linesSmall, linesBefore)
	}
}
