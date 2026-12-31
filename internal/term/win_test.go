//go:build unix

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
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/term"
)

type termWinSession struct {
	t      *testing.T
	link   *link.Link
	term   *term.Term
	done   chan string
	dir    string
	msec   uint32
	opened []struct{ text, file string }
}

func newTermWinSession(t *testing.T) *termWinSession {
	t.Helper()
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("HISTFILE", "")
	t.Setenv("ENV", "")
	t.Setenv("PS1", "$ ")
	s := &termWinSession{
		t:    t,
		link: link.New(nil),
		done: make(chan string, 1),
		dir:  dir,
		msec: 1000,
	}
	s.term = term.New(term.Config{
		Measurer: cells.Measurer{},
		Metrics:  term.CellMetrics,
		Screen:   image.Rect(0, 0, 70, 20),
		Send:     s.link.Send,
		Open: func(text, file string) {
			s.opened = append(s.opened, struct{ text, file string }{text, file})
		},
	})
	go func() {
		status := core.Run(core.Config{
			Shell:    "/bin/sh",
			WinShell: "/bin/sh",
		}, s.link.Host(), s.link.Host(), os.Stderr)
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
	return s
}

func (s *termWinSession) settle() {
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
		s.t.Errorf("terminal error: %s", e)
	}
}

func (s *termWinSession) screen() string {
	return cells.Render(s.term.Scene()).String()
}

func (s *termWinSession) waitScreen(substr string) string {
	s.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s.settle()
		sc := s.screen()
		if strings.Contains(sc, substr) {
			return sc
		}
		time.Sleep(15 * time.Millisecond)
	}
	s.t.Fatalf("timed out waiting for %q:\n%s", substr, s.screen())
	return ""
}

func (s *termWinSession) mouse(x, y, buttons int) {
	s.msec += 10
	s.term.Mouse(image.Pt(x, y), buttons, 0, s.msec)
	s.settle()
}

func (s *termWinSession) key(spec string) {
	k, err := keys.ParseKey(spec)
	if err != nil {
		s.t.Fatalf("ParseKey(%q): %v", spec, err)
	}
	s.term.Key(k)
	s.settle()
}

func TestShellMenuGroupingAndMenu2(t *testing.T) {
	s := newTermWinSession(t)
	if err := os.WriteFile("alpha.txt", []byte("a\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("zebra.txt", []byte("z\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	s.term.Command("B zebra.txt")
	s.settle()
	s.term.Command("B alpha.txt")
	s.settle()
	s.term.Command("W")
	s.settle()
	s.term.Command("W echo ONE")
	s.waitScreen("[exit]")

	// Files() must list shells first in creation order, then regular files
	// alphabetically.
	fs := s.term.Files()
	if len(fs) != 4 {
		t.Fatalf("Files() = %+v; want 4 entries", fs)
	}
	if !strings.HasPrefix(fs[0].Name, "$") {
		t.Errorf("fs[0] = %q; want first shell ($ ...)", fs[0].Name)
	}
	if !strings.HasPrefix(fs[1].Name, "!echo ONE") {
		t.Errorf("fs[1] = %q; want second shell (!echo ONE ...)", fs[1].Name)
	}
	if fs[2].Name != "alpha.txt" || fs[3].Name != "zebra.txt" {
		t.Errorf("regular files = %q, %q; want alpha.txt, zebra.txt", fs[2].Name, fs[3].Name)
	}

	// Button-2 menu on the exited shell window shows (send) and (interrupt).
	s.mouse(35, 10, keys.B2)
	sc := s.term.Scene()
	if sc.Menu == nil {
		t.Fatal("expected button-2 menu")
	}
	var items []string
	for _, it := range sc.Menu.Items {
		items = append(items, it.Text)
	}
	s.mouse(0, 0, 0) // cancel menu
	wantExited := []string{"cut", "paste", "snarf", "look", "open", "(send)", "(interrupt)"}
	if strings.Join(items, ",") != strings.Join(wantExited, ",") {
		t.Errorf("exited shell menu-2 = %q, want %q", items, wantExited)
	}

	// Switch to the live shell via menu-3 and verify menu-2 has active send
	// and interrupt.
	s.term.Command("b " + fs[0].Name)
	s.settle()
	// Click inside the live shell window to focus it.
	s.mouse(35, 10, keys.B1)
	s.mouse(35, 10, 0)
	s.mouse(35, 10, keys.B2)
	sc = s.term.Scene()
	if sc.Menu == nil {
		t.Fatal("expected button-2 menu on live shell")
	}
	items = nil
	for _, it := range sc.Menu.Items {
		items = append(items, it.Text)
	}
	s.mouse(0, 0, 0)
	wantLive := []string{"cut", "paste", "snarf", "look", "open", "send", "interrupt"}
	if strings.Join(items, ",") != strings.Join(wantLive, ",") {
		t.Errorf("live shell menu-2 = %q, want %q", items, wantLive)
	}
}

func TestShellPasteDoesNotAutoExecuteAndOpenUsesPWD(t *testing.T) {
	s := newTermWinSession(t)
	if err := os.Mkdir("sub", 0o777); err != nil {
		t.Fatal(err)
	}
	s.term.Command("W")
	s.waitScreen("$ ")
	s.term.Type("cd sub\n")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.settle()
		if fs := s.term.Files(); len(fs) > 0 && strings.HasSuffix(fs[0].Name, "/sub") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Bracketed paste with an embedded newline must NOT execute the command.
	s.term.PasteText("printf '%s_%s\\n' PASTED OUTPUT\n")
	s.settle()
	time.Sleep(150 * time.Millisecond)
	s.settle()
	if strings.Contains(s.screen(), "PASTED_OUTPUT") {
		t.Fatalf("pasted newline auto-executed:\n%s", s.screen())
	}

	// Now press Return to execute the pasted line.
	s.term.Type("\n")
	s.waitScreen("PASTED_OUTPUT")

	// Type a filename and invoke open (C-o or menu open); Open callback must
	// receive the shell's live PWD with a trailing slash.
	s.term.Type("foo.go")
	s.settle()
	s.mouse(35, 10, keys.B2)
	menu := s.term.Scene().Menu
	var openPt image.Point
	for _, it := range menu.Items {
		if it.Text == "open" {
			openPt = it.At
		}
	}
	s.mouse(openPt.X, openPt.Y, keys.B2)
	s.mouse(openPt.X, openPt.Y, 0)
	if len(s.opened) != 1 {
		t.Fatalf("opened = %+v; want 1 open request", s.opened)
	}
	wantBase := filepath.Join(s.dir, "sub") + "/"
	if s.opened[0].text != "foo.go" || s.opened[0].file != wantBase {
		t.Errorf("open = (%q, %q); want (%q, %q)", s.opened[0].text, s.opened[0].file, "foo.go", wantBase)
	}
}

func TestShellAutoScrollAndScrolledUpStability(t *testing.T) {
	s := newTermWinSession(t)
	s.term.Command("W")
	s.waitScreen("$ ")

	// Print 30 lines (more than the 14-line shell viewport) and verify the
	// window auto-scrolls to show the bottom.
	s.term.Type("awk 'BEGIN{for(i=1;i<=30;i++) printf \"L%02d\\n\", i}'\n")
	sc := s.waitScreen("L30")
	if strings.Contains(sc, "L01") {
		t.Errorf("expected viewport to auto-scroll past L01:\n%s", sc)
	}

	// Scroll up to the top using PageUp twice.
	s.key("PageUp")
	s.key("PageUp")
	s.key("PageUp")
	sc = s.waitScreen("L01")
	if strings.Contains(sc, "L30") {
		t.Fatalf("expected to be scrolled up away from L30:\n%s", sc)
	}

	// Emit more output while scrolled up (via a background timer started
	// earlier or by sending output from a second command via menu-2 send?
	// Use a quick second shell window or background job).
	// Here start a background echo, scroll back up before it fires, and
	// verify the viewport stays at L01!
	s.term.Type("(sleep 0.2; echo BG_OUT_99) &\n")
	s.waitScreen("(sleep 0.2; echo BG_OUT_99) &")
	s.key("PageUp")
	s.key("PageUp")
	s.key("PageUp")
	s.waitScreen("L01")

	time.Sleep(400 * time.Millisecond)
	s.settle()
	sc = s.screen()
	if !strings.Contains(sc, "L01") {
		t.Errorf("viewport jumped away from L01 while scrolled up:\n%s", sc)
	}
	if strings.Contains(sc, "BG_OUT_99") {
		t.Errorf("BG_OUT_99 should still be off-screen below:\n%s", sc)
	}
}

func TestShellTwinsizeAndControlCWithSelection(t *testing.T) {
	s := newTermWinSession(t)
	s.term.Command("W")
	s.waitScreen("$ ")

	// Verify stty size matches the shell window's initial text area size.
	sizeCmd := "stty size\n"
	if runtime.GOOS == "illumos" || runtime.GOOS == "solaris" {
		sizeCmd = "stty -a | head -n 2\n"
	}
	s.term.Type(sizeCmd)
	sc := s.term.Scene()
	var sw term.Window
	for _, w := range sc.Windows {
		if w.Shell {
			sw = w
		}
	}
	wantRows := sw.Text.Dy()
	wantCols := sw.Text.Dx()
	wantSize := strings.TrimSpace(strings.Join([]string{
		string(rune('0' + wantRows/10)),
	}, ""))
	_ = wantSize
	// Wait for exact size output from stty.
	s.waitScreen(fmtSize(wantRows, wantCols))

	// Resize screen larger and verify stty size updates via Twinsize.
	s.term.Resize(image.Rect(0, 0, 90, 30))
	s.settle()
	sc = s.term.Scene()
	for _, w := range sc.Windows {
		if w.Shell {
			sw = w
		}
	}
	s.term.Type(sizeCmd)
	s.waitScreen(fmtSize(sw.Text.Dy(), sw.Text.Dx()))

	// Selecting text and pressing C-c snarfs instead of interrupting.
	s.term.Type("printf '%s_%s\\n' KEEP RUNNING\n")
	s.waitScreen("KEEP_RUNNING")
	// Wait for the shell prompt after KEEP_RUNNING to settle so async prompt
	// output does not interleave with our backward selection.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.settle()
		sc := s.screen()
		if i := strings.Index(sc, "KEEP_RUNNING"); i >= 0 && strings.Contains(sc[i:], "$ ") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	// Select backward with Shift-Left so selection is non-empty,
	// then C-c snarfs and C-v pastes it without killing the shell.
	s.term.Type("snarfme")
	s.settle()
	for range len("snarfme") {
		s.key("S-Left")
	}
	s.key("C-c")
	s.key("Right")
	s.key("C-v")
	s.waitScreen("snarfmesnarfme")
}

func TestShellIMEPreeditSurvivesEcho(t *testing.T) {
	s := newTermWinSession(t)
	s.term.Command(`W sh -c 'printf "%s " IME_PROMPT; cat'`)
	s.waitScreen("IME_PROMPT ")

	// Commit one Hangul syllable and immediately start the next preedit in
	// one batch; the host's Hgrowdata/Hsetdot echo for "한" must shift the
	// preedit anchor instead of canceling "그".
	s.term.IMECommit(0, 0, "한")
	s.term.SetPreedit("그", 1, 1)
	s.settle()

	st := s.term.IMEState()
	if !st.Composing {
		t.Fatalf("shell preedit was cleared after echo: %+v", st)
	}
	if !strings.HasSuffix(st.Text, "한그") {
		t.Fatalf("shell IMEState.Text = %q, want suffix %q", st.Text, "한그")
	}
	if st.Comp1-st.Comp0 != 1 || st.Sel0 != st.Comp1 || st.Sel1 != st.Comp1 {
		t.Fatalf("shell preedit range/sel = comp[%d,%d] sel[%d,%d], want 1-rune preedit with caret at end",
			st.Comp0, st.Comp1, st.Sel0, st.Sel1)
	}
}

func fmtSize(rows, cols int) string {
	if runtime.GOOS == "illumos" || runtime.GOOS == "solaris" {
		return "rows = " + itoa(rows) + "; columns = " + itoa(cols) + ";"
	}
	return itoa(rows) + " " + itoa(cols)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
