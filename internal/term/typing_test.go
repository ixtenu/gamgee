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
