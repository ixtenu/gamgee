//go:build !nogui

package gui

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"slices"

	"gioui.org/op/paint"
	gotextfont "github.com/go-text/typesetting/font"
	gotextot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

const (
	colrForegroundIndex = 0xFFFF
	colrNoVarIndex      = 0xFFFFFFFF
	maxColrGlyph        = 512
	maxColrDepth        = 64
	maxColrOps          = 4096
)

type colrKey struct {
	face *gotextfont.Face
	gid  gotextfont.GID
	ppem fixed.Int26_6
	col  color.NRGBA
}

type colrGlyph struct {
	img    paint.ImageOp
	offset image.Point // top-left pixel offset from the glyph baseline origin
	size   image.Point // rasterized image dimensions in pixels
	draw   image.Point // target display dimensions in pixels
}

// colrMat is a 2x3 affine matrix mapping (x, y) to:
//
//	x' = xx*x + xy*y + dx
//	y' = yx*x + yy*y + dy
type colrMat struct {
	xx, yx, xy, yy, dx, dy float64
}

var colrIdentity = colrMat{xx: 1, yy: 1}

func (a colrMat) mul(b colrMat) colrMat {
	return colrMat{
		xx: a.xx*b.xx + a.xy*b.yx,
		yx: a.yx*b.xx + a.yy*b.yx,
		xy: a.xx*b.xy + a.xy*b.yy,
		yy: a.yx*b.xy + a.yy*b.yy,
		dx: a.xx*b.dx + a.xy*b.dy + a.dx,
		dy: a.yx*b.dx + a.yy*b.dy + a.dy,
	}
}

func (m colrMat) apply(x, y float64) (float64, float64) {
	return m.xx*x + m.xy*y + m.dx, m.yx*x + m.yy*y + m.dy
}

func (m colrMat) invert() (colrMat, bool) {
	det := m.xx*m.yy - m.xy*m.yx
	if math.Abs(det) < 1e-12 {
		return colrMat{}, false
	}
	inv := 1 / det
	xx := m.yy * inv
	yx := -m.yx * inv
	xy := -m.xy * inv
	yy := m.xx * inv
	return colrMat{
		xx: xx,
		yx: yx,
		xy: xy,
		yy: yy,
		dx: -(xx*m.dx + xy*m.dy),
		dy: -(yx*m.dx + yy*m.dy),
	}, true
}

func colrTranslate(dx, dy float64) colrMat {
	return colrMat{xx: 1, yy: 1, dx: dx, dy: dy}
}

func colrScale(sx, sy float64) colrMat {
	return colrMat{xx: sx, yy: sy}
}

func colrScaleAround(sx, sy, cx, cy float64) colrMat {
	return colrTranslate(cx, cy).mul(colrScale(sx, sy)).mul(colrTranslate(-cx, -cy))
}

func colrRotate(halfTurns float64) colrMat {
	rad := halfTurns * math.Pi
	s, c := math.Sincos(rad)
	return colrMat{xx: c, yx: s, xy: -s, yy: c}
}

func colrRotateAround(halfTurns, cx, cy float64) colrMat {
	return colrTranslate(cx, cy).mul(colrRotate(halfTurns)).mul(colrTranslate(-cx, -cy))
}

func colrSkew(xHalfTurns, yHalfTurns float64) colrMat {
	// Per the OpenType COLRv1 specification, positive xSkewAngle rotates
	// the y-axis counter-clockwise toward the negative x-axis.
	return colrMat{
		xx: 1,
		yx: math.Tan(yHalfTurns * math.Pi),
		xy: -math.Tan(xHalfTurns * math.Pi),
		yy: 1,
	}
}

func colrSkewAround(xHalfTurns, yHalfTurns, cx, cy float64) colrMat {
	return colrTranslate(cx, cy).mul(colrSkew(xHalfTurns, yHalfTurns)).mul(colrTranslate(-cx, -cy))
}

// colrRGBA is a premultiplied sRGB pixel with channels in [0, 1].
type colrRGBA struct {
	r, g, b, a float64
}

func (c colrRGBA) scale(alpha float64) colrRGBA {
	return colrRGBA{c.r * alpha, c.g * alpha, c.b * alpha, c.a * alpha}
}

// colrBuf holds a premultiplied sRGB canvas during COLR compositing.
type colrBuf struct {
	w, h int
	pix  []colrRGBA
}

func newColrBuf(w, h int) *colrBuf {
	return &colrBuf{w: w, h: h, pix: make([]colrRGBA, w*h)}
}

func (b *colrBuf) toRGBA() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, b.w, b.h))
	for i, c := range b.pix {
		a := clamp01(c.a)
		r := math.Min(clamp01(c.r), a)
		g := math.Min(clamp01(c.g), a)
		bl := math.Min(clamp01(c.b), a)
		off := i * 4
		img.Pix[off+0] = uint8(r*255 + 0.5)
		img.Pix[off+1] = uint8(g*255 + 0.5)
		img.Pix[off+2] = uint8(bl*255 + 0.5)
		img.Pix[off+3] = uint8(a*255 + 0.5)
	}
	return img
}

type colrStop struct {
	offset float64
	col    colrRGBA
}

type colrRenderer struct {
	face   *gotextfont.Face
	coords []tables.Coord
	fg     color.NRGBA
	ops    int
	active map[tables.GlyphID]bool // cycle guard for PaintColrGlyph
}

// rasterizeCOLR renders a COLRv0 or COLRv1 glyph into a premultiplied RGBA
// image ready for Gio.  It returns a zero-sized colrGlyph if nothing is drawn.
func rasterizeCOLR(face *gotextfont.Face, gid gotextfont.GID, ppem fixed.Int26_6, fg color.NRGBA, root tables.PaintTable) colrGlyph {
	if face == nil || root == nil || ppem <= 0 {
		return colrGlyph{}
	}
	upem := face.Upem()
	if upem == 0 {
		return colrGlyph{}
	}
	r := &colrRenderer{
		face:   face,
		coords: face.Coords(),
		fg:     fg,
		active: map[tables.GlyphID]bool{tables.GlyphID(gid): true},
	}

	minX, minY, maxX, maxY, ok := r.bounds(gid, root)
	if !ok || maxX <= minX || maxY <= minY {
		return colrGlyph{}
	}

	scale := float64(ppem) / (64.0 * float64(upem))
	minPx := int(math.Floor(minX * scale))
	maxPx := int(math.Ceil(maxX * scale))
	minPy := int(math.Floor(-maxY * scale))
	maxPy := int(math.Ceil(-minY * scale))
	drawW, drawH := maxPx-minPx, maxPy-minPy
	if drawW <= 0 || drawH <= 0 {
		return colrGlyph{}
	}

	rastW, rastH := drawW, drawH
	filter := paint.FilterNearest
	if drawW > maxColrGlyph || drawH > maxColrGlyph {
		fit := float64(maxColrGlyph) / float64(max(drawW, drawH))
		rastW = min(max(1, int(math.Round(float64(drawW)*fit))), maxColrGlyph)
		rastH = min(max(1, int(math.Round(float64(drawH)*fit))), maxColrGlyph)
		filter = paint.FilterLinear
	}

	sx := float64(rastW) / float64(drawW)
	sy := float64(rastH) / float64(drawH)
	rootMat := colrMat{
		xx: scale * sx,
		yy: -scale * sy,
		dx: -float64(minPx) * sx,
		dy: -float64(minPy) * sy,
	}
	dst := newColrBuf(rastW, rastH)
	r.ops = 0
	r.paint(dst, root, rootMat, 0)

	opImg := paint.NewImageOp(dst.toRGBA())
	opImg.Filter = filter
	return colrGlyph{
		img:    opImg,
		offset: image.Pt(minPx, minPy),
		size:   image.Pt(rastW, rastH),
		draw:   image.Pt(drawW, drawH),
	}
}

func (r *colrRenderer) bounds(gid gotextfont.GID, root tables.PaintTable) (minX, minY, maxX, maxY float64, ok bool) {
	if cb, found := r.face.COLR.ClipList.Search(tables.GlyphID(gid)); found {
		switch box := cb.(type) {
		case tables.ClipBoxFormat1:
			return float64(box.XMin), float64(box.YMin), float64(box.XMax), float64(box.YMax), true
		case tables.ClipBoxFormat2:
			return float64(box.XMin) + r.varDelta(box.VarIndexBase, 0),
				float64(box.YMin) + r.varDelta(box.VarIndexBase, 1),
				float64(box.XMax) + r.varDelta(box.VarIndexBase, 2),
				float64(box.YMax) + r.varDelta(box.VarIndexBase, 3),
				true
		}
	}
	minX, minY = math.Inf(1), math.Inf(1)
	maxX, maxY = math.Inf(-1), math.Inf(-1)
	r.ops = 0
	r.collectBounds(root, colrIdentity, 0, &minX, &minY, &maxX, &maxY, &ok)
	return minX, minY, maxX, maxY, ok
}

func (r *colrRenderer) collectBounds(p tables.PaintTable, m colrMat, depth int, minX, minY, maxX, maxY *float64, ok *bool) {
	if p == nil || depth > maxColrDepth || r.ops >= maxColrOps {
		return
	}
	r.ops++
	switch v := p.(type) {
	case tables.PaintColrLayersResolved:
		for _, layer := range v {
			r.outlineBounds(gotextfont.GID(layer.GlyphID), m, minX, minY, maxX, maxY, ok)
		}
	case tables.PaintColrLayers:
		layers, err := r.face.COLR.LayerList.Resolve(v)
		if err != nil {
			return
		}
		for _, layer := range layers {
			r.collectBounds(layer, m, depth+1, minX, minY, maxX, maxY, ok)
		}
	case tables.PaintGlyph:
		r.outlineBounds(gotextfont.GID(v.GlyphID), m, minX, minY, maxX, maxY, ok)
	case tables.PaintColrGlyph:
		if r.active[v.GlyphID] {
			return
		}
		sub, found := r.face.COLR.Search(v.GlyphID)
		if !found {
			return
		}
		r.active[v.GlyphID] = true
		r.collectBounds(sub, m, depth+1, minX, minY, maxX, maxY, ok)
		delete(r.active, v.GlyphID)
	case tables.PaintComposite:
		r.collectBounds(v.BackdropPaint, m, depth+1, minX, minY, maxX, maxY, ok)
		r.collectBounds(v.SourcePaint, m, depth+1, minX, minY, maxX, maxY, ok)
	default:
		if child, tm, isTrans := r.unwrapTransform(p); isTrans {
			r.collectBounds(child, m.mul(tm), depth+1, minX, minY, maxX, maxY, ok)
		}
	}
}

func (r *colrRenderer) outlineBounds(gid gotextfont.GID, m colrMat, minX, minY, maxX, maxY *float64, ok *bool) {
	ol, found := r.face.GlyphDataOutline(gid)
	if !found || len(ol.Segments) == 0 {
		return
	}
	add := func(pt gotextfont.SegmentPoint) {
		x, y := m.apply(float64(pt.X), float64(pt.Y))
		if x < *minX {
			*minX = x
		}
		if y < *minY {
			*minY = y
		}
		if x > *maxX {
			*maxX = x
		}
		if y > *maxY {
			*maxY = y
		}
		*ok = true
	}
	for _, seg := range ol.Segments {
		switch seg.Op {
		case gotextot.SegmentOpMoveTo, gotextot.SegmentOpLineTo:
			add(seg.Args[0])
		case gotextot.SegmentOpQuadTo:
			add(seg.Args[0])
			add(seg.Args[1])
		case gotextot.SegmentOpCubeTo:
			add(seg.Args[0])
			add(seg.Args[1])
			add(seg.Args[2])
		}
	}
}

func (r *colrRenderer) varDelta(base, offset uint32) float64 {
	if base == colrNoVarIndex || r.face.COLR.ItemVariationStore == nil || len(r.coords) == 0 {
		return 0
	}
	idx := base + offset
	var vsi tables.VariationStoreIndex
	if m := r.face.COLR.VarIndexMap; m != nil && len(m.Map) > 0 {
		if int(idx) >= len(m.Map) {
			vsi = m.Map[len(m.Map)-1]
		} else {
			vsi = m.Map[idx]
		}
	} else {
		vsi = tables.VariationStoreIndex{
			DeltaSetOuter: uint16(idx >> 16),
			DeltaSetInner: uint16(idx),
		}
	}
	return float64(r.face.COLR.ItemVariationStore.GetDelta(vsi, r.coords))
}

func f214(v tables.Fixed214) float64 { return float64(v) / 16384.0 }

func (r *colrRenderer) paletteColor(idx uint16, alpha float64) colrRGBA {
	alpha = clamp01(alpha)
	if idx == colrForegroundIndex {
		a := (float64(r.fg.A) / 255.0) * alpha
		return colrRGBA{
			r: (float64(r.fg.R) / 255.0) * a,
			g: (float64(r.fg.G) / 255.0) * a,
			b: (float64(r.fg.B) / 255.0) * a,
			a: a,
		}
	}
	if len(r.face.CPAL) == 0 || int(idx) >= len(r.face.CPAL[0]) {
		return colrRGBA{}
	}
	c := r.face.CPAL[0][idx]
	a := (float64(c.Alpha) / 255.0) * alpha
	return colrRGBA{
		r: (float64(c.Red) / 255.0) * a,
		g: (float64(c.Green) / 255.0) * a,
		b: (float64(c.Blue) / 255.0) * a,
		a: a,
	}
}

func (r *colrRenderer) unwrapTransform(p tables.PaintTable) (child tables.PaintTable, m colrMat, ok bool) {
	switch v := p.(type) {
	case tables.PaintTransform:
		t := v.Transform
		return v.Paint, colrMat{
			xx: float64(t.Xx), yx: float64(t.Yx),
			xy: float64(t.Xy), yy: float64(t.Yy),
			dx: float64(t.Dx), dy: float64(t.Dy),
		}, true
	case tables.PaintVarTransform:
		t := v.Transform
		b := t.VarIndexBase
		return v.Paint, colrMat{
			xx: float64(t.Xx) + r.varDelta(b, 0)/65536.0,
			yx: float64(t.Yx) + r.varDelta(b, 1)/65536.0,
			xy: float64(t.Xy) + r.varDelta(b, 2)/65536.0,
			yy: float64(t.Yy) + r.varDelta(b, 3)/65536.0,
			dx: float64(t.Dx) + r.varDelta(b, 4)/65536.0,
			dy: float64(t.Dy) + r.varDelta(b, 5)/65536.0,
		}, true
	case tables.PaintTranslate:
		return v.Paint, colrTranslate(float64(v.Dx), float64(v.Dy)), true
	case tables.PaintVarTranslate:
		return v.Paint, colrTranslate(
			float64(v.Dx)+r.varDelta(v.VarIndexBase, 0),
			float64(v.Dy)+r.varDelta(v.VarIndexBase, 1),
		), true
	case tables.PaintScale:
		return v.Paint, colrScale(f214(v.ScaleX), f214(v.ScaleY)), true
	case tables.PaintVarScale:
		return v.Paint, colrScale(
			f214(v.ScaleX)+r.varDelta(v.VarIndexBase, 0)/16384.0,
			f214(v.ScaleY)+r.varDelta(v.VarIndexBase, 1)/16384.0,
		), true
	case tables.PaintScaleAroundCenter:
		return v.Paint, colrScaleAround(f214(v.ScaleX), f214(v.ScaleY), float64(v.CenterX), float64(v.CenterY)), true
	case tables.PaintVarScaleAroundCenter:
		b := v.VarIndexBase
		return v.Paint, colrScaleAround(
			f214(v.ScaleX)+r.varDelta(b, 0)/16384.0,
			f214(v.ScaleY)+r.varDelta(b, 1)/16384.0,
			float64(v.CenterX)+r.varDelta(b, 2),
			float64(v.CenterY)+r.varDelta(b, 3),
		), true
	case tables.PaintScaleUniform:
		s := f214(v.Scale)
		return v.Paint, colrScale(s, s), true
	case tables.PaintVarScaleUniform:
		s := f214(v.Scale) + r.varDelta(v.VarIndexBase, 0)/16384.0
		return v.Paint, colrScale(s, s), true
	case tables.PaintScaleUniformAroundCenter:
		s := f214(v.Scale)
		return v.Paint, colrScaleAround(s, s, float64(v.CenterX), float64(v.CenterY)), true
	case tables.PaintVarScaleUniformAroundCenter:
		b := v.VarIndexBase
		s := f214(v.Scale) + r.varDelta(b, 0)/16384.0
		return v.Paint, colrScaleAround(s, s, float64(v.CenterX)+r.varDelta(b, 1), float64(v.CenterY)+r.varDelta(b, 2)), true
	case tables.PaintRotate:
		return v.Paint, colrRotate(f214(v.Angle)), true
	case tables.PaintVarRotate:
		return v.Paint, colrRotate(f214(v.Angle) + r.varDelta(v.VarIndexBase, 0)/16384.0), true
	case tables.PaintRotateAroundCenter:
		return v.Paint, colrRotateAround(f214(v.Angle), float64(v.CenterX), float64(v.CenterY)), true
	case tables.PaintVarRotateAroundCenter:
		b := v.VarIndexBase
		return v.Paint, colrRotateAround(
			f214(v.Angle)+r.varDelta(b, 0)/16384.0,
			float64(v.CenterX)+r.varDelta(b, 1),
			float64(v.CenterY)+r.varDelta(b, 2),
		), true
	case tables.PaintSkew:
		return v.Paint, colrSkew(f214(v.XSkewAngle), f214(v.YSkewAngle)), true
	case tables.PaintVarSkew:
		b := v.VarIndexBase
		return v.Paint, colrSkew(
			f214(v.XSkewAngle)+r.varDelta(b, 0)/16384.0,
			f214(v.YSkewAngle)+r.varDelta(b, 1)/16384.0,
		), true
	case tables.PaintSkewAroundCenter:
		return v.Paint, colrSkewAround(f214(v.XSkewAngle), f214(v.YSkewAngle), float64(v.CenterX), float64(v.CenterY)), true
	case tables.PaintVarSkewAroundCenter:
		b := v.VarIndexBase
		return v.Paint, colrSkewAround(
			f214(v.XSkewAngle)+r.varDelta(b, 0)/16384.0,
			f214(v.YSkewAngle)+r.varDelta(b, 1)/16384.0,
			float64(v.CenterX)+r.varDelta(b, 2),
			float64(v.CenterY)+r.varDelta(b, 3),
		), true
	default:
		return nil, colrMat{}, false
	}
}

func (r *colrRenderer) paint(dst *colrBuf, p tables.PaintTable, m colrMat, depth int) {
	if p == nil || depth > maxColrDepth || r.ops >= maxColrOps {
		return
	}
	r.ops++
	switch v := p.(type) {
	case tables.PaintColrLayersResolved:
		for _, layer := range v {
			mask := r.rasterizeMask(gotextfont.GID(layer.GlyphID), m, dst.w, dst.h)
			if mask == nil {
				continue
			}
			c := r.paletteColor(layer.PaletteIndex, 1)
			fillMaskSolid(dst, mask, c)
		}
	case tables.PaintColrLayers:
		layers, err := r.face.COLR.LayerList.Resolve(v)
		if err != nil {
			return
		}
		for _, layer := range layers {
			r.paint(dst, layer, m, depth+1)
		}
	case tables.PaintGlyph:
		mask := r.rasterizeMask(gotextfont.GID(v.GlyphID), m, dst.w, dst.h)
		if mask == nil {
			return
		}
		// Unwrap transform chains around the fill paint so gradients
		// transformed inside a PaintGlyph (such as elliptical radial
		// gradients) still use the direct masked fill path.
		inner := v.Paint
		pm := m
		innerDepth := depth + 1
		for innerDepth <= maxColrDepth {
			child, tm, ok := r.unwrapTransform(inner)
			if !ok {
				break
			}
			pm = pm.mul(tm)
			inner = child
			innerDepth++
		}
		if r.fillLeaf(dst, mask, inner, pm) {
			return
		}
		tmp := newColrBuf(dst.w, dst.h)
		r.paint(tmp, inner, pm, innerDepth)
		for i, a := range mask {
			if a == 0 {
				continue
			}
			src := tmp.pix[i].scale(float64(a) / 255.0)
			dst.pix[i] = blendSrcOver(src, dst.pix[i])
		}
	case tables.PaintColrGlyph:
		if r.active[v.GlyphID] {
			return
		}
		sub, found := r.face.COLR.Search(v.GlyphID)
		if !found {
			return
		}
		r.active[v.GlyphID] = true
		r.paint(dst, sub, m, depth+1)
		delete(r.active, v.GlyphID)
	case tables.PaintComposite:
		bd := newColrBuf(dst.w, dst.h)
		r.paint(bd, v.BackdropPaint, m, depth+1)
		src := newColrBuf(dst.w, dst.h)
		r.paint(src, v.SourcePaint, m, depth+1)
		for i := range dst.pix {
			out := compositePixel(src.pix[i], bd.pix[i], v.CompositeMode)
			dst.pix[i] = blendSrcOver(out, dst.pix[i])
		}
	default:
		if child, tm, ok := r.unwrapTransform(p); ok {
			r.paint(dst, child, m.mul(tm), depth+1)
			return
		}
		r.fillLeaf(dst, nil, p, m)
	}
}

// fillLeaf paints a solid or gradient leaf onto dst, masked by mask (or across
// the full canvas if mask is nil).  It reports whether p was a leaf paint.
func (r *colrRenderer) fillLeaf(dst *colrBuf, mask []uint8, p tables.PaintTable, m colrMat) bool {
	switch v := p.(type) {
	case tables.PaintSolid:
		fillMaskSolid(dst, mask, r.paletteColor(v.PaletteIndex, f214(v.Alpha)))
		return true
	case tables.PaintVarSolid:
		a := f214(v.Alpha) + r.varDelta(v.VarIndexBase, 0)/16384.0
		fillMaskSolid(dst, mask, r.paletteColor(v.PaletteIndex, a))
		return true
	case tables.PaintLinearGradient:
		stops := r.resolveStops(v.ColorLine.ColorStops)
		r.fillLinearGradient(dst, mask, m, stops, v.ColorLine.Extend,
			float64(v.X0), float64(v.Y0), float64(v.X1), float64(v.Y1), float64(v.X2), float64(v.Y2))
		return true
	case tables.PaintVarLinearGradient:
		b := v.VarIndexBase
		stops := r.resolveVarStops(v.ColorLine.ColorStops)
		r.fillLinearGradient(dst, mask, m, stops, v.ColorLine.Extend,
			float64(v.X0)+r.varDelta(b, 0), float64(v.Y0)+r.varDelta(b, 1),
			float64(v.X1)+r.varDelta(b, 2), float64(v.Y1)+r.varDelta(b, 3),
			float64(v.X2)+r.varDelta(b, 4), float64(v.Y2)+r.varDelta(b, 5))
		return true
	case tables.PaintRadialGradient:
		stops := r.resolveStops(v.ColorLine.ColorStops)
		r.fillRadialGradient(dst, mask, m, stops, v.ColorLine.Extend,
			float64(v.X0), float64(v.Y0), float64(v.Radius0),
			float64(v.X1), float64(v.Y1), float64(v.Radius1))
		return true
	case tables.PaintVarRadialGradient:
		b := v.VarIndexBase
		stops := r.resolveVarStops(v.ColorLine.ColorStops)
		r.fillRadialGradient(dst, mask, m, stops, v.ColorLine.Extend,
			float64(v.X0)+r.varDelta(b, 0), float64(v.Y0)+r.varDelta(b, 1), float64(v.Radius0)+r.varDelta(b, 2),
			float64(v.X1)+r.varDelta(b, 3), float64(v.Y1)+r.varDelta(b, 4), float64(v.Radius1)+r.varDelta(b, 5))
		return true
	case tables.PaintSweepGradient:
		stops := r.resolveStops(v.ColorLine.ColorStops)
		r.fillSweepGradient(dst, mask, m, stops, v.ColorLine.Extend,
			float64(v.CenterX), float64(v.CenterY), f214(v.StartAngle), f214(v.EndAngle))
		return true
	case tables.PaintVarSweepGradient:
		b := v.VarIndexBase
		stops := r.resolveVarStops(v.ColorLine.ColorStops)
		r.fillSweepGradient(dst, mask, m, stops, v.ColorLine.Extend,
			float64(v.CenterX)+r.varDelta(b, 0), float64(v.CenterY)+r.varDelta(b, 1),
			f214(v.StartAngle)+r.varDelta(b, 2)/16384.0, f214(v.EndAngle)+r.varDelta(b, 3)/16384.0)
		return true
	default:
		return false
	}
}

func (r *colrRenderer) rasterizeMask(gid gotextfont.GID, m colrMat, w, h int) []uint8 {
	ol, found := r.face.GlyphDataOutline(gid)
	if !found || len(ol.Segments) == 0 {
		return nil
	}
	var rast vector.Rasterizer
	rast.Reset(w, h)
	rast.DrawOp = draw.Src
	pt := func(p gotextfont.SegmentPoint) (float32, float32) {
		x, y := m.apply(float64(p.X), float64(p.Y))
		return float32(x), float32(y)
	}
	inContour := false
	for _, seg := range ol.Segments {
		switch seg.Op {
		case gotextot.SegmentOpMoveTo:
			if inContour {
				rast.ClosePath()
			}
			x, y := pt(seg.Args[0])
			rast.MoveTo(x, y)
			inContour = true
		case gotextot.SegmentOpLineTo:
			x, y := pt(seg.Args[0])
			rast.LineTo(x, y)
		case gotextot.SegmentOpQuadTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			rast.QuadTo(x1, y1, x2, y2)
		case gotextot.SegmentOpCubeTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			x3, y3 := pt(seg.Args[2])
			rast.CubeTo(x1, y1, x2, y2, x3, y3)
		}
	}
	if inContour {
		rast.ClosePath()
	}
	alpha := image.NewAlpha(image.Rect(0, 0, w, h))
	rast.Draw(alpha, alpha.Bounds(), image.Opaque, image.Point{})
	return alpha.Pix
}

func fillMaskSolid(dst *colrBuf, mask []uint8, c colrRGBA) {
	if c.a == 0 {
		return
	}
	if mask == nil {
		for i := range dst.pix {
			dst.pix[i] = blendSrcOver(c, dst.pix[i])
		}
		return
	}
	for i, a := range mask {
		if a == 0 {
			continue
		}
		dst.pix[i] = blendSrcOver(c.scale(float64(a)/255.0), dst.pix[i])
	}
}

func (r *colrRenderer) resolveStops(raw []tables.ColorStop) []colrStop {
	if len(raw) == 0 {
		return nil
	}
	stops := make([]colrStop, len(raw))
	for i, s := range raw {
		stops[i] = colrStop{
			offset: f214(s.StopOffset),
			col:    r.paletteColor(s.PaletteIndex, f214(s.Alpha)),
		}
	}
	slices.SortStableFunc(stops, func(a, b colrStop) int {
		switch {
		case a.offset < b.offset:
			return -1
		case a.offset > b.offset:
			return 1
		default:
			return 0
		}
	})
	return stops
}

func (r *colrRenderer) resolveVarStops(raw []tables.VarColorStop) []colrStop {
	if len(raw) == 0 {
		return nil
	}
	stops := make([]colrStop, len(raw))
	for i, s := range raw {
		off := f214(s.StopOffset) + r.varDelta(s.VarIndexBase, 0)/16384.0
		a := f214(s.Alpha) + r.varDelta(s.VarIndexBase, 1)/16384.0
		stops[i] = colrStop{
			offset: off,
			col:    r.paletteColor(s.PaletteIndex, a),
		}
	}
	slices.SortStableFunc(stops, func(a, b colrStop) int {
		switch {
		case a.offset < b.offset:
			return -1
		case a.offset > b.offset:
			return 1
		default:
			return 0
		}
	})
	return stops
}

// normalizeStops maps sorted stops into [0, 1], returning the original [t0, t1]
// span.  When all stops share one offset, span is 0.
func normalizeStops(stops []colrStop) (norm []colrStop, t0, t1 float64) {
	t0 = stops[0].offset
	t1 = stops[len(stops)-1].offset
	span := t1 - t0
	norm = make([]colrStop, len(stops))
	for i, s := range stops {
		u := 0.0
		if span != 0 {
			u = (s.offset - t0) / span
		}
		norm[i] = colrStop{offset: u, col: s.col}
	}
	return norm, t0, t1
}

// sampleStops evaluates a normalized [0, 1] color line with the given extend
// mode.
func sampleStops(stops []colrStop, extend tables.Extend, t float64) colrRGBA {
	if len(stops) == 0 {
		return colrRGBA{}
	}
	if len(stops) == 1 {
		return stops[0].col
	}
	switch extend {
	case tables.ExtendRepeat:
		t = t - math.Floor(t)
	case tables.ExtendReflect:
		t = math.Mod(t, 2)
		if t < 0 {
			t += 2
		}
		if t > 1 {
			t = 2 - t
		}
	default: // tables.ExtendPad
		if t <= 0 {
			return stops[0].col
		}
		if t >= 1 {
			return stops[len(stops)-1].col
		}
	}
	for i := 0; i < len(stops)-1; i++ {
		a, b := stops[i], stops[i+1]
		if t <= b.offset {
			d := b.offset - a.offset
			if d <= 0 {
				return b.col
			}
			f := (t - a.offset) / d
			return colrRGBA{
				r: a.col.r + (b.col.r-a.col.r)*f,
				g: a.col.g + (b.col.g-a.col.g)*f,
				b: a.col.b + (b.col.b-a.col.b)*f,
				a: a.col.a + (b.col.a-a.col.a)*f,
			}
		}
	}
	return stops[len(stops)-1].col
}

func (r *colrRenderer) fillLinearGradient(dst *colrBuf, mask []uint8, m colrMat, stops []colrStop, extend tables.Extend, x0, y0, x1, y1, x2, y2 float64) {
	if len(stops) == 0 {
		return
	}
	inv, ok := m.invert()
	if !ok {
		return
	}
	// Project (p1 - p0) onto the normal to (p2 - p0) to form the color
	// line vector p3 - p0.
	nx, ny := -(y2 - y0), x2-x0
	n2 := nx*nx + ny*ny
	if n2 < 1e-12 {
		return
	}
	proj := ((x1-x0)*nx + (y1-y0)*ny) / n2
	dx, dy := nx*proj, ny*proj
	if dx*dx+dy*dy < 1e-12 {
		return
	}
	norm, t0, t1 := normalizeStops(stops)
	if len(stops) == 1 {
		fillMaskSolid(dst, mask, stops[0].col)
		return
	}
	if t0 == t1 {
		if extend != tables.ExtendPad {
			return
		}
		// Degenerate color line under Pad: step at t0.
		ax, ay := x0+t0*dx, y0+t0*dy
		fillMaskFunc(dst, mask, func(px, py float64) (colrRGBA, bool) {
			lx, ly := inv.apply(px, py)
			if (lx-ax)*dx+(ly-ay)*dy < 0 {
				return stops[0].col, true
			}
			return stops[len(stops)-1].col, true
		})
		return
	}
	ax, ay := x0+t0*dx, y0+t0*dy
	vx, vy := (t1-t0)*dx, (t1-t0)*dy
	v2 := vx*vx + vy*vy
	if v2 < 1e-12 {
		return
	}
	fillMaskFunc(dst, mask, func(px, py float64) (colrRGBA, bool) {
		lx, ly := inv.apply(px, py)
		t := ((lx-ax)*vx + (ly-ay)*vy) / v2
		return sampleStops(norm, extend, t), true
	})
}

func solveRadialCone(lx, ly, cx0, cy0, rad0, cdx, cdy, dr, a float64) (float64, bool) {
	pdx, pdy := lx-cx0, ly-cy0
	bp := pdx*cdx + pdy*cdy + rad0*dr
	c := pdx*pdx + pdy*pdy - rad0*rad0

	if math.Abs(a) < 1e-12 {
		if math.Abs(bp) < 1e-12 {
			return 0, false
		}
		t := c / (2 * bp)
		if rad0+t*dr < 0 {
			return 0, false
		}
		return t, true
	}
	disc := bp*bp - a*c
	if disc < 0 {
		return 0, false
	}
	sq := math.Sqrt(disc)
	tHi := (bp + sq) / a
	tLo := (bp - sq) / a
	if tLo > tHi {
		tHi, tLo = tLo, tHi
	}
	switch {
	case rad0+tHi*dr >= 0:
		return tHi, true
	case rad0+tLo*dr >= 0:
		return tLo, true
	default:
		return 0, false
	}
}

func (r *colrRenderer) fillRadialGradient(dst *colrBuf, mask []uint8, m colrMat, stops []colrStop, extend tables.Extend, x0, y0, r0, x1, y1, r1 float64) {
	if len(stops) == 0 {
		return
	}
	if x0 == x1 && y0 == y1 && r0 == r1 {
		return
	}
	inv, ok := m.invert()
	if !ok {
		return
	}
	norm, t0, t1 := normalizeStops(stops)
	if len(stops) > 1 && t0 == t1 {
		if extend != tables.ExtendPad {
			return
		}
		if r0 < 0 && r1 < 0 && r0 == r1 {
			return
		}
		// Single-offset multi-stop radial cone under Pad: solve the
		// unnormalized cone so eccentric and shrinking cones paint only
		// inside the cone and step across t0 in the right direction.
		cdx, cdy := x1-x0, y1-y0
		dr := r1 - r0
		a := cdx*cdx + cdy*cdy - dr*dr
		fillMaskFunc(dst, mask, func(px, py float64) (colrRGBA, bool) {
			lx, ly := inv.apply(px, py)
			t, ok := solveRadialCone(lx, ly, x0, y0, r0, cdx, cdy, dr, a)
			if !ok {
				return colrRGBA{}, false
			}
			if t < t0 {
				return stops[0].col, true
			}
			return stops[len(stops)-1].col, true
		})
		return
	}

	cx0, cy0, rad0 := x0, y0, r0
	cx1, cy1, rad1 := x1, y1, r1
	if len(stops) > 1 {
		cx0, cy0 = x0+t0*(x1-x0), y0+t0*(y1-y0)
		rad0 = r0 + t0*(r1-r0)
		cx1, cy1 = x0+t1*(x1-x0), y0+t1*(y1-y0)
		rad1 = r0 + t1*(r1-r0)
	}
	if rad0 < 0 && rad1 < 0 && rad0 == rad1 {
		return
	}

	cdx, cdy := cx1-cx0, cy1-cy0
	dr := rad1 - rad0
	a := cdx*cdx + cdy*cdy - dr*dr

	fillMaskFunc(dst, mask, func(px, py float64) (colrRGBA, bool) {
		lx, ly := inv.apply(px, py)
		t, ok := solveRadialCone(lx, ly, cx0, cy0, rad0, cdx, cdy, dr, a)
		if !ok {
			return colrRGBA{}, false
		}
		return sampleStops(norm, extend, t), true
	})
}

func (r *colrRenderer) fillSweepGradient(dst *colrBuf, mask []uint8, m colrMat, stops []colrStop, extend tables.Extend, cx, cy, startHalf, endHalf float64) {
	if len(stops) == 0 {
		return
	}
	inv, ok := m.invert()
	if !ok {
		return
	}
	// In OpenType COLRv1, sweep angles add 1.0 to the F2DOT14 value and
	// multiply by 180 degrees counter-clockwise from the positive x-axis.
	a0 := (startHalf + 1.0) * math.Pi
	a1 := (endHalf + 1.0) * math.Pi
	if a0 == a1 {
		return
	}
	norm, t0, t1 := normalizeStops(stops)
	if len(stops) == 1 {
		fillMaskSolid(dst, mask, stops[0].col)
		return
	}
	if t0 == t1 {
		if extend != tables.ExtendPad {
			return
		}
		sa := a0 + t0*(a1-a0)
		dir := a1 - a0
		const twoPi = 2 * math.Pi
		fillMaskFunc(dst, mask, func(px, py float64) (colrRGBA, bool) {
			lx, ly := inv.apply(px, py)
			if lx == cx && ly == cy {
				return colrRGBA{}, false
			}
			ang := math.Atan2(ly-cy, lx-cx)
			if ang < 0 {
				ang += twoPi
			}
			if ang >= twoPi {
				ang = 0
			}
			if (ang-sa)*dir < 0 {
				return stops[0].col, true
			}
			return stops[len(stops)-1].col, true
		})
		return
	}
	sa := a0 + t0*(a1-a0)
	ea := a0 + t1*(a1-a0)
	span := ea - sa
	if math.Abs(span) < 1e-12 {
		return
	}
	// OpenType COLRv1 samples the circular arc over [0, 2*pi) directly along
	// the color line, with the seam at 0/360 degrees rather than wrapping
	// angles modulo 2*pi around sa.
	const twoPi = 2 * math.Pi
	fillMaskFunc(dst, mask, func(px, py float64) (colrRGBA, bool) {
		lx, ly := inv.apply(px, py)
		if lx == cx && ly == cy {
			return colrRGBA{}, false
		}
		ang := math.Atan2(ly-cy, lx-cx)
		if ang < 0 {
			ang += twoPi
		}
		if ang >= twoPi {
			ang = 0
		}
		return sampleStops(norm, extend, (ang-sa)/span), true
	})
}

func fillMaskFunc(dst *colrBuf, mask []uint8, eval func(px, py float64) (colrRGBA, bool)) {
	for y := range dst.h {
		py := float64(y) + 0.5
		row := y * dst.w
		for x := range dst.w {
			i := row + x
			cov := 1.0
			if mask != nil {
				if mask[i] == 0 {
					continue
				}
				cov = float64(mask[i]) / 255.0
			}
			c, ok := eval(float64(x)+0.5, py)
			if !ok || c.a == 0 {
				continue
			}
			dst.pix[i] = blendSrcOver(c.scale(cov), dst.pix[i])
		}
	}
}

func blendSrcOver(s, d colrRGBA) colrRGBA {
	inv := 1 - s.a
	return colrRGBA{
		r: s.r + d.r*inv,
		g: s.g + d.g*inv,
		b: s.b + d.b*inv,
		a: s.a + d.a*inv,
	}
}

// compositePixel combines premultiplied sRGB source s and backdrop d using the
// COLRv1 CompositeMode (Porter-Duff and W3C Compositing & Blending Level 1).
func compositePixel(s, d colrRGBA, mode tables.CompositeMode) colrRGBA {
	switch mode {
	case tables.CompositeClear:
		return colrRGBA{}
	case tables.CompositeSrc:
		return s
	case tables.CompositeDest:
		return d
	case tables.CompositeSrcOver:
		return blendSrcOver(s, d)
	case tables.CompositeDestOver:
		return blendSrcOver(d, s)
	case tables.CompositeSrcIn:
		return s.scale(d.a)
	case tables.CompositeDestIn:
		return d.scale(s.a)
	case tables.CompositeSrcOut:
		return s.scale(1 - d.a)
	case tables.CompositeDestOut:
		return d.scale(1 - s.a)
	case tables.CompositeSrcAtop:
		return colrRGBA{
			r: s.r*d.a + d.r*(1-s.a),
			g: s.g*d.a + d.g*(1-s.a),
			b: s.b*d.a + d.b*(1-s.a),
			a: d.a,
		}
	case tables.CompositeDestAtop:
		return colrRGBA{
			r: d.r*s.a + s.r*(1-d.a),
			g: d.g*s.a + s.g*(1-d.a),
			b: d.b*s.a + s.b*(1-d.a),
			a: s.a,
		}
	case tables.CompositeXor:
		return colrRGBA{
			r: s.r*(1-d.a) + d.r*(1-s.a),
			g: s.g*(1-d.a) + d.g*(1-s.a),
			b: s.b*(1-d.a) + d.b*(1-s.a),
			a: s.a*(1-d.a) + d.a*(1-s.a),
		}
	case tables.CompositePlus:
		return colrRGBA{
			r: clamp01(s.r + d.r),
			g: clamp01(s.g + d.g),
			b: clamp01(s.b + d.b),
			a: clamp01(s.a + d.a),
		}
	}

	// Separable and non-separable blend modes operate on unpremultiplied
	// channels, then combine as:
	//   co = (1-ab)*as*Cs + (1-as)*ab*Cb + as*ab*B(Cb, Cs)
	if s.a == 0 {
		return d
	}
	if d.a == 0 {
		return s
	}
	sr, sg, sb := clamp01(s.r/s.a), clamp01(s.g/s.a), clamp01(s.b/s.a)
	dr, dg, db := clamp01(d.r/d.a), clamp01(d.g/d.a), clamp01(d.b/d.a)
	var br, bg, bb float64
	switch mode {
	case tables.CompositeHslHue:
		tr, tg, tb := setSat(sr, sg, sb, sat(dr, dg, db))
		br, bg, bb = setLum(tr, tg, tb, lum(dr, dg, db))
	case tables.CompositeHslSaturation:
		tr, tg, tb := setSat(dr, dg, db, sat(sr, sg, sb))
		br, bg, bb = setLum(tr, tg, tb, lum(dr, dg, db))
	case tables.CompositeHslColor:
		br, bg, bb = setLum(sr, sg, sb, lum(dr, dg, db))
	case tables.CompositeHslLuminosity:
		br, bg, bb = setLum(dr, dg, db, lum(sr, sg, sb))
	default:
		br = blendChannel(dr, sr, mode)
		bg = blendChannel(dg, sg, mode)
		bb = blendChannel(db, sb, mode)
	}
	sa, da := s.a, d.a
	return colrRGBA{
		r: (1-da)*s.r + (1-sa)*d.r + sa*da*br,
		g: (1-da)*s.g + (1-sa)*d.g + sa*da*bg,
		b: (1-da)*s.b + (1-sa)*d.b + sa*da*bb,
		a: sa + da - sa*da,
	}
}

func blendChannel(cb, cs float64, mode tables.CompositeMode) float64 {
	switch mode {
	case tables.CompositeMultiply:
		return cb * cs
	case tables.CompositeScreen:
		return cb + cs - cb*cs
	case tables.CompositeOverlay:
		return hardLight(cs, cb)
	case tables.CompositeDarken:
		return math.Min(cb, cs)
	case tables.CompositeLighten:
		return math.Max(cb, cs)
	case tables.CompositeColorDodge:
		if cb == 0 {
			return 0
		}
		if cs >= 1 {
			return 1
		}
		return math.Min(1, cb/(1-cs))
	case tables.CompositeColorBurn:
		if cb >= 1 {
			return 1
		}
		if cs == 0 {
			return 0
		}
		return 1 - math.Min(1, (1-cb)/cs)
	case tables.CompositeHardLight:
		return hardLight(cb, cs)
	case tables.CompositeSoftLight:
		if cs <= 0.5 {
			return cb - (1-2*cs)*cb*(1-cb)
		}
		var d float64
		if cb <= 0.25 {
			d = ((16*cb-12)*cb + 4) * cb
		} else {
			d = math.Sqrt(cb)
		}
		return cb + (2*cs-1)*(d-cb)
	case tables.CompositeDifference:
		return math.Abs(cb - cs)
	case tables.CompositeExclusion:
		return cb + cs - 2*cb*cs
	default:
		return cs
	}
}

func hardLight(cb, cs float64) float64 {
	if cs <= 0.5 {
		return cb * (2 * cs)
	}
	s := 2*cs - 1
	return cb + s - cb*s
}

func lum(r, g, b float64) float64 {
	return 0.3*r + 0.59*g + 0.11*b
}

func sat(r, g, b float64) float64 {
	return math.Max(r, math.Max(g, b)) - math.Min(r, math.Min(g, b))
}

func setLum(r, g, b, l float64) (float64, float64, float64) {
	d := l - lum(r, g, b)
	r, g, b = r+d, g+d, b+d
	nl := lum(r, g, b)
	n := math.Min(r, math.Min(g, b))
	x := math.Max(r, math.Max(g, b))
	if n < 0 {
		if denom := nl - n; denom > 0 {
			r = nl + (r-nl)*nl/denom
			g = nl + (g-nl)*nl/denom
			b = nl + (b-nl)*nl/denom
		} else {
			r, g, b = 0, 0, 0
		}
	}
	if x > 1 {
		if denom := x - nl; denom > 0 {
			r = nl + (r-nl)*(1-nl)/denom
			g = nl + (g-nl)*(1-nl)/denom
			b = nl + (b-nl)*(1-nl)/denom
		} else {
			r, g, b = 1, 1, 1
		}
	}
	return r, g, b
}

func setSat(r, g, b, s float64) (float64, float64, float64) {
	c := [3]float64{r, g, b}
	iMin, iMid, iMax := 0, 1, 2
	if c[iMin] > c[iMid] {
		iMin, iMid = iMid, iMin
	}
	if c[iMid] > c[iMax] {
		iMid, iMax = iMax, iMid
	}
	if c[iMin] > c[iMid] {
		iMin, iMid = iMid, iMin
	}
	if c[iMax] > c[iMin] {
		c[iMid] = ((c[iMid] - c[iMin]) * s) / (c[iMax] - c[iMin])
		c[iMax] = s
	} else {
		c[iMid] = 0
		c[iMax] = 0
	}
	c[iMin] = 0
	return c[0], c[1], c[2]
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
