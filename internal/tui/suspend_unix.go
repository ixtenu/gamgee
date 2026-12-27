//go:build unix

package tui

import (
	"errors"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gdamore/tcell/v3"
	"golang.org/x/sys/unix"
)

const suspendFallback = 100 * time.Millisecond

// notifyCONT subscribes to SIGCONT so the UI loop knows when the process has
// been resumed.
//
// We deliberately do not call signal.Notify on SIGTSTP: Go's runtime installs
// its own handler on Notify and does not remove it on Stop/Reset for
// _SigDefault signals, which would prevent subsequent SIGTSTP from stopping
// the process.  Leaving SIGTSTP at its inherited disposition keeps SIG_DFL
// intact for the suspend command and preserves SIG_IGN when inherited.
func notifyCONT() (chan os.Signal, func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGCONT)
	return ch, func() { signal.Stop(ch) }
}

// canSuspend reports whether SIGTSTP can stop this process.  It returns false
// when SIGTSTP is ignored or when this process group is led by the session
// leader (for example, "xterm -e gamgee -t" or "tmux new-window gamgee -t"),
// which is an orphaned process group where POSIX/Unix silently drops SIGTSTP.
func canSuspend() bool {
	if signal.Ignored(syscall.SIGTSTP) {
		return false
	}
	sid, err := unix.Getsid(0)
	if err != nil {
		return true
	}
	pgid, err := unix.Getpgid(0)
	return err != nil || sid != pgid
}

// stopWithTSTP stops the current process group with SIGTSTP and waits for
// SIGCONT on contCh.
func stopWithTSTP(contCh chan os.Signal) {
	if contCh != nil {
		drainSignals(contCh)
	}

	// Signal the entire process group (0), matching terminal ^Z so a parent
	// wrapper in the same job (such as "git commit") stops with gamgee.
	_ = syscall.Kill(0, syscall.SIGTSTP)

	// Wait for SIGCONT.  The fallback timer cannot fire while the process
	// is actually frozen in TASK_STOPPED, yet avoids deadlocking if the
	// kernel silently dropped SIGTSTP (such as in a non-leader orphaned
	// process group) and prevents racing ahead into Resume before all
	// threads are frozen.
	timer := time.NewTimer(suspendFallback)
	defer timer.Stop()
	select {
	case <-contCh:
	case <-timer.C:
	}
	if contCh != nil {
		drainSignals(contCh)
	}
}

func drainSignals(ch chan os.Signal) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// resumeScreen resumes s, retrying if a job-control stop (such as SIGTTOU after
// "bg" followed by "fg") interrupted tcsetattr with EINTR.
func resumeScreen(s tcell.Screen) error {
	for {
		err := s.Resume()
		if err == nil || !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
