//go:build !nogui

package gui

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/gpu/headless"
	"gioui.org/op"
	"gioui.org/op/paint"
	"golang.org/x/image/math/fixed"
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
	fg := color.NRGBA{A: 0xFF}
	for _, ff := range col {
		f := NewFont(shaper, ff.Font, fixed.I(16))
		g := f.lookup([]rune{'M'})
		if len(g.gs) != 1 {
			t.Fatalf("%+v: lookup('M') produced %d glyphs, want 1", ff.Font, len(g.gs))
		}
		ag := shaper.ft.glyph(shaper.fontMap, g.gs[0], fg)
		if ag.fallback || ag.page == nil || ag.rect.Empty() {
			t.Errorf("%+v: FreeType failed to rasterize 'M': %+v", ff.Font, ag)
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
				for _, line := range lines {
					f.prepareString(tc.fg, line)
				}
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
			// A second frame with the same glyphs must not dirty the atlas.
			firstOp := shaper.ft.pages[0].op
			drawFrame()
			if shaper.ft.pages[0].dirty || shaper.ft.pages[0].op != firstOp {
				t.Errorf("second frame unexpectedly dirtied or recreated atlas ImageOp")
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
	ag := shaper.ft.glyph(shaper.fontMap, g.gs[0], rgb(0x000000))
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
