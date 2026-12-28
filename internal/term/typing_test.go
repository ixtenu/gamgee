package term_test

import (
	"image"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/cells"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/term"
)

func newTypingSession(t *testing.T, size image.Point, content string) *session {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
	s := &session{t: t, size: size, msec: 1000, future: time.Now()}
	s.start([]string{"f.txt"})
	t.Cleanup(s.stop)
	s.term.Command("b f.txt")
	s.settle()
	for _, w := range s.term.Scene().Windows {
		if !w.Command {
			s.mouse(w.Text.Min, keys.B1)
			s.mouse(w.Text.Min, 0)
			return s
		}
	}
	t.Fatal("no file window opened")
	return s
}

func fileFirstLine(t *testing.T, sc *term.Scene) string {
	t.Helper()
	for _, w := range sc.Windows {
		if !w.Command {
			if len(w.Lines) == 0 {
				return ""
			}
			return string(w.Lines[0].Runes)
		}
	}
	t.Fatal("no file window in scene")
	return ""
}

func cmdLastLine(t *testing.T, sc *term.Scene) string {
	t.Helper()
	for _, w := range sc.Windows {
		if w.Command {
			if len(w.Lines) == 0 {
				return ""
			}
			return string(w.Lines[len(w.Lines)-1].Runes)
		}
	}
	t.Fatal("no command window in scene")
	return ""
}

func TestReplaceSelectionDirty(t *testing.T) {
	t.Run("single character in dirty file", func(t *testing.T) {
		s := newTypingSession(t, image.Pt(40, 12), "hello world\n")

		// Make the file dirty and flush to the host so Tcut will not
		// elicit Hdirty.
		s.term.Type("!")
		s.term.Key(keys.Key{Name: "Escape"})
		s.settle()
		if got := fileFirstLine(t, s.term.Scene()); got != "!hello world\n" {
			t.Fatalf("after setup: %q", got)
		}

		// Replace the selection "!" with a single character "X".  It
		// must show up immediately, without waiting for the host or
		// another event.
		s.term.Type("X")
		if s.term.Busy() {
			t.Error("terminal busy right after replacing selection")
		}
		if got, want := fileFirstLine(t, s.term.Scene()), "Xhello world\n"; got != want {
			t.Fatalf("right after Type(\"X\"): got %q, want %q", got, want)
		}
		s.settle()
		if s.term.Busy() {
			t.Error("terminal still busy after settle")
		}
		if got, want := fileFirstLine(t, s.term.Scene()), "Xhello world\n"; got != want {
			t.Fatalf("after settle: got %q, want %q", got, want)
		}

		// Save and check the host received both the cut and the typed
		// character.
		s.term.Key(keys.Key{Mods: keys.Ctrl, Name: "S"})
		s.settle()
		data, err := os.ReadFile("f.txt")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := string(data), "Xhello world\n"; got != want {
			t.Errorf("saved file = %q, want %q", got, want)
		}
	})

	t.Run("tab over selection in dirty file", func(t *testing.T) {
		s := newTypingSession(t, image.Pt(40, 12), "hello world\n")
		s.term.Command("o tab=4 expand")
		s.settle()

		// Dirty the file and leave "ab" selected at column 0.
		s.term.Type("ab")
		s.term.Key(keys.Key{Name: "Escape"})
		s.settle()

		s.term.Key(keys.Key{Name: "Tab"})
		s.settle()
		if s.term.Busy() {
			t.Error("terminal still busy after Tab over selection")
		}
		if got, want := fileFirstLine(t, s.term.Scene()), "    hello world\n"; got != want {
			t.Fatalf("after Tab: got %q, want %q", got, want)
		}
	})

	t.Run("single character in command window", func(t *testing.T) {
		s := newTypingSession(t, image.Pt(40, 20), "hello\n")

		// Jump to the command window, type "abc", select "c", and
		// replace it with "Z".  The command window never receives
		// Hdirty.
		s.term.Key(keys.Key{Mods: keys.Ctrl, Name: "K"})
		s.settle()
		s.term.Type("abc")
		s.term.Key(keys.Key{Mods: keys.Shift, Name: "Left"})
		s.settle()

		s.term.Type("Z")
		if s.term.Busy() {
			t.Error("terminal busy right after replacing selection in command window")
		}
		if got, want := cmdLastLine(t, s.term.Scene()), "abZ"; got != want {
			t.Fatalf("command window last line = %q, want %q", got, want)
		}
		s.settle()
		if got, want := cmdLastLine(t, s.term.Scene()), "abZ"; got != want {
			t.Fatalf("after settle, command window last line = %q, want %q", got, want)
		}
	})

	t.Run("large selection uncovering unloaded text", func(t *testing.T) {
		var b strings.Builder
		for i := range 40 {
			// 50 bytes per line so 20 lines (1000 bytes) span past
			// the initial 512-byte TBLOCKSIZE load.
			b.WriteString(strings.Repeat(string(rune('a'+i%26)), 49))
			b.WriteByte('\n')
		}
		s := newTypingSession(t, image.Pt(60, 12), b.String())

		// Make the file dirty.
		s.term.Type("!")
		s.term.Key(keys.Key{Name: "Left"})
		s.settle()

		// Select lines 1..20 (covering the entire loaded prefix and
		// into the unloaded hole), then replace with a single "Z".
		// Cutting uncovers unloaded text, so "Z" must wait for the
		// host's Hdata/Hcheck before being inserted.
		s.term.Command("1,20")
		s.settle()
		s.term.Type("Z")
		if !s.term.Busy() {
			t.Error("expected terminal to wait while hcheck loads uncovered text")
		}
		s.settle()
		if s.term.Busy() {
			t.Error("terminal still busy after replacing large selection")
		}
		// Line 21 (index 20) begins with 'a'+20 = 'u'.
		wantLine := "Z" + strings.Repeat("u", 49) + "\n"
		if got := fileFirstLine(t, s.term.Scene()); got != wantLine {
			t.Fatalf("first line = %q, want %q\n%s", got, wantLine, cells.Render(s.term.Scene()).String())
		}

		s.term.Key(keys.Key{Mods: keys.Ctrl, Name: "S"})
		s.settle()
		data, err := os.ReadFile("f.txt")
		if err != nil {
			t.Fatal(err)
		}
		wantFile := "Z" + b.String()[20*50:]
		if string(data) != wantFile {
			t.Errorf("saved file len=%d, want len=%d", len(data), len(wantFile))
		}
	})
}

// TestLocalDeleteUncoveringHole checks that deleting buffered typing locally
// (via C-w or Backspace) updates typestart/typeend before hcheck runs, so that
// uncovering an unloaded rasp hole at the bottom of the window does not flush
// stale text to the host and desynchronize the rasp.
func TestLocalDeleteUncoveringHole(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 40; i++ {
		// 32 bytes per line: 16 lines fill exactly TBLOCKSIZE (512 bytes).
		b.WriteString(strings.Repeat(string(rune('a'+(i-1)%26)), 31))
		b.WriteByte('\n')
	}
	want := b.String()
	// File window starts with 16 text rows (showing lines 1..16 = 512 bytes;
	// lines 17..40 remain unloaded in the rasp).
	s := newTypingSession(t, image.Pt(36, 22), want)

	// Type a single word wide enough to wrap line 1 onto a second row
	// without flushing (< 100 runes, no newline), then grow the window by
	// one row so line 16 sits at the bottom and the unloaded hole at 512 is
	// still just out of view.
	word := strings.Repeat("Z", 34)
	s.term.Type(word)
	s.settle()
	s.term.Resize(image.Rect(0, 0, 36, 23))
	s.settle()

	// Deleting the typed word locally unwraps line 1 and pulls the unloaded
	// hole at offset 512 into view during hcheck.
	s.term.Key(keys.Key{Mods: keys.Ctrl, Name: "W"})
	s.settle()
	if msg := s.term.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}

	s.term.Command("w")
	s.settle()
	data, err := os.ReadFile("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Errorf("saved file corrupted after local C-w: len=%d (want %d), prefix=%q",
			len(data), len(want), string(data[:min(len(data), 80)]))
	}
}

// TestLongCommand checks that Command (used by -B/-E, open, and send bindings)
// splits commands longer than DATASIZE across multiple Ttype messages rather
// than panicking in outsend, preserves multi-line commands, and stays unlocked
// even when a command exceeds the host's command-line buffer.
func TestLongCommand(t *testing.T) {
	t.Run("multibyte single line exceeding DATASIZE", func(t *testing.T) {
		s := newTypingSession(t, image.Pt(60, 20), "hello\n")
		// 1000 runes (within core's BLOCKSIZE=2048), 3000 UTF-8 bytes
		// (exceeding DATASIZE=2078).
		payload := strings.Repeat("世", 1000)
		s.term.Command(",c/" + payload + "/")
		s.settle()
		if msg := s.term.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
		s.term.Command("w")
		s.settle()
		data, err := os.ReadFile("f.txt")
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != payload {
			t.Fatalf("saved file len=%d, want %d", len(data), len(payload))
		}
	})

	t.Run("multibyte multi-line command exceeding DATASIZE", func(t *testing.T) {
		s := newTypingSession(t, image.Pt(60, 20), "old\n")
		// Put a newline right at the chunk boundary so splitting naively
		// on bytes would prematurely execute an incomplete c command.
		line := strings.Repeat("世", 688) + "\n" + strings.Repeat("界", 200) + "\n"
		s.term.Command(",c\n" + line + ".")
		s.settle()
		if msg := s.term.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
		s.term.Command("w")
		s.settle()
		data, err := os.ReadFile("f.txt")
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != line {
			t.Fatalf("saved file len=%d, want %d", len(data), len(line))
		}
	})

	t.Run("oversized ASCII and consecutive newlines stay unlocked", func(t *testing.T) {
		s := newTypingSession(t, image.Pt(60, 20), "hello\n")
		// Exceeds both DATASIZE and core's BLOCKSIZE: host reports an
		// error rather than crashing, and subsequent commands still run.
		s.term.Command(",c/" + strings.Repeat("a", 3000) + "/")
		s.settle()
		s.term.Command(strings.Repeat("\n", 2500))
		s.settle()
		if s.term.Busy() {
			t.Fatal("terminal stayed busy after oversized commands")
		}
		s.term.Command(",c/ok\\n/")
		s.term.Command("w")
		s.settle()
		if msg := s.term.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
		data, err := os.ReadFile("f.txt")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := string(data), "ok\n"; got != want {
			t.Fatalf("saved file = %q, want %q", got, want)
		}
	})
}

// TestTypeIgnoresNUL checks that NUL runes in Type, IMECommit, or Command do
// not truncate the wire-level NUL-terminated Ttype message and desynchronize
// the terminal and host rasps.
func TestTypeIgnoresNUL(t *testing.T) {
	s := newTypingSession(t, image.Pt(60, 20), "end\n")
	s.term.Type("a\x00b")
	s.term.IMECommit(0, 0, "c\x00d")
	s.term.Command("1p\x00")
	s.settle()
	if msg := s.term.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}
	s.term.Command("w")
	s.settle()
	data, err := os.ReadFile("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "abcdend\n"; got != want {
		t.Fatalf("saved file = %q, want %q", got, want)
	}
}

// TestExpandTabWideChars verifies that Tab with expand enabled advances to the
// next visual tab stop after double-width characters on cell and monospace
// measurers, matching where a literal tab places following text.
func TestExpandTabWideChars(t *testing.T) {
	cases := []struct {
		name     string
		measurer *updownSession
	}{
		{name: "wide_cell", measurer: newUpdownSession(t, cells.WideMeasurer{}, "漢z\n漢az\n漢abz\n漢漢z\n", "o tab=4 expand")},
		{name: "mono_px", measurer: newUpdownSession(t, &tableMeasurer{widths: map[rune]int{'漢': 20}, def: 10, height: 16, scale: 1}, "漢z\n漢az\n漢abz\n漢漢z\n", "o tab=4 expand")},
	}
	wantLines := []string{"漢  z", "漢a z", "漢ab    z", "漢漢    z"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.measurer
			// Line 0: 漢|z -> 2 spaces
			s.press("Right")
			s.press("Tab")
			// Line 1: 漢a|z -> 1 space
			s.press("Down")
			s.press("Home")
			s.press("Right")
			s.press("Right")
			s.press("Tab")
			// Line 2: 漢ab|z -> 4 spaces (already at stop 4)
			s.press("Down")
			s.press("Home")
			s.press("Right")
			s.press("Right")
			s.press("Right")
			s.press("Tab")
			// Line 3: 漢漢|z -> 4 spaces (already at stop 4)
			s.press("Down")
			s.press("Home")
			s.press("Right")
			s.press("Right")
			s.press("Tab")

			w := s.fileWindow()
			for i, want := range wantLines {
				if i >= len(w.Lines) {
					t.Fatalf("line %d missing (only %d lines)", i, len(w.Lines))
				}
				got := strings.TrimSuffix(string(w.Lines[i].Runes), "\n")
				if got != want {
					t.Errorf("line %d = %q, want %q", i, got, want)
				}
			}
		})
	}
}

func TestEscapeSyncsDotAndCtlwCombiningCluster(t *testing.T) {
	// 1. Escape selects newly typed text and syncs dot with the host so an
	// immediately following sam command operates on that selection.
	s := newTypingSession(t, image.Pt(60, 20), "world\n")
	s.term.Type("hello ")
	s.term.Key(keys.Key{Name: "Escape"})
	s.settle()
	s.term.Command("c/HI /")
	s.settle()
	if got := fileFirstLine(t, s.term.Scene()); got != "HI world\n" {
		t.Errorf("after Escape + c/HI /: first line = %q, want %q", got, "HI world\n")
	}

	// 2. C-w over a combining mark deletes the whole word cluster rather
	// than splitting the combining mark from its base letter.
	s2 := newTypingSession(t, image.Pt(60, 20), "a e\u0301\n")
	s2.term.Key(keys.Key{Name: "End"})
	s2.term.Key(keys.Key{Mods: keys.Ctrl, Name: "W"})
	s2.settle()
	if got := fileFirstLine(t, s2.term.Scene()); got != "a \n" {
		t.Errorf("after C-w on combining cluster: first line = %q, want %q", got, "a \n")
	}
}

func TestDelWordAndDelBolDeleteActiveSelection(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  keys.Key
	}{
		{"DelWord", keys.Key{Mods: keys.Ctrl, Name: "W"}},
		{"DelBol", keys.Key{Mods: keys.Ctrl, Name: "U"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTypingSession(t, image.Pt(60, 20), "alpha beta gamma\n")
			s.term.Command("/beta/")
			s.settle()
			s.term.Key(tc.key)
			s.settle()
			if got := fileFirstLine(t, s.term.Scene()); got != "alpha  gamma\n" {
				t.Errorf("%s with \"beta\" selected: line = %q, want %q", tc.name, got, "alpha  gamma\n")
			}
		})
	}
}
