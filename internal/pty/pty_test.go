//go:build unix

package pty

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const sleepHelperEnv = "GAMGEE_PTY_TEST_SLEEP"

var ptyTestExe string

func TestMain(m *testing.M) {
	if os.Getenv(sleepHelperEnv) != "" {
		_, _ = os.Stdout.WriteString("SLEEPING\n")
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		exe, _ = filepath.Abs(os.Args[0])
	}
	ptyTestExe = exe
	os.Exit(m.Run())
}

func readUntil(t *testing.T, p *PTY, sub string, timeout time.Duration) string {
	t.Helper()
	ch := make(chan string, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var buf [1024]byte
		for {
			n, err := p.Read(buf[:])
			if n > 0 {
				ch <- string(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	var acc bytes.Buffer
	deadline := time.After(timeout)
	for {
		if strings.Contains(acc.String(), sub) {
			return acc.String()
		}
		select {
		case s := <-ch:
			acc.WriteString(s)
		case <-done:
			t.Fatalf("PTY EOF before seeing %q; got %q", sub, acc.String())
		case <-deadline:
			t.Fatalf("timeout waiting for %q; got %q", sub, acc.String())
		}
	}
}

func TestCCDisabled(t *testing.T) {
	if !ccDisabled(0x00) || !ccDisabled(0xff) {
		t.Fatal("expected 0x00 and 0xff (_POSIX_VDISABLE) to be treated as disabled")
	}
	for _, c := range []byte{0x03, 0x04, 0x08, 0x7f} {
		if ccDisabled(c) {
			t.Errorf("ccDisabled(%#x) = true, want false", c)
		}
	}
}

func TestPTYBasicAndSize(t *testing.T) {
	cmd := "stty size; echo hello"
	wantSize := "33 95"
	if runtime.GOOS == "illumos" || runtime.GOOS == "solaris" {
		cmd = "stty -a; echo hello"
		wantSize = "rows = 33; columns = 95;"
	}
	p, err := Start(StartConfig{
		Path: "/bin/sh",
		Args: []string{"sh", "-c", cmd},
		Env:  append(os.Environ(), "TERM=dumb"),
		Cols: 95,
		Rows: 33,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Close()

	out, _ := io.ReadAll(p)
	code, err := p.Wait()
	if err != nil || code != 0 {
		t.Fatalf("Wait = (%d, %v), out=%q", code, err, out)
	}
	got := string(out)
	if !strings.Contains(got, wantSize) || !strings.Contains(got, "hello") {
		t.Fatalf("unexpected output: %q", got)
	}
}

func TestPTYEchoOffAndInterruptAndCWD(t *testing.T) {
	dir := t.TempDir()
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		realDir = dir
	}
	sub := filepath.Join(realDir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	p, err := Start(StartConfig{
		Path: "/bin/sh",
		Args: []string{"sh", "-i"},
		Dir:  realDir,
		Env:  []string{"PATH=" + os.Getenv("PATH"), "TERM=dumb", "PS1=READY> "},
		Cols: 80,
		Rows: 24,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Hangup()

	san := NewSanitizer("localhost")
	outCh := make(chan string, 64)
	eofCh := make(chan struct{})
	go func() {
		defer close(eofCh)
		var buf [1024]byte
		for {
			n, err := p.Read(buf[:])
			if n > 0 {
				outCh <- string(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	var screen []rune
	send := func(s string) {
		t.Helper()
		san.RecordSent([]byte(s))
		if _, err := p.Write([]byte(s)); err != nil {
			t.Fatalf("Write(%q): %v", s, err)
		}
	}
	waitFor := func(want string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			s := string(screen)
			if i := strings.Index(s, want); i >= 0 {
				screen = []rune(s[i+len(want):])
				return
			}
			select {
			case chunk := <-outCh:
				res := san.Feed([]byte(chunk))
				screen = applyOps(screen, res.Ops)
			case <-eofCh:
				t.Fatalf("EOF before %q; got %q", want, string(screen))
			case <-deadline:
				t.Fatalf("timeout before %q; got %q", want, string(screen))
			}
		}
	}

	waitPrompt := func() {
		t.Helper()
		waitFor("READY> ")
		// On DragonFly BSD, /bin/sh's libedit writes PS1 before calling
		// TIOCSETAW to clear ICANON, and the kernel's ttioctl can
		// strand input written mid-transition in t_canq where raw-mode
		// ttread never sees it.  Wait briefly for ICANON to clear so
		// the transition finishes before sending the next command.
		if runtime.GOOS != "dragonfly" {
			return
		}
		deadline := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(deadline) {
			mfd, ok := p.acquireFD()
			if !ok {
				return
			}
			tio, err := p.getTermiosFD(mfd)
			p.releaseFD()
			if err != nil || tio.Lflag&unix.ICANON == 0 {
				return
			}
			time.Sleep(200 * time.Microsecond)
		}
	}

	waitPrompt()

	// Even when /bin/sh is GNU bash with readline (which clears ICANON and
	// ECHO at the prompt), PasswordMode(false) must be false.
	if p.PasswordMode(false) {
		t.Fatal("expected PasswordMode(false) == false at normal shell prompt")
	}

	// Change directory and check OS CWD lookup on supported platforms.
	send("cd sub && echo MOV\"\"ED\n")
	waitFor("MOVED")
	waitPrompt()
	switch runtime.GOOS {
	case "linux", "darwin", "freebsd", "openbsd", "netbsd", "dragonfly", "illumos", "solaris":
		if got := p.CWD(); got != sub {
			t.Fatalf("CWD = %q, want %q", got, sub)
		}
	}

	// Standard canonical password prompt (ICANON on, ECHO off): PasswordMode(false) is true.
	send("stty icanon -echo; printf '%s? ' PW; read pw; stty echo; echo GOT:$pw\n")
	waitFor("PW? ")
	if p.EchoEnabled() {
		t.Fatal("expected EchoEnabled() == false during stty -echo read")
	}
	if !p.PasswordMode(false) {
		t.Fatal("expected PasswordMode(false) == true during canonical -echo read")
	}
	// Password input is not echoed by the PTY, so do not call RecordSent.
	if _, err := p.Write([]byte("secret123\n")); err != nil {
		t.Fatalf("Write password: %v", err)
	}
	waitFor("GOT:secret123")
	waitPrompt()

	// Interrupt a sleeping child without killing the shell.  Run the test
	// binary directly as a helper that prints SLEEPING and blocks without
	// exec'ing again, so it already owns the foreground process group and
	// cannot lose SIGINT across a subshell's signal-reset / execve window
	// (such as OpenBSD ksh's restoresigs before exec).
	quotedExe := "'" + strings.ReplaceAll(ptyTestExe, "'", `'\''`) + "'"
	send(sleepHelperEnv + "=1 " + quotedExe + "\n")
	waitFor("SLEEPING")
	san.ClearEcho()
	if err := p.Interrupt(); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	waitPrompt()

	// Send EOF to exit the shell cleanly.  Run a quick no-op first so the
	// shell is definitely back at its prompt with exit status 0.
	send("true\n")
	waitPrompt()
	if err := p.SendEOF(true); err != nil {
		t.Fatalf("SendEOF: %v", err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case chunk := <-outCh:
			res := san.Feed([]byte(chunk))
			screen = applyOps(screen, res.Ops)
		case <-eofCh:
			goto Exited
		case <-deadline:
			t.Fatalf("shell did not exit after SendEOF; got %q", string(screen))
		}
	}
Exited:
	code, _ := p.Wait()
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
}

func TestPTYHangupKillsChild(t *testing.T) {
	// Run the test binary directly as a helper instead of /bin/sh -c
	// "echo STARTED; sleep 30": on OpenBSD, if SIGHUP arrives while ksh is
	// searching PATH or forking sleep, ksh catches SIGHUP in trapsig,
	// still forks sleep 30, and enters sigsuspend without checking pending
	// traps until sleep exits.
	p, err := Start(StartConfig{
		Path: ptyTestExe,
		Args: []string{ptyTestExe},
		Env:  append(os.Environ(), "TERM=dumb", sleepHelperEnv+"=1"),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	readUntil(t, p, "SLEEPING", 5*time.Second)

	if err := p.Hangup(); err != nil {
		t.Fatalf("Hangup: %v", err)
	}
	done := make(chan struct{})
	go func() {
		_, _ = p.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("child process did not exit after Hangup")
	}
}

func TestPTYInterruptUnblocksStalledWrite(t *testing.T) {
	p, err := Start(StartConfig{
		Path: "/bin/sh",
		Args: []string{"sh", "-c", "stty -echo -icanon; echo READY; exec sleep 10"},
		Env:  append(os.Environ(), "TERM=dumb"),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Hangup()

	readUntil(t, p, "READY", 5*time.Second)

	// Start a large write that fills the PTY input queue and blocks because
	// sleep does not read stdin.
	payload := bytes.Repeat([]byte("abcdef"), 20000)
	writeDone := make(chan error, 1)
	go func() {
		_, werr := p.Write(payload)
		writeDone <- werr
	}()
	time.Sleep(150 * time.Millisecond)

	// Interrupt must return promptly without blocking behind Write, cancel
	// the stalled Write, and kill sleep via SIGINT.
	intrDone := make(chan error, 1)
	go func() {
		intrDone <- p.Interrupt()
	}()
	select {
	case err := <-intrDone:
		if err != nil {
			t.Fatalf("Interrupt: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Interrupt blocked behind stalled Write")
	}

	select {
	case <-writeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("stalled Write did not unblock after Interrupt")
	}

	waitDone := make(chan int, 1)
	go func() {
		code, _ := p.Wait()
		waitDone <- code
	}()
	select {
	case code := <-waitDone:
		if code == 0 {
			t.Errorf("child exit code = 0, want non-zero (interrupted)")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("child did not exit after Interrupt")
	}
}

// TestPTYBackgroundJobExit verifies that Read returns EOF promptly once the
// shell itself exits even if a background child still holds the slave PTY open,
// while still draining the shell's final output.
func TestPTYBackgroundJobExit(t *testing.T) {
	// On FreeBSD, when a session leader exits while a background child
	// still holds the slave PTY open, exit1 skips ttydev_close/tty_drain
	// and calls VOP_REVOKE -> tty_flush(FWRITE), discarding any unread
	// output still in ttyoutq.  Wait for an ack newline after printing
	// SHELL_BYE so the test reads the output before VOP_REVOKE fires,
	// while still exiting with sleep 30 holding the slave open.
	cmd := "trap '' HUP; sleep 30 & echo BG=$!; echo SHELL_BYE"
	if runtime.GOOS == "freebsd" {
		cmd += "; read _"
	}
	p, err := Start(StartConfig{
		Path: "/bin/sh",
		Args: []string{"sh", "-c", cmd},
		Env:  append(os.Environ(), "TERM=dumb"),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Close()

	type readRes struct {
		out string
		err error
	}
	done := make(chan readRes, 1)
	go func() {
		var buf bytes.Buffer
		tmp := make([]byte, 4096)
		acked := runtime.GOOS != "freebsd"
		for {
			n, rerr := p.Read(tmp)
			if n > 0 {
				buf.Write(tmp[:n])
				if !acked && strings.Contains(buf.String(), "SHELL_BYE") {
					acked = true
					_, _ = p.Write([]byte("\n"))
				}
			}
			if rerr != nil {
				done <- readRes{out: buf.String(), err: rerr}
				return
			}
		}
	}()

	var out string
	select {
	case res := <-done:
		out = res.out
		if res.err != io.EOF {
			t.Fatalf("Read ended with %v, want io.EOF (out=%q)", res.err, res.out)
		}
		if !strings.Contains(res.out, "SHELL_BYE") {
			t.Errorf("missing shell output before EOF: %q", res.out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Read hung waiting for background job holding slave PTY open")
	}

	if _, rest, ok := strings.Cut(out, "BG="); ok {
		if line, _, _ := strings.Cut(rest, "\n"); line != "" {
			line = strings.TrimSpace(line)
			if pid, err := strconv.Atoi(line); err == nil && pid > 0 {
				t.Cleanup(func() {
					if proc, err := os.FindProcess(pid); err == nil {
						_ = proc.Kill()
					}
				})
			}
		}
	}

	code, err := p.Wait()
	if err != nil || code != 0 {
		t.Errorf("Wait() = (%d, %v), want (0, nil)", code, err)
	}
}

// TestPTYFastExitRetainsOutput verifies that fast-exiting commands do not lose
// their output even when the caller waits briefly before calling Read.
func TestPTYFastExitRetainsOutput(t *testing.T) {
	const runs = 30
	for i := range runs {
		want := "FAST_OUT_" + strconv.Itoa(i)
		p, err := Start(StartConfig{
			Path: "/bin/sh",
			Args: []string{"sh", "-c", "echo " + want},
			Env:  append(os.Environ(), "TERM=dumb"),
		})
		if err != nil {
			t.Fatalf("run %d Start: %v", i, err)
		}
		if i%3 == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		out, rerr := io.ReadAll(p)
		code, werr := p.Wait()
		_ = p.Close()
		if rerr != nil && !errors.Is(rerr, unix.EIO) {
			t.Fatalf("run %d ReadAll: %v", i, rerr)
		}
		if werr != nil || code != 0 {
			t.Fatalf("run %d Wait = (%d, %v)", i, code, werr)
		}
		if !strings.Contains(string(out), want) {
			t.Fatalf("run %d output = %q, missing %q", i, string(out), want)
		}
	}
}

// TestPTYLargeOutputBackpressure checks that output larger than readBufLimit
// transfers completely once Read drains it, and that Close unblocks promptly
// even when the internal read buffer is full.
func TestPTYLargeOutputBackpressure(t *testing.T) {
	// Generate ~512 KiB of deterministic numbered lines (exceeding readBufLimit).
	const lines = 16000
	cmd := "awk 'BEGIN{for(i=0;i<" + strconv.Itoa(lines) + ";i++)printf \"LINE-%06d-0123456789abcdef\\n\", i}'"
	p, err := Start(StartConfig{
		Path: "/bin/sh",
		Args: []string{"sh", "-c", cmd},
		Env:  append(os.Environ(), "TERM=dumb"),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Close()

	// Pause briefly so pumpRead fills up to readBufLimit before Read starts.
	time.Sleep(30 * time.Millisecond)
	out, err := io.ReadAll(p)
	if err != nil && !errors.Is(err, unix.EIO) {
		t.Fatalf("ReadAll: %v", err)
	}
	code, werr := p.Wait()
	if werr != nil || code != 0 {
		t.Fatalf("Wait = (%d, %v)", code, werr)
	}
	got := string(out)
	if !strings.Contains(got, "LINE-000000-0123456789abcdef\n") ||
		!strings.Contains(got, "LINE-015999-0123456789abcdef\n") {
		t.Fatalf("large output truncated: len=%d", len(out))
	}
	if n := strings.Count(got, "\n"); n != lines {
		t.Fatalf("line count = %d, want %d", n, lines)
	}

	// Now fill the buffer and close without draining Read: Hangup must not block.
	p2, err := Start(StartConfig{
		Path: "/bin/sh",
		Args: []string{"sh", "-c", "awk 'BEGIN{while(1)print \"0123456789abcdef0123456789abcdef\"}'"},
		Env:  append(os.Environ(), "TERM=dumb"),
	})
	if err != nil {
		t.Fatalf("Start p2: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	closed := make(chan error, 1)
	go func() {
		closed <- p2.Hangup()
	}()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Hangup: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Hangup blocked while internal read buffer was full")
	}
	_, _ = p2.Wait()
}

func TestIoctlPgrp32(t *testing.T) {
	if got := ioctlPgrp32(0); got != 0 {
		t.Errorf("ioctlPgrp32(0) = %d, want 0", got)
	}
	if got := ioctlPgrp32(12345); got != 12345 {
		t.Errorf("ioctlPgrp32(12345) = %d, want 12345", got)
	}
	if strconv.IntSize == 64 {
		shifted := int(int64(12345) << 32)
		if got := ioctlPgrp32(shifted); got != 12345 {
			t.Errorf("ioctlPgrp32(12345<<32) = %d, want 12345", got)
		}
	}
}

func TestInterruptAfterExitDoesNotSignalReapedPid(t *testing.T) {
	p, err := Start(StartConfig{
		Path: "/bin/sh",
		Args: []string{"sh", "-c", "exit 0"},
		Env:  append(os.Environ(), "TERM=dumb"),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Close()
	_, _ = io.ReadAll(p)
	if code, err := p.Wait(); err != nil || code != 0 {
		t.Fatalf("Wait = (%d, %v)", code, err)
	}
	if err := p.Interrupt(); err != nil {
		t.Errorf("Interrupt after Wait = %v, want nil", err)
	}
}

func TestWriteChunk(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		limit int
		want  string
	}{
		{"disabled", "abcdef\ngh", 0, "abcdef\ngh"},
		{"fits", "abc\ndef", 10, "abc\ndef"},
		{"no newline", "abcdefghij", 4, "abcd"},
		{"splits after last newline", "a\nbc\ndefgh", 6, "a\nbc\n"},
		{"leading newline", "\nabcdef", 4, "\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(writeChunk([]byte(tc.in), tc.limit)); got != tc.want {
				t.Errorf("writeChunk(%q, %d) = %q, want %q", tc.in, tc.limit, got, tc.want)
			}
		})
	}
}

// TestPTYLargeInteractiveWrite sends a multi-line command exceeding macOS and
// BSD's 1024-byte TTYHOG in a single Write call to an interactive shell and
// verifies that no bytes are dropped across line-mode transitions.
func TestPTYLargeInteractiveWrite(t *testing.T) {
	p, err := Start(StartConfig{
		Path: "/bin/sh",
		Args: []string{"sh", "-i"},
		Env:  []string{"PATH=" + os.Getenv("PATH"), "TERM=dumb", "PS1=READY> "},
		Cols: 80,
		Rows: 24,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Hangup()

	outCh := make(chan string, 64)
	eofCh := make(chan struct{})
	go func() {
		defer close(eofCh)
		var buf [4096]byte
		for {
			n, rerr := p.Read(buf[:])
			if n > 0 {
				outCh <- string(buf[:n])
			}
			if rerr != nil {
				return
			}
		}
	}()

	var acc strings.Builder
	waitFor := func(want string, timeout time.Duration) {
		t.Helper()
		deadline := time.After(timeout)
		for !strings.Contains(acc.String(), want) {
			select {
			case chunk := <-outCh:
				acc.WriteString(chunk)
			case <-eofCh:
				t.Fatalf("EOF before %q; got %q", want, acc.String())
			case <-deadline:
				t.Fatalf("timeout waiting for %q; got %q", want, acc.String())
			}
		}
	}

	waitFor("READY> ", 5*time.Second)
	if runtime.GOOS == "dragonfly" {
		deadline := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(deadline) {
			mfd, ok := p.acquireFD()
			if !ok {
				break
			}
			tio, terr := p.getTermiosFD(mfd)
			p.releaseFD()
			if terr != nil || tio.Lflag&unix.ICANON == 0 {
				break
			}
			time.Sleep(200 * time.Microsecond)
		}
	}

	var payload strings.Builder
	filler := strings.Repeat("a", 450)
	for range 4 {
		payload.WriteString("true ")
		payload.WriteString(filler)
		payload.WriteString(" &&\n")
	}
	payload.WriteString("true ")
	payload.WriteString(filler)
	payload.WriteString(" && printf '%s_%s\\n' LARGE WRITE_OK\n")

	type writeRes struct {
		n   int
		err error
	}
	done := make(chan writeRes, 1)
	go func() {
		n, werr := p.Write([]byte(payload.String()))
		done <- writeRes{n, werr}
	}()

	waitFor("LARGE_WRITE_OK", 10*time.Second)
	res := <-done
	if res.err != nil || res.n != payload.Len() {
		t.Fatalf("Write = (%d, %v), want (%d, nil)", res.n, res.err, payload.Len())
	}
}

func TestWaitWritePaceCancel(t *testing.T) {
	p, err := Start(StartConfig{
		Path: "/bin/sh",
		Args: []string{"sh", "-c", "echo READY; exec sleep 10"},
		Env:  append(os.Environ(), "TERM=dumb"),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Hangup()
	readUntil(t, p, "READY", 5*time.Second)

	gen := p.WriteGen()
	resCh := make(chan error, 1)
	go func() {
		resCh <- p.waitWritePace(gen, 5*time.Second)
	}()
	time.Sleep(20 * time.Millisecond)
	p.cancelWrites()
	select {
	case err := <-resCh:
		if !errors.Is(err, ErrWriteCanceled) {
			t.Fatalf("waitWritePace after cancelWrites = %v, want ErrWriteCanceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waitWritePace did not unblock promptly after cancelWrites")
	}

	gen = p.WriteGen()
	go func() {
		if _, ok := p.acquireFD(); !ok {
			resCh <- os.ErrClosed
			return
		}
		defer p.releaseFD()
		resCh <- p.waitWritePace(gen, 5*time.Second)
	}()
	time.Sleep(20 * time.Millisecond)
	_ = p.Hangup()
	select {
	case err := <-resCh:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("waitWritePace after Hangup = %v, want os.ErrClosed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waitWritePace did not unblock promptly after Hangup")
	}
}

func TestPTYStartErrors(t *testing.T) {
	dir := t.TempDir()
	nonExec := filepath.Join(dir, "plain")
	if err := os.WriteFile(nonExec, []byte("#!/bin/sh\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		cfg  StartConfig
	}{
		{"missing binary", StartConfig{Path: filepath.Join(dir, "nope"), Args: []string{"nope"}}},
		{"directory", StartConfig{Path: dir, Args: []string{dir}}},
		{"not executable", StartConfig{Path: nonExec, Args: []string{nonExec}}},
		{"missing dir", StartConfig{Path: "/bin/sh", Args: []string{"sh", "-c", "true"}, Dir: filepath.Join(dir, "nodir")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Start(tc.cfg)
			if err == nil {
				_ = p.Hangup()
				t.Fatalf("Start(%s) succeeded, want error", tc.name)
			}
		})
	}
}
