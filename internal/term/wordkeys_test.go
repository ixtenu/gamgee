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

func wordKeysTable() *keys.Table {
	tab := keys.Default()
	bind := func(name string, cmd keys.Command) {
		k, err := keys.ParseKey(name)
		if err != nil {
			panic(err)
		}
		tab.Bind(k, keys.Action{Command: cmd})
	}
	bind("C-Left", keys.WordLeft)
	bind("C-Right", keys.WordRight)
	bind("C-Delete", keys.DelWordFwd)
	return tab
}

func newWordSession(t *testing.T, m frame.Measurer, size image.Point, content string, tab *keys.Table) *selectSession {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
	if tab == nil {
		tab = wordKeysTable()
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
		Keys:      tab,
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
	w := s.fileWindow()
	pt := w.Text.Min.Add(image.Pt(1, 1))
	s.term.Mouse(pt, keys.B1, 0, 1000)
	s.term.Mouse(pt, 0, 0, 1010)
	s.settle()
	return s
}

// fileText returns the saved contents of f.txt on disk after writing.
func writeAndRead(t *testing.T, s *selectSession) string {
	t.Helper()
	s.term.Command("w")
	s.settle()
	data, err := os.ReadFile("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestWordMotionAndSelection(t *testing.T) {
	m := &tableMeasurer{def: 10, height: 16}

	t.Run("forward and backward across words, punctuation, and newlines", func(t *testing.T) {
		content := "foo_bar(baz-1)\n\n  qux\n"
		s := newWordSession(t, m, image.Pt(500, 200), content, nil)

		// Step forward through each word end and check position by
		// selecting one character before/after or inserting a marker.
		checkPos := func(wantAfter string) {
			t.Helper()
			s.press("S-Right")
			got := s.selected()
			s.press("Left")
			if got != wantAfter {
				t.Errorf("char after cursor = %q, want %q", got, wantAfter)
			}
		}

		s.press("C-Right") // after foo_bar
		checkPos("(")
		s.press("C-Right") // after baz
		checkPos("-")
		s.press("C-Right") // after 1
		checkPos(")")
		s.press("C-Right") // crosses )\n\n  and qux
		checkPos("\n")
		s.press("C-Right") // trailing newline to EOF
		checkPos("")

		// Step backward to each word start.
		s.press("C-Left") // start of qux
		checkPos("q")
		s.press("C-Left") // start of 1 (crossing newlines and paren)
		checkPos("1")
		s.press("C-Left") // start of baz
		checkPos("b")
		s.press("C-Left") // start of foo_bar
		checkPos("f")
		s.press("C-Left") // stays at BOF
		checkPos("f")
	})

	t.Run("moves one word from selection edges", func(t *testing.T) {
		s := newWordSession(t, m, image.Pt(500, 200), "alpha beta gamma delta\n", nil)

		// Select "beta" (forward selection) and move wordleft -> start of "alpha".
		s.term.Command("/beta/")
		s.settle()
		s.checkSelected("beta")
		s.press("C-Left")
		s.checkSelected("")
		s.press("S-Right")
		s.checkSelected("a")

		// Select "beta" and move wordright -> end of "gamma".
		s.term.Command("/beta/")
		s.settle()
		s.press("C-Right")
		s.checkSelected("")
		s.press("S-Left")
		s.checkSelected("a")
		s.press("Right")
		s.press("S-Right")
		s.checkSelected(" ")

		// Backward selection ("beta" selected right-to-left) still uses
		// left edge for wordleft and right edge for wordright.
		s.term.Command("/gamma/")
		s.settle()
		s.press("Left")
		s.press("Left") // before space after beta
		for range 4 {
			s.press("S-Left")
		}
		s.checkSelected("beta")
		s.press("C-Right")
		s.checkSelected("")
		s.press("S-Right")
		// Cursor is right after "gamma", before " delta".
		s.checkSelected(" ")
		s.press("Left")
		s.term.Type("|")
		s.settle()
		if got, want := writeAndRead(t, s), "alpha beta gamma| delta\n"; got != want {
			t.Errorf("file = %q, want %q", got, want)
		}
	})

	t.Run("ends typing run before moving", func(t *testing.T) {
		s := newWordSession(t, m, image.Pt(500, 200), "hello world\n", nil)
		s.term.Type("hey ")
		s.press("C-Left")
		s.press("Escape")
		s.checkSelected("")
		if got, want := writeAndRead(t, s), "hey hello world\n"; got != want {
			t.Errorf("file = %q, want %q", got, want)
		}
	})
}

func TestWordMotionUnloaded(t *testing.T) {
	m := &tableMeasurer{def: 10, height: 16}

	// Build a 40-line file large enough that jumping to line 31 leaves
	// earlier lines unloaded in the rasp.
	var lines []string
	for i := range 40 {
		switch i {
		case 27:
			lines = append(lines, "alpha beta gamma "+strings.Repeat("x", 20))
		case 28:
			lines = append(lines, "   indented word "+strings.Repeat("y", 20))
		default:
			lines = append(lines, "word1 word2 word3 "+strings.Repeat("z", 20))
		}
	}
	content := strings.Join(lines, "\n") + "\n"

	t.Run("wordleft at top of loaded window", func(t *testing.T) {
		s := newWordSession(t, m, image.Pt(500, 180), content, nil)
		// Jump to 1-based line 32 so centering in this 8-line window
		// places line 29 (index 28, "   indented word ...") at the top
		// with earlier lines unloaded.
		s.term.Command("32")
		s.settle()
		if got := string(s.fileWindow().Lines[0].Runes); !strings.HasPrefix(got, "   indented") {
			t.Fatalf("top line = %q, want leading-space line 28", got)
		}
		// Click at the start of line 28 (row 0) without triggering a
		// recenter.
		w := s.fileWindow()
		topPt := w.Text.Min.Add(image.Pt(1, 1))
		s.term.Mouse(topPt, keys.B1, 0, 2000)
		s.term.Mouse(topPt, 0, 0, 2010)
		s.settle()
		s.press("C-Right") // after "indented"
		s.press("C-Left")  // start of "indented" (still on line 28, no spurious scroll)
		if got := string(s.fileWindow().Lines[0].Runes); !strings.HasPrefix(got, "   indented") {
			t.Fatalf("wordleft to start of word scrolled unexpectedly: top = %q", got)
		}
		// Pressing wordleft across only leading spaces hits the unloaded
		// hole at l.origin and brings line 27 into view.
		s.press("C-Left")
		if got := string(s.fileWindow().Lines[0].Runes); !strings.HasPrefix(got, "alpha beta") {
			t.Fatalf("wordleft across leading spaces did not scroll line 27 in: top = %q", got)
		}
		// Now that line 27 is loaded, wordleft jumps to its last word.
		s.press("C-Left")
		s.term.Type("|")
		s.settle()
		if got := string(s.fileWindow().Lines[0].Runes); !strings.Contains(got, "gamma |"+strings.Repeat("x", 20)) {
			t.Errorf("line 27 = %q, expected marker before last word", got)
		}
	})

	t.Run("wordleft stops at top-line word start without scrolling", func(t *testing.T) {
		s := newWordSession(t, m, image.Pt(500, 180), content, nil)
		// Jump to 1-based line 31 so line 28 (index 27, "alpha beta ...")
		// is at the top with earlier lines unloaded.
		s.term.Command("31")
		s.settle()
		if got := string(s.fileWindow().Lines[0].Runes); !strings.HasPrefix(got, "alpha beta") {
			t.Fatalf("top line = %q, want line 27", got)
		}
		w := s.fileWindow()
		topPt := w.Text.Min.Add(image.Pt(1, 1))
		s.term.Mouse(topPt, keys.B1, 0, 2000)
		s.term.Mouse(topPt, 0, 0, 2010)
		s.settle()
		s.press("C-Right") // after "alpha"
		s.press("C-Left")  // start of "alpha" (l.origin): must not spuriously scroll
		if got := string(s.fileWindow().Lines[0].Runes); !strings.HasPrefix(got, "alpha beta") {
			t.Fatalf("wordleft to start of top-line word scrolled unexpectedly: top = %q", got)
		}
		// A second wordleft at l.origin brings line 26 into view.
		s.press("C-Left")
		if got := string(s.fileWindow().Lines[0].Runes); !strings.HasPrefix(got, "word1 word2") {
			t.Fatalf("wordleft at l.origin did not scroll line 26 in: top = %q", got)
		}
	})

	t.Run("wordright scrolls past bottom of loaded window", func(t *testing.T) {
		s := newWordSession(t, m, image.Pt(500, 140), content, nil)
		// Walk forward across > 25 words so we cross past the initial
		// 512-byte rasp load and scroll the window.
		for range 40 {
			s.press("C-Right")
		}
		s.term.Type("|")
		s.settle()
		got := writeAndRead(t, s)
		if !strings.Contains(got, "|") {
			t.Fatal("marker not inserted after repeated wordright")
		}
		// 40 words from offset 0 should be well past line 9 (4 words/line).
		before, _, _ := strings.Cut(got, "|")
		if nl := strings.Count(before, "\n"); nl < 9 {
			t.Errorf("after 40 wordrights, landed on line %d, want >= 9", nl)
		}
	})
}

func TestDelWordFwdEditing(t *testing.T) {
	m := &tableMeasurer{def: 10, height: 16}

	t.Run("words, spaces, punctuation, and newlines", func(t *testing.T) {
		s := newWordSession(t, m, image.Pt(500, 200), "foo_bar(baz)   \n\nnext line\n", nil)

		s.press("C-Delete") // deletes "foo_bar"
		if got, want := writeAndRead(t, s), "(baz)   \n\nnext line\n"; got != want {
			t.Fatalf("after 1st delwordfwd: %q, want %q", got, want)
		}
		s.press("C-Delete") // deletes "(baz"
		if got, want := writeAndRead(t, s), ")   \n\nnext line\n"; got != want {
			t.Fatalf("after 2nd delwordfwd: %q, want %q", got, want)
		}
		s.press("C-Delete") // deletes ")   " up to newline, stopping before \n
		if got, want := writeAndRead(t, s), "\n\nnext line\n"; got != want {
			t.Fatalf("after 3rd delwordfwd: %q, want %q", got, want)
		}
		s.press("C-Delete") // directly on \n: deletes just \n
		if got, want := writeAndRead(t, s), "\nnext line\n"; got != want {
			t.Fatalf("after 4th delwordfwd: %q, want %q", got, want)
		}
		s.press("C-Delete") // deletes second \n
		if got, want := writeAndRead(t, s), "next line\n"; got != want {
			t.Fatalf("after 5th delwordfwd: %q, want %q", got, want)
		}
		// Undo restores the last deletion.
		s.press("C-z")
		if got, want := writeAndRead(t, s), "\nnext line\n"; got != want {
			t.Fatalf("after undo: %q, want %q", got, want)
		}
	})

	t.Run("deletes only selection and keeps it in snarf buffer", func(t *testing.T) {
		s := newWordSession(t, m, image.Pt(500, 200), "hello world again\n", nil)
		// Put "hello" on both the snarf buffer and the system clipboard
		// so the terminal considers the clipboard in sync.
		s.term.Command("/hello/")
		s.settle()
		s.press("C-c")
		if got := string(s.clip); got != "hello" {
			t.Fatalf("clipboard after C-c = %q, want %q", got, "hello")
		}

		s.term.Command("/world/")
		s.settle()
		s.press("C-Delete")
		if got, want := writeAndRead(t, s), "hello  again\n"; got != want {
			t.Fatalf("after delwordfwd over selection: %q, want %q", got, want)
		}
		// System clipboard was not overwritten, and pasting puts back
		// the deleted selection from sam's snarf buffer.
		if got := string(s.clip); got != "hello" {
			t.Errorf("system clipboard changed to %q, want %q", got, "hello")
		}
		s.press("C-v")
		if got, want := writeAndRead(t, s), "hello world again\n"; got != want {
			t.Fatalf("after paste: %q, want %q", got, want)
		}
	})

	t.Run("flushes buffered typing and preserves Escape range", func(t *testing.T) {
		s := newWordSession(t, m, image.Pt(500, 200), "hello world\n", nil)
		s.term.Type("new ")
		s.press("C-Delete") // deletes "hello"
		s.press("Escape")
		s.checkSelected("new ")
		if got, want := writeAndRead(t, s), "new  world\n"; got != want {
			t.Fatalf("after type + delwordfwd: %q, want %q", got, want)
		}
	})

	t.Run("works in command window", func(t *testing.T) {
		s := newWordSession(t, m, image.Pt(500, 300), "hello world\n", nil)
		s.press("C-k")
		s.term.Type(",s/world/earth extra")
		s.settle()
		s.press("C-Left")   // before "extra"
		s.press("C-Delete") // deletes "extra"
		s.press("C-Left")   // before "earth"
		s.press("C-Right")  // after "earth"
		s.press("C-Delete") // deletes trailing " "
		s.term.Type("/\n")
		s.settle()
		s.press("C-k")
		if got, want := string(s.fileWindow().Lines[0].Runes), "hello earth\n"; got != want {
			t.Errorf("file line = %q, want %q", got, want)
		}
	})

	t.Run("mouse-target chord respects selection", func(t *testing.T) {
		tab := wordKeysTable()
		tab.BindChord(keys.Chord{
			Mods:   keys.Alt,
			From:   keys.B2,
			To:     0,
			Action: keys.Action{Command: keys.DelWordFwd},
			Target: keys.Mouse,
		})
		s := newWordSession(t, m, image.Pt(500, 200), "hello world again\n", tab)
		s.term.Command("/world/")
		s.settle()
		// Move keyboard focus to the command window while leaving
		// "world" selected in the file window.
		s.press("C-k")
		w := s.fileWindow()
		pt := w.Text.Min.Add(image.Pt(5, 5))
		s.term.Mouse(pt, keys.B2, keys.Alt, 2000)
		s.term.Mouse(pt, 0, keys.Alt, 2010)
		s.settle()
		if got, want := writeAndRead(t, s), "hello  again\n"; got != want {
			t.Fatalf("after mouse-targeted delwordfwd over selection: %q, want %q", got, want)
		}
		// Run again with no selection to delete " again".
		s.term.Mouse(pt, keys.B2, keys.Alt, 2100)
		s.term.Mouse(pt, 0, keys.Alt, 2110)
		s.settle()
		if got, want := writeAndRead(t, s), "hello \n"; got != want {
			t.Fatalf("after mouse-targeted delwordfwd: %q, want %q", got, want)
		}
	})

	t.Run("grapheme clusters stay intact", func(t *testing.T) {
		cm := &tableMeasurer{
			cwidths: map[string]int{
				"e\u0301": 10,
				" \u0301": 10,
				"👨‍👩‍👧‍👦": 20,
			},
			def:    10,
			height: 16,
		}
		s := newWordSession(t, cm, image.Pt(500, 200), "cafe\u0301 \u0301a👨‍👩‍👧‍👦b end\n", nil)
		s.press("C-Right")  // after cafe\u0301
		s.press("C-Delete") // deletes " \u0301a👨‍👩‍👧‍👦b"
		if got, want := writeAndRead(t, s), "cafe\u0301 end\n"; got != want {
			t.Errorf("after cluster wordright + delwordfwd: %q, want %q", got, want)
		}
		s.press("C-Left") // start of cafe\u0301
		s.press("C-Delete")
		if got, want := writeAndRead(t, s), " end\n"; got != want {
			t.Errorf("after cluster wordleft + delwordfwd: %q, want %q", got, want)
		}
	})
}
