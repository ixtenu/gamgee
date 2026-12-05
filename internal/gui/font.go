//go:build !nogui

package gui

import (
	"image"
	"image/color"
	"unicode"

	"gioui.org/font"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"golang.org/x/image/math/fixed"

	"github.com/ixtenu/gamgee/internal/frame"
)

// A Font measures and draws text one rune at a time.
//
// sam's display is a grid of runes: every rune has its own place, found by
// adding up the widths of those before it.  Font keeps to that.  Each rune is
// shaped alone, so there are no ligatures or kerning, and where a rune is
// drawn always agrees with where the frame thinks it is.
//
// It implements frame.Measurer, in pixels.
type Font struct {
	shaper *text.Shaper
	params text.Parameters
	glyphs map[rune]*glyph
	ascent int
	height int
}

// A glyph is the shaped form of one rune.
type glyph struct {
	gs      []text.Glyph // usually one; positions are relative to the first
	advance int          // in whole pixels
}

// NewFont returns a font that draws in the given face at a size in pixels.
func NewFont(shaper *text.Shaper, face font.Font, px fixed.Int26_6) *Font {
	f := &Font{shaper: shaper}
	f.Set(face, px)
	return f
}

// Set changes the face and size.  Frames that measure with f must be laid out
// again.
func (f *Font) Set(face font.Font, px fixed.Int26_6) {
	f.params = text.Parameters{
		Font:    face,
		PxPerEm: px,
		// Room for any one rune; with no room the shaper draws an ellipsis
		// in its place.
		MaxWidth:         1 << 20,
		DisableSpaceTrim: true,
	}
	f.glyphs = make(map[rune]*glyph)
	f.ascent, f.height = 0, 0
	// The line's height comes from the face that draws ordinary text.
	f.lookup('M')
	if f.height == 0 {
		f.ascent = px.Ceil()
		f.height = (px * 5 / 4).Ceil()
	}
}

var _ frame.Measurer = (*Font)(nil)

func (f *Font) Advance(r rune) int { return f.lookup(r).advance }
func (f *Font) LineHeight() int    { return f.height }

// lookup shapes r, the first time it is seen.
func (f *Font) lookup(r rune) *glyph {
	if g, ok := f.glyphs[r]; ok {
		return g
	}
	g := new(glyph)
	f.glyphs[r] = g
	shape := r
	switch {
	case r == '\t' || r == '\n':
		shape = ' ' // drawn as space, if at all; a tab's width is the frame's business
	case unicode.IsControl(r):
		shape = '�'
	}
	f.shaper.LayoutString(f.params, string(shape))
	var advance fixed.Int26_6
	for {
		sg, ok := f.shaper.NextGlyph()
		if !ok {
			break
		}
		if f.height == 0 {
			f.ascent = sg.Ascent.Ceil()
			f.height = f.ascent + sg.Descent.Ceil()
		}
		if sg.Runes == 0 {
			continue // a mark the shaper adds at the end of the text
		}
		advance += sg.Advance
		g.gs = append(g.gs, sg)
	}
	for i := len(g.gs) - 1; i >= 0; i-- {
		g.gs[i].X -= g.gs[0].X
	}
	g.advance = advance.Round()
	if g.advance <= 0 && r != '\n' {
		// A rune with no width could not be selected or seen.  Combining
		// marks land here; give them room.
		g.advance = max(f.params.PxPerEm.Round()/2, 1)
	}
	if r == '\t' || r == '\n' {
		g.gs = nil
	}
	return g
}

// Draw paints one line of text.  xs[i] is the left edge of runes[i] and y the
// top of the line, both in pixels.
func (f *Font) Draw(ops *op.Ops, col color.NRGBA, runes []rune, xs []int, y int) {
	// A new slice each time: the shaper's cache keeps the one it is given.
	gs := make([]text.Glyph, 0, len(runes))
	for i, r := range runes {
		g := f.lookup(r)
		for _, sg := range g.gs {
			sg.X += fixed.I(xs[i])
			gs = append(gs, sg)
		}
	}
	if len(gs) == 0 {
		return
	}
	off := op.Offset(image.Pt(gs[0].X.Floor(), y+f.ascent)).Push(ops)
	path := f.shaper.Shape(gs)
	outline := clip.Outline{Path: path}.Op().Push(ops)
	paint.ColorOp{Color: col}.Add(ops)
	paint.PaintOp{}.Add(ops)
	outline.Pop()
	if call := f.shaper.Bitmaps(gs); call != (op.CallOp{}) {
		call.Add(ops)
	}
	off.Pop()
}
