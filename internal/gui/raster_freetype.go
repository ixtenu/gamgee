//go:build !nogui && cgo && !windows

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
	"runtime"
	"sync"
	"unsafe"

	gotextfont "github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/fontscan"
	"golang.org/x/image/math/fixed"
)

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

// ftRasterizer rasterizes hinted outline glyphs with FreeType and packs their
// 8-bit coverage bitmaps into shelf-allocated atlas pages in memory.  It is
// owned by a single Shaper and called from one goroutine at a time.
type ftRasterizer struct {
	glyphAtlas
	clean     *ftCleanup
	initTried bool
	faces     map[*gotextfont.Face]*ftFaceEntry
}

func newFTRasterizer() *ftRasterizer {
	return &ftRasterizer{
		glyphAtlas: newGlyphAtlas(),
		faces:      make(map[*gotextfont.Face]*ftFaceEntry),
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

func (r *ftRasterizer) glyph(fm *fontscan.FontMap, g shapedGlyph) atlasGlyph {
	key := glyphKey{
		face: g.face,
		gid:  g.gid,
		ppem: g.ppem,
	}
	if ag, ok := r.glyphs[key]; ok {
		return ag
	}
	ag := r.rasterize(fm, g)
	r.glyphs[key] = ag
	return ag
}

func (r *ftRasterizer) rasterize(fm *fontscan.FontMap, g shapedGlyph) atlasGlyph {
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
		if pixelMode == C.FT_PIXEL_MODE_GRAY {
			copy(page.img.Pix[dstOff:dstOff+w], rowBytes[:w])
		} else {
			for x := range w {
				if rowBytes[x/8]&(0x80>>uint(x%8)) != 0 {
					page.img.Pix[dstOff+x] = 255
				}
			}
		}
	}

	return atlasGlyph{
		page: page,
		rect: rect,
		left: int(left),
		top:  int(top),
	}
}
