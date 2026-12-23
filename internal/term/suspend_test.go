package term_test

import (
	"image"
	"os"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/keys"
)

func TestSuspendCommand(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("hello world\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	tab := keys.Default()
	az, _ := keys.ParseKey("A-z")
	tab.Bind(az, keys.Action{Command: keys.Suspend})
	tab.BindChord(keys.Chord{
		From:   keys.B2,
		To:     keys.B2 | keys.B1,
		Action: keys.Action{Command: keys.Suspend},
	})

	var suspends int
	s := &session{
		t:         t,
		size:      image.Pt(40, 12),
		msec:      1000,
		future:    time.Now(),
		keys:      tab,
		onSuspend: func() { suspends++ },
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

	// Key binding invokes Config.Suspend, flushes buffered typing to the
	// host, and preserves the Escape selection for text typed before and
	// after suspending.
	s.term.Type("ab")
	if !s.term.Key(az) {
		t.Fatal("A-z was not bound")
	}
	if suspends != 1 {
		t.Fatalf("suspends = %d, want 1", suspends)
	}
	// The host should already receive "ab" from the flush without waiting
	// for a newline.
	s.settle()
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

	// A chord bound to suspend also invokes Config.Suspend.
	pt := s.term.Scene().Windows[0].Text.Min
	s.mouse(pt, keys.B2)
	s.mouse(pt, keys.B2|keys.B1)
	s.mouse(pt, 0)
	if suspends != 2 {
		t.Fatalf("after chord, suspends = %d, want 2", suspends)
	}

	// Suspend runs immediately even while the host is busy (locked).
	s.term.RunCommand("f") // locks host until settle() delivers Hunlock
	if !s.term.Busy() {
		t.Fatal("expected terminal to be busy before settling host command")
	}
	if !s.term.Key(az) {
		t.Fatal("A-z was not bound while busy")
	}
	if suspends != 3 {
		t.Fatalf("while busy, suspends = %d, want 3", suspends)
	}
	s.settle()
	if msg := s.term.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}
}

func TestSuspendNilCallback(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("hello\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	tab := keys.Default()
	az, _ := keys.ParseKey("A-z")
	tab.Bind(az, keys.Action{Command: keys.Suspend})

	s := &session{
		t:      t,
		size:   image.Pt(40, 12),
		msec:   1000,
		future: time.Now(),
		keys:   tab,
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

	// With Config.Suspend == nil (GUI mode), the key is consumed as a no-op
	// and does not disturb typing or Escape selection.
	s.term.Type("hi ")
	if !s.term.Key(az) {
		t.Fatal("A-z was not bound")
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
