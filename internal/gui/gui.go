//go:build !nogui

// Package gui is the graphical front end: a window, drawn with Gio, on a
// terminal (package term) that talks to a host (package core) in the same
// process.
package gui

import (
	"bytes"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"gioui.org/app"
	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/system"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"golang.org/x/image/math/fixed"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/desktop"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/opener"
	"github.com/ixtenu/gamgee/internal/remote"
	"github.com/ixtenu/gamgee/internal/term"
)

// DisplayConfig holds the display and input settings that can be updated when
// the configuration file is reloaded.
type DisplayConfig struct {
	Keys  *keys.Table // nil means keys.Default()
	Theme *Theme      // nil means DefaultTheme()

	FontFamily string  // a typeface, or several separated by commas; "" means Go Mono
	FontSize   float32 // in points; 0 means 12

	WheelLines        int  // lines scrolled by one notch of the wheel; 0 means 3
	DoubleClick       int  // double-click interval, in milliseconds; 0 means 500
	FocusFollowsMouse bool // moving the pointer into a window makes it current
}

// Options configure the editor's window.
type Options struct {
	Core  core.Config // for the host
	Keys  *keys.Table // nil means keys.Default()
	Theme *Theme      // nil means DefaultTheme()

	FontFamily string  // a typeface, or several separated by commas; "" means Go Mono
	FontSize   float32 // in points; 0 means 12

	WheelLines        int  // lines scrolled by one notch of the wheel; 0 means 3
	DoubleClick       int  // double-click interval, in milliseconds; 0 means 500
	FocusFollowsMouse bool // moving the pointer into a window makes it current

	// ReloadConfig, if not nil, is called by the host when the C command
	// reloads the configuration file.  It returns the updated settings for
	// the host and the display; any error leaves the current configuration
	// unchanged.
	ReloadConfig func() (core.HostConfig, DisplayConfig, error)

	// Commands are sam commands to run once the host has started, as if
	// another gamgee had sent them.  If QuietCommands is true, they run
	// without being inserted into the command window.
	Commands      []string
	QuietCommands bool

	// WindowSize hints the initial OS window dimensions in dp (width,
	// height), such as from a loaded session file.  Zero uses the default
	// size (900x700).
	WindowSize [2]float32

	// LogInput prints every pointer and key event the window system
	// delivers to standard error, for working out what a mouse or a key
	// sends.
	LogInput bool
}

const (
	defaultFontFamily = "Go Mono"
	defaultFontSize   = 12
	minFontSize       = 4
	maxFontSize       = 200
	fontZoomFactor    = 1.15

	defaultWheelLines = 3

	// How long to wait for the window system to produce the clipboard.
	clipboardTimeout = 500 * time.Millisecond

	// How long to wait, when the editor is ending, for the host to save the
	// files with unwritten changes and finish.
	stopTimeout = 30 * time.Second
)

// Main opens the editor's window and runs until the editor exits.  It does not
// return.
func Main(o Options) {
	go func() {
		status := run(o)
		os.Exit(status)
	}()
	app.Main()
}

// ui is the state of the window.
type ui struct {
	o           Options
	w           *app.Window
	link        *link.Link
	term        *term.Term
	shaper      *Shaper
	systemFonts bool                // whether shaper indexes system fonts
	fontCatalog func() *fontCatalog // for tests; nil uses systemFontCatalog
	font        *Font
	fontFamily  string // resolved typeface list; "" before initFont
	fontWarning string // startup warning if o.FontFamily fell back
	fontStep    int    // zoom steps applied to the configured font size
	zooms       []int  // zoom requests queued during input or host handling
	paint       Painter

	// Reloaded display configurations, queued by the host goroutine when C
	// runs and applied on the window's goroutine once Hconfig arrives.
	reloadMu       sync.Mutex
	reloads        []pendingReload
	lastFontFamily string
	lastFontWarn   string
	reloadReady    int // Hconfig notifications waiting to be applied

	size    image.Point
	metric  unit.Metric
	focused bool // the window has the keyboard
	ime     imeState

	checkDisk bool // the window has just gained the focus
	closing   bool // the window has been told to close
	quitting  bool // the host has been asked to end and has not answered

	pending atomic.Bool   // wake has been called since serve last ran
	kick    chan struct{} // tells the kicker that pending is set

	remote *remote.Server // commands from other gamgee processes; nil if it could not be set up
	waits  []*fileWait    // other processes waiting for files to be closed
	opens  []openReq      // things the user asked to open during this frame

	// Failures of the system's opener, which are reported on other
	// goroutines, until serve passes them on.
	launchMu     sync.Mutex
	launchFailed []error

	x11           bool              // the window system is X11 rather than Wayland
	darwin        bool              // running on macOS
	textBeforeKey bool              // macOS delivers EditEvent before key.Event
	renderer      *fallbackRenderer // non-nil when using a custom renderer (macOS software GL or X11 without MIT-SHM)
	wheel         float32           // lines of scrolling not yet passed on
	wheelNotch    float32           // wheel notches for non-scrolling chords not yet passed on
	notch         float32           // what Wayland reports for one notch of the wheel, once known
	suppressText  bool              // the key just handled also arrives as text; drop it

	// Clipboard requests from the terminal, carried out at the end of the
	// frame, when Gio will take commands.
	clipWrite []byte
	clipRead  bool
	clipAsked time.Time // when the clipboard was asked for; zero if not waiting

	tickAt time.Time // when the terminal is next to be told that time has passed; zero if it does not ask

	// The host's life.  Both the window's goroutine and the one that
	// handles signals may end it.
	hostMu      sync.Mutex
	hostStarted bool          // start has set the host running
	hostStopped bool          // stopHost has been called; start must not
	stop        chan struct{} // closed by stopHost
	hostDone    chan struct{} // closed when the host has finished
	hostStatus  string        // what the host returned, once hostDone is closed
}

// An openReq is some text to open, and the file it was found in.
type openReq struct{ text, file string }

// A pendingReload holds display settings loaded on the host goroutine until
// Hconfig arrives on the window's goroutine.
type pendingReload struct {
	dc          DisplayConfig
	fontFamily  string
	fontWarning string
	shaper      *Shaper // non-nil if system fonts were re-scanned
}

func (u *ui) Read()             { u.clipRead = true }
func (u *ui) Write(text []byte) { u.clipWrite = bytes.Clone(text) }

func run(o Options) int {
	// The window's app_id on Wayland and WM_CLASS on X11, by which the
	// desktop finds its entry and so its icon.  Gio would take the name the
	// program was run by, which a link or a test changes.  Gio reads it
	// only when it makes the window.
	app.ID = desktop.ID
	u := &ui{
		o:             o,
		w:             new(app.Window),
		systemFonts:   true,
		darwin:        runtime.GOOS == "darwin",
		textBeforeKey: runtime.GOOS == "darwin",
		renderer:      newFallbackRenderer(),
		stop:          make(chan struct{}),
		hostDone:      make(chan struct{}),
	}
	winW, winH := unit.Dp(900), unit.Dp(700)
	if o.WindowSize[0] > 0 && o.WindowSize[1] > 0 {
		winW = unit.Dp(min(max(o.WindowSize[0], 200), 10000))
		winH = unit.Dp(min(max(o.WindowSize[1], 150), 10000))
	}
	opts := []app.Option{app.Title("gamgee"), app.Size(winW, winH)}
	if u.renderer != nil {
		opts = append(opts, app.CustomRenderer(true))
	}
	u.w.Option(opts...)
	u.kick = make(chan struct{}, 1)
	go u.kicker()
	u.link = link.New(u.wake)
	if srv, err := remote.Listen(u.wake); err != nil {
		fmt.Fprintf(os.Stderr, "gamgee: other programs cannot open files in this window: %v\n", err)
	} else {
		u.remote = srv
		defer srv.Close()
		// So that commands run from here reach this window.
		os.Setenv(remote.EnvSocket, srv.Path)
	}
	go u.signals()
	defer installTerminateHandler(func() {
		u.stopHost()
		if u.remote != nil {
			u.remote.Close()
		}
	})()
	u.shaper = NewShaper(u.systemFonts, gofont.Collection())
	u.initFont(nil)
	u.paint.Theme = DefaultTheme()
	if o.Theme != nil {
		u.paint.Theme = *o.Theme
	}

	// If anything here goes wrong, the host still holds the user's work.
	// Let it save what it can, as it does when a terminal is lost, before
	// the process dies.
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "gamgee: internal error: %v\n%s", r, debug.Stack())
			u.stopHost()
			os.Exit(2)
		}
	}()

	windowClosed := newWindowClosedChan()
	var events chan event.Event
	var next chan struct{}
	if windowClosed != nil {
		events = make(chan event.Event)
		next = make(chan struct{})
		go func() {
			for {
				e := u.w.Event()
				events <- e
				if _, ok := e.(app.DestroyEvent); ok {
					return
				}
				<-next
			}
		}()
	}

	var ops op.Ops
	for {
		var e event.Event
		if windowClosed != nil {
			select {
			case <-windowClosed:
				u.renderer.release(u.w)
				return u.shutdown(nil)
			default:
			}
			select {
			case e = <-events:
			case <-windowClosed:
				u.renderer.release(u.w)
				return u.shutdown(nil)
			}
		} else {
			e = u.w.Event()
		}
		switch e := e.(type) {
		case app.DestroyEvent:
			u.renderer.release(u.w)
			if e.Err != nil {
				fmt.Fprintf(os.Stderr, "gamgee: %v\n", e.Err)
			}
			return u.shutdown(e.Err)
		case *app.ClosingEvent:
			u.closeRequested(e)
		case app.ConfigEvent:
			if e.Config.Focused && !u.focused {
				// Back from another program, which may have
				// changed files.
				u.checkDisk = true
				u.wake()
			}
			u.focused = e.Config.Focused
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			u.frame(gtx)
			select {
			case <-windowClosed:
				u.renderer.release(u.w)
				return u.shutdown(nil)
			default:
			}
			u.renderer.draw(u.w, gtx.Ops, e.Size)
			e.Frame(gtx.Ops)
		default:
			onPlatformViewEvent(u.w, e)
			handled := false
			if x11, ok := isX11(e); ok {
				u.x11 = x11
				setIcon(e)
				handled = true
			}
			if u.renderer != nil && u.renderer.viewEvent(u.w, e) {
				handled = true
			}
			if handled {
				break
			}
			// Invalidate woke us, but the window system wants no
			// frame: the window is hidden or minimized.  The host
			// and other programs must be served all the same.
			if u.term != nil {
				u.serve()
			}
		}
		if next != nil {
			select {
			case <-windowClosed:
				u.renderer.release(u.w)
				return u.shutdown(nil)
			default:
			}
			select {
			case next <- struct{}{}:
			case <-windowClosed:
				u.renderer.release(u.w)
				return u.shutdown(nil)
			}
		}
	}
}

// wake has the window's loop call serve soon.  It may be called from any
// goroutine.
func (u *ui) wake() {
	u.pending.Store(true)
	select {
	case u.kick <- struct{}{}:
	default:
	}
}

// kicker turns calls of wake into wake-ups of the window's loop.  Gio's
// Invalidate does nothing unless the loop is waiting for an event at that
// moment, so one call is not enough: a wake that arrives while the loop is busy
// would be lost, and the editor would sit on what the host had written until
// the user next touched it.  The kicker repeats the call until the loop has
// taken notice.
func (u *ui) kicker() {
	for range u.kick {
		for u.pending.Load() {
			u.w.Invalidate()
			time.Sleep(2 * time.Millisecond)
		}
	}
}

// serve does the work that does not depend on the window being drawn: it hands
// the terminal what the host has written and what other programs have asked
// for.  It reports whether there was anything to do.
func (u *ui) serve() bool {
	u.pending.Store(false)
	busy := false
	if data := u.link.Recv(); len(data) > 0 {
		u.term.HostData(data)
		busy = true
	}
	if u.reloadReady > 0 {
		u.applyReloads()
		busy = true
	}
	if len(u.zooms) > 0 {
		u.applyZooms()
		busy = true
	}
	if u.checkDisk {
		u.checkDisk = false
		u.term.CheckDisk()
		busy = true
	}
	u.launchMu.Lock()
	failed := u.launchFailed
	u.launchFailed = nil
	u.launchMu.Unlock()
	for _, err := range failed {
		u.openFailed(err)
		busy = true
	}
	if u.remote != nil {
		raise := false
		for {
			req, ok := u.remote.Next()
			if !ok {
				break
			}
			if len(req.Wait) > 0 {
				u.wait(req)
			} else {
				for _, cmd := range req.Commands {
					if req.Quiet {
						u.term.RunCommand(cmd)
					} else {
						u.term.Command(cmd)
					}
				}
			}
			raise = true
		}
		if raise {
			u.w.Perform(system.ActionRaise)
			busy = true
		}
	}
	u.checkWaits()
	if (u.term.Exiting() || u.link.Finished()) && !u.closing {
		u.closing = true
		u.w.Perform(system.ActionClose)
	}
	if u.quitting && !u.term.Busy() {
		u.quitting = false // the host has said why it goes on
	}
	return busy
}

// closeRequested answers the window system's request to close the window, which
// the user makes with its close button.  The window stays, and the host is
// asked to end, as q would ask it, with one difference: where a second q throws
// away unwritten changes, a second close saves them for the next session.  A
// request that comes while the host has yet to answer the last one closes the
// window there and then, and stopping the host saves what it can.
func (u *ui) closeRequested(e *app.ClosingEvent) {
	if u.closing || u.term == nil || u.link.Finished() {
		return // the editor is ending already, or never started
	}
	if u.quitting {
		return // the host is busy, perhaps stuck
	}
	e.Abort()
	u.quitting = true
	u.term.Quit()
}

// shutdown is called when the window has gone.  It lets the host finish, which
// includes saving what it can if the window was closed with changes unsaved.
func (u *ui) shutdown(err error) int {
	status, finished := u.stopHost()
	if !finished || err != nil || status != "" && status != "0" {
		return 1
	}
	if status == "0" {
		for _, w := range u.waits {
			w.req.Done(w.err)
		}
		u.waits = nil
	}
	return 0
}

// stopHost ends the host, which saves the files with unwritten changes, and
// waits for it to finish.  It returns the host's exit status, "" if the host
// never ran, and whether it finished in time.  It may be called from any
// goroutine, and more than once.
func (u *ui) stopHost() (status string, finished bool) {
	u.hostMu.Lock()
	started := u.hostStarted
	if !u.hostStopped {
		u.hostStopped = true
		close(u.stop) // kills a shell command the host may be waiting for
		u.link.Close()
	}
	u.hostMu.Unlock()
	if !started {
		return "", true
	}
	select {
	case <-u.hostDone:
		return u.hostStatus, true
	case <-time.After(stopTimeout):
		fmt.Fprintf(os.Stderr, "gamgee: gave up waiting for unwritten changes to be saved\n")
		return "", false
	}
}

// signals ends the editor as closing the window does when it is told to stop by
// a signal: from the terminal it was started from going away, from Control-C
// there, or from the session ending.
func (u *ui) signals() {
	// A write to standard error that has become a broken pipe must fail,
	// not end the process.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	sig := <-c
	fmt.Fprintf(os.Stderr, "gamgee: %v\n", sig)
	u.stopHost()
	if u.remote != nil {
		u.remote.Close()
	}
	os.Exit(1)
}

// start makes the terminal and host, once the first frame has told us how big
// the window is.
func (u *ui) start() {
	u.term = term.New(term.Config{
		Measurer:          u.font,
		Metrics:           term.PixelMetrics(u.metric.PxPerDp),
		Screen:            image.Rectangle{Max: u.size},
		PxPerDp:           u.metric.PxPerDp,
		Send:              u.link.Send,
		Clipboard:         u,
		Keys:              u.o.Keys,
		FocusFollowsMouse: u.o.FocusFollowsMouse,
		DoubleClick:       u.o.DoubleClick,
		Open: func(text, file string) {
			u.opens = append(u.opens, openReq{text, file})
		},
		Reload: func() {
			u.reloadReady++
		},
		Zoom: func(delta int) {
			u.zooms = append(u.zooms, delta)
		},
	})
	cfg := u.o.Core
	if u.fontWarning != "" {
		cfg.Warnings = append(slices.Clone(cfg.Warnings), u.fontWarning)
	}
	cfg.Line = false
	cfg.Stop = u.stop
	if u.remote != nil {
		cfg.ShellWait = u.remote.ShellWait
	}
	u.lastFontFamily = u.fontFamily
	u.lastFontWarn = u.fontWarning
	if u.o.ReloadConfig != nil {
		cfg.ReloadConfig = u.reloadConfig
	}
	u.hostMu.Lock()
	defer u.hostMu.Unlock()
	if u.hostStopped {
		return // the editor is ending
	}
	u.hostStarted = true
	go func() {
		u.hostStatus = core.Run(cfg, u.link.Host(), u.link.Host(), os.Stderr)
		u.link.Done()
		close(u.hostDone)
	}()
}

// initFont checks u.o.FontFamily against the fonts available to the shaper,
// falling back to defaultFontFamily with a warning if none is installed.
func (u *ui) initFont(cat *fontCatalog) {
	if u.o.FontFamily == "" {
		u.fontFamily = defaultFontFamily
		u.fontWarning = ""
		return
	}
	if cat == nil {
		cat = u.getFontCatalog()
	}
	u.fontFamily, u.fontWarning = resolveFontFamily(u.o.FontFamily, cat)
}

func (u *ui) getFontCatalog() *fontCatalog {
	if u.fontCatalog != nil {
		return u.fontCatalog()
	}
	return systemFontCatalog(gofont.Collection())
}

// reloadConfig runs on the host goroutine when the C command reloads the
// configuration file.  It resolves the font so any fallback warning is printed
// alongside other configuration warnings, and queues the display settings for
// the window's goroutine to apply once Hconfig arrives.
func (u *ui) reloadConfig() (core.HostConfig, error) {
	hc, dc, err := u.o.ReloadConfig()
	if err != nil {
		return core.HostConfig{}, err
	}
	r := pendingReload{dc: dc}
	if dc.FontFamily == "" {
		r.fontFamily = defaultFontFamily
	} else {
		r.fontFamily, r.fontWarning = resolveFontFamily(dc.FontFamily, u.getFontCatalog())
		if r.fontWarning != "" {
			hc.Warnings = append(slices.Clone(hc.Warnings), r.fontWarning)
		}
	}
	u.reloadMu.Lock()
	needShaper := u.systemFonts && r.fontFamily != defaultFontFamily &&
		(r.fontFamily != u.lastFontFamily || u.lastFontWarn != "")
	u.reloadMu.Unlock()
	if needShaper {
		r.shaper = NewShaper(true, gofont.Collection())
	}
	u.reloadMu.Lock()
	u.lastFontFamily = r.fontFamily
	u.lastFontWarn = r.fontWarning
	u.reloads = append(u.reloads, r)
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
	var r pendingReload
	var shaper *Shaper
	if n > 0 {
		for i := range n {
			if u.reloads[i].shaper != nil {
				shaper = u.reloads[i].shaper
			}
		}
		r = u.reloads[n-1]
		if r.shaper == nil {
			r.shaper = shaper
		}
		u.reloads = slices.Delete(u.reloads, 0, n)
	}
	u.reloadMu.Unlock()
	if n == 0 {
		return
	}
	u.applyConfig(r)
}

func effectiveFontSize(size float32) float32 {
	if size <= 0 {
		return defaultFontSize
	}
	return size
}

// fontSize returns the active font size in points, applying any runtime zoom
// steps to the configured (or default) size and clamping to
// [minFontSize, maxFontSize].
func (u *ui) fontSize() float32 {
	base := float64(effectiveFontSize(u.o.FontSize))
	if u.fontStep == 0 {
		return float32(base)
	}
	size := base * math.Pow(fontZoomFactor, float64(u.fontStep))
	if size < minFontSize {
		return minFontSize
	}
	if size > maxFontSize {
		return maxFontSize
	}
	return float32(size)
}

func (u *ui) applyZooms() {
	zooms := u.zooms
	u.zooms = nil
	oldSize := u.fontSize()
	for _, d := range zooms {
		switch {
		case d > 0:
			if u.fontSize() < maxFontSize {
				u.fontStep++
			}
		case d < 0:
			if u.fontSize() > minFontSize {
				u.fontStep--
			}
		default:
			u.fontStep = 0
		}
	}
	if u.fontSize() == oldSize {
		return
	}
	if u.metric != (unit.Metric{}) {
		u.term.ClearPreedit()
		u.setMetric(u.metric)
	}
	if u.w != nil {
		u.w.Invalidate()
	}
}

func (u *ui) applyConfig(r pendingReload) {
	u.o.WheelLines = r.dc.WheelLines
	u.wheel = 0
	u.wheelNotch = 0
	u.o.DoubleClick = r.dc.DoubleClick
	u.term.SetDoubleClick(r.dc.DoubleClick)
	u.o.FocusFollowsMouse = r.dc.FocusFollowsMouse
	u.term.SetFocusFollowsMouse(r.dc.FocusFollowsMouse)
	u.o.Keys = r.dc.Keys
	u.term.SetKeys(r.dc.Keys)
	u.o.Theme = r.dc.Theme
	u.paint.Theme = DefaultTheme()
	if r.dc.Theme != nil {
		u.paint.Theme = *r.dc.Theme
	}
	oldSize := u.fontSize()
	u.o.FontFamily = r.dc.FontFamily
	u.o.FontSize = r.dc.FontSize
	u.fontStep = 0
	newSize := u.fontSize()
	fontChanged := r.fontFamily != u.fontFamily || newSize != oldSize || r.shaper != nil
	u.fontFamily = r.fontFamily
	u.fontWarning = r.fontWarning
	if r.shaper != nil {
		u.shaper = r.shaper
		if u.font != nil {
			u.font.shaper = u.shaper
		}
	}
	if fontChanged && u.metric != (unit.Metric{}) {
		u.term.ClearPreedit()
		u.setMetric(u.metric)
	}
	if u.w != nil {
		u.w.Invalidate()
	}
}

// setMetric sizes the font and the fixed parts of the display for the screen's
// density.
func (u *ui) setMetric(m unit.Metric) {
	u.metric = m
	// Lines a pixel wide at a scale of 1 stay a whole number of pixels
	// wide; the other sizes follow the scale (PixelMetrics).
	u.paint.Scale = max(int(math.Round(float64(m.PxPerDp))), 1)
	family := u.fontFamily
	if family == "" {
		family = u.o.FontFamily
	}
	if family == "" {
		family = defaultFontFamily
	}
	size := u.fontSize()
	// A point is 1/72 inch and Gio's scaled pixel 1/96.
	px := m.Sp(unit.Sp(size * 96 / 72))
	face := font.Font{Typeface: font.Typeface(family)}
	if u.font == nil {
		u.font = NewFont(u.shaper, face, fixed.I(px))
		u.paint.Font = u.font
	} else {
		u.font.Set(face, fixed.I(px))
	}
	if u.term != nil {
		u.term.SetDpScale(u.metric.PxPerDp)
		u.term.SetMetrics(term.PixelMetrics(u.metric.PxPerDp))
	}
}

func (u *ui) frame(gtx layout.Context) {
	size := gtx.Constraints.Max
	if gtx.Metric != u.metric || u.font == nil {
		u.setMetric(gtx.Metric)
		u.size = image.Point{} // lay everything out again
	}
	if u.term == nil {
		u.size = size
		u.start()
		for _, cmd := range u.o.Commands {
			if u.o.QuietCommands {
				u.term.RunCommand(cmd)
			} else {
				u.term.Command(cmd) // waits for the host to be ready
			}
		}
	} else if size != u.size {
		u.size = size
		u.term.Resize(image.Rectangle{Max: size})
	}

	u.serve()
	u.input(gtx)
	u.tick(gtx)
	u.open()
	if !u.clipAsked.IsZero() {
		if wait := clipboardTimeout - gtx.Now.Sub(u.clipAsked); wait <= 0 {
			// The window system had nothing to give.
			u.clipAsked = time.Time{}
			u.term.Clipboard(nil)
		} else {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(wait)})
		}
	}
	u.commands(gtx)
	if !gtx.Focused(u) {
		// Gio gives the keyboard only to something that was in the last
		// frame, so on the first frame this has no effect; ask again.
		gtx.Execute(key.FocusCmd{Tag: u})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
		gtx.Execute(op.InvalidateCmd{})
	}
	u.serve() // what the input led to, if the host has already answered

	scene := u.term.Scene()
	if gtx.Focused(u) {
		caret, comp := u.imeGeometry(scene)
		u.ime.sync(gtx, u, u.term, caret, comp)
	}
	u.paint.Paint(gtx.Ops, scene)

	// The whole window takes the pointer and the keyboard.
	area := clip.Rect(image.Rectangle{Max: size}).Push(gtx.Ops)
	event.Op(gtx.Ops, u)
	cursors[scene.Cursor].Add(gtx.Ops)
	area.Pop()
}

// tick calls the terminal's Tick every term.TickInterval for as long as it is
// Ticking.  The pointer may be still, so there may be no event to come; a frame
// is asked for at the time of the next tick.  Like any other wake-up it lasts
// only until the next frame, so each frame asks again.
func (u *ui) tick(gtx layout.Context) {
	if !u.term.Ticking() {
		u.tickAt = time.Time{}
		return
	}
	if u.tickAt.IsZero() {
		u.tickAt = gtx.Now.Add(term.TickInterval)
	} else if !gtx.Now.Before(u.tickAt) {
		u.term.Tick()
		if !u.term.Ticking() {
			u.tickAt = time.Time{}
			return
		}
		u.tickAt = gtx.Now.Add(term.TickInterval)
	}
	gtx.Execute(op.InvalidateCmd{At: u.tickAt})
}

// open deals with what the user asked to open during this frame: text files go
// to the editor, everything else to the system's opener.
func (u *ui) open() {
	for _, req := range u.opens {
		a, err := opener.Resolve(req.text, req.file)
		if err == nil && len(a.Commands) == 0 {
			err = opener.Launch(a.External, u.launchFailure)
		}
		if err != nil {
			u.openFailed(err)
			continue
		}
		for _, cmd := range a.Commands {
			u.term.Command(cmd)
		}
	}
	u.opens = u.opens[:0]
}

// openFailed says in the command window why something could not be opened.
func (u *ui) openFailed(err error) {
	u.term.Message("?open: " + err.Error())
}

// launchFailure is called, on a goroutine of its own, when the system's opener
// fails after it has started.
func (u *ui) launchFailure(err error) {
	u.launchMu.Lock()
	u.launchFailed = append(u.launchFailed, err)
	u.launchMu.Unlock()
	u.wake()
}

var cursors = map[term.Cursor]pointer.Cursor{
	term.CursorArrow: pointer.CursorDefault,
	term.CursorLock:  pointer.CursorProgress,
	term.CursorPick:  pointer.CursorPointer,
	term.CursorSweep: pointer.CursorCrosshair,
	term.CursorWait:  pointer.CursorWait,
}

// commands carries out what the terminal asked of the clipboard during this
// frame.
func (u *ui) commands(gtx layout.Context) {
	if u.clipWrite != nil {
		gtx.Execute(clipboard.WriteCmd{
			Type: "application/text",
			Data: io.NopCloser(bytes.NewReader(u.clipWrite)),
		})
		u.clipWrite = nil
	}
	if u.clipRead {
		u.clipRead = false
		u.clipAsked = gtx.Now
		gtx.Execute(clipboard.ReadCmd{Tag: u})
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(clipboardTimeout)})
	}
}

const allMods = key.ModCtrl | key.ModCommand | key.ModShift | key.ModAlt | key.ModSuper

// input hands the terminal the events that have arrived since the last frame.
func (u *ui) input(gtx layout.Context) {
	big := math.MaxInt32 / 2
	filters := []event.Filter{
		pointer.Filter{
			Target:  u,
			Kinds:   pointer.Press | pointer.Release | pointer.Move | pointer.Drag | pointer.Scroll,
			ScrollX: pointer.ScrollRange{Min: -big, Max: big},
			ScrollY: pointer.ScrollRange{Min: -big, Max: big},
		},
		key.FocusFilter{Target: u},
		key.Filter{Focus: u, Optional: allMods},
		// Tab moves the focus unless it is asked for by name.
		key.Filter{Focus: u, Name: key.NameTab, Optional: allMods},
		transfer.TargetFilter{Target: u, Type: "application/text"},
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			break
		}
		if u.o.LogInput {
			fmt.Fprintf(os.Stderr, "gamgee: input: %T %+v\n", ev, ev)
		}
		switch e := ev.(type) {
		case pointer.Event:
			u.ime.flush(u.term)
			u.pointer(e)
		case key.Event:
			if e.State == key.Press {
				u.key(e)
			} else {
				u.ime.flush(u.term)
			}
		case key.EditEvent:
			u.ime.edit(e, u.suppressText)
			u.suppressText = false
		case key.CompositionEvent:
			u.ime.composition(e)
		case key.SelectionEvent:
			u.ime.selection(e)
		case key.SnippetEvent:
			u.ime.snippet(e)
		case key.FocusEvent:
			u.ime.flush(u.term)
			u.ime.focus(gtx, e)
		case transfer.DataEvent:
			u.ime.flush(u.term)
			u.clipAsked = time.Time{}
			var data []byte
			if r := e.Open(); r != nil {
				data, _ = io.ReadAll(r)
				r.Close()
			}
			u.term.Clipboard(data)
		}
	}
	u.ime.flush(u.term)
	u.suppressText = false
}

func gioMods(m key.Modifiers) keys.Mod {
	var mods keys.Mod
	if m.Contain(key.ModCtrl) {
		mods |= keys.Ctrl
	}
	if m.Contain(key.ModAlt) {
		mods |= keys.Alt
	}
	if m.Contain(key.ModShift) {
		mods |= keys.Shift
	}
	return mods
}

func (u *ui) pointer(e pointer.Event) {
	pt := image.Pt(int(e.Position.X), int(e.Position.Y))
	msec := uint32(e.Time / time.Millisecond)
	if msec == 0 {
		msec = 1
	}
	mods := gioMods(e.Modifiers)
	b := 0
	if e.Buttons.Contain(pointer.ButtonPrimary) {
		b |= keys.B1
	}
	if e.Buttons.Contain(pointer.ButtonTertiary) {
		b |= keys.B2
	}
	if e.Buttons.Contain(pointer.ButtonSecondary) {
		// Shift turns the right button into the middle one, for mice
		// and touch pads that have only two.
		if e.Modifiers.Contain(key.ModShift) {
			b |= keys.B2
			mods &^= keys.Shift
		} else {
			b |= keys.B3
		}
	}
	if e.Kind == pointer.Scroll {
		dy := e.Scroll.Y
		if dy == 0 && e.Modifiers == key.ModShift {
			// Gio moves vertical wheel movement to Scroll.X when
			// Shift is held alone.
			dy = e.Scroll.X
		}
		if dy == 0 {
			return
		}
		btn := keys.B5
		if dy < 0 {
			btn = keys.B4
		}
		discrete := isDiscreteScroll(e.Time)
		var n int
		if u.term.WheelScrolls(mods, b, btn) {
			n = u.wheelLines(dy, discrete)
		} else {
			n = u.wheelNotches(dy, discrete)
		}
		// The terminal knows the wheel as two buttons, pressed once for
		// each line or notch.
		for n != 0 {
			if n > 0 {
				u.term.Mouse(pt, b|keys.B5, mods, msec)
				n--
			} else {
				u.term.Mouse(pt, b|keys.B4, mods, msec)
				n++
			}
			u.term.Mouse(pt, b, mods, msec)
		}
		return
	}
	u.term.Mouse(pt, b, mods, msec)
}

// wheelLines turns a distance scrolled, as Gio reports it, into a number of
// lines: positive for down.  What is left over is kept for next time.
//
// Gio's distances are not in the same units from one window system to the next,
// and a wheel and a touch pad want different treatment: a notch of a wheel
// should scroll the same few lines everywhere, while a touch pad should move
// the text as far as the fingers moved.
func (u *ui) wheelLines(dy float32, discrete bool) int {
	perNotch := float32(u.o.WheelLines)
	if perNotch <= 0 {
		perNotch = defaultWheelLines
	}
	mag := dy
	if mag < 0 {
		mag = -mag
	}
	switch {
	case discrete:
		// A discrete mouse wheel notch on macOS, where AppKit reports
		// velocity-scaled fractional line deltas that Gio multiplies by
		// 10 * scale.
		if dy > 0 {
			u.wheel += perNotch
		} else {
			u.wheel -= perNotch
		}
	case u.x11:
		// X11 has only wheel "buttons".  Gio reports ten units when one
		// goes down and ten more when it comes up: twenty to the notch.
		u.wheel += dy / 20 * perNotch
	case !u.darwin && mag >= 100 && float32(int(mag/50))*50 == mag:
		// On Wayland a notch arrives as a round number that depends on
		// the compositor: 100 from some and 150 from others.  The
		// smallest seen is taken to be one notch.
		if u.notch == 0 || mag < u.notch {
			u.notch = mag
		}
		u.wheel += dy / u.notch * perNotch
	default:
		// A touch pad, in pixels.
		u.wheel += dy / float32(u.font.LineHeight())
	}
	n := int(u.wheel)
	u.wheel -= float32(n)
	return n
}

// wheelNotches turns a distance scrolled, as Gio reports it, into a number of
// discrete wheel notches: positive for down.  It is used when a wheel chord
// runs a command other than line scrolling (such as ZoomIn or ScrollUp), so one
// physical notch triggers one action regardless of WheelLines.
func (u *ui) wheelNotches(dy float32, discrete bool) int {
	mag := dy
	if mag < 0 {
		mag = -mag
	}
	switch {
	case discrete:
		if dy > 0 {
			u.wheelNotch += 1
		} else {
			u.wheelNotch -= 1
		}
	case u.x11:
		// X11 reports ten units on press and ten on release: twenty to
		// the notch.
		u.wheelNotch += dy / 20
	case !u.darwin && mag >= 100 && float32(int(mag/50))*50 == mag:
		if u.notch == 0 || mag < u.notch {
			u.notch = mag
		}
		u.wheelNotch += dy / u.notch
	default:
		// A touch pad, in pixels: treat 48 dp (roughly three lines of
		// default text) as one notch so gestures step steadily even as
		// the font size changes.
		step := float32(u.metric.Dp(48))
		if step <= 0 {
			step = 48
		}
		u.wheelNotch += dy / step
	}
	n := int(u.wheelNotch)
	u.wheelNotch -= float32(n)
	return n
}

// keyNames gives the names used in bindings for Gio's keys that are not simply
// a character.
var keyNames = map[key.Name]string{
	key.NameLeftArrow:      "Left",
	key.NameRightArrow:     "Right",
	key.NameUpArrow:        "Up",
	key.NameDownArrow:      "Down",
	key.NameReturn:         "Return",
	key.NameEnter:          "Return",
	key.NameEscape:         "Escape",
	key.NameHome:           "Home",
	key.NameEnd:            "End",
	key.NameDeleteBackward: "Backspace",
	key.NameDeleteForward:  "Delete",
	key.NamePageUp:         "PageUp",
	key.NamePageDown:       "PageDown",
	key.NameTab:            "Tab",
	key.NameSpace:          "Space",
	key.NameF1:             "F1",
	key.NameF2:             "F2",
	key.NameF3:             "F3",
	key.NameF4:             "F4",
	key.NameF5:             "F5",
	key.NameF6:             "F6",
	key.NameF7:             "F7",
	key.NameF8:             "F8",
	key.NameF9:             "F9",
	key.NameF10:            "F10",
	key.NameF11:            "F11",
	key.NameF12:            "F12",
}

func resolveKey(e key.Event) (k keys.Key, named, ok bool) {
	if e.Modifiers&(key.ModSuper|key.ModCommand) != 0 {
		return keys.Key{}, false, false
	}
	name, named := keyNames[e.Name]
	if !named {
		name = strings.ToUpper(string(e.Name))
		if len([]rune(name)) != 1 {
			return keys.Key{}, false, false // a modifier on its own, or a key with no use here
		}
	}
	return keys.Key{Mods: gioMods(e.Modifiers), Name: name}, named, true
}

func (u *ui) key(e key.Event) {
	u.suppressText = false
	k, named, ok := resolveKey(e)
	if !ok {
		u.ime.flush(u.term)
		return
	}
	bound := u.term.KeyBound(k)
	if !bound && k.Mods&keys.Shift != 0 && !named && !unicode.IsLetter([]rune(k.Name)[0]) {
		// A shifted character already says so in its name: Shift and /
		// is "?".  Let a binding name it without the modifier.
		alt := k
		alt.Mods &^= keys.Shift
		if u.term.KeyBound(alt) {
			k = alt
			bound = true
		}
	}
	// On macOS, Gio calls interpretKeyEvents (emitting EditEvent) before
	// key.Event; Option+key and printable keys produce text ahead of their
	// key press.  Discard that pending batch if this key is bound, and
	// flush it otherwise so unbound typing and dead keys still work.
	typesBefore := e.Modifiers&(key.ModCtrl|key.ModSuper|key.ModCommand) == 0 &&
		(!named || e.Name == key.NameSpace)
	if u.textBeforeKey && bound && typesBefore && u.ime.batch.active {
		u.ime.discard()
	} else {
		u.ime.flush(u.term)
	}
	if !bound {
		return
	}
	u.term.Key(k)
	// On X11 and Wayland, a key that types a character sends that as text
	// after key.Event.  If it ran a command instead, drop the text.
	typesAfter := e.Modifiers&(key.ModCtrl|key.ModAlt|key.ModSuper|key.ModCommand) == 0 &&
		(!named || e.Name == key.NameSpace)
	u.suppressText = !u.textBeforeKey && typesAfter
}
