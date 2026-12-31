package term_test

import (
	"image"
	"os"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/term"
)

func TestRedrawCommand(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	for _, name := range []string{"f.txt", "cand-a.txt", "cand-b.txt"} {
		if err := os.WriteFile(name, []byte("hello world\n"), 0o666); err != nil {
			t.Fatal(err)
		}
	}

	tab := keys.Default()
	cl, _ := keys.ParseKey("C-l")
	cf, _ := keys.ParseKey("C-f")
	tab.BindChord(keys.Chord{
		From:   keys.B2,
		To:     keys.B2 | keys.B1,
		Action: keys.Action{Command: keys.Redraw},
	})

	var redraws int
	s := &session{
		t:        t,
		size:     image.Pt(50, 20),
		msec:     1000,
		future:   time.Now(),
		keys:     tab,
		onRedraw: func() { redraws++ },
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

	// Default C-l invokes Config.Redraw without flushing buffered typing,
	// sending protocol messages, or breaking the Escape selection for text
	// typed before and after it.
	s.term.Type("ab")
	s.trace = true
	s.out.Reset()
	if !s.term.Key(cl) {
		t.Fatal("C-l was not bound")
	}
	s.trace = false
	if s.out.Len() != 0 {
		t.Fatalf("C-l sent unexpected protocol messages:\n%s", s.out.String())
	}
	if redraws != 1 {
		t.Fatalf("redraws = %d, want 1", redraws)
	}
	s.term.Type("cd")
	s.term.Key(keys.Key{Name: "Escape"})
	s.settle()
	if first := fileFirstLine(t, s.term.Scene()); first != "abcdhello world\n" {
		t.Errorf("first line = %q, want %q", first, "abcdhello world\n")
	}
	s.term.Key(keys.Key{Mods: keys.Ctrl, Name: "X"})
	s.settle()
	if first := fileFirstLine(t, s.term.Scene()); first != "hello world\n" {
		t.Errorf("after cutting Escape selection, first line = %q, want %q", first, "hello world\n")
	}

	// Redraw does not dismiss an open completion popup.
	s.term.Key(keys.Key{Mods: keys.Ctrl, Name: "K"}) // to command window
	s.settle()
	s.term.Type("B cand-")
	s.settle()
	s.term.Key(cf)
	s.settle()
	if sc := s.term.Scene(); sc.Menu == nil || !sc.Menu.Popup {
		t.Fatal("expected completion popup before redraw")
	}
	if !s.term.Key(cl) {
		t.Fatal("C-l was not bound with completion popup open")
	}
	if redraws != 2 {
		t.Fatalf("with popup open, redraws = %d, want 2", redraws)
	}
	if sc := s.term.Scene(); sc.Menu == nil || !sc.Menu.Popup {
		t.Fatal("C-l dismissed completion popup")
	}
	s.term.Key(keys.Key{Mods: keys.Ctrl, Name: "U"}) // clear typed command and popup
	s.settle()

	// Redraw works during keyboard menu, pick, and sweep modes without
	// closing or disturbing the active mode.
	s.term.Key(keys.Key{Name: "F3"})
	if s.term.Scene().Menu == nil {
		t.Fatal("F3 did not open menu")
	}
	if !s.term.Key(cl) {
		t.Fatal("C-l was not bound in keyboard menu")
	}
	if redraws != 3 {
		t.Fatalf("in menu, redraws = %d, want 3", redraws)
	}
	if s.term.Scene().Menu == nil {
		t.Fatal("C-l closed keyboard menu")
	}
	// Choose "resize" (index 2: new, zerox, resize) -> pick mode.
	s.term.Key(keys.Key{Name: "Home"})
	s.term.Key(keys.Key{Name: "Down"})
	s.term.Key(keys.Key{Name: "Down"})
	s.term.Key(keys.Key{Name: "Return"})
	if s.term.Scene().Cursor != term.CursorPick {
		t.Fatalf("cursor = %v, want CursorPick", s.term.Scene().Cursor)
	}
	if !s.term.Key(cl) {
		t.Fatal("C-l was not bound in pick mode")
	}
	if redraws != 4 {
		t.Fatalf("in pick mode, redraws = %d, want 4", redraws)
	}
	if s.term.Scene().Cursor != term.CursorPick {
		t.Fatalf("C-l exited pick mode: cursor = %v", s.term.Scene().Cursor)
	}
	// Confirm pick -> sweep mode.
	s.term.Key(keys.Key{Name: "Return"})
	if s.term.Scene().Cursor != term.CursorSweep {
		t.Fatalf("cursor = %v, want CursorSweep", s.term.Scene().Cursor)
	}
	if !s.term.Key(cl) {
		t.Fatal("C-l was not bound in sweep mode")
	}
	if redraws != 5 {
		t.Fatalf("in sweep mode, redraws = %d, want 5", redraws)
	}
	if s.term.Scene().Cursor != term.CursorSweep {
		t.Fatalf("C-l exited sweep mode: cursor = %v", s.term.Scene().Cursor)
	}
	s.term.Key(keys.Key{Name: "Escape"})
	if s.term.Scene().Cursor != term.CursorArrow {
		t.Fatalf("Escape did not exit sweep mode: cursor = %v", s.term.Scene().Cursor)
	}

	// A chord bound to redraw also invokes Config.Redraw.
	pt := s.term.Scene().Windows[0].Text.Min
	s.mouse(pt, keys.B2)
	s.mouse(pt, keys.B2|keys.B1)
	s.mouse(pt, 0)
	if redraws != 6 {
		t.Fatalf("after chord, redraws = %d, want 6", redraws)
	}

	// Redraw runs immediately even while the host is busy (locked).
	s.term.RunCommand("f") // locks host until settle() delivers Hunlock
	if !s.term.Busy() {
		t.Fatal("expected terminal to be busy before settling host command")
	}
	if !s.term.Key(cl) {
		t.Fatal("C-l was not bound while busy")
	}
	if redraws != 7 {
		t.Fatalf("while busy, redraws = %d, want 7", redraws)
	}
	s.settle()
	if msg := s.term.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}
}

func TestRedrawNilCallback(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("hello\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	cl, _ := keys.ParseKey("C-l")
	s := &session{
		t:      t,
		size:   image.Pt(40, 12),
		msec:   1000,
		future: time.Now(),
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

	// With Config.Redraw == nil (GUI mode), C-l is consumed as a no-op and
	// does not disturb typing or Escape selection.
	s.term.Type("hi ")
	if !s.term.Key(cl) {
		t.Fatal("C-l was not bound")
	}
	s.term.Type("there ")
	s.term.Key(keys.Key{Name: "Escape"})
	s.settle()
	if first := fileFirstLine(t, s.term.Scene()); first != "hi there hello\n" {
		t.Errorf("first line = %q, want %q", first, "hi there hello\n")
	}
	if msg := s.term.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}
}
