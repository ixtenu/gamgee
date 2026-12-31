//go:build linux

package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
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

const runJobCtlEnv = "GAMGEE_TEST_JOBCTL"

func init() {
	runJobCtl = func() {
		if os.Getenv(runJobCtlEnv) == "" {
			return
		}
		statusF := os.NewFile(3, "status")
		ctrlF := os.NewFile(4, "ctrl")
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, runJobCtlEnv+"=") {
				continue
			}
			env = append(env, kv)
		}
		env = append(env, runMain+"=1")

		cmd := exec.Command(os.Args[0], os.Args[1:]...)
		cmd.Env = env
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Foreground: true,
			Ctty:       0,
		}
		if err := cmd.Start(); err != nil {
			fmt.Fprintf(statusF, "error %v\n", err)
			os.Exit(2)
		}
		pid := cmd.Process.Pid
		signal.Ignore(syscall.SIGTTOU)
		fmt.Fprintf(statusF, "pid %d\n", pid)
		go func() {
			sc := bufio.NewScanner(ctrlF)
			for sc.Scan() {
				switch sc.Text() {
				case "shell-fg":
					_ = unix.IoctlSetPointerInt(0, unix.TIOCSPGRP, os.Getpid())
					fmt.Fprintf(statusF, "pgrp shell\n")
				case "child-fg":
					_ = unix.IoctlSetPointerInt(0, unix.TIOCSPGRP, pid)
					fmt.Fprintf(statusF, "pgrp child\n")
				}
			}
		}()

		for {
			var ws unix.WaitStatus
			_, err := unix.Wait4(pid, &ws, unix.WUNTRACED|unix.WCONTINUED, nil)
			if err == unix.EINTR {
				continue
			}
			if err != nil {
				fmt.Fprintf(statusF, "error %v\n", err)
				os.Exit(2)
			}
			switch {
			case ws.Stopped():
				fmt.Fprintf(statusF, "stopped %d\n", ws.StopSignal())
			case ws.Continued():
				fmt.Fprintf(statusF, "continued\n")
			case ws.Exited():
				fmt.Fprintf(statusF, "exit %d\n", ws.ExitStatus())
				os.Exit(ws.ExitStatus())
			case ws.Signaled():
				fmt.Fprintf(statusF, "signal %d\n", ws.Signal())
				os.Exit(1)
			}
		}
	}
}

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
	return startTUIProcStderr(t, dir, stateDir, cols, rows, nil, args...)
}

func startTUIProcStderr(t *testing.T, dir, stateDir string, cols, rows uint16, stderr *os.File, args ...string) *tuiProc {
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
	if stderr != nil {
		cmd.Stderr = stderr
	} else {
		cmd.Stderr = slave
	}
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
	p.waitScreenPred(fmt.Sprintf("%q", substr), func(s string) bool {
		return strings.Contains(s, substr)
	})
}

func (p *tuiProc) waitScreenIdle(substr string) {
	p.t.Helper()
	p.waitScreenPred(fmt.Sprintf("%q (idle)", substr), func(s string) bool {
		return !strings.Contains(s, "[busy]") && strings.Contains(s, substr)
	})
}

func (p *tuiProc) waitScreenPred(desc string, pred func(string) bool) {
	p.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if pred(p.screenText()) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.t.Fatalf("timed out waiting for %s on TUI screen:\n%s", desc, p.screenText())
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
		if utf8.RuneCountInString(first) == cols &&
			((strings.HasPrefix(first, "╔") && strings.HasSuffix(first, "╗")) ||
				(strings.HasPrefix(first, "┌") && strings.HasSuffix(first, "┐"))) {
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

	// Switch to the command window to modify b.txt and write it, then quit.
	p.sendKeys("\x0b1s/$/ edited/\r")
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
	if err := remote.SendQuiet([]string{"B " + aPath, ",c/unsaved text\\n/"}); err != nil {
		t.Fatalf("remote.SendQuiet: %v", err)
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

	// Two rapid SIGHUPs (as delivered when closing a terminal running bash)
	// must not abort the rescue save.
	dir2 := t.TempDir()
	stateDir2 := filepath.Join(dir2, "state")
	aPath2 := filepath.Join(dir2, "hup.txt")
	writeFile(t, aPath2, "before\n")
	p3 := startTUIProc(t, dir2, stateDir2, 80, 24, "-t", "hup.txt")
	sock3 := p3.waitSocket()
	t.Setenv(remote.EnvSocket, sock3)
	if err := remote.SendQuiet([]string{"B " + aPath2, ",c/after hup\\n/"}); err != nil {
		t.Fatalf("remote.SendQuiet: %v", err)
	}
	p3.waitScreen("after hup")
	if err := p3.cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatalf("first SIGHUP: %v", err)
	}
	_ = p3.cmd.Process.Signal(syscall.SIGHUP)
	if err := p3.waitExit(); err == nil {
		t.Fatalf("gamgee TUI exited 0 on double SIGHUP, want non-zero")
	}
	waitForContains(t, &p3.rawOut, "unwritten changes saved in")
	waitForContains(t, &p3.rawOut, "gamgee: hangup")
	if strings.Contains(p3.rawOut.String(), "gave up waiting") {
		t.Errorf("second SIGHUP aborted TUI rescue save:\n%q", p3.rawOut.String())
	}
	if saves := rescue.Pending(filepath.Join(stateDir2, "gamgee")); len(saves) == 0 {
		t.Fatalf("double SIGHUP left no rescue save")
	}
}

type jobCtlTUI struct {
	*tuiProc
	orig     *unix.Termios
	childPid int
	events   chan string
	ctrl     *os.File
}

func startJobCtlTUI(t *testing.T, dir, stateDir string, cols, rows uint16, args ...string) *jobCtlTUI {
	t.Helper()
	runDir, err := os.MkdirTemp("/tmp", "ggpty")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(runDir) })

	master, slave := openTestPTY(t, cols, rows)
	orig, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}

	statusR, statusW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ctrlR, ctrlW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.ExtraFiles = []*os.File{statusW, ctrlR}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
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
		runJobCtlEnv+"=1",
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
		t.Fatalf("start jobctl TUI: %v", err)
	}
	_ = slave.Close()
	_ = statusW.Close()
	_ = ctrlR.Close()
	t.Cleanup(func() { _ = ctrlW.Close() })

	events := make(chan string, 16)
	go func() {
		defer close(events)
		defer statusR.Close()
		sc := bufio.NewScanner(statusR)
		for sc.Scan() {
			events <- sc.Text()
		}
	}()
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

	jp := &jobCtlTUI{tuiProc: p, orig: orig, events: events, ctrl: ctrlW}
	t.Cleanup(func() {
		if jp.childPid > 0 {
			_ = syscall.Kill(-jp.childPid, syscall.SIGKILL)
		}
		select {
		case <-p.done:
		default:
			_ = cmd.Process.Kill()
			<-p.done
		}
		_ = p.em.Stop()
	})

	line := jp.waitEvent()
	if !strings.HasPrefix(line, "pid ") {
		t.Fatalf("expected pid event, got %q", line)
	}
	pid, err := strconv.Atoi(strings.TrimPrefix(line, "pid "))
	if err != nil || pid <= 0 {
		t.Fatalf("bad pid event %q: %v", line, err)
	}
	jp.childPid = pid
	return jp
}

func (jp *jobCtlTUI) waitEvent() string {
	jp.t.Helper()
	select {
	case ev, ok := <-jp.events:
		if !ok {
			jp.t.Fatalf("jobctl status stream closed early; raw output:\n%q", jp.rawOut.String())
		}
		return ev
	case <-time.After(10 * time.Second):
		jp.t.Fatalf("timed out waiting for jobctl event; screen:\n%s", jp.screenText())
		return ""
	}
}

func (jp *jobCtlTUI) waitRaw() {
	jp.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := unix.IoctlGetTermios(int(jp.master.Fd()), unix.TCGETS)
		if err == nil && cur.Lflag&(unix.ICANON|unix.ECHO) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	jp.t.Fatalf("PTY did not enter raw mode")
}

// waitPostResume waits until raw PTY output written after offset contains
// tcell's alternate-screen entry sequence (emitted after Resume completes
// MakeRaw and tcFlushInput) followed by substr from the post-resume redraw.
func (jp *jobCtlTUI) waitPostResume(offset int, substr string) {
	jp.t.Helper()
	const enterAltScreen = "\x1b[?1049h"
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw := jp.rawOut.String()
		if len(raw) >= offset {
			tail := raw[offset:]
			if idx := strings.Index(tail, enterAltScreen); idx >= 0 && strings.Contains(tail[idx+len(enterAltScreen):], substr) {
				return
			}
		}
		select {
		case <-jp.done:
			jp.t.Fatalf("jobctl TUI exited early (%v) waiting for post-resume %q", jp.waitErr, substr)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	jp.t.Fatalf("timed out waiting for post-resume output %q; screen:\n%s", substr, jp.screenText())
}

func (jp *jobCtlTUI) checkCooked() {
	jp.t.Helper()
	cur, err := unix.IoctlGetTermios(int(jp.master.Fd()), unix.TCGETS)
	if err != nil {
		jp.t.Fatalf("TCGETS: %v", err)
	}
	if cur.Lflag != jp.orig.Lflag {
		jp.t.Fatalf("stopped PTY Lflag = %#x, want restored cooked %#x", cur.Lflag, jp.orig.Lflag)
	}
}

func TestTUIPTYSuspendAndResume(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	aPath := filepath.Join(dir, "notes.txt")
	writeFile(t, aPath, "initial text\n")
	writeFile(t, filepath.Join(dir, "config", "gamgee", "config.toml"), "[keys]\n\"A-z\" = \"suspend\"\n")

	jp := startJobCtlTUI(t, dir, stateDir, 80, 24, "-t", "notes.txt")
	jp.waitSocket()
	jp.waitRaw()
	jp.waitScreenIdle("initial text")

	// 1. Trigger suspend via the bound A-z key (ESC + 'z').
	jp.sendKeys("\x1bz")
	wantStop := fmt.Sprintf("stopped %d", syscall.SIGTSTP)
	if ev := jp.waitEvent(); ev != wantStop {
		t.Fatalf("after A-z, event = %q, want %q", ev, wantStop)
	}
	jp.checkCooked()

	// While suspended, resize the PTY and edit notes.txt on disk.
	sz := vt.Coord{X: 100, Y: 30}
	jp.vtMu.Lock()
	jp.cols, jp.rows = 100, 30
	jp.mb.SetSize(sz)
	jp.em.ResizeEvent(sz)
	jp.vtMu.Unlock()
	_ = jp.em.Drain()
	if err := unix.IoctlSetWinsize(int(jp.master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 30, Col: 100}); err != nil {
		t.Fatalf("TIOCSWINSZ: %v", err)
	}
	writeFile(t, aPath, "edited while suspended\n")
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(aPath, future, future)

	// Resume with SIGCONT (as shell "fg" does).
	if err := syscall.Kill(-jp.childPid, syscall.SIGCONT); err != nil {
		t.Fatalf("SIGCONT: %v", err)
	}
	if ev := jp.waitEvent(); ev != "continued" {
		t.Fatalf("after SIGCONT, event = %q, want continued", ev)
	}
	jp.waitRaw()
	jp.waitBorderWidth(100)
	jp.waitScreen("edited while suspended")

	// 2. Suspend a second time via A-z to confirm repeated SIGTSTP/SIGCONT
	// cycles keep working cleanly.
	jp.sendKeys("\x1bz")
	if ev := jp.waitEvent(); ev != wantStop {
		t.Fatalf("after second A-z, event = %q, want %q", ev, wantStop)
	}
	jp.checkCooked()

	rawMark := len(jp.rawOut.String())
	if err := syscall.Kill(-jp.childPid, syscall.SIGCONT); err != nil {
		t.Fatalf("second SIGCONT: %v", err)
	}
	if ev := jp.waitEvent(); ev != "continued" {
		t.Fatalf("after second SIGCONT, event = %q, want continued", ev)
	}
	jp.waitRaw()
	jp.waitPostResume(rawMark, "notes.txt")

	// Verify editor stays responsive and exits cleanly.
	jp.sendKeys("\x0bq\r")
	if err := jp.waitExit(); err != nil {
		t.Fatalf("jobctl TUI exited with %v; screen:\n%s", err, jp.screenText())
	}
}

func TestTUIPTYSuspendThenTerminateRescue(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	aPath := filepath.Join(dir, "notes.txt")
	writeFile(t, aPath, "original\n")
	writeFile(t, filepath.Join(dir, "config", "gamgee", "config.toml"), "[keys]\n\"A-z\" = \"suspend\"\n")

	jp := startJobCtlTUI(t, dir, stateDir, 80, 24, "-t", "notes.txt")
	sock := jp.waitSocket()
	jp.waitRaw()

	t.Setenv(remote.EnvSocket, sock)
	if err := remote.SendQuiet([]string{"B " + aPath, ",c/dirty before stop\\n/"}); err != nil {
		t.Fatalf("remote.SendQuiet: %v", err)
	}
	jp.waitScreen("dirty before stop")

	jp.sendKeys("\x1bz")
	wantStop := fmt.Sprintf("stopped %d", syscall.SIGTSTP)
	if ev := jp.waitEvent(); ev != wantStop {
		t.Fatalf("after A-z, event = %q, want %q", ev, wantStop)
	}
	jp.checkCooked()

	// Simulate "kill %1" (SIGTERM followed by SIGCONT): gamgee must write a
	// rescue save, leave the PTY in cooked mode, and exit non-zero.
	if err := syscall.Kill(-jp.childPid, syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}
	if err := syscall.Kill(-jp.childPid, syscall.SIGCONT); err != nil {
		t.Fatalf("SIGCONT: %v", err)
	}
	if err := jp.waitExit(); err == nil {
		t.Fatalf("expected non-zero exit after SIGTERM while stopped")
	}
	jp.checkCooked()
	waitForContains(t, &jp.rawOut, "unwritten changes saved in")
	if saves := rescue.Pending(filepath.Join(stateDir, "gamgee")); len(saves) == 0 {
		t.Fatalf("rescue.Pending returned empty after SIGTERM while stopped")
	}
}

func TestTUIPTYSuspendSessionLeaderNoDeadlock(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	aPath := filepath.Join(dir, "notes.txt")
	writeFile(t, aPath, "hello\n")
	writeFile(t, filepath.Join(dir, "config", "gamgee", "config.toml"), "[keys]\n\"A-z\" = \"suspend\"\n")

	// startTUIProc starts gamgee as the session leader (an orphaned process
	// group, like "xterm -e gamgee -t").  Pressing suspend must be a safe
	// no-op rather than deadlocking waiting for SIGCONT.
	p := startTUIProc(t, dir, stateDir, 80, 24, "-t", "notes.txt")
	p.waitSocket()
	p.waitScreen("hello")

	p.sendKeys("\x1bz")
	p.sendKeys("\x0b1s/hello/still alive/\r")
	p.waitScreen("still alive")
	p.sendKeys("w\r")
	p.waitScreen("notes.txt: #12")
	p.sendKeys("q\r")
	if err := p.waitExit(); err != nil {
		t.Fatalf("session-leader TUI exited with %v; screen:\n%s", err, p.screenText())
	}
}

// TestTUIPTYLargeClipboard verifies that OSC 52 clipboard replies larger than
// tcell's 64 KiB default control-string limit (>48 KiB decoded) are accepted
// rather than dropped and falling back to the old snarf buffer.
func TestTUIPTYLargeClipboard(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	aPath := filepath.Join(dir, "notes.txt")
	writeFile(t, aPath, "alpha\n")

	p := startTUIProc(t, dir, stateDir, 80, 24, "-t", "notes.txt")
	p.waitSocket()
	// Wait until [busy] clears before sending Ctrl-C so it snarfs rather
	// than triggering an interrupt while hostlock is still held.
	p.waitScreenIdle("alpha")

	// notes.txt starts focused: put "OLD" in the snarf buffer, move to EOL, then press
	// C-v and answer the OSC 52 read with 51 KiB of text (68 KiB base64).
	p.sendKeys("OLD\x1b\x03\x1b[F")
	p.waitScreen("OLDalpha")
	p.sendKeys("\x16")
	waitForContains(t, &p.rawOut, "\x1b]52;c;?")

	wantClip := strings.Repeat("NEW", 17000) // 51,000 bytes (> 48 KiB)
	reply := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(wantClip)) + "\x1b\\"
	for i := 0; i < len(reply); i += 2048 {
		end := min(i+2048, len(reply))
		p.sendKeys(reply[i:end])
	}
	p.waitScreen("NEWNEW")
	p.sendKeys("\x13") // C-s

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(aPath); err == nil && strings.Contains(string(data), wantClip) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, err := os.ReadFile(aPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), wantClip) {
		t.Fatalf("large clipboard was not pasted (file len = %d, starts with %q)", len(got), string(got[:min(40, len(got))]))
	}
	p.sendKeys("\x0bq\r")
	if err := p.waitExit(); err != nil {
		t.Fatalf("TUI exited with %v", err)
	}
}

// TestTUIPTYExternalStopRestoresRawMode checks that an external SIGSTOP
// (where the shell restores cooked mode while stopped) followed by SIGCONT
// re-enters raw mode and terminal modes so arrow keys and editing keep working.
func TestTUIPTYExternalStopRestoresRawMode(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	aPath := filepath.Join(dir, "notes.txt")
	writeFile(t, aPath, "hello\n")

	jp := startJobCtlTUI(t, dir, stateDir, 80, 24, "-t", "notes.txt")
	jp.waitSocket()
	jp.waitRaw()
	jp.waitScreenIdle("hello")

	// Externally stop the process group with SIGSTOP and restore cooked mode
	// (simulating an interactive shell reclaiming the terminal after kill -STOP).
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

	// Resume with SIGCONT (as shell "fg" does): TUI must re-enter raw mode.
	rawMark := len(jp.rawOut.String())
	if err := syscall.Kill(-jp.childPid, syscall.SIGCONT); err != nil {
		t.Fatalf("SIGCONT: %v", err)
	}
	if ev := jp.waitEvent(); ev != "continued" {
		t.Fatalf("after SIGCONT: event = %q, want continued", ev)
	}
	jp.waitRaw()
	jp.waitPostResume(rawMark, "notes.txt")

	// Verify editing and arrow keys still work (not echoing ^[OD in cooked mode).
	jp.sendKeys("AC\x1b[DB\x13")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(aPath); err == nil && string(data) == "ABChello\n" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if data, err := os.ReadFile(aPath); err != nil || string(data) != "ABChello\n" {
		t.Fatalf("file after external stop/resume = %q (%v), want %q; screen:\n%s", data, err, "ABChello\n", jp.screenText())
	}
	jp.sendKeys("\x0bq\r")
	if err := jp.waitExit(); err != nil {
		t.Fatalf("TUI exited with %v", err)
	}
}

// TestTUIPTYRequiresTerminal checks that text mode refuses to start when stdin
// or stdout is not a terminal (including nested !gamgee -t, !gamgee, and
// !gamgee -E invocations from a running TUI), while still allowing stderr to be
// redirected.
func TestTUIPTYRequiresTerminal(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	runDir, err := os.MkdirTemp("/tmp", "ggpty")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(runDir) })

	baseEnv := func() []string {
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
		return append(env,
			runMain+"=1",
			"HOME="+dir,
			"XDG_CONFIG_HOME="+filepath.Join(dir, "config"),
			"XDG_STATE_HOME="+stateDir,
			"XDG_RUNTIME_DIR="+runDir,
			"TERM=xterm-256color",
		)
	}

	// 1. Redirecting either stdin or stdout away from the PTY rejects TUI
	// without hanging or opening /dev/tty.
	for _, tc := range []struct {
		name    string
		ttyIn   bool
		ttyOut  bool
		setCtty bool
		cttyFd  int
	}{
		{"non-tty stdin", false, true, true, 1},
		{"non-tty stdout", true, false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			master, slave := openTestPTY(t, 80, 24)
			defer master.Close()
			cmd := exec.Command(os.Args[0], "-t")
			cmd.Dir = dir
			cmd.Env = baseEnv()
			var outb, errb bytes.Buffer
			if tc.ttyIn {
				cmd.Stdin = slave
			}
			if tc.ttyOut {
				cmd.Stdout = slave
			} else {
				cmd.Stdout = &outb
			}
			cmd.Stderr = &errb
			if tc.setCtty {
				cmd.SysProcAttr = &syscall.SysProcAttr{
					Setsid:  true,
					Setctty: true,
					Ctty:    tc.cttyFd,
				}
			}
			if err := cmd.Start(); err != nil {
				t.Fatalf("start gamgee -t: %v", err)
			}
			_ = slave.Close()
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err == nil {
					t.Fatalf("gamgee -t exited 0, want non-zero")
				}
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-done
				t.Fatalf("gamgee -t hung with %s", tc.name)
			}
			if !strings.Contains(errb.String(), "requires a terminal") {
				t.Errorf("stderr = %q, want terminal notice", errb.String())
			}
		})
	}

	// 2. Redirecting stderr to a regular file while stdin and stdout remain
	// a PTY still allows TUI to start and exit cleanly.
	t.Run("redirected stderr allowed", func(t *testing.T) {
		errDir := t.TempDir()
		errState := filepath.Join(errDir, "state")
		errPath := filepath.Join(errDir, "stderr.log")
		errFile, err := os.Create(errPath)
		if err != nil {
			t.Fatal(err)
		}
		p := startTUIProcStderr(t, errDir, errState, 80, 24, errFile, "-t")
		_ = errFile.Close()
		_ = p.waitSocket()
		p.waitBorderWidth(80)
		p.sendKeys("q\r")
		if err := p.waitExit(); err != nil {
			data, _ := os.ReadFile(errPath)
			t.Fatalf("gamgee -t with redirected stderr exited %v; stderr: %q", err, data)
		}
	})

	// 3. Running nested !gamgee -t, !gamgee, or !gamgee -E from a live TUI
	// (where no graphical display is available) fails promptly with an
	// error in the command window instead of hanging the parent editor.
	t.Run("nested shell commands do not hang", func(t *testing.T) {
		nestedDir := t.TempDir()
		nestedState := filepath.Join(nestedDir, "state")
		writeFile(t, filepath.Join(nestedDir, "msg.txt"), "hello\n")
		gg := filepath.Join(nestedDir, "gg")
		exe := strings.ReplaceAll(os.Args[0], "'", `'\''`)
		writeFile(t, gg, "#!/bin/sh\nexec env "+runMain+"=1 '"+exe+"' \"$@\"\n")
		if err := os.Chmod(gg, 0o755); err != nil {
			t.Fatal(err)
		}

		p := startTUIProc(t, nestedDir, nestedState, 100, 30)
		sock := p.waitSocket()
		p.waitBorderWidth(100)
		t.Setenv(remote.EnvSocket, sock)

		prevMarker := ""
		for _, tc := range []struct {
			cmd    string
			marker string
		}{
			{"!./gg -t; echo NESTED_T=$?", "NESTED_T=1"},
			{"!./gg msg.txt; echo NESTED_FALLBACK=$?", "NESTED_FALLBACK=1"},
			{"!./gg -E msg.txt; echo NESTED_E=$?", "NESTED_E=1"},
		} {
			if err := remote.Send([]string{tc.cmd}); err != nil {
				t.Fatalf("remote.Send(%q): %v", tc.cmd, err)
			}
			p.waitScreen(tc.marker)
			screen := p.screenText()
			seg := screen
			if prevMarker != "" {
				if i := strings.Index(seg, prevMarker); i >= 0 {
					seg = seg[i+len(prevMarker):]
				}
			}
			if i := strings.Index(seg, tc.marker); i >= 0 {
				seg = seg[:i]
			}
			if !strings.Contains(seg, "requires a terminal") {
				t.Errorf("after %q, output before %s missing terminal error:\n%s", tc.cmd, tc.marker, screen)
			}
			prevMarker = tc.marker
		}

		p.sendKeys("q\r")
		if err := p.waitExit(); err != nil {
			t.Fatalf("parent TUI exited %v; screen:\n%s", err, p.screenText())
		}
	})

	// 4. Running !gamgee -t from interactive line-editor mode (-d) fails
	// promptly instead of hanging on SIGTTOU because ! redirects stdin to
	// /dev/null.
	t.Run("nested from line-editor mode", func(t *testing.T) {
		lineDir := t.TempDir()
		gg := filepath.Join(lineDir, "gg")
		exe := strings.ReplaceAll(os.Args[0], "'", `'\''`)
		writeFile(t, gg, "#!/bin/sh\nexec env "+runMain+"=1 '"+exe+"' \"$@\"\n")
		if err := os.Chmod(gg, 0o755); err != nil {
			t.Fatal(err)
		}

		master, slave := openTestPTY(t, 80, 24)
		defer master.Close()
		cmd := exec.Command(os.Args[0], "-d")
		cmd.Dir = lineDir
		cmd.Env = baseEnv()
		cmd.Stdin = slave
		cmd.Stdout = slave
		cmd.Stderr = slave
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setsid:  true,
			Setctty: true,
			Ctty:    0,
		}
		if err := cmd.Start(); err != nil {
			t.Fatalf("start gamgee -d: %v", err)
		}
		_ = slave.Close()

		var ptyOut syncBuf
		go func() {
			buf := make([]byte, 4096)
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
		done := make(chan struct{})
		var waitErr error
		go func() {
			waitErr = cmd.Wait()
			close(done)
		}()
		t.Cleanup(func() {
			select {
			case <-done:
			default:
				_ = cmd.Process.Kill()
				<-done
			}
		})

		waitForContains(t, &ptyOut, " -. ")
		if _, err := master.Write([]byte("!./gg -t; echo D_NESTED=$?\r")); err != nil {
			t.Fatalf("write command: %v", err)
		}
		waitForContains(t, &ptyOut, "D_NESTED=1")
		if !strings.Contains(ptyOut.String(), "requires a terminal") {
			t.Errorf("line-editor output missing terminal error:\n%q", ptyOut.String())
		}
		if _, err := master.Write([]byte("q\r")); err != nil {
			t.Fatalf("write quit: %v", err)
		}
		select {
		case <-done:
			if waitErr != nil {
				t.Fatalf("gamgee -d exited %v; output:\n%q", waitErr, ptyOut.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("gamgee -d did not exit after q; output:\n%q", ptyOut.String())
		}
	})
}

// TestTUIPTYInterruptAndNoTTY checks that shell commands run from a TUI on a
// controlling PTY have no controlling terminal (so opening /dev/tty fails
// immediately instead of hanging on SIGTTIN/SIGTTOU), and that Control-C
// interrupts a hung shell command cleanly and rolls back partial pipe edits.
func TestTUIPTYInterruptAndNoTTY(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	notes := filepath.Join(dir, "notes.txt")
	writeFile(t, notes, "initial content\n")

	p := startTUIProc(t, dir, stateDir, 100, 48, "notes.txt")
	sock := p.waitSocket()
	p.waitBorderWidth(100)
	t.Setenv(remote.EnvSocket, sock)

	// 1. Opening /dev/tty inside ! fails immediately (Setsid detached the
	// controlling terminal) even though the parent TUI owns a real PTY.
	if err := remote.SendQuiet([]string{"!if (exec </dev/tty) 2>/dev/null; then echo HAS_TTY; else echo NO_TTY; fi"}); err != nil {
		t.Fatalf("remote.SendQuiet(/dev/tty): %v", err)
	}
	p.waitScreen("NO_TTY")
	if strings.Contains(p.screenText(), "HAS_TTY") {
		t.Fatalf("child shell unexpectedly inherited /dev/tty:\n%s", p.screenText())
	}

	// 2. Control-C interrupts a hung ! command, discards queued typeahead,
	// and leaves subsequent commands working.
	ready1 := filepath.Join(dir, "ready1")
	if err := remote.Send([]string{"!sh -c 'touch ready1; sleep 30'"}); err != nil {
		t.Fatalf("remote.Send(sleep): %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready1); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(ready1); err != nil {
		t.Fatalf("hung shell command did not start: %v", err)
	}
	p.sendKeys("q\r")
	p.sendKeys("\x03")
	p.waitScreenIdle("?interrupt")

	if err := remote.SendQuiet([]string{"!echo AFTER_INTR"}); err != nil {
		t.Fatalf("remote.SendQuiet(after): %v", err)
	}
	p.waitScreen("AFTER_INTR")

	// 3. Control-C during a hung pipe rolls back partial edits so notes.txt
	// remains clean and q exits without prompting ?changed files.
	ready2 := filepath.Join(dir, "ready2")
	if err := remote.Send([]string{"B " + notes, ",|sh -c 'echo partial; touch ready2; sleep 30'"}); err != nil {
		t.Fatalf("remote.Send(pipe): %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready2); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(ready2); err != nil {
		t.Fatalf("pipe shell command did not start: %v", err)
	}
	// Wait for the terminal to show [busy] for the running pipe before
	// sending C-c, then wait for [busy] to clear and ?interrupt to be
	// visible so the next remote command cannot arrive before C-c is
	// processed and be discarded as queued typeahead.
	p.waitScreen("[busy]")
	p.sendKeys("\x03")
	p.waitScreenPred("?interrupt after pipe command", func(s string) bool {
		return !strings.Contains(s, "[busy]") && strings.Contains(s, "?interrupt")
	})
	p.waitScreen("initial content")
	if err := remote.SendQuiet([]string{"!echo PIPE_DONE"}); err != nil {
		t.Fatalf("remote.SendQuiet(pipe done): %v", err)
	}
	p.waitScreen("PIPE_DONE")

	p.sendKeys("\x0bq\r")
	if err := p.waitExit(); err != nil {
		t.Fatalf("TUI exited with %v; screen:\n%s", err, p.screenText())
	}
	if got, err := os.ReadFile(notes); err != nil || string(got) != "initial content\n" {
		t.Fatalf("notes.txt = %q, %v; want %q", got, err, "initial content\n")
	}
}

// TestTUIPTYRedraw checks that Control-L clears external corruption written
// onto the terminal display and repaints the editor cleanly, both during normal
// editing and while a keyboard menu is open.
func TestTUIPTYRedraw(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	notes := filepath.Join(dir, "notes.txt")
	writeFile(t, notes, "clean screen text\n")

	p := startTUIProc(t, dir, stateDir, 80, 24, "-t", "notes.txt")
	p.waitSocket()
	p.waitBorderWidth(80)
	p.waitScreen("clean screen text")

	// Simulate external output corrupting the terminal display, then press
	// Control-L to clear and repaint the screen.
	p.vtMu.Lock()
	_, _ = p.em.Write([]byte("\x1b[2;3H@@@GARBAGE@@@"))
	p.vtMu.Unlock()
	p.waitScreen("@@@GARBAGE@@@")

	p.sendKeys("\x0c")
	p.waitScreenPred("corruption cleared after C-l", func(s string) bool {
		return !strings.Contains(s, "@@@GARBAGE@@@") && strings.Contains(s, "clean screen text")
	})

	// Open the F3 keyboard menu, corrupt the display, and verify Control-L
	// clears the corruption while keeping the menu open.
	p.sendKeys("\x1bOR")
	p.waitScreen("zerox")
	p.vtMu.Lock()
	_, _ = p.em.Write([]byte("\x1b[1;3H@@@MENU_GARBAGE@@@"))
	p.vtMu.Unlock()
	p.waitScreen("@@@MENU_GARBAGE@@@")

	p.sendKeys("\x0c")
	p.waitScreenPred("menu corruption cleared after C-l", func(s string) bool {
		return !strings.Contains(s, "@@@MENU_GARBAGE@@@") && strings.Contains(s, "zerox")
	})

	// Dismiss the menu with Escape and quit cleanly.
	p.sendKeys("\x1b")
	p.waitScreenPred("menu dismissed after Escape", func(s string) bool {
		return !strings.Contains(s, "zerox")
	})
	p.sendKeys("\x0bq\r")
	if err := p.waitExit(); err != nil {
		t.Fatalf("TUI exited with %v; screen:\n%s", err, p.screenText())
	}
}
