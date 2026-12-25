//go:build !nogui

package gui

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	"gioui.org/font"
	gotextfont "github.com/go-text/typesetting/font"
	gotextot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomedium"
	"golang.org/x/image/font/gofont/gomediumitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/gomonobolditalic"
	"golang.org/x/image/font/gofont/gomonoitalic"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/gofont/gosmallcaps"
	"golang.org/x/image/font/gofont/gosmallcapsitalic"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

const (
	atlasSize     = 512
	atlasPad      = 1
	maxAtlasGlyph = 256
	maxAtlasPages = 16
)

type builtInFontKey struct {
	family string
	style  font.Style
	weight font.Weight
}

// builtInGoFonts maps the faces in gofont.Collection() to their raw TTF bytes
// so FreeType can load them from memory alongside system fonts on disk.  The
// Go Bold and Go Mono Bold faces declare OS/2 weight class 600 (SemiBold), and
// Go Medium declares its own family name.
var builtInGoFonts = map[builtInFontKey][]byte{
	{gotextfont.NormalizeFamily("Go"), font.Regular, font.Normal}:           goregular.TTF,
	{gotextfont.NormalizeFamily("Go"), font.Italic, font.Normal}:            goitalic.TTF,
	{gotextfont.NormalizeFamily("Go"), font.Regular, font.SemiBold}:         gobold.TTF,
	{gotextfont.NormalizeFamily("Go"), font.Italic, font.SemiBold}:          gobolditalic.TTF,
	{gotextfont.NormalizeFamily("Go Medium"), font.Regular, font.Medium}:    gomedium.TTF,
	{gotextfont.NormalizeFamily("Go Medium"), font.Italic, font.Medium}:     gomediumitalic.TTF,
	{gotextfont.NormalizeFamily("Go Mono"), font.Regular, font.Normal}:      gomono.TTF,
	{gotextfont.NormalizeFamily("Go Mono"), font.Italic, font.Normal}:       gomonoitalic.TTF,
	{gotextfont.NormalizeFamily("Go Mono"), font.Regular, font.SemiBold}:    gomonobold.TTF,
	{gotextfont.NormalizeFamily("Go Mono"), font.Italic, font.SemiBold}:     gomonobolditalic.TTF,
	{gotextfont.NormalizeFamily("Go Smallcaps"), font.Regular, font.Normal}: gosmallcaps.TTF,
	{gotextfont.NormalizeFamily("Go Smallcaps"), font.Italic, font.Normal}:  gosmallcapsitalic.TTF,
}

func builtInFontBytes(f font.Font) []byte {
	w := f.Weight
	if w == 0 {
		w = font.Normal
	}
	return builtInGoFonts[builtInFontKey{
		family: gotextfont.NormalizeFamily(string(f.Typeface)),
		style:  f.Style,
		weight: w,
	}]
}

type glyphKey struct {
	face *gotextfont.Face
	gid  gotextfont.GID
	ppem fixed.Int26_6
}

type atlasGlyph struct {
	page      *atlasPage      // nil for empty glyphs or fallback
	rect      image.Rectangle // glyph coverage pixels inside page.img
	left, top int             // bitmap_left and bitmap_top relative to baseline
	fallback  bool            // rasterizer could not render; use clip.Outline
}

type atlasPage struct {
	img  *image.Alpha
	curX int
	curY int
	rowH int
}

func newAtlasPage() *atlasPage {
	return &atlasPage{
		img:  image.NewAlpha(image.Rect(0, 0, atlasSize, atlasSize)),
		curX: atlasPad,
		curY: atlasPad,
	}
}

func (p *atlasPage) alloc(w, h int) (image.Rectangle, bool) {
	if p.curX+w+atlasPad > atlasSize {
		p.curX = atlasPad
		p.curY += p.rowH + atlasPad
		p.rowH = 0
	}
	if p.curY+h+atlasPad > atlasSize {
		return image.Rectangle{}, false
	}
	r := image.Rect(p.curX, p.curY, p.curX+w, p.curY+h)
	p.curX += w + atlasPad
	if h > p.rowH {
		p.rowH = h
	}
	return r, true
}

// ftColorLUT holds the premultiplied sRGB RGBA lookup table and linear RGB
// components for a text color.
type ftColorLUT struct {
	rgba       [256]color.RGBA
	lr, lg, lb float64
}

// glyphAtlas manages the shelf-allocated 8-bit coverage atlas pages, glyph
// cache, and perceptual-lightness color lookup tables shared by the FreeType
// and pure-Go outline rasterizers.
type glyphAtlas struct {
	fontBytes map[*gotextfont.Font][]byte
	glyphs    map[glyphKey]atlasGlyph
	pages     []*atlasPage
	luts      map[color.NRGBA]*ftColorLUT
	rast      vector.Rasterizer
}

func newGlyphAtlas() glyphAtlas {
	return glyphAtlas{
		fontBytes: make(map[*gotextfont.Font][]byte),
		glyphs:    make(map[glyphKey]atlasGlyph),
		luts:      make(map[color.NRGBA]*ftColorLUT),
	}
}

func (a *glyphAtlas) alloc(w, h int) (*atlasPage, image.Rectangle) {
	if n := len(a.pages); n > 0 {
		if rect, ok := a.pages[n-1].alloc(w, h); ok {
			return a.pages[n-1], rect
		}
	}
	if len(a.pages) >= maxAtlasPages {
		// Drop references to old pages and start fresh; any line strips
		// already composited keep their own RGBA pixels.
		a.pages = nil
		clear(a.glyphs)
	}
	p := newAtlasPage()
	a.pages = append(a.pages, p)
	rect, _ := p.alloc(w, h)
	return p, rect
}

func (a *glyphAtlas) colorLUT(col color.NRGBA) *ftColorLUT {
	if lut, ok := a.luts[col]; ok {
		return lut
	}
	if len(a.luts) >= 64 {
		clear(a.luts)
	}
	lut := &ftColorLUT{
		rgba: buildColorLUT(col),
		lr:   srgbToLinear(float64(col.R) / 255),
		lg:   srgbToLinear(float64(col.G) / 255),
		lb:   srgbToLinear(float64(col.B) / 255),
	}
	a.luts[col] = lut
	return lut
}

// rasterizeOutline rasterizes a glyph's vector outline in pure Go using
// golang.org/x/image/vector into the 8-bit coverage atlas.
func (a *glyphAtlas) rasterizeOutline(g shapedGlyph) atlasGlyph {
	if g.face == nil || g.ppem <= 0 {
		return atlasGlyph{fallback: true}
	}
	upem := g.face.Upem()
	if upem == 0 {
		return atlasGlyph{fallback: true}
	}
	ol, found := g.face.GlyphDataOutline(g.gid)
	if !found {
		return atlasGlyph{fallback: true}
	}
	if len(ol.Segments) == 0 {
		return atlasGlyph{}
	}

	scale := float64(g.ppem) / 64.0 / float64(upem)
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	addPt := func(p gotextfont.SegmentPoint) {
		x := float64(p.X) * scale
		y := -float64(p.Y) * scale
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}
	for _, seg := range ol.Segments {
		switch seg.Op {
		case gotextot.SegmentOpMoveTo, gotextot.SegmentOpLineTo:
			addPt(seg.Args[0])
		case gotextot.SegmentOpQuadTo:
			addPt(seg.Args[0])
			addPt(seg.Args[1])
		case gotextot.SegmentOpCubeTo:
			addPt(seg.Args[0])
			addPt(seg.Args[1])
			addPt(seg.Args[2])
		}
	}
	if math.IsInf(minX, 1) {
		return atlasGlyph{}
	}
	minPx := int(math.Floor(minX))
	minPy := int(math.Floor(minY))
	maxPx := int(math.Ceil(maxX))
	maxPy := int(math.Ceil(maxY))
	w, h := maxPx-minPx, maxPy-minPy
	if w <= 0 || h <= 0 {
		return atlasGlyph{}
	}
	if w > maxAtlasGlyph || h > maxAtlasGlyph {
		return atlasGlyph{fallback: true}
	}

	a.rast.Reset(w, h)
	a.rast.DrawOp = draw.Src
	pt := func(p gotextfont.SegmentPoint) (float32, float32) {
		return float32(float64(p.X)*scale - float64(minPx)),
			float32(-float64(p.Y)*scale - float64(minPy))
	}
	inContour := false
	for _, seg := range ol.Segments {
		switch seg.Op {
		case gotextot.SegmentOpMoveTo:
			if inContour {
				a.rast.ClosePath()
			}
			x, y := pt(seg.Args[0])
			a.rast.MoveTo(x, y)
			inContour = true
		case gotextot.SegmentOpLineTo:
			x, y := pt(seg.Args[0])
			a.rast.LineTo(x, y)
		case gotextot.SegmentOpQuadTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			a.rast.QuadTo(x1, y1, x2, y2)
		case gotextot.SegmentOpCubeTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			x3, y3 := pt(seg.Args[2])
			a.rast.CubeTo(x1, y1, x2, y2, x3, y3)
		}
	}
	if inContour {
		a.rast.ClosePath()
	}

	page, rect := a.alloc(w, h)
	a.rast.Draw(page.img, rect, image.Opaque, image.Point{})
	return atlasGlyph{
		page: page,
		rect: rect,
		left: minPx,
		top:  -minPy,
	}
}

// buildColorLUT maps 8-bit glyph coverage to premultiplied sRGB RGBA pixels
// for Gio's TextureFormatSRGBA textures.
//
// Gio blends textures in linear light into an sRGB framebuffer.  Blending raw
// coverage linearly makes dark text on light backgrounds look washed out
// because 50% coverage becomes linear 0.5 (sRGB 188) instead of sRGB 128, while
// light text on dark backgrounds looks slightly thick.  Remapping coverage
// according to the text color's perceptual lightness approximates sRGB-space
// blending (as used by plan9port sam and traditional Linux text renderers)
// while encoding the premultiplied linear RGB back to sRGB for GPU sampling.
func buildColorLUT(col color.NRGBA) [256]color.RGBA {
	lr := srgbToLinear(float64(col.R) / 255)
	lg := srgbToLinear(float64(col.G) / 255)
	lb := srgbToLinear(float64(col.B) / 255)
	colA := float64(col.A) / 255
	lightness := linearToSRGB(0.2126*lr + 0.7152*lg + 0.0722*lb)

	var lut [256]color.RGBA
	for i := 1; i < 256; i++ {
		c := float64(i) / 255
		darkAlpha := 1 - srgbToLinear(1-c)
		lightAlpha := srgbToLinear(c)
		a := ((1-lightness)*darkAlpha + lightness*lightAlpha) * colA
		lut[i] = color.RGBA{
			R: uint8(math.Round(linearToSRGB(lr*a) * 255)),
			G: uint8(math.Round(linearToSRGB(lg*a) * 255)),
			B: uint8(math.Round(linearToSRGB(lb*a) * 255)),
			A: uint8(math.Round(a * 255)),
		}
	}
	return lut
}

func srgbToLinear(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func linearToSRGB(c float64) float64 {
	if c <= 0 {
		return 0
	}
	if c >= 1 {
		return 1
	}
	if c < 0.0031308 {
		return 12.92 * c
	}
	return 1.055*math.Pow(c, 1.0/2.4) - 0.055
}
