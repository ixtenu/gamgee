//go:build !nogui

package gui

import (
	"image"
	"os"
	"testing"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/text"
	"golang.org/x/image/math/fixed"

	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/term"
)

// TestUpDownFont verifies that Up and Down keep the cursor aligned horizontally
// when driven with real Gio fonts, both proportional and monospaced.
func TestUpDownFont(t *testing.T) {
	shaper := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection()))

	t.Run("proportional", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		content := "iiiiiiiiii\nWWWWWWWWWW\n"
		if err := os.WriteFile("f.txt", []byte(content), 0o666); err != nil {
			t.Fatal(err)
		}
		f := NewFont(shaper, font.Font{Typeface: "Go"}, fixed.I(16))
		advI, advW := f.Advance([]rune{'i'}), f.Advance([]rune{'W'})
		if advI >= advW {
			t.Fatalf("expected proportional font, got Advance('i')=%d Advance('W')=%d", advI, advW)
		}
		s := newSession(t, f, image.Pt(640, 400), "f.txt")
		s.term.Command("b f.txt")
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
		press := func(name string) {
			t.Helper()
			k, err := keys.ParseKey(name)
			if err != nil {
				t.Fatal(err)
			}
			if !s.term.Key(k) {
				t.Fatalf("unbound key %q", name)
			}
			s.settle()
		}

		w := fileWin()
		s.mouse(w.Text.Min.X+1, w.Text.Min.Y+1, keys.B1)
		s.mouse(w.Text.Min.X+1, w.Text.Min.Y+1, 0)

		// Move to the end of "iiiiiiiiii" and press Down onto
		// "WWWWWWWWWW".
		press("End")
		x0 := fileWin().TickAt.X
		press("Down")
		x1 := fileWin().TickAt.X
		diff := x1 - x0
		if diff < 0 {
			diff = -diff
		}
		if maxDiff := advW / 2; diff > maxDiff {
			t.Errorf("Down drifted horizontally from x=%d to x=%d (diff=%d, want <= %d)", x0, x1, diff, maxDiff)
		}

		// Up returns to the exact starting position.
		press("Up")
		if got := fileWin().TickAt.X; got != x0 {
			t.Errorf("Up returned to x=%d, want %d", got, x0)
		}
	})

	t.Run("monospace tabs", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		content := "    ab\n\tab\n"
		if err := os.WriteFile("f.txt", []byte(content), 0o666); err != nil {
			t.Fatal(err)
		}
		f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))
		s := newSession(t, f, image.Pt(640, 400), "f.txt")
		s.term.Command("b f.txt")
		s.settle()
		s.term.Command("o tab=4")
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
		press := func(name string) {
			t.Helper()
			k, err := keys.ParseKey(name)
			if err != nil {
				t.Fatal(err)
			}
			if !s.term.Key(k) {
				t.Fatalf("unbound key %q", name)
			}
			s.settle()
		}

		w := fileWin()
		s.mouse(w.Text.Min.X+1, w.Text.Min.Y+1, keys.B1)
		s.mouse(w.Text.Min.X+1, w.Text.Min.Y+1, 0)

		press("End")
		x0 := fileWin().TickAt.X
		press("Down")
		if got := fileWin().TickAt.X; got != x0 {
			t.Errorf("Down across tab landed at x=%d, want %d", got, x0)
		}
		press("Up")
		if got := fileWin().TickAt.X; got != x0 {
			t.Errorf("Up across spaces landed at x=%d, want %d", got, x0)
		}
	})
}
