package term_test

import (
	"bytes"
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

// selectSession wraps a terminal and host with a capture clipboard so tests can
// inspect the exact selected text via C-c (Snarf) alongside layout checks.
type selectSession struct {
	t    *testing.T
	link *link.Link
	term *term.Term
	done chan string
	clip []byte
}

func (s *selectSession) Read()             { s.term.Clipboard(s.clip) }
func (s *selectSession) Write(text []byte) { s.clip = bytes.Clone(text) }

func newSelectSession(t *testing.T, m frame.Measurer, size image.Point, content string, opts ...string) *selectSession {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
	s := &selectSession{
		t:    t,
		link: link.New(nil),
		done: make(chan string, 1),
	}
	s.term = term.New(term.Config{
		Measurer:  m,
		Metrics:   term.PixelMetrics(1),
		Screen:    image.Rectangle{Max: size},
		Send:      s.link.Send,
		Clipboard: s,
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
	s.term.Command("b f.txt")
	s.settle()
	for _, cmd := range opts {
		s.term.Command(cmd)
		s.settle()
	}
	w := s.fileWindow()
	pt := w.Text.Min.Add(image.Pt(1, 1))
	s.term.Mouse(pt, keys.B1, 0, 1000)
	s.term.Mouse(pt, 0, 0, 1010)
	s.settle()
	return s
}

func (s *selectSession) settle() {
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

func (s *selectSession) fileWindow() term.Window {
	s.t.Helper()
	for _, w := range s.term.Scene().Windows {
		if !w.Command {
			return w
		}
	}
	s.t.Fatal("no file window in scene")
	return term.Window{}
}

func (s *selectSession) press(name string) {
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

// visibleSelected returns the highlighted text in the file window directly from
// Scene, without sending any keys or disturbing the terminal's goal state.
func (s *selectSession) visibleSelected() string {
	s.t.Helper()
	w := s.fileWindow()
	var b strings.Builder
	for _, l := range w.Lines {
		for j, ru := range l.Runes {
			hit := false
			for _, r := range w.Selection {
				if l.Y < r.Min.Y || l.Y >= r.Max.Y {
					continue
				}
				if ru == '\n' {
					if r.Max.X == w.Text.Max.X {
						hit = true
						break
					}
				} else if l.X[j] >= r.Min.X && l.X[j] < r.Max.X {
					hit = true
					break
				}
			}
			if hit {
				b.WriteRune(ru)
			}
		}
	}
	return b.String()
}

func (s *selectSession) checkVisible(want string) {
	s.t.Helper()
	if got := s.visibleSelected(); got != want {
		s.t.Errorf("visible selection = %q, want %q", got, want)
	}
}

// selected returns the currently selected text in the file window by running
// C-c (snarf), or "" if the selection is empty.
func (s *selectSession) selected() string {
	s.t.Helper()
	s.clip = nil
	s.press("C-c")
	return string(s.clip)
}

func (s *selectSession) checkSelected(want string) {
	s.t.Helper()
	if got := s.selected(); got != want {
		s.t.Errorf("selected = %q, want %q", got, want)
	}
}

func TestShiftSelectBoundaries(t *testing.T) {
	m := &tableMeasurer{def: 10, height: 16}

	t.Run("empty file", func(t *testing.T) {
		s := newSelectSession(t, m, image.Pt(400, 200), "")
		for _, k := range []string{"S-Left", "S-Right", "S-Up", "S-Down"} {
			s.press(k)
			if !s.fileWindow().Tick {
				t.Errorf("after %s on empty file: expected empty selection tick", k)
			}
		}
	})

	t.Run("single line without newline", func(t *testing.T) {
		s := newSelectSession(t, m, image.Pt(400, 200), "abcd")
		// At start of file, S-Left and S-Up stay empty.
		s.press("S-Left")
		s.press("S-Up")
		s.checkSelected("")

		// Extend right past end of file stops at EOF.
		for range 6 {
			s.press("S-Right")
		}
		s.checkSelected("abcd")

		// S-Down on the only line preserves selection.
		s.press("S-Down")
		s.checkSelected("abcd")

		// S-Up on the only line preserves selection.
		s.press("S-Up")
		s.checkSelected("abcd")

		// Shrink back and check Left/Right collapse.
		s.press("S-Left")
		s.checkSelected("abc")
		s.press("Left")
		s.checkSelected("")
		s.press("S-Right")
		s.checkSelected("a")
		s.press("Right")
		s.checkSelected("")
		s.press("S-Right")
		s.checkSelected("b")
	})
}

func TestShiftSelectWideAndTabs(t *testing.T) {
	m := &tableMeasurer{
		widths: map[rune]int{'漢': 20},
		def:    10,
		height: 16,
	}
	content := strings.Join([]string{
		"漢漢ab",
		"01234567",
		"xy",
		"\tcd",
		"",
	}, "\n")
	s := newSelectSession(t, m, image.Pt(400, 300), content, "o tab=4")

	// Start after "漢漢" (x=40), then extend down across ASCII, a short
	// line, and a tab line without breaking the streak.
	s.press("Right")
	s.press("Right")
	s.press("S-Down")
	s.checkVisible("ab\n0123")
	s.press("S-Down")
	s.checkVisible("ab\n01234567\nxy")
	s.press("S-Down")
	s.checkVisible("ab\n01234567\nxy\n\t")
	// Shrink back up: goal=40 still lands at x=40 on lines 1 and 0.
	s.press("S-Up")
	s.checkVisible("ab\n01234567\nxy")
	s.press("S-Up")
	s.checkVisible("ab\n0123")
	s.press("S-Up")
	s.checkVisible("")
	if !s.fileWindow().Tick {
		t.Error("expected selection to collapse to a tick at anchor")
	}
	// Repeat down to the tab line and verify the host has the same range.
	s.press("S-Down")
	s.press("S-Down")
	s.press("S-Down")
	s.checkSelected("ab\n01234567\nxy\n\t")
}

func TestShiftSelectUnloaded(t *testing.T) {
	m := &tableMeasurer{def: 10, height: 16}

	t.Run("down into partially unloaded line", func(t *testing.T) {
		// 6 visible lines of 84 runes (83 chars + '\n') = 504 runes, so
		// the initial 512-rune TBLOCKSIZE read holds only the first 8
		// runes of line 6.
		line83 := strings.Repeat("a", 70) + "BCDEFGHIJKLMN"
		var lines []string
		for range 12 {
			lines = append(lines, line83)
		}
		lines = append(lines, "")
		s := newSelectSession(t, m, image.Pt(900, 140), strings.Join(lines, "\n"))
		if got := len(s.fileWindow().Lines); got != 6 {
			t.Fatalf("visible lines = %d, want 6 so line 6 straddles TBLOCKSIZE", got)
		}

		// Move to column 70 on line 5, then S-Down onto line 6.
		for range 70 {
			s.press("Right")
		}
		for range 5 {
			s.press("Down")
		}
		// S-Down onto line 6, then onto line 7 without breaking the
		// streak.
		s.press("S-Down")
		want1 := "BCDEFGHIJKLMN\n" + strings.Repeat("a", 70)
		s.checkVisible(want1)

		// Another S-Down extends to column 70 on line 7 as well.
		s.press("S-Down")
		s.checkSelected(want1 + "BCDEFGHIJKLMN\n" + strings.Repeat("a", 70))
	})

	t.Run("up from unloaded selection end", func(t *testing.T) {
		line83 := strings.Repeat("a", 70) + "BCDEFGHIJKLMN"
		var lines []string
		for range 12 {
			lines = append(lines, line83)
		}
		lines = append(lines, "")
		s := newSelectSession(t, m, image.Pt(900, 140), strings.Join(lines, "\n"))
		if got := len(s.fileWindow().Lines); got != 6 {
			t.Fatalf("visible lines = %d, want 6 so the end of the file is unloaded", got)
		}

		// Select the entire file with ',': the active end is at EOF in
		// unloaded text while the window still shows the top.  The
		// first S-Up queries the host and moves the active end up one
		// line immediately; the second moves up another line.
		s.term.Command(",")
		s.settle()
		s.press("S-Up")
		got := s.selected()
		want := strings.Repeat(line83+"\n", 11)
		if got != want {
			t.Errorf("after , then S-Up: selected len=%d, want len=%d", len(got), len(want))
		}
		s.press("S-Up")
		got = s.selected()
		want = strings.Repeat(line83+"\n", 10)
		if got != want {
			t.Errorf("after , then S-Up x2: selected len=%d, want len=%d", len(got), len(want))
		}
	})

	t.Run("cross anchor vertically", func(t *testing.T) {
		content := "0123456789\n0123456789\n0123456789\n"
		s := newSelectSession(t, m, image.Pt(400, 200), content)
		// Start on line 1 col 5, select left two characters ("34") so
		// anchor is col 5 and active is col 3.
		s.press("Down")
		for range 5 {
			s.press("Right")
		}
		s.press("S-Left")
		s.press("S-Left")
		s.checkSelected("34")

		// S-Down moves active from line 1 col 3 across anchor (col 5)
		// to line 2 col 3, selecting from anchor to line 2 col 3.
		s.press("S-Down")
		s.checkVisible("56789\n012")

		// S-Up returns across anchor to line 1 col 3 ("34"), and a
		// second S-Up extends to line 0 col 3.
		s.press("S-Up")
		s.checkVisible("34")
		s.press("S-Up")
		s.checkSelected("3456789\n01234")
	})

	t.Run("up into unloaded text preserves goal and anchor", func(t *testing.T) {
		longLine := strings.Repeat("a", 36) + "WXYZ"
		var lines []string
		for i := range 40 {
			if i == 29 {
				lines = append(lines, "ab")
			} else {
				lines = append(lines, longLine)
			}
		}
		lines = append(lines, "")
		s := newSelectSession(t, m, image.Pt(500, 180), strings.Join(lines, "\n"))

		// Jump to 1-based line 33 (index 32) so centering in this
		// 8-line window puts short line 29 ("ab") at the top with
		// earlier lines unloaded, then select line 31 (index 30,
		// already in view so the origin stays on line 29).
		s.term.Command("33")
		s.settle()
		s.term.Command("31")
		s.settle()
		if got := string(s.fileWindow().Lines[0].Runes); got != "ab\n" {
			t.Fatalf("top line = %q, want %q", got, "ab\n")
		}
		s.press("Home")
		for range 35 {
			s.press("Right")
		}
		// S-Up onto short line 29 ("ab").
		s.press("S-Up")
		s.checkVisible("\n" + strings.Repeat("a", 35))

		// First S-Up queries the host and extends directly to column 35
		// on line 28 without disturbing goal or anchor; second S-Up
		// extends to column 35 on line 27.
		s.press("S-Up")
		s.checkSelected("aWXYZ\nab\n" + strings.Repeat("a", 35))
		s.press("S-Up")
		s.checkSelected("aWXYZ\n" + longLine + "\nab\n" + strings.Repeat("a", 35))
	})
}

func TestShiftSelectCommandWindow(t *testing.T) {
	m := &tableMeasurer{def: 10, height: 16}
	s := newSelectSession(t, m, image.Pt(500, 300), "hello world\n")

	// Jump to command window, type a command with a typo, select the typo
	// with S-Left, replace it, and run it.
	s.press("C-k")
	s.term.Type(",s/world/earthXXX")
	s.settle()
	s.press("S-Left")
	s.press("S-Left")
	s.press("S-Left")
	s.term.Type("/\n")
	s.settle()

	// Jump back to the file window and check the replacement happened.
	s.press("C-k")
	if got := string(s.fileWindow().Lines[0].Runes); got != "hello earth\n" {
		t.Errorf("file line = %q, want %q", got, "hello earth\n")
	}
}

func TestClusterMovementSelectionAndDelete(t *testing.T) {
	m := &tableMeasurer{
		cwidths: map[string]int{
			"e\u0301":  10,
			"👨‍👩‍👧‍👦":  20,
			"👁\u200D🗨": 18,
			"🇺🇸":       20,
			"🇯🇵":       20,
			"1️⃣":      20,
		},
		def:    10,
		height: 16,
	}
	clusters := []string{"a", "e\u0301", "👨‍👩‍👧‍👦", "👁\u200D🗨", "🇺🇸", "🇯🇵", "1️⃣", "z"}
	line := strings.Join(clusters, "") + "\n"

	t.Run("Left and Right step whole clusters", func(t *testing.T) {
		s := newSelectSession(t, m, image.Pt(500, 200), line)
		for i, want := range clusters {
			s.press("S-Right")
			if got := s.selected(); got != want {
				t.Errorf("cluster %d: S-Right selected %q, want %q", i, got, want)
			}
			// Collapse right to advance past the cluster.
			s.press("Right")
		}
		// Walk backward one cluster at a time.
		for i := len(clusters) - 1; i >= 0; i-- {
			s.press("S-Left")
			if got := s.selected(); got != clusters[i] {
				t.Errorf("reverse cluster %d: S-Left selected %q, want %q", i, got, clusters[i])
			}
			s.press("Left")
		}
	})

	t.Run("S-Right and S-Left extend across clusters", func(t *testing.T) {
		s := newSelectSession(t, m, image.Pt(500, 200), line)
		var want string
		for _, c := range clusters {
			want += c
			s.press("S-Right")
			s.checkSelected(want)
		}
		for i := len(clusters) - 1; i >= 0; i-- {
			want = strings.TrimSuffix(want, clusters[i])
			s.press("S-Left")
			s.checkSelected(want)
		}
	})

	t.Run("Backspace and Delete remove whole clusters", func(t *testing.T) {
		s := newSelectSession(t, m, image.Pt(500, 200), line)
		// Step past "a", "e\u0301", and "👨‍👩‍👧‍👦".
		s.press("Right")
		s.press("Right")
		s.press("Right")
		// Backspace removes the entire family emoji.
		s.press("BackSpace")
		if got, want := string(s.fileWindow().Lines[0].Runes), "ae\u0301👁\u200D🗨🇺🇸🇯🇵1️⃣z\n"; got != want {
			t.Fatalf("after BackSpace: %q, want %q", got, want)
		}
		// Delete removes the entire unqualified eye-in-speech-bubble.
		s.press("Delete")
		if got, want := string(s.fileWindow().Lines[0].Runes), "ae\u0301🇺🇸🇯🇵1️⃣z\n"; got != want {
			t.Fatalf("after Delete: %q, want %q", got, want)
		}
		// Typing a multi-rune cluster locally and immediately hitting
		// BackSpace removes the whole cluster without flushing first.
		s.term.Type("👨‍👩‍👧‍👦")
		s.press("BackSpace")
		if got, want := string(s.fileWindow().Lines[0].Runes), "ae\u0301🇺🇸🇯🇵1️⃣z\n"; got != want {
			t.Fatalf("after local Type+BackSpace: %q, want %q", got, want)
		}
	})

	t.Run("Backspace after typing combining mark on existing base", func(t *testing.T) {
		s := newSelectSession(t, m, image.Pt(500, 200), "ex\n")
		s.press("Right")
		// Type a combining mark onto the already-flushed 'e', then
		// BackSpace before flushing: both 'e' and the mark are removed.
		s.term.Type("\u0301")
		s.press("BackSpace")
		if got := string(s.fileWindow().Lines[0].Runes); got != "x\n" {
			t.Errorf("after base + combining + BackSpace: %q, want %q", got, "x\n")
		}
	})

	t.Run("mouse click and drag snap to cluster boundaries", func(t *testing.T) {
		s := newSelectSession(t, m, image.Pt(500, 200), line)
		w := s.fileWindow()
		l := w.Lines[0]
		y := l.Y + m.LineHeight()/2
		// "a" is at rune 0 (x=0..10), "e\u0301" at 1..3 (x=10..20),
		// "👨‍👩‍👧‍👦" at 3..10 (x=20..40), "👁\u200D🗨" at 10..13 (x=40..58),
		// "🇺🇸" at 13..15 (x=58..78).
		midFamily := l.X[3] + 10
		s.term.Mouse(image.Pt(midFamily, y), keys.B1, 0, 2000)
		s.term.Mouse(image.Pt(midFamily, y), 0, 0, 2010)
		s.settle()
		s.press("S-Right")
		s.checkSelected("👨‍👩‍👧‍👦")

		// Drag from the middle of "👨‍👩‍👧‍👦" to the middle of "🇺🇸" selects
		// the two whole clusters in between.
		s.term.Mouse(image.Pt(midFamily, y), keys.B1, 0, 3000)
		s.term.Mouse(image.Pt(l.X[13]+5, y), keys.B1, 0, 3010)
		s.term.Mouse(image.Pt(l.X[13]+5, y), 0, 0, 3020)
		s.settle()
		s.checkSelected("👨‍👩‍👧‍👦👁\u200D🗨")
	})

	t.Run("expand tab counts clusters", func(t *testing.T) {
		s := newSelectSession(t, m, image.Pt(500, 200), "e\u0301", "o tab=4 expand")
		s.press("End")
		s.press("Tab")
		s.term.Type("x")
		s.settle()
		if got, want := string(s.fileWindow().Lines[0].Runes), "e\u0301   x"; got != want {
			t.Errorf("expanded tab line = %q, want %q", got, want)
		}
	})
}
