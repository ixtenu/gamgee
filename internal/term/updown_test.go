package term_test

import (
	"image"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/frame"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/term"
)

// tableMeasurer reports per-rune advances from a map, falling back to def,
// multiplied by scale.  It lets tests exercise wide characters, proportional
// fonts, and scale changes without a graphics stack.
type tableMeasurer struct {
	widths map[rune]int
	def    int
	height int
	scale  int
}

func (m *tableMeasurer) Advance(r rune) int {
	s := max(m.scale, 1)
	if w, ok := m.widths[r]; ok {
		return w * s
	}
	return m.def * s
}

func (m *tableMeasurer) LineHeight() int {
	return m.height * max(m.scale, 1)
}

// updownSession is a terminal and host joined by a link with a custom Measurer,
// with one file open and current.
type updownSession struct {
	t    *testing.T
	link *link.Link
	term *term.Term
	done chan string
}

func newUpdownSession(t *testing.T, m frame.Measurer, content string, opts ...string) *updownSession {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
	s := &updownSession{
		t:    t,
		link: link.New(nil),
		done: make(chan string, 1),
	}
	s.term = term.New(term.Config{
		Measurer: m,
		Metrics:  term.PixelMetrics(1),
		Screen:   image.Rectangle{Max: image.Pt(800, 400)},
		Send:     s.link.Send,
	})
	go func() {
		status := core.Run(core.Config{Files: []string{"f.txt"}}, s.link.Host(), s.link.Host(), os.Stderr)
		s.link.Done()
		s.done <- status
	}()
	t.Cleanup(func() {
		s.link.Close()
		select {
		case <-s.done:
		case <-time.After(10 * time.Second):
			t.Error("host did not exit")
		}
	})
	s.settle()
	// Open a window on f.txt via B, apply any options, then move focus from
	// the command window to the file window.
	s.term.Command("b f.txt")
	s.settle()
	for _, cmd := range opts {
		s.term.Command(cmd)
		s.settle()
	}
	// Click inside the file window's text area to focus it.
	w := s.fileWindow()
	pt := w.Text.Min.Add(image.Pt(1, 1))
	s.term.Mouse(pt, keys.B1, 1000)
	s.term.Mouse(pt, 0, 1010)
	s.settle()
	return s
}

func (s *updownSession) settle() {
	s.t.Helper()
	for {
		s.link.WaitIdle()
		data := s.link.Recv()
		if len(data) == 0 {
			break
		}
		s.term.HostData(data)
	}
	for _, e := range s.term.Errors() {
		s.t.Errorf("terminal: %s", e)
	}
}

func (s *updownSession) fileWindow() term.Window {
	s.t.Helper()
	sc := s.term.Scene()
	for _, w := range sc.Windows {
		if !w.Command {
			return w
		}
	}
	s.t.Fatal("no file window in scene")
	return term.Window{}
}

func (s *updownSession) press(name string) {
	s.t.Helper()
	k, err := keys.ParseKey(name)
	if err != nil {
		s.t.Fatal(err)
	}
	if !s.term.Key(k) {
		s.t.Fatalf("key %q is not bound", name)
	}
	s.settle()
}

// cursor returns the current line index, rune index on that line, and
// horizontal offset from the text area's left edge for the file window's tick.
func (s *updownSession) cursor() (line, runeIdx, x int) {
	s.t.Helper()
	w := s.fileWindow()
	if !w.Tick {
		s.t.Fatal("file window has no tick")
	}
	for i, l := range w.Lines {
		if l.Y != w.TickAt.Y {
			continue
		}
		for j := range l.Runes {
			if l.X[j] == w.TickAt.X {
				return i, j, w.TickAt.X - w.Text.Min.X
			}
		}
		if len(l.Runes) > 0 && l.X[len(l.Runes)-1]+l.W[len(l.Runes)-1] == w.TickAt.X {
			return i, len(l.Runes), w.TickAt.X - w.Text.Min.X
		}
		s.t.Fatalf("tick at x=%d not on any rune boundary on line %d (X=%v, W=%v)", w.TickAt.X, i, l.X, l.W)
	}
	s.t.Fatalf("tick at %v did not match any line", w.TickAt)
	return 0, 0, 0
}

func (s *updownSession) check(wantLine, wantRune, wantX int) {
	s.t.Helper()
	line, runeIdx, x := s.cursor()
	if line != wantLine || runeIdx != wantRune || x != wantX {
		s.t.Errorf("cursor at line %d rune %d (x=%d), want line %d rune %d (x=%d)",
			line, runeIdx, x, wantLine, wantRune, wantX)
	}
}

func TestUpDownWide2x(t *testing.T) {
	m := &tableMeasurer{
		widths: map[rune]int{'漢': 20, '😀': 20},
		def:    10,
		height: 16,
	}
	content := strings.Join([]string{
		"漢漢ab",
		"01234567",
		"😀😀x",
		"\tx",
		"漢\tx",
		"    x",
		"",
	}, "\n")
	s := newUpdownSession(t, m, content, "o tab=4")

	// Start after "漢漢" on line 0 (x=40, before 'a').
	s.press("Right")
	s.press("Right")
	s.check(0, 2, 40)

	// Move straight down through ASCII, emoji, tabs, and spaces at x=40.
	s.press("Down")
	s.check(1, 4, 40)
	s.press("Down")
	s.check(2, 2, 40)
	s.press("Down")
	s.check(3, 1, 40)
	s.press("Down")
	s.check(4, 2, 40)
	s.press("Down")
	s.check(5, 4, 40)

	// Move back up to line 0.
	for range 5 {
		s.press("Up")
	}
	s.check(0, 2, 40)

	// From x=30 (midpoint of a double-width character), stop before the
	// wide character on a tie and before a spanning tab, preserving
	// goal=30.
	s.press("Down")
	s.press("Left")
	s.check(1, 3, 30)

	s.press("Up")
	s.check(0, 1, 20)
	s.press("Down")
	s.check(1, 3, 30)
	s.press("Down")
	s.check(2, 1, 20)
	s.press("Down")
	s.check(3, 0, 0)
	s.press("Down")
	s.check(4, 1, 20)
	s.press("Down")
	s.check(5, 3, 30)
}

func TestUpDownWideFallback(t *testing.T) {
	// Realistic monospaced font with non-2x fallback glyphs: ASCII is
	// 10 px, CJK is 16 px, and emoji is 18 px.
	m := &tableMeasurer{
		widths: map[rune]int{'漢': 16, '😀': 18},
		def:    10,
		height: 16,
	}
	content := strings.Join([]string{
		"漢漢漢漢",
		"01234567",
		"漢漢\tx",
		"😀😀xy",
		"",
	}, "\n")
	s := newUpdownSession(t, m, content, "o tab=4")

	// On line 0 at rune 3 (x=48), Down lands on '5' (x=50, 2 px away)
	// rather than '4' (x=40, 8 px away), and Up returns to rune 3 (x=48).
	s.press("Right")
	s.press("Right")
	s.press("Right")
	s.check(0, 3, 48)
	s.press("Down")
	s.check(1, 5, 50)
	s.press("Up")
	s.check(0, 3, 48)

	// On line 1 at '3' (x=30), Up lands at rune 2 (x=32, 2 px away) rather
	// than rune 1 (x=16, 14 px away), and Down returns to '3' (x=30).
	s.press("Down")
	s.press("Left")
	s.press("Left")
	s.check(1, 3, 30)
	s.press("Up")
	s.check(0, 2, 32)
	s.press("Down")
	s.check(1, 3, 30)

	// On line 2 ("漢漢\tx"), "漢漢" ends at x=32; the next 40-px tab stop is
	// only 8 px away (< space=10), so frame gives the tab 10 px and places
	// 'x' at x=42.  Up and Down agree with frame.
	s.press("Down")
	s.press("End")
	s.press("Left")
	s.check(2, 3, 42)
	s.press("Up")
	s.check(1, 4, 40)
	s.press("Down")
	s.check(2, 3, 42)
	// On line 3 ("😀😀xy"), 'x' is at 36..46, so 'y' (x=46, 4 px from 42) is
	// nearer than 'x' (x=36, 6 px from 42).
	s.press("Down")
	s.check(3, 3, 46)
	s.press("Up")
	s.check(2, 3, 42)
}

func TestUpDownProportional(t *testing.T) {
	m := &tableMeasurer{
		widths: map[rune]int{'i': 4, ' ': 5, 'a': 8, '0': 10, 'W': 14},
		def:    10,
		height: 16,
	}
	content := strings.Join([]string{
		"iiiiiiiiii",
		"WWWWW",
		"\tx",
		"",
	}, "\n")
	s := newUpdownSession(t, m, content, "o tab=4 expand")

	// End of ten 'i's is at x=40; matches the tab stop of "\tx" and is
	// nearest to the fourth 'W' (x=42).
	s.press("End")
	s.check(0, 10, 40)
	s.press("Down")
	s.check(1, 3, 42)
	s.press("Down")
	s.check(2, 1, 40)
	s.press("Up")
	s.check(1, 3, 42)
	s.press("Up")
	s.check(0, 10, 40)

	// At x=36 (before the last 'i'), the tab on line 2 spans 0..40; the
	// cursor stops before the tab even though 36 is closer to 40 than to 0,
	// and Up restores x=42 and x=36.
	s.press("Left")
	s.check(0, 9, 36)
	s.press("Down")
	s.check(1, 3, 42)
	s.press("Down")
	s.check(2, 0, 0)
	s.press("Up")
	s.check(1, 3, 42)
	s.press("Up")
	s.check(0, 9, 36)

	// Expanding a Tab still inserts tab (4) spaces in a proportional font,
	// rather than dividing pixel tab width by space width.
	s.press("Down")
	s.press("Down")
	s.press("Down")
	s.press("Tab")
	s.term.Type("z")
	s.settle()
	w := s.fileWindow()
	if got := string(w.Lines[3].Runes); got != "    z" {
		t.Errorf("expanded tab line = %q, want %q", got, "    z")
	}
}

func TestUpDownInvalidatesGoal(t *testing.T) {
	m := &tableMeasurer{
		widths: map[rune]int{'漢': 20},
		def:    10,
		height: 16,
		scale:  1,
	}
	content := strings.Join([]string{
		"漢漢a",
		"01234567",
		"\tab",
		"\tcd",
		"",
	}, "\n")
	s := newUpdownSession(t, m, content, "o tab=4")

	// Set goal=40 on line 0, move down to '4' on line 1.
	s.press("Right")
	s.press("Right")
	s.check(0, 2, 40)
	s.press("Down")
	s.check(1, 4, 40)

	// Double the font scale and relayout; goal must be recomputed in the
	// new units so Up lands back at 'a' (x=80) rather than the old x=40.
	m.scale = 2
	s.term.SetMetrics(term.PixelMetrics(2))
	s.settle()
	s.press("Up")
	s.check(0, 2, 80)

	// Reset scale to 1 and test changing the tab option while goal is set.
	m.scale = 1
	s.term.SetMetrics(term.PixelMetrics(1))
	s.settle()
	s.press("Down")
	s.press("Down")
	s.press("Home")
	s.press("Right")
	s.check(2, 1, 40)
	s.press("Down")
	s.check(3, 1, 40)

	// Change tab=8 while focus is in the file window; 'c' is now at x=80.
	s.term.Command("o tab=8")
	s.settle()
	s.press("Up")
	s.check(2, 1, 80)
}

func TestUpDownZeroWidth(t *testing.T) {
	m := &tableMeasurer{
		widths: map[rune]int{'\u0301': 0},
		def:    10,
		height: 16,
	}
	content := strings.Join([]string{
		"\u0301ab",
		"e\u0301x",
		"ab",
		"",
	}, "\n")
	s := newUpdownSession(t, m, content)

	// Moving to offset 0 stays at the start of the line even before a
	// zero-width rune.
	s.press("Down")
	s.press("Down")
	s.check(2, 0, 0)
	s.press("Up")
	s.check(1, 0, 0)
	s.press("Up")
	s.check(0, 0, 0)

	// Moving from x=10 on line 2 lands after "e\u0301" (before 'x').
	// Because '\u0301' and 'x' share the same X coordinate, type a
	// character to verify the exact rune offset.
	s.press("Down")
	s.press("Down")
	s.press("Right")
	s.check(2, 1, 10)
	s.press("Up")
	s.term.Type("Z")
	s.settle()
	if got := string(s.fileWindow().Lines[1].Runes); got != "e\u0301Zx\n" {
		t.Errorf("line 1 after Up and typing Z = %q, want %q", got, "e\u0301Zx\n")
	}

	// Moving to offset 0 before a leading zero-width rune lands before it,
	// not after it.
	s.press("Down")
	s.press("Home")
	s.press("Up")
	s.press("Up")
	s.term.Type("Z")
	s.settle()
	if got := string(s.fileWindow().Lines[0].Runes); got != "Z\u0301ab\n" {
		t.Errorf("line 0 after Up at x=0 and typing Z = %q, want %q", got, "Z\u0301ab\n")
	}
}
