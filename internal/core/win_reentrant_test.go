//go:build unix

package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/proto"
)

// TestWinReentrantOutflushDeferral verifies that terminal edit messages
// (Tshelltype, Tshellcut) arriving while the host is blocked in outflush()
// waiting for Tack are deferred until outflush() returns rather than
// re-entering fileupdate/outflush.  Without deferral:
//   - OpClearLine + Tshelltype hits ?changes not in sequence (because f.seq is
//     still s.seq with stale f.hiposn while f.b.nc() shrank), drops the
//     replacement OpText, and skips Hunlockfile.
//   - Tshellcut during a multi-chunk raspflush or OpText hits ?changes not in
//     sequence or corrupts f.epsilon and s.waitack.
func TestWinReentrantOutflushDeferral(t *testing.T) {
	t.Run("clearline followed by reentrant Tshelltype", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)

		fifo0 := filepath.Join(dir, "sync0")
		fifo1 := filepath.Join(dir, "sync1")
		fifo2 := filepath.Join(dir, "sync2")
		for _, p := range []string{fifo0, fifo1, fifo2} {
			if err := unix.Mkfifo(p, 0o600); err != nil {
				t.Fatal(err)
			}
		}

		wake := make(chan struct{}, 1)
		l := link.New(func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		})
		var stderr bytes.Buffer
		done := make(chan string, 1)
		go func() {
			done <- Run(Config{Shell: "/bin/sh", WinShell: "/bin/sh"}, l.Host(), l.Host(), &stderr)
			l.Done()
		}()
		term := NewTerm(&termEnd{l: l, wake: wake}, &termEnd{l: l, wake: wake})
		defer func() {
			term.Shutdown()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("host did not exit")
			}
		}()

		readUntil := func(pred func(string) bool, autoAck bool) []string {
			t.Helper()
			var got []string
			deadline := time.After(5 * time.Second)
			for {
				select {
				case m, ok := <-term.read:
					if !ok {
						t.Fatalf("unexpected EOF; got %q", got)
					}
					s := m.String()
					term.update(m)
					got = append(got, s)
					if autoAck && s == "Hack" {
						term.Send(Tack)
					}
					if pred(s) {
						return got
					}
				case <-deadline:
					t.Fatalf("timed out; got %q", got)
				}
			}
		}

		readUntil(func(s string) bool { return strings.HasPrefix(s, "Hversion") }, false)
		term.Send(Tversion, uint16(2))
		term.Send(Tfeatures, uint32(proto.FeatureShell))
		term.Send(Tstartcmdfile, uint64(CmdFile))
		readUntil(func(s string) bool { return s == "Hunlock" }, true)

		// Shell waits on sync0, prints "PROMPT", blocks on sync1, then
		// emits "\rAFTER\n" (OpClearLine + OpText) and blocks on sync2.
		term.Cmd("W read g0 < sync0; printf 'PROMPT'; read g1 < sync1; printf '\\rAFTER\\n'; read g2 < sync2\n")
		readUntil(func(s string) bool { return s == "Hunlock" }, true)
		term.Send(Tstartfile, uint16(1), uint64(0x2000))
		readUntil(func(s string) bool { return s == "Hunlock" }, true)

		// Trigger "PROMPT" after the shell window is bound.
		if err := os.WriteFile(fifo0, []byte("\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		readUntil(func(s string) bool { return s == "Hgrow tag=1 p=0 n=6" }, true)
		readUntil(func(s string) bool { return s == "Hack" }, true)

		// Unblock sync1 so the shell emits "\rAFTER\n".
		if err := os.WriteFile(fifo1, []byte("\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Hold Tack when OpClearLine sends Hcut + Hack.
		readUntil(func(s string) bool { return s == "Hcut tag=1 p=0 n=6" }, false)
		readUntil(func(s string) bool { return s == "Hack" }, false)

		// Deliver Tshelltype ahead of Tack while the host is in
		// outflush() with f.seq==s.seq, f.hiposn==6, and f.b.nc()==0.
		term.Send(Tshelltype, uint16(1), uint32(6), uint16(proto.ShellTypeAtEnd), "x")
		term.Send(Tcheck, uint16(1))
		term.Send(Tack)

		var all []string
		gotAfter := false
		gotX := false
		gotUnlock := false
		deadline := time.After(5 * time.Second)
		for !(gotAfter && gotX && gotUnlock) {
			select {
			case m, ok := <-term.read:
				if !ok {
					t.Fatalf("unexpected EOF; all = %q", all)
				}
				s := m.String()
				term.update(m)
				all = append(all, s)
				if s == "Hack" {
					term.Send(Tack)
				}
				if strings.Contains(s, "changes not in sequence") {
					t.Fatalf("got ?changes not in sequence: %q", all)
				}
				if s == "Hgrow tag=1 p=0 n=6" {
					gotAfter = true
				}
				if s == "Hgrow tag=1 p=6 n=1" {
					gotX = true
				}
				if s == "Hunlockfile tag=1" {
					gotUnlock = true
				}
			case <-deadline:
				t.Fatalf("timed out (gotAfter=%v gotX=%v gotUnlock=%v); all = %q",
					gotAfter, gotX, gotUnlock, all)
			}
		}

		// Verify the shell buffer holds "AFTER\nx" intact.
		term.Send(Trequest, uint16(1), uint32(0), uint16(32))
		msgs := readUntil(func(s string) bool { return strings.HasPrefix(s, "Hdata tag=1") }, true)
		if got := msgs[len(msgs)-1]; !strings.Contains(got, `"AFTER\nx"`) {
			t.Errorf("buffer data = %q, want \"AFTER\\nx\"", got)
		}

		// Let the shell exit cleanly.
		_ = os.WriteFile(fifo2, []byte("\n"), 0o600)
	})

	t.Run("output followed by reentrant Tshellcut and Tshelltype", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)

		fifo0 := filepath.Join(dir, "sync0")
		fifo1 := filepath.Join(dir, "sync1")
		fifo2 := filepath.Join(dir, "sync2")
		for _, p := range []string{fifo0, fifo1, fifo2} {
			if err := unix.Mkfifo(p, 0o600); err != nil {
				t.Fatal(err)
			}
		}

		wake := make(chan struct{}, 1)
		l := link.New(func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		})
		var stderr bytes.Buffer
		done := make(chan string, 1)
		go func() {
			done <- Run(Config{Shell: "/bin/sh", WinShell: "/bin/sh"}, l.Host(), l.Host(), &stderr)
			l.Done()
		}()
		term := NewTerm(&termEnd{l: l, wake: wake}, &termEnd{l: l, wake: wake})
		defer func() {
			term.Shutdown()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("host did not exit")
			}
		}()

		readUntil := func(pred func(string) bool, autoAck bool) []string {
			t.Helper()
			var got []string
			deadline := time.After(5 * time.Second)
			for {
				select {
				case m, ok := <-term.read:
					if !ok {
						t.Fatalf("unexpected EOF; got %q", got)
					}
					s := m.String()
					term.update(m)
					got = append(got, s)
					if autoAck && s == "Hack" {
						term.Send(Tack)
					}
					if pred(s) {
						return got
					}
				case <-deadline:
					t.Fatalf("timed out; got %q", got)
				}
			}
		}

		readUntil(func(s string) bool { return strings.HasPrefix(s, "Hversion") }, false)
		term.Send(Tversion, uint16(2))
		term.Send(Tfeatures, uint32(proto.FeatureShell))
		term.Send(Tstartcmdfile, uint64(CmdFile))
		readUntil(func(s string) bool { return s == "Hunlock" }, true)

		// Shell prints "A" after sync0, "HELLO\n" after sync1, then
		// waits on sync2.
		term.Cmd("W read g0 < sync0; printf 'A'; read g1 < sync1; printf 'HELLO\\n'; read g2 < sync2\n")
		readUntil(func(s string) bool { return s == "Hunlock" }, true)
		term.Send(Tstartfile, uint16(1), uint64(0x2000))
		readUntil(func(s string) bool { return s == "Hunlock" }, true)

		if err := os.WriteFile(fifo0, []byte("\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		readUntil(func(s string) bool { return s == "Hgrow tag=1 p=0 n=1" }, true)
		readUntil(func(s string) bool { return s == "Hack" }, true)

		if err := os.WriteFile(fifo1, []byte("\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Hold Tack on "HELLO\n" (Hgrow p=1 n=6, f.hiposn=1).
		readUntil(func(s string) bool { return s == "Hgrow tag=1 p=1 n=6" }, false)
		readUntil(func(s string) bool { return s == "Hack" }, false)

		// Deliver Tshellcut at p0=0 (< f.hiposn=1!) and Tshelltype
		// ahead of Tack.
		term.Send(Tshellcut, uint16(1), uint32(0), uint32(1), uint16(0))
		term.Send(Tshelltype, uint16(1), uint32(0), uint16(proto.ShellTypeAtEnd), "!")
		term.Send(Tack)

		unlocks := 0
		var all []string
		deadline := time.After(5 * time.Second)
		for unlocks < 2 {
			select {
			case m, ok := <-term.read:
				if !ok {
					t.Fatalf("unexpected EOF; all = %q", all)
				}
				s := m.String()
				term.update(m)
				all = append(all, s)
				if s == "Hack" {
					term.Send(Tack)
				}
				if strings.Contains(s, "changes not in sequence") {
					t.Fatalf("got ?changes not in sequence: %q", all)
				}
				if s == "Hunlockfile tag=1" {
					unlocks++
				}
			case <-deadline:
				t.Fatalf("timed out waiting for 2 Hunlockfile messages (got %d); all = %q", unlocks, all)
			}
		}

		// Buffer should have "A" cut from index 0 and "!" appended:
		// "HELLO\n!".
		term.Send(Trequest, uint16(1), uint32(0), uint16(32))
		msgs := readUntil(func(s string) bool { return strings.HasPrefix(s, "Hdata tag=1") }, true)
		if got := msgs[len(msgs)-1]; !strings.Contains(got, `"HELLO\n!"`) {
			t.Errorf("buffer data = %q, want \"HELLO\\n!\"", got)
		}

		_ = os.WriteFile(fifo2, []byte("\n"), 0o600)
	})
}
