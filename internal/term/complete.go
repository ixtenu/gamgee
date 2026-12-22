package term

import (
	"fmt"
	"image"
	"strings"

	"github.com/ixtenu/gamgee/internal/frame"
	"github.com/ixtenu/gamgee/internal/proto"
)

// popupMaxRows is the most rows a completion popup displays, matching the
// height of a scrolling menu.
const popupMaxRows = menuNScroll

// A completePopup is a transient, non-modal grid of file-name completion
// candidates anchored to the cursor when Control-F cannot advance further.
// Keyboard input dismisses it and acts normally; clicking a candidate with
// button 1 inserts its remaining suffix at the cursor.
type completePopup struct {
	l         *Flayer
	p         int             // cursor offset where completion was requested
	prefixLen int             // byte length of the typed base prefix in each candidate
	quote     bool            // quote spaces, tabs, and backslashes when inserting
	rect      image.Rectangle // outer box on screen
	items     []popupItem     // candidates shown in the grid
	footer    string          // non-empty when matches were omitted
	footerAt  image.Point
	hi        int // hovered index into items, or -1
}

type popupItem struct {
	name string          // full unescaped candidate name (with trailing "/" for dirs)
	text string          // display text (truncated with "…" if needed)
	r    image.Rectangle // hit and highlight rectangle
	at   image.Point     // top-left of text
}

func (t *Term) dismissPopup() {
	t.popup = nil
}

// hit returns the index of the candidate item containing pt, or -1.
func (p *completePopup) hit(pt image.Point) int {
	if !pt.In(p.rect) {
		return -1
	}
	for i := range p.items {
		if pt.In(p.items[i].r) {
			return i
		}
	}
	return -1
}

// hcandidates displays the ambiguous completion candidates returned by the host
// if the cursor has not moved, no further input is queued, and no pointer
// gesture is active.
func (t *Term) hcandidates(tag, p, total, flags, prefixLen int, data []byte) {
	t.dismissPopup()
	l := t.which
	if l == nil || l.text.tag != tag || l.p0 != p || l.p1 != p {
		return
	}
	if len(t.kbdq) > 0 || t.mode != nil || t.menu != nil || t.resized != nil {
		return
	}
	if len(data) == 0 || total <= 1 {
		return
	}
	names := strings.Split(string(data), "\n")
	if len(names) == 0 {
		return
	}
	if total < len(names) {
		total = len(names)
	}
	t.popup = t.layoutPopup(l, p, names, total, flags&proto.CompleteQuote != 0, prefixLen)
}

// insertCandidate inserts the remaining suffix of name at the cursor where p
// was opened, using the same keyboard-queue path as hcomplete so typing and
// Escape behave identically.
func (t *Term) insertCandidate(p *completePopup, name string) {
	l := t.which
	if l == nil || l != p.l || l.p0 != p.p || l.p1 != p.p {
		return
	}
	if t.hostlock != 0 || l.text.lock != 0 {
		return
	}
	if p.prefixLen < 0 || p.prefixLen > len(name) {
		return
	}
	suffix := name[p.prefixLen:]
	if p.quote {
		suffix = quoteCompleteName(suffix)
	}
	if suffix == "" {
		return
	}
	t.ClearPreedit()
	var ks []keystroke
	for _, r := range suffix {
		ks = append(ks, keystroke{r: r})
	}
	t.kbdq = append(ks, t.kbdq...)
}

func quoteCompleteName(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c == ' ' || c == '\t' || c == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// layoutPopup packs names into a multi-column grid anchored below (or above)
// the cursor tick in l.  It returns nil if the tick is not visible or the
// screen has no room without covering the cursor line.
func (t *Term) layoutPopup(l *Flayer, p int, names []string, total int, quote bool, prefixLen int) *completePopup {
	if !l.open || l.visible == visNone || !l.ready {
		return nil
	}
	p0, _, ticked := flfp0p1(l)
	if !ticked {
		return nil
	}
	lh := t.m.LineHeight()
	if lh <= 0 {
		return nil
	}
	tick := l.f.PointOf(p0)
	if tick.Y+lh > l.f.R.Max.Y {
		return nil
	}

	margin := t.met.MenuMargin
	ih := lh + t.met.MenuSpacing
	if ih <= 0 {
		return nil
	}
	availW := t.screen.Dx() - 2*margin
	if availW <= 0 {
		return nil
	}

	belowY := tick.Y + lh
	belowRows := min(max((t.screen.Max.Y-belowY-2*margin)/ih, 0), popupMaxRows)
	aboveRows := min(max((tick.Y-t.screen.Min.Y-2*margin)/ih, 0), popupMaxRows)
	if belowRows == 0 && aboveRows == 0 {
		return nil
	}

	texts := make([]string, len(names))
	widths := make([]int, len(names))
	for i, name := range names {
		tx, w := t.truncWidth(name, availW)
		if w == 0 {
			return nil
		}
		texts[i] = tx
		widths[i] = w
	}

	colGap := max(2*t.m.Advance(spaceCluster), t.met.MenuGap)
	var g popupGrid
	var ok bool
	placeAbove := false
	if belowRows > 0 {
		g, ok = t.packPopupGrid(widths, total, belowRows, availW, colGap)
		if ok && g.shown < total && aboveRows > belowRows {
			if ag, aok := t.packPopupGrid(widths, total, aboveRows, availW, colGap); aok &&
				(ag.shown > g.shown || (ag.shown == g.shown && g.footer == "" && ag.footer != "")) {
				g = ag
				placeAbove = true
			}
		}
	} else {
		g, ok = t.packPopupGrid(widths, total, aboveRows, availW, colGap)
		placeAbove = true
	}
	if !ok {
		return nil
	}

	boxW := g.boxW + 2*margin
	boxH := g.totalRows*ih + 2*margin
	x := tick.X - margin
	if x+boxW > t.screen.Max.X {
		x = t.screen.Max.X - boxW
	}
	if x < t.screen.Min.X {
		x = t.screen.Min.X
	}
	y := belowY
	if placeAbove {
		y = tick.Y - boxH
	}
	rect := image.Rect(x, y, x+boxW, y+boxH)
	if !rect.In(t.screen) {
		return nil
	}

	textMinX := rect.Min.X + margin
	textMinY := rect.Min.Y + margin
	pad := max(min(margin-t.met.MenuBorder, colGap/2), 0)
	items := make([]popupItem, 0, g.shown)
	colX := textMinX
	idx := 0
	for _, cw := range g.colW {
		for row := 0; row < g.nrows && idx < g.shown; row++ {
			at := image.Pt(colX, textMinY+row*ih)
			r := image.Rect(colX-pad, at.Y, colX+cw+pad, at.Y+ih)
			items = append(items, popupItem{
				name: names[idx],
				text: texts[idx],
				r:    r,
				at:   at,
			})
			idx++
		}
		colX += cw + colGap
	}

	return &completePopup{
		l:         l,
		p:         p,
		prefixLen: prefixLen,
		quote:     quote,
		rect:      rect,
		items:     items,
		footer:    g.footer,
		footerAt:  image.Pt(textMinX, textMinY+g.nrows*ih),
		hi:        -1,
	}
}

type popupGrid struct {
	shown     int
	nrows     int
	colW      []int
	footer    string
	totalRows int
	boxW      int
}

// packPopupGrid lays widths out column-major into at most maxRows rows and
// availW width, reserving a bottom row for "… (N more)" when matches are
// omitted and at least two rows fit.
func (t *Term) packPopupGrid(widths []int, total, maxRows, availW, colGap int) (popupGrid, bool) {
	if maxRows <= 0 || availW <= 0 || len(widths) == 0 {
		return popupGrid{}, false
	}
	tryFitAll := func(n, maxR int) (nrows int, colW []int, w int, ok bool) {
		limit := min(maxR, n)
		for r := 1; r <= limit; r++ {
			ncols := (n + r - 1) / r
			cw := make([]int, ncols)
			tw := 0
			for c := range ncols {
				lo := c * r
				hi := min(lo+r, n)
				mw := 0
				for i := lo; i < hi; i++ {
					mw = max(mw, widths[i])
				}
				cw[c] = mw
				tw += mw
				if c > 0 {
					tw += colGap
				}
			}
			if tw <= availW {
				return r, cw, tw, true
			}
		}
		return 0, nil, 0, false
	}

	if len(widths) == total {
		if r, cw, w, ok := tryFitAll(len(widths), maxRows); ok {
			return popupGrid{
				shown:     len(widths),
				nrows:     r,
				colW:      cw,
				totalRows: r,
				boxW:      w,
			}, true
		}
	}

	gridRows := maxRows
	wantFooter := false
	if maxRows >= 2 {
		gridRows = maxRows - 1
		wantFooter = true
	}

	var shown, nrows, w int
	var cw []int
	if len(widths) < total {
		if r, c, tw, ok := tryFitAll(len(widths), gridRows); ok {
			shown, nrows, cw, w = len(widths), r, c, tw
		}
	}
	if shown == 0 {
		for shown < len(widths) {
			end := min(shown+gridRows, len(widths))
			mw := 0
			for i := shown; i < end; i++ {
				mw = max(mw, widths[i])
			}
			need := mw
			if len(cw) > 0 {
				need += colGap
			}
			if len(cw) > 0 && w+need > availW {
				break
			}
			cw = append(cw, mw)
			w += need
			shown = end
		}
		nrows = min(gridRows, shown)
	}
	if shown == 0 {
		return popupGrid{}, false
	}
	g := popupGrid{
		shown:     shown,
		nrows:     nrows,
		colW:      cw,
		totalRows: nrows,
		boxW:      w,
	}
	if wantFooter && total > shown {
		ft, fw := t.truncWidth(fmt.Sprintf("… (%d more)", total-shown), availW)
		if ft != "" {
			g.footer = ft
			g.totalRows = nrows + 1
			g.boxW = max(g.boxW, fw)
		}
	}
	return g, true
}

// truncWidth returns s if its measured width is at most maxW, or its longest
// grapheme-cluster prefix followed by "…" that fits within maxW.
func (t *Term) truncWidth(s string, maxW int) (string, int) {
	if w := t.stringwidth(s); w <= maxW {
		return s, w
	}
	ell := []rune{'…'}
	ellW := t.m.Advance(ell)
	if ellW > maxW {
		return "", 0
	}
	runes := []rune(s)
	w := 0
	cut := 0
	frame.EachCluster(runes, func(start, end int) bool {
		cw := t.m.Advance(runes[start:end])
		if w+cw+ellW > maxW {
			return false
		}
		w += cw
		cut = end
		return true
	})
	return string(runes[:cut]) + "…", w + ellW
}

func (t *Term) popupscene(p *completePopup) *Menu {
	n := len(p.items)
	if p.footer != "" {
		n++
	}
	sm := &Menu{
		R:      p.rect,
		Border: t.met.MenuBorder,
		Items:  make([]MenuItem, 0, n),
		Popup:  true,
	}
	for i := range p.items {
		it := &p.items[i]
		sm.Items = append(sm.Items, MenuItem{
			R:        it.r,
			At:       it.at,
			Text:     it.text,
			Selected: i == p.hi,
		})
	}
	if p.footer != "" {
		sm.Items = append(sm.Items, MenuItem{
			At:   p.footerAt,
			Text: p.footer,
		})
	}
	return sm
}
