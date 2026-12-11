//go:build linux

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func openTestPTY(t *testing.T, cols, rows uint16) (master, slave *os.File) {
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

	send := func(s string) {
		t.Helper()
		if _, err := master.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Type "s/world/gamge/" with a typo, move left twice with arrow keys,
	//    insert 'e', press Ctrl-A to prepend ',', and press Enter.
	send("s/world/gamge/\x1b[D\x1b[De\x01,\r")
	// 2. Type a bogus line and cancel it with Ctrl-C (must not exit or print ?interrupt).
	send("garbage\x03")
	// 3. Start multi-line append, type a line, cancel with Ctrl-C -> ?interrupt.
	send("a\nabort me\x03")
	waitForContains(t, &ptyOut, "?interrupt")
	// 4. Print buffer to confirm substitution worked and aborted append did not.
	send(",p\r")
	waitForContains(t, &ptyOut, "hello gamgee")
	// 5. Recall ",s/world/gamgee/" using Ctrl-R, jump to end, change gamgee->sam.
	send("\x12gamgee\x05\x1b\x7f\x1b\x7fgamgee/sam/\r")
	// 6. First Ctrl-D on dirty file warns ?changed files without exiting.
	send("\x04")
	waitForContains(t, &ptyOut, "?changed files")
	// 7. Write file and exit cleanly with Ctrl-D.
	send("w\r\x04")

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
		// Edit "2" -> "1,2p" using Ctrl-A, Ctrl-E.
		if _, err := master.Write([]byte("2\x011,\x05p\r\x04")); err != nil {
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
