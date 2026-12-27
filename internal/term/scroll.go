package term

import (
	"image"
	"time"

	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/proto"
)

// scrpos returns the part of scroll bar r that stands for the text from p0 to
// p1 out of tot.  minh is the least height it may have.
func scrpos(r image.Rectangle, p0, p1, tot, minh int) image.Rectangle {
	q := r
	h := max(q.Max.Y-q.Min.Y, 0)
	if tot == 0 || h == 0 {
		return q
	}
	minh = min(minh, h)
	if tot > 1024*1024 {
		tot >>= 10
		p0 >>= 10
		p1 >>= 10
	}
	if p0 > 0 {
		q.Min.Y += h * p0 / tot
	}
	if p1 < tot {
		q.Max.Y -= h * (tot - p1) / tot
	}
	if q.Max.Y < q.Min.Y+minh {
		if q.Min.Y+minh <= r.Max.Y {
			q.Max.Y = q.Min.Y + minh
		} else {
			q.Min.Y = q.Max.Y - minh
		}
	}
	return q.Intersect(r)
}

// thumb returns where the scroll bar of l stands.
func (t *Term) thumb(l *Flayer) image.Rectangle {
	return scrpos(l.scroll, l.origin, l.origin+l.f.NumChars, t.scrtotal(l), t.met.MinThumb)
}

// A scrollMode is a button held in a scroll bar.  The bar follows the pointer
// to show where the text would go, and the text moves when the button is
// released.
type scrollMode struct {
	l      *Flayer
	but    int // 1, 2, or 3
	in     bool
	scr    image.Rectangle // the thumb when the button went down
	y, my  int
	tot    int
	minthm int
}

func (t *Term) scroll(l *Flayer, but int) {
	t.dismissPopup()
	s := &scrollMode{l: l, but: but, tot: t.scrtotal(l), minthm: t.met.MinThumb}
	s.scr = t.thumb(l)
	s.y = s.scr.Min.Y
	s.my = t.pt.Y
	l.mark = s.scr
	t.mode = s
	s.track(t)
}

func (s *scrollMode) track(t *Term) {
	l := s.l
	sc := l.scroll
	x := sc.Min.X + t.met.ScrollWidth/2
	// samterm holds the pointer inside the bar by moving it.  A front end
	// cannot be relied on to do that, so the pointer may stray a few bar
	// widths to either side instead; further away abandons the scroll.
	s.in = abs(x-t.pt.X) <= 3*t.met.ScrollWidth+t.met.ScrollWidth/2
	l.marked = s.in
	if !s.in {
		return
	}
	s.my = min(max(t.pt.Y, sc.Min.Y), sc.Max.Y)
	switch s.but {
	case 1:
		p0 := l.origin - l.f.CharOf(image.Pt(sc.Max.X, s.my))
		s.y = scrpos(sc, p0, p0+l.f.NumChars, s.tot, s.minthm).Min.Y
	case 2:
		s.y = max(min(s.my, sc.Max.Y-s.minthm), sc.Min.Y)
	case 3:
		p0 := l.origin + l.f.CharOf(image.Pt(sc.Max.X, s.my))
		s.y = scrpos(sc, p0, p0+l.f.NumChars, s.tot, s.minthm).Min.Y
	}
	l.mark = s.scr.Add(image.Pt(0, s.y-s.scr.Min.Y)).Intersect(sc)
}

func (s *scrollMode) mouse(t *Term) {
	if t.buttons&(1<<(s.but-1)) != 0 {
		s.track(t)
		return
	}
	l := s.l
	t.mode = nil
	l.marked = false
	if !s.in {
		return
	}
	sc := l.scroll
	h := sc.Dy()
	p0 := 0
	switch s.but {
	case 1:
		p0 = (s.my-sc.Min.Y)/t.m.LineHeight() + 1
	case 2:
		if h <= 0 {
			return
		}
		if s.tot > 1024*1024 {
			p0 = ((s.tot >> 10) * (s.y - sc.Min.Y) / h) << 10
		} else {
			p0 = s.tot * (s.y - sc.Min.Y) / h
		}
	case 3:
		p0 = min(l.origin+l.f.CharOf(image.Pt(sc.Max.X, s.my)), s.tot)
	}
	t.scrorigin(l, s.but, p0)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// A selectMode is button 1 held in a window's text: the selection runs from
// where the button went down to the pointer.  It is kept in the window's p0 and
// p1 as it grows, so that it survives the window scrolling.
//
// On the second press of a double click, Tdclick is sent immediately so the
// host highlights the word, line, or bracketed span while button 1 is still
// held (as in acme), letting 1-1-2 and 1-1-3 chords act on a visible selection.
// As long as the pointer stays within Metrics.Click of where button 1 went
// down, the double-click highlight stands; moving farther abandons it and
// sweeps from the click offset instead.
//
// While the pointer is above or below the text, the window scrolls toward it a
// step at a time, as in acme, so that a selection can take in more than the
// window shows.  The first step is taken when the pointer leaves the text and
// one more at each Tick after; the further away the pointer, the more lines a
// step scrolls.  A step waits for the host to send the text that the last one
// brought into view, which is why the terminal reads from the host during a
// selection and during no other gesture.
type selectMode struct {
	l      *Flayer
	b      int         // the buttons held when it began
	back   bool        // the pointer is before where it began, which is l.p1 rather than l.p0
	p0     int         // the selection's start before it began, for telling a double click
	click  uint32      // l.click before it began
	due    bool        // a step of scrolling may be taken
	dclick bool        // holding a double-click selection sent eagerly on press
	eager  bool        // Tdclick was already sent on press for this gesture
	down   image.Point // where button 1 went down
	anchor int         // offset where button 1 went down
}

func (t *Term) flselect(l *Flayer) {
	t.dismissPopup()
	if l.visible != visAll {
		t.flupfront(l)
	}
	s := &selectMode{l: l, b: t.buttons, p0: l.p0, click: l.click, due: true, down: t.pt}
	q := l.origin + l.f.CharOf(t.pt)
	s.anchor = q
	tx := l.text
	dclick := t.buttons == keys.B1 && l.p0 == l.p1 &&
		l.click != 0 && t.msec-l.click < t.clicktime && q == l.p0
	l.p0, l.p1 = q, q
	l.selback = false
	l.cleargoal()
	clearLineNavs(tx, l)
	l.f.P0, l.f.P1, _ = flfp0p1(l)
	if dclick && t.hostlock == 0 && tx.lock == 0 && t.bound(l) {
		l.click = 0
		s.click = 0
		s.dclick = true
		s.eager = true
		tx.dclick = dclickActive
		t.outTsl(proto.Tdclick, tx.tag, q)
		tx.lock++
	}
	t.mode = s
}

func (s *selectMode) mouse(t *Term) {
	l := s.l
	if t.buttons == s.b {
		if s.dclick {
			if abs(t.pt.X-s.down.X) <= t.met.Click && abs(t.pt.Y-s.down.Y) <= t.met.Click {
				return
			}
			// Moved past click slop: abandon the double-click
			// selection and sweep from where button 1 went down.
			s.dclick = false
			if l.text.dclick == dclickActive {
				l.text.dclick = dclickCanceled
			}
			a := min(s.anchor, l.text.rasp.nrunes)
			l.p0, l.p1 = a, a
			s.back = false
		}
		s.follow(t)
		return
	}
	t.mode = nil
	if s.dclick {
		// Double click was sent on press and kept (button 1 released,
		// or a chord button pressed).
		l.click = 0
		l.selback = false
		l.cleargoal()
		if t.buttons&^keys.B1 != 0 {
			t.waitUp()
		}
		return
	}
	dclick := false
	if l.p0 == l.p1 {
		if !s.eager && s.click != 0 && t.msec-s.click < t.clicktime && l.p0 == s.p0 {
			dclick = true
			l.click = 0
		} else {
			l.click = t.msec
		}
	} else {
		l.click = 0
	}
	l.selback = s.back && l.p0 != l.p1
	l.cleargoal()
	tx := l.text
	if dclick {
		if t.bound(l) {
			t.outTsl(proto.Tdclick, tx.tag, l.p0)
			tx.lock++
		}
	} else if tx != &t.cmd {
		t.outcmd()
	}
	if t.buttons&^keys.B1 != 0 {
		// Another button joined button 1 without making a chord.  Let
		// it go before it is taken for a press of its own.
		t.waitUp()
	}
}

// follow scrolls the window if a step is due, and runs the selection to the
// pointer.
func (s *selectMode) follow(t *Term) {
	l := s.l
	if !t.flprepare(l) {
		return
	}
	s.step(t)
	a := cond(s.back, l.p1, l.p0)
	q := l.origin + l.f.CharOf(t.pt)
	s.back = q < a
	l.p0, l.p1 = min(a, q), max(a, q)
	l.f.P0, l.f.P1, _ = flfp0p1(l)
}

// toward returns which way the window would scroll to bring the text nearer the
// pointer: up (-1) if the pointer is above the text and the window does not
// show the start of the file, down (1) if it is below and the window does not
// show the end, and otherwise 0.  As in acme, the window stops scrolling down
// once the end of the file is in view, rather than going on until the last line
// is at the top.
func (s *selectMode) toward(t *Term) int {
	l := s.l
	switch {
	case t.pt.Y < l.f.R.Min.Y && l.origin > 0:
		return -1
	case t.pt.Y >= l.f.R.Max.Y && l.origin+l.f.NumChars < l.text.rasp.nrunes:
		return 1
	}
	return 0
}

// step scrolls the window toward the pointer, if a step is due and the host has
// sent what the last one asked for.  It scrolls a line for each line's height
// the pointer is beyond the text, and one more, but never more than the window
// holds, so that every line passes through view.
func (s *selectMode) step(t *Term) {
	l := s.l
	dir := s.toward(t)
	if dir == 0 || !s.due || l.scrolling || l.text.lock != 0 {
		return
	}
	s.due = false
	r := l.f.R
	beyond := t.pt.Y - r.Max.Y // the first row below the text is 0
	if dir < 0 {
		beyond = r.Min.Y - 1 - t.pt.Y // and the last row above it
	}
	n := min(beyond/t.m.LineHeight()+1, max(l.f.MaxLines, 1))
	t.scrollby(l, dir*n)
}

// TickInterval is how often a front end calls Tick while Ticking reports true.
const TickInterval = 100 * time.Millisecond

// Ticking reports whether something on the screen moves as time passes, with
// the mouse still, so that the front end should call Tick every TickInterval
// until it reports false.  That is so while button 1 sweeps text with the
// pointer above or below the window, which then scrolls toward it.
func (t *Term) Ticking() bool {
	s, ok := t.mode.(*selectMode)
	return ok && !s.dclick && s.toward(t) != 0
}

// Tick tells the terminal that TickInterval has passed since Ticking began to
// report true, or since the last Tick.
func (t *Term) Tick() {
	if s, ok := t.mode.(*selectMode); ok && !s.dclick {
		s.due = true
		s.follow(t)
	}
	t.pump()
}
