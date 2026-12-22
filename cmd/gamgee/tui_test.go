//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v3/vt"
	"golang.org/x/sys/unix"

	"github.com/ixtenu/gamgee/internal/remote"
	"github.com/ixtenu/gamgee/internal/rescue"
)

type tuiProc struct {
	t       *testing.T
	cmd     *exec.Cmd
	master  *os.File
	rawOut  syncBuf
	runDir  string
	done    chan struct{}
	waitErr error

	vtMu sync.Mutex
	mb   vt.MockBackend
	em   vt.Emulator
	cols int
	rows int
}

func startTUIProc(t *testing.T, dir, stateDir string, cols, rows uint16, args ...string) *tuiProc {
	t.Helper()
	runDir, err := os.MkdirTemp("/tmp", "ggpty")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(runDir) })

	master, slave := openTestPTY(t, cols, rows)
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
	// Strip display variables so tests exercise TUI mode deterministically.
	var env []string
	for _, kv := range os.Environ() {
		switch {
		case strings.HasPrefix(kv, "DISPLAY="),
			strings.HasPrefix(kv, "WAYLAND_DISPLAY="),
			strings.HasPrefix(kv, "HOME="),
			strings.HasPrefix(kv, "XDG_CONFIG_HOME="),
			strings.HasPrefix(kv, "XDG_STATE_HOME="),
			strings.HasPrefix(kv, "XDG_RUNTIME_DIR="),
			strings.HasPrefix(kv, "TERM="),
			strings.HasPrefix(kv, remote.EnvSocket+"="),
			strings.HasPrefix(kv, remote.EnvShellToken+"="):
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		runMain+"=1",
		"HOME="+dir,
		"XDG_CONFIG_HOME="+filepath.Join(dir, "config"),
		"XDG_STATE_HOME="+stateDir,
		"XDG_RUNTIME_DIR="+runDir,
		"TERM=xterm-256color",
	)
	cmd.Env = env

	mb := vt.NewMockBackend(vt.MockOptSize{X: vt.Col(cols), Y: vt.Row(rows)})
	em := vt.NewEmulator(mb)
	em.Start()

	p := &tuiProc{
		t:      t,
		cmd:    cmd,
		master: master,
		runDir: runDir,
		done:   make(chan struct{}),
		mb:     mb,
		em:     em,
		cols:   int(cols),
		rows:   int(rows),
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start gamgee TUI: %v", err)
	}
	// Close parent's copy of slave so master sees EOF when child exits.
	_ = slave.Close()

	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				_, _ = p.rawOut.Write(buf[:n])
				p.vtMu.Lock()
				_, _ = p.em.Write(buf[:n])
				p.vtMu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		buf := make([]byte, 1024)
		for {
			n, err := p.em.Read(buf)
			if n > 0 {
				_, _ = master.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			_ = cmd.Process.Kill()
			<-p.done
		}
		_ = p.em.Stop()
	})
	return p
}

func (p *tuiProc) screenText() string {
	p.vtMu.Lock()
	defer p.vtMu.Unlock()
	var b strings.Builder
	for y := range p.rows {
		var row strings.Builder
		for x := range p.cols {
			c := p.mb.GetCell(vt.Coord{X: vt.Col(x), Y: vt.Row(y)})
			if c.C == "" {
				row.WriteByte(' ')
			} else {
				row.WriteString(c.C)
			}
		}
		b.WriteString(strings.TrimRight(row.String(), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

func (p *tuiProc) waitScreen(substr string) {
	p.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(p.screenText(), substr) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.t.Fatalf("timed out waiting for %q on TUI screen:\n%s", substr, p.screenText())
}

func (p *tuiProc) resize(cols, rows uint16) {
	p.t.Helper()
	sz := vt.Coord{X: vt.Col(cols), Y: vt.Row(rows)}
	p.vtMu.Lock()
	p.cols, p.rows = int(cols), int(rows)
	p.mb.SetSize(sz)
	p.em.ResizeEvent(sz)
	p.vtMu.Unlock()
	_ = p.em.Drain()
	ws := &unix.Winsize{Row: rows, Col: cols}
	if err := unix.IoctlSetWinsize(int(p.master.Fd()), unix.TIOCSWINSZ, ws); err != nil {
		p.t.Fatalf("TIOCSWINSZ: %v", err)
	}
	_ = p.cmd.Process.Signal(syscall.SIGWINCH)
}

func (p *tuiProc) waitBorderWidth(cols int) {
	p.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		screen := p.screenText()
		first, _, _ := strings.Cut(screen, "\n")
		if utf8.RuneCountInString(first) == cols && strings.HasPrefix(first, "╔") && strings.HasSuffix(first, "╗") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.t.Fatalf("timed out waiting for %d-column frame:\n%s", cols, p.screenText())
}

func (p *tuiProc) waitSocket() string {
	p.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		matches, _ := filepath.Glob(filepath.Join(p.runDir, "gamgee", "*.sock"))
		if len(matches) > 0 {
			return matches[0]
		}
		select {
		case <-p.done:
			p.t.Fatalf("gamgee TUI exited early (%v); raw output:\n%q", p.waitErr, p.rawOut.String())
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.t.Fatalf("timed out waiting for TUI remote socket; raw output:\n%q", p.rawOut.String())
	return ""
}

func (p *tuiProc) sendKeys(s string) {
	p.t.Helper()
	if _, err := p.master.Write([]byte(s)); err != nil {
		p.t.Fatalf("write PTY: %v", err)
	}
}

func (p *tuiProc) waitExit() error {
	p.t.Helper()
	select {
	case <-p.done:
		return p.waitErr
	case <-time.After(15 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
		p.t.Fatalf("gamgee TUI did not exit in time; screen:\n%s", p.screenText())
		return nil
	}
}

func TestTUIPTYAutoFallbackRemoteAndResize(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	writeFile(t, filepath.Join(dir, "a.txt"), "alpha line\n")
	writeFile(t, filepath.Join(dir, "b.txt"), "beta line\n")

	// Start without -t and without DISPLAY/WAYLAND_DISPLAY: must auto-fallback to TUI.
	p := startTUIProc(t, dir, stateDir, 80, 24, "a.txt")
	sock := p.waitSocket()

	// Send -B to open a.txt and b.txt in the running TUI.
	t.Setenv(remote.EnvSocket, sock)
	if err := remote.Send([]string{
		"B " + filepath.Join(dir, "a.txt"),
		"B " + filepath.Join(dir, "b.txt"),
	}); err != nil {
		t.Fatalf("remote.Send: %v", err)
	}
	p.waitScreen("beta line")

	// Resize PTY via TIOCSWINSZ and SIGWINCH and verify the TUI reflows.
	p.resize(100, 30)
	p.waitBorderWidth(100)

	// Type a sam command in the command window to modify b.txt and write it, then quit.
	p.sendKeys("1s/$/ edited/\r")
	p.waitScreen("beta line edited")
	p.sendKeys("w\r")
	p.waitScreen("b.txt: #17")
	p.sendKeys("q\r")

	if err := p.waitExit(); err != nil {
		t.Fatalf("gamgee TUI exited with %v; screen:\n%s", err, p.screenText())
	}
	got, err := os.ReadFile(filepath.Join(dir, "b.txt"))
	if err != nil || string(got) != "beta line edited\n" {
		t.Fatalf("b.txt = %q, %v; want %q", got, err, "beta line edited\n")
	}
}

func TestTUIPTYTermRescueSave(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	aPath := filepath.Join(dir, "notes.txt")
	writeFile(t, aPath, "original\n")

	p := startTUIProc(t, dir, stateDir, 80, 24, "-t", "notes.txt")
	sock := p.waitSocket()

	t.Setenv(remote.EnvSocket, sock)
	if err := remote.Send([]string{"B " + aPath, ",c/unsaved text\\n/"}); err != nil {
		t.Fatalf("remote.Send: %v", err)
	}
	p.waitScreen("unsaved text")

	// SIGTERM should restore the terminal, save unwritten changes, print
	// the rescue notice, and exit with status 1.
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal SIGTERM: %v", err)
	}
	err := p.waitExit()
	if err == nil {
		t.Fatalf("gamgee TUI exited 0 on SIGTERM, want non-zero")
	}
	waitForContains(t, &p.rawOut, "unwritten changes saved in")

	// Verify a rescue save exists in stateDir/gamgee.
	saveDir := filepath.Join(stateDir, "gamgee")
	if saves := rescue.Pending(saveDir); len(saves) == 0 {
		t.Fatalf("rescue.Pending(%s) = empty; want at least one save", saveDir)
	}

	// Next TUI session restores the rescued file into the menu automatically.
	p2 := startTUIProc(t, dir, stateDir, 80, 24, "-t")
	_ = p2.waitSocket()
	p2.waitScreen("notes.txt")

	// Move past the restore notice to the end of the command window, open
	// notes.txt with b, confirm restored text, write to disk, and quit.
	p2.sendKeys("\x1b[B\x1b[B")
	p2.sendKeys("b notes.txt\r")
	p2.waitScreen("unsaved text")
	p2.sendKeys("w\r")
	p2.waitScreen("notes.txt: #13")
	p2.sendKeys("q\r")
	if err := p2.waitExit(); err != nil {
		t.Fatalf("second TUI exited with %v; screen:\n%s", err, p2.screenText())
	}
	got, err := os.ReadFile(aPath)
	if err != nil || string(got) != "unsaved text\n" {
		t.Fatalf("restored notes.txt = %q, %v; want %q", got, err, "unsaved text\n")
	}
}
