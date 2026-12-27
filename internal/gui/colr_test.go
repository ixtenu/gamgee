//go:build !nogui

package gui

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"math"
	"testing"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/gpu/headless"
	"gioui.org/op"
	gotextfont "github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/font/opentype/tables"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/math/fixed"
)

func TestColrGradientsAndComposite(t *testing.T) {
	// Verify sampleStops extend modes on [0, 1] normalized stops.
	stops := []colrStop{
		{offset: 0, col: colrRGBA{r: 1, a: 1}},
		{offset: 1, col: colrRGBA{b: 1, a: 1}},
	}
	if got := sampleStops(stops, tables.ExtendPad, -0.5); got.r != 1 || got.b != 0 {
		t.Errorf("pad(-0.5) = %+v, want red", got)
	}
	if got := sampleStops(stops, tables.ExtendPad, 1.5); got.r != 0 || got.b != 1 {
		t.Errorf("pad(1.5) = %+v, want blue", got)
	}
	if got := sampleStops(stops, tables.ExtendRepeat, 1.25); math.Abs(got.r-0.75) > 1e-6 || math.Abs(got.b-0.25) > 1e-6 {
		t.Errorf("repeat(1.25) = %+v, want (0.75, 0, 0.25, 1)", got)
	}
	if got := sampleStops(stops, tables.ExtendReflect, 1.25); math.Abs(got.r-0.25) > 1e-6 || math.Abs(got.b-0.75) > 1e-6 {
		t.Errorf("reflect(1.25) = %+v, want (0.25, 0, 0.75, 1)", got)
	}

	// Verify SrcIn, SoftLight, and Clear composite modes.
	red := colrRGBA{r: 1, a: 1}
	halfBlue := colrRGBA{b: 0.5, a: 0.5}
	if got := compositePixel(red, halfBlue, tables.CompositeSrcIn); math.Abs(got.r-0.5) > 1e-6 || math.Abs(got.a-0.5) > 1e-6 {
		t.Errorf("SrcIn = %+v, want (0.5, 0, 0, 0.5)", got)
	}
	if got := compositePixel(red, halfBlue, tables.CompositeClear); got != (colrRGBA{}) {
		t.Errorf("Clear = %+v, want zero", got)
	}
	gray := colrRGBA{r: 0.5, g: 0.5, b: 0.5, a: 1}
	if got := compositePixel(gray, gray, tables.CompositeSoftLight); math.Abs(got.r-0.5) > 1e-6 {
		t.Errorf("SoftLight(0.5, 0.5) = %+v, want 0.5", got)
	}
	if got := compositePixel(colrRGBA{r: 1, a: 1}, colrRGBA{g: 1, a: 1}, tables.CompositeMultiply); got.r != 0 || got.g != 0 || got.a != 1 {
		t.Errorf("Multiply(red, green) = %+v, want black opaque", got)
	}

	// Verify matrix invert and skew sign (OpenType xy = -tan(xSkew)).
	sk := colrSkew(0.25, 0) // 45 deg -> xy = -1
	if math.Abs(sk.xy-(-1)) > 1e-6 || math.Abs(sk.yx) > 1e-6 {
		t.Errorf("skew(45 deg, 0) = %+v, want xy=-1 yx=0", sk)
	}
	m := colrTranslate(10, 20).mul(colrScale(2, 3)).mul(colrRotate(0.25))
	inv, ok := m.invert()
	if !ok {
		t.Fatal("invert failed")
	}
	px, py := m.apply(7, -4)
	qx, qy := inv.apply(px, py)
	if math.Abs(qx-7) > 1e-6 || math.Abs(qy-(-4)) > 1e-6 {
		t.Errorf("inv(m(7,-4)) = (%v, %v), want (7, -4)", qx, qy)
	}
}

// buildSyntheticCOLRFont clones Go Mono and attaches CPAL and COLR tables so
// COLRv0 and COLRv1 rasterization can be tested without depending on system
// fonts.
func buildSyntheticCOLRFont(t *testing.T, colr, cpal []byte) *gotextfont.Face {
	t.Helper()
	ttf := addSFNTTables(t, gomono.TTF, map[string][]byte{
		"COLR": colr,
		"CPAL": cpal,
	})
	face, err := gotextfont.ParseTTF(bytes.NewReader(ttf))
	if err != nil {
		t.Fatalf("ParseTTF: %v", err)
	}
	return face
}

func addSFNTTables(t *testing.T, base []byte, extra map[string][]byte) []byte {
	t.Helper()
	numTables := int(binary.BigEndian.Uint16(base[4:6]))
	type entry struct {
		tag  string
		data []byte
	}
	byTag := make(map[string][]byte, numTables+len(extra))
	for i := range numTables {
		off := 12 + i*16
		tag := string(base[off : off+4])
		tOff := binary.BigEndian.Uint32(base[off+8 : off+12])
		tLen := binary.BigEndian.Uint32(base[off+12 : off+16])
		byTag[tag] = base[tOff : tOff+tLen]
	}
	for tag, data := range extra {
		byTag[tag] = data
	}
	tags := make([]string, 0, len(byTag))
	for tag := range byTag {
		tags = append(tags, tag)
	}
	// OpenType requires table records sorted ascending by tag.
	for i := 1; i < len(tags); i++ {
		for j := i; j > 0 && tags[j] < tags[j-1]; j-- {
			tags[j], tags[j-1] = tags[j-1], tags[j]
		}
	}
	n := len(tags)
	var entrySel uint16
	searchRange := uint16(16)
	for int(searchRange*2) <= n*16 {
		searchRange *= 2
		entrySel++
	}
	rangeShift := uint16(n*16) - searchRange

	var out bytes.Buffer
	out.Write(base[0:4]) // sfntVersion
	binary.Write(&out, binary.BigEndian, uint16(n))
	binary.Write(&out, binary.BigEndian, searchRange)
	binary.Write(&out, binary.BigEndian, entrySel)
	binary.Write(&out, binary.BigEndian, rangeShift)

	dataOff := uint32(12 + n*16)
	var body bytes.Buffer
	for _, tag := range tags {
		d := byTag[tag]
		out.WriteString(tag)
		binary.Write(&out, binary.BigEndian, sfntChecksum(d))
		binary.Write(&out, binary.BigEndian, dataOff+uint32(body.Len()))
		binary.Write(&out, binary.BigEndian, uint32(len(d)))
		body.Write(d)
		for body.Len()%4 != 0 {
			body.WriteByte(0)
		}
	}
	out.Write(body.Bytes())
	return out.Bytes()
}

func sfntChecksum(b []byte) uint32 {
	var sum uint32
	for i := 0; i < len(b); i += 4 {
		var w uint32
		for j := range 4 {
			w <<= 8
			if i+j < len(b) {
				w |= uint32(b[i+j])
			}
		}
		sum += w
	}
	return sum
}

func buildCPAL(colors ...color.NRGBA) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint16(0))           // version
	binary.Write(&b, binary.BigEndian, uint16(len(colors))) // numPaletteEntries
	binary.Write(&b, binary.BigEndian, uint16(1))           // numPalettes
	binary.Write(&b, binary.BigEndian, uint16(len(colors))) // numColorRecords
	binary.Write(&b, binary.BigEndian, uint32(14))          // colorRecordsArrayOffset
	binary.Write(&b, binary.BigEndian, uint16(0))           // colorRecordIndices[0]
	for _, c := range colors {
		b.Write([]byte{c.B, c.G, c.R, c.A})
	}
	return b.Bytes()
}

// buildCOLRv0 builds a COLR version 0 table mapping baseGID to two layered
// glyphs (layer0 with palette index 0, layer1 with foreground 0xFFFF).
func buildCOLRv0(baseGID, layer0, layer1 uint16) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint16(0))  // version
	binary.Write(&b, binary.BigEndian, uint16(1))  // numBaseGlyphRecords
	binary.Write(&b, binary.BigEndian, uint32(14)) // baseGlyphRecordsOffset
	binary.Write(&b, binary.BigEndian, uint32(20)) // layerRecordsOffset
	binary.Write(&b, binary.BigEndian, uint16(2))  // numLayerRecords
	// BaseGlyphRecord
	binary.Write(&b, binary.BigEndian, baseGID)
	binary.Write(&b, binary.BigEndian, uint16(0)) // firstLayerIndex
	binary.Write(&b, binary.BigEndian, uint16(2)) // numLayers
	// LayerRecords
	binary.Write(&b, binary.BigEndian, layer0)
	binary.Write(&b, binary.BigEndian, uint16(0))
	binary.Write(&b, binary.BigEndian, layer1)
	binary.Write(&b, binary.BigEndian, uint16(colrForegroundIndex))
	return b.Bytes()
}

// buildCOLRv1 builds a COLR version 1 table for baseGID containing a
// PaintColrLayers of two PaintGlyphs: one filled with a linear gradient and one
// filled with a radial gradient under a PaintTransform.
func buildCOLRv1(baseGID, shapeGID uint16) []byte {
	// Layout:
	//   0..33  : COLR v1 header (34 bytes)
	//   34..43 : BaseGlyphList (4 + 6 = 10 bytes) -> PaintColrLayers at +10 (file 44)
	//   44..49 : PaintColrLayers (6 bytes: fmt=1, numLayers=2, firstLayerIndex=0)
	//   50..61 : LayerList (4 + 2*4 = 12 bytes) -> layer0 at +12 (file 62), layer1 at +58 (file 108)
	//   62..67 : layer0 PaintGlyph (6 bytes: fmt=10, paintOffset=6 -> file 68, gid)
	//   68..83 : PaintLinearGradient (16 bytes: fmt=4, colorLineOffset=16 -> file 84, p0, p1, p2)
	//   84..107: ColorLine (3 + 2*6 = 15 bytes, padded to 24 -> ends at 108)
	//  108..113: layer1 PaintGlyph (6 bytes: fmt=10, paintOffset=6 -> file 114, gid)
	//  114..120: PaintTransform (7 bytes: fmt=12, paintOffset=31 -> file 145, transformOffset=7 -> file 121)
	//  121..144: Affine2x3 (24 bytes)
	//  145..160: PaintRadialGradient (16 bytes: fmt=6, colorLineOffset=16 -> file 161, c0, r0, c1, r1)
	//  161..175: ColorLine (15 bytes)
	put24 := func(b *bytes.Buffer, v uint32) {
		b.Write([]byte{byte(v >> 16), byte(v >> 8), byte(v)})
	}
	var b bytes.Buffer
	// Header (34 bytes)
	binary.Write(&b, binary.BigEndian, uint16(1))  // version
	binary.Write(&b, binary.BigEndian, uint16(0))  // numBaseGlyphRecords
	binary.Write(&b, binary.BigEndian, uint32(0))  // baseGlyphRecordsOffset
	binary.Write(&b, binary.BigEndian, uint32(0))  // layerRecordsOffset
	binary.Write(&b, binary.BigEndian, uint16(0))  // numLayerRecords
	binary.Write(&b, binary.BigEndian, uint32(34)) // baseGlyphListOffset
	binary.Write(&b, binary.BigEndian, uint32(50)) // layerListOffset
	binary.Write(&b, binary.BigEndian, uint32(0))  // clipListOffset
	binary.Write(&b, binary.BigEndian, uint32(0))  // varIdxMapOffset
	binary.Write(&b, binary.BigEndian, uint32(0))  // itemVariationStoreOffset

	// BaseGlyphList at 34 (10 bytes)
	binary.Write(&b, binary.BigEndian, uint32(1))  // numBaseGlyphPaintRecords
	binary.Write(&b, binary.BigEndian, baseGID)    // glyphID
	binary.Write(&b, binary.BigEndian, uint32(10)) // paintOffset from BaseGlyphList -> 44

	// PaintColrLayers at 44 (6 bytes)
	b.WriteByte(1)                                // format 1
	b.WriteByte(2)                                // numLayers
	binary.Write(&b, binary.BigEndian, uint32(0)) // firstLayerIndex

	// LayerList at 50 (12 bytes)
	binary.Write(&b, binary.BigEndian, uint32(2))  // layerCount
	binary.Write(&b, binary.BigEndian, uint32(12)) // layer 0 -> 62
	binary.Write(&b, binary.BigEndian, uint32(58)) // layer 1 -> 108

	// Layer 0: PaintGlyph at 62 (6 bytes)
	b.WriteByte(10) // format 10
	put24(&b, 6)    // paintOffset -> 68
	binary.Write(&b, binary.BigEndian, shapeGID)

	// PaintLinearGradient at 68 (16 bytes)
	b.WriteByte(4)                                  // format 4
	put24(&b, 16)                                   // colorLineOffset -> 84
	binary.Write(&b, binary.BigEndian, int16(0))    // x0
	binary.Write(&b, binary.BigEndian, int16(0))    // y0
	binary.Write(&b, binary.BigEndian, int16(1200)) // x1
	binary.Write(&b, binary.BigEndian, int16(0))    // y1
	binary.Write(&b, binary.BigEndian, int16(0))    // x2
	binary.Write(&b, binary.BigEndian, int16(1200)) // y2

	// ColorLine at 84 (15 bytes + 9 pad = 24 bytes -> 108)
	b.WriteByte(0)                                   // ExtendPad
	binary.Write(&b, binary.BigEndian, uint16(2))    // numStops
	binary.Write(&b, binary.BigEndian, int16(0))     // stop 0 offset = 0.0
	binary.Write(&b, binary.BigEndian, uint16(0))    // palette index 0
	binary.Write(&b, binary.BigEndian, int16(1<<14)) // alpha = 1.0
	binary.Write(&b, binary.BigEndian, int16(1<<14)) // stop 1 offset = 1.0
	binary.Write(&b, binary.BigEndian, uint16(1))    // palette index 1
	binary.Write(&b, binary.BigEndian, int16(1<<14)) // alpha = 1.0
	b.Write(make([]byte, 9))

	// Layer 1: PaintGlyph at 108 (6 bytes)
	b.WriteByte(10) // format 10
	put24(&b, 6)    // paintOffset -> 114
	binary.Write(&b, binary.BigEndian, shapeGID)

	// PaintTransform at 114 (7 bytes)
	b.WriteByte(12) // format 12
	put24(&b, 31)   // paintOffset -> 145
	put24(&b, 7)    // transformOffset -> 121

	// Affine2x3 at 121 (24 bytes: scale 0.5 around origin, translate (300, 400))
	binary.Write(&b, binary.BigEndian, int32(1<<15))   // xx = 0.5
	binary.Write(&b, binary.BigEndian, int32(0))       // yx = 0
	binary.Write(&b, binary.BigEndian, int32(0))       // xy = 0
	binary.Write(&b, binary.BigEndian, int32(1<<15))   // yy = 0.5
	binary.Write(&b, binary.BigEndian, int32(300<<16)) // dx = 300
	binary.Write(&b, binary.BigEndian, int32(400<<16)) // dy = 400

	// PaintRadialGradient at 145 (16 bytes)
	b.WriteByte(6)                                  // format 6
	put24(&b, 16)                                   // colorLineOffset -> 161
	binary.Write(&b, binary.BigEndian, int16(600))  // x0
	binary.Write(&b, binary.BigEndian, int16(700))  // y0
	binary.Write(&b, binary.BigEndian, uint16(0))   // r0
	binary.Write(&b, binary.BigEndian, int16(600))  // x1
	binary.Write(&b, binary.BigEndian, int16(700))  // y1
	binary.Write(&b, binary.BigEndian, uint16(800)) // r1

	// ColorLine at 161 (15 bytes)
	b.WriteByte(0)                                   // ExtendPad
	binary.Write(&b, binary.BigEndian, uint16(2))    // numStops
	binary.Write(&b, binary.BigEndian, int16(0))     // stop 0 offset = 0.0
	binary.Write(&b, binary.BigEndian, uint16(2))    // palette index 2
	binary.Write(&b, binary.BigEndian, int16(1<<13)) // alpha = 0.5
	binary.Write(&b, binary.BigEndian, int16(1<<14)) // stop 1 offset = 1.0
	binary.Write(&b, binary.BigEndian, uint16(2))    // palette index 2
	binary.Write(&b, binary.BigEndian, int16(0))     // alpha = 0.0
	return b.Bytes()
}

func TestRasterizeCOLRv0AndCOLRv1(t *testing.T) {
	base, err := gotextfont.ParseTTF(bytes.NewReader(gomono.TTF))
	if err != nil {
		t.Fatal(err)
	}
	gidM, ok := base.NominalGlyph('M')
	if !ok {
		t.Fatal("Go Mono missing M")
	}
	gidO, ok := base.NominalGlyph('O')
	if !ok {
		t.Fatal("Go Mono missing O")
	}

	cpal := buildCPAL(
		color.NRGBA{R: 0xFF, G: 0x00, B: 0x00, A: 0xFF}, // 0: red
		color.NRGBA{R: 0x00, G: 0x00, B: 0xFF, A: 0xFF}, // 1: blue
		color.NRGBA{R: 0x00, G: 0xFF, B: 0x00, A: 0xFF}, // 2: green
	)

	t.Run("COLRv0", func(t *testing.T) {
		face := buildSyntheticCOLRFont(t, buildCOLRv0(uint16(gidM), uint16(gidM), uint16(gidO)), cpal)
		if kind := classifyGlyph(face, gidM); kind != glyphColorVector {
			t.Fatalf("classifyGlyph = %v, want glyphColorVector", kind)
		}
		data, ok := face.GlyphData(gidM).(gotextfont.GlyphColor)
		if !ok {
			t.Fatalf("GlyphData = %T, want GlyphColor", face.GlyphData(gidM))
		}
		fg := color.NRGBA{R: 0x00, G: 0xCC, B: 0x00, A: 0xFF}
		cg := rasterizeCOLR(face, gidM, fixed.I(32), fg, data.Paint)
		if cg.size.X <= 0 || cg.size.Y <= 0 {
			t.Fatalf("COLRv0 size = %v, want positive", cg.size)
		}
	})

	t.Run("COLRv1", func(t *testing.T) {
		face := buildSyntheticCOLRFont(t, buildCOLRv1(uint16(gidM), uint16(gidM)), cpal)
		if kind := classifyGlyph(face, gidM); kind != glyphColorVector {
			t.Fatalf("classifyGlyph = %v, want glyphColorVector", kind)
		}
		data, ok := face.GlyphData(gidM).(gotextfont.GlyphColor)
		if !ok {
			t.Fatalf("GlyphData = %T, want GlyphColor", face.GlyphData(gidM))
		}
		cg := rasterizeCOLR(face, gidM, fixed.I(32), color.NRGBA{A: 0xFF}, data.Paint)
		if cg.size.X <= 0 || cg.size.Y <= 0 {
			t.Fatalf("COLRv1 size = %v, want positive", cg.size)
		}

		// Render through Gio headless if available and verify both red
		// and blue gradient endpoints appear in the output.
		win, err := headless.NewWindow(64, 64)
		if err != nil {
			t.Skipf("no off-screen rendering: %v", err)
		}
		defer win.Release()

		shaper := NewShaper(false, gofont.Collection())
		f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(32))
		var ops op.Ops
		f.drawGlyphs(&ops, color.NRGBA{A: 0xFF}, []shapedGlyph{{
			face: face,
			gid:  gidM,
			ppem: fixed.I(32),
			x:    fixed.I(8),
			kind: glyphColorVector,
		}}, 8)
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 64, 64))
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		var sawRed, sawBlue bool
		for y := range 64 {
			for x := range 64 {
				c := img.RGBAAt(x, y)
				if c.R > 150 && c.B < 80 {
					sawRed = true
				}
				if c.B > 150 && c.R < 80 {
					sawBlue = true
				}
			}
		}
		if !sawRed || !sawBlue {
			t.Errorf("COLRv1 rendered pixels: sawRed=%v sawBlue=%v, want both", sawRed, sawBlue)
		}
	})

	t.Run("oversized_clamped_and_upscaled", func(t *testing.T) {
		face := buildSyntheticCOLRFont(t, buildCOLRv1(uint16(gidM), uint16(gidM)), cpal)
		data, ok := face.GlyphData(gidM).(gotextfont.GlyphColor)
		if !ok {
			t.Fatalf("GlyphData = %T, want GlyphColor", face.GlyphData(gidM))
		}
		// 1200 ppem makes the glyph exceed maxColrGlyph (512 px).
		cg := rasterizeCOLR(face, gidM, fixed.I(1200), color.NRGBA{A: 0xFF}, data.Paint)
		if cg.size.X <= 0 || cg.size.Y <= 0 {
			t.Fatalf("oversized COLR glyph produced empty image: %+v", cg)
		}
		if cg.size.X > maxColrGlyph || cg.size.Y > maxColrGlyph {
			t.Errorf("rasterized size %v exceeds maxColrGlyph=%d", cg.size, maxColrGlyph)
		}
		if cg.draw.X <= maxColrGlyph && cg.draw.Y <= maxColrGlyph {
			t.Errorf("expected draw size %v to exceed maxColrGlyph=%d", cg.draw, maxColrGlyph)
		}
	})
}

func TestColrSweepGradient(t *testing.T) {
	stops := []colrStop{
		{offset: 0, col: colrRGBA{r: 1, a: 1}},
		{offset: 1, col: colrRGBA{b: 1, a: 1}},
	}
	sample := func(startDeg, endDeg float64, ext tables.Extend, deg float64) colrRGBA {
		dst := &colrBuf{w: 201, h: 201, pix: make([]colrRGBA, 201*201)}
		(&colrRenderer{}).fillSweepGradient(dst, nil, colrMat{xx: 1, yy: 1}, stops,
			ext, 100.5, 100.5, startDeg/180-1, endDeg/180-1)
		sin, cos := math.Sincos(deg * math.Pi / 180)
		return dst.pix[int(100.5+80*sin)*201+int(100.5+80*cos)]
	}

	// Padded CCW 90..180: red for [0, 90), blue for (180, 360).
	for _, deg := range []float64{5, 20, 45, 85, 185, 270, 310, 350, 355} {
		got := sample(90, 180, tables.ExtendPad, deg)
		if wantBlue := deg > 90; (got.b > 0.5) != wantBlue {
			t.Errorf("pad 90..180 at %v deg: r=%.2f b=%.2f, wantBlue=%v", deg, got.r, got.b, wantBlue)
		}
	}

	// Padded CCW 270..360: red for [0, 270), not blue on [0, 135).
	for _, deg := range []float64{5, 90, 130, 260} {
		got := sample(270, 360, tables.ExtendPad, deg)
		if got.r < 0.9 || got.b > 0.1 {
			t.Errorf("pad 270..360 at %v deg: r=%.2f b=%.2f, want red", deg, got.r, got.b)
		}
	}

	// Padded clockwise 180..90: blue for [0, 90), red for (180, 360).
	for _, deg := range []float64{20, 85, 185, 350} {
		got := sample(180, 90, tables.ExtendPad, deg)
		if wantBlue := deg < 90; (got.b > 0.5) != wantBlue {
			t.Errorf("pad 180..90 at %v deg: r=%.2f b=%.2f, wantBlue=%v", deg, got.r, got.b, wantBlue)
		}
	}

	// Padded 330..400: angles in [0, 330) are before start (red), never
	// wrapped from [360, 400).
	for _, deg := range []float64{10, 35, 180, 325} {
		got := sample(330, 400, tables.ExtendPad, deg)
		if got.r < 0.9 || got.b > 0.1 {
			t.Errorf("pad 330..400 at %v deg: r=%.2f b=%.2f, want red", deg, got.r, got.b)
		}
	}

	// Repeat 10..110: [0, 10) is t in [-0.1, 0) -> repeats to [0.9, 1.0)
	// (mostly blue), with seam at 0/360 rather than at 10 deg.
	if got := sample(10, 110, tables.ExtendRepeat, 5); got.b < 0.8 {
		t.Errorf("repeat 10..110 at 5 deg: r=%.2f b=%.2f, want mostly blue", got.r, got.b)
	}
}

func TestColrRadialGradientEdgeCases(t *testing.T) {
	red := colrRGBA{r: 1, a: 1}
	blue := colrRGBA{b: 1, a: 1}
	id := colrMat{xx: 1, yy: 1}

	t.Run("degenerate_shrinking_concentric", func(t *testing.T) {
		stops := []colrStop{{offset: 0.5, col: red}, {offset: 0.5, col: blue}}
		dst := &colrBuf{w: 100, h: 100, pix: make([]colrRGBA, 100*100)}
		(&colrRenderer{}).fillRadialGradient(dst, nil, id, stops, tables.ExtendPad, 50, 50, 40, 50, 50, 0)
		// r(0.5) = 20.  Inside d < 20 has t > 0.5 (blue); outside d > 20 has t < 0.5 (red).
		inside := dst.pix[50*100+55]
		if inside.b < 0.9 || inside.r > 0.1 {
			t.Errorf("inside shrinking cone: got %+v, want blue", inside)
		}
		outside := dst.pix[50*100+80]
		if outside.r < 0.9 || outside.b > 0.1 {
			t.Errorf("outside shrinking cone: got %+v, want red", outside)
		}
	})

	t.Run("degenerate_eccentric_cone", func(t *testing.T) {
		stops := []colrStop{{offset: 0.5, col: red}, {offset: 0.5, col: blue}}
		dst := &colrBuf{w: 100, h: 100, pix: make([]colrRGBA, 100*100)}
		(&colrRenderer{}).fillRadialGradient(dst, nil, id, stops, tables.ExtendPad, 20, 50, 0, 70, 50, 25)
		// Left of the cone apex (x=5, y=50) is outside the cone and must stay transparent.
		if p := dst.pix[50*100+5]; p.a != 0 {
			t.Errorf("outside eccentric cone painted: got %+v, want transparent", p)
		}
		// Near apex (x=25, y=50) is inside the cone with t < 0.5 -> red.
		if p := dst.pix[50*100+25]; p.r < 0.9 || p.b > 0.1 {
			t.Errorf("before t0 in eccentric cone: got %+v, want red", p)
		}
		// At x=70, y=50 (t >= 0.5) -> blue.
		if p := dst.pix[50*100+70]; p.b < 0.9 || p.r > 0.1 {
			t.Errorf("past t0 in eccentric cone: got %+v, want blue", p)
		}
	})

	t.Run("negative_normalized_radii_with_positive_cone", func(t *testing.T) {
		// r0=0, r1=40 with stops at t0=-2, t1=-1 gives rad0=-80, rad1=-40,
		// both negative but unequal; the valid cone (t >= 2) must still paint blue.
		stops := []colrStop{{offset: -2, col: red}, {offset: -1, col: blue}}
		dst := &colrBuf{w: 100, h: 100, pix: make([]colrRGBA, 100*100)}
		(&colrRenderer{}).fillRadialGradient(dst, nil, id, stops, tables.ExtendPad, 50, 50, 0, 50, 50, 40)
		if p := dst.pix[50*100+60]; p.b < 0.9 || p.r > 0.1 {
			t.Errorf("valid cone with negative stop radii: got %+v, want blue", p)
		}
	})
}

func TestColrSetLumAndSampleStopsSafety(t *testing.T) {
	for _, l := range []float64{-0.01, 1.01} {
		r, g, b := setLum(0.5, 0.5, 0.5, l)
		if math.IsNaN(r) || math.IsNaN(g) || math.IsNaN(b) {
			t.Errorf("setLum(0.5, 0.5, 0.5, %v) produced NaN: (%v, %v, %v)", l, r, g, b)
		}
	}
	if v := clamp01(math.NaN()); v != 0 {
		t.Errorf("clamp01(NaN) = %v, want 0", v)
	}
	stops := []colrStop{
		{offset: 0, col: colrRGBA{r: 1, a: 1}},
		{offset: 1, col: colrRGBA{b: 1, a: 1}},
	}
	if c := sampleStops(stops, tables.Extend(99), -5); c != stops[0].col {
		t.Errorf("sampleStops unknown extend at -5 = %+v, want %+v", c, stops[0].col)
	}
	if c := sampleStops(stops, tables.Extend(99), 5); c != stops[1].col {
		t.Errorf("sampleStops unknown extend at 5 = %+v, want %+v", c, stops[1].col)
	}
}
