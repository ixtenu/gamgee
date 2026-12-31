//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/rescue"
)

func openTestPTY(t *testing.T, cols, rows uint16) (master, slave *os.File) {
	t.Helper()
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	master = os.NewFile(uintptr(mfd), "/dev/ptmx")
	t.Cleanup(func() { master.Close() })

	var unlock int32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		t.Fatalf("TIOCSPTLCK: %v", errno)
	}
	var ptn uint32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCGPTN, uintptr(unsafe.Pointer(&ptn))); errno != 0 {
		t.Fatalf("TIOCGPTN: %v", errno)
	}
	slavePath := fmt.Sprintf("/dev/pts/%d", ptn)
	sfd, err := unix.Open(slavePath, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open %s: %v", slavePath, err)
	}
	slave = os.NewFile(uintptr(sfd), slavePath)
	t.Cleanup(func() { slave.Close() })

	ws := &unix.Winsize{Row: rows, Col: cols}
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, ws); err != nil {
		t.Fatalf("TIOCSWINSZ: %v", err)
	}
	return master, slave
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func waitForContains(t *testing.T, b *syncBuf, substr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(b.String(), substr) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q; output so far:\n%q", substr, b.String())
}

func waitPTYRaw(t *testing.T, fd uintptr, out *syncBuf) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := unix.IoctlGetTermios(int(fd), unix.TCGETS)
		if err == nil && cur.Lflag&(unix.ICANON|unix.ECHO) == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for raw mode; output:\n%q", out.String())
}

// waitPTYPrompt waits until lineedit has entered raw mode at least n times,
// observed via the bracketed-paste enable sequence emitted after setTermios.
func waitPTYPrompt(t *testing.T, out *syncBuf, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Count(out.String(), "\x1b[?2004h") >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for raw prompt %d; output:\n%q", n, out.String())
}

func TestLineModeInteractivePTY(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("TERM", "xterm-256color")

	fPath := filepath.Join(dir, "notes.txt")
	writeFile(t, fPath, "hello world\n")

	master, slave := openTestPTY(t, 80, 24)
	orig, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}

	var ptyOut syncBuf
	go func() {
		buf := make([]byte, 1024)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				_, _ = ptyOut.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	done := make(chan int, 1)
	go func() {
		done <- run([]string{"-d", "notes.txt"}, slave, slave, slave)
	}()

	waitForContains(t, &ptyOut, " -. notes.txt")
	waitPTYPrompt(t, &ptyOut, 1)

	send := func(s string) {
		t.Helper()
		if _, err := master.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Type "s/world/gamge/" with a typo, move left twice with arrow keys,
	//    insert 'e', press Ctrl-A to prepend ',', and press Enter.
	send("s/world/gamge/\x1b[D\x1b[De\x01,\r")
	waitPTYPrompt(t, &ptyOut, 2)
	// 2. Type a bogus line and cancel it with Ctrl-C (must not exit or print ?interrupt).
	send("garbage\x03")
	waitPTYPrompt(t, &ptyOut, 3)
	// 3. Start multi-line append, type a line, cancel with Ctrl-C -> ?interrupt.
	send("a\r")
	waitPTYPrompt(t, &ptyOut, 4)
	send("abort me\x03")
	waitForContains(t, &ptyOut, "?interrupt")
	waitPTYPrompt(t, &ptyOut, 5)
	// 4. Print buffer to confirm substitution worked and aborted append did not.
	send(",p\r")
	waitForContains(t, &ptyOut, "hello gamgee")
	waitPTYPrompt(t, &ptyOut, 6)
	// 5. Recall ",s/world/gamgee/" using Ctrl-R, jump to end, change gamgee->sam.
	send("\x12gamgee\x05\x1b\x7f\x1b\x7fgamgee/sam/\r")
	waitPTYPrompt(t, &ptyOut, 7)
	// 6. First Ctrl-D on dirty file warns ?changed files without exiting.
	send("\x04")
	waitForContains(t, &ptyOut, "?changed files")
	waitPTYPrompt(t, &ptyOut, 8)
	// 7. Write file and exit cleanly with Ctrl-D.
	send("w\r")
	waitPTYPrompt(t, &ptyOut, 9)
	send("\x04")

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("gamgee -d exited %d; pty output:\n%q", code, ptyOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("gamgee -d did not exit; pty output:\n%q", ptyOut.String())
	}

	data, err := os.ReadFile(fPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello sam\n" {
		t.Errorf("file contents = %q, want %q", string(data), "hello sam\n")
	}

	// Terminal must be restored to cooked mode after exit.
	after, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	if after.Lflag != orig.Lflag {
		t.Errorf("after exit Lflag = %#x, want restored %#x", after.Lflag, orig.Lflag)
	}
}

func TestLineModeRedirectedStdoutAndDumbTerm(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", "")

	writeFile(t, filepath.Join(dir, "f.txt"), "alpha\nbeta\n")

	// When stdout is redirected (not a TTY) while stdin and stderr are a
	// TTY, line editing echoes go to stderr so stdout gets only p's output.
	t.Run("redirected_stdout_clean", func(t *testing.T) {
		t.Setenv("TERM", "xterm-256color")
		master, slave := openTestPTY(t, 80, 24)
		var ptyOut syncBuf
		go func() {
			buf := make([]byte, 1024)
			for {
				n, err := master.Read(buf)
				if n > 0 {
					_, _ = ptyOut.Write(buf[:n])
				}
				if err != nil {
					return
				}
			}
		}()

		var stdout bytes.Buffer
		done := make(chan int, 1)
		go func() {
			done <- run([]string{"-d", "f.txt"}, slave, &stdout, slave)
		}()

		waitForContains(t, &ptyOut, " -. f.txt")
		waitPTYPrompt(t, &ptyOut, 1)
		// Edit "2" -> "1,2p" using Ctrl-A, Ctrl-E.
		if _, err := master.Write([]byte("2\x011,\x05p\r")); err != nil {
			t.Fatal(err)
		}
		waitPTYPrompt(t, &ptyOut, 2)
		if _, err := master.Write([]byte("\x04")); err != nil {
			t.Fatal(err)
		}
		select {
		case code := <-done:
			if code != 0 {
				t.Fatalf("code = %d", code)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for gamgee -d")
		}
		if stdout.String() != "alpha\nbeta\n" {
			t.Errorf("redirected stdout = %q, want %q", stdout.String(), "alpha\nbeta\n")
		}
	})

	// TERM=dumb disables interactive line editing cleanly.
	t.Run("term_dumb_disables_lineedit", func(t *testing.T) {
		t.Setenv("TERM", "dumb")
		_, slave := openTestPTY(t, 80, 24)
		if ed := openLineEditor(slave, slave, slave); ed != nil {
			ed.Close()
			t.Errorf("openLineEditor with TERM=dumb returned non-nil")
		}
	})
}

const (
	lineHelperEnv     = "GAMGEE_LINE_HELPER"
	lineHelperArgsEnv = "GAMGEE_LINE_ARGS"
	lineHelperIdleEnv = "GAMGEE_LINE_SAVE_IDLE"
)

// TestLineModeHelper runs gamgee's run() inside a subprocess with a controlling
// PTY so signal, hangup, and periodic-save tests can exercise real OS behavior.
func TestLineModeHelper(t *testing.T) {
	if os.Getenv(lineHelperEnv) == "" {
		return
	}
	var args []string
	if raw := os.Getenv(lineHelperArgsEnv); raw != "" {
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			fmt.Fprintf(os.Stderr, "bad helper args: %v\n", err)
			os.Exit(2)
		}
	}
	if d := os.Getenv(lineHelperIdleEnv); d != "" {
		dur, err := time.ParseDuration(d)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bad helper idle: %v\n", err)
			os.Exit(2)
		}
		lineSaveIdle = dur
	}
	os.Exit(run(args, os.Stdin, os.Stdout, os.Stderr))
}

type ptyProc struct {
	t       *testing.T
	cmd     *exec.Cmd
	master  *os.File
	slave   *os.File
	orig    *unix.Termios
	out     syncBuf
	done    chan struct{}
	exitErr error
}

func startLineSubprocess(t *testing.T, dir, term string, idle time.Duration, args ...string) *ptyProc {
	t.Helper()
	master, slave := openTestPTY(t, 80, 24)
	orig, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	rawArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestLineModeHelper$")
	cmd.Dir = dir
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"XDG_CONFIG_HOME=" + filepath.Join(dir, "config"),
		"XDG_STATE_HOME=",
		"TERM=" + term,
		lineHelperEnv + "=1",
		lineHelperArgsEnv + "=" + string(rawArgs),
	}
	if idle > 0 {
		env = append(env, lineHelperIdleEnv+"="+idle.String())
	}
	cmd.Env = env
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
	p := &ptyProc{
		t:      t,
		cmd:    cmd,
		master: master,
		slave:  slave,
		orig:   orig,
		done:   make(chan struct{}),
	}
	go func() {
		buf := make([]byte, 1024)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				_, _ = p.out.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		p.exitErr = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			_ = cmd.Process.Kill()
			<-p.done
		}
	})
	return p
}

func (p *ptyProc) send(s string) {
	p.t.Helper()
	if _, err := p.master.Write([]byte(s)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *ptyProc) waitRaw() {
	p.t.Helper()
	waitPTYRaw(p.t, p.slave.Fd(), &p.out)
}

func (p *ptyProc) waitExit() int {
	p.t.Helper()
	select {
	case <-p.done:
		if p.exitErr == nil {
			return 0
		}
		var ee *exec.ExitError
		if errors.As(p.exitErr, &ee) {
			return ee.ExitCode()
		}
		p.t.Fatalf("unexpected wait error: %v", p.exitErr)
		return -1
	case <-time.After(10 * time.Second):
		p.t.Fatalf("timed out waiting for subprocess exit; output:\n%q", p.out.String())
		return -1
	}
}

func (p *ptyProc) checkCooked() {
	p.t.Helper()
	after, err := unix.IoctlGetTermios(int(p.slave.Fd()), unix.TCGETS)
	if err != nil {
		p.t.Fatal(err)
	}
	if after.Lflag != p.orig.Lflag {
		p.t.Errorf("after exit Lflag = %#x, want restored %#x", after.Lflag, p.orig.Lflag)
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for file %s", path)
}

func readSingleSavedFile(t *testing.T, base, wantName string) string {
	t.Helper()
	dirs := rescue.Pending(base)
	if len(dirs) != 1 {
		t.Fatalf("Pending(%s) = %q, want 1 save", base, dirs)
	}
	s, err := rescue.Read(dirs[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Files) != 1 || s.Files[0].Name != wantName {
		t.Fatalf("saved files = %+v, want [%s]", s.Files, wantName)
	}
	data, err := os.ReadFile(s.TextPath(s.Files[0]))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestLineModeSignals(t *testing.T) {
	for _, tc := range []struct {
		name string
		sig  syscall.Signal
	}{
		{"sigterm_idle", syscall.SIGTERM},
		{"sighup_idle", syscall.SIGHUP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if real, err := filepath.EvalSymlinks(dir); err == nil {
				dir = real
			}
			fPath := filepath.Join(dir, "notes.txt")
			writeFile(t, fPath, "hello\n")
			base := filepath.Join(dir, ".local", "state", "gamgee")

			p := startLineSubprocess(t, dir, "xterm-256color", 0, "-d", "notes.txt")
			waitForContains(t, &p.out, " -. notes.txt")
			p.waitRaw()
			p.send("$a/unsaved\\n/\r")
			waitForContains(t, &p.out, "$a/unsaved\\n/")
			p.send("=\r")
			waitForContains(t, &p.out, "2; #6,#14")
			p.waitRaw()

			if err := p.cmd.Process.Signal(tc.sig); err != nil {
				t.Fatal(err)
			}
			if code := p.waitExit(); code != 1 {
				t.Fatalf("exit code = %d, want 1; output:\n%q", code, p.out.String())
			}
			p.checkCooked()
			waitForContains(t, &p.out, "gamgee: unwritten changes saved in ")
			waitForContains(t, &p.out, "gamgee: "+tc.sig.String())
			if got := readSingleSavedFile(t, base, fPath); got != "hello\nunsaved\n" {
				t.Errorf("saved text = %q, want %q", got, "hello\nunsaved\n")
			}
		})
	}

	t.Run("pty_hangup_saves", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		fPath := filepath.Join(dir, "notes.txt")
		writeFile(t, fPath, "hello\n")
		base := filepath.Join(dir, ".local", "state", "gamgee")

		p := startLineSubprocess(t, dir, "xterm-256color", 0, "-d", "notes.txt")
		waitForContains(t, &p.out, " -. notes.txt")
		p.waitRaw()
		p.send("$a/hup\\n/\r=\r")
		waitForContains(t, &p.out, "2; #6,#10")
		p.waitRaw()

		// Closing master disconnects the PTY (SIGHUP + POLLHUP).
		p.master.Close()
		if code := p.waitExit(); code == 0 {
			t.Fatalf("exit code = 0 after PTY hangup, want non-zero")
		}
		if got := readSingleSavedFile(t, base, fPath); got != "hello\nhup\n" {
			t.Errorf("saved text = %q, want %q", got, "hello\nhup\n")
		}
	})

	t.Run("sigterm_during_pipe_rescues_pre_pipe", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		fPath := filepath.Join(dir, "notes.txt")
		writeFile(t, fPath, "hello\n")
		base := filepath.Join(dir, ".local", "state", "gamgee")
		ready := filepath.Join(dir, "ready")

		p := startLineSubprocess(t, dir, "xterm-256color", 0, "-d", "notes.txt")
		waitForContains(t, &p.out, " -. notes.txt")
		p.waitRaw()
		p.send("$a/keep\\n/\r")
		p.send(",|sh -c 'echo half; touch ready; sleep 30'\r")
		waitForFile(t, ready)

		start := time.Now()
		if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if code := p.waitExit(); code != 1 {
			t.Fatalf("exit code = %d, want 1; output:\n%q", code, p.out.String())
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("SIGTERM waited too long: %v", d)
		}
		p.checkCooked()
		if got := readSingleSavedFile(t, base, fPath); got != "hello\nkeep\n" {
			t.Errorf("saved text = %q, want pre-pipe %q", got, "hello\nkeep\n")
		}
	})

	t.Run("ctrl_c_interrupts_shell_and_continues", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		fPath := filepath.Join(dir, "notes.txt")
		writeFile(t, fPath, "hello\n")
		ready1 := filepath.Join(dir, "ready1")
		ready2 := filepath.Join(dir, "ready2")

		p := startLineSubprocess(t, dir, "xterm-256color", 0, "-d", "notes.txt")
		waitForContains(t, &p.out, " -. notes.txt")
		p.waitRaw()
		p.send("$a/keep\\n/\r")
		p.send("!sh -c 'touch ready1; sleep 30'\r")
		waitForFile(t, ready1)

		// Send Control-C over the controlling PTY (real kernel SIGINT).
		p.send("\x03")
		waitForContains(t, &p.out, "?interrupt")
		p.waitRaw()

		// Interrupting a pipe command must roll back partial output
		// and keep editing.
		p.send(",|sh -c 'echo half; touch ready2; sleep 30'\r")
		waitForFile(t, ready2)
		p.send("\x03")
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Count(p.out.String(), "?interrupt") >= 2 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if strings.Count(p.out.String(), "?interrupt") < 2 {
			t.Fatalf("did not get second ?interrupt; output:\n%q", p.out.String())
		}
		p.waitRaw()

		p.send("w\rq\r")
		if code := p.waitExit(); code != 0 {
			t.Fatalf("exit code = %d, want 0; output:\n%q", code, p.out.String())
		}
		data, err := os.ReadFile(fPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "hello\nkeep\n" {
			t.Errorf("file = %q, want %q", string(data), "hello\nkeep\n")
		}
	})

	t.Run("term_dumb_sigterm_and_ctrl_c", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		fPath := filepath.Join(dir, "notes.txt")
		writeFile(t, fPath, "hello\n")
		base := filepath.Join(dir, ".local", "state", "gamgee")
		ready := filepath.Join(dir, "ready")

		p := startLineSubprocess(t, dir, "dumb", 0, "-d", "notes.txt")
		waitForContains(t, &p.out, " -. notes.txt")

		// Ctrl-C at prompt interrupts cleanly without exiting.
		p.send("a\nabort\n")
		waitForContains(t, &p.out, "abort")
		p.send("\x03")
		waitForContains(t, &p.out, "?interrupt")

		// Ctrl-C during a shell command interrupts without exiting.
		p.send("!sh -c 'touch ready; sleep 30'\n")
		waitForFile(t, ready)
		p.send("\x03")
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Count(p.out.String(), "?interrupt") >= 2 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if strings.Count(p.out.String(), "?interrupt") < 2 {
			t.Fatalf("TERM=dumb did not get second ?interrupt; output:\n%q", p.out.String())
		}

		// Edit and send SIGTERM: must rescue and exit 1.
		p.send("$a/dumb\\n/\n=\n")
		waitForContains(t, &p.out, "2; #6,#11")
		if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if code := p.waitExit(); code != 1 {
			t.Fatalf("exit code = %d, want 1; output:\n%q", code, p.out.String())
		}
		if got := readSingleSavedFile(t, base, fPath); got != "hello\ndumb\n" {
			t.Errorf("saved text = %q, want %q", got, "hello\ndumb\n")
		}
	})

	t.Run("busy_non_shell_ctrl_c_and_sigterm", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		bigText := strings.Repeat(strings.Repeat("a", 60)+"\n", 25000)
		pat := strings.Repeat("(a|b)*", 14) + "z"
		fPath := filepath.Join(dir, "big.txt")
		writeFile(t, fPath, bigText)
		base := filepath.Join(dir, ".local", "state", "gamgee")
		ready1 := filepath.Join(dir, "ready1")
		ready2 := filepath.Join(dir, "ready2")

		p := startLineSubprocess(t, dir, "xterm-256color", 0, "-d", "big.txt")
		waitForContains(t, &p.out, " -. big.txt")
		p.waitRaw()
		p.send("$a/keep\\n/\r")

		// Ctrl-C during a slow regex search must interrupt promptly
		// without exiting.
		p.send("{\r!touch ready1\r/" + pat + "/\r}\r")
		waitForFile(t, ready1)
		time.Sleep(50 * time.Millisecond)
		start := time.Now()
		p.send("\x03")
		waitForContains(t, &p.out, "?interrupt")
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("Ctrl-C during slow search waited too long: %v", d)
		}
		if strings.Contains(p.out.String(), "?search") {
			t.Fatalf("search finished before Ctrl-C arrived; output:\n%q", p.out.String())
		}
		p.waitRaw()

		// SIGTERM during a large non-shell edit must stop promptly,
		// rescue the exact pre-command buffer, and exit 1.
		p.send("{\r!touch ready2\r,x/^/i/X/\r}\r")
		waitForFile(t, ready2)
		time.Sleep(50 * time.Millisecond)
		start = time.Now()
		if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if code := p.waitExit(); code != 1 {
			t.Fatalf("exit code = %d, want 1; output:\n%q", code, p.out.String())
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("SIGTERM during busy edit waited too long: %v", d)
		}
		p.checkCooked()
		if got := readSingleSavedFile(t, base, fPath); got != bigText+"keep\n" {
			t.Errorf("saved text len = %d, want pre-command len %d", len(got), len(bigText+"keep\n"))
		}
	})

	t.Run("double_sighup_still_rescues", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		fPath := filepath.Join(dir, "notes.txt")
		writeFile(t, fPath, "hello\n")
		base := filepath.Join(dir, ".local", "state", "gamgee")

		p := startLineSubprocess(t, dir, "xterm-256color", 0, "-d", "notes.txt")
		waitForContains(t, &p.out, " -. notes.txt")
		p.waitRaw()
		p.send("$a/saved\\n/\r")
		p.send("=\r")
		waitForContains(t, &p.out, "2; #6,#12")
		p.waitRaw()

		// Closing a terminal running an interactive shell often delivers two
		// SIGHUPs back-to-back; the second must not abort the rescue save.
		if err := p.cmd.Process.Signal(syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		_ = p.cmd.Process.Signal(syscall.SIGHUP)
		if code := p.waitExit(); code != 1 {
			t.Fatalf("exit code = %d, want 1; output:\n%q", code, p.out.String())
		}
		p.checkCooked()
		waitForContains(t, &p.out, "gamgee: unwritten changes saved in ")
		waitForContains(t, &p.out, "gamgee: hangup")
		if strings.Contains(p.out.String(), "gave up waiting") {
			t.Errorf("second SIGHUP aborted rescue save:\n%q", p.out.String())
		}
		if got := readSingleSavedFile(t, base, fPath); got != "hello\nsaved\n" {
			t.Errorf("saved text = %q, want %q", got, "hello\nsaved\n")
		}
	})

	t.Run("ctrl_z_session_leader_no_hang", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		fPath := filepath.Join(dir, "notes.txt")
		writeFile(t, fPath, "hello\n")

		// startLineSubprocess runs gamgee -d with Setsid: true (session leader,
		// orphaned process group).  Control-Z must be a no-op rather than
		// hanging forever waiting for SIGCONT.
		p := startLineSubprocess(t, dir, "xterm-256color", 0, "-d", "notes.txt")
		waitForContains(t, &p.out, " -. notes.txt")
		p.waitRaw()
		p.send("\x1a")
		p.send("=\r")
		waitForContains(t, &p.out, "1; #0")
		p.send("q\r")
		if code := p.waitExit(); code != 0 {
			t.Fatalf("exit code = %d, want 0; output:\n%q", code, p.out.String())
		}
	})

	t.Run("ctrl_z_bg_fg_preserves_cooked_mode", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		writeFile(t, filepath.Join(dir, "notes.txt"), "hello\n")
		jp := startJobCtlTUI(t, dir, filepath.Join(dir, "state"), 80, 24, "-d", "notes.txt")
		waitForContains(t, &jp.rawOut, " -. notes.txt")
		jp.waitRaw()

		// 1. Control-Z stops the job and restores cooked mode.
		jp.sendKeys("\x1a")
		wantTSTP := fmt.Sprintf("stopped %d", syscall.SIGTSTP)
		if ev := jp.waitEvent(); ev != wantTSTP {
			t.Fatalf("after ^Z: event = %q, want %q", ev, wantTSTP)
		}
		jp.checkCooked()

		// 2. Simulate shell taking foreground, entering raw mode (like bash
		// readline), and running "bg" (SIGCONT while still in background).
		_, _ = jp.ctrl.WriteString("shell-fg\n")
		if ev := jp.waitEvent(); ev != "pgrp shell" {
			t.Fatalf("shell-fg event = %q", ev)
		}
		shellRaw := *jp.orig
		shellRaw.Iflag &^= unix.ICRNL
		shellRaw.Lflag &^= unix.ICANON | unix.ECHO
		if err := unix.IoctlSetTermios(int(jp.master.Fd()), unix.TCSETS, &shellRaw); err != nil {
			t.Fatalf("set shell raw: %v", err)
		}
		if err := syscall.Kill(-jp.childPid, syscall.SIGCONT); err != nil {
			t.Fatalf("bg SIGCONT: %v", err)
		}
		// Child must stop on SIGTTOU BEFORE snapshotting shellRaw as
		// orig.  If the child sends itself SIGTTOU before wait4 reaps
		// WIFCONTINUED, Linux coalesces the continued state into the
		// new SIGTTOU stop.
		wantTTOU := fmt.Sprintf("stopped %d", syscall.SIGTTOU)
		ev := jp.waitEvent()
		if ev == "continued" {
			ev = jp.waitEvent()
		}
		if ev != wantTTOU {
			t.Fatalf("in bg: event = %q, want %q", ev, wantTTOU)
		}

		// 3. Simulate shell "fg": restore cooked mode, give foreground back,
		// send SIGCONT.
		if err := unix.IoctlSetTermios(int(jp.master.Fd()), unix.TCSETS, jp.orig); err != nil {
			t.Fatalf("restore cooked: %v", err)
		}
		_, _ = jp.ctrl.WriteString("child-fg\n")
		if ev := jp.waitEvent(); ev != "pgrp child" {
			t.Fatalf("child-fg event = %q", ev)
		}
		if err := syscall.Kill(-jp.childPid, syscall.SIGCONT); err != nil {
			t.Fatalf("fg SIGCONT: %v", err)
		}
		if ev := jp.waitEvent(); ev != "continued" {
			t.Fatalf("after fg: event = %q, want continued", ev)
		}
		jp.waitRaw()

		// Quit and verify gamgee restored real cooked mode, not shellRaw.
		jp.sendKeys("q\r")
		if err := jp.waitExit(); err != nil {
			t.Fatalf("gamgee -d exited with %v; output:\n%q", err, jp.rawOut.String())
		}
		jp.checkCooked()
	})

	t.Run("external_sigstop_restores_raw_mode", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		writeFile(t, filepath.Join(dir, "notes.txt"), "hello\n")
		jp := startJobCtlTUI(t, dir, filepath.Join(dir, "state"), 80, 24, "-d", "notes.txt")
		waitForContains(t, &jp.rawOut, " -. notes.txt")
		jp.waitRaw()

		if err := syscall.Kill(-jp.childPid, syscall.SIGSTOP); err != nil {
			t.Fatalf("SIGSTOP: %v", err)
		}
		wantStop := fmt.Sprintf("stopped %d", syscall.SIGSTOP)
		if ev := jp.waitEvent(); ev != wantStop {
			t.Fatalf("after SIGSTOP: event = %q, want %q", ev, wantStop)
		}
		if err := unix.IoctlSetTermios(int(jp.master.Fd()), unix.TCSETS, jp.orig); err != nil {
			t.Fatalf("restore cooked: %v", err)
		}
		jp.checkCooked()

		if err := syscall.Kill(-jp.childPid, syscall.SIGCONT); err != nil {
			t.Fatalf("SIGCONT: %v", err)
		}
		if ev := jp.waitEvent(); ev != "continued" {
			t.Fatalf("after SIGCONT: event = %q, want continued", ev)
		}
		jp.waitRaw()

		// Left arrow must move the cursor in raw mode (turning "1c/AC/"
		// + Left + Left + "B" into "1c/ABC/"), not echo "^[[D".
		jp.sendKeys("1c/AC/\x1b[D\x1b[DB\r,p\r")
		waitForContains(t, &jp.rawOut, "ABC")
		jp.sendKeys("q\rq\r")
		if err := jp.waitExit(); err != nil {
			t.Fatalf("gamgee -d exited with %v; output:\n%q", err, jp.rawOut.String())
		}
		jp.checkCooked()
	})
}

func TestLineModePeriodicSave(t *testing.T) {
	waitRunning := func(t *testing.T, base string) string {
		t.Helper()
		runDir := filepath.Join(base, "running")
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			entries, err := os.ReadDir(runDir)
			if err == nil {
				for _, e := range entries {
					if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
						dir := filepath.Join(runDir, e.Name())
						if s, err := rescue.Read(dir); err == nil && len(s.Files) > 0 {
							return dir
						}
					}
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for periodic running save in %s", runDir)
		return ""
	}

	t.Run("sigkill_preserves_running_save", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		fPath := filepath.Join(dir, "notes.txt")
		writeFile(t, fPath, "hello\n")
		base := filepath.Join(dir, ".local", "state", "gamgee")

		p := startLineSubprocess(t, dir, "xterm-256color", 80*time.Millisecond, "-d", "notes.txt")
		waitForContains(t, &p.out, " -. notes.txt")
		p.waitRaw()
		p.send("$a/periodic\\n/\r")
		waitRunning(t, base)

		if err := p.cmd.Process.Signal(syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		_ = p.waitExit()
		if got := readSingleSavedFile(t, base, fPath); got != "hello\nperiodic\n" {
			t.Errorf("running save text = %q, want %q", got, "hello\nperiodic\n")
		}
	})

	t.Run("clean_quit_discards_running_save", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		fPath := filepath.Join(dir, "notes.txt")
		writeFile(t, fPath, "hello\n")
		base := filepath.Join(dir, ".local", "state", "gamgee")

		p := startLineSubprocess(t, dir, "xterm-256color", 80*time.Millisecond, "-d", "notes.txt")
		waitForContains(t, &p.out, " -. notes.txt")
		p.waitRaw()
		p.send("$a/discard\\n/\r")
		waitRunning(t, base)

		p.send("q\rq\r")
		if code := p.waitExit(); code != 0 {
			t.Fatalf("exit code = %d, want 0; output:\n%q", code, p.out.String())
		}
		if pending := rescue.Pending(base); len(pending) != 0 {
			t.Errorf("Pending after clean quit = %q, want empty", pending)
		}
	})
}

func TestLineModeStartupNotice(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	fPath := filepath.Join(dir, "notes.txt")
	writeFile(t, fPath, "hello\n")
	base := filepath.Join(dir, ".local", "state", "gamgee")

	when := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	if _, err := rescue.Write(base, when, 101, []rescue.Buffer{{Name: fPath, Text: []byte("saved1\n")}}); err != nil {
		t.Fatal(err)
	}

	// One unclaimed save: interactive PTY prints its exact directory and
	// leaves it unclaimed.
	p1 := startLineSubprocess(t, dir, "xterm-256color", 0, "-d", "notes.txt")
	waitForContains(t, &p1.out, "gamgee: unwritten changes from an earlier session in ~/.local/state/gamgee/saved/20261219-100000-101")
	p1.waitRaw()
	p1.send("q\r")
	if code := p1.waitExit(); code != 0 {
		t.Fatalf("p1 exit = %d", code)
	}
	if len(rescue.Pending(base)) != 1 {
		t.Fatalf("startup notice claimed the save")
	}

	// Non-interactive (piped) stdin must not print the startup notice.
	code, _, stderr := gamgee(t, dir, "q\n", "-d", "notes.txt")
	if code != 0 || strings.Contains(stderr, "earlier session") {
		t.Errorf("piped -d: code=%d stderr=%q, want no notice", code, stderr)
	}

	// Interactive with -o norescue must not print the startup notice.
	pNo := startLineSubprocess(t, dir, "xterm-256color", 0, "-d", "-o", "norescue", "notes.txt")
	waitForContains(t, &pNo.out, " -. notes.txt")
	pNo.waitRaw()
	pNo.send("q\r")
	if code := pNo.waitExit(); code != 0 {
		t.Fatalf("pNo exit = %d", code)
	}
	if strings.Contains(pNo.out.String(), "earlier session") {
		t.Errorf("-o norescue printed startup notice: %q", pNo.out.String())
	}

	// Second unclaimed save (abandoned running/): prints count and state
	// directory.
	k := rescue.NewKeeper(base, 102)
	if err := k.Update(when.Add(time.Minute), []rescue.Buffer{{Name: fPath, Text: []byte("saved2\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	k.Close()

	p2 := startLineSubprocess(t, dir, "xterm-256color", 0, "-d", "notes.txt")
	waitForContains(t, &p2.out, "gamgee: unwritten changes from 2 earlier sessions in ~/.local/state/gamgee")
	p2.waitRaw()
	p2.send("q\r")
	if code := p2.waitExit(); code != 0 {
		t.Fatalf("p2 exit = %d", code)
	}
}

func TestPollReaderSelectFallback(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer inW.Close()

	stop := make(chan struct{})
	intr := make(chan struct{}, 1)
	pr, err := newPollReader(inR, stop, intr)
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	pr.useSelect.Store(true)

	// 1. Readable bytes via select fallback.
	if _, err := inW.WriteString("hi\n"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	n, err := pr.Read(buf)
	if err != nil || string(buf[:n]) != "hi\n" {
		t.Fatalf("Read = (%q, %v), want (\"hi\\n\", nil)", string(buf[:n]), err)
	}

	// 2. Wakeup pipe delivers interrupt while waiting in select.
	errCh := make(chan error, 1)
	go func() {
		_, err := pr.Read(buf)
		errCh <- err
	}()
	time.Sleep(20 * time.Millisecond)
	intr <- struct{}{}
	pr.wake()
	select {
	case err := <-errCh:
		if !errors.Is(err, core.ErrInterrupt) {
			t.Fatalf("Read after intr = %v, want core.ErrInterrupt", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pollReader select did not wake on intr")
	}

	// 3. Closed fd via POLLNVAL -> waitSelect -> EBADF -> core.ErrStopped.
	pr.useSelect.Store(false)
	inR.Close()
	if _, err := pr.Read(buf); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("Read on closed fd = %v, want core.ErrStopped", err)
	}
}
