//go:build linux

package lineedit

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// openPTY allocates a Linux PTY master/slave pair for testing real terminal
// behavior without external tools.
func openPTY(t *testing.T, cols, rows uint16) (master, slave *os.File) {
	t.Helper()
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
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

func TestIsTerminal(t *testing.T) {
	_, slave := openPTY(t, 80, 24)
	if !IsTerminal(slave.Fd()) {
		t.Errorf("IsTerminal(pty slave) = false, want true")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if IsTerminal(r.Fd()) {
		t.Errorf("IsTerminal(pipe) = true, want false")
	}
}

func TestPTYRawAndCookedRestoration(t *testing.T) {
	master, slave := openPTY(t, 80, 24)
	orig, err := getTermios(int(slave.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if orig.Lflag&(unix.ICANON|unix.ECHO) != unix.ICANON|unix.ECHO {
		t.Fatalf("initial slave termios not cooked: Lflag=%#x", orig.Lflag)
	}

	ed := New(slave, slave)
	defer ed.Close()

	// Drain master output so PTY writes never block.
	go io.Copy(io.Discard, master)

	type res struct {
		line string
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		line, err := ed.ReadLine(true)
		ch <- res{line, err}
	}()

	// Wait for ReadLine to enter raw mode.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := getTermios(int(slave.Fd()))
		if err == nil && cur.Lflag&(unix.ICANON|unix.ECHO) == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cur, _ := getTermios(int(slave.Fd()))
	if cur.Lflag&(unix.ICANON|unix.ECHO) != 0 {
		t.Fatalf("slave did not enter raw mode: Lflag=%#x", cur.Lflag)
	}

	// Send arrow-edited text: "ac" + Left + "b" + Enter.
	if _, err := master.Write([]byte("ac\x1b[Db\r")); err != nil {
		t.Fatal(err)
	}
	got := <-ch
	if got.err != nil || got.line != "abc" {
		t.Fatalf("ReadLine = (%q, %v), want (\"abc\", nil)", got.line, got.err)
	}

	// After ReadLine returns, cooked mode must be restored.
	after, err := getTermios(int(slave.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if after.Lflag != orig.Lflag {
		t.Errorf("after ReadLine Lflag = %#x, want restored %#x", after.Lflag, orig.Lflag)
	}

	// Verify Ctrl-C also restores cooked mode and returns ErrInterrupt.
	go func() {
		line, err := ed.ReadLine(true)
		ch <- res{line, err}
	}()
	time.Sleep(20 * time.Millisecond)
	if _, err := master.Write([]byte("oops\x03")); err != nil {
		t.Fatal(err)
	}
	got = <-ch
	if !errors.Is(got.err, ErrInterrupt) {
		t.Fatalf("Ctrl-C ReadLine = (%q, %v), want ErrInterrupt", got.line, got.err)
	}
	after, _ = getTermios(int(slave.Fd()))
	if after.Lflag != orig.Lflag {
		t.Errorf("after Ctrl-C Lflag = %#x, want restored %#x", after.Lflag, orig.Lflag)
	}
}

func TestTTYSignalRestoresCookedMode(t *testing.T) {
	if os.Getenv("GAMGEE_LINEEDIT_SIG_HELPER") != "" {
		ed := New(os.Stdin, os.Stderr)
		defer ed.Close()
		_, _ = ed.ReadLine(true)
		return
	}

	master, slave := openPTY(t, 80, 24)
	orig, err := getTermios(int(slave.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	go io.Copy(io.Discard, master)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestTTYSignalRestoresCookedMode$")
	cmd.Env = append(os.Environ(), "GAMGEE_LINEEDIT_SIG_HELPER=1")
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	// Wait until child enters raw mode.
	deadline := time.Now().Add(5 * time.Second)
	entered := false
	for time.Now().Before(deadline) {
		cur, err := getTermios(int(slave.Fd()))
		if err == nil && cur.Lflag&(unix.ICANON|unix.ECHO) == 0 {
			entered = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !entered {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("child process did not enter raw mode")
	}

	// Send SIGTERM; child must restore cooked mode before terminating.
	if err := cmd.Process.Signal(unix.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	after, err := getTermios(int(slave.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if after.Lflag != orig.Lflag {
		t.Errorf("after SIGTERM Lflag = %#x, want restored %#x", after.Lflag, orig.Lflag)
	}
}

func TestPTYSetStopAndIdleAndHangup(t *testing.T) {
	t.Run("stop_restores_cooked", func(t *testing.T) {
		master, slave := openPTY(t, 80, 24)
		orig, err := getTermios(int(slave.Fd()))
		if err != nil {
			t.Fatal(err)
		}
		go io.Copy(io.Discard, master)

		ed := New(slave, slave)
		defer ed.Close()
		stop := make(chan struct{})
		ed.SetStop(stop)

		errCh := make(chan error, 1)
		go func() {
			_, err := ed.ReadLine(true)
			errCh <- err
		}()

		// Wait for raw mode.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			cur, err := getTermios(int(slave.Fd()))
			if err == nil && cur.Lflag&(unix.ICANON|unix.ECHO) == 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if _, err := master.Write([]byte("abc")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
		close(stop)

		select {
		case err := <-errCh:
			if !errors.Is(err, ErrStopped) {
				t.Fatalf("ReadLine err = %v, want ErrStopped", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ReadLine did not wake on stop")
		}
		after, err := getTermios(int(slave.Fd()))
		if err != nil {
			t.Fatal(err)
		}
		if after.Lflag != orig.Lflag {
			t.Errorf("after stop Lflag = %#x, want restored %#x", after.Lflag, orig.Lflag)
		}
	})

	t.Run("idle_fires_on_timeout", func(t *testing.T) {
		master, slave := openPTY(t, 80, 24)
		go io.Copy(io.Discard, master)

		ed := New(slave, slave)
		defer ed.Close()
		fired := make(chan struct{}, 1)
		saved := false
		ed.SetIdle(func(timedOut bool) time.Duration {
			if saved {
				return -1
			}
			if timedOut {
				saved = true
				select {
				case fired <- struct{}{}:
				default:
				}
				return -1
			}
			return 40 * time.Millisecond
		})

		done := make(chan string, 1)
		go func() {
			line, err := ed.ReadLine(true)
			if err != nil {
				done <- "ERR:" + err.Error()
				return
			}
			done <- line
		}()

		select {
		case <-fired:
		case <-time.After(2 * time.Second):
			t.Fatal("idle callback did not fire")
		}
		if _, err := master.Write([]byte("ok\r")); err != nil {
			t.Fatal(err)
		}
		if got := <-done; got != "ok" {
			t.Errorf("ReadLine = %q, want \"ok\"", got)
		}
	})

	t.Run("pty_master_close_returns_stopped", func(t *testing.T) {
		master, slave := openPTY(t, 80, 24)
		ed := New(slave, slave)
		defer ed.Close()
		stop := make(chan struct{})
		ed.SetStop(stop)

		errCh := make(chan error, 1)
		go func() {
			_, err := ed.ReadLine(true)
			errCh <- err
		}()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			cur, err := getTermios(int(slave.Fd()))
			if err == nil && cur.Lflag&(unix.ICANON|unix.ECHO) == 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		master.Close()

		select {
		case err := <-errCh:
			if !errors.Is(err, ErrStopped) {
				t.Fatalf("after master close err = %v, want ErrStopped", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ReadLine did not exit after PTY master close")
		}
	})
}

// TestUnixTTYPollSelectFallback verifies the select(2) fallback path used when
// poll(2) returns POLLNVAL (such as on /dev/tty on macOS): timeouts, readable
// input, wakeup signals, and EBADF on a closed descriptor.
func TestUnixTTYPollSelectFallback(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer inW.Close()

	tty := newUnixTTY(inR, inW).(*unixTTY)
	defer tty.close()
	tty.useSelect = true

	// 1. Timeout when no data arrives.
	if err := tty.poll(20 * time.Millisecond); !errors.Is(err, errTimeout) {
		t.Fatalf("pollSelect timeout = %v, want errTimeout", err)
	}

	// 2. Wakeup pipe delivers resize signal while waiting.
	done := make(chan error, 1)
	go func() {
		done <- tty.poll(-1)
	}()
	time.Sleep(20 * time.Millisecond)
	tty.resized.Store(true)
	_, _ = unix.Write(tty.pipeW, []byte{1})
	select {
	case err := <-done:
		if !errors.Is(err, errResize) {
			t.Fatalf("pollSelect wakeup = %v, want errResize", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pollSelect did not wake up on resize pipe")
	}

	// 3. Readable input returns nil.
	if _, err := inW.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := tty.poll(time.Second); err != nil {
		t.Fatalf("pollSelect readable = %v, want nil", err)
	}
	var buf [1]byte
	if _, err := inR.Read(buf[:]); err != nil {
		t.Fatal(err)
	}

	// 4. Closed fd hits EBADF (via poll POLLNVAL -> pollSelect EBADF -> ErrStopped).
	tty.useSelect = false
	inR.Close()
	if err := tty.poll(time.Second); !errors.Is(err, ErrStopped) {
		t.Fatalf("poll on closed fd = %v, want ErrStopped", err)
	}
}
