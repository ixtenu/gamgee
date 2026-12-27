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

// tableMeasurer reports per-cluster or per-rune advances from maps, falling
// back to def, multiplied by scale.  It lets tests exercise wide characters,
// multi-rune grapheme clusters, proportional fonts, and scale changes without a
// graphics stack.
type tableMeasurer struct {
	widths  map[rune]int
	cwidths map[string]int
	def     int
	height  int
	scale   int
}

func (m *tableMeasurer) Advance(cluster []rune) int {
	s := max(m.scale, 1)
	if w, ok := m.cwidths[string(cluster)]; ok {
		return w * s
	}
	w := 0
	for _, r := range cluster {
		if rw, ok := m.widths[r]; ok {
			w += rw
		} else {
			w += m.def
		}
	}
	return w * s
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
	return newUpdownSessionSize(t, m, image.Pt(800, 400), content, opts...)
}

func newUpdownSessionSize(t *testing.T, m frame.Measurer, size image.Point, content string, opts ...string) *updownSession {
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
		Screen:   image.Rectangle{Max: size},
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
	s.term.Mouse(pt, keys.B1, 0, 1000)
	s.term.Mouse(pt, 0, 0, 1010)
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
		endX := w.Text.Min.X
		for j := 0; j < len(l.Runes); {
			n := max(l.Len[j], 1)
			if l.X[j] == w.TickAt.X {
				return i, j, w.TickAt.X - w.Text.Min.X
			}
			endX = l.X[j] + l.W[j]
			j += n
		}
		if len(l.Runes) > 0 && endX == w.TickAt.X {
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

// cursorLine returns the text of the line holding the tick, the rune index of
// the tick on that line, and its horizontal offset from the text edge.
func (s *updownSession) cursorLine() (text string, runeIdx, x int) {
	s.t.Helper()
	line, r, x := s.cursor()
	return string(s.fileWindow().Lines[line].Runes), r, x
}

func TestUpDownScrollPreservesGoal(t *testing.T) {
	m := &tableMeasurer{
		widths: map[rune]int{'漢': 20},
		def:    10,
		height: 16,
	}
	// A short window (6 visible lines) so moving down and up scrolls.
	lines := []string{
		"00: 0123456789abcdef",
		"01: 0123456789abcdef",
		"ab",
		"03: 0123456789abcdef",
		"04: 0123456789abcdef",
		"05: 0123456789abcdef",
		"cd",
		"07: 0123456789abcdef",
		"08: 0123456789abcdef",
		"09: 0123456789abcdef",
		"10: 0123456789abcdef",
		"11: 0123456789abcdef",
		"12: 0123456789abcdef",
		"漢漢漢漢漢",
		"14: 0123456789abcdef",
		"",
	}
	s := newUpdownSessionSize(t, m, image.Pt(400, 140), strings.Join(lines, "\n"))
	visible := len(s.fileWindow().Lines)
	if visible != 6 {
		t.Fatalf("file window shows %d lines; want 6 so line 6 scrolls", visible)
	}
	topLine := func() string { return string(s.fileWindow().Lines[0].Runes) }

	// Start at column 15 (x=150) on line 0 and move down across line 6
	// ("cd"), which is off the bottom initially and forces a scroll.
	for range 15 {
		s.press("Right")
	}
	if _, r, x := s.cursorLine(); r != 15 || x != 150 {
		t.Fatalf("start at rune %d x=%d, want 15 x=150", r, x)
	}
	for range 5 {
		s.press("Down")
	}
	top := topLine()
	s.press("Down")
	if topLine() == top {
		t.Fatalf("Down onto line 6 did not scroll (top still %q)", top)
	}
	if text, r, x := s.cursorLine(); text != "cd\n" || r != 2 || x != 20 {
		t.Fatalf("on line 6: %q rune %d x=%d, want \"cd\\n\" rune 2 x=20", text, r, x)
	}
	// The next Down must still aim for x=150 after the scroll.
	s.press("Down")
	if text, r, x := s.cursorLine(); text != "07: 0123456789abcdef\n" || r != 15 || x != 150 {
		t.Errorf("after Down scroll: %q rune %d x=%d, want line 7 rune 15 x=150", text, r, x)
	}

	// Move further down so line 2 ("ab") scrolls off the top, then walk
	// back up across it.  Scrolling up onto "ab" must preserve x=150 for
	// line 1.
	for range 4 {
		s.press("Down")
	}
	for range 8 {
		s.press("Up")
	}
	top = topLine()
	s.press("Up")
	if topLine() == top {
		t.Fatalf("Up onto line 2 did not scroll (top still %q)", top)
	}
	if text, r, x := s.cursorLine(); text != "ab\n" || r != 2 || x != 20 {
		t.Fatalf("on line 2: %q rune %d x=%d, want \"ab\\n\" rune 2 x=20", text, r, x)
	}
	s.press("Up")
	if text, r, x := s.cursorLine(); text != "01: 0123456789abcdef\n" || r != 15 || x != 150 {
		t.Errorf("after Up scroll: %q rune %d x=%d, want line 1 rune 15 x=150", text, r, x)
	}

	// Scrolling down onto a double-width character that spans goal (x=30,
	// midpoint of the second '漢') stops at x=20, and the next Down must
	// restore x=30.
	s.press("Home")
	for range 3 {
		s.press("Right")
	}
	for range 11 {
		s.press("Down")
	}
	top = topLine()
	s.press("Down")
	if topLine() == top {
		t.Fatalf("Down onto wide line 13 did not scroll (top still %q)", top)
	}
	if text, r, x := s.cursorLine(); text != "漢漢漢漢漢\n" || r != 1 || x != 20 {
		t.Fatalf("on line 13: %q rune %d x=%d, want wide line rune 1 x=20", text, r, x)
	}
	s.press("Down")
	if text, r, x := s.cursorLine(); text != "14: 0123456789abcdef\n" || r != 3 || x != 30 {
		t.Errorf("after wide scroll: %q rune %d x=%d, want line 14 rune 3 x=30", text, r, x)
	}
}

func TestUpDownScrollUnloaded(t *testing.T) {
	m := &tableMeasurer{def: 10, height: 16}
	longLine := func(i int) string {
		// 40 runes + newline = 41 runes per line, so line 12 crosses
		// the 512-rune TBLOCKSIZE boundary.
		return strings.Repeat("a", 36) + "WXYZ"
	}

	t.Run("down past rasp boundary", func(t *testing.T) {
		var lines []string
		for i := range 30 {
			if i == 13 {
				lines = append(lines, "ab")
			} else {
				lines = append(lines, longLine(i))
			}
		}
		lines = append(lines, "")
		s := newUpdownSessionSize(t, m, image.Pt(500, 180), strings.Join(lines, "\n"))
		for range 35 {
			s.press("Right")
		}
		for i := 1; i <= 25; i++ {
			s.press("Down")
			_, r, x := s.cursorLine()
			wantR, wantX := 35, 350
			if i == 13 {
				wantR, wantX = 2, 20
			}
			if r != wantR || x != wantX {
				t.Errorf("line %d: cursor at rune %d (x=%d), want rune %d (x=%d)",
					i, r, x, wantR, wantX)
			}
		}
	})

	t.Run("down into partially unloaded line", func(t *testing.T) {
		// 6 visible lines of 84 runes (83 chars + '\n') = 504 runes, so
		// the initial 512-rune TBLOCKSIZE read holds only the first 8
		// runes of line 6.
		line83 := strings.Repeat("x", 83)
		var lines []string
		for range 12 {
			lines = append(lines, line83)
		}
		lines = append(lines, "")
		s := newUpdownSessionSize(t, m, image.Pt(900, 140), strings.Join(lines, "\n"))
		visible := len(s.fileWindow().Lines)
		if visible != 6 {
			t.Fatalf("visible lines = %d, want 6 so line 6 straddles TBLOCKSIZE", visible)
		}
		// Move to column 70 on line 5, then press Down onto line 6.
		for range 70 {
			s.press("Right")
		}
		for range 5 {
			s.press("Down")
		}
		if _, r, x := s.cursorLine(); r != 70 || x != 700 {
			t.Fatalf("on line 5: rune %d x=%d, want 70 x=700", r, x)
		}
		// Line 6 is only 8 runes loaded when Down runs; once scrolling
		// loads the rest of line 6, the cursor must finish at
		// column 70.
		s.press("Down")
		if _, r, x := s.cursorLine(); r != 70 || x != 700 {
			t.Errorf("on line 6 after loading: rune %d x=%d, want 70 x=700", r, x)
		}
		s.press("Down")
		if _, r, x := s.cursorLine(); r != 70 || x != 700 {
			t.Errorf("on line 7: rune %d x=%d, want 70 x=700", r, x)
		}
	})

	t.Run("up into unloaded text", func(t *testing.T) {
		var lines []string
		for i := range 40 {
			if i == 29 {
				lines = append(lines, "ab")
			} else {
				lines = append(lines, longLine(i))
			}
		}
		lines = append(lines, "")
		s := newUpdownSessionSize(t, m, image.Pt(500, 180), strings.Join(lines, "\n"))
		// Jump to 1-based line 31 (index 30), leaving earlier lines
		// unloaded and putting short line 29 at the top of the window.
		s.term.Command("31")
		s.settle()
		// Move to column 35 on line 30.
		s.press("Home")
		for range 35 {
			s.press("Right")
		}
		if _, r, x := s.cursorLine(); r != 35 || x != 350 {
			t.Fatalf("start on line 30: rune %d x=%d, want 35 x=350", r, x)
		}
		// Up onto short line 29 at the top of the loaded rasp.
		s.press("Up")
		if text, r, x := s.cursorLine(); text != "ab\n" || r != 2 || x != 20 {
			t.Fatalf("on line 29: %q rune %d x=%d, want \"ab\\n\" rune 2 x=20", text, r, x)
		}
		// First Up queries the host and moves directly onto line 28 at
		// x=350 without resetting goal; second Up moves to line 27.
		s.press("Up")
		if _, r, x := s.cursorLine(); r != 35 || x != 350 {
			t.Errorf("on newly loaded line 28: rune %d x=%d, want 35 x=350", r, x)
		}
		s.press("Up")
		if _, r, x := s.cursorLine(); r != 35 || x != 350 {
			t.Errorf("on line 27: rune %d x=%d, want 35 x=350", r, x)
		}
	})
}

func TestUpDownClusters(t *testing.T) {
	m := &tableMeasurer{
		cwidths: map[string]int{
			"👨‍👩‍👧‍👦":  20,
			"e\u0301":  10,
			"👁\u200D🗨": 18,
		},
		def:    10,
		height: 16,
	}
	content := strings.Join([]string{
		"01234567",
		"👨‍👩‍👧‍👦e\u0301👁\u200D🗨z",
		"01234567",
		"",
	}, "\n")
	s := newUpdownSession(t, m, content)

	// From col 2 (x=20) on line 0, Down lands after "👨‍👩‍👧‍👦" (rune 7, x=20),
	// and Down again lands at col 2 (x=20) on line 2.
	s.press("Right")
	s.press("Right")
	s.check(0, 2, 20)
	s.press("Down")
	s.check(1, 7, 20)
	s.press("Down")
	s.check(2, 2, 20)

	// From col 1 (x=10, midpoint tie of "👨‍👩‍👧‍👦" 0..20), Up stops before the
	// cluster (rune 0, x=0) and preserves goal=10 for line 0.
	s.press("Left")
	s.check(2, 1, 10)
	s.press("Up")
	s.check(1, 0, 0)
	s.press("Up")
	s.check(0, 1, 10)

	// From col 5 (x=50), Down lands after "👁\u200D🗨" (rune 12, x=48, 2 px
	// away) rather than mid-cluster or after 'z' (x=58, 8 px away).
	for range 4 {
		s.press("Right")
	}
	s.check(0, 5, 50)
	s.press("Down")
	s.check(1, 12, 48)
	s.press("Up")
	s.check(0, 5, 50)
}

// TestLongLineNavigationUnloaded verifies that Home, End, Up, Down, S-Up, and
// S-Down cross unloaded rasp boundaries on lines much longer than TBLOCKSIZE.
func TestLongLineNavigationUnloaded(t *testing.T) {
	m := &tableMeasurer{def: 10, height: 16}
	line1 := "A" + strings.Repeat("a", 4998) + "Z" // 5000 runes (offsets 0..5000, '\n' at 5000)
	line2 := "0123456789abcdef"                    // 16 runes (offsets 5001..5017, '\n' at 5017)
	line3 := "B" + strings.Repeat("b", 4998) + "Y" // 5000 runes (offsets 5018..10018, no trailing '\n')
	content := line1 + "\n" + line2 + "\n" + line3

	// A small window so only a small prefix of line1 fits in the initial rasp.
	s := newUpdownSessionSize(t, m, image.Pt(240, 140), content)

	dotRange := func() (int, int) {
		s.term.Command("=")
		s.settle()
		var cw term.Window
		for _, w := range s.term.Scene().Windows {
			if w.Command {
				cw = w
				break
			}
		}
		var b strings.Builder
		for _, ln := range cw.Lines {
			b.WriteString(string(ln.Runes))
		}
		lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
		last := lines[len(lines)-1]
		_, rest, ok := strings.Cut(last, "#")
		if !ok {
			t.Fatalf("could not parse = output %q", last)
		}
		var p0, p1 int
		if left, right, hasComma := strings.Cut(rest, ",#"); hasComma {
			for _, ch := range left {
				p0 = p0*10 + int(ch-'0')
			}
			for _, ch := range right {
				p1 = p1*10 + int(ch-'0')
			}
		} else {
			for _, ch := range rest {
				p0 = p0*10 + int(ch-'0')
			}
			p1 = p0
		}
		return p0, p1
	}

	// End from offset 0 must jump all the way to offset 5000, not stop at 512.
	s.press("End")
	if p0, p1 := dotRange(); p0 != 5000 || p1 != 5000 {
		t.Fatalf("after End on 5000-rune line: dot = #%d,#%d, want #5000,#5000", p0, p1)
	}

	// Home from offset 5000 must jump all the way back to offset 0.
	s.press("Home")
	if p0, p1 := dotRange(); p0 != 0 || p1 != 0 {
		t.Fatalf("after Home on 5000-rune line: dot = #%d,#%d, want #0,#0", p0, p1)
	}

	// Move to column 5 on line 1, then press Down across the unloaded remainder
	// of line 1: cursor must land on line 2 at column 5 (offset 5006).
	for range 5 {
		s.press("Right")
	}
	s.press("Down")
	if p0, p1 := dotRange(); p0 != 5006 || p1 != 5006 {
		t.Fatalf("after Down across 5000-rune line: dot = #%d,#%d, want #5006,#5006", p0, p1)
	}

	// Pressing Up from line 2 col 5 must jump back across line 1 to offset 5.
	s.press("Up")
	if p0, p1 := dotRange(); p0 != 5 || p1 != 5 {
		t.Fatalf("after Up back onto 5000-rune line: dot = #%d,#%d, want #5,#5", p0, p1)
	}

	// Shift-Down from line 1 col 5 must select across the long line to line 2 col 5.
	s.press("S-Down")
	if p0, p1 := dotRange(); p0 != 5 || p1 != 5006 {
		t.Fatalf("after S-Down across 5000-rune line: dot = #%d,#%d, want #5,#5006", p0, p1)
	}

	// Shift-Up returns back to offset 5 (empty selection).
	s.press("S-Up")
	if p0, p1 := dotRange(); p0 != 5 || p1 != 5 {
		t.Fatalf("after S-Up back across 5000-rune line: dot = #%d,#%d, want #5,#5", p0, p1)
	}

	// Down twice lands on line 3 col 5 (offset 5023), and Down again on the
	// last line (which has no trailing newline and is mostly unloaded) stays put.
	s.press("Down")
	s.press("Down")
	if p0, p1 := dotRange(); p0 != 5023 || p1 != 5023 {
		t.Fatalf("on line 3 col 5: dot = #%d,#%d, want #5023,#5023", p0, p1)
	}
	s.press("Down")
	if p0, p1 := dotRange(); p0 != 5023 || p1 != 5023 {
		t.Fatalf("Down on final 5000-rune line moved cursor to #%d,#%d, want #5023,#5023", p0, p1)
	}
}
