package term_test

import (
	"image"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/cells"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/frontend"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/term"
)

func TestInterruptBusyCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh commands")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("notes.txt", []byte("original line\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	tab := keys.Default()
	ag, _ := keys.ParseKey("A-g")
	tab.Bind(ag, keys.Action{Command: keys.Interrupt})
	tab.BindChord(keys.Chord{
		From:   keys.B2,
		To:     keys.B2 | keys.B1,
		Action: keys.Action{Command: keys.Interrupt},
	})

	bridge := frontend.New(nil)
	tm := term.New(term.Config{
		Measurer:  cells.Measurer{},
		Metrics:   term.CellMetrics,
		Screen:    image.Rect(0, 0, 80, 48),
		Send:      bridge.Link.Send,
		Keys:      tab,
		Interrupt: bridge.Interrupt,
	})
	bridge.StartHost(core.Config{Files: []string{"notes.txt"}}, os.Stderr)
	t.Cleanup(func() {
		bridge.StopHost(os.Stderr)
		<-bridge.HostDone()
	})

	settle := func() {
		t.Helper()
		for {
			bridge.Link.WaitIdle()
			if busy, _ := bridge.Serve(tm); !busy {
				break
			}
		}
	}
	waitFile := func(name string) {
		t.Helper()
		p := filepath.Join(dir, name)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			bridge.Serve(tm)
			if _, err := os.Stat(p); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", name)
	}
	cmdText := func() string {
		var b strings.Builder
		for _, w := range tm.Scene().Windows {
			if w.Command {
				for _, l := range w.Lines {
					b.WriteString(string(l.Runes))
				}
			}
		}
		return b.String()
	}

	settle()
	tm.Command("b notes.txt")
	settle()

	// 1. Control-C (keys.Snarf) interrupts a busy ! command even when text
	// is selected in a file window, and discards typeahead queued while
	// busy.
	for _, w := range tm.Scene().Windows {
		if !w.Command {
			tm.Mouse(w.Text.Min, keys.B1, 0, 1000)
			tm.Mouse(w.Text.Min, 0, 0, 1010)
			break
		}
	}
	tm.Key(keys.Key{Mods: keys.Shift, Name: "Right"})
	tm.Key(keys.Key{Mods: keys.Shift, Name: "Right"})
	settle()

	tm.RunCommand("!sh -c 'touch ready1; sleep 30'")
	waitFile("ready1")
	if !tm.Busy() {
		t.Fatal("expected terminal to be busy during shell command")
	}
	// Queue a typeahead quit while hung; interrupting must discard it.
	tm.Type("q\n")
	if !tm.Key(keys.Key{Mods: keys.Ctrl, Name: "C"}) {
		t.Fatal("C-c not handled")
	}
	settle()
	if tm.Exiting() {
		t.Fatal("typeahead quit ran after interrupt")
	}
	if !strings.Contains(cmdText(), "?interrupt") {
		t.Fatalf("command window missing ?interrupt:\n%s", cmdText())
	}

	// A subsequent command must not see a stale interrupt.
	tm.Command("!echo AFTER_C")
	settle()
	if !strings.Contains(cmdText(), "AFTER_C") {
		t.Fatalf("subsequent command did not run cleanly:\n%s", cmdText())
	}

	// 2. Explicit keys.Interrupt binding aborts a busy | command and rolls
	// back uncommitted edits to the file buffer.
	tm.Command(",|sh -c 'echo partial; touch ready2; sleep 30'")
	waitFile("ready2")
	if !tm.Key(ag) {
		t.Fatal("A-g not handled")
	}
	settle()
	if first := fileFirstLine(t, tm.Scene()); first != "original line\n" {
		t.Errorf("after interrupted pipe, first line = %q, want %q", first, "original line\n")
	}
	tm.Command("P")
	settle()
	if !strings.Contains(cmdText(), " +. notes.txt") || strings.Contains(cmdText(), "'+. notes.txt") {
		t.Errorf("notes.txt unexpectedly marked modified after interrupted pipe:\n%s", cmdText())
	}

	// 3. A mouse chord bound to keys.Interrupt interrupts a busy command.
	tm.RunCommand("!sh -c 'touch ready3; sleep 30'")
	waitFile("ready3")
	pt := tm.Scene().Windows[0].Text.Min
	tm.Mouse(pt, keys.B2, 0, 2000)
	tm.Mouse(pt, keys.B2|keys.B1, 0, 2010)
	tm.Mouse(pt, 0, 0, 2020)
	settle()
	if !strings.HasSuffix(strings.TrimSpace(cmdText()), "?interrupt") {
		t.Errorf("chord interrupt missing ?interrupt at end of command window:\n%s", cmdText())
	}

	// 4. Calling Bridge.Interrupt when idle must not poison the next
	// command.
	bridge.Interrupt()
	tm.Command("!echo STILL_OK")
	settle()
	if !strings.Contains(cmdText(), "STILL_OK") {
		t.Fatalf("idle Interrupt poisoned subsequent command:\n%s", cmdText())
	}
	if msg := tm.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}
}
