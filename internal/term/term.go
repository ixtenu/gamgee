// Package term is sam's terminal: the half of the editor that shows windows of
// text, handles the mouse and keyboard, and tells the host (package core) what
// the user did, in sam's protocol.
//
// It is derived from the Go port of samterm in plan9port, with two changes of
// shape.  It does not draw: a front end asks for a Scene and paints it.  And it
// does not block: where samterm loops reading the mouse (to select text, track
// a menu, sweep a window, or drag the scroll bar), Term enters a mode that the
// following mouse events feed.  Every entry point returns as soon as the event
// has been dealt with, so a Term can be driven by a test, a graphical toolkit,
// or a terminal emulator alike.
//
// A Term is not safe for concurrent use.
package term

import (
	"image"
	"math"
	"runtime"
	"strings"

	"github.com/ixtenu/gamgee/internal/frame"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/proto"
)

// Constants shared with the host (mesg.h).
const (
	NL         = 5 // most windows on one file
	TBLOCKSIZE = 512
	DATASIZE   = 4*TBLOCKSIZE + 30 // UTFmax*TBLOCKSIZE+30
	SNARFSIZE  = 32000
	VERSION    = 2

	Untagged = 65535
)

// Metrics are the sizes of the things a Term lays out, in the Measurer's units.
type Metrics struct {
	Margin      int // between a window's edge and its contents; also the width of the current window's border
	Border      int // width of the border of a window that is not current
	ScrollWidth int // width of a scroll bar
	Gap         int // between the scroll bar and the text

	MinThumb int // least height of a scroll bar's thumb

	MinWidth  int // the smallest window that can be swept
	MinHeight int
	Click     int // a sweep or pointer jitter no larger than this is a click

	MenuMargin      int // between a menu's edge and its text
	MenuBorder      int // width of a menu's border
	MenuSpacing     int // extra space between a menu's lines
	MenuScrollWidth int // width of the scroll bar of a long menu
	MenuGap         int // between that scroll bar and the text
}

// PixelMetrics are samterm's sizes, for a display measured in pixels,
// multiplied by scale.  Each is rounded on its own, so that at a scale that is
// not a whole number they keep their proportions to the text, which is scaled
// exactly.  A scale below 1 counts as 1.
func PixelMetrics(scale float32) Metrics {
	s := max(float64(scale), 1)
	px := func(n int) int { return int(math.Round(float64(n) * s)) }
	return Metrics{
		Margin:          px(4),
		Border:          px(1),
		ScrollWidth:     px(12),
		Gap:             px(4),
		MinThumb:        px(2),
		MinWidth:        px(100),
		MinHeight:       px(40),
		Click:           px(5),
		MenuMargin:      px(4),
		MenuBorder:      px(2),
		MenuSpacing:     px(2),
		MenuScrollWidth: px(14),
		MenuGap:         px(4),
	}
}

// CellMetrics are sizes for a display measured in character cells.
var CellMetrics = Metrics{
	Margin:          1,
	Border:          1,
	ScrollWidth:     1,
	Gap:             0,
	MinThumb:        1,
	MinWidth:        12,
	MinHeight:       3,
	Click:           0,
	MenuMargin:      1,
	MenuBorder:      1,
	MenuSpacing:     0,
	MenuScrollWidth: 1,
	MenuGap:         0,
}

// A Clipboard is the system clipboard.  Reading is asynchronous because some
// window systems only deliver the contents later: Read asks for them, and the
// front end passes them to Term.Clipboard when they arrive.
type Clipboard interface {
	Read()
	Write(text []byte)
}

// A Config describes the display a Term runs on and its connection to the host.
type Config struct {
	Measurer  frame.Measurer
	Metrics   Metrics
	Screen    image.Rectangle
	Send      func(p []byte) // delivers protocol messages to the host
	Clipboard Clipboard      // may be nil
	Keys      *keys.Table    // nil means keys.Default()

	// Open is called when the user asks to open what some text names: a
	// file, perhaps with a line number, or a URL.  file is the name of the
	// file the text is in, as the menu shows it, or empty for the command
	// window.  Open must not call back into the Term.  It may be nil.
	Open func(text, file string)

	// Reload is called when the host announces that the configuration file
	// has been reloaded, once no pointer gesture is in progress.  Reload
	// must not call back into the Term.  It may be nil.
	Reload func()

	// Zoom is called when the user runs a zoom command: delta is +1 to
	// increase the font size, -1 to decrease it, or 0 to reset it to the
	// configured size.  Zoom must not call back into the Term.  It may be
	// nil.
	Zoom func(delta int)

	// Suspend is called when the user runs the suspend command.  Suspend
	// must not call back into the Term.  It may be nil (as in graphical
	// mode, where suspend is a no-op).
	Suspend func()

	// Redraw is called when the user runs the redraw command.  Redraw must
	// not call back into the Term.  It may be nil (as in graphical mode,
	// where redraw is a no-op).
	Redraw func()

	// Interrupt is called out of band when the user interrupts a busy host
	// command (for example, with Control-C or the interrupt command while
	// the host is locked).  Interrupt must not call back into the Term.  It
	// may be nil.
	Interrupt func()

	// FocusFollowsMouse makes moving the pointer into a window make it
	// current without clicking, leaving the current window unchanged when
	// the pointer moves over blank space.
	FocusFollowsMouse bool

	// DoubleClick is the maximum interval in milliseconds between the two
	// clicks of a double click; 0 means 500.
	DoubleClick int

	// Defaults for files whose options the host has not announced.
	Tab    int // columns between tab stops; 0 means 8
	Expand bool
	Indent bool

	// PxPerDp is the display's pixel density (pixels per dp), if known,
	// used to record logical window dimensions when saving a session.
	PxPerDp float32
}

// A Text is a file open in the terminal: its rasp and up to NL windows.
type Text struct {
	rasp  Rasp
	nwin  int
	front int // input window
	tag   int
	lock  int
	l     [NL]Flayer
	token int64 // stands for this Text in Tstartfile and Hbindname

	tab    int // columns between tab stops
	expand bool
	indent bool

	shell      bool   // dumb-terminal shell window opened by W
	shellAlive bool   // shell process is still running
	shellPWD   string // shell's tracked absolute working directory
	cols, rows int    // last Twinsize sent to host

	// origins are the requests to the host for a new origin that have not
	// been answered, in the order made; each Horigin answers the first.
	origins []originReq

	// linenavs are the line-boundary queries to the host that have not been
	// answered, in the order made; each Hline answers the first.
	linenavs []lineNavReq

	// reportedOrigin is the front window's scroll origin last known to the
	// host, or -1 when it needs to be reported before the next jump-capable
	// message.
	reportedOrigin int

	// dclick tracks an eager Tdclick sent on button-1 press until its
	// Hunlockfile arrives.
	dclick dclickState
}

// A dclickState tracks a Tdclick sent eagerly on the second button-1 press of a
// double click until the host's Hunlockfile arrives.
type dclickState int

const (
	dclickNone     dclickState = iota
	dclickActive               // waiting for Hsetdot and Hunlockfile
	dclickCanceled             // dragged past click slop before the reply arrived; ignore Hsetdot
)

// An originReq is a request to the host for a new origin for a window.
type originReq struct {
	l      *Flayer
	scroll bool // made by scrollby, which is waiting for the answer
	center bool // made by hmoveto; refine l.origin for wrapped lines once loaded
	stale  bool // superseded by hjumpto; discard the returned origin
	target int  // file offset being centered, when center is true
}

// A mode takes over the mouse until the gesture it tracks is finished.
type mode interface {
	mouse(t *Term)
}

// A keyMode is a mode that also accepts keyboard input (menus, pick, sweep).
type keyMode interface {
	mode
	wantsKey(k keys.Key) bool
	key(t *Term, k keys.Key)
	typeText(t *Term, s string)
}

// Cursor shapes.
type Cursor int

const (
	CursorArrow Cursor = iota
	CursorLock         // the host is busy
	CursorPick         // choose a window
	CursorSweep        // sweep a rectangle
	CursorWait         // exchanging the snarf buffer
)

// shellMeta records shell-window metadata for one menu slot, even before a
// Text window is bound to it.
type shellMeta struct {
	shell  bool
	alive  bool
	focus  bool
	placed bool
	pwd    string
}

// Term holds all of a terminal's state.
type Term struct {
	m                 frame.Measurer
	met               Metrics
	screen            image.Rectangle
	send              func([]byte)
	clip              Clipboard
	keys              *keys.Table
	openfn            func(text, file string)
	reloadfn          func()
	zoomfn            func(delta int)
	suspendfn         func()
	redrawfn          func()
	intrfn            func()
	focusFollowsMouse bool
	clicktime         uint32
	deftab            int
	defexp            bool
	defind            bool
	pxPerDp           float32

	// main.c
	cmd         Text
	scratch     []rune
	cursor      Cursor // the cursor between gestures: arrow or lock
	curnow      Cursor // the cursor now
	which       *Flayer
	work        *Flayer
	flast       *Flayer // the file window Jump left
	snarflen    int
	typestart   int
	typeend     int
	typeesc     int
	flushing    bool // flushtyping is sending; see outstart
	modified    bool // strange lookahead for menus
	hostlock    int
	hasunlocked bool

	// menu.c
	name      [][]byte // first byte is ' ' or '\'': modified state
	text      []*Text
	tag       []int
	menuShell []shellMeta
	mw        int
	menu2str  []string
	menu3str  []string
	lasthit2  int
	lasthit2c int
	lasthit2s int
	lasthit3  int

	// flayer.c
	llist []*Flayer // front to back

	// mesg.c
	h        header
	indata   []byte
	outdata  []byte
	hversion int
	exiting  bool
	rawneed  int          // bytes of raw data still to come after a message
	rawbuf   []byte       // the raw data so far
	rawdone  func([]byte) // called with the raw data when complete

	texttoken map[int64]*Text
	nexttoken int64

	rcvstate int
	rcvcount int
	rcvi     int
	rcverrs  int

	// input
	hostq      []byte      // bytes from the host not yet interpreted
	kbdq       []keystroke // keys not yet handled
	kbdblocked bool        // keys wait for the host
	havept     bool        // pt has been set by Mouse
	pt         image.Point // the pointer
	buttons    int         // buttons held, after chords are taken out
	rawbuttons int         // buttons held, as the front end reported them
	msec       uint32      // time of the last mouse event
	chording   bool        // a chord has run; ignore the buttons until all are up
	gesture    int         // counts the gestures that ran chords
	chordedit  chordEdit   // a cut or paste a chord made, if nothing has happened since
	untilUp    bool        // ignore the mouse until all buttons are up
	mode       mode
	resized    *image.Rectangle // a resize waiting for the host to be ready
	reloaded   int              // Hconfig messages waiting to notify reloadfn

	// snarf
	exporting   int       // answers to Texportsnarf still to come
	onclipboard []byte    // what the system clipboard held when last in step with the snarf buffer
	clipq       []clipReq // waiting for the clipboard's contents
	clipdata    []byte    // contents that have arrived, not yet used
	cliphave    bool
	nextcolor   int // Color of the next window made

	menu    *menuMode // the menu on screen, if any
	popup   *completePopup
	sweep   *sweepMode
	preedit preedit // uncommitted input-method text, if any

	errs []string // complaints about the protocol, for tests
}

type header struct {
	htype  proto.Hmesg
	count0 int
	count1 int
}

// New returns a terminal with a command window, having told the host that it is
// ready.
func New(cfg Config) *Term {
	t := &Term{
		m:                 cfg.Measurer,
		met:               cfg.Metrics,
		screen:            cfg.Screen,
		send:              cfg.Send,
		clip:              cfg.Clipboard,
		keys:              cfg.Keys,
		openfn:            cfg.Open,
		reloadfn:          cfg.Reload,
		zoomfn:            cfg.Zoom,
		suspendfn:         cfg.Suspend,
		redrawfn:          cfg.Redraw,
		intrfn:            cfg.Interrupt,
		focusFollowsMouse: cfg.FocusFollowsMouse,
		clicktime:         defaultClickTime,
		deftab:            cfg.Tab,
		defexp:            cfg.Expand,
		defind:            cfg.Indent,
		pxPerDp:           cfg.PxPerDp,
		hostlock:          1,
		typestart:         -1,
		typeend:           -1,
		typeesc:           -1,
		indata:            make([]byte, 0, DATASIZE),
		cursor:            CursorLock,
		curnow:            CursorLock,
	}
	if cfg.DoubleClick > 0 {
		t.clicktime = uint32(cfg.DoubleClick)
	}
	if t.keys == nil {
		t.keys = keys.Default()
	}
	if t.deftab <= 0 {
		t.deftab = 8
	}
	t.menuinit()
	t.scratch = make([]rune, 100)

	t.inittext(&t.cmd)
	r := t.cmdRect()
	t.cmd.rasp.init()
	t.flnew(&t.cmd.l[0], &t.cmd)
	t.flinit(&t.cmd.l[0], r)
	t.cmd.nwin = 1
	t.which = &t.cmd.l[0]
	t.cmd.tag = Untagged
	t.outTs(proto.Tversion, VERSION)
	t.outstart(proto.Tfeatures)
	t.outlong(proto.FeatureOptions | proto.FeatureConfig | proto.FeatureLayout | proto.FeatureJumpOrigin | proto.FeatureCompleteList | proto.FeatureShell | proto.FeatureLockNewfile | proto.FeatureLineNav | proto.FeatureStartOpen)
	t.outsend()
	t.startnewfile(proto.Tstartcmdfile, &t.cmd)
	return t
}

func (t *Term) inittext(tx *Text) {
	tx.tab = t.deftab
	tx.expand = t.defexp
	tx.indent = t.defind
	tx.reportedOrigin = -1
	for i := range tx.l {
		tx.l[i].text = tx
	}
}

// Exiting reports whether the host has told the terminal to exit.
func (t *Term) Exiting() bool { return t.exiting }

// Errors returns and clears the complaints the terminal has about what the host
// sent.
func (t *Term) Errors() []string {
	e := t.errs
	t.errs = nil
	return e
}

// HostData gives the terminal bytes the host has written.
func (t *Term) HostData(p []byte) {
	t.hostq = append(t.hostq, p...)
	t.pump()
}

// Resize tells the terminal that the display has a new size.
func (t *Term) Resize(r image.Rectangle) {
	t.dismissPopup()
	t.resized = &r
	t.pump()
}

// CheckDisk has the host look for files that have changed on disk, and reload
// those with no unsaved changes.  A front end calls it when the user comes back
// to the editor's window.  It does nothing while the host is busy.
func (t *Term) CheckDisk() {
	t.dismissPopup()
	if t.hostlock != 0 || t.mode != nil {
		return
	}
	// The host must know of everything typed before it decides that a file
	// has no changes.
	if t.which != nil {
		t.flushtyping(false)
	}
	t.outT0(proto.Tcheckdisk)
	// Typing must wait until the host has sent what reading files again
	// changed.  Typing that arrives while it is sending them is applied
	// along with those changes, and the terminal, which has the typing
	// already, is told of neither.
	t.setlock()
}

// SetMetrics changes the sizes of the fixed parts of the display and lays
// everything out again.  It is also what to call when the Measurer starts
// giving different answers, as when the font changes.
func (t *Term) SetMetrics(m Metrics) {
	t.dismissPopup()
	t.met = m
	r := t.screen
	t.resized = &r
	t.pump()
}

// SetKeys replaces the terminal's key bindings and mouse chords.  A nil table
// restores the built-in defaults.
func (t *Term) SetKeys(tab *keys.Table) {
	if tab == nil {
		tab = keys.Default()
	}
	t.keys = tab
}

// SetFocusFollowsMouse sets whether moving the pointer into a window makes it
// current without clicking.
func (t *Term) SetFocusFollowsMouse(on bool) {
	t.focusFollowsMouse = on
}

// SetDoubleClick sets the maximum interval in milliseconds between the two
// clicks of a double click.  A non-positive value restores the built-in default
// (500).
func (t *Term) SetDoubleClick(ms int) {
	if ms <= 0 {
		t.clicktime = defaultClickTime
		return
	}
	t.clicktime = uint32(ms)
}

// SetDpScale records the display's pixel density (pixels per dp) so session
// saves can record logical window dimensions alongside pixel dimensions.
func (t *Term) SetDpScale(pxPerDp float32) {
	t.pxPerDp = pxPerDp
}

// pump does whatever work is waiting and can be done now.  Bytes from the host
// come first.  Keys wait while a gesture is in progress or the host is busy, as
// they do in samterm, where the corresponding loops read only the mouse.  So do
// the host's bytes, except during a selection, which may scroll its window and
// then needs the text the host sends.
func (t *Term) pump() {
	for !t.exiting {
		if t.mode != nil {
			s, ok := t.mode.(*selectMode)
			if !ok || len(t.hostq) == 0 {
				return
			}
			t.kbdblocked = false
			t.rcv()
			if t.mode == s && !s.dclick {
				s.follow(t)
			}
			continue
		}
		switch {
		case len(t.hostq) > 0:
			t.kbdblocked = false
			t.rcv()
		case t.reloaded > 0 && t.hasunlocked:
			n := t.reloaded
			t.reloaded = 0
			if t.reloadfn != nil {
				for range n {
					t.reloadfn()
				}
			}
		case t.resized != nil && t.hasunlocked:
			r := *t.resized
			t.resized = nil
			t.resize(r)
		case t.cliphave:
			t.clipboardArrived()
		case len(t.kbdq) > 0 && !t.kbdblocked:
			n := len(t.kbdq)
			if t.which != nil {
				t.typing(t.which)
			} else {
				t.kbdblock()
			}
			if len(t.kbdq) == n && !t.kbdblocked && t.mode == nil {
				// Nothing was consumed and nothing will change
				// until the next event; do not spin.
				return
			}
		default:
			return
		}
	}
}

func (t *Term) kbdblock() { t.kbdblocked = true }

// WheelScrolls reports whether turning the scroll wheel (keys.B4 or keys.B5)
// with the given held buttons and modifiers runs a line-scrolling command
// (ScrollUpLine or ScrollDownLine).  Front ends use this to scale wheel notches
// by the configured lines-per-notch only when scrolling by lines, and otherwise
// deliver one event per notch.
func (t *Term) WheelScrolls(mods keys.Mod, buttons, wheel int) bool {
	if c, ok := t.keys.Chord(mods, buttons|wheel, buttons); ok {
		return c.Action.Command == keys.ScrollUpLine || c.Action.Command == keys.ScrollDownLine
	}
	if c, ok := t.keys.Chord(mods, buttons, buttons|wheel); ok {
		return c.Action.Command == keys.ScrollUpLine || c.Action.Command == keys.ScrollDownLine
	}
	return false
}

// Mouse reports the pointer's position, the buttons held (keys.B1 and so on),
// and the active keyboard modifiers, with the time of the event in
// milliseconds.
func (t *Term) Mouse(pt image.Point, buttons int, mods keys.Mod, msec uint32) {
	ob := t.rawbuttons
	t.rawbuttons = buttons
	if buttons == 0 {
		t.chording = false
	}
	chorded := false
	canChord := !t.untilUp
	switch m := t.mode.(type) {
	case nil, *selectMode:
	case *menuMode:
		canChord = canChord && m.but != 0
	default:
		canChord = false
	}
	if canChord {
		if c, ok := t.keys.Chord(mods, ob, buttons); ok && c.Action.Command != keys.None {
			if c.Action.Command == keys.Suspend {
				t.triggerSuspend()
			} else if c.Action.Command == keys.Redraw {
				t.triggerRedraw()
			} else if c.Action.Command == keys.Interrupt && t.hostInterruptible() {
				t.triggerInterrupt()
			} else if tx := t.chordShellInterrupt(c, pt); tx != nil {
				t.triggerShellInterrupt(tx)
			} else {
				t.dismissPopup()
				if c.Action.Command != keys.ScrollUpLine && c.Action.Command != keys.ScrollDownLine {
					t.ClearPreedit()
				}
				if !t.chording {
					t.gesture++
				}
				t.kbdq = append(t.kbdq, keystroke{
					iscmd:  true,
					cmd:    c.Action.Command,
					arg:    c.Action.Arg,
					target: c.Target,
					pt:     pt,
					chord:  t.gesture,
				})
			}
			chorded = true
			// Keep ignoring buttons only while some are still held; when
			// the chord itself ended with all buttons up (as with the
			// scroll wheel), the next click must not be swallowed.
			t.chording = buttons != 0
		}
	}
	if t.chording {
		buttons = 0
	}
	moved := !t.havept || pt != t.pt
	t.havept = true
	t.pt = pt
	t.buttons = buttons & (keys.B1 | keys.B2 | keys.B3)
	t.msec = msec
	if t.mode != nil {
		t.mode.mouse(t)
	} else {
		t.handlemouse(moved && !chorded)
	}
	t.pump()
}

// CancelMouse clears held pointer buttons and abandons any in-progress mouse
// gesture when the front end loses pointer capture (such as on focus loss) and
// will not deliver a matching release.  Keyboard-driven menus, sweeps, and
// picks are left untouched.
func (t *Term) CancelMouse() {
	t.rawbuttons = 0
	t.buttons = 0
	t.chording = false
	t.untilUp = false
	switch m := t.mode.(type) {
	case *selectMode:
		l := m.l
		t.mode = nil
		l.click = 0
		l.selback = m.back && l.p0 != l.p1
		l.cleargoal()
		if !m.dclick && l.text != &t.cmd {
			t.outcmd()
		}
	case *menuMode:
		if m.but != 0 {
			t.mode = nil
			t.menu = nil
			m.done(-1, false)
		}
	case *scrollMode:
		t.mode = nil
		m.l.marked = false
	case *sweepMode:
		if !m.kbd {
			switch m.phase {
			case 0:
				m.phase = 1
			case 2:
				m.finish(t, false, true)
				t.untilUp = false
			}
		}
	}
	t.pump()
}

func (t *Term) handlemouse(moved bool) {
	if t.untilUp {
		if t.buttons == 0 {
			t.untilUp = false
		}
		return
	}
	if t.hostlock >= 2 || !t.pt.In(t.screen) {
		if t.popup != nil && !t.pt.In(t.screen) {
			t.popup.hi = -1
		}
		return
	}
	if t.popup != nil {
		if t.buttons == 0 {
			if moved {
				t.popup.hi = t.popup.hit(t.pt)
			}
			// Keep focus_follows_mouse from dismissing the popup as
			// the pointer crosses another window on its way in.
			return
		}
		p := t.popup
		t.dismissPopup()
		if t.buttons == keys.B1 && t.pt.In(p.rect) {
			idx := p.hit(t.pt)
			t.waitUp()
			if idx >= 0 {
				t.insertCandidate(p, p.items[idx].name)
			}
			return
		}
	}
	nwhich := t.flwhich(t.pt)
	if t.focusFollowsMouse && moved && t.rawbuttons == 0 && !t.chording &&
		nwhich != nil && nwhich != t.which && t.bound(nwhich) {
		t.focus(nwhich)
	}
	scr := t.which != nil && nwhich == t.which && t.pt.In(t.which.scroll)
	if t.buttons != 0 {
		t.ClearPreedit()
		t.flushtyping(true)
	}
	switch {
	case t.buttons&keys.B1 != 0:
		if nwhich != nil {
			if nwhich != t.which {
				if t.bound(nwhich) {
					t.current(nwhich)
				}
			} else if !t.bound(t.which) {
				// Wait for Hbindname before selecting or scrolling.
			} else if scr {
				t.scroll(t.which, 1)
			} else {
				t.flselect(t.which)
			}
		}
	case t.buttons&keys.B2 != 0 && t.which != nil:
		if !t.bound(t.which) {
			break
		}
		if scr {
			t.scroll(t.which, 2)
		} else {
			t.menu2hit()
		}
	case t.buttons&keys.B3 != 0:
		if scr {
			if t.bound(t.which) {
				t.scroll(t.which, 3)
			}
		} else {
			t.menu3hit()
		}
	}
}

// waitUp makes the terminal ignore the mouse until every button is released, so
// that the press that ended one gesture does not begin another.
func (t *Term) waitUp() {
	t.untilUp = t.buttons != 0
}

func (t *Term) resize(r image.Rectangle) {
	t.dismissPopup()
	t.flresize(r)
	for _, tx := range t.text {
		if tx != nil {
			t.hcheck(tx.tag)
			t.sendWinsize(tx)
		}
	}
}

func (t *Term) current(nw *Flayer) {
	t.dismissPopup()
	if t.which != nil && t.which != nw {
		t.which.click = 0
	}
	if t.preedit.l != nil && nw != t.preedit.l {
		t.ClearPreedit()
	}
	if nw != nil {
		t.flushtyping(true)
		t.flupfront(nw)
		t.waitUp()
		tx := nw.text
		tx.front = t.windex(tx, nw)
		if tx != &t.cmd {
			t.work = nw
		}
		if tx.shell {
			t.sendWinsize(tx)
		}
	}
	t.which = nw
}

// bound reports whether l's file has been bound to a host tag.
func (t *Term) bound(l *Flayer) bool {
	return l.text.tag != Untagged && t.havetext(l.text.tag)
}

// focus makes nw the current window without raising it, as when focus follows
// the mouse.
func (t *Term) focus(nw *Flayer) {
	t.dismissPopup()
	if t.which != nil && t.which != nw {
		t.which.click = 0
	}
	if t.preedit.l != nil && nw != t.preedit.l {
		t.ClearPreedit()
	}
	if t.which != nil {
		t.flushtyping(true)
	} else {
		t.kbdblocked = false
	}
	tx := nw.text
	tx.front = t.windex(tx, nw)
	if tx != &t.cmd {
		t.work = nw
	}
	if tx.shell {
		t.sendWinsize(tx)
	}
	t.which = nw
}

func (t *Term) close(l *Flayer) {
	if t.popup != nil && t.popup.l == l {
		t.dismissPopup()
	}
	if l == t.preedit.l {
		t.ClearPreedit()
	}
	tx := l.text
	m := t.whichmenu(tx.tag)
	if m < 0 {
		return
	}
	t.flclose(l)
	if s, ok := t.mode.(*selectMode); ok && s.l == l {
		// The host closed the window text was being selected in.
		if s.dclick && tx.dclick == dclickActive {
			tx.dclick = dclickCanceled
		}
		t.mode = nil
		t.waitUp()
	}
	if l == t.which {
		t.which = nil
		t.current(t.flfront())
	}
	if l == t.work {
		t.work = nil
	}
	if l == t.flast {
		t.flast = nil
	}
	if tx.nwin--; tx.nwin == 0 {
		tx.rasp.clear()
		if tx.token != 0 {
			delete(t.texttoken, tx.token)
		}
		t.text[m] = nil
	} else if l == &tx.l[tx.front] {
		for i := range tx.l { // find one; any one will do
			if tx.l[i].open {
				tx.front = i
				if tx.shell {
					t.sendWinsize(tx)
				}
				return
			}
		}
		panic("close")
	}
}

func (t *Term) findl(tx *Text) *Flayer {
	for i := range tx.l {
		if !tx.l[i].open {
			return &tx.l[i]
		}
	}
	return nil
}

func (t *Term) duplicate(l *Flayer, r image.Rectangle, closeit bool) {
	t.dismissPopup()
	if l == t.preedit.l {
		t.ClearPreedit()
	}
	tx := l.text
	nl := t.findl(tx)
	if nl != nil {
		t.flnew(nl, tx)
		t.flinit(nl, r)
		nl.origin = l.origin
		rp := t.gettext(l, l.f.NumChars)
		t.flinsert(nl, rp, l.origin)
		t.flsetselect(nl, l.p0, l.p1)
		nl.selback = l.selback && l.p0 != l.p1
		if closeit {
			t.flclose(l)
			if l == t.which {
				t.which = nil
			}
			if l == t.work {
				t.work = nil
			}
			if l == t.flast {
				t.flast = nil
			}
		} else {
			tx.nwin++
		}
		t.current(nl)
		t.hcheck(tx.tag)
		t.sendWinsize(tx)
	}
	t.setcursor(t.cursor)
}

// defaultRect turns a sweep into the rectangle for a new window.  A sweep small
// enough to be a click asks for the part of the screen above or below the
// command window.  ok is false if the result is too small to use.
func (t *Term) defaultRect(rp image.Rectangle, swept bool) (image.Rectangle, bool) {
	if swept && rp.Dx() <= t.met.Click && rp.Dy() <= t.met.Click {
		p := rp.Min
		r := t.cmd.l[t.cmd.front].entire
		rp = t.screen
		if t.cmd.nwin == 1 {
			if p.Y <= r.Min.Y {
				rp.Max.Y = r.Min.Y
			} else if p.Y >= r.Max.Y {
				rp.Min.Y = r.Max.Y
			}
			if p.X <= r.Min.X {
				rp.Max.X = r.Min.X
			} else if p.X >= r.Max.X {
				rp.Min.X = r.Max.X
			}
		}
	}
	rp = rp.Intersect(t.screen)
	return rp, !rp.Empty() && rp.Dx() >= t.met.MinWidth && rp.Dy() >= t.met.MinHeight
}

// A saveKind says what becomes of text that is cut.
type saveKind int

const (
	discard saveKind = iota // it is gone
	keep                    // it goes to the snarf buffer
	export                  // it goes to the snarf buffer and the system clipboard
)

// snarf copies the selection of window w of tx to the snarf buffer.
func (t *Term) snarf(tx *Text, w int, save saveKind) {
	l := &tx.l[w]
	if l.p1 > l.p0 {
		t.snarflen = l.p1 - l.p0
		t.outTsll(proto.Tsnarf, tx.tag, l.p0, l.p1)
		if save == export {
			t.exportSnarf()
		}
	}
}

// A chordEdit is a cut or a paste (cmd) that a chord made in window l.  The
// other of the two, as a chord in the same gesture, undoes it rather than cut
// or paste, as in acme: 1-2-3 copies the selection and leaves the file as it
// was, and 1-3-2 takes back a paste.  The same again does nothing.  cut and
// pasted say what the host was asked to do, which may be nothing: a cut with
// nothing selected, or a paste with nothing to paste.  A paste over a selection
// does both.
type chordEdit struct {
	gesture int
	l       *Flayer
	cmd     keys.Command
	cut     bool
	pasted  bool
}

// follows reports whether k is a cut or paste chord in the same gesture as c.
// If it is the other of the two, it undoes c; if the same, it does nothing, as
// in acme, and c can still be undone.
func (c chordEdit) follows(k keystroke) bool {
	return k.chord != 0 && k.chord == c.gesture && (k.cmd == keys.Cut || k.cmd == keys.Paste)
}

// chorded records an edit that a chord in gesture made in window w of tx.
func (t *Term) chorded(gesture int, tx *Text, w int, cmd keys.Command, cut, pasted bool) {
	if gesture != 0 && tx != &t.cmd && !tx.shell { // the host keeps no undo for the command or shell windows
		t.chordedit = chordEdit{gesture, &tx.l[w], cmd, cut, pasted}
	}
}

// unchord has the host undo c, the edit a chord made in tx, which it does only
// if nothing has changed the file since.  The text comes back as it was,
// selected, and the file is marked changed only if it was before.
func (t *Term) unchord(tx *Text, c chordEdit) {
	t.chordedit = chordEdit{}
	bits := 0
	if c.pasted {
		bits |= proto.UndoPaste
	}
	if c.cut {
		bits |= proto.UndoCut
	}
	if bits == 0 {
		return
	}
	// One message for both, which the host answers before the terminal says
	// anything more about the file.
	tx.lock++
	t.outstart(proto.Tundo)
	t.outshort(tx.tag)
	t.outshort(bits)
	t.outsend()
}

// cut deletes the selection in window w of tx, saving it as save says, and
// reports whether there was a selection to delete.
func (t *Term) cut(tx *Text, w int, save saveKind, check bool) bool {
	// Only the latest edit can be undone.
	t.chordedit = chordEdit{}
	l := &tx.l[w]
	p0 := l.p0
	p1 := l.p1
	if p0 >= p1 || p0 < 0 {
		return false
	}
	if tx.shell {
		flags := 0
		if save != discard {
			flags |= proto.ShellCutSnarf
		}
		tx.lock++
		t.outShellCut(tx.tag, p0, p1, flags)
		if save == export {
			t.exportSnarf()
		}
		return true
	}
	if save != discard {
		t.snarf(tx, w, save)
	}
	t.outTsll(proto.Tcut, tx.tag, p0, p1)
	t.flsetselect(l, p0, p0)
	t.hcut(tx.tag, p0, p1-p0)
	if check {
		t.hcheck(tx.tag)
	}
	return true
}

// paste replaces the selection in window w of tx with the snarf buffer.  If a
// chord asked for it, chord is its gesture.
func (t *Term) paste(tx *Text, w int, chord int) {
	if t.snarflen == 0 {
		t.chorded(chord, tx, w, keys.Paste, false, false)
		return
	}
	cut := t.cut(tx, w, discard, false)
	tx.lock++
	t.outTsl(proto.Tpaste, tx.tag, tx.l[w].p0)
	t.chorded(chord, tx, w, keys.Paste, cut, true)
}

// pathrune reports whether c is the sort of rune that file names, line
// references, and URLs are made of.
func pathrune(c rune) bool {
	if alnum(c) {
		return true
	}
	switch c {
	case '_', '-', '.', '/', '~', '+', ':', '@', '%', '#', '=', '?', '&', ',':
		return true
	case '\\':
		return runtime.GOOS == "windows"
	}
	return false
}

// open asks the front end to open what the selection in l names.  With nothing
// selected it takes the name around the cursor.
func (t *Term) open(l *Flayer) {
	if t.openfn == nil {
		return
	}
	tx := l.text
	r := &tx.rasp
	p0, p1 := l.p0, l.p1
	if p0 == p1 {
		for p0 > 0 && t.have(r, p0-1) && pathrune(t.raspc(r, p0-1)) {
			p0--
		}
		for p1 < r.nrunes && t.have(r, p1) && pathrune(t.raspc(r, p1)) {
			p1++
		}
	}
	const longest = 4096
	if p0 == p1 || p1-p0 > longest || r.contig(p0, p1, true) < p1-p0 {
		return
	}
	text := string(t.load(r, p0, p1))
	file := ""
	if tx.shell {
		if tx.shellPWD != "" {
			file = tx.shellPWD
			if !strings.HasSuffix(file, "/") {
				file += "/"
			}
		}
	} else if tx != &t.cmd {
		if m := t.whichmenu(tx.tag); m >= 0 {
			file = string(t.name[m][1:])
		}
	}
	t.openfn(text, file)
}

func (t *Term) scrorigin(l *Flayer, but, p0 int) {
	l.clearfollow()
	switch but {
	case 1:
		t.outorigin(l, l.origin, p0)
	case 2:
		t.outorigin(l, p0, 1)
	case 3:
		t.horigin(l, p0)
	}
}

// outorigin asks the host for the origin that puts position p on line n of l.
// The answer is an Horigin, which carries only the file's tag, so the window is
// remembered until it comes.
func (t *Term) outorigin(l *Flayer, p, n int) {
	l.clearcenter()
	l.clearjump()
	tx := l.text
	tx.origins = append(tx.origins, originReq{l: l})
	t.outTsll(proto.Torigin, tx.tag, p, n)
}

// outcenter asks the host for the origin that puts position p near the middle
// of l, and arranges to refine l.origin by visual rows once the text arrives
// in case long lines above p wrap.
func (t *Term) outcenter(l *Flayer, p int) {
	l.clearcenter()
	l.clearjump()
	tx := l.text
	tx.origins = append(tx.origins, originReq{l: l, center: true, target: p})
	t.outTsll(proto.Torigin, tx.tag, p, centerLine(l))
}

// centerLine returns the 1-based row in l that places a target position in the
// middle of the window, or 1 if the window holds at most one line.
func centerLine(l *Flayer) int {
	return max((l.f.MaxLines+1)/2, 1)
}

// hasOriginReq reports whether tx has an active unanswered origin request for l.
func hasOriginReq(tx *Text, l *Flayer) bool {
	for _, req := range tx.origins {
		if req.l == l && !req.stale {
			return true
		}
	}
	return false
}

// clearCenterReqs cancels any in-flight hmoveto centering or hjumpto visibility
// check on tx's windows.
func clearCenterReqs(tx *Text) {
	for i := range tx.origins {
		tx.origins[i].center = false
	}
	for i := range tx.l {
		tx.l[i].clearcenter()
		tx.l[i].clearjump()
	}
}

// scrollby scrolls l by n lines: down if n is positive, up if negative.
//
// Scrolling down needs only what the frame holds.  Scrolling up needs the text
// above the window.  If the terminal has it, it lays it out and goes back
// exactly n lines as the window would show them.  If not, it asks the host,
// which counts lines of the file, so that a line too long for the window counts
// as one.  That answer takes a moment, and until it comes the window's origin
// is not what further scrolling should start from; lines asked for in the
// meantime are added up and scrolled when it arrives, so that none are lost.
func (t *Term) scrollby(l *Flayer, n int) {
	l.clearcenter()
	l.clearjump()
	l.clearfollow()
	if l.scrolling {
		l.scrollpend += n
		return
	}
	switch {
	case n > 0:
		// Not past the last line of the file.
		for k := min(n, l.f.Lines()); k > 0; k-- {
			if p := l.origin + l.f.LineStart(k); p < l.text.rasp.nrunes {
				t.horigin(l, p)
				break
			}
		}
	case n < 0 && l.origin > 0:
		if p, ok := t.originabove(l, -n); ok {
			t.horigin(l, p)
			break
		}
		// The host finds the start of the line -n newlines before the
		// character at origin-1, which is the newline ending the line
		// above if the origin is at the start of a line.
		l.scrolling = true
		tx := l.text
		tx.origins = append(tx.origins, originReq{l: l, scroll: true})
		t.outTsll(proto.Torigin, tx.tag, l.origin-1, -n)
	}
}

// scrolled is called when the host has answered a request from scrollby.
func (t *Term) scrolled(l *Flayer) {
	l.scrolling = false
	if n := l.scrollpend; n != 0 {
		l.scrollpend = 0
		t.scrollby(l, n)
	}
}

// originabove returns the origin that shows n more lines above the top of l,
// counting lines as the window lays them out.  ok is false if the terminal does
// not hold the text it would need to tell.
func (t *Term) originabove(l *Flayer, n int) (origin int, ok bool) {
	const longest = 1 << 14 // look no further back than this for a newline
	r := &l.text.rasp
	width := l.f.R.Dx()
	if width <= 0 {
		return l.origin, true
	}
	// A frame as wide as the window and tall enough for any line.
	var f frame.Frame
	f.Init(image.Rect(0, 0, width, t.m.LineHeight()*(longest+1)), t.m, t.tabwidth(l))
	end := l.origin
	for n > 0 && end > 0 {
		// The line that ends at end begins after the newline before it,
		// not counting the one that may end it.
		start := end - 1
		if !t.have(r, start) {
			return 0, false
		}
		for start > 0 && end-start < longest {
			if !t.have(r, start-1) {
				return 0, false
			}
			if t.raspc(r, start-1) == '\n' {
				break
			}
			start--
		}
		f.Clear()
		f.Insert(t.load(r, start, end), 0)
		if lines := f.Lines(); lines >= n {
			return start + f.LineStart(lines-n), true
		} else {
			n -= lines
		}
		end = start
	}
	return end, true
}

func alnum(c rune) bool {
	// Hard to get absolutely right.  Use what we know about ASCII and
	// assume anything above the Latin control characters is potentially
	// alphanumeric.
	if c <= ' ' {
		return false
	}
	if 0x7F <= c && c <= 0xA0 {
		return false
	}
	switch c {
	case '!', '"', '#', '$', '%', '&', '\'', '(', ')', '*', '+', ',', '-', '.', '/',
		':', ';', '<', '=', '>', '?', '@', '[', '\\', ']', '^', '`', '{', '|', '}', '~':
		return false
	}
	return true
}

// raspc returns the rune at p, or 0 if the terminal does not have it.
func (t *Term) raspc(r *Rasp, p int) rune {
	if p < 0 || p >= r.nrunes {
		return 0
	}
	s := t.load(r, p, p+1)
	if len(s) > 0 {
		return s[0]
	}
	return 0
}

func (t *Term) ctlw(r *Rasp, o, p int) int {
	if p <= o || !t.have(r, p-1) {
		return p
	}
	if t.raspc(r, p-1) == '\n' {
		return p - 1
	}
	for p > o && t.have(r, p-1) {
		if t.raspc(r, p-1) == '\n' {
			return p
		}
		prev := t.prevcluster(r, p)
		if prev < o {
			return o
		}
		if t.clusterIsWord(r, prev, p) {
			break
		}
		p = prev
	}
	for p > o && t.have(r, p-1) {
		prev := t.prevcluster(r, p)
		if prev < o {
			return o
		}
		if !t.clusterIsWord(r, prev, p) {
			break
		}
		p = prev
	}
	return p
}

func (t *Term) ctlu(r *Rasp, o, p int) int {
	if p <= o || !t.have(r, p-1) {
		return p
	}
	if t.raspc(r, p-1) == '\n' {
		return p - 1
	}
	for p > o && t.have(r, p-1) && t.raspc(r, p-1) != '\n' {
		p--
	}
	return p
}

func (t *Term) center(l *Flayer, a int) bool {
	tx := l.text
	if tx.lock == 0 && (a < l.origin || l.origin+l.f.NumChars < a) {
		if a > tx.rasp.nrunes {
			a = tx.rasp.nrunes
		}
		t.outorigin(l, a, 2)
		return true
	}
	return false
}

func (t *Term) onethird(l *Flayer, a int) bool {
	tx := l.text
	if tx.lock == 0 && (a < l.origin || l.origin+l.f.NumChars < a) {
		if a > tx.rasp.nrunes {
			a = tx.rasp.nrunes
		}
		lines := (l.f.MaxLines + 1) / 3
		if lines < 2 {
			lines = 2
		}
		t.outorigin(l, a, lines)
		return true
	}
	return false
}

func (t *Term) flushtyping(clearesc bool) {
	if clearesc {
		t.typeesc = -1
	}
	if t.typestart == t.typeend {
		t.modified = false
		return
	}
	// The messages sent from here must not set off another flush; see
	// outstart.
	t.flushing = true
	defer func() { t.flushing = false }()
	tx := t.which.text
	if tx != &t.cmd {
		t.modified = true
	}
	s := t.load(&tx.rasp, t.typestart, t.typeend)
	if tx == &t.cmd && t.typeend == tx.rasp.nrunes && len(s) > 0 && s[len(s)-1] == '\n' {
		t.setlock()
		t.outcmd()
	}
	t.outTslS(proto.Ttype, tx.tag, t.typestart, s)
	t.typestart = -1
	t.typeend = -1
}

// flushOrigins reports the front window's scroll origin for any open file whose
// settled origin differs from what the host last knew.
func (t *Term) flushOrigins() {
	for _, tx := range t.text {
		if tx == nil || tx == &t.cmd || tx.shell || tx.tag == Untagged || tx.nwin == 0 {
			continue
		}
		l := &tx.l[tx.front]
		if !l.open || hasOriginReq(tx, l) || l.centering || l.jumpCheck {
			continue
		}
		if tx.reportedOrigin == l.origin {
			continue
		}
		tx.reportedOrigin = l.origin
		t.outTsl(proto.Tview, tx.tag, l.origin)
	}
}

func (t *Term) outcmd() {
	t.flushOrigins()
	if t.work != nil && t.bound(t.work) {
		t.outTsll(proto.Tworkfile, t.work.text.tag, t.work.p0, t.work.p1)
	}
}

func (t *Term) gettext(l *Flayer, n int) []rune {
	return t.load(&l.text.rasp, l.origin, l.origin+n)
}

func (t *Term) scrtotal(l *Flayer) int {
	return l.text.rasp.nrunes
}

// windex returns the index of l among its file's windows.
func (t *Term) windex(tx *Text, l *Flayer) int {
	for i := range tx.l {
		if &tx.l[i] == l {
			return i
		}
	}
	panic("windex")
}

func (t *Term) setcursor(c Cursor) { t.curnow = c }

func cond[T any](c bool, a, b T) T {
	if c {
		return a
	}
	return b
}
