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

type sendSession struct {
	t         *testing.T
	link      *link.Link
	term      *term.Term
	done      chan string
	dir       string
	msec      uint32
	clipboard []byte
}

func sendKeysTable() *keys.Table {
	tab := keys.Default()
	k, err := keys.ParseKey("A-Return")
	if err != nil {
		panic(err)
	}
	tab.Bind(k, keys.Action{Command: keys.Send})
	tab.BindChord(keys.Chord{
		Mods:   keys.Alt,
		From:   0,
		To:     keys.B2,
		Action: keys.Action{Command: keys.Send},
		Target: keys.Mouse,
	})
	return tab
}

func (s *sendSession) Read()             { s.term.Clipboard(s.clipboard) }
func (s *sendSession) Write(data []byte) { s.clipboard = append([]byte(nil), data...) }

func newSendSession(t *testing.T, size image.Point, files map[string]string, openFiles []string) *sendSession {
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
	for name, body := range files {
		if err := os.WriteFile(name, []byte(body), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	s := &sendSession{
		t:    t,
		link: link.New(nil),
		done: make(chan string, 1),
		dir:  dir,
		msec: 1000,
	}
	s.term = term.New(term.Config{
		Measurer:  cells.Measurer{},
		Metrics:   term.CellMetrics,
		Screen:    image.Rectangle{Max: size},
		Send:      s.link.Send,
		Clipboard: s,
		Keys:      sendKeysTable(),
	})
	go func() {
		status := core.Run(core.Config{
			Files:    openFiles,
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

func (s *sendSession) settle() {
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
	if msg := s.term.CheckInvariants(); msg != "" {
		s.t.Fatalf("invariant violation: %s", msg)
	}
}

func (s *sendSession) press(spec string) {
	s.t.Helper()
	k, err := keys.ParseKey(spec)
	if err != nil {
		s.t.Fatalf("ParseKey(%q): %v", spec, err)
	}
	if !s.term.Key(k) {
		s.t.Fatalf("key %q not bound", spec)
	}
	s.settle()
}

func (s *sendSession) click(pt image.Point, buttons int, mods keys.Mod) {
	s.t.Helper()
	s.msec += 20
	s.term.Mouse(pt, buttons, mods, s.msec)
	s.settle()
	s.msec += 10
	s.term.Mouse(pt, 0, mods, s.msec)
	s.settle()
}

func (s *sendSession) altB2(pt image.Point) {
	s.click(pt, keys.B2, keys.Alt)
}

func (s *sendSession) screen() string {
	return cells.Render(s.term.Scene()).String()
}

func (s *sendSession) waitScreen(substr string) string {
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

// sweepOpen places file name into rectangle [p0, p1] via menu 3 (sweeping it
// if windowless, or resizing its front window if already open).
func (s *sendSession) sweepOpen(name string, p0, p1 image.Point) {
	s.t.Helper()
	pickMenu := func(needle string) {
		center := image.Pt(35, 10)
		s.msec += 20
		s.term.Mouse(center, 0, 0, s.msec)
		s.msec += 10
		s.term.Mouse(center, keys.B3, 0, s.msec)
		s.settle()
		menu := s.term.Scene().Menu
		if menu == nil {
			s.t.Fatal("expected button-3 menu")
		}
		var itemPt image.Point
		found := false
		for _, it := range menu.Items {
			if strings.Contains(it.Text, needle) {
				itemPt = it.At
				found = true
				break
			}
		}
		if !found {
			s.t.Fatalf("item %q not found in menu 3", needle)
		}
		s.msec += 10
		s.term.Mouse(itemPt, keys.B3, 0, s.msec)
		s.msec += 10
		s.term.Mouse(itemPt, 0, 0, s.msec)
		s.settle()
	}
	pickMenu(name)
	if s.term.Scene().Cursor != term.CursorSweep {
		// Already open and now upfront: resize its window to [p0, p1].
		var winPt image.Point
		for _, w := range s.term.Scene().Windows {
			if w.Current && !w.Command {
				winPt = image.Pt((w.R.Min.X+w.R.Max.X)/2, (w.R.Min.Y+w.R.Max.Y)/2)
				break
			}
		}
		pickMenu("resize")
		s.msec += 10
		s.term.Mouse(winPt, keys.B3, 0, s.msec)
		s.msec += 10
		s.term.Mouse(winPt, 0, 0, s.msec)
		s.settle()
	}
	// Sweep [p0, p1] with button 3.
	s.msec += 10
	s.term.Mouse(p0, keys.B3, 0, s.msec)
	s.msec += 10
	s.term.Mouse(p1, keys.B3, 0, s.msec)
	s.msec += 10
	s.term.Mouse(p1, 0, 0, s.msec)
	s.settle()
}

func (s *sendSession) cmdWindow() term.Window {
	s.t.Helper()
	for _, w := range s.term.Scene().Windows {
		if w.Command {
			return w
		}
	}
	s.t.Fatal("no command window")
	return term.Window{}
}

func (s *sendSession) windowText(w term.Window) string {
	var b strings.Builder
	for _, ln := range w.Lines {
		b.WriteString(string(ln.Runes))
	}
	return b.String()
}

func (s *sendSession) focusFile() {
	s.t.Helper()
	for _, w := range s.term.Scene().Windows {
		if !w.Command && !w.Shell {
			s.click(w.Text.Min.Add(image.Pt(1, 0)), keys.B1, 0)
			return
		}
	}
	s.t.Fatal("no file window to focus")
}

func (s *sendSession) waitShellText(substr string) string {
	s.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s.settle()
		for _, w := range s.term.Scene().Windows {
			if w.Shell {
				txt := s.windowText(w)
				if strings.Contains(txt, substr) {
					return txt
				}
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	s.t.Fatalf("timed out waiting for %q in shell window:\n%s", substr, s.screen())
	return ""
}

func (s *sendSession) readFile(name string) string {
	s.t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		s.t.Fatal(err)
	}
	return string(data)
}

func TestBareSendKeyboard(t *testing.T) {
	t.Run("selection, trailing newline, multiline, and snarf preserved", func(t *testing.T) {
		body := "1s/alpha/BETA/\n2s/gamma/DELTA/\n{\n1s/BETA/ONE/\n2s/DELTA/TWO/\n}\nalpha\ngamma\n"
		s := newSendSession(t, image.Pt(70, 24), map[string]string{"f.txt": body}, []string{"f.txt"})
		s.term.Command("b f.txt")
		s.settle()
		s.focusFile()

		// Put known text in the snarf buffer; bare send must leave it intact.
		s.term.Command("/alpha/")
		s.settle()
		s.press("C-c")

		// Double-click at the start of line 1 to select "1s/alpha/BETA/\n"
		// (including trailing newline).  Sending it must NOT run an extra
		// blank "+1p" command.
		s.term.Command("1")
		s.settle()
		s.press("A-Return")

		// Check that line 1 changed ("alpha" -> "BETA") and dot is NOT on
		// line 2 from an extra blank line command.
		s.term.Command("w")
		s.settle()
		got := s.readFile("f.txt")
		if !strings.HasPrefix(got, "1s/BETA/BETA/\n") {
			t.Fatalf("after single-line send with trailing \\n:\n%s", got)
		}
		cmdTxt := s.windowText(s.cmdWindow())
		if strings.Contains(cmdTxt, "2s/gamma/DELTA/") {
			t.Errorf("trailing newline caused extra blank-line print in ~~sam~~:\n%s", cmdTxt)
		}

		// Select multi-line command lines 3..6 ("{\n1s/BETA/ONE/\n2s/DELTA/TWO/\n}\n")
		// and send it.
		s.term.Command("3,6")
		s.settle()
		s.press("A-Return")
		s.term.Command("w")
		s.settle()
		got = s.readFile("f.txt")
		if !strings.HasPrefix(got, "1s/ONE/BETA/\n2s/gamma/TWO/\n") {
			t.Fatalf("after multi-line send:\n%s", got)
		}

		// Verify the snarf buffer was untouched by pasting at end of file.
		s.term.Command("$")
		s.settle()
		s.press("C-v")
		s.term.Command("w")
		s.settle()
		got = s.readFile("f.txt")
		if !strings.HasSuffix(got, "alpha") {
			t.Errorf("snarf buffer was clobbered; file ends with %q", got[max(0, len(got)-20):])
		}
	})

	t.Run("empty selection expands non-whitespace token and ignores blank space", func(t *testing.T) {
		body := "  1s/foo/bar/  \nfoo\n   \n"
		s := newSendSession(t, image.Pt(70, 24), map[string]string{"f.txt": body}, []string{"f.txt"})
		s.term.Command("b f.txt")
		s.settle()
		s.focusFile()

		// Cursor on leading space (col 0, between spaces) -> no-op.
		s.term.Command("#0")
		s.settle()
		before := s.windowText(s.cmdWindow())
		s.press("A-Return")
		if after := s.windowText(s.cmdWindow()); after != before {
			t.Fatalf("send on whitespace changed ~~sam~~:\nbefore: %q\nafter:  %q", before, after)
		}

		// Cursor at start of token "1s/foo/bar/" (#2) -> expands whole token.
		s.term.Command("#2")
		s.settle()
		s.press("A-Return")
		s.term.Command("w")
		s.settle()
		if got := s.readFile("f.txt"); !strings.HasPrefix(got, "  1s/bar/bar/  \n") {
			t.Fatalf("send at token start produced:\n%q", got)
		}

		// Cursor at end of token "1s/baz/bar/" (#13, right before space) ->
		// still expands backward across the token.
		s.term.Command("1s/bar/baz/")
		s.settle()
		// Line 1 is now "  1s/baz/bar/  \n".
		s.term.Command("#13")
		s.settle()
		s.press("A-Return")
		s.term.Command("w")
		s.settle()
		if got := s.readFile("f.txt"); !strings.HasPrefix(got, "  1s/bar/bar/  \n") {
			t.Fatalf("send at token end produced:\n%q", got)
		}

		// Cursor on whitespace-only line 3 -> no-op.
		s.term.Command("3-#0")
		s.settle()
		s.press("Right")
		before = s.windowText(s.cmdWindow())
		s.press("A-Return")
		if after := s.windowText(s.cmdWindow()); after != before {
			t.Fatalf("send on blank line changed ~~sam~~:\nbefore: %q\nafter:  %q", before, after)
		}
	})

	t.Run("works in ~~sam~~ without falling back to snarf", func(t *testing.T) {
		s := newSendSession(t, image.Pt(70, 24), map[string]string{"f.txt": "hello\n"}, []string{"f.txt"})
		s.term.Command("b f.txt")
		s.settle()
		s.focusFile()
		// Snarf "hello" so snarf buffer is non-empty.
		s.term.Command("/hello/")
		s.settle()
		s.press("C-c")

		// Jump to ~~sam~~, run a harmless command so ~~sam~~ ends with a
		// newline, then test blank-space no-op and token expansion inside ~~sam~~.
		s.press("C-k")
		s.term.Type("1s/hello/world/\n")
		s.settle()
		// Undo so file is back to "hello\n", while "1s/hello/world/" remains
		// in ~~sam~~ history above.
		s.term.Command("u")
		s.settle()
		s.term.Command("w")
		s.settle()
		if got := s.readFile("f.txt"); got != "hello\n" {
			t.Fatalf("setup failed: f.txt = %q", got)
		}

		// Cursor at end of ~~sam~~ (blank line) -> must be a no-op and NOT
		// fall back to the snarf buffer ("hello").
		before := s.windowText(s.cmdWindow())
		s.press("A-Return")
		if after := s.windowText(s.cmdWindow()); after != before {
			t.Fatalf("send on blank space in ~~sam~~ changed ~~sam~~:\nbefore: %q\nafter:  %q", before, after)
		}

		// Move cursor up 4 lines onto the earlier "1s/hello/world/" token in
		// ~~sam~~ (skipping "f.txt: #6", "w", and "u") and send it.
		s.press("Up") // "f.txt: #6"
		s.press("Up") // "w"
		s.press("Up") // "u"
		s.press("Up") // "1s/hello/world/"
		s.press("Home")
		s.press("Right")
		s.press("A-Return")
		s.term.Command("w")
		s.settle()
		if got := s.readFile("f.txt"); got != "world\n" {
			t.Fatalf("send on token in ~~sam~~ produced %q, want %q", got, "world\n")
		}
	})

	t.Run("long selection exceeding DATASIZE", func(t *testing.T) {
		payload := strings.Repeat("世", 900)
		cmd := ",c/" + payload + "/\n"
		s := newSendSession(t, image.Pt(70, 24), map[string]string{"f.txt": cmd}, []string{"f.txt"})
		s.term.Command("b f.txt")
		s.settle()
		s.focusFile()
		s.term.Command("1")
		s.settle()
		s.press("A-Return")
		s.term.Command("w")
		s.settle()
		if got := s.readFile("f.txt"); got != payload {
			t.Fatalf("long send produced len=%d, want %d", len(got), len(payload))
		}
	})

	t.Run("unloaded rasp hole reports error instead of running truncated text", func(t *testing.T) {
		var b strings.Builder
		for range 400 {
			b.WriteString("0123456789012345678901234567890123456789\n")
		}
		s := newSendSession(t, image.Pt(50, 15), map[string]string{"big.txt": b.String()}, []string{"big.txt"})
		s.term.Command("b big.txt")
		s.settle()
		s.focusFile()
		// Select the entire large file without scrolling through it; the
		// tail is an unloaded hole in the terminal's rasp.
		s.term.Command(",")
		s.settle()
		s.press("A-Return")
		cmdTxt := s.windowText(s.cmdWindow())
		if !strings.Contains(cmdTxt, "?send: text not loaded") {
			t.Fatalf("expected ?send: text not loaded in ~~sam~~, got:\n%s", cmdTxt)
		}
	})
}

func TestBareSendMouseTarget(t *testing.T) {
	mainText := "hello world\nsecond line\n"
	scratchText := "1s/world/gamgee/\n1,2 s/e/E/g\nw\n"
	s := newSendSession(t, image.Pt(70, 24), map[string]string{
		"main.txt":    mainText,
		"scratch.txt": scratchText,
	}, []string{"main.txt", "scratch.txt"})

	// Open main.txt on the left and scratch.txt on the right below ~~sam~~.
	s.sweepOpen("main.txt", image.Pt(0, 6), image.Pt(34, 23))
	s.sweepOpen("scratch.txt", image.Pt(35, 6), image.Pt(69, 23))

	// Find both windows' text rectangles.
	var mainWin, scratchWin term.Window
	for _, w := range s.term.Scene().Windows {
		if w.Command {
			continue
		}
		if w.R.Min.X < 20 {
			mainWin = w
		} else {
			scratchWin = w
		}
	}

	// Focus main.txt so t.work == main.txt.
	s.click(mainWin.Text.Min.Add(image.Pt(1, 0)), keys.B1, 0)

	// Alt+B2 on token "1s/world/gamgee/" (row 0) in unfocused scratch.txt:
	// must run against main.txt without focusing scratch.txt or modifying it.
	s.altB2(scratchWin.Text.Min.Add(image.Pt(3, 0)))

	// Verify focus stayed on main.txt and scratch.txt was untouched.
	var mainCurrent bool
	for _, w := range s.term.Scene().Windows {
		if w.R == mainWin.R {
			mainCurrent = w.Current
		}
	}
	if !mainCurrent {
		t.Fatal("target=mouse send stole focus from main.txt")
	}

	// Type locally (unflushed) in main.txt after collapsing the 1s selection,
	// then Alt+B2 on "w" (row 2) in scratch.txt to verify local typing flushes
	// before writing main.txt.
	s.press("Left")
	s.term.Type("X")
	s.settle()
	s.altB2(scratchWin.Text.Min.Add(image.Pt(0, 2)))
	if got, want := s.readFile("main.txt"), "Xhello gamgee\nsecond line\n"; got != want {
		t.Fatalf("main.txt = %q, want %q", got, want)
	}
	if got := s.readFile("scratch.txt"); got != scratchText {
		t.Fatalf("scratch.txt was modified: %q", got)
	}

	// Select line 2 ("1,2 s/e/E/g\n") in scratch.txt, then click back in
	// main.txt so main.txt is current while scratch.txt keeps its selection.
	s.term.Command("b scratch.txt")
	s.settle()
	s.term.Command("2")
	s.settle()
	s.click(mainWin.Text.Min.Add(image.Pt(1, 0)), keys.B1, 0)

	// Alt+B2 inside the selected line (including empty space past the end of
	// "1,2 s/e/E/g" where CharOf returns the selected '\n') runs the selection
	// against main.txt.
	s.altB2(scratchWin.Text.Min.Add(image.Pt(20, 1)))
	s.altB2(scratchWin.Text.Min.Add(image.Pt(0, 2))) // "w"
	if got, want := s.readFile("main.txt"), "XhEllo gamgEE\nsEcond linE\n"; got != want {
		t.Fatalf("after mouse-target selection send: main.txt = %q, want %q", got, want)
	}

	// Alt+B2 on blank space (past end of unselected line 3 "w", below text,
	// and in scrollbar) must be a no-op.
	before := s.windowText(s.cmdWindow())
	s.altB2(scratchWin.Text.Min.Add(image.Pt(10, 2)))  // past end of "w"
	s.altB2(scratchWin.Text.Min.Add(image.Pt(2, 6)))   // below last line
	s.altB2(scratchWin.Scroll.Min.Add(image.Pt(0, 1))) // in scrollbar
	if after := s.windowText(s.cmdWindow()); after != before {
		t.Fatalf("mouse-target send on blank/scrollbar changed ~~sam~~:\nbefore: %q\nafter:  %q", before, after)
	}
}

func TestBareSendShellWindow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("interactive shell windows (W) are not supported on Windows")
	}
	t.Run("live shell sends selection, token, multi-chunk, and mouse-target to PTY", func(t *testing.T) {
		s := newSendSession(t, image.Pt(80, 44), map[string]string{"f.txt": "hello\n"}, []string{"f.txt"})
		s.term.Command("W")
		s.settle()
		s.waitScreen("$ ")

		waitPromptAfter := func(marker string) {
			t.Helper()
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				s.settle()
				sc := s.screen()
				if i := strings.Index(sc, marker); i >= 0 && strings.Contains(sc[i+len(marker):], "$ ") {
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
			t.Fatalf("timed out waiting for prompt after %q:\n%s", marker, s.screen())
		}

		// Put marker in snarf buffer and verify shell send leaves it intact.
		s.clipboard = []byte("KEEP_SNARF")

		// Print a command in the shell buffer so the prompt is clean, select
		// it, and send via key.
		s.term.Type("printf '%s\\n' \"printf '%s_%s\\n' SHELL KEY_OK\"\n")
		waitPromptAfter("\n║█printf '%s_%s\\n' SHELL KEY_OK")
		s.term.Command("/^printf '%s_%s\\\\n' SHELL KEY_OK$/")
		s.settle()
		s.press("A-Return")
		waitPromptAfter("SHELL_KEY_OK")

		// Empty selection on a single non-whitespace token ("pwd") after a
		// clean prompt expands and executes in the shell window.
		if err := os.Mkdir("toksub", 0o777); err != nil {
			t.Fatal(err)
		}
		s.term.Type("cd toksub && echo TOKEN_LINE pwd\n")
		waitPromptAfter("\n║█TOKEN_LINE pwd")
		s.term.Command("/^TOKEN_LINE pwd$/")
		s.settle()
		// Collapse to the end of "pwd" (empty selection) and send.
		s.press("Right")
		s.press("A-Return")
		waitPromptAfter("/toksub")

		// Empty selection on blank space is a no-op (must not send snarf).
		s.term.Type("   ")
		s.settle()
		s.press("Left")
		s.press("A-Return")
		s.press("End")
		s.press("C-u")
		if sc := s.screen(); strings.Contains(sc, "KEEP_SNARF") {
			t.Fatalf("send on blank space in shell sent snarf buffer:\n%s", sc)
		}

		// Multi-chunk send (> maxShellTypeBytes) in a live shell window
		// submits once: five pure-ASCII lines (~2300 bytes total, each
		// well under the 1024-byte BSD/macOS MAX_CANON line limit) fit
		// on screen so the rasp holds all of them while exceeding a
		// single Tshelltype frame.  Split the readiness marker across
		// printf arguments so it cannot match an echoed or horizontally
		// scrolled command line before awk runs.
		s.term.Type("awk 'BEGIN{for(i=0;i<4;i++){printf \"true \";for(j=0;j<450;j++)printf \"a\";printf \" &&\\n\"}printf \"true \";for(j=0;j<450;j++)printf \"a\";printf \" && printf \\\"%%s_%%s\\\\n\\\" LONG SENT\\n\";printf \"LONG_%s\\n\", \"READY\"}'\n")
		waitPromptAfter("LONG_READY")
		s.term.Command("/^true a+ &&$/,/&& printf \"%s_%s\\\\n\" LONG SENT$/")
		s.settle()
		s.press("A-Return")
		waitPromptAfter("LONG_SENT")

		// Mouse-targeted send over an unfocused live shell window sends to
		// that shell window's PTY while keeping focus on the file window.
		if err := os.Mkdir(filepath.Join("toksub", "mousesub"), 0o777); err != nil {
			t.Fatal(err)
		}
		// Run cd and print "pwd" in the right half (col >= 35) so it remains
		// uncovered once f.txt is opened on the left half.
		s.term.Command("$")
		s.settle()
		s.term.Type("cd mousesub && printf '%40s%s\\n' '' pwd\n")
		waitPromptAfter("   pwd")

		// Open f.txt on the left half (x = 0..30) and focus it.
		s.sweepOpen("f.txt", image.Pt(0, 6), image.Pt(30, 23))
		var fileWin term.Window
		var pwdPt image.Point
		found := false
		for _, w := range s.term.Scene().Windows {
			if w.Command {
				continue
			}
			if !w.Shell {
				fileWin = w
			}
		}
		for _, w := range s.term.Scene().Windows {
			if !w.Shell {
				continue
			}
			for _, ln := range w.Lines {
				row := string(ln.Runes)
				if idx := strings.LastIndex(row, "pwd"); idx >= 0 && ln.X[idx] > fileWin.R.Max.X {
					pwdPt = image.Pt(ln.X[idx], ln.Y)
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("could not locate uncovered pwd after cd:\n%s", s.screen())
		}
		// Focus f.txt, then Alt+B2 on "pwd" in the unfocused shell window.
		s.click(fileWin.Text.Min.Add(image.Pt(1, 0)), keys.B1, 0)
		s.altB2(pwdPt)
		s.waitShellText("mousesub")
		// Focus must remain on f.txt.
		for _, w := range s.term.Scene().Windows {
			if w.R == fileWin.R && !w.Current {
				t.Fatal("mouse-target send on shell window stole focus from f.txt")
			}
		}
	})

	t.Run("exited shell window is a no-op", func(t *testing.T) {
		s := newSendSession(t, image.Pt(70, 24), map[string]string{"f.txt": "hello\n"}, []string{"f.txt"})
		s.term.Command("W echo EXITED_TOKEN")
		s.waitScreen("[exit]")

		var shellWin term.Window
		for _, w := range s.term.Scene().Windows {
			if w.Shell {
				shellWin = w
			}
		}
		// Select "EXITED_TOKEN" and press A-Return -> must be a no-op.
		s.term.Command("/EXITED_TOKEN/")
		s.settle()
		beforeCmd := s.windowText(s.cmdWindow())
		s.press("A-Return")
		// Also test mouse-target send on the exited shell window.
		s.altB2(shellWin.Text.Min.Add(image.Pt(2, 0)))

		if afterCmd := s.windowText(s.cmdWindow()); afterCmd != beforeCmd {
			t.Fatalf("send in exited shell touched ~~sam~~:\nbefore: %q\nafter:  %q", beforeCmd, afterCmd)
		}
	})
}

// TestCommandDuringCmdPaste checks that sending a command (via Command/SendText
// or bare Send) from another window while a Tpaste into ~~sam~~ is still
// unanswered waits for ~~sam~~ to unlock rather than deadlocking the terminal.
func TestCommandDuringCmdPaste(t *testing.T) {
	for _, viaSendKey := range []bool{false, true} {
		name := "SendText"
		if viaSendKey {
			name = "Send"
		}
		t.Run(name, func(t *testing.T) {
			s := newSendSession(t, image.Pt(70, 24), map[string]string{"a.txt": "2s/one/TWO/\none\n"}, []string{"a.txt"})
			s.term.Command("1")
			s.settle()
			s.clipboard = []byte("PASTED")

			cmdWin := s.cmdWindow()
			var fileWin term.Window
			for _, w := range s.term.Scene().Windows {
				if !w.Command && !w.Shell {
					fileWin = w
					break
				}
			}
			clickNoSettle := func(pt image.Point) {
				s.msec += 1000
				s.term.Mouse(pt, keys.B1, 0, s.msec)
				s.term.Mouse(pt, 0, 0, s.msec+1)
			}
			clickNoSettle(cmdWin.Text.Min.Add(image.Pt(2, 0)))
			s.settle()

			// Start paste in ~~sam~~ (sendSession.Read delivers the clipboard
			// synchronously, so Tpaste is now in flight and t.cmd.lock > 0),
			// then switch to a.txt and send a command before settling.
			k, err := keys.ParseKey("C-v")
			if err != nil || !s.term.Key(k) {
				t.Fatalf("Key C-v failed: %v", err)
			}

			clickNoSettle(fileWin.Text.Min.Add(image.Pt(1, 0)))
			if viaSendKey {
				sk, err := keys.ParseKey("A-Return")
				if err != nil || !s.term.Key(sk) {
					t.Fatalf("Key A-Return failed: %v", err)
				}
			} else {
				s.term.Command("2s/one/TWO/")
			}
			s.settle()

			// Typing in a.txt must still work (editor not locked) and the
			// command must have taken effect.
			clickNoSettle(fileWin.Text.Min.Add(image.Pt(1, 0)))
			s.term.Type("TYPED")
			s.settle()
			var got string
			for _, w := range s.term.Scene().Windows {
				if !w.Command && !w.Shell {
					got = s.windowText(w)
				}
			}
			if !strings.Contains(got, "TYPED") || !strings.Contains(got, "TWO") {
				t.Fatalf("paste+command race broke editor or skipped command:\n%s", got)
			}
		})
	}
}

// TestKeepWarningDuringHalfTypedCommand verifies that a periodic save failure
// while a command is half-typed in ~~sam~~ does not lose the command; the
// warning is deferred until the command locks the host and then printed.
func TestKeepWarningDuringHalfTypedCommand(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("a.txt", []byte("one\ntwo\nthree\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	s := &sendSession{
		t:    t,
		link: link.New(nil),
		done: make(chan string, 1),
		dir:  dir,
		msec: 1000,
	}
	s.term = term.New(term.Config{
		Measurer:  cells.Measurer{},
		Metrics:   term.CellMetrics,
		Screen:    image.Rectangle{Max: image.Pt(70, 20)},
		Send:      s.link.Send,
		Clipboard: s,
		Keys:      sendKeysTable(),
	})
	badDir := filepath.Join(dir, "a.txt", "save") // cannot be created: a.txt is a file
	go func() {
		status := core.Run(core.Config{
			Files:    []string{"a.txt"},
			SaveDir:  badDir,
			SaveIdle: 150 * time.Millisecond,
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

	s.term.Command("$a/four\\n/")
	s.settle()
	s.press("C-k")
	s.term.Type("w copy.txt")
	s.settle()
	// Let the periodic save timer fire and fail while "w copy.txt" is
	// half-typed.
	time.Sleep(400 * time.Millisecond)
	s.settle()
	s.term.Type("\n")
	s.settle()

	data, err := os.ReadFile("copy.txt")
	if err != nil {
		t.Fatalf("half-typed command did not run: %v\n%s", err, s.screen())
	}
	if string(data) != "one\ntwo\nthree\nfour\n" {
		t.Errorf("copy.txt = %q, want %q", string(data), "one\ntwo\nthree\nfour\n")
	}
	if cmdTxt := s.windowText(s.cmdWindow()); !strings.Contains(cmdTxt, "saving unwritten changes") {
		t.Errorf("deferred save warning missing from ~~sam~~:\n%s", cmdTxt)
	}
}

// TestShellEditDuringAsyncOutput verifies that edits, cuts, and mid-line typing
// sent by the terminal before it has received asynchronous shell output or
// scrollback trims are transformed on the host to hit the intended text rather
// than deleting shell output.
func TestShellEditDuringAsyncOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("interactive shell windows (W) are not supported on Windows")
	}

	t.Run("backspace during output", func(t *testing.T) {
		s := newSendSession(t, image.Pt(60, 20), map[string]string{"a.txt": "one\n"}, []string{"a.txt"})
		s.term.Command("W sleep 0.4; echo OUTPUT; cat")
		time.Sleep(150 * time.Millisecond)
		s.settle()
		s.term.Type("abc")
		s.settle()
		// Wait for "OUTPUT\n" on the host before the terminal reads
		// it, then press Backspace with stale terminal offsets.
		time.Sleep(600 * time.Millisecond)
		k, err := keys.ParseKey("Backspace")
		if err != nil || !s.term.Key(k) {
			t.Fatalf("Key Backspace failed: %v", err)
		}
		s.settle()
		txt := s.waitShellText("OUTPUT")
		if !strings.Contains(txt, "OUTPUT\nab") || strings.Contains(txt, "abc") || strings.Contains(txt, "OUPUT") {
			t.Fatalf("Backspace hit wrong text during async shell output:\n%q", txt)
		}
	})

	t.Run("midline type and kill line during output", func(t *testing.T) {
		s := newSendSession(t, image.Pt(60, 20), map[string]string{"a.txt": "one\n"}, []string{"a.txt"})
		s.term.Command("W sleep 0.4; echo OUTPUT; cat")
		time.Sleep(150 * time.Millisecond)
		s.settle()
		s.term.Type("ac")
		s.settle()
		// Move cursor between 'a' and 'c' (no ShellTypeAtEnd).
		s.press("Left")
		time.Sleep(600 * time.Millisecond)
		s.term.Type("b")
		s.settle()
		txt := s.waitShellText("OUTPUT")
		if !strings.Contains(txt, "OUTPUT\nabc") {
			t.Fatalf("mid-line type hit wrong offset during async shell output:\n%q", txt)
		}
	})

	t.Run("backspace during scrollback trim", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.WriteFile("a.txt", []byte("one\n"), 0o666); err != nil {
			t.Fatal(err)
		}
		s := &sendSession{
			t:    t,
			link: link.New(nil),
			done: make(chan string, 1),
			dir:  dir,
			msec: 1000,
		}
		s.term = term.New(term.Config{
			Measurer:  cells.Measurer{},
			Metrics:   term.CellMetrics,
			Screen:    image.Rectangle{Max: image.Pt(60, 20)},
			Send:      s.link.Send,
			Clipboard: s,
			Keys:      sendKeysTable(),
		})
		limit := int64(200)
		go func() {
			status := core.Run(core.Config{
				Files:         []string{"a.txt"},
				Shell:         "/bin/sh",
				WinShell:      "/bin/sh",
				WinScrollback: &limit,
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

		s.term.Command("W sleep 0.4; seq 1 40; echo TAIL; cat")
		time.Sleep(150 * time.Millisecond)
		s.settle()
		s.term.Type("xyz")
		s.settle()
		// Wait for seq + TAIL + scrollback trim on the host before
		// the terminal reads it.
		time.Sleep(700 * time.Millisecond)
		k, err := keys.ParseKey("Backspace")
		if err != nil || !s.term.Key(k) {
			t.Fatalf("Key Backspace failed: %v", err)
		}
		s.settle()
		txt := s.waitShellText("TAIL")
		if !strings.Contains(txt, "TAIL\nxy") || strings.Contains(txt, "xyz") {
			t.Fatalf("Backspace hit wrong offset during scrollback trim:\n%q", txt)
		}
	})
}
