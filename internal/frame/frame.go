// Package frame lays out the text shown in one editor window.
//
// It keeps the contract of Plan 9's libframe, which sam's terminal is written
// against: a frame holds only the text that fits in its rectangle, text is
// inserted and deleted by offset within the frame, and offsets can be converted
// to and from points.  Unlike libframe it does not draw.  It lays the whole
// frame out again after each change and leaves painting to the caller, which
// reads the result with Line.
//
// Sizes are in whatever units the Measurer uses: pixels in a graphical window,
// character cells in a terminal.
package frame

import (
	"image"
	"slices"
	"sort"

	"github.com/go-text/typesetting/segmenter"
)

// A Measurer reports the size of text.
type Measurer interface {
	// Advance returns the horizontal space taken by one grapheme cluster.
	Advance(cluster []rune) int
	// LineHeight returns the distance from one line of text to the next.
	LineHeight() int
}

// A Frame is the text laid out in one rectangle.
type Frame struct {
	R            image.Rectangle // where text appears
	P0, P1       int             // selection, as offsets in the frame
	NumChars     int             // runes in the frame
	NumLines     int             // lines that hold text
	MaxLines     int             // lines that fit in R
	LastLineFull bool            // no more text fits

	m     Measurer
	tab   int         // distance between tab stops
	text  []rune      // the runes in the frame
	x     []int       // x[i] is the left edge of text[i]'s cluster
	w     []int       // w[i] is the space text[i]'s cluster takes; 0 for newlines and continuation runes
	clen  []int       // clen[i] is the rune length of the cluster starting at i; 0 for continuation runes
	start []int       // start[i] is the offset of the first rune on line i
	end   image.Point // where the next cluster would go
	seg   segmenter.Segmenter
}

// Init empties the frame and sets its rectangle, measurer, and the distance
// between tab stops.
func (f *Frame) Init(r image.Rectangle, m Measurer, tab int) {
	f.m = m
	f.tab = max(tab, 1)
	f.P0, f.P1 = 0, 0
	f.SetRect(r)
}

// SetRect empties the frame and gives it a new rectangle.  The caller is
// expected to insert the text again.
func (f *Frame) SetRect(r image.Rectangle) {
	f.R = r
	f.MaxLines = 0
	if h := f.m.LineHeight(); h > 0 && r.Dy() > 0 {
		f.MaxLines = r.Dy() / h
	}
	f.Clear()
}

// SetTab changes the distance between tab stops and lays the text out again.
// Text that no longer fits is dropped.
func (f *Frame) SetTab(tab int) {
	f.tab = max(tab, 1)
	f.layout()
}

// Clear removes all text from the frame.
func (f *Frame) Clear() {
	f.text = f.text[:0]
	f.layout()
}

// Insert inserts r at offset p0.  Text pushed past the end of the frame is
// dropped.  An insertion beyond the text in the frame is ignored.
func (f *Frame) Insert(r []rune, p0 int) {
	if p0 < 0 || p0 > f.NumChars || len(r) == 0 || f.MaxLines == 0 {
		return
	}
	f.text = slices.Insert(f.text, p0, r...)
	if f.P0 >= p0 {
		f.P0 += len(r)
	}
	if f.P1 >= p0 {
		f.P1 += len(r)
	}
	f.layout()
}

// Delete removes the text in [p0, p1).  Text after it moves up, leaving room at
// the end of the frame that the caller may fill.
func (f *Frame) Delete(p0, p1 int) {
	p0 = max(p0, 0)
	p1 = min(p1, f.NumChars)
	if p0 >= p1 {
		return
	}
	f.text = slices.Delete(f.text, p0, p1)
	if f.P1 > p1 {
		f.P1 -= p1 - p0
	} else if f.P1 > p0 {
		f.P1 = p0
	}
	if f.P0 > p1 {
		f.P0 -= p1 - p0
	} else if f.P0 > p0 {
		f.P0 = p0
	}
	f.layout()
}

var spaceCluster = []rune{' '}

// layout places every grapheme cluster, drops those that do not fit, and
// updates the exported counts.
func (f *Frame) layout() {
	f.x = f.x[:0]
	f.w = f.w[:0]
	f.clen = f.clen[:0]
	f.start = f.start[:0]
	left, right := f.R.Min.X, f.R.Max.X
	x, line := left, 0
	n := 0
	full := false
	space := 0
	if f.m != nil {
		space = f.m.Advance(spaceCluster)
	}
	wrap := func() {
		x = left
		line++
	}
	eachCluster(&f.seg, f.text, func(c0, c1 int) bool {
		var w int
		newline := false
		cluster := f.text[c0:c1]
		switch {
		case len(cluster) == 1 && cluster[0] == '\n':
			newline = true
		case len(cluster) == 1 && cluster[0] == '\t':
			if x+space > right && x > left {
				wrap()
			}
			stop := x + f.tab
			stop -= (stop - left) % f.tab
			if stop-x < space || stop > right {
				stop = x + space
			}
			w = stop - x
		default:
			w = f.m.Advance(cluster)
			if w > right-x && x > left {
				wrap()
			}
		}
		if line >= f.MaxLines {
			full = true
			return false
		}
		if len(f.start) <= line {
			f.start = append(f.start, c0)
		}
		f.x = append(f.x, x)
		f.w = append(f.w, w)
		f.clen = append(f.clen, c1-c0)
		for range c1 - c0 - 1 {
			f.x = append(f.x, x)
			f.w = append(f.w, 0)
			f.clen = append(f.clen, 0)
		}
		n = c1
		x += w
		if newline {
			wrap()
		}
		return true
	})
	f.text = f.text[:n]
	f.NumChars = n
	f.end = image.Pt(x, line)
	f.LastLineFull = full || line >= f.MaxLines
	f.NumLines = min(line, f.MaxLines)
	if x > left && line < f.MaxLines {
		f.NumLines++
	}
	f.P0 = min(f.P0, n)
	f.P1 = min(f.P1, n)
}

// lineOf returns the line holding offset p, which must be less than NumChars.
func (f *Frame) lineOf(p int) int {
	return sort.Search(len(f.start), func(i int) bool { return f.start[i] > p }) - 1
}

// PointOf returns the top left corner of the rune at offset p.  For p at or
// past the end of the text it returns where the next rune would go, which may
// be below the frame.
func (f *Frame) PointOf(p int) image.Point {
	h := f.m.LineHeight()
	if p >= f.NumChars {
		return image.Pt(f.end.X, f.R.Min.Y+f.end.Y*h)
	}
	p = max(p, 0)
	return image.Pt(f.x[p], f.R.Min.Y+f.lineOf(p)*h)
}

// CharOf returns the offset of the grapheme cluster that covers pt.  A point
// to the right of a line gives the offset of the newline that ends it; a point
// below the text gives NumChars.
func (f *Frame) CharOf(pt image.Point) int {
	if pt.Y < f.R.Min.Y {
		return 0
	}
	line := (pt.Y - f.R.Min.Y) / f.m.LineHeight()
	if line >= len(f.start) {
		return f.NumChars
	}
	p0, p1 := f.lineRange(line)
	for p := p0; p < p1; p += max(f.clen[p], 1) {
		if f.text[p] == '\n' || f.x[p]+f.w[p] > pt.X {
			return p
		}
	}
	return p1
}

// lineRange returns the offsets of the runes on a line.
func (f *Frame) lineRange(line int) (p0, p1 int) {
	p0 = f.start[line]
	p1 = f.NumChars
	if line+1 < len(f.start) {
		p1 = f.start[line+1]
	}
	return p0, p1
}

// A Line is one line of laid-out text.  Runes[i] is at offset P0+i in the
// frame.  A grapheme cluster starting at i spans Len[i] runes and occupies the
// columns from X[i] to X[i]+W[i]; continuation runes within the cluster have
// Len[j] == 0, W[j] == 0, and X[j] == X[i].  A newline is a one-rune cluster
// with no width.  The slices belong to the frame and are valid until its next
// change.
type Line struct {
	P0    int // offset in the frame of the first rune
	Y     int // top of the line
	Runes []rune
	X, W  []int
	Len   []int
}

// Lines returns the number of lines that Line can return.
func (f *Frame) Lines() int { return len(f.start) }

// Line returns line i.
func (f *Frame) Line(i int) Line {
	p0, p1 := f.lineRange(i)
	return Line{
		P0:    p0,
		Y:     f.R.Min.Y + i*f.m.LineHeight(),
		Runes: f.text[p0:p1],
		X:     f.x[p0:p1],
		W:     f.w[p0:p1],
		Len:   f.clen[p0:p1],
	}
}

// LineStart returns the offset of the first rune on the line n lines below the
// top of the frame, or NumChars if the text has fewer lines.
func (f *Frame) LineStart(n int) int {
	if n < 0 {
		return 0
	}
	if n >= len(f.start) {
		return f.NumChars
	}
	return f.start[n]
}

// SelectionRects returns the rectangles that the text in [p0, p1) covers, for
// highlighting.  A selection that runs past the end of a line covers the rest
// of that line's width.  A boundary inside a multi-rune grapheme cluster is
// expanded to cover the whole cluster so the highlight is never invisible.
func (f *Frame) SelectionRects(p0, p1 int) []image.Rectangle {
	p0 = max(p0, 0)
	p1 = min(p1, f.NumChars)
	if p0 >= p1 {
		return nil
	}
	for p0 > 0 && f.clen[p0] == 0 {
		p0--
	}
	for p1 < f.NumChars && f.clen[p1] == 0 {
		p1++
	}
	h := f.m.LineHeight()
	pt0, pt1 := f.PointOf(p0), f.PointOf(p1)
	if pt0.Y == pt1.Y {
		return []image.Rectangle{image.Rect(pt0.X, pt0.Y, pt1.X, pt0.Y+h)}
	}
	rs := []image.Rectangle{image.Rect(pt0.X, pt0.Y, f.R.Max.X, pt0.Y+h)}
	if pt1.Y > pt0.Y+h {
		rs = append(rs, image.Rect(f.R.Min.X, pt0.Y+h, f.R.Max.X, pt1.Y))
	}
	if pt1.X > f.R.Min.X && pt1.Y < f.R.Min.Y+f.MaxLines*h {
		rs = append(rs, image.Rect(f.R.Min.X, pt1.Y, pt1.X, pt1.Y+h))
	}
	return rs
}
