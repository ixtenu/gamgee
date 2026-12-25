//go:build !nogui && (!cgo || windows)

package gui

import "github.com/go-text/typesetting/fontscan"

// ftRasterizer rasterizes outline glyphs in pure Go (without cgo or FreeType)
// into the shared 8-bit coverage atlas.  It is owned by a single Shaper and
// called from one goroutine at a time.
type ftRasterizer struct {
	glyphAtlas
}

func newFTRasterizer() *ftRasterizer {
	return &ftRasterizer{glyphAtlas: newGlyphAtlas()}
}

func (r *ftRasterizer) glyph(_ *fontscan.FontMap, g shapedGlyph) atlasGlyph {
	key := glyphKey{
		face: g.face,
		gid:  g.gid,
		ppem: g.ppem,
	}
	if ag, ok := r.glyphs[key]; ok {
		return ag
	}
	ag := r.rasterizeOutline(g)
	r.glyphs[key] = ag
	return ag
}
