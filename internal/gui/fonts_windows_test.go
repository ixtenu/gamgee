//go:build !nogui && windows

package gui

import (
	"slices"
	"testing"

	"gioui.org/font"
	"gioui.org/font/gofont"
	gotextfont "github.com/go-text/typesetting/font"
	"golang.org/x/image/math/fixed"
)

func TestDirectWriteExtraFonts(t *testing.T) {
	paths := dwriteExtraFontPaths()
	t.Logf("DirectWrite extra font files (%d): %v", len(paths), paths)

	families := extraSystemFontFamilies()
	t.Logf("DirectWrite extra families (%d): %v", len(families), families)

	if !slices.Contains(families, "cascadiamono") && !slices.Contains(families, "cascadiacode") {
		t.Skip("Cascadia Code/Mono not installed as an MSIX shared font on this machine")
	}

	cat := systemFontCatalog(gofont.Collection())
	family, warn := resolveFontFamily("Cascadia Code, Cascadia Mono", cat)
	if warn != "" {
		t.Fatalf("resolveFontFamily warning = %q, want none", warn)
	}
	if family != "Cascadia Code, Cascadia Mono" {
		t.Fatalf("resolveFontFamily family = %q, want %q", family, "Cascadia Code, Cascadia Mono")
	}

	shaper := NewShaper(true, gofont.Collection())
	for _, want := range []struct{ spec, norm string }{
		{"Cascadia Code", "cascadiacode"},
		{"Cascadia Mono", "cascadiamono"},
	} {
		if !slices.Contains(families, want.norm) {
			continue
		}
		f := NewFont(shaper, font.Font{Typeface: font.Typeface(want.spec)}, fixed.I(16))
		g := f.lookup([]rune{'M'})
		if len(g.gs) == 0 || g.gs[0].face == nil {
			t.Fatalf("%s: failed to shape 'M'", want.spec)
		}
		gotFam, aspect := shaper.fontMap.FontMetadata(g.gs[0].face.Font)
		if gotFam != want.norm {
			t.Errorf("%s: resolved family = %q, want %q", want.spec, gotFam, want.norm)
		}
		if aspect.Style != gotextfont.StyleNormal {
			t.Errorf("%s: resolved style = %v, want StyleNormal", want.spec, aspect.Style)
		}
		ag := shaper.ft.glyph(shaper.fontMap, g.gs[0])
		if ag.fallback || ag.page == nil || ag.rect.Empty() {
			t.Errorf("%s: rasterized 'M' glyph unexpectedly empty: %+v", want.spec, ag)
		}
	}
}
