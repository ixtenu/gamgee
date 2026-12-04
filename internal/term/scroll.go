package term

import (
	"image"

	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/proto"
)

// scrpos returns the part of scroll bar r that stands for the text from p0
// to p1 out of tot. minh is the least height it may have.
func scrpos(r image.Rectangle, p0, p1, tot, minh int) image.Rectangle {
	q := r
	h := q.Max.Y - q.Min.Y
	if tot == 0 {
		return q
	}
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
	return q
}

// thumb returns where the scroll bar of l stands.
func (t *Term) thumb(l *Flayer) image.Rectangle {
	return scrpos(l.scroll, l.origin, l.origin+l.f.NumChars, t.scrtotal(l), t.met.MinThumb)
}

// A scrollMode is a button held in a scroll bar. The bar follows the pointer
// to show where the text would go, and the text moves when the button is
// released.
type scrollMode struct {
	l      *Flayer
	but    int // 1, 2 or 3
	in     bool
	scr    image.Rectangle // the thumb when the button went down
	y, my  int
	tot    int
	minthm int
}

func (t *Term) scroll(l *Flayer, but int) {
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
	// samterm holds the pointer inside the bar by moving it. A front end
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
		s.y = min(s.my, sc.Max.Y-s.minthm)
	case 3:
		p0 := l.origin + l.f.CharOf(image.Pt(sc.Max.X, s.my))
		s.y = scrpos(sc, p0, p0+l.f.NumChars, s.tot, s.minthm).Min.Y
	}
	l.mark = s.scr.Add(image.Pt(0, s.y-s.scr.Min.Y))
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
// where the button went down to the pointer.
type selectMode struct {
	l      *Flayer
	b      int // the buttons held when it began
	anchor int // offset in the frame of where it began
}

func (t *Term) flselect(l *Flayer) {
	if l.visible != visAll {
		t.flupfront(l)
	}
	s := &selectMode{l: l, b: t.buttons, anchor: l.f.CharOf(t.pt)}
	l.f.P0, l.f.P1 = s.anchor, s.anchor
	t.mode = s
}

func (s *selectMode) mouse(t *Term) {
	l := s.l
	f := &l.f
	if t.buttons == s.b {
		q := f.CharOf(t.pt)
		f.P0, f.P1 = min(s.anchor, q), max(s.anchor, q)
		return
	}
	t.mode = nil
	dclick := false
	if f.P0 == f.P1 {
		if l.click != 0 && t.msec-l.click < clicktime && f.P0+l.origin == l.p0 {
			dclick = true
			l.click = 0
		} else {
			l.click = t.msec
		}
	} else {
		l.click = 0
	}
	l.p0 = f.P0 + l.origin
	l.p1 = f.P1 + l.origin
	l.goalat = -1
	tx := l.text
	if dclick {
		t.outTsl(proto.Tdclick, tx.tag, l.p0)
		tx.lock++
	} else if tx != &t.cmd {
		t.outcmd()
	}
	if t.buttons&^keys.B1 != 0 {
		// Another button joined button 1 without making a chord. Let it go
		// before it is taken for a press of its own.
		t.waitUp()
	}
}
