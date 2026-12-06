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

// A Font measures and draws text one grapheme cluster at a time.
//
// sam's display places every grapheme cluster at the sum of the widths before
// it.  Font keeps to that: each cluster is shaped on its own, so combining
// marks and multi-codepoint emoji sequences compose properly while there are
// still no cross-cluster ligatures or kerning, and where a cluster is drawn
// always agrees with where the frame thinks it is.  Emoji clusters prefer the
// system's emoji font automatically before falling back to the text font.
//
// It implements frame.Measurer, in pixels.
type Font struct {
	shaper      *text.Shaper
	params      text.Parameters
	emojiParams text.Parameters
	single      map[rune]*glyph
	clusters    map[string]*glyph
	ascent      int
	height      int
}

// A glyph is the shaped form of one grapheme cluster.
type glyph struct {
	gs      []text.Glyph // positions are relative to the cluster's left edge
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
		// Room for any one cluster; with no room the shaper draws an
		// ellipsis in its place.
		MaxWidth:         1 << 20,
		DisableSpaceTrim: true,
	}
	f.emojiParams = f.params
	if face.Typeface == "" {
		f.emojiParams.Font.Typeface = "emoji"
	} else {
		f.emojiParams.Font.Typeface = "emoji, " + face.Typeface
	}
	f.single = make(map[rune]*glyph)
	f.clusters = make(map[string]*glyph)
	f.ascent, f.height = 0, 0
	// The line's height comes from the face that draws ordinary text.
	f.lookup([]rune{'M'})
	if f.height == 0 {
		f.ascent = px.Ceil()
		f.height = (px * 5 / 4).Ceil()
	}
}

var _ frame.Measurer = (*Font)(nil)

func (f *Font) Advance(cluster []rune) int { return f.lookup(cluster).advance }
func (f *Font) LineHeight() int            { return f.height }

// lookup shapes cluster, the first time it is seen.
func (f *Font) lookup(cluster []rune) *glyph {
	if len(cluster) == 0 {
		return &glyph{}
	}
	if len(cluster) == 1 {
		r := cluster[0]
		if g, ok := f.single[r]; ok {
			return g
		}
		g := f.shapeCluster(cluster)
		f.single[r] = g
		return g
	}
	key := string(cluster)
	if g, ok := f.clusters[key]; ok {
		return g
	}
	g := f.shapeCluster(cluster)
	f.clusters[key] = g
	return g
}

func (f *Font) shapeCluster(cluster []rune) *glyph {
	g := new(glyph)
	var s string
	whitespace := false
	if len(cluster) == 1 {
		r := cluster[0]
		switch {
		case r == '\t' || r == '\n':
			s = " " // drawn as space, if at all; a tab's width is the frame's business
			whitespace = true
		case unicode.IsControl(r):
			s = "\uFFFD"
		default:
			s = string(r)
		}
	} else {
		s = string(cluster)
	}

	var (
		gs      []text.Glyph
		advance fixed.Int26_6
		notdefs int
	)
	if !whitespace && wantsEmoji(cluster) {
		gs, advance, notdefs = f.shape(f.emojiParams, s)
		if notdefs > 0 {
			if gs2, adv2, nd2 := f.shape(f.params, s); nd2 < notdefs {
				gs, advance = gs2, adv2
			}
		}
	} else {
		gs, advance, notdefs = f.shape(f.params, s)
		if !whitespace && notdefs > 0 {
			if gs2, adv2, nd2 := f.shape(f.emojiParams, s); nd2 < notdefs {
				gs, advance = gs2, adv2
			}
		}
	}

	if len(gs) > 0 {
		minX := gs[0].X
		for _, sg := range gs[1:] {
			if sg.X < minX {
				minX = sg.X
			}
		}
		for i := range gs {
			gs[i].X -= minX
		}
	}
	g.gs = gs
	g.advance = advance.Round()
	if g.advance <= 0 && !(len(cluster) == 1 && cluster[0] == '\n') {
		// A cluster with no width could not be selected or seen.  Bare
		// combining marks and joiners land here; give them room.
		g.advance = max(f.params.PxPerEm.Round()/2, 1)
	}
	if whitespace {
		g.gs = nil
	}
	return g
}

func (f *Font) shape(params text.Parameters, s string) (gs []text.Glyph, advance fixed.Int26_6, notdefs int) {
	f.shaper.LayoutString(params, s)
	for {
		sg, ok := f.shaper.NextGlyph()
		if !ok {
			break
		}
		if f.height == 0 {
			f.ascent = sg.Ascent.Ceil()
			f.height = f.ascent + sg.Descent.Ceil()
		}
		// Skip synthetic paragraph-break and empty-text sentinel glyphs
		// (not sg.Runes == 0, which Gio sets on all but the last glyph
		// of a multi-glyph cluster such as a base letter with combining
		// marks).
		if sg.Flags&text.FlagParagraphBreak != 0 || sg.ID == 0 {
			continue
		}
		if uint32(sg.ID) == 0 {
			notdefs++
		}
		advance += sg.Advance
		gs = append(gs, sg)
	}
	return gs, advance, notdefs
}

// Draw paints one laid-out line of text.
func (f *Font) Draw(ops *op.Ops, col color.NRGBA, l frame.Line) {
	// A new slice each time: the shaper's cache keeps the one it is given.
	gs := make([]text.Glyph, 0, len(l.Runes))
	for i := 0; i < len(l.Runes); {
		n := max(l.Len[i], 1)
		g := f.lookup(l.Runes[i : i+n])
		for _, sg := range g.gs {
			sg.X += fixed.I(l.X[i])
			gs = append(gs, sg)
		}
		i += n
	}
	f.drawGlyphs(ops, col, gs, l.Y)
}

// DrawString paints s on one line with its top left at (x, y).
func (f *Font) DrawString(ops *op.Ops, col color.NRGBA, s string, x, y int) {
	runes := []rune(s)
	gs := make([]text.Glyph, 0, len(runes))
	frame.EachCluster(runes, func(start, end int) bool {
		g := f.lookup(runes[start:end])
		for _, sg := range g.gs {
			sg.X += fixed.I(x)
			gs = append(gs, sg)
		}
		x += g.advance
		return true
	})
	f.drawGlyphs(ops, col, gs, y)
}

func (f *Font) drawGlyphs(ops *op.Ops, col color.NRGBA, gs []text.Glyph, y int) {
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
