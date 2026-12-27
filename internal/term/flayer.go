package term

import (
	"image"
	"slices"

	"github.com/ixtenu/gamgee/internal/frame"
)

// vis is how much of a window can be seen.
type vis int

const (
	visNone vis = iota
	visSome
	visAll
)

const defaultClickTime = 500 // milliseconds between the clicks of a double click

// A Flayer is one window on a Text: a frame of text with a scroll bar, stacked
// among the other windows.
type Flayer struct {
	f            frame.Frame
	origin       int  // offset in the file of the first rune in the frame
	p0, p1       int  // selection, as offsets in the file
	selback      bool // selection runs backward: anchor is p1, active end is p0
	click        uint32
	goal         int  // horizontal offset Up and Down aim for while the active end is at goalat
	goalat       int  // where Up or Down last left the active end, or -1
	goalpend     bool // Down stopped at unloaded text; finish moving to goal once loaded
	goalextend   bool // the pending Down is extending a selection from its anchor
	open         bool
	text         *Text
	entire       image.Rectangle
	anchor       image.Rectangle // entire relative to anchorScreen when explicitly placed
	anchorScreen image.Point     // screen size when anchor was recorded
	scroll       image.Rectangle

	color int // counts up as windows are made; see Window.Color

	scrolling   bool // scrollby is waiting for the host
	scrollpend  int  // lines to scroll when it answers; negative is up
	centering   bool // hmoveto is refining l.origin for wrapped lines once loaded
	centerAt    int  // file offset being centered
	centerSteps int  // remaining visual-row adjustments before giving up
	jumpCheck   bool // hjumpto restored l.origin; center if jumpTarget does not fit
	jumpTarget  int  // file offset that must be visible after hjumpto
	follow      bool // shell window was at bottom before growth; scroll to bottom once loaded
	followAt    int  // tx.rasp.nrunes when the last follow Torigin was sent, or -1
	followSteps int  // remaining visual-row adjustments for wrapped trailing lines

	visible vis
	ready   bool            // the frame holds the text it should
	mark    image.Rectangle // where a scroll in progress would put the bar
	marked  bool
}

func (l *Flayer) cleargoal() {
	l.goalat = -1
	l.goalpend = false
	l.goalextend = false
}

func (l *Flayer) clearcenter() {
	l.centering = false
	l.centerAt = 0
	l.centerSteps = 0
}

func (l *Flayer) clearjump() {
	l.jumpCheck = false
	l.jumpTarget = 0
}

func (l *Flayer) clearfollow() {
	l.follow = false
	l.followAt = -1
	l.followSteps = 0
}

func (l *Flayer) startfollow() {
	l.follow = true
	l.followAt = -1
	l.followSteps = maxCenterSteps
}

// selanchor returns the fixed end of l's selection.
func (l *Flayer) selanchor() int {
	if l.selback {
		return l.p1
	}
	return l.p0
}

// selactive returns the moving end of l's selection.
func (l *Flayer) selactive() int {
	if l.selback {
		return l.p0
	}
	return l.p1
}

// cmdRect returns the default rectangle for the command window at the top of
// the screen: one fifth of the screen height, or enough for one text line plus
// borders when the screen is short.
func (t *Term) cmdRect() image.Rectangle {
	r := t.screen
	h := max(r.Dy()/5, 2*t.met.Margin+t.m.LineHeight())
	r.Max.Y = min(r.Min.Y+h, r.Max.Y)
	return r
}

func (t *Term) flnew(l *Flayer, tx *Text) {
	l.open = true
	l.text = tx
	if tx != &t.cmd {
		l.color = t.nextcolor
		t.nextcolor++
	}
	t.llinsert(l)
}

// flrect sets the rectangles of l for a window occupying r, and returns the
// rectangle for its text.
func (t *Term) flrect(l *Flayer, r image.Rectangle) image.Rectangle {
	r = r.Intersect(t.screen)
	l.entire = r
	inner := r.Inset(t.met.Margin)
	l.scroll = inner
	l.scroll.Max.X = min(l.scroll.Min.X+t.met.ScrollWidth, inner.Max.X)
	r = inner
	r.Min.X = l.scroll.Max.X + t.met.Gap
	if r.Max.X < r.Min.X {
		r.Max.X = r.Min.X
	}
	if r.Max.Y < r.Min.Y {
		r.Max.Y = r.Min.Y
	}
	return r
}

var (
	zeroCluster  = []rune{'0'}
	spaceCluster = []rune{' '}
)

// tabwidth returns the distance between tab stops in l.
func (t *Term) tabwidth(l *Flayer) int {
	return l.text.tab * t.m.Advance(zeroCluster)
}

func (t *Term) flinit(l *Flayer, r image.Rectangle) {
	t.lldelete(l)
	t.llinsert(l)
	l.visible = visAll
	l.ready = true
	l.origin = 0
	l.p0 = 0
	l.p1 = 0
	l.selback = false
	l.click = 0
	l.cleargoal()
	l.marked = false
	l.scrolling = false
	l.scrollpend = 0
	l.clearcenter()
	l.clearjump()
	l.clearfollow()
	l.f.Init(t.flrect(l, r), t.m, t.tabwidth(l))
	l.anchor = l.entire.Sub(t.screen.Min)
	l.anchorScreen = t.screen.Size()
	t.newvisibilities()
}

func (t *Term) flclose(l *Flayer) {
	if t.popup != nil && t.popup.l == l {
		t.dismissPopup()
	}
	clearLineNavs(l.text, l)
	l.f.Clear()
	t.lldelete(l)
	l.open = false
	l.ready = false
	l.clearcenter()
	l.clearjump()
	l.clearfollow()
	t.newvisibilities()
}

// flfront returns the window in front of all the others.
func (t *Term) flfront() *Flayer {
	if len(t.llist) > 0 {
		return t.llist[0]
	}
	return nil
}

// flwhich returns the frontmost window that contains p.
func (t *Term) flwhich(p image.Point) *Flayer {
	for _, l := range t.llist {
		if p.In(l.entire) {
			return l
		}
	}
	return nil
}

func (t *Term) flupfront(l *Flayer) {
	if t.popup != nil && t.popup.l != l {
		t.dismissPopup()
	}
	v := l.visible
	t.lldelete(l)
	t.llinsert(l)
	if v != visAll {
		t.newvisibilities()
	}
}

// newvisibilities works out again how much of each window can be seen.  A
// window that is hidden altogether gives up its text; one that comes back into
// view is filled again.
func (t *Term) newvisibilities() {
	for _, l := range slices.Clone(t.llist) {
		ov := l.visible
		l.visible = t.visibility(l)
		if l.visible == visNone {
			if ov != visNone {
				l.f.Clear()
				l.ready = false
			}
			continue
		}
		t.flprepare(l)
		if ov == visNone {
			t.flnewlyvisible(l)
		}
	}
	if t.popup != nil && t.popup.l.visible == visNone {
		t.dismissPopup()
	}
}

func (t *Term) llinsert(l *Flayer) {
	t.llist = slices.Insert(t.llist, 0, l)
}

func (t *Term) lldelete(l *Flayer) {
	i := slices.Index(t.llist, l)
	if i < 0 {
		panic("lldelete")
	}
	t.llist = slices.Delete(t.llist, i, i+1)
}

func (t *Term) flinsert(l *Flayer, sp []rune, p0 int) {
	if t.flprepare(l) {
		l.f.Insert(sp, p0-l.origin)
	}
}

func (t *Term) fldelete(l *Flayer, p0, p1 int) {
	if t.flprepare(l) {
		l.f.Delete(p0-l.origin, p1-l.origin)
	}
}

// flsetselect sets the selection of l and shows it in the frame.
func (t *Term) flsetselect(l *Flayer, p0, p1 int) {
	clearLineNavs(l.text, l)
	l.click = 0
	l.selback = false
	l.cleargoal()
	l.p0 = p0
	l.p1 = p1
	if l.visible == visNone || !t.flprepare(l) {
		return
	}
	l.f.P0, l.f.P1, _ = flfp0p1(l)
}

// flfp0p1 converts the selection of l to offsets in its frame.  ticked reports
// whether the selection is empty and in view, so that it shows as a tick.
func flfp0p1(l *Flayer) (pp0, pp1 int, ticked bool) {
	p0 := l.p0 - l.origin
	p1 := l.p1 - l.origin
	ticked = p0 == p1
	if p0 < 0 {
		ticked = false
		p0 = 0
	}
	if p1 < 0 {
		p1 = 0
	}
	if p0 > l.f.NumChars {
		p0 = l.f.NumChars
	}
	if p1 > l.f.NumChars {
		ticked = false
		p1 = l.f.NumChars
	}
	return p0, p1, ticked
}

func scaleCoord(v, old, new int) int {
	if v >= 0 {
		return (v*new + old/2) / old
	}
	return (v*new - old/2) / old
}

func rscale(r image.Rectangle, old, new image.Point) image.Rectangle {
	r.Min.X = scaleCoord(r.Min.X, old.X, new.X)
	r.Min.Y = scaleCoord(r.Min.Y, old.Y, new.Y)
	r.Max.X = scaleCoord(r.Max.X, old.X, new.X)
	r.Max.Y = scaleCoord(r.Max.Y, old.Y, new.Y)
	return r
}

// scaleRect maps r (relative to a screen of size old) proportionally onto
// t.screen, clamping it to fit and enforcing minimum window dimensions.
func (t *Term) scaleRect(r image.Rectangle, old image.Point) image.Rectangle {
	dr := t.screen
	if old.X <= 0 || old.Y <= 0 || dr.Dx() <= 0 || dr.Dy() <= 0 {
		return dr
	}
	r = rscale(r, old, dr.Size())
	r = r.Add(dr.Min)
	r = r.Intersect(dr)
	if r.Dx() < t.met.MinWidth {
		r.Max.X = min(r.Min.X+t.met.MinWidth, dr.Max.X)
	}
	if r.Dx() < t.met.MinWidth {
		r.Min.X = max(r.Max.X-t.met.MinWidth, dr.Min.X)
	}
	minH := 2*t.met.Margin + t.m.LineHeight()
	if r.Dy() < minH {
		r.Max.Y = min(r.Min.Y+minH, dr.Max.Y)
	}
	if r.Dy() < minH {
		r.Min.Y = max(r.Max.Y-minH, dr.Min.Y)
	}
	return r
}

// flresize moves every window to the same relative place on a screen of a new
// size.  When dr equals the current screen (as when only the font or display
// metrics changed), each window keeps its existing rectangle and is laid out
// again in place.
func (t *Term) flresize(dr image.Rectangle) {
	old := t.screen
	t.screen = dr
	for _, l := range t.llist {
		clearLineNavs(l.text, l)
		l.cleargoal()
		l.clearcenter()
		l.clearjump()
	}
	if dr.Dx() <= 0 || dr.Dy() <= 0 {
		return
	}
	for _, l := range t.llist {
		r := l.entire
		if dr != old {
			if l.anchorScreen.X > 0 && l.anchorScreen.Y > 0 {
				r = t.scaleRect(l.anchor, l.anchorScreen)
			} else if old.Dx() > 0 && old.Dy() > 0 {
				r = t.scaleRect(l.entire.Sub(old.Min), old.Size())
			} else if l.text == &t.cmd {
				r = t.cmdRect()
			} else if pr, ok := t.placerect(); ok {
				r = pr
			} else {
				r = t.screen
			}
		}
		l.visible = visNone
		l.ready = false
		l.marked = false
		l.f.SetRect(t.flrect(l, r))
	}
	t.newvisibilities()
}

// flprepare makes sure the frame of l holds its text, loading it from the rasp
// if the window has just come into view.  It reports whether the window can be
// seen at all.
func (t *Term) flprepare(l *Flayer) bool {
	if l.visible == visNone {
		return false
	}
	if !l.ready {
		l.ready = true
		// Show what the rasp has, up to the most a frame this size can
		// hold.
		most := (l.f.MaxLines + 1) * (l.f.R.Dx() + 1)
		n := l.text.rasp.contig(l.origin, min(l.origin+most, l.text.rasp.nrunes), true)
		l.f.Clear()
		l.f.SetTab(t.tabwidth(l))
		l.f.Insert(t.gettext(l, n), 0)
		l.f.P0, l.f.P1, _ = flfp0p1(l)
	}
	return true
}

// visibility reports how much of l is covered by the windows in front of it.
func (t *Term) visibility(l *Flayer) vis {
	i := slices.Index(t.llist, l)
	if l.entire.Empty() {
		return visNone
	}
	somevis, someinvis := uncovered(l.entire, t.llist[:i])
	switch {
	case !somevis:
		return visNone
	case !someinvis:
		return visAll
	}
	return visSome
}

// uncovered reports whether any of r shows between the windows in front, and
// whether any of it is hidden by them.
func uncovered(r image.Rectangle, front []*Flayer) (somevis, someinvis bool) {
	for i, top := range front {
		if !top.entire.Overlaps(r) {
			continue
		}
		rest := front[i+1:]
		// Each piece of r that sticks out beyond top is tested against
		// the remaining windows; what is left is behind top.
		piece := func(s image.Rectangle) {
			v, inv := uncovered(s, rest)
			somevis = somevis || v
			someinvis = someinvis || inv
		}
		if top.entire.Min.X > r.Min.X {
			s := r
			s.Max.X = top.entire.Min.X
			piece(s)
			r.Min.X = top.entire.Min.X
		}
		if top.entire.Min.Y > r.Min.Y {
			s := r
			s.Max.Y = top.entire.Min.Y
			piece(s)
			r.Min.Y = top.entire.Min.Y
		}
		if top.entire.Max.X < r.Max.X {
			s := r
			s.Min.X = top.entire.Max.X
			piece(s)
			r.Max.X = top.entire.Max.X
		}
		if top.entire.Max.Y < r.Max.Y {
			s := r
			s.Min.Y = top.entire.Max.Y
			piece(s)
			r.Max.Y = top.entire.Max.Y
		}
		return somevis, true
	}
	return true, false
}
