//go:build linux

package tui

import (
	"fmt"
	"os"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func openTestPTY(t *testing.T) (master *os.File, slavePath string) {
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
	return master, fmt.Sprintf("/dev/pts/%d", ptn)
}

func TestPollTtyDrainStopAndRestart(t *testing.T) {
	for _, useSelect := range []bool{false, true} {
		name := "poll"
		if useSelect {
			name = "select"
		}
		t.Run(name, func(t *testing.T) {
			master, slavePath := openTestPTY(t)
			pt, err := newPollTty(slavePath)
			if err != nil {
				t.Fatalf("newPollTty: %v", err)
			}
			defer pt.Close()

			if err := pt.Start(); err != nil {
				t.Fatalf("Start: %v", err)
			}
			pt.mu.Lock()
			pt.useSelect = useSelect
			pt.mu.Unlock()

			// Start a blocked Read, then Drain and Stop; Read must
			// return promptly without staying asleep on the PTY.
			readDone := make(chan error, 1)
			go func() {
				var buf [64]byte
				_, rerr := pt.Read(buf[:])
				readDone <- rerr
			}()
			time.Sleep(20 * time.Millisecond)

			if err := pt.Drain(); err != nil {
				t.Fatalf("Drain: %v", err)
			}
			if err := pt.Stop(); err != nil {
				t.Fatalf("Stop: %v", err)
			}
			select {
			case err := <-readDone:
				if err == nil {
					t.Fatal("blocked Read returned nil error after Drain/Stop")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("blocked Read did not unblock after Drain/Stop")
			}

			// Restart and verify the very first bytes written to
			// master are delivered intact (no stale reader left
			// sleeping on the PTY).
			if err := pt.Start(); err != nil {
				t.Fatalf("second Start: %v", err)
			}
			pt.mu.Lock()
			pt.useSelect = useSelect
			pt.mu.Unlock()

			const want = "AC\x1b[DB"
			if _, err := master.Write([]byte(want)); err != nil {
				t.Fatalf("master.Write: %v", err)
			}
			buf := make([]byte, 64)
			n, err := pt.Read(buf)
			if err != nil {
				t.Fatalf("Read after restart: %v", err)
			}
			if string(buf[:n]) != want {
				t.Fatalf("Read after restart = %q, want %q", string(buf[:n]), want)
			}
		})
	}
}
