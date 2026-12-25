//go:build !nogui

package gui

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/gpu/headless"
	"gioui.org/op"
	"gioui.org/op/paint"
	"golang.org/x/image/math/fixed"

	"github.com/ixtenu/gamgee/internal/frame"
)

func TestBuiltInGoFontsFreeType(t *testing.T) {
	col := gofont.Collection()
	shaper := NewShaper(false, col)
	if len(shaper.ft.fontBytes) != len(col) {
		for _, ff := range col {
			if builtInFontBytes(ff.Font) == nil {
				t.Errorf("unmatched gofont face: Typeface=%q Style=%v Weight=%v", ff.Font.Typeface, ff.Font.Style, ff.Font.Weight)
			}
		}
		t.Fatalf("fontBytes has %d entries, want %d (every gofont face)", len(shaper.ft.fontBytes), len(col))
	}
	for _, ff := range col {
		f := NewFont(shaper, ff.Font, fixed.I(16))
		g := f.lookup([]rune{'M'})
		if len(g.gs) != 1 {
			t.Fatalf("%+v: lookup('M') produced %d glyphs, want 1", ff.Font, len(g.gs))
		}
		ag := shaper.ft.glyph(shaper.fontMap, g.gs[0])
		if ag.fallback || ag.page == nil || ag.rect.Empty() {
			t.Errorf("%+v: FreeType failed to rasterize 'M': %+v", ff.Font, ag)
		}
	}
}

func TestPureGoRasterizeOutline(t *testing.T) {
	col := gofont.Collection()
	shaper := NewShaper(false, col)
	atlas := newGlyphAtlas()
	for _, ff := range col {
		f := NewFont(shaper, ff.Font, fixed.I(16))
		g := f.lookup([]rune{'M'})
		if len(g.gs) != 1 {
			t.Fatalf("%+v: lookup('M') produced %d glyphs, want 1", ff.Font, len(g.gs))
		}
		ag := atlas.rasterizeOutline(g.gs[0])
		if ag.fallback || ag.page == nil || ag.rect.Empty() || ag.top <= 0 {
			t.Errorf("%+v: rasterizeOutline('M') = %+v, want non-empty glyph above baseline", ff.Font, ag)
			continue
		}
		nonzero := 0
		for y := ag.rect.Min.Y; y < ag.rect.Max.Y; y++ {
			for x := ag.rect.Min.X; x < ag.rect.Max.X; x++ {
				if ag.page.img.AlphaAt(x, y).A > 0 {
					nonzero++
				}
			}
		}
		if nonzero == 0 {
			t.Errorf("%+v: rasterizeOutline('M') produced an all-zero bitmap", ff.Font)
		}
	}
}

func TestColorLUT(t *testing.T) {
	black := color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0xFF}
	white := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	menu := color.NRGBA{R: 0xEA, G: 0xFF, B: 0xEA, A: 0xFF}

	for _, c := range []color.NRGBA{black, white, menu} {
		lut := buildColorLUT(c)
		if lut[0] != (color.RGBA{}) {
			t.Errorf("%v: lut[0] = %v, want zero", c, lut[0])
		}
		wantFull := color.RGBA{R: c.R, G: c.G, B: c.B, A: 0xFF}
		if lut[255] != wantFull {
			t.Errorf("%v: lut[255] = %v, want %v", c, lut[255], wantFull)
		}
		for i := 1; i < 256; i++ {
			if lut[i].A < lut[i-1].A {
				t.Errorf("%v: alpha decreased at %d: %d < %d", c, i, lut[i].A, lut[i-1].A)
				break
			}
		}
	}

	// For black text, 50% coverage must map to high linear alpha (~200/255)
	// so Gio's linear-light framebuffer encodes it near mid-gray instead of
	// washed-out sRGB 188.
	blackLUT := buildColorLUT(black)
	if blackLUT[128].A < 190 || blackLUT[128].A > 215 {
		t.Errorf("black lut[128].A = %d, want in [190, 215]", blackLUT[128].A)
	}

	// For white text, 50% coverage must map to lower linear alpha so
	// light-on-dark text is not bloated by linear blending.
	whiteLUT := buildColorLUT(white)
	if whiteLUT[128].A > 128 {
		t.Errorf("white lut[128].A = %d, want <= 128", whiteLUT[128].A)
	}
}

func TestPaintFreeTypeThemes(t *testing.T) {
	size := image.Pt(620, 320)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skipf("no way to draw off screen here: %v", err)
	}
	defer win.Release()

	lines := []string{
		"/*",
		" * Read in (if necessary) the block and return a buffer pointer.",
		" */",
		"bread(dev, blkno)",
		"{",
		"        register struct buf *rbp;",
		"",
		"        rbp = getblk(dev, blkno);",
		"        if (rbp->b_flags&B_DONE)",
		"                return(rbp);",
		"        rbp->b_flags =| B_READ;",
		"        rbp->b_wcount = -256;",
		"        (*bdevsw[dev.d_major].d_strategy)(rbp);",
		"        iowait(rbp);",
		"        return(rbp);",
		"}",
	}

	cases := []struct {
		name     string
		typeface font.Typeface
		fg, bg   color.NRGBA
		pngName  string
	}{
		{
			name:     "light Go Mono",
			typeface: "Go Mono",
			fg:       rgb(0x000000),
			bg:       rgb(0xFFFFEA),
			pngName:  "ft-light.png",
		},
		{
			name:     "dark Go Mono",
			typeface: "Go Mono",
			fg:       rgb(0xE8E8E8),
			bg:       rgb(0x202020),
			pngName:  "ft-dark.png",
		},
		{
			name:     "light Go proportional",
			typeface: "Go",
			fg:       rgb(0x000000),
			bg:       rgb(0xFFFFEA),
			pngName:  "ft-proportional.png",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			shaper := NewShaper(false, gofont.Collection())
			f := NewFont(shaper, font.Font{Typeface: tc.typeface}, fixed.I(16))

			drawFrame := func() *image.RGBA {
				var ops op.Ops
				paint.Fill(&ops, tc.bg)
				y := 10
				for _, line := range lines {
					f.DrawString(&ops, tc.fg, line, 12, y)
					y += f.LineHeight()
				}
				if err := win.Frame(&ops); err != nil {
					t.Fatal(err)
				}
				img := image.NewRGBA(image.Rectangle{Max: size})
				if err := win.Screenshot(img); err != nil {
					t.Fatal(err)
				}
				return img
			}

			img := drawFrame()
			if len(shaper.ft.pages) != 1 {
				t.Errorf("used %d atlas pages for ASCII text, want 1", len(shaper.ft.pages))
			}
			// Every cached glyph must have come from FreeType, not vector fallback.
			for k, ag := range shaper.ft.glyphs {
				if ag.fallback {
					t.Errorf("glyph %+v fell back to vector outline", k)
				}
			}
			// A second frame with the same lines must reuse the
			// cached line strips.
			firstCount := f.stripCount
			firstOps := make(map[string]paint.ImageOp, len(lines))
			for _, line := range lines {
				if line == "" {
					continue
				}
				cl := f.lookupString(hashString(tc.fg, line), tc.fg, line)
				if cl == nil || len(cl.tiles) != 1 {
					t.Fatalf("line %q cached tiles = %v, want 1 tile", line, cl)
				}
				firstOps[line] = cl.tiles[0].op
			}
			drawFrame()
			if f.stripCount != firstCount {
				t.Errorf("second frame changed stripCount from %d to %d", firstCount, f.stripCount)
			}
			for line, wantOp := range firstOps {
				cl := f.lookupString(hashString(tc.fg, line), tc.fg, line)
				if cl == nil || len(cl.tiles) != 1 || cl.tiles[0].op != wantOp {
					t.Errorf("second frame recreated strip ImageOp for %q", line)
				}
			}

			// Verify full-opacity foreground pixels appear in the rendered text.
			fullFg := 0
			for y := 10; y < size.Y; y++ {
				for x := 12; x < size.X; x++ {
					c := img.RGBAAt(x, y)
					if c.R == tc.fg.R && c.G == tc.fg.G && c.B == tc.fg.B {
						fullFg++
					}
				}
			}
			if fullFg == 0 {
				t.Errorf("no full-opacity foreground pixels (%v) drawn", tc.fg)
			}

			if *pngDir != "" {
				out, err := os.Create(filepath.Join(*pngDir, tc.pngName))
				if err != nil {
					t.Fatal(err)
				}
				defer out.Close()
				if err := png.Encode(out, img); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestSystemFontFreeType(t *testing.T) {
	cat := systemFontCatalog(gofont.Collection())
	if cat.hasGeneric == nil || !cat.has("monospace") {
		t.Skip("no system monospace font installed")
	}
	shaper := NewShaper(true, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "monospace"}, fixed.I(16))
	g := f.lookup([]rune{'M'})
	if len(g.gs) != 1 || g.gs[0].face == nil {
		t.Fatalf("monospace lookup('M') = %+v, want 1 shaped glyph", g.gs)
	}
	ag := shaper.ft.glyph(shaper.fontMap, g.gs[0])
	if ag.fallback || ag.page == nil || ag.rect.Empty() {
		t.Errorf("FreeType failed to rasterize system monospace 'M' (loc=%+v): %+v",
			shaper.fontMap.FontLocation(g.gs[0].face.Font), ag)
	}
}

func TestAtlasEviction(t *testing.T) {
	r := newFTRasterizer()
	// Allocate enough large blocks to exceed maxAtlasPages and confirm
	// reset works cleanly without panicking.
	for i := range maxAtlasPages*5 + 3 {
		page, rect := r.alloc(200, 200)
		if page == nil || rect.Dx() != 200 || rect.Dy() != 200 {
			t.Fatalf("alloc %d returned page=%v rect=%v", i, page, rect)
		}
	}
	if len(r.pages) == 0 || len(r.pages) > maxAtlasPages {
		t.Errorf("len(pages) = %d, want in [1, %d]", len(r.pages), maxAtlasPages)
	}
}

func TestLineStripCache(t *testing.T) {
	shaper := NewShaper(false, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))

	var fr frame.Frame
	fr.Init(image.Rect(10, 10, 800, 200), f, 8*f.Advance([]rune{' '}))
	fr.Insert([]rune("a\tb\n"), 0)
	l1 := fr.Line(0)

	black := rgb(0x000000)
	white := rgb(0xFFFFFF)
	var ops op.Ops
	f.Draw(&ops, black, l1)
	if f.stripCount != 1 {
		t.Fatalf("stripCount = %d, want 1", f.stripCount)
	}
	cl1 := f.lookupLine(hashLine(black, l1.Runes, l1.X, l1.X[0]), black, l1.Runes, l1.X, l1.X[0])
	if cl1 == nil || len(cl1.tiles) != 1 {
		t.Fatalf("initial line not cached cleanly: %+v", cl1)
	}
	firstOp := cl1.tiles[0].op
	glyphCount := len(shaper.ft.glyphs)

	// Drawing the same line at a shifted X and Y (as on scroll or window
	// move) must hit the cache and reuse the exact ImageOp.
	shifted := frame.Line{
		Y:     l1.Y + 40,
		Runes: append([]rune(nil), l1.Runes...),
		X:     make([]int, len(l1.X)),
		W:     append([]int(nil), l1.W...),
		Len:   append([]int(nil), l1.Len...),
	}
	for i, x := range l1.X {
		shifted.X[i] = x + 120
	}
	f.Draw(&ops, black, shifted)
	if f.stripCount != 1 {
		t.Errorf("shifted line missed cache: stripCount = %d, want 1", f.stripCount)
	}
	if cl := f.lookupLine(hashLine(black, shifted.Runes, shifted.X, shifted.X[0]), black, shifted.Runes, shifted.X, shifted.X[0]); cl == nil || cl.tiles[0].op != firstOp {
		t.Errorf("shifted line did not reuse cached ImageOp")
	}

	// Same runes with a different tab width (different relative X) must
	// miss the cache rather than colliding with the 8-space tab strip.
	var fr4 frame.Frame
	fr4.Init(image.Rect(10, 10, 800, 200), f, 4*f.Advance([]rune{' '}))
	fr4.Insert([]rune("a\tb\n"), 0)
	l4 := fr4.Line(0)
	f.Draw(&ops, black, l4)
	if f.stripCount != 2 {
		t.Errorf("tab-4 line collided with tab-8 line: stripCount = %d, want 2", f.stripCount)
	}

	// Drawing in a different color creates a new strip without
	// re-rasterizing glyphs in FreeType.
	f.Draw(&ops, white, l1)
	if f.stripCount != 3 {
		t.Errorf("color change stripCount = %d, want 3", f.stripCount)
	}
	if len(shaper.ft.glyphs) != glyphCount {
		t.Errorf("color change re-rasterized FreeType glyphs: %d -> %d", glyphCount, len(shaper.ft.glyphs))
	}

	// Font.Set clears the line-strip cache.
	f.Set(font.Font{Typeface: "Go Mono"}, fixed.I(18))
	if f.stripCount != 0 || f.stripBytes != 0 {
		t.Errorf("Font.Set left stripCount=%d stripBytes=%d, want 0", f.stripCount, f.stripBytes)
	}
}

func TestLineStripEvictionAndTiling(t *testing.T) {
	shaper := NewShaper(false, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))
	black := rgb(0x000000)
	var ops op.Ops

	// Insert more distinct lines than maxCachedStrips; LRU eviction must
	// keep the cache bounded and retain the most recently drawn line.
	const total = maxCachedStrips + 40
	for i := range total {
		ops.Reset()
		f.DrawString(&ops, black, fmt.Sprintf("line-%04d", i), 0, 0)
	}
	if f.stripCount > maxCachedStrips {
		t.Errorf("stripCount = %d, exceeds maxCachedStrips (%d)", f.stripCount, maxCachedStrips)
	}
	if f.stripBytes > maxStripBytes {
		t.Errorf("stripBytes = %d, exceeds maxStripBytes (%d)", f.stripBytes, maxStripBytes)
	}
	recent := fmt.Sprintf("line-%04d", total-1)
	if f.lookupString(hashString(black, recent), black, recent) == nil {
		t.Errorf("most recently drawn line %q was evicted", recent)
	}

	// A line wider than maxStripWidth must split into multiple tiles, each
	// at most maxStripWidth pixels wide.
	wide := strings.Repeat("M", 300) // ~3000 px at 16px Go Mono
	ops.Reset()
	f.DrawString(&ops, black, wide, 0, 0)
	cl := f.lookupString(hashString(black, wide), black, wide)
	if cl == nil || len(cl.tiles) < 2 {
		t.Fatalf("wide line tiles = %v, want at least 2 tiles", cl)
	}
	for i, tile := range cl.tiles {
		if tile.size.X <= 0 || tile.size.X > maxStripWidth {
			t.Errorf("tile %d width = %d, want in (0, %d]", i, tile.size.X, maxStripWidth)
		}
		if tile.size.Y <= 0 || tile.size.Y > maxStripWidth {
			t.Errorf("tile %d height = %d, want in (0, %d]", i, tile.size.Y, maxStripWidth)
		}
	}
}

func TestLineStripOverlappingGlyphs(t *testing.T) {
	size := image.Pt(200, 60)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skipf("no way to draw off screen here: %v", err)
	}
	defer win.Release()

	shaper := NewShaper(false, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go"}, fixed.I(20))
	fg := rgb(0xE8E8E8)
	bg := rgb(0x202020)

	// Combining acute accent overlaps the base letter inside the same
	// strip.
	var ops op.Ops
	paint.Fill(&ops, bg)
	f.DrawString(&ops, fg, "e\u0301 a\u0308", 12, 12)
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	lit := 0
	for y := 12; y < size.Y; y++ {
		for x := 12; x < size.X; x++ {
			c := img.RGBAAt(x, y)
			if c.R > bg.R+20 {
				lit++
			}
		}
	}
	if lit == 0 {
		t.Errorf("combining-mark line drew no visible pixels")
	}
}
