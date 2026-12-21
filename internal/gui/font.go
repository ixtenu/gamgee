//go:build !nogui

package gui

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/font/opentype"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"github.com/go-text/typesetting/di"
	gotextfont "github.com/go-text/typesetting/font"
	gotextot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/fontscan"
	"github.com/go-text/typesetting/language"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/image/math/fixed"
	_ "golang.org/x/image/tiff"

	"github.com/ixtenu/gamgee/internal/frame"
)

// A Shaper resolves fonts, shapes grapheme clusters with HarfBuzz, rasterizes
// hinted outline glyphs with FreeType into a texture atlas, caches decoded
// color bitmap glyphs, and rasterizes COLRv0/COLRv1 color vector glyphs.
// Unlike Gio's text.Shaper, it hints and blends glyphs cleanly on light and
// dark backgrounds, falls back to vector outlines attached to embedded bitmap
// glyphs (such as Fixedsys Excelsior's 'A'), and renders 1-bit monochrome
// bitmaps (as in .otb fonts).
type Shaper struct {
	fontMap      *fontscan.FontMap
	defaultFaces []string
	segmenter    shaping.Segmenter
	hb           shaping.HarfbuzzShaper
	ft           *ftRasterizer
	bitmaps      map[bitmapKey]bitmapGlyph
	colrs        map[colrKey]colrGlyph
}

type bitmapKey struct {
	font *gotextfont.Font
	gid  gotextfont.GID
}

type bitmapGlyph struct {
	img  paint.ImageOp
	size image.Point
}

// NewShaper constructs a Shaper with the given preloaded font collection and
// optional system font discovery.
func NewShaper(systemFonts bool, collection []font.FontFace) *Shaper {
	s := &Shaper{
		fontMap: fontscan.NewFontMap(discardLogger{}),
		ft:      newFTRasterizer(),
		bitmaps: make(map[bitmapKey]bitmapGlyph),
		colrs:   make(map[colrKey]colrGlyph),
	}
	if systemFonts {
		cacheDir, _ := os.UserCacheDir()
		_ = s.fontMap.UseSystemFonts(cacheDir)
	}
	for _, f := range collection {
		desc := opentype.FontToDescription(f.Font)
		face := f.Face.Face()
		s.fontMap.AddFace(face, fontscan.Location{File: fmt.Sprint(desc)}, desc)
		if data := builtInFontBytes(f.Font); data != nil {
			s.ft.fontBytes[face.Font] = data
		}
		s.defaultFaces = append(s.defaultFaces, string(f.Font.Typeface))
	}
	s.hb.SetFontCacheSize(32)
	return s
}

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
	shaper        *Shaper
	px            fixed.Int26_6
	aspect        gotextfont.Aspect
	families      []string
	emojiFamilies []string
	single        map[rune]*glyph
	clusters      map[string]*glyph
	ascent        int
	height        int
}

// A glyph is the shaped form of one grapheme cluster.
type glyph struct {
	gs      []shapedGlyph // positions are relative to the cluster's left edge
	advance int           // in whole pixels
}

type glyphKind uint8

const (
	glyphEmpty glyphKind = iota
	glyphOutline
	glyphFallbackOutline
	glyphColorBitmap
	glyphColorVector
	glyphMonoBitmap
)

type shapedGlyph struct {
	face   *gotextfont.Face
	gid    gotextfont.GID
	ppem   fixed.Int26_6
	x      fixed.Int26_6
	offset fixed.Point26_6
	bounds fixed.Rectangle26_6
	kind   glyphKind
}

// NewFont returns a font that draws in the given face at a size in pixels.
func NewFont(shaper *Shaper, face font.Font, px fixed.Int26_6) *Font {
	f := &Font{shaper: shaper}
	f.Set(face, px)
	return f
}

// Set changes the face and size.  Frames that measure with f must be laid out
// again.
func (f *Font) Set(face font.Font, px fixed.Int26_6) {
	f.px = px
	f.aspect = opentype.FontToDescription(face).Aspect
	f.families = f.shaper.defaultFaces
	if face.Typeface != "" {
		if parsed, err := parseFontFamilies(string(face.Typeface)); err == nil {
			f.families = parsed
		}
	}
	f.emojiFamilies = make([]string, 0, 1+len(f.families))
	f.emojiFamilies = append(f.emojiFamilies, fontscan.Emoji)
	f.emojiFamilies = append(f.emojiFamilies, f.families...)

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
	var runes []rune
	whitespace := false
	if len(cluster) == 1 {
		r := cluster[0]
		switch {
		case r == '\t' || r == '\n':
			runes = []rune{' '} // drawn as space, if at all; a tab's width is the frame's business
			whitespace = true
		case unicode.IsControl(r):
			runes = []rune{'\uFFFD'}
		default:
			runes = cluster
		}
	} else {
		runes = cluster
	}

	var (
		gs      []shapedGlyph
		advance fixed.Int26_6
		notdefs int
	)
	if !whitespace && wantsEmoji(cluster) {
		gs, advance, notdefs = f.shape(f.emojiFamilies, runes)
		if notdefs > 0 {
			if gs2, adv2, nd2 := f.shape(f.families, runes); nd2 < notdefs {
				gs, advance = gs2, adv2
			}
		}
	} else {
		gs, advance, notdefs = f.shape(f.families, runes)
		if !whitespace && notdefs > 0 {
			if gs2, adv2, nd2 := f.shape(f.emojiFamilies, runes); nd2 < notdefs {
				gs, advance = gs2, adv2
			}
		}
	}

	if len(gs) > 0 {
		minX := gs[0].x
		for _, sg := range gs[1:] {
			if sg.x < minX {
				minX = sg.x
			}
		}
		for i := range gs {
			gs[i].x -= minX
		}
	}
	g.gs = gs
	g.advance = advance.Round()
	if g.advance <= 0 && !(len(cluster) == 1 && cluster[0] == '\n') {
		// A cluster with no width could not be selected or seen.  Bare
		// combining marks and joiners land here; give them room.
		g.advance = max(f.px.Round()/2, 1)
	}
	if whitespace {
		g.gs = nil
	}
	return g
}

func (f *Font) shape(families []string, runes []rune) (gs []shapedGlyph, advance fixed.Int26_6, notdefs int) {
	f.shaper.fontMap.SetQuery(fontscan.Query{
		Families: families,
		Aspect:   f.aspect,
	})
	runs := f.shaper.segmenter.Split(shaping.Input{
		Text:      runes,
		RunStart:  0,
		RunEnd:    len(runes),
		Direction: di.DirectionLTR,
		Size:      f.px,
	}, f.shaper.fontMap)
	for _, run := range runs {
		if run.Face == nil {
			continue
		}
		out := f.shaper.hb.Shape(run)
		if f.height == 0 {
			asc := out.LineBounds.Ascent.Ceil()
			desc := (-out.LineBounds.Descent + out.LineBounds.Gap).Ceil()
			if asc+desc > 0 {
				f.ascent = asc
				f.height = asc + desc
			}
		}
		for _, sg := range out.Glyphs {
			if sg.GlyphID == 0 {
				notdefs++
			}
			kind := classifyGlyph(out.Face, sg.GlyphID)
			// HarfBuzz replaces default-ignorables (such as VS16)
			// with a zero-advance space glyph when the font defines
			// a space (as Apple Color Emoji does); drop them so
			// shaped output holds only visible or spacing glyphs.
			if kind == glyphEmpty && sg.Advance == 0 && sg.GlyphID != 0 {
				continue
			}
			var bounds fixed.Rectangle26_6
			bounds.Min.X = sg.XBearing
			bounds.Min.Y = -sg.YBearing
			bounds.Max = bounds.Min.Add(fixed.Point26_6{X: sg.Width, Y: -sg.Height})
			gs = append(gs, shapedGlyph{
				face:   out.Face,
				gid:    sg.GlyphID,
				ppem:   out.Size,
				x:      advance,
				offset: fixed.Point26_6{X: sg.XOffset, Y: sg.YOffset},
				bounds: bounds,
				kind:   kind,
			})
			advance += sg.Advance
		}
	}
	return gs, advance, notdefs
}

func classifyGlyph(face *gotextfont.Face, gid gotextfont.GID) glyphKind {
	if face == nil {
		return glyphEmpty
	}
	switch data := face.GlyphData(gid).(type) {
	case gotextfont.GlyphOutline:
		if len(data.Segments) > 0 {
			return glyphOutline
		}
	case gotextfont.GlyphColor:
		if data.Paint != nil {
			return glyphColorVector
		}
	case gotextfont.GlyphSVG:
		if len(data.Outline.Segments) > 0 {
			return glyphFallbackOutline
		}
	case gotextfont.GlyphBitmap:
		switch data.Format {
		case gotextfont.PNG, gotextfont.JPG, gotextfont.TIFF:
			return glyphColorBitmap
		case gotextfont.BlackAndWhite, gotextfont.BlackAndWhiteByteAligned:
			if data.Outline != nil && len(data.Outline.Segments) > 0 {
				return glyphOutline
			}
			if data.Width > 0 && data.Height > 0 {
				return glyphMonoBitmap
			}
		default:
			if data.Outline != nil && len(data.Outline.Segments) > 0 {
				return glyphOutline
			}
		}
	}
	return glyphEmpty
}

// prepareLine ensures every outline glyph in l is rasterized into the atlas so
// the upcoming frame uploads each modified atlas page only once.
func (f *Font) prepareLine(col color.NRGBA, l frame.Line) {
	for i := 0; i < len(l.Runes); {
		n := max(l.Len[i], 1)
		g := f.lookup(l.Runes[i : i+n])
		for _, sg := range g.gs {
			if sg.kind == glyphOutline {
				f.shaper.ft.glyph(f.shaper.fontMap, sg, col)
			}
		}
		i += n
	}
}

// prepareString ensures every outline glyph in s is rasterized into the atlas.
func (f *Font) prepareString(col color.NRGBA, s string) {
	runes := []rune(s)
	frame.EachCluster(runes, func(start, end int) bool {
		g := f.lookup(runes[start:end])
		for _, sg := range g.gs {
			if sg.kind == glyphOutline {
				f.shaper.ft.glyph(f.shaper.fontMap, sg, col)
			}
		}
		return true
	})
}

// Draw paints one laid-out line of text.
func (f *Font) Draw(ops *op.Ops, col color.NRGBA, l frame.Line) {
	gs := make([]shapedGlyph, 0, len(l.Runes))
	for i := 0; i < len(l.Runes); {
		n := max(l.Len[i], 1)
		g := f.lookup(l.Runes[i : i+n])
		for _, sg := range g.gs {
			sg.x += fixed.I(l.X[i])
			gs = append(gs, sg)
		}
		i += n
	}
	f.drawGlyphs(ops, col, gs, l.Y)
}

// DrawString paints s on one line with its top left at (x, y).
func (f *Font) DrawString(ops *op.Ops, col color.NRGBA, s string, x, y int) {
	runes := []rune(s)
	gs := make([]shapedGlyph, 0, len(runes))
	frame.EachCluster(runes, func(start, end int) bool {
		g := f.lookup(runes[start:end])
		for _, sg := range g.gs {
			sg.x += fixed.I(x)
			gs = append(gs, sg)
		}
		x += g.advance
		return true
	})
	f.drawGlyphs(ops, col, gs, y)
}

type colorBitmap struct {
	g    shapedGlyph
	data gotextfont.GlyphBitmap
}

type colorVector struct {
	g    shapedGlyph
	data gotextfont.GlyphColor
}

type rasterDraw struct {
	ag   atlasGlyph
	x, y int
}

func (f *Font) drawGlyphs(ops *op.Ops, col color.NRGBA, gs []shapedGlyph, y int) {
	if len(gs) == 0 {
		return
	}
	baseline := y + f.ascent
	var (
		rasters []rasterDraw
		others  []shapedGlyph
	)
	for _, g := range gs {
		if g.face == nil || g.kind == glyphEmpty {
			continue
		}
		if g.kind == glyphOutline {
			ag := f.shaper.ft.glyph(f.shaper.fontMap, g, col)
			if !ag.fallback {
				if ag.page != nil {
					penX := (g.x + g.offset.X).Round()
					penY := baseline - g.offset.Y.Round()
					rasters = append(rasters, rasterDraw{
						ag: ag,
						x:  penX + ag.left,
						y:  penY - ag.top,
					})
				}
				continue
			}
		}
		others = append(others, g)
	}

	// Emit atlas quads only after every glyph on the line is packed, so a
	// newly dirtied page produces at most one paint.ImageOp.
	for _, rd := range rasters {
		off := op.Offset(image.Pt(rd.x-rd.ag.rect.Min.X, rd.y-rd.ag.rect.Min.Y)).Push(ops)
		cl := clip.Rect(rd.ag.rect).Push(ops)
		rd.ag.page.imageOp().Add(ops)
		paint.PaintOp{}.Add(ops)
		cl.Pop()
		off.Pop()
	}

	if len(others) > 0 {
		f.drawVectorAndBitmaps(ops, col, others, y)
	}
}

func (f *Font) drawVectorAndBitmaps(ops *op.Ops, col color.NRGBA, gs []shapedGlyph, y int) {
	xFloor := gs[0].x.Floor()
	xBase := fixed.I(xFloor)
	off := op.Offset(image.Pt(xFloor, y+f.ascent)).Push(ops)
	defer off.Pop()

	var (
		builder      clip.Path
		hasPath      bool
		colorBitmaps []colorBitmap
		colorVectors []colorVector
	)
	beginPath := func() {
		if !hasPath {
			builder.Begin(ops)
			hasPath = true
		}
	}
	for _, g := range gs {
		if g.face == nil {
			continue
		}
		switch data := g.face.GlyphData(g.gid).(type) {
		case gotextfont.GlyphOutline:
			if len(data.Segments) > 0 {
				beginPath()
				addOutline(&builder, glyphDot(g, xBase), glyphScale(g), data)
			}
		case gotextfont.GlyphColor:
			if data.Paint != nil {
				colorVectors = append(colorVectors, colorVector{g: g, data: data})
			}
		case gotextfont.GlyphSVG:
			if len(data.Outline.Segments) > 0 {
				beginPath()
				addOutline(&builder, glyphDot(g, xBase), glyphScale(g), data.Outline)
			}
		case gotextfont.GlyphBitmap:
			switch data.Format {
			case gotextfont.PNG, gotextfont.JPG, gotextfont.TIFF:
				colorBitmaps = append(colorBitmaps, colorBitmap{g: g, data: data})
			case gotextfont.BlackAndWhite, gotextfont.BlackAndWhiteByteAligned:
				if data.Outline != nil && len(data.Outline.Segments) > 0 {
					beginPath()
					addOutline(&builder, glyphDot(g, xBase), glyphScale(g), *data.Outline)
				} else if gw, gh := g.bounds.Max.X-g.bounds.Min.X, g.bounds.Max.Y-g.bounds.Min.Y; data.Width > 0 && data.Height > 0 && gw > 0 && gh > 0 {
					beginPath()
					addMonoBitmap(&builder, bitmapOrigin(g, xBase), fixedToFloat(gw), fixedToFloat(gh), data)
				}
			default:
				if data.Outline != nil && len(data.Outline.Segments) > 0 {
					beginPath()
					addOutline(&builder, glyphDot(g, xBase), glyphScale(g), *data.Outline)
				}
			}
		}
	}
	if hasPath {
		outline := clip.Outline{Path: builder.End()}.Op().Push(ops)
		paint.ColorOp{Color: col}.Add(ops)
		paint.PaintOp{}.Add(ops)
		outline.Pop()
	}
	for _, cb := range colorBitmaps {
		f.shaper.drawColorBitmap(ops, cb.g, xBase, cb.data)
	}
	for _, cv := range colorVectors {
		f.shaper.drawColorVector(ops, cv.g, xBase, col, cv.data)
	}
}

func fixedToFloat(v fixed.Int26_6) float32 { return float32(v) / 64 }

func glyphDot(g shapedGlyph, xBase fixed.Int26_6) f32.Point {
	return f32.Point{
		X: fixedToFloat((g.x - xBase) + g.offset.X),
		Y: -fixedToFloat(g.offset.Y),
	}
}

func glyphScale(g shapedGlyph) float32 {
	upem := g.face.Upem()
	if upem == 0 {
		return 0
	}
	return fixedToFloat(g.ppem) / float32(upem)
}

func bitmapOrigin(g shapedGlyph, xBase fixed.Int26_6) f32.Point {
	return f32.Point{
		X: fixedToFloat((g.x - xBase) + g.offset.X + g.bounds.Min.X),
		Y: fixedToFloat(-g.offset.Y + g.bounds.Min.Y),
	}
}

func addOutline(builder *clip.Path, dot f32.Point, scale float32, outline gotextfont.GlyphOutline) {
	if scale == 0 {
		return
	}
	pt := func(p gotextfont.SegmentPoint) f32.Point {
		return f32.Point{
			X: dot.X + p.X*scale,
			Y: dot.Y - p.Y*scale,
		}
	}
	for _, seg := range outline.Segments {
		switch seg.Op {
		case gotextot.SegmentOpMoveTo:
			builder.MoveTo(pt(seg.Args[0]))
		case gotextot.SegmentOpLineTo:
			builder.LineTo(pt(seg.Args[0]))
		case gotextot.SegmentOpQuadTo:
			builder.QuadTo(pt(seg.Args[0]), pt(seg.Args[1]))
		case gotextot.SegmentOpCubeTo:
			builder.CubeTo(pt(seg.Args[0]), pt(seg.Args[1]), pt(seg.Args[2]))
		}
	}
}

// addMonoBitmap appends closed rectangles for each contiguous horizontal run of
// set pixels in a 1-bit EBDT/bdat bitmap glyph.
func addMonoBitmap(builder *clip.Path, origin f32.Point, width, height float32, bm gotextfont.GlyphBitmap) {
	dx := width / float32(bm.Width)
	dy := height / float32(bm.Height)
	rowBytes := (bm.Width + 7) / 8
	bit := func(x, y int) bool {
		var byteIdx, bitOff int
		if bm.Format == gotextfont.BlackAndWhiteByteAligned {
			byteIdx = y*rowBytes + x/8
			bitOff = 7 - x%8
		} else {
			idx := y*bm.Width + x
			byteIdx = idx / 8
			bitOff = 7 - idx%8
		}
		if byteIdx >= len(bm.Data) {
			return false
		}
		return bm.Data[byteIdx]&(1<<bitOff) != 0
	}
	for y := 0; y < bm.Height; y++ {
		y0 := origin.Y + float32(y)*dy
		y1 := origin.Y + float32(y+1)*dy
		for x := 0; x < bm.Width; {
			if !bit(x, y) {
				x++
				continue
			}
			x0 := x
			for x < bm.Width && bit(x, y) {
				x++
			}
			px0 := origin.X + float32(x0)*dx
			px1 := origin.X + float32(x)*dx
			builder.MoveTo(f32.Pt(px0, y0))
			builder.LineTo(f32.Pt(px1, y0))
			builder.LineTo(f32.Pt(px1, y1))
			builder.LineTo(f32.Pt(px0, y1))
			builder.Close()
		}
	}
}

func (s *Shaper) drawColorBitmap(ops *op.Ops, g shapedGlyph, xBase fixed.Int26_6, data gotextfont.GlyphBitmap) {
	key := bitmapKey{font: g.face.Font, gid: g.gid}
	bm, ok := s.bitmaps[key]
	if !ok {
		img, _, err := image.Decode(bytes.NewReader(data.Data))
		if err != nil {
			return
		}
		if len(s.bitmaps) >= 512 {
			clear(s.bitmaps)
		}
		bm = bitmapGlyph{img: paint.NewImageOp(img), size: img.Bounds().Size()}
		s.bitmaps[key] = bm
	}
	if bm.size.X <= 0 || bm.size.Y <= 0 {
		return
	}
	gw := fixedToFloat(g.bounds.Max.X - g.bounds.Min.X)
	gh := fixedToFloat(g.bounds.Max.Y - g.bounds.Min.Y)
	if gw <= 0 || gh <= 0 {
		return
	}
	off := op.Affine(f32.AffineId().Offset(bitmapOrigin(g, xBase))).Push(ops)
	aff := op.Affine(f32.AffineId().Scale(f32.Point{}, f32.Point{
		X: gw / float32(bm.size.X),
		Y: gh / float32(bm.size.Y),
	})).Push(ops)
	cl := clip.Rect{Max: bm.size}.Push(ops)
	bm.img.Add(ops)
	paint.PaintOp{}.Add(ops)
	cl.Pop()
	aff.Pop()
	off.Pop()
}

func (s *Shaper) drawColorVector(ops *op.Ops, g shapedGlyph, xBase fixed.Int26_6, fg color.NRGBA, data gotextfont.GlyphColor) {
	if s.colrs == nil {
		s.colrs = make(map[colrKey]colrGlyph)
	}
	key := colrKey{face: g.face, gid: g.gid, ppem: g.ppem, col: fg}
	cg, ok := s.colrs[key]
	if !ok {
		if len(s.colrs) >= 512 {
			clear(s.colrs)
		}
		cg = rasterizeCOLR(g.face, g.gid, g.ppem, fg, data.Paint)
		s.colrs[key] = cg
	}
	if cg.size.X <= 0 || cg.size.Y <= 0 {
		return
	}
	penX := ((g.x - xBase) + g.offset.X).Round()
	penY := -g.offset.Y.Round()
	off := op.Offset(image.Pt(penX+cg.offset.X, penY+cg.offset.Y)).Push(ops)
	cl := clip.Rect{Max: cg.size}.Push(ops)
	cg.img.Add(ops)
	paint.PaintOp{}.Add(ops)
	cl.Pop()
	off.Pop()
}

type discardLogger struct{}

func (discardLogger) Printf(string, ...any) {}

// A fontCatalog knows which font families are available to the shaper: built-in
// faces, installed system fonts, and CSS generic families backed by system
// fonts.
type fontCatalog struct {
	families   map[string]bool
	hasGeneric func(generic string) bool
}

// collectionFontCatalog builds a catalog containing only the faces in
// collection, with no system fonts.
func collectionFontCatalog(collection []font.FontFace) *fontCatalog {
	cat := &fontCatalog{families: make(map[string]bool)}
	for _, ff := range collection {
		if norm := gotextfont.NormalizeFamily(string(ff.Font.Typeface)); norm != "" {
			cat.families[norm] = true
		}
	}
	return cat
}

// systemFontCatalog builds a catalog containing collection and the system fonts
// indexed by fontscan (reusing the cache Gio's shaper populates).
func systemFontCatalog(collection []font.FontFace) *fontCatalog {
	cat := collectionFontCatalog(collection)
	cacheDir, _ := os.UserCacheDir()
	fps, err := fontscan.SystemFonts(discardLogger{}, cacheDir)
	if err != nil || len(fps) == 0 {
		return cat
	}
	for _, fp := range fps {
		if fp.Family != "" {
			cat.families[fp.Family] = true
		}
	}
	var (
		initOnce  bool
		sysMap    *fontscan.FontMap
		sansSerif string
	)
	cat.hasGeneric = func(generic string) bool {
		if !initOnce {
			initOnce = true
			sysMap, sansSerif = newGenericFontMap(cacheDir)
		}
		if sysMap == nil {
			return false
		}
		return matchGenericFamily(sysMap, sansSerif, generic)
	}
	return cat
}

const sentinelFamily = "\x00gamgee-sentinel"

var sentinelLocation = fontscan.Location{File: sentinelFamily}

// newGenericFontMap creates a FontMap populated with the system fonts and a
// sentinel user face.  fontscan tries exact matches and substitutions before
// user faces, so resolving the sentinel means no system font matched the query.
// It also returns the normalized family chosen for "sans-serif", which fontscan
// appends as a fallback for generic families other than serif, sans-serif, and
// monospace.
func newGenericFontMap(cacheDir string) (fm *fontscan.FontMap, sansSerif string) {
	fm = fontscan.NewFontMap(discardLogger{})
	if err := fm.UseSystemFonts(cacheDir); err != nil {
		return nil, ""
	}
	sentinel := gofont.Regular()[0]
	fm.AddFace(sentinel.Face.Face(), sentinelLocation, gotextfont.Description{
		Family: sentinelFamily,
		Aspect: gotextfont.Aspect{
			Style:   gotextfont.StyleNormal,
			Weight:  gotextfont.WeightNormal,
			Stretch: gotextfont.StretchNormal,
		},
	})
	fm.SetQuery(fontscan.Query{Families: []string{fontscan.SansSerif}})
	if face := fm.ResolveFace('M'); face != nil && fm.FontLocation(face.Font) != sentinelLocation {
		sansSerif, _ = fm.FontMetadata(face.Font)
	}
	return fm, sansSerif
}

func matchGenericFamily(fm *fontscan.FontMap, sansSerif, generic string) bool {
	switch generic {
	case fontscan.SansSerif:
		return sansSerif != ""
	case fontscan.Serif, fontscan.Monospace:
		fm.SetQuery(fontscan.Query{Families: []string{generic}})
		face := fm.ResolveFace('M')
		return face != nil && fm.FontLocation(face.Font) != sentinelLocation
	case fontscan.Cursive, fontscan.Fantasy, fontscan.Math:
		fm.SetQuery(fontscan.Query{Families: []string{generic}})
		face := fm.ResolveFace('M')
		if face == nil || fm.FontLocation(face.Font) == sentinelLocation {
			return false
		}
		fam, _ := fm.FontMetadata(face.Font)
		return fam != sansSerif
	case fontscan.Emoji:
		// Check fontconfig's emoji orthography (und-zsye) rather than a
		// single rune such as '😀', which non-emoji text fonts like
		// DejaVu Sans also cover.
		fm.SetQuery(fontscan.Query{Families: []string{fontscan.Emoji}})
		face := fm.ResolveFaceForLang(language.LangUnd_Zsye)
		return face != nil && fm.FontLocation(face.Font) != sentinelLocation
	default:
		return false
	}
}

func isGenericFamily(family string) bool {
	switch family {
	case fontscan.Serif, fontscan.SansSerif, fontscan.Monospace,
		fontscan.Cursive, fontscan.Fantasy, fontscan.Math, fontscan.Emoji:
		return true
	default:
		return false
	}
}

func (c *fontCatalog) has(family string) bool {
	norm := gotextfont.NormalizeFamily(family)
	if norm == "" {
		return false
	}
	if c.families[norm] {
		return true
	}
	if generic := strings.ToLower(family); isGenericFamily(generic) {
		return c.hasGeneric != nil && c.hasGeneric(generic)
	}
	return false
}

// resolveFontFamily validates a configured comma-separated typeface list
// against cat.  An empty spec selects defaultFontFamily without warning.  If
// spec is malformed or none of its listed families is available, it falls back
// to defaultFontFamily and returns a warning for the command window.
func resolveFontFamily(spec string, cat *fontCatalog) (family, warning string) {
	if spec == "" {
		return defaultFontFamily, ""
	}
	families, err := parseFontFamilies(spec)
	if err != nil {
		return defaultFontFamily, fmt.Sprintf("invalid font family %q: %v; using %s", spec, err, defaultFontFamily)
	}
	for _, f := range families {
		if cat.has(f) {
			return spec, ""
		}
	}
	if len(families) == 1 {
		return defaultFontFamily, fmt.Sprintf("font %q is not installed; using %s", families[0], defaultFontFamily)
	}
	quoted := make([]string, len(families))
	for i, f := range families {
		quoted[i] = fmt.Sprintf("%q", f)
	}
	return defaultFontFamily, fmt.Sprintf("none of the configured fonts (%s) is installed; using %s", strings.Join(quoted, ", "), defaultFontFamily)
}

// parseFontFamilies splits a comma-separated typeface list using the same
// grammar as Gio's text shaper: bare names (trimmed of surrounding whitespace)
// or single- or double-quoted names supporting \\ and escaped quotes.
func parseFontFamilies(spec string) ([]string, error) {
	var families []string
	i := 0
	skipSpace := func() {
		for i < len(spec) {
			r, sz := utf8.DecodeRuneInString(spec[i:])
			if !unicode.IsSpace(r) {
				break
			}
			i += sz
		}
	}
	for {
		skipSpace()
		if i >= len(spec) {
			return nil, errors.New("expected family name")
		}
		switch spec[i] {
		case ',':
			return nil, errors.New("expected family name before ','")
		case '"', '\'':
			quote := rune(spec[i])
			i++
			var b strings.Builder
			closed := false
			for i < len(spec) {
				r, sz := utf8.DecodeRuneInString(spec[i:])
				i += sz
				if r == quote {
					closed = true
					break
				}
				if r == '\\' {
					if i >= len(spec) {
						break
					}
					next, nsz := utf8.DecodeRuneInString(spec[i:])
					i += nsz
					if next != '\\' && next != quote {
						return nil, fmt.Errorf("illegal escape sequence \\%c", next)
					}
					b.WriteRune(next)
					continue
				}
				b.WriteRune(r)
			}
			if !closed {
				return nil, fmt.Errorf("unterminated %c-quoted family", quote)
			}
			families = append(families, strings.TrimSpace(b.String()))
		default:
			start := i
			for i < len(spec) && spec[i] != ',' {
				i++
			}
			families = append(families, strings.TrimSpace(spec[start:i]))
		}
		skipSpace()
		if i >= len(spec) {
			return families, nil
		}
		if spec[i] != ',' {
			return nil, fmt.Errorf("expected ',' before %q", spec[i:])
		}
		i++
	}
}
