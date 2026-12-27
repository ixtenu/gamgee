package term

import (
	"image"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ixtenu/gamgee/internal/frame"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/proto"
)

// Items of the button 2 menu.
const (
	mCut = iota
	mPaste
	mSnarf
	mLook
	mOpen
	mSearch
	nmenu2     = mSearch // items before the search pattern, which may be absent
	mSend      = mSearch // in the command and shell windows this item is send
	nmenu2c    = mSearch + 1
	mInterrupt = mSend + 1 // in shell windows, send SIGINT
	nmenu2s    = mInterrupt + 1
)

// Items of the button 3 menu; the files follow.
const (
	mNew = iota
	mZerox
	mResize
	mClose
	mWrite
	nmenu3
)

func (t *Term) menuinit() {
	t.menu2str = []string{"cut", "paste", "snarf", "look", "open", ""}
	t.menu3str = []string{"new", "zerox", "resize", "close", "write"}
}

func (t *Term) menu2hit() { t.menu2open(keys.B2) }
func (t *Term) menu3hit() { t.menu3open(keys.B3) }

func (t *Term) menu2open(but int) {
	if t.which == nil {
		return
	}
	tx := t.which.text
	w := t.windex(tx, t.which)
	var items []string
	lasthit := &t.lasthit2
	if tx == &t.cmd {
		items = t.genmenu2c()
		lasthit = &t.lasthit2c
	} else if tx.shell {
		items = t.genmenu2s()
		lasthit = &t.lasthit2s
	} else {
		items = t.genmenu2()
	}
	t.startmenu(but, items, lasthit, func(m int, _ bool) {
		// The window may have been locked, or even closed, while the
		// menu was up.
		if t.which == nil || t.which.text != tx || !tx.l[w].open {
			return
		}
		if t.hostlock != 0 || tx.lock != 0 {
			return
		}
		switch m {
		case mCut:
			t.cut(tx, w, export, true)
		case mPaste:
			t.startpaste(tx, w, 0)
		case mSnarf:
			t.snarf(tx, w, export)
		case mLook:
			t.flushOrigins()
			t.outTsll(proto.Tlook, tx.tag, t.which.p0, t.which.p1)
			t.setlock()
		case mOpen:
			t.open(t.which)
		case mSearch: // mSend in the command and shell windows
			if tx.shell {
				if tx.shellAlive {
					t.outcmd()
					t.outTsll(proto.Tsend, tx.tag, t.which.p0, t.which.p1)
					t.setlock()
				}
				return
			}
			t.outcmd()
			if tx == &t.cmd {
				t.outTsll(proto.Tsend, tx.tag, t.which.p0, t.which.p1)
			} else {
				t.outT0(proto.Tsearch)
			}
			t.setlock()
		case mInterrupt:
			if tx.shell && tx.shellAlive {
				t.outShellSig(tx.tag, proto.ShellSigIntr)
			}
		}
	})
}

func (t *Term) menu3open(but int) {
	t.mw = -1
	t.startmenu(but, t.genmenu3(), &t.lasthit3, func(m int, kbd bool) {
		switch {
		case m < 0:
			// nothing

		case m == mNew:
			if t.hostlock == 0 {
				t.sweeptext(true, 0, kbd)
			}

		case m == mZerox || m == mResize:
			if t.hostlock == 0 {
				t.pick(kbd, func(l *Flayer, pickKbd bool) {
					if !t.bound(l) {
						return
					}
					var initRect image.Rectangle
					if m == mResize {
						initRect = l.entire
					}
					t.startsweep(initRect, l.text == &t.cmd, pickKbd, func(r image.Rectangle, ok bool) {
						if ok && l.open && t.bound(l) {
							t.duplicate(l, r, m == mResize)
						}
					})
				})
			}

		case m == mClose:
			if t.hostlock == 0 {
				t.pick(kbd, func(l *Flayer, _ bool) {
					if t.hostlock != 0 || !t.bound(l) {
						return
					}
					tx := l.text
					if tx.nwin > 1 {
						t.close(l)
					} else if tx != &t.cmd {
						t.outTs(proto.Tclose, tx.tag)
						t.setlock()
					}
				})
			}

		case m == mWrite:
			if t.hostlock == 0 {
				t.pick(kbd, func(l *Flayer, _ bool) {
					if t.hostlock != 0 || l.text == &t.cmd || l.text.shell || !t.bound(l) {
						return
					}
					t.outTs(proto.Twrite, l.text.tag)
					t.setlock()
				})
			}

		case m-nmenu3 < len(t.text):
			if tx := t.text[m-nmenu3]; tx != nil {
				i := tx.front
				if tx.nwin == 0 || !tx.l[i].open {
					return // not ready yet; try again later
				}
				if tx.nwin > 1 && t.which == &tx.l[i] {
					for {
						if i++; i == NL {
							i = 0
						}
						if i == tx.front || tx.l[i].open {
							break
						}
					}
				}
				t.current(&tx.l[i])
			} else if t.hostlock == 0 {
				t.sweeptext(false, t.tag[m-nmenu3], kbd)
			}
		}
	})
}

// openWindows returns all open, bound windows in a deterministic order
// (command window layers first, then each file in menu order) so cycling with
// nextwin/prevwin or keyboard pick visits every window once per cycle.
func (t *Term) openWindows() []*Flayer {
	var wins []*Flayer
	for i := range t.cmd.l {
		if l := &t.cmd.l[i]; l.open && t.bound(l) {
			wins = append(wins, l)
		}
	}
	for _, tx := range t.text {
		if tx == nil || tx == &t.cmd {
			continue
		}
		for i := range tx.l {
			if l := &tx.l[i]; l.open && t.bound(l) {
				wins = append(wins, l)
			}
		}
	}
	return wins
}

// cyclewin focuses the next (delta > 0) or previous (delta < 0) open window.
func (t *Term) cyclewin(delta int) {
	wins := t.openWindows()
	if len(wins) <= 1 {
		return
	}
	idx := slices.Index(wins, t.which)
	if idx < 0 {
		idx = 0
	}
	next := wins[(idx+delta%len(wins)+len(wins))%len(wins)]
	if next != t.which {
		t.current(next)
	}
}

// sweeptext has the user sweep a window and opens a file in it: a new file, or
// the one with the given tag.
func (t *Term) sweeptext(isnew bool, tag int, kbd bool) {
	t.startsweep(image.Rectangle{}, false, kbd, func(r image.Rectangle, ok bool) {
		if !ok {
			return
		}
		if !isnew && (t.whichmenu(tag) < 0 || t.whichtext(tag) != nil || t.pendingtext(tag) != nil) {
			return // the file went away, or was opened, during the sweep
		}
		t.current(nil)
		t.newtext(r, isnew, tag)
	})
}

// newtext opens a window in r on a new file, or on the file with the given tag,
// and asks the host for its text.  The host makes it current once it has
// answered.
func (t *Term) newtext(r image.Rectangle, isnew bool, tag int) *Text {
	tx := new(Text)
	t.inittext(tx)
	t.flnew(&tx.l[0], tx)
	t.flinit(&tx.l[0], r)
	tx.nwin = 1
	tx.rasp.init()
	tx.reportedOrigin = 0
	if isnew {
		t.startnewfile(proto.Tstartnewfile, tx)
	} else {
		tx.tag = tag
		if idx := t.whichmenu(tag); idx >= 0 && t.menuShell[idx].shell {
			tx.shell = true
			tx.shellAlive = t.menuShell[idx].alive
			tx.shellPWD = t.menuShell[idx].pwd
		}
		t.startfile(tx)
	}
	return tx
}

// pendingtext returns the text with the given tag whose window has been opened
// but which the host has yet to bind to its file, if there is one.
func (t *Term) pendingtext(tag int) *Text {
	for _, tx := range t.texttoken {
		if tx.tag == tag && tx.nwin > 0 {
			return tx
		}
	}
	return nil
}

// placerect returns where a window opens that is not swept: where a click would
// put it, in the space below the command window, or if there is too little room
// there, over the whole screen.
func (t *Term) placerect() (image.Rectangle, bool) {
	c := t.cmd.l[t.cmd.front].entire
	p := image.Pt((c.Min.X+c.Max.X)/2, c.Max.Y)
	if r, ok := t.defaultRect(image.Rectangle{Min: p, Max: p}, true); ok {
		return r, true
	}
	return t.defaultRect(t.screen, false)
}

func (t *Term) whichmenu(tg int) int {
	for i, tag := range t.tag {
		if tag == tg {
			return i
		}
	}
	return -1
}

func (t *Term) whichtext(tg int) *Text {
	i := t.whichmenu(tg)
	if i < 0 {
		panic("whichtext")
	}
	return t.text[i]
}

func (t *Term) menuins(n int, s []byte, text *Text, mod byte, tag int) {
	name := append([]byte{mod}, s...)
	t.name = slices.Insert(t.name, n, name)
	t.text = slices.Insert(t.text, n, text)
	t.tag = slices.Insert(t.tag, n, tag)
	t.menuShell = slices.Insert(t.menuShell, n, shellMeta{})
	t.lasthit3 = n + nmenu3
}

func (t *Term) menudel(n int) {
	if n >= len(t.text) || t.text[n] != nil {
		panic("menudel")
	}
	t.name = slices.Delete(t.name, n, n+1)
	t.text = slices.Delete(t.text, n, n+1)
	t.tag = slices.Delete(t.tag, n, n+1)
	t.menuShell = slices.Delete(t.menuShell, n, n+1)
}

func (t *Term) setpat(s string) {
	if s == "" {
		t.menu2str[mSearch] = ""
		return
	}
	if r := []rune(s); len(r) > 15 {
		s = string(r[:15])
	}
	t.menu2str[mSearch] = "/" + s
}

func (t *Term) haspat() bool { return t.menu2str[mSearch] != "" }

func paren(s string) string { return "(" + s + ")" }

func (t *Term) genmenu2() []string {
	tx := t.which.text
	n := nmenu2
	if t.haspat() {
		n++
	}
	items := make([]string, n)
	for i := range items {
		p := t.menu2str[i]
		if (t.hostlock == 0 && tx.lock == 0) || i == mSearch || i == mLook {
			items[i] = p
		} else {
			items[i] = paren(p)
		}
	}
	return items
}

func (t *Term) genmenu2c() []string {
	tx := t.which.text
	items := make([]string, nmenu2c)
	for i := range items {
		p := t.menu2str[i]
		if i == mSend {
			p = "send"
		}
		if t.hostlock == 0 && tx.lock == 0 {
			items[i] = p
		} else {
			items[i] = paren(p)
		}
	}
	return items
}

func (t *Term) genmenu2s() []string {
	tx := t.which.text
	items := make([]string, nmenu2s)
	for i := range items {
		var p string
		switch i {
		case mSend:
			p = "send"
		case mInterrupt:
			p = "interrupt"
		default:
			p = t.menu2str[i]
		}
		enabled := t.hostlock == 0 && tx.lock == 0
		if i == mSend || i == mInterrupt {
			enabled = enabled && tx.shellAlive
		}
		if enabled {
			items[i] = p
		} else {
			items[i] = paren(p)
		}
	}
	return items
}

func (t *Term) genmenu3() []string {
	items := make([]string, 0, nmenu3+len(t.text))
	for _, p := range t.menu3str {
		if t.hostlock != 0 {
			p = paren(p)
		}
		items = append(items, p)
	}
	for n := range t.text {
		items = append(items, t.filemenu(n))
	}
	return items
}

// filemenu returns the menu line for file n: marks for modified, number of
// windows, and current file, then the name.
func (t *Term) filemenu(n int) string {
	if n == 0 { // unless we've been fooled, this is cmd
		return string(t.name[n][1:])
	}
	const nbuf = 64
	if t.mw == -1 {
		t.mw = len("~~sam~~")
		for _, name := range t.name[1:] {
			w := utf8.RuneCount(name[1:]) + 4 // include "'+. "
			t.mw = max(t.mw, w)
		}
	}
	if t.mw > nbuf {
		t.mw = nbuf
	}
	tx := t.text[n]
	mark0 := t.name[n][0]
	mark1 := byte('-')
	mark2 := byte(' ')
	if tx != nil {
		if tx.nwin == 1 {
			mark1 = '+'
		} else if tx.nwin > 1 {
			mark1 = '*'
		}
		if t.work != nil && tx == t.work.text {
			mark2 = '.'
			if t.modified {
				mark0 = '\''
			}
		}
	}
	name := string(t.name[n][1:])
	body := name
	if utf8.RuneCountInString(name) > nbuf-4-2 {
		// Truncate with "..." in the middle.
		runes := []rune(name)
		body = string(runes[:nbuf/2-4]) + "..." + string(runes[len(runes)-(nbuf/2-1):])
	}
	buf := []byte{mark0, mark1, mark2, ' '}
	buf = append(buf, body...)
	// pad to mw columns
	for nr := utf8.RuneCount(buf); nr < t.mw; nr++ {
		buf = append(buf, ' ')
	}
	return string(buf)
}

// A menuMode is a menu on the screen.  When opened with the mouse (but != 0),
// it stays for as long as that button is held; when opened from the keyboard
// (but == 0), it is navigated with the arrow keys and confirmed with Return or
// Space (or clicked with button 1).
type menuMode struct {
	but       int // the button holding the menu up, or 0 for keyboard menus
	items     []string
	lasthit   *int
	off       int // index of the first item shown
	nshown    int
	scrolling bool
	rect      image.Rectangle // the whole menu
	textr     image.Rectangle // the items shown
	scrollr   image.Rectangle // the scroll bar of a long menu
	hi        int             // the highlighted item, counted from off; -1 if none
	waitMove  bool            // ignore events at origin until the pointer moves
	origin    image.Point     // where the pointer was when the menu opened
	done      func(hit int, kbd bool)
}

const (
	menuMaxUnscroll = 25 // most items before a menu scrolls
	menuNScroll     = 20 // items shown by a scrolling menu
)

func (t *Term) stringwidth(s string) int {
	runes := []rune(s)
	w := 0
	frame.EachCluster(runes, func(start, end int) bool {
		w += t.m.Advance(runes[start:end])
		return true
	})
	return w
}

// kbdMenuAnchor returns where a keyboard-opened menu should be anchored: at
// the current window's visible cursor tick if there is one, otherwise at the
// center of the current window or screen.
func (t *Term) kbdMenuAnchor() image.Point {
	if l := t.which; l != nil && l.open && l.visible != visNone {
		if p0, _, ticked := flfp0p1(l); ticked && l.ready {
			pt := l.f.PointOf(p0)
			if pt.In(t.screen) {
				return pt
			}
		}
		return image.Pt((l.entire.Min.X+l.entire.Max.X)/2, (l.entire.Min.Y+l.entire.Max.Y)/2)
	}
	return image.Pt((t.screen.Min.X+t.screen.Max.X)/2, (t.screen.Min.Y+t.screen.Max.Y)/2)
}

// startmenu raises a menu under the pointer (or near the cursor when but == 0),
// with the item last chosen from it under the pointer if the screen allows.
// For mouse menus, if shifting the menu to fit moves that item away from the
// pointer, no item starts selected until the pointer moves.  done is called
// with the index of the chosen item, or -1, when the menu closes, along with
// whether the choice was made from the keyboard.
func (t *Term) startmenu(but int, items []string, lasthit *int, done func(int, bool)) {
	t.dismissPopup()
	m := &menuMode{but: but, items: items, lasthit: lasthit, done: done}
	maxwid := 0
	for _, it := range items {
		maxwid = max(maxwid, t.stringwidth(it))
	}
	nitem := len(items)
	if *lasthit < 0 || *lasthit >= nitem {
		*lasthit = 0
	}
	ih := t.m.LineHeight() + t.met.MenuSpacing
	screenitem := (t.screen.Dy() - 2*t.met.MenuMargin) / ih
	m.nshown = nitem
	wid := maxwid
	m.hi = *lasthit
	if nitem > menuMaxUnscroll || nitem > screenitem {
		m.scrolling = true
		m.nshown = max(min(menuNScroll, screenitem), 1)
		wid = maxwid + t.met.MenuGap + t.met.MenuScrollWidth
		m.off = min(max(*lasthit-m.nshown/2, 0), nitem-m.nshown)
		m.hi = *lasthit - m.off
	}
	anchor := t.pt
	if but == 0 {
		anchor = t.kbdMenuAnchor()
	}
	r := image.Rect(0, 0, wid, m.nshown*ih).Inset(-t.met.MenuMargin)
	r = r.Sub(image.Pt(wid/2, m.hi*ih+t.m.LineHeight()/2))
	r = r.Add(anchor)
	if r.Max.X > t.screen.Max.X {
		r = r.Sub(image.Pt(r.Max.X-t.screen.Max.X, 0))
	}
	if r.Min.X < t.screen.Min.X {
		r = r.Add(image.Pt(t.screen.Min.X-r.Min.X, 0))
	}
	if r.Max.Y > t.screen.Max.Y {
		r = r.Sub(image.Pt(0, r.Max.Y-t.screen.Max.Y))
	}
	if r.Min.Y < t.screen.Min.Y {
		r = r.Add(image.Pt(0, t.screen.Min.Y-r.Min.Y))
	}
	m.rect = r
	m.textr.Max.X = m.rect.Max.X - t.met.MenuMargin
	m.textr.Min.X = m.textr.Max.X - maxwid
	m.textr.Min.Y = m.rect.Min.Y + t.met.MenuMargin
	m.textr.Max.Y = m.textr.Min.Y + m.nshown*ih
	if m.scrolling {
		m.scrollr = m.rect.Inset(t.met.MenuBorder)
		m.scrollr.Max.X = m.scrollr.Min.X + t.met.MenuScrollWidth
	}
	if but != 0 && m.sel(t, t.pt) != m.hi {
		m.hi = -1
		m.waitMove = true
		m.origin = t.pt
	}
	t.mode = m
	t.menu = m
}

// sel returns the item under p, counted from off, or -1.
func (m *menuMode) sel(t *Term, p image.Point) int {
	r := m.textr
	r.Max.X = m.rect.Max.X
	if !m.scrolling {
		r.Min.X = m.rect.Min.X
	}
	if !p.In(r) {
		return -1
	}
	return (p.Y - r.Min.Y) / (t.m.LineHeight() + t.met.MenuSpacing)
}

func (m *menuMode) setIndex(idx int) {
	n := len(m.items)
	if n == 0 {
		m.hi = -1
		return
	}
	idx = min(max(idx, 0), n-1)
	if m.scrolling {
		if idx < m.off {
			m.off = idx
		} else if idx >= m.off+m.nshown {
			m.off = idx - m.nshown + 1
		}
		m.off = min(max(m.off, 0), n-m.nshown)
	}
	m.hi = idx - m.off
}

func (m *menuMode) step(delta int) {
	n := len(m.items)
	if n == 0 {
		return
	}
	cur := 0
	if m.hi >= 0 {
		cur = m.off + m.hi
	}
	m.setIndex((cur + delta%n + n) % n)
}

func (m *menuMode) mouse(t *Term) {
	if m.but == 0 {
		if t.buttons == 0 {
			if sel := m.sel(t, t.pt); sel >= 0 {
				m.hi = sel
			}
			return
		}
		if t.buttons == keys.B1 && m.scrolling && t.pt.In(m.scrollr) && m.scrollr.Dy() > 0 {
			nitem := len(m.items)
			noff := (t.pt.Y - m.scrollr.Min.Y) * nitem / m.scrollr.Dy()
			m.off = min(max(noff-m.nshown/2, 0), nitem-m.nshown)
			return
		}
		t.mode = nil
		t.menu = nil
		t.waitUp()
		hit := -1
		if t.buttons == keys.B1 {
			if sel := m.sel(t, t.pt); sel >= 0 {
				*m.lasthit = sel + m.off
				hit = *m.lasthit
			}
		}
		m.done(hit, false)
		return
	}
	if t.buttons&m.but == 0 {
		t.mode = nil
		t.menu = nil
		hit := -1
		if m.hi >= 0 {
			*m.lasthit = m.hi + m.off
			hit = *m.lasthit
		}
		m.done(hit, false)
		return
	}
	if m.waitMove {
		if t.pt == m.origin {
			return
		}
		m.waitMove = false
	}
	m.hi = m.sel(t, t.pt)
	if m.hi < 0 && m.scrolling && t.pt.In(m.scrollr) {
		nitem := len(m.items)
		noff := (t.pt.Y - m.scrollr.Min.Y) * nitem / m.scrollr.Dy()
		m.off = min(max(noff-m.nshown/2, 0), nitem-m.nshown)
	}
}

func (m *menuMode) wantsKey(k keys.Key) bool {
	if m.but != 0 {
		return k == keys.Key{Name: "Escape"}
	}
	return true
}

func (m *menuMode) key(t *Term, k keys.Key) {
	if k == (keys.Key{Name: "Escape"}) {
		t.mode = nil
		t.menu = nil
		if m.but != 0 {
			t.waitUp()
		}
		m.done(-1, m.but == 0)
		return
	}
	if m.but != 0 {
		return
	}
	cur := 0
	if m.hi >= 0 {
		cur = m.off + m.hi
	}
	switch {
	case k == (keys.Key{Name: "Up"}), k == (keys.Key{Mods: keys.Ctrl, Name: "P"}), k == (keys.Key{Mods: keys.Shift, Name: "Tab"}):
		m.step(-1)
	case k == (keys.Key{Name: "Down"}), k == (keys.Key{Mods: keys.Ctrl, Name: "N"}), k == (keys.Key{Name: "Tab"}):
		m.step(1)
	case k == (keys.Key{Name: "PageUp"}):
		m.setIndex(cur - max(m.nshown-1, 1))
	case k == (keys.Key{Name: "PageDown"}):
		m.setIndex(cur + max(m.nshown-1, 1))
	case k == (keys.Key{Name: "Home"}):
		m.setIndex(0)
	case k == (keys.Key{Name: "End"}):
		m.setIndex(len(m.items) - 1)
	case k == (keys.Key{Name: "Return"}), k == (keys.Key{Mods: keys.Ctrl, Name: "J"}), k == (keys.Key{Name: "Space"}):
		t.mode = nil
		t.menu = nil
		hit := -1
		if m.hi >= 0 && m.hi+m.off < len(m.items) {
			*m.lasthit = m.hi + m.off
			hit = *m.lasthit
		}
		m.done(hit, true)
	}
}

func (m *menuMode) typeText(t *Term, s string) {
	if m.but != 0 {
		return
	}
	if s == "\n" || s == "\r" || s == " " {
		m.key(t, keys.Key{Name: "Return"})
	}
}

// A sweepMode has the user sweep out a rectangle with button 3, or adjust one
// from the keyboard with arrow keys and layout presets.
type sweepMode struct {
	phase    int // 0: wait for the buttons to come up; 1: wait for button 3; 2: sweeping
	start    image.Point
	r        image.Rectangle
	initRect image.Rectangle
	isCmd    bool // resizing or cloning the command window
	kbd      bool // keyboard sweep box is active
	done     func(r image.Rectangle, ok bool)
}

// clampSweepRect constrains r inside t.screen and at least MinWidth x MinHeight
// (or t.screen's size if smaller).
func (t *Term) clampSweepRect(r image.Rectangle) image.Rectangle {
	sr := t.screen
	if sr.Empty() {
		return image.Rectangle{}
	}
	r = r.Canon()
	minW := min(t.met.MinWidth, sr.Dx())
	minH := min(t.met.MinHeight, sr.Dy())
	w := min(max(r.Dx(), minW), sr.Dx())
	h := min(max(r.Dy(), minH), sr.Dy())
	x0 := min(max(r.Min.X, sr.Min.X), sr.Max.X-w)
	y0 := min(max(r.Min.Y, sr.Min.Y), sr.Max.Y-h)
	return image.Rect(x0, y0, x0+w, y0+h)
}

// startsweep has the user sweep a rectangle for a window and calls done with
// it.  ok is false if the sweep was abandoned or the rectangle is too small.
// When kbd is true, the sweep box appears immediately at initRect (or the
// default placement below the command window) ready for keyboard adjustment.
func (t *Term) startsweep(initRect image.Rectangle, isCmd, kbd bool, done func(r image.Rectangle, ok bool)) {
	t.dismissPopup()
	if initRect.Empty() {
		if r, ok := t.placerect(); ok {
			initRect = r
		} else {
			initRect = t.screen
		}
	}
	initRect = t.clampSweepRect(initRect)
	s := &sweepMode{initRect: initRect, isCmd: isCmd, done: done}
	if kbd {
		s.phase = 2
		s.kbd = true
		s.r = initRect
	} else if t.buttons == 0 {
		s.phase = 1
	}
	t.untilUp = false
	t.setcursor(CursorSweep)
	t.mode = s
	t.sweep = s
}

func (s *sweepMode) mouse(t *Term) {
	const others = keys.B1 | keys.B2
	if s.kbd {
		switch {
		case t.buttons&others != 0:
			s.finish(t, false, false)
		case t.buttons&keys.B3 != 0:
			s.kbd = false
			s.start = t.pt
			s.r = image.Rectangle{Min: t.pt, Max: t.pt}
			s.phase = 2
		}
		return
	}
	switch s.phase {
	case 0:
		if t.buttons == 0 {
			s.phase = 1
		}
	case 1:
		switch {
		case t.buttons&others != 0:
			s.finish(t, false, true)
		case t.buttons&keys.B3 != 0:
			s.start = t.pt
			s.r = image.Rectangle{Min: t.pt, Max: t.pt}
			s.phase = 2
		}
	case 2:
		if t.buttons == keys.B3 {
			s.r = image.Rectangle{Min: s.start, Max: t.pt}.Canon()
			return
		}
		s.finish(t, t.buttons&others == 0, true)
	}
}

func (s *sweepMode) finish(t *Term, ok, mouseSweep bool) {
	t.mode = nil
	t.sweep = nil
	t.setcursor(t.cursor)
	t.waitUp()
	if !ok {
		s.done(image.Rectangle{}, false)
		return
	}
	s.done(t.defaultRect(s.r, mouseSweep))
}

func (s *sweepMode) wantsKey(k keys.Key) bool {
	if s.kbd {
		return true
	}
	switch k.Name {
	case "Escape", "Return", "Space", "Up", "Down", "Left", "Right":
		return true
	case "J":
		return k.Mods == keys.Ctrl
	case "F", "M", "L", "R", "T", "B":
		return k.Mods == 0
	}
	return false
}

func (s *sweepMode) key(t *Term, k keys.Key) {
	if k == (keys.Key{Name: "Escape"}) {
		s.finish(t, false, false)
		return
	}
	if !s.kbd {
		s.kbd = true
		s.phase = 2
		s.r = s.initRect
	}
	if k == (keys.Key{Name: "Return"}) || k == (keys.Key{Mods: keys.Ctrl, Name: "J"}) || k == (keys.Key{Name: "Space"}) {
		s.finish(t, true, false)
		return
	}
	dx, dy := 0, 0
	switch k.Name {
	case "Left":
		dx = -1
	case "Right":
		dx = 1
	case "Up":
		dy = -1
	case "Down":
		dy = 1
	}
	if dx != 0 || dy != 0 {
		sx := max(t.m.Advance(zeroCluster), 1)
		sy := max(t.m.LineHeight(), 1)
		if k.Mods&keys.Ctrl != 0 {
			sx *= 5
			sy *= 5
		}
		sr := t.screen
		minW := min(t.met.MinWidth, sr.Dx())
		minH := min(t.met.MinHeight, sr.Dy())
		switch {
		case k.Mods&keys.Shift != 0:
			// Move the whole rectangle, preserving its size.
			w, h := s.r.Dx(), s.r.Dy()
			x0 := min(max(s.r.Min.X+dx*sx, sr.Min.X), sr.Max.X-w)
			y0 := min(max(s.r.Min.Y+dy*sy, sr.Min.Y), sr.Max.Y-h)
			s.r = image.Rect(x0, y0, x0+w, y0+h)
		case k.Mods&keys.Alt != 0:
			// Adjust the top-left corner.
			x0 := min(max(s.r.Min.X+dx*sx, sr.Min.X), s.r.Max.X-minW)
			y0 := min(max(s.r.Min.Y+dy*sy, sr.Min.Y), s.r.Max.Y-minH)
			s.r.Min = image.Pt(x0, y0)
		default:
			// Adjust the bottom-right corner.
			x1 := min(max(s.r.Max.X+dx*sx, s.r.Min.X+minW), sr.Max.X)
			y1 := min(max(s.r.Max.Y+dy*sy, s.r.Min.Y+minH), sr.Max.Y)
			s.r.Max = image.Pt(x1, y1)
		}
		return
	}
	if k.Mods == 0 {
		s.applyPreset(t, k.Name)
	}
}

func (s *sweepMode) applyPreset(t *Term, name string) {
	ws := t.screen
	if !s.isCmd {
		if r, ok := t.placerect(); ok {
			ws = r
		}
	}
	switch name {
	case "F":
		s.r = t.clampSweepRect(t.screen)
	case "M":
		s.r = t.clampSweepRect(ws)
	case "L":
		s.r = t.clampSweepRect(image.Rect(ws.Min.X, ws.Min.Y, ws.Min.X+ws.Dx()/2, ws.Max.Y))
	case "R":
		s.r = t.clampSweepRect(image.Rect(ws.Min.X+ws.Dx()/2, ws.Min.Y, ws.Max.X, ws.Max.Y))
	case "T":
		if s.isCmd {
			h := max(t.screen.Dy()/5, t.met.MinHeight)
			s.r = t.clampSweepRect(image.Rect(t.screen.Min.X, t.screen.Min.Y, t.screen.Max.X, t.screen.Min.Y+h))
		} else {
			s.r = t.clampSweepRect(image.Rect(ws.Min.X, ws.Min.Y, ws.Max.X, ws.Min.Y+ws.Dy()/2))
		}
	case "B":
		if s.isCmd {
			h := max(t.screen.Dy()/5, t.met.MinHeight)
			s.r = t.clampSweepRect(image.Rect(t.screen.Min.X, t.screen.Max.Y-h, t.screen.Max.X, t.screen.Max.Y))
		} else {
			s.r = t.clampSweepRect(image.Rect(ws.Min.X, ws.Min.Y+ws.Dy()/2, ws.Max.X, ws.Max.Y))
		}
	}
}

func (s *sweepMode) typeText(t *Term, text string) {
	for _, r := range text {
		switch r {
		case '\n', '\r', ' ':
			s.key(t, keys.Key{Name: "Return"})
			return
		default:
			u := strings.ToUpper(string(r))
			switch u {
			case "F", "M", "L", "R", "T", "B":
				s.key(t, keys.Key{Name: u})
			}
		}
	}
}

// A pickMode has the user point at a window with button 3, or cycle windows
// from the keyboard with Tab/arrows and confirm with Return.
type pickMode struct {
	candidate     *Flayer
	showCandidate bool
	done          func(l *Flayer, kbd bool)
}

// pick has the user choose a window and calls done with it.  If the user
// presses another button, points at no window, or presses Escape, nothing
// happens.
func (t *Term) pick(kbd bool, done func(l *Flayer, kbd bool)) {
	t.dismissPopup()
	t.untilUp = false
	cand := t.which
	if cand == nil || !cand.open {
		cand = t.flfront()
	}
	t.setcursor(CursorPick)
	t.mode = &pickMode{candidate: cand, showCandidate: kbd, done: done}
}

func (p *pickMode) mouse(t *Term) {
	if t.buttons == 0 {
		return
	}
	t.mode = nil
	t.setcursor(t.cursor)
	t.waitUp()
	if t.buttons&keys.B3 == 0 {
		return
	}
	if l := t.flwhich(t.pt); l != nil {
		p.done(l, false)
	}
}

func (p *pickMode) wantsKey(k keys.Key) bool {
	if p.showCandidate {
		return true
	}
	switch k.Name {
	case "Escape", "Return", "Space", "Tab", "Up", "Down", "Left", "Right":
		return true
	case "N", "P", "J":
		return k.Mods == keys.Ctrl
	}
	return false
}

func (p *pickMode) step(t *Term, delta int) {
	p.showCandidate = true
	wins := t.openWindows()
	if len(wins) == 0 {
		p.candidate = nil
		return
	}
	idx := slices.Index(wins, p.candidate)
	if idx < 0 {
		idx = 0
	} else {
		idx = (idx + delta%len(wins) + len(wins)) % len(wins)
	}
	p.candidate = wins[idx]
}

func (p *pickMode) key(t *Term, k keys.Key) {
	switch {
	case k == (keys.Key{Name: "Escape"}):
		t.mode = nil
		t.setcursor(t.cursor)
	case k == (keys.Key{Name: "Tab"}), k == (keys.Key{Name: "Down"}), k == (keys.Key{Name: "Right"}), k == (keys.Key{Mods: keys.Ctrl, Name: "N"}):
		p.step(t, 1)
	case k == (keys.Key{Mods: keys.Shift, Name: "Tab"}), k == (keys.Key{Name: "Up"}), k == (keys.Key{Name: "Left"}), k == (keys.Key{Mods: keys.Ctrl, Name: "P"}):
		p.step(t, -1)
	case k == (keys.Key{Name: "Return"}), k == (keys.Key{Mods: keys.Ctrl, Name: "J"}), k == (keys.Key{Name: "Space"}):
		l := p.candidate
		if l == nil || !l.open {
			l = t.flfront()
		}
		t.mode = nil
		t.setcursor(t.cursor)
		if l != nil && l.open {
			p.done(l, true)
		}
	}
}

func (p *pickMode) typeText(t *Term, s string) {
	if !p.showCandidate {
		return
	}
	if s == "\n" || s == "\r" || s == " " {
		p.key(t, keys.Key{Name: "Return"})
	}
}
