package term

import (
	"image"
	"slices"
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
	nmenu2  = mSearch // items before the search pattern, which may be absent
	mSend   = mSearch // in the command window the last item is send
	nmenu2c = mSearch + 1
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

func (t *Term) menu2hit() {
	tx := t.which.text
	w := t.windex(tx, t.which)
	var items []string
	lasthit := &t.lasthit2
	if tx == &t.cmd {
		items = t.genmenu2c()
		lasthit = &t.lasthit2c
	} else {
		items = t.genmenu2()
	}
	t.startmenu(keys.B2, items, lasthit, func(m int) {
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
		case mSearch: // mSend in the command window
			t.outcmd()
			if tx == &t.cmd {
				t.outTsll(proto.Tsend, 0, t.which.p0, t.which.p1)
			} else {
				t.outT0(proto.Tsearch)
			}
			t.setlock()
		}
	})
}

func (t *Term) menu3hit() {
	t.mw = -1
	t.startmenu(keys.B3, t.genmenu3(), &t.lasthit3, func(m int) {
		switch {
		case m < 0:
			// nothing

		case m == mNew:
			if t.hostlock == 0 {
				t.sweeptext(true, 0)
			}

		case m == mZerox || m == mResize:
			if t.hostlock == 0 {
				t.pick(func(l *Flayer) {
					if !t.bound(l) {
						return
					}
					t.startsweep(func(r image.Rectangle, ok bool) {
						if ok && l.open && t.bound(l) {
							t.duplicate(l, r, m == mResize)
						}
					})
				})
			}

		case m == mClose:
			if t.hostlock == 0 {
				t.pick(func(l *Flayer) {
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
				t.pick(func(l *Flayer) {
					if t.hostlock != 0 || l.text == &t.cmd || !t.bound(l) {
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
				t.sweeptext(false, t.tag[m-nmenu3])
			}
		}
	})
}

// sweeptext has the user sweep a window and opens a file in it: a new file, or
// the one with the given tag.
func (t *Term) sweeptext(isnew bool, tag int) {
	t.startsweep(func(r image.Rectangle, ok bool) {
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
	t.lasthit3 = n + nmenu3
}

func (t *Term) menudel(n int) {
	if n >= len(t.text) || t.text[n] != nil {
		panic("menudel")
	}
	t.name = slices.Delete(t.name, n, n+1)
	t.text = slices.Delete(t.text, n, n+1)
	t.tag = slices.Delete(t.tag, n, n+1)
}

func (t *Term) setpat(s string) {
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

// A menuMode is a menu on the screen, which stays for as long as the button
// that raised it is held.
type menuMode struct {
	but       int // the button holding the menu up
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
	done      func(hit int)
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

// startmenu raises a menu under the pointer, with the item last chosen from it
// under the pointer if the screen allows.  If shifting the menu to fit moves
// that item away from the pointer, no item starts selected until the pointer
// moves.  done is called with the index of the chosen item, or -1, when the
// button is released.
func (t *Term) startmenu(but int, items []string, lasthit *int, done func(int)) {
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
	r := image.Rect(0, 0, wid, m.nshown*ih).Inset(-t.met.MenuMargin)
	r = r.Sub(image.Pt(wid/2, m.hi*ih+t.m.LineHeight()/2))
	r = r.Add(t.pt)
	var d image.Point
	if r.Max.X > t.screen.Max.X {
		d.X = t.screen.Max.X - r.Max.X
	}
	if r.Max.Y > t.screen.Max.Y {
		d.Y = t.screen.Max.Y - r.Max.Y
	}
	if r.Min.X < t.screen.Min.X {
		d.X = t.screen.Min.X - r.Min.X
	}
	if r.Min.Y < t.screen.Min.Y {
		d.Y = t.screen.Min.Y - r.Min.Y
	}
	m.rect = r.Add(d)
	m.textr.Max.X = m.rect.Max.X - t.met.MenuMargin
	m.textr.Min.X = m.textr.Max.X - maxwid
	m.textr.Min.Y = m.rect.Min.Y + t.met.MenuMargin
	m.textr.Max.Y = m.textr.Min.Y + m.nshown*ih
	if m.scrolling {
		m.scrollr = m.rect.Inset(t.met.MenuBorder)
		m.scrollr.Max.X = m.scrollr.Min.X + t.met.MenuScrollWidth
	}
	if m.sel(t, t.pt) != m.hi {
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

func (m *menuMode) mouse(t *Term) {
	if t.buttons&m.but == 0 {
		t.mode = nil
		t.menu = nil
		hit := -1
		if m.hi >= 0 {
			*m.lasthit = m.hi + m.off
			hit = *m.lasthit
		}
		m.done(hit)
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

// A sweepMode has the user sweep out a rectangle with button 3.
type sweepMode struct {
	phase int // 0: wait for the buttons to come up; 1: wait for button 3; 2: sweeping
	start image.Point
	r     image.Rectangle
	done  func(r image.Rectangle, ok bool)
}

// startsweep has the user sweep a rectangle for a window and calls done with
// it.  ok is false if the sweep was abandoned or the rectangle is too small.
func (t *Term) startsweep(done func(r image.Rectangle, ok bool)) {
	t.dismissPopup()
	s := &sweepMode{done: done}
	if t.buttons == 0 {
		s.phase = 1
	}
	t.untilUp = false
	t.setcursor(CursorSweep)
	t.mode = s
	t.sweep = s
}

func (s *sweepMode) mouse(t *Term) {
	const others = keys.B1 | keys.B2
	switch s.phase {
	case 0:
		if t.buttons == 0 {
			s.phase = 1
		}
	case 1:
		switch {
		case t.buttons&others != 0:
			s.finish(t, false)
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
		s.finish(t, t.buttons&others == 0)
	}
}

func (s *sweepMode) finish(t *Term, swept bool) {
	t.mode = nil
	t.sweep = nil
	t.setcursor(t.cursor)
	t.waitUp()
	if !swept {
		s.done(image.Rectangle{}, false)
		return
	}
	s.done(t.defaultRect(s.r, true))
}

// A pickMode has the user point at a window with button 3.
type pickMode struct {
	done func(l *Flayer)
}

// pick has the user choose a window and calls done with it.  If the user
// presses another button, or points at no window, nothing happens.
func (t *Term) pick(done func(l *Flayer)) {
	t.dismissPopup()
	t.untilUp = false
	t.setcursor(CursorPick)
	t.mode = &pickMode{done: done}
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
		p.done(l)
	}
}
