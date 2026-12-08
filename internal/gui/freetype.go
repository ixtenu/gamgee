//go:build !nogui

package gui

/*
#cgo pkg-config: freetype2

#include <stdlib.h>
#include <ft2build.h>
#include FT_FREETYPE_H
#include FT_MULTIPLE_MASTERS_H

static int ft_is_scalable(FT_Face face) {
	return FT_IS_SCALABLE(face) ? 1 : 0;
}

static FT_Error ft_render_glyph_gray(
	FT_Face face,
	FT_UInt gid,
	FT_F26Dot6 ppem,
	int set_size,
	FT_Int32 load_flags,
	int *out_left,
	int *out_top,
	int *out_width,
	int *out_rows,
	int *out_pitch,
	int *out_pixel_mode,
	const unsigned char **out_buf
) {
	FT_Error err;
	if (set_size) {
		err = FT_Set_Char_Size(face, 0, ppem, 72, 72);
		if (err) {
			return err;
		}
	}
	err = FT_Load_Glyph(face, gid, load_flags);
	if (err) {
		return err;
	}
	err = FT_Render_Glyph(face->glyph, FT_RENDER_MODE_NORMAL);
	if (err) {
		return err;
	}
	FT_GlyphSlot slot = face->glyph;
	*out_left = slot->bitmap_left;
	*out_top = slot->bitmap_top;
	*out_width = (int)slot->bitmap.width;
	*out_rows = (int)slot->bitmap.rows;
	*out_pitch = (int)slot->bitmap.pitch;
	*out_pixel_mode = (int)slot->bitmap.pixel_mode;
	*out_buf = slot->bitmap.buffer;
	return 0;
}

static void ft_set_var_coords(FT_Face face, FT_UInt n, const FT_Fixed *coords) {
	FT_Set_Var_Blend_Coordinates(face, n, (FT_Fixed *)coords);
}
*/
import "C"

import (
	"image"
	"image/color"
	"math"
	"runtime"
	"sync"
	"unsafe"

	"gioui.org/font"
	"gioui.org/op/paint"
	gotextfont "github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/fontscan"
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

// ftCleanup owns the C FreeType library and C-allocated font buffers so they
// can be freed via runtime.AddCleanup without retaining the ftRasterizer.
type ftCleanup struct {
	mu   sync.Mutex
	lib  C.FT_Library
	bufs []unsafe.Pointer
}

func (c *ftCleanup) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lib != nil {
		// FT_Done_FreeType destroys every child FT_Face before we free
		// the memory buffers backing FT_New_Memory_Face.
		C.FT_Done_FreeType(c.lib)
		c.lib = nil
	}
	for _, p := range c.bufs {
		C.free(p)
	}
	c.bufs = nil
}

type ftFaceEntry struct {
	face     C.FT_Face
	ppem     fixed.Int26_6
	scalable bool
	failed   bool
}

type glyphKey struct {
	face *gotextfont.Face
	gid  gotextfont.GID
	ppem fixed.Int26_6
	col  color.NRGBA
}

type atlasGlyph struct {
	page      *atlasPage      // nil for empty glyphs or fallback
	rect      image.Rectangle // glyph pixels inside page.img
	left, top int             // FreeType bitmap_left and bitmap_top
	fallback  bool            // FreeType could not rasterize; use clip.Outline
}

type atlasPage struct {
	img   *image.RGBA
	op    paint.ImageOp
	dirty bool
	curX  int
	curY  int
	rowH  int
}

func newAtlasPage() *atlasPage {
	return &atlasPage{
		img:  image.NewRGBA(image.Rect(0, 0, atlasSize, atlasSize)),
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

func (p *atlasPage) imageOp() paint.ImageOp {
	if p.dirty {
		p.op = paint.NewImageOp(p.img)
		p.op.Filter = paint.FilterNearest
		p.dirty = false
	}
	return p.op
}

// ftRasterizer rasterizes hinted outline glyphs with FreeType and packs them
// into shelf-allocated RGBA atlas pages uploaded to Gio via paint.ImageOp.
// It is owned by a single Shaper and called from one goroutine at a time.
type ftRasterizer struct {
	clean     *ftCleanup
	initTried bool
	faces     map[*gotextfont.Face]*ftFaceEntry
	fontBytes map[*gotextfont.Font][]byte
	glyphs    map[glyphKey]atlasGlyph
	pages     []*atlasPage
	luts      map[color.NRGBA]*[256]color.RGBA
}

func newFTRasterizer() *ftRasterizer {
	return &ftRasterizer{
		faces:     make(map[*gotextfont.Face]*ftFaceEntry),
		fontBytes: make(map[*gotextfont.Font][]byte),
		glyphs:    make(map[glyphKey]atlasGlyph),
		luts:      make(map[color.NRGBA]*[256]color.RGBA),
	}
}

func (r *ftRasterizer) ensureInit() bool {
	if r.clean != nil {
		return true
	}
	if r.initTried {
		return false
	}
	r.initTried = true
	var lib C.FT_Library
	if C.FT_Init_FreeType(&lib) != 0 {
		return false
	}
	r.clean = &ftCleanup{lib: lib}
	runtime.AddCleanup(r, (*ftCleanup).close, r.clean)
	return true
}

func (r *ftRasterizer) openFace(fm *fontscan.FontMap, face *gotextfont.Face) *ftFaceEntry {
	if e, ok := r.faces[face]; ok {
		return e
	}
	e := &ftFaceEntry{failed: true}
	r.faces[face] = e
	if !r.ensureInit() {
		return e
	}

	var ftFace C.FT_Face
	if data, ok := r.fontBytes[face.Font]; ok && len(data) > 0 {
		buf := C.CBytes(data)
		if C.FT_New_Memory_Face(r.clean.lib, (*C.FT_Byte)(buf), C.FT_Long(len(data)), 0, &ftFace) != 0 {
			C.free(buf)
			return e
		}
		r.clean.mu.Lock()
		r.clean.bufs = append(r.clean.bufs, buf)
		r.clean.mu.Unlock()
	} else {
		loc := fm.FontLocation(face.Font)
		if loc.File == "" {
			return e
		}
		cpath := C.CString(loc.File)
		faceIndex := (C.FT_Long(loc.Instance) << 16) | C.FT_Long(loc.Index)
		err := C.FT_New_Face(r.clean.lib, cpath, faceIndex, &ftFace)
		C.free(unsafe.Pointer(cpath))
		if err != 0 {
			return e
		}
	}

	if coords := face.Coords(); len(coords) > 0 {
		ftCoords := make([]C.FT_Fixed, len(coords))
		for i, c := range coords {
			// Convert normalized 2.14 fixed point to FreeType 16.16.
			ftCoords[i] = C.FT_Fixed(c) << 2
		}
		C.ft_set_var_coords(ftFace, C.FT_UInt(len(ftCoords)), &ftCoords[0])
	}

	e.face = ftFace
	e.scalable = C.ft_is_scalable(ftFace) != 0
	e.failed = false
	return e
}

func (r *ftRasterizer) glyph(fm *fontscan.FontMap, g shapedGlyph, col color.NRGBA) atlasGlyph {
	key := glyphKey{
		face: g.face,
		gid:  g.gid,
		ppem: g.ppem,
		col:  col,
	}
	if ag, ok := r.glyphs[key]; ok {
		return ag
	}
	ag := r.rasterize(fm, g, col)
	r.glyphs[key] = ag
	return ag
}

func (r *ftRasterizer) rasterize(fm *fontscan.FontMap, g shapedGlyph, col color.NRGBA) atlasGlyph {
	if g.face == nil || g.ppem <= 0 {
		return atlasGlyph{fallback: true}
	}
	fe := r.openFace(fm, g.face)
	if fe.failed || !fe.scalable {
		return atlasGlyph{fallback: true}
	}

	setSize := C.int(0)
	if fe.ppem != g.ppem {
		setSize = 1
	}
	// FT_LOAD_NO_BITMAP avoids mixing embedded bitmap strikes (such as
	// Fixedsys Excelsior's 'A') with vector outlines on scalable faces.
	loadFlags := C.FT_Int32(C.FT_LOAD_DEFAULT | C.FT_LOAD_NO_BITMAP)

	var left, top, width, rows, pitch, pixelMode C.int
	var buf *C.uchar
	if C.ft_render_glyph_gray(
		fe.face, C.FT_UInt(g.gid), C.FT_F26Dot6(g.ppem), setSize, loadFlags,
		&left, &top, &width, &rows, &pitch, &pixelMode, &buf,
	) != 0 {
		return atlasGlyph{fallback: true}
	}
	fe.ppem = g.ppem

	w, h := int(width), int(rows)
	if w == 0 || h == 0 || buf == nil {
		return atlasGlyph{}
	}
	if w > maxAtlasGlyph || h > maxAtlasGlyph {
		return atlasGlyph{fallback: true}
	}
	if pixelMode != C.FT_PIXEL_MODE_GRAY && pixelMode != C.FT_PIXEL_MODE_MONO {
		return atlasGlyph{fallback: true}
	}

	page, rect := r.alloc(w, h)
	lut := r.colorLUT(col)
	absPitch := int(pitch)
	if absPitch < 0 {
		absPitch = -absPitch
	}
	src := unsafe.Slice((*byte)(unsafe.Pointer(buf)), h*absPitch)

	for row := range h {
		srcRow := row
		if pitch < 0 {
			srcRow = h - 1 - row
		}
		rowBytes := src[srcRow*absPitch : (srcRow+1)*absPitch]
		dstOff := page.img.PixOffset(rect.Min.X, rect.Min.Y+row)
		for x := range w {
			var cov byte
			if pixelMode == C.FT_PIXEL_MODE_GRAY {
				cov = rowBytes[x]
			} else if rowBytes[x/8]&(0x80>>uint(x%8)) != 0 {
				cov = 255
			}
			px := lut[cov]
			page.img.Pix[dstOff+0] = px.R
			page.img.Pix[dstOff+1] = px.G
			page.img.Pix[dstOff+2] = px.B
			page.img.Pix[dstOff+3] = px.A
			dstOff += 4
		}
	}
	page.dirty = true

	return atlasGlyph{
		page: page,
		rect: rect,
		left: int(left),
		top:  int(top),
	}
}

func (r *ftRasterizer) alloc(w, h int) (*atlasPage, image.Rectangle) {
	if n := len(r.pages); n > 0 {
		if rect, ok := r.pages[n-1].alloc(w, h); ok {
			return r.pages[n-1], rect
		}
	}
	if len(r.pages) >= maxAtlasPages {
		// Drop references to old pages and start fresh; any page
		// already referenced in the current frame's op.Ops stays alive
		// until Gio finishes painting that frame.
		r.pages = nil
		clear(r.glyphs)
	}
	p := newAtlasPage()
	r.pages = append(r.pages, p)
	rect, _ := p.alloc(w, h)
	return p, rect
}

func (r *ftRasterizer) colorLUT(col color.NRGBA) *[256]color.RGBA {
	if lut, ok := r.luts[col]; ok {
		return lut
	}
	if len(r.luts) >= 64 {
		clear(r.luts)
	}
	lut := buildColorLUT(col)
	r.luts[col] = &lut
	return &lut
}

// buildColorLUT maps 8-bit FreeType coverage to premultiplied sRGB RGBA pixels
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
