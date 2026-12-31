//go:build unix

package core_test

import (
	"bytes"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/cells"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/proto"
	"github.com/ixtenu/gamgee/internal/session"
	"github.com/ixtenu/gamgee/internal/term"
)

const winSleepHelperEnv = "GAMGEE_CORE_WIN_TEST_SLEEP"

var winTestExe string

func TestMain(m *testing.M) {
	if os.Getenv(winSleepHelperEnv) != "" {
		_, _ = os.Stdout.WriteString("SLEEPING_NOW\n")
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		exe, _ = filepath.Abs(os.Args[0])
	}
	winTestExe = exe
	os.Exit(m.Run())
}

type winHarness struct {
	t    *testing.T
	link *link.Link
	term *term.Term
	done chan string
	dir  string
}

func newWinHarness(t *testing.T, cfg core.Config, openFn func(text, file string)) *winHarness {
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
	if cfg.WinShell == "" {
		cfg.WinShell = "/bin/sh"
	}
	if cfg.Shell == "" {
		cfg.Shell = "/bin/sh"
	}
	h := &winHarness{
		t:    t,
		link: link.New(nil),
		done: make(chan string, 1),
		dir:  dir,
	}
	h.term = term.New(term.Config{
		Measurer: cells.Measurer{},
		Metrics:  term.CellMetrics,
		Screen:   image.Rect(0, 0, 80, 24),
		Send:     h.link.Send,
		Open:     openFn,
	})
	go func() {
		status := core.Run(cfg, h.link.Host(), h.link.Host(), os.Stderr)
		h.link.Done()
		h.done <- status
	}()
	t.Cleanup(func() {
		h.link.Close()
		select {
		case <-h.done:
		case <-time.After(10 * time.Second):
			t.Error("host did not exit")
		}
	})
	h.settle()
	return h
}

func (h *winHarness) settle() {
	h.t.Helper()
	for {
		h.link.WaitIdle()
		data := h.link.Recv()
		if len(data) == 0 {
			break
		}
		h.term.HostData(data)
	}
	for _, e := range h.term.Errors() {
		h.t.Errorf("terminal error: %s", e)
	}
}

func (h *winHarness) screen() string {
	return cells.Render(h.term.Scene()).String()
}

func (h *winHarness) waitScreen(substr string) string {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		h.settle()
		sc := h.screen()
		if strings.Contains(sc, substr) {
			return sc
		}
		time.Sleep(15 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for %q on screen:\n%s", substr, h.screen())
	return ""
}

// waitScreenFlood pumps host messages without waiting for the link to go quiet,
// for commands whose continuous output would keep settle looping indefinitely.
func (h *winHarness) waitScreenFlood(substr string) string {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data := h.link.Recv(); len(data) > 0 {
			h.term.HostData(data)
		}
		sc := h.screen()
		if strings.Contains(sc, substr) {
			return sc
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for %q on screen:\n%s", substr, h.screen())
	return ""
}

func (h *winHarness) waitFiles(pred func([]term.File) bool, desc string) []term.File {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		h.settle()
		fs := h.term.Files()
		if pred(fs) {
			return fs
		}
		time.Sleep(15 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for %s; files = %+v", desc, h.term.Files())
	return nil
}

func (h *winHarness) pressKey(spec string) {
	h.t.Helper()
	k, err := keys.ParseKey(spec)
	if err != nil {
		h.t.Fatalf("ParseKey(%q): %v", spec, err)
	}
	h.term.Key(k)
	h.settle()
}

func (h *winHarness) cmd(s string) {
	h.term.Command(s)
	h.settle()
}

func TestWinRejectedModes(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("HISTFILE", "")

	// Stream mode (-S) rejects W.
	var out, errb bytes.Buffer
	status := core.Run(core.Config{
		Stream:  true,
		Scripts: []core.ScriptSource{{Value: "W echo hi"}},
	}, strings.NewReader("hello\n"), &out, &errb)
	if status == "0" || !strings.Contains(errb.String(), "not allowed in stream mode") {
		t.Fatalf("-S W = (%q, %q); want error mentioning stream mode", status, errb.String())
	}

	// Terminal without FeatureShell (-R / classic samterm) rejects W.
	l := link.New(nil)
	done := make(chan string, 1)
	go func() {
		done <- core.Run(core.Config{}, l.Host(), l.Host(), os.Stderr)
		l.Done()
	}()
	defer func() {
		l.Close()
		<-done
	}()

	// Minimal protocol handshake without FeatureShell: Tversion(2),
	// Tstartcmdfile(1), then Ttype("W\n").
	sendMsg := func(typ proto.Tmesg, payload []byte) {
		msg := make([]byte, 3+len(payload))
		msg[0] = byte(typ)
		msg[1] = byte(len(payload))
		msg[2] = byte(len(payload) >> 8)
		copy(msg[3:], payload)
		l.Send(msg)
	}
	sendMsg(proto.Tversion, []byte{2, 0})
	sendMsg(proto.Tstartcmdfile, make([]byte, 8))
	l.WaitIdle()
	_ = l.Recv()
	sendMsg(proto.Tack, nil)
	l.WaitIdle()
	_ = l.Recv()

	// Send Ttype(tag=0, p0=0, "W\n\0").
	p := []byte{0, 0, 0, 0, 0, 0, 'W', '\n', 0}
	sendMsg(proto.Ttype, p)
	l.WaitIdle()
	got := string(l.Recv())
	if !strings.Contains(got, "terminal does not support shell windows") {
		t.Fatalf("expected unsupported-shell error in host response, got %q", got)
	}
}

func TestWinCommandEnvAndExitNotice(t *testing.T) {
	h := newWinHarness(t, core.Config{}, nil)
	if err := os.WriteFile("note.txt", []byte("hi\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	h.cmd("B note.txt")

	// W cmd exports dumb-terminal variables and $samfile, prints output,
	// and appends [exit] while keeping the window open.
	h.cmd(`W printf 'ENV:%s:%s:%s:%s:%s\n' "$TERM" "$CLICOLOR" "$NO_COLOR" "$PAGER" "$samfile"`)
	sc := h.waitScreen("[exit]")
	if !strings.Contains(sc, "ENV:dumb:0:1:cat:note.txt") {
		t.Fatalf("missing expected env output:\n%s", sc)
	}
	fs := h.term.Files()
	foundExited := false
	for _, f := range fs {
		if strings.HasPrefix(f.Name, "!printf") && strings.Contains(f.Name, "[exit]") {
			foundExited = true
		}
	}
	if !foundExited {
		t.Fatalf("exited W cmd missing [exit] in Files(): %+v", fs)
	}

	// Non-zero exit prints [exit status N] and [exit N] in menu-3.
	h.cmd("W sh -c 'echo FAILING; exit 7'")
	sc = h.waitScreen("[exit status 7]")
	if !strings.Contains(sc, "FAILING") {
		t.Fatalf("missing FAILING output:\n%s", sc)
	}
	h.waitFiles(func(fs []term.File) bool {
		for _, f := range fs {
			if strings.Contains(f.Name, "[exit 7]") {
				return true
			}
		}
		return false
	}, "[exit 7] in file list")
}

func TestWinInteractiveEchoCancelPWDAndComplete(t *testing.T) {
	h := newWinHarness(t, core.Config{}, nil)
	if err := os.Mkdir("sub", 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("sub", "unique_target.txt"), []byte("ok\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	// Bare W opens and focuses immediately: typing goes straight to shell.
	h.cmd("W")
	// Verify focus moved to the shell window.
	if sc := h.term.Scene(); len(sc.Windows) < 2 || !sc.Windows[len(sc.Windows)-1].Shell || !sc.Windows[len(sc.Windows)-1].Current {
		t.Fatalf("expected new shell window to be focused, windows = %+v", sc.Windows)
	}
	h.waitScreen("$ ")

	// Run a command; echo cancellation should prevent duplicate command echo.
	h.term.Type("printf 'RES_%s\\n' GAMGEE\n")
	sc := h.waitScreen("RES_GAMGEE")
	if count := strings.Count(sc, "printf 'RES_%s\\n' GAMGEE"); count != 1 {
		t.Errorf("command appeared %d times (expected 1, echo-canceled):\n%s", count, sc)
	}

	// cd updates live PWD in menu-3 label.
	h.term.Type("cd sub\n")
	h.waitFiles(func(fs []term.File) bool {
		for _, f := range fs {
			if strings.HasPrefix(f.Name, "$ ") && strings.HasSuffix(f.Name, "/sub") {
				return true
			}
		}
		return false
	}, "shell PWD updated to .../sub")

	// C-f completes filenames relative to the shell's live PWD (sub/).
	h.term.Type("cat unique_")
	h.settle()
	h.pressKey("C-f")
	sc = h.waitScreen("cat unique_target.txt")
	if !strings.Contains(sc, "cat unique_target.txt") {
		t.Fatalf("C-f did not complete against shell PWD:\n%s", sc)
	}

	// C-d sends EOF and exits the interactive shell cleanly.
	h.pressKey("C-u")
	h.pressKey("C-d")
	h.waitScreen("[exit]")
}

func TestWinAsyncOutputPreservesUncommittedTyping(t *testing.T) {
	h := newWinHarness(t, core.Config{}, nil)
	h.cmd("W")
	h.waitScreen("$ ")
	// Start a background delayed output, wait until the shell has accepted
	// the command, then type uncommitted text before ASYNC_MSG arrives.
	h.term.Type("(sleep 0.25; printf '%s_%s\\n' ASYNC MSG) &\n")
	h.waitScreen("(sleep 0.25; printf '%s_%s\\n' ASYNC MSG) &")
	h.term.Type("printf '%s_%s\\n' AFTER ASYNC")
	h.settle()

	sc := h.waitScreen("ASYNC_MSG")
	idxAsync := strings.Index(sc, "ASYNC_MSG")
	idxTyped := strings.Index(sc, "printf '%s_%s\\n' AFTER ASYNC")
	if idxAsync < 0 || idxTyped < 0 || idxAsync > idxTyped {
		t.Fatalf("expected ASYNC_MSG before uncommitted typing:\n%s", sc)
	}

	// Pressing Return submits the preserved uncommitted line.
	h.term.Type("\n")
	h.waitScreen("AFTER_ASYNC")
}

func TestWinPasswordModeNoEchoAndBackspace(t *testing.T) {
	h := newWinHarness(t, core.Config{}, nil)
	h.cmd("W")
	h.waitScreen("$ ")
	// Enter canonical no-echo mode, print a prompt only after stty -echo
	// takes effect, read one line, restore echo, and print the result.
	h.term.Type("stty -echo; printf '%s: ' PASSWD; read secret; stty echo; printf '\\nGOT=%s\\n' \"$secret\"\n")
	h.waitScreen("PASSWD:")

	h.term.Type("xy")
	h.settle()
	h.pressKey("Backspace")
	h.term.Type("z123\n")
	sc := h.waitScreen("GOT=xz123")
	// Secret must not have been echoed at the prompt line.
	for line := range strings.SplitSeq(sc, "\n") {
		if strings.Contains(line, "PASSWD:") && (strings.Contains(line, "xy") || strings.Contains(line, "z123")) {
			t.Errorf("password leaked on prompt line: %q", line)
		}
	}
}

func TestWinInterruptAndSnarf(t *testing.T) {
	h := newWinHarness(t, core.Config{}, nil)
	h.cmd("W")
	h.waitScreen("$ ")
	// Launch a foreground child that announces readiness and blocks without
	// exec'ing again, so it cannot lose SIGINT across a subshell's
	// signal-reset / execve window (such as OpenBSD ksh's restoresigs).
	quotedExe := "'" + strings.ReplaceAll(winTestExe, "'", `'\''`) + "'"
	h.term.Type(winSleepHelperEnv + "=1 " + quotedExe + "\n")
	h.waitScreen("SLEEPING_NOW")

	// Empty selection + C-c sends SIGINT to the foreground process.
	h.pressKey("C-c")
	// Wait for the shell prompt to return before typing the next command so
	// shells that reset the TTY with TCSAFLUSH on returning to their line
	// editor (such as illumos ksh93) do not discard input typed mid-signal.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.settle()
		sc := h.screen()
		if i := strings.Index(sc, "SLEEPING_NOW"); i >= 0 && strings.Contains(sc[i+len("SLEEPING_NOW"):], "$ ") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	h.term.Type("printf '%s_%s\\n' AFTER INTR\n")
	h.waitScreen("AFTER_INTR")
}

func TestWinBlockedWriteInterrupt(t *testing.T) {
	h := newWinHarness(t, core.Config{}, nil)
	h.cmd("W stty -echo -icanon; echo READY; exec sleep 10")
	h.waitScreen("█READY")
	h.term.PasteText(strings.Repeat("abcdef", 10000))
	h.settle()
	h.term.Type("\n")
	h.settle()
	time.Sleep(150 * time.Millisecond)

	// Control-C must not hang the host behind the stalled PTY write, and
	// must interrupt sleep well before its 10-second duration elapses.
	done := make(chan struct{})
	go func() {
		h.pressKey("C-c")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Control-C hung the host behind a blocked shell write")
	}
	h.waitScreen("[exit status")
}

func TestWinScrollbackTrim(t *testing.T) {
	capBytes := int64(2048)
	h := newWinHarness(t, core.Config{WinScrollback: &capBytes}, nil)
	h.cmd(`W awk 'BEGIN{for(i=1;i<=300;i++) printf "row-%04d-0123456789\n", i}'`)
	h.waitScreen("[exit]")

	// Write the shell transcript to a file and inspect its length and lines.
	h.cmd("w transcript.txt")
	data, err := os.ReadFile(filepath.Join(h.dir, "transcript.txt"))
	if err != nil {
		t.Fatalf("reading transcript.txt: %v", err)
	}
	text := string(data)
	if strings.Contains(text, "row-0001-") {
		t.Errorf("oldest line row-0001 was not trimmed (len=%d)", len(text))
	}
	if !strings.Contains(text, "row-0300-") {
		t.Errorf("newest line row-0300 missing from transcript:\n%s", text)
	}
	// Trim must land on a newline boundary: first line starts with "row-".
	if !strings.HasPrefix(text, "row-") {
		t.Errorf("transcript did not trim on a newline boundary; starts with %q", text[:min(len(text), 40)])
	}
}

func TestWinExclusionsAndCloseHangup(t *testing.T) {
	h := newWinHarness(t, core.Config{}, nil)
	if err := os.WriteFile("a.txt", []byte("alpha\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	h.cmd("B a.txt")
	h.cmd("W sh -c 'echo $$ > child.pid; printf \"%s_%s\\n\" CHILD UP; exec sleep 30'")
	h.waitScreen("CHILD_UP")

	// X skips shell windows (changes only a.txt).
	h.cmd("X/a\\.txt/ ,c/BETA\\n/")
	h.cmd("X/.*/ w")
	// Note: X/.*/ w must skip the shell window instead of erroring ?no file name.
	if got, err := os.ReadFile(filepath.Join(h.dir, "a.txt")); err != nil || string(got) != "BETA\n" {
		t.Fatalf("a.txt = %q, %v; want BETA\\n", got, err)
	}

	// Shell window is current: w without path errors, e and f are rejected.
	h.cmd("w")
	h.waitScreen("?no file name")
	h.cmd("e a.txt")
	h.waitScreen("?e is not allowed in a shell window")
	h.cmd("f renamed.txt")
	h.waitScreen("?f cannot rename a shell window")

	// Explicit w path writes the transcript.
	h.cmd("w out.txt")
	if got, err := os.ReadFile(filepath.Join(h.dir, "out.txt")); err != nil || !strings.Contains(string(got), "CHILD_UP") {
		t.Fatalf("out.txt = %q, %v; want CHILD_UP", got, err)
	}

	// D closes the shell window and sends SIGHUP to its child process.
	pidBytes, err := os.ReadFile(filepath.Join(h.dir, "child.pid"))
	if err != nil {
		t.Fatalf("reading child.pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
	if err != nil {
		t.Fatalf("parsing child.pid %q: %v", pidBytes, err)
	}
	h.cmd("D")

	// Wait for the child process to terminate after SIGHUP.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return // gone!
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("child pid %d still alive after closing shell window", pid)
}

func TestWinSessionSaveAndLoad(t *testing.T) {
	h := newWinHarness(t, core.Config{}, nil)
	if err := os.Mkdir("work", 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("a.txt", []byte("hello\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	h.cmd("B a.txt")

	// 1) Running interactive shell in work/ (should be saved).
	h.cmd("W")
	h.waitScreen("$ ")
	h.term.Type("cd work\n")
	h.waitFiles(func(fs []term.File) bool {
		for _, f := range fs {
			if strings.HasPrefix(f.Name, "$ ") && strings.HasSuffix(f.Name, "/work") {
				return true
			}
		}
		return false
	}, "shell PWD updated to work")

	// 2) Running W cmd (should NOT be saved).
	h.cmd("W sh -c 'printf \"%s_%s\\n\" CMD ALIVE; exec sleep 30'")
	h.waitScreen("CMD_ALIVE")

	// 3) Exited W cmd (should NOT be saved).
	h.cmd("W echo EXITED_CMD")
	h.waitScreen("[exit]")

	sessPath := filepath.Join(h.dir, "sess.toml")
	h.cmd("S " + sessPath)

	sess, warnings, err := session.Read(sessPath)
	if err != nil {
		t.Fatalf("session.Read: %v", err)
	}
	if len(warnings) > 0 {
		t.Errorf("unexpected session warnings: %v", warnings)
	}
	if len(sess.Shells) != 1 {
		t.Fatalf("len(sess.Shells) = %d, want 1 (%+v)", len(sess.Shells), sess.Shells)
	}
	wantDir := filepath.Join(h.dir, "work")
	if sess.Shells[0].Dir != wantDir {
		t.Errorf("sess.Shells[0].Dir = %q, want %q", sess.Shells[0].Dir, wantDir)
	}
	shellWins := 0
	for _, w := range sess.Windows {
		if w.Shell != nil && *w.Shell == 0 {
			shellWins++
		}
	}
	if shellWins != 1 {
		t.Errorf("shell windows in session = %d, want 1", shellWins)
	}

	// Restore the session in a fresh editor and verify the interactive shell
	// respawns in work/.
	h2 := newWinHarness(t, core.Config{Session: sess}, nil)
	h2.waitFiles(func(fs []term.File) bool {
		for _, f := range fs {
			if strings.HasPrefix(f.Name, "$ ") && strings.HasSuffix(f.Name, "/work") {
				return true
			}
		}
		return false
	}, "restored shell in work")

	// Click into the restored shell window (or focus it via scene) and run pwd.
	sc := h2.term.Scene()
	var shellWin *term.Window
	for i := range sc.Windows {
		if sc.Windows[i].Shell {
			shellWin = &sc.Windows[i]
			break
		}
	}
	if shellWin == nil {
		t.Fatalf("no shell window in restored scene: %+v", sc.Windows)
	}
	pt := image.Pt(shellWin.Text.Min.X+1, shellWin.Text.Min.Y+1)
	h2.term.Mouse(pt, keys.B1, 0, 100)
	h2.term.Mouse(pt, 0, 0, 110)
	h2.settle()
	h2.term.Type("echo \"DIR=$(basename \"$PWD\")\"\n")
	h2.waitScreen("DIR=work")
}

func TestWinConfigReload(t *testing.T) {
	small := int64(2048)
	reloaded := false
	h := newWinHarness(t, core.Config{
		ReloadConfig: func() (core.HostConfig, error) {
			reloaded = true
			return core.HostConfig{
				WinShell:      "/bin/sh",
				WinScrollback: &small,
			}, nil
		},
	}, nil)

	h.cmd("C")
	if !reloaded {
		t.Fatal("ReloadConfig was not called by C")
	}
	h.cmd(`W awk 'BEGIN{for(i=1;i<=300;i++) printf "r-%04d-0123456789\n", i}'`)
	h.waitScreen("[exit]")
	h.cmd("w trimmed.txt")
	data, err := os.ReadFile(filepath.Join(h.dir, "trimmed.txt"))
	if err != nil {
		t.Fatalf("reading trimmed.txt: %v", err)
	}
	if strings.Contains(string(data), "r-0001-") {
		t.Errorf("reloaded scrollback limit did not trim oldest lines (len=%d)", len(data))
	}
}

func TestWinFloodResponsiveToInterruptAndStop(t *testing.T) {
	stop := make(chan struct{})
	h := newWinHarness(t, core.Config{Stop: stop}, nil)

	// Start a command that floods output continuously; C-c must interrupt
	// it promptly rather than livelocking inside drainShells.  Split the
	// output literal so waitScreenFlood matches awk's output rather than
	// the echoed W command, and avoid h.cmd/h.settle which waits for a
	// quiet link.
	h.term.Command(`W awk 'BEGIN{while(1)print "flood1" "-line-0123456789"}'`)
	h.waitScreenFlood("flood1-line-0123456789")

	// Send ShellSigIntr via C-c while output is flooding.
	k, err := keys.ParseKey("C-c")
	if err != nil {
		t.Fatal(err)
	}
	h.term.Key(k)
	h.waitScreenFlood("[exit")
	h.settle()

	// Now start another flood and verify closing Stop + Link (as StopHost
	// does) terminates promptly instead of timing out after 30s.
	h.term.Command(`W awk 'BEGIN{while(1)print "flood2" "-line-0123456789"}'`)
	h.waitScreenFlood("flood2-line-0123456789")
	close(stop)
	h.link.Close()
	select {
	case status := <-h.done:
		// Put status back so t.Cleanup's <-h.done succeeds too.
		h.done <- status
	case <-time.After(10 * time.Second):
		t.Fatal("host did not stop promptly while shell window flooded output")
	}
}

func TestWinPasswordPasteAndSingleEOF(t *testing.T) {
	h := newWinHarness(t, core.Config{}, nil)

	// 1. Pasting from the snarf buffer (Tpaste via C-v) into a shell window
	// in password mode (ECHO off) must send the snarfed text to the PTY
	// without inserting it into the buffer.
	if err := os.WriteFile(filepath.Join(h.dir, "pw.txt"), []byte("s3cr3t\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cmd("B pw.txt")
	h.cmd("1") // select "s3cr3t\n" in pw.txt
	h.pressKey("C-k")
	h.pressKey("C-c") // snarf "s3cr3t\n" into host snarfbuf
	h.pressKey("C-k")
	h.cmd(`W sh -c 'stty -echo; printf "%s: " PW_PROMPT; read pw; stty echo; printf "\nGOT=%s\n" "$pw"'`)
	h.waitScreen("PW_PROMPT:")
	h.pressKey("C-v")
	sc := h.waitScreen("GOT=s3cr3t")
	for line := range strings.SplitSeq(sc, "\n") {
		if strings.Contains(line, "PW_PROMPT:") && strings.Contains(line, "s3cr3t") {
			t.Errorf("password leaked into shell buffer: %q", line)
		}
	}

	// 2. C-d at a prompt without a trailing newline must send a single VEOF
	// so the foreground cat exits while the parent shell survives.
	h.cmd(`W sh -c 'printf "%s " PROMPT_EOF; cat; printf "%s_%s\n" AFTER CAT'`)
	h.waitScreen("PROMPT_EOF ")
	h.pressKey("C-d")
	h.waitScreen("AFTER_CAT")
}

func TestWinWriteNoTidy(t *testing.T) {
	h := newWinHarness(t, core.Config{}, nil)
	h.cmd(`W sh -c 'printf "trailing   "; read x; printf "DONE_%s\n" "$x"'`)
	h.waitScreen("trailing   ")

	// Writing a shell window to a file with trim/finalnl enabled must not
	// tidy/mutate the live shell buffer or corrupt outpt.
	h.cmd("o trim finalnl")
	h.cmd("w dump.txt")
	h.term.Type("OK\n")
	h.waitScreen("DONE_OK")
}

func TestWinShellWindowLookupPrecedence(t *testing.T) {
	h := newWinHarness(t, core.Config{}, nil)

	// Put the shell window in a subdirectory named "proj" so its displayed
	// name is "$ .../proj", and open a regular file "other/proj.go".
	projDir := filepath.Join(h.dir, "proj")
	otherDir := filepath.Join(h.dir, "other")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "proj.go"), []byte("package proj\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	h.cmd("cd proj")
	h.cmd(`W sh -c 'echo SHELL_READY; sleep 30'`)
	h.waitScreen("SHELL_READY")
	h.cmd("cd ..")
	h.cmd("B other/proj.go")

	// Fuzzy "b proj" must prefer regular file "other/proj.go" over the shell
	// window whose basename is "proj".
	h.cmd("b proj")
	h.cmd("P")
	h.waitScreen("other/proj.go")

	// File address "proj" must match only the regular file (no Emanyfiles
	// collision with the shell window).
	h.cmd(`"proj"1p`)
	h.waitScreen("package proj")

	// When no regular file matches, fuzzy "b !" still switches to the shell.
	h.cmd("b !")
	h.cmd("P")
	h.waitScreen("!sh")
}
