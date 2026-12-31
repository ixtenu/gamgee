// Package tui is the text-mode front end: a terminal interface drawn with
// tcell/v3 on top of a terminal state machine (package term) that talks to a
// host (package core) in the same process.
package tui

import (
	"bytes"
	"fmt"
	"image"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gdamore/tcell/v3"

	"github.com/ixtenu/gamgee/internal/cells"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/frontend"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/term"
)

// DisplayConfig holds the display and input settings that can be updated when
// the configuration file is reloaded.  Font and color settings are ignored in
// text mode.
type DisplayConfig struct {
	Keys              *keys.Table // nil means keys.Default()
	WheelLines        int         // lines scrolled by one notch of the wheel; 0 means 3
	DoubleClick       int         // double-click interval, in milliseconds; 0 means 500
	FocusFollowsMouse bool        // moving the pointer into a window makes it current
}

// Options configure the text-mode editor.
type Options struct {
	Core core.Config // for the host
	Keys *keys.Table // nil means keys.Default()

	WheelLines        int  // lines scrolled by one notch of the wheel; 0 means 3
	DoubleClick       int  // double-click interval, in milliseconds; 0 means 500
	FocusFollowsMouse bool // moving the pointer into a window makes it current

	// ReloadConfig, if not nil, is called by the host when the C command
	// reloads the configuration file.
	ReloadConfig func() (core.HostConfig, DisplayConfig, error)

	// Commands are sam commands to run once the host has started, as if
	// another gamgee had sent them.
	Commands      []string
	QuietCommands bool

	// LogInput prints every terminal input event to LogWriter (if non-nil)
	// or Stderr when Stderr is not a terminal.
	LogInput  bool
	LogWriter io.Writer

	// Screen, if non-nil, is used instead of tcell.NewScreen() (for tests).
	Screen tcell.Screen

	// Stderr receives final diagnostics and buffered host stderr output
	// after the terminal screen is restored.  Nil defaults to os.Stderr.
	Stderr io.Writer

	// NoSignals disables OS signal handlers (used by in-process tests).
	NoSignals bool

	// NoRemote disables listening on the remote -B/-E socket (used by tests
	// that do not want to touch GAMGEE_SOCKET).
	NoRemote bool

	// suspendStop, if non-nil, replaces stopping the process with SIGTSTP
	// during suspend (used by in-process tests).
	suspendStop func()
}

const (
	defaultWheelLines = 3
	clipboardTimeout  = 250 * time.Millisecond
	maxHostErrBytes   = 64 << 10
)

// cappedBuffer holds host diagnostics written while the alternate screen owns
// the terminal, to be flushed to real stderr once screen.Fini() has run.
type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := maxHostErrBytes - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) Flush(w io.Writer) {
	if w == nil {
		return
	}
	b.mu.Lock()
	data := bytes.Clone(b.buf.Bytes())
	b.buf.Reset()
	b.mu.Unlock()
	if len(data) > 0 {
		_, _ = w.Write(data)
	}
}

type ui struct {
	o        Options
	screen   tcell.Screen
	finiOnce sync.Once
	bridge   *frontend.Bridge
	term     *term.Term
	measurer cells.WideMeasurer
	size     image.Point

	wakeCh  chan struct{}
	hostErr cappedBuffer
	stderr  io.Writer

	// Reloaded display configurations queued by the host goroutine until
	// Hconfig arrives on the UI goroutine.
	reloadMu    sync.Mutex
	reloads     []DisplayConfig
	reloadReady int

	startTime     time.Time
	focused       bool
	checkDisk     bool
	needSync      bool
	suspendWanted bool
	redrawWanted  bool

	// Bracketed paste accumulation.
	pasting       bool
	pasteEatLF    bool
	pasteEndMatch int
	pasteBuf      strings.Builder

	// OSC 52 clipboard state.
	clipWanted   bool
	clipWaiting  bool
	clipReadDead bool

	// Input logging writer (nil unless LogInput is enabled and safe).
	logw io.Writer
}

func (u *ui) Read()             { u.clipWanted = true }
func (u *ui) Write(text []byte) { u.screen.SetClipboard(text) }

func (u *ui) wake() {
	select {
	case u.wakeCh <- struct{}{}:
	default:
	}
}

func (u *ui) finiScreen() {
	u.finiOnce.Do(func() {
		if u.screen != nil {
			u.screen.Fini()
		}
	})
}

func (u *ui) wheelLines() int {
	if u.o.WheelLines > 0 {
		return u.o.WheelLines
	}
	return defaultWheelLines
}

func (u *ui) syncMouse() {
	if u.o.FocusFollowsMouse {
		u.screen.EnableMouse(tcell.MouseButtonEvents, tcell.MouseDragEvents, tcell.MouseMotionEvents)
	} else {
		u.screen.EnableMouse(tcell.MouseButtonEvents, tcell.MouseDragEvents)
	}
}

// Run opens the terminal screen and runs the text-mode editor until it exits,
// returning the process exit status.
func Run(o Options) (exitCode int) {
	errw := o.Stderr
	if errw == nil {
		errw = os.Stderr
	}
	s := o.Screen
	if s == nil {
		if !o.NoSignals {
			waitForeground(nil)
		}
		var err error
		s, err = newScreen()
		if err != nil {
			fmt.Fprintf(errw, "gamgee: %v\n", err)
			return 1
		}
	}
	if err := s.Init(); err != nil {
		fmt.Fprintf(errw, "gamgee: %v\n", err)
		return 1
	}

	u := &ui{
		o:         o,
		screen:    s,
		measurer:  cells.NewWideMeasurer(),
		wakeCh:    make(chan struct{}, 1),
		stderr:    errw,
		startTime: time.Now(),
		focused:   true,
	}
	if o.LogInput {
		u.logw = o.LogWriter
		if u.logw == nil {
			u.logw = &u.hostErr
		}
	}

	defer func() {
		if r := recover(); r != nil {
			if u.bridge != nil {
				u.bridge.StopHost(&u.hostErr)
				u.bridge.CloseRemote()
			}
			u.finiScreen()
			u.hostErr.Flush(errw)
			fmt.Fprintf(errw, "gamgee: internal error: %v\n%s", r, debug.Stack())
			exitCode = 2
		}
	}()

	s.SetTitle("gamgee")
	s.EnablePaste()
	s.EnableFocus()
	u.syncMouse()
	s.SetCursorStyle(tcell.CursorStyleSteadyBar)

	w, h := s.Size()
	u.size = image.Pt(max(w, 1), max(h, 1))

	u.bridge = frontend.New(u.wake)
	if !o.NoRemote {
		u.bridge.ListenRemote(&u.hostErr)
		defer u.bridge.CloseRemote()
	}

	var sigCh chan os.Signal
	var pipeCh chan os.Signal
	var contCh chan os.Signal
	if !o.NoSignals {
		pipeCh = make(chan os.Signal, 1)
		signal.Notify(pipeCh, syscall.SIGPIPE)
		defer signal.Stop(pipeCh)

		sigCh = make(chan os.Signal, 4)
		signal.Notify(sigCh, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
		defer signal.Stop(sigCh)

		var stopCONT func()
		contCh, stopCONT = notifyCONT()
		defer stopCONT()
	}

	u.term = term.New(term.Config{
		Measurer:          u.measurer,
		Metrics:           term.CellMetrics,
		Screen:            image.Rectangle{Max: u.size},
		Send:              u.bridge.Link.Send,
		Clipboard:         u,
		Keys:              u.o.Keys,
		FocusFollowsMouse: u.o.FocusFollowsMouse,
		DoubleClick:       u.o.DoubleClick,
		Open:              u.bridge.QueueOpen,
		Reload: func() {
			u.reloadReady++
		},
		Suspend: func() {
			u.suspendWanted = true
		},
		Redraw: func() {
			u.redrawWanted = true
		},
		Interrupt: u.bridge.Interrupt,
	})

	cfg := u.o.Core
	if u.o.ReloadConfig != nil {
		cfg.ReloadConfig = u.reloadConfig
	}
	u.bridge.StartHost(cfg, &u.hostErr)
	frontend.QueueCommands(u.term, u.o.Commands, u.o.QuietCommands)

	var (
		ticker    *time.Ticker
		tickC     <-chan time.Time
		clipTimer *time.Timer
		clipC     <-chan time.Time
		runErr    error
		gotSig    os.Signal
	)
	stopTicker := func() {
		if ticker != nil {
			ticker.Stop()
			ticker = nil
			tickC = nil
		}
	}
	defer stopTicker()
	stopClipTimer := func() {
		if clipTimer != nil {
			clipTimer.Stop()
			clipTimer = nil
			clipC = nil
		}
	}
	defer stopClipTimer()

	syncTick := func() {
		if u.term.Ticking() {
			if ticker == nil {
				ticker = time.NewTicker(term.TickInterval)
				tickC = ticker.C
			}
		} else {
			stopTicker()
		}
	}

	startClipRead := func() {
		if !u.clipWanted {
			return
		}
		u.clipWanted = false
		if u.clipReadDead && !s.HasClipboard() {
			u.term.Clipboard(nil)
			return
		}
		u.clipWaiting = true
		stopClipTimer()
		clipTimer = time.NewTimer(clipboardTimeout)
		clipC = clipTimer.C
		s.GetClipboard()
	}

	// Process initial host messages and draw the first frame.
	u.serve()
	startClipRead()
	syncTick()
	u.redraw()

	handleCont := func() bool {
		// Resumed after an external stop (such as SIGSTOP or SIGTSTP):
		// if a termination signal arrived too, exit without flashing
		// the alternate screen back up; otherwise re-enter raw mode
		// and terminal modes, sync the size, and check disk.
		select {
		case sig := <-sigCh:
			gotSig = sig
			return false
		default:
		}
		if u.o.Screen == nil && !u.o.NoSignals {
			if sig := waitForeground(sigCh); sig != nil {
				gotSig = sig
				return false
			}
			if contCh != nil {
				drainSignals(contCh)
			}
		}
		stopTicker()
		stopClipTimer()
		if u.clipWaiting {
			u.clipWaiting = false
			u.term.Clipboard(nil)
		}
		u.pasting = false
		u.pasteEatLF = false
		u.pasteEndMatch = 0
		u.pasteBuf.Reset()
		if err := u.screen.Suspend(); err != nil {
			runErr = fmt.Errorf("suspend terminal: %w", err)
			return false
		}
		if err := resumeScreen(u.screen); err != nil {
			runErr = fmt.Errorf("resume terminal: %w", err)
			return false
		}
		if sz := screenSize(u.screen); sz != u.size {
			u.size = sz
			u.term.Resize(image.Rectangle{Max: sz})
		}
		u.focused = true
		u.checkDisk = true
		u.needSync = true
		return true
	}

	evQ := s.EventQ()
loop:
	for !u.term.Exiting() && !u.bridge.Link.Finished() {
		// Prioritize termination and resume signals over queued
		// terminal or host events so a pending redraw cannot write
		// onto a cooked main screen after SIGSTOP/SIGCONT or SIGTERM.
		select {
		case sig := <-sigCh:
			gotSig = sig
			break loop
		default:
		}
		select {
		case <-contCh:
			if !handleCont() {
				break loop
			}
		default:
			select {
			case sig := <-sigCh:
				gotSig = sig
				break loop

			case <-contCh:
				if !handleCont() {
					break loop
				}

			case ev, ok := <-evQ:
				if !ok {
					runErr = fmt.Errorf("terminal closed")
					break loop
				}
				if err := u.handleEvent(ev, stopClipTimer); err != nil {
					runErr = err
					break loop
				}
				// Batch any additional immediately queued
				// events before repainting so rapid drags or
				// bursts stay responsive.
			drain:
				for range 64 {
					if u.suspendWanted || len(sigCh) > 0 || len(contCh) > 0 {
						break drain
					}
					select {
					case ev, ok = <-evQ:
						if !ok {
							runErr = fmt.Errorf("terminal closed")
							break loop
						}
						if err := u.handleEvent(ev, stopClipTimer); err != nil {
							runErr = err
							break loop
						}
					default:
						break drain
					}
				}

			case <-u.wakeCh:

			case <-tickC:
				if u.term.Ticking() {
					u.term.Tick()
				}

			case <-clipC:
				stopClipTimer()
				if u.clipWaiting {
					u.clipWaiting = false
					if !s.HasClipboard() {
						u.clipReadDead = true
					}
					u.term.Clipboard(nil)
				}
			}
		}

		if u.suspendWanted {
			u.suspendWanted = false
			if !u.term.Exiting() && !u.bridge.Link.Finished() {
				sig, err := u.suspend(contCh, sigCh, stopTicker, stopClipTimer)
				if sig != nil {
					gotSig = sig
					break loop
				}
				if err != nil {
					runErr = err
					break loop
				}
			}
		}

		if u.redrawWanted {
			u.redrawWanted = false
			if sz := screenSize(u.screen); sz != u.size {
				u.size = sz
				u.term.Resize(image.Rectangle{Max: sz})
			}
			u.needSync = true
		}

		u.serve()
		startClipRead()
		if u.term.Exiting() || u.bridge.Link.Finished() {
			break
		}
		syncTick()
		if len(sigCh) == 0 && len(contCh) == 0 {
			u.redraw()
		}
	}

	stopTicker()
	stopClipTimer()

	// Stop the host and write any rescue saves before calling screen.Fini
	// so unwritten changes are preserved even if tcell's teardown blocks.
	// Host diagnostics remain buffered in u.hostErr until finiScreen
	// restores the terminal.
	if gotSig != nil {
		u.bridge.StopHost(&u.hostErr)
		u.bridge.CloseRemote()
		u.finiScreen()
		u.hostErr.Flush(errw)
		fmt.Fprintf(errw, "gamgee: %v\n", gotSig)
		return 1
	}

	code := u.bridge.Shutdown(runErr, &u.hostErr)
	u.bridge.CloseRemote()
	u.finiScreen()
	u.hostErr.Flush(errw)
	if runErr != nil {
		fmt.Fprintf(errw, "gamgee: %v\n", runErr)
	}
	return code
}

func (u *ui) serve() bool {
	busy, _ := u.bridge.Serve(u.term)
	if u.reloadReady > 0 {
		u.applyReloads()
		busy = true
	}
	if u.checkDisk {
		u.checkDisk = false
		u.term.CheckDisk()
		busy = true
	}
	u.bridge.ProcessOpens(u.term)
	return busy
}

func (u *ui) reloadConfig() (core.HostConfig, error) {
	hc, dc, err := u.o.ReloadConfig()
	if err != nil {
		return core.HostConfig{}, err
	}
	u.reloadMu.Lock()
	u.reloads = append(u.reloads, dc)
	u.reloadMu.Unlock()
	return hc, nil
}

func (u *ui) applyReloads() {
	n := u.reloadReady
	u.reloadReady = 0
	u.reloadMu.Lock()
	if n > len(u.reloads) {
		n = len(u.reloads)
	}
	var dc DisplayConfig
	if n > 0 {
		dc = u.reloads[n-1]
		u.reloads = slices.Delete(u.reloads, 0, n)
	}
	u.reloadMu.Unlock()
	if n == 0 {
		return
	}
	u.o.WheelLines = dc.WheelLines
	u.o.DoubleClick = dc.DoubleClick
	u.term.SetDoubleClick(dc.DoubleClick)
	focusChanged := u.o.FocusFollowsMouse != dc.FocusFollowsMouse
	u.o.FocusFollowsMouse = dc.FocusFollowsMouse
	u.term.SetFocusFollowsMouse(dc.FocusFollowsMouse)
	if focusChanged {
		u.syncMouse()
	}
	u.o.Keys = dc.Keys
	u.term.SetKeys(dc.Keys)
}

func (u *ui) suspend(contCh, sigCh chan os.Signal, stopTicker, stopClipTimer func()) (os.Signal, error) {
	if u.o.suspendStop == nil {
		if u.o.NoSignals || !canSuspend() {
			return nil, nil
		}
	}

	stopTicker()
	stopClipTimer()
	if u.clipWaiting {
		u.clipWaiting = false
		u.term.Clipboard(nil)
	}
	u.pasting = false
	u.pasteEatLF = false
	u.pasteEndMatch = 0
	u.pasteBuf.Reset()

	if err := u.screen.Suspend(); err != nil {
		return nil, fmt.Errorf("suspend terminal: %w", err)
	}

	if u.o.suspendStop != nil {
		u.o.suspendStop()
	} else {
		stopWithTSTP(contCh)
	}

	// If a termination signal arrived while stopped (for example, "kill %1"
	// sending SIGTERM followed by SIGCONT), exit without flashing the
	// alternate screen back up.
	select {
	case sig := <-sigCh:
		return sig, nil
	default:
	}
	if u.o.suspendStop == nil && u.o.Screen == nil && !u.o.NoSignals {
		if sig := waitForeground(sigCh); sig != nil {
			return sig, nil
		}
		if contCh != nil {
			drainSignals(contCh)
		}
	}

	if err := resumeScreen(u.screen); err != nil {
		return nil, fmt.Errorf("resume terminal: %w", err)
	}

	sz := screenSize(u.screen)
	if sz != u.size {
		u.size = sz
		u.term.Resize(image.Rectangle{Max: sz})
	}
	u.focused = true
	u.checkDisk = true
	u.needSync = true
	return nil, nil
}

func screenSize(s tcell.Screen) image.Point {
	if tty, ok := s.Tty(); ok && tty != nil {
		if ws, err := tty.WindowSize(); err == nil && ws.Width > 0 && ws.Height > 0 {
			return image.Pt(ws.Width, ws.Height)
		}
	}
	w, h := s.Size()
	return image.Pt(max(w, 1), max(h, 1))
}

func (u *ui) redraw() {
	if u.needSync {
		u.needSync = false
		// Sync before painting when tcell's buffer still has the old
		// size so cells in newly exposed rows or columns are not
		// clipped.
		if w, h := u.screen.Size(); image.Pt(w, h) != u.size {
			u.screen.Clear()
			u.screen.Sync()
			paint(u.screen, u.term.Scene(), u.measurer)
			u.screen.Show()
			return
		}
		paint(u.screen, u.term.Scene(), u.measurer)
		u.screen.Sync()
		return
	}
	paint(u.screen, u.term.Scene(), u.measurer)
	u.screen.Show()
}
