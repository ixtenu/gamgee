//go:build !nogui

package gui

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/gpu/headless"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	gotextfont "github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/fontscan"
	"golang.org/x/image/math/fixed"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/frontend"
	"github.com/ixtenu/gamgee/internal/keys"
)

func TestWantsEmoji(t *testing.T) {
	tests := []struct {
		name    string
		cluster string
		want    bool
	}{
		{"ascii", "a", false},
		{"digit", "1", false},
		{"hash", "#", false},
		{"asterisk", "*", false},
		{"combining acute", "e\u0301", false},
		{"multi combining", "a\u0308\u0323", false},
		{"bare zwj", "\u200D", false},
		{"bare vs16", "\uFE0F", false},
		{"bare keycap", "\u20E3", false},
		{"plain copyright", "©", false},
		{"plain arrow", "↔", false},
		{"plain heart", "❤", false},
		{"plain smiley", "☺", false},
		{"unqualified eye", "👁", false},
		{"unqualified hole", "🕳", false},
		{"latin zwj", "a\u200Db", false},
		{"devanagari zwj", "क\u094D\u200Dष", false},
		{"arabic zwj", "ب\u200D", false},
		{"non-emoji keycap", "a\u20E3", false},
		{"non-emoji tag", "a\U000E0067\U000E007F", false},

		{"default emoji", "😀", true},
		{"default watch", "⌚", true},
		{"default sparkles", "✨", true},
		{"unicode 17 emoji", "\U0001FAEA", true},
		{"vs16 copyright", "©\uFE0F", true},
		{"vs16 arrow", "↔\uFE0F", true},
		{"vs16 heart", "❤️", true},
		{"vs16 smiley", "☺️", true},
		{"vs16 eye", "👁️", true},

		{"vs15 default emoji", "😀\uFE0E", false},
		{"vs15 heart", "❤\uFE0E", false},
		{"vs15 flag", "🇺🇸\uFE0E", false},
		{"vs15 keycap", "1\uFE0E\u20E3", false},

		{"regional indicator pair", "🇺🇸", true},
		{"single regional indicator", "🇺", true},
		{"skin tone on default", "👋🏽", true},
		{"skin tone on text-default", "☝🏽", true},
		{"standalone skin tone", "🏽", true},
		{"keycap fully qualified", "1️⃣", true},
		{"keycap unqualified", "1\u20E3", true},
		{"keycap hash", "#️⃣", true},
		{"keycap star unqualified", "*\u20E3", true},
		{"tag flag england", "🏴󠁧󠁢󠁥󠁮󠁧󠁿", true},

		{"zwj family", "👨‍👩‍👧‍👦", true},
		{"zwj heart on fire fq", "❤️‍🔥", true},
		{"zwj heart on fire uq", "❤\u200D🔥", true},
		{"zwj eye bubble fq", "👁️‍🗨️", true},
		{"zwj eye bubble minqual 1", "👁\u200D🗨️", true},
		{"zwj eye bubble minqual 2", "👁️\u200D🗨", true},
		{"zwj eye bubble uq", "👁\u200D🗨", true},
		{"dual skin tone handshake", "🫱🏻‍🫲🏿", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := wantsEmoji([]rune(tt.cluster)); got != tt.want {
				t.Errorf("wantsEmoji(%q) = %v, want %v", tt.cluster, got, tt.want)
			}
		})
	}
}

func TestFontClustersNoSystemFonts(t *testing.T) {
	shaper := NewShaper(false, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))

	// A base letter with combining marks must keep every shaped glyph
	// (including marks with sg.Runes == 0) and take the base letter's
	// advance rather than adding width for each mark.
	advE := f.Advance([]rune("e"))
	gAcute := f.lookup([]rune("e\u0301"))
	if len(gAcute.gs) == 0 {
		t.Fatal("e+acute produced no glyphs")
	}
	if gAcute.advance != advE {
		t.Errorf("Advance(e+acute) = %d, want %d", gAcute.advance, advE)
	}
	gTwo := f.lookup([]rune("a\u0308\u0323"))
	if len(gTwo.gs) < 2 {
		t.Errorf("a+diaeresis+dotbelow produced %d glyphs, want >= 2 (marks were dropped)", len(gTwo.gs))
	}
	if gTwo.advance != f.Advance([]rune("a")) {
		t.Errorf("Advance(a+diaeresis+dotbelow) = %d, want %d", gTwo.advance, f.Advance([]rune("a")))
	}

	// Bare zero-width marks still get a positive advance so they can be
	// seen and selected.
	if adv := f.Advance([]rune("\u0301")); adv <= 0 {
		t.Errorf("Advance(bare acute) = %d, want > 0", adv)
	}

	// Control characters get a replacement glyph; tabs and newlines carry
	// no glyphs of their own.
	if g := f.lookup([]rune{'\x01'}); len(g.gs) == 0 || g.advance <= 0 {
		t.Errorf("control rune glyph = %+v, want visible replacement", g)
	}
	if g := f.lookup([]rune{'\t'}); len(g.gs) != 0 || g.advance <= 0 {
		t.Errorf("tab glyph = %+v, want empty gs and positive advance", g)
	}
	if g := f.lookup([]rune{'\n'}); len(g.gs) != 0 {
		t.Errorf("newline glyph = %+v, want empty gs", g)
	}
}

func TestFontEmojiSystemFonts(t *testing.T) {
	if !systemFontCatalog(gofont.Collection()).has(fontscan.Emoji) {
		t.Skip("no system emoji font installed")
	}
	shaper := NewShaper(true, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))

	hasNotdef := func(g *glyph) bool {
		if len(g.gs) == 0 {
			return true
		}
		for _, sg := range g.gs {
			if sg.gid == 0 {
				return true
			}
		}
		return false
	}

	sequences := []struct {
		name      string
		cluster   string
		singleGID bool
	}{
		{"grinning", "😀", true},
		{"fire", "🔥", true},
		{"heart emoji", "❤️", true},
		{"eye emoji", "👁️", true},
		{"smiley emoji", "☺️", true},
		{"unqualified hole fallback", "🕳", true},
		{"unqualified eye fallback", "👁", true},
		{"plain text heart", "❤", true},
		{"plain copyright", "©", true},
		{"plain arrow", "↔", true},
		// Segoe UI Emoji on Windows omits country-flag ligatures and
		// composites family ZWJ sequences via GPOS rather than a single
		// GSUB ligature.
		{"flag us", "🇺🇸", runtime.GOOS != "windows"},
		{"flag england", "🏴󠁧󠁢󠁥󠁮󠁧󠁿", true},
		{"keycap 1 fq", "1️⃣", true},
		{"keycap 1 uq", "1\u20E3", true},
		{"keycap hash", "#️⃣", true},
		{"skin tone wave", "👋🏽", true},
		{"zwj family", "👨‍👩‍👧‍👦", runtime.GOOS != "windows"},
		{"zwj heart on fire fq", "❤️‍🔥", true},
		{"zwj heart on fire uq", "❤\u200D🔥", true},
		{"zwj eye bubble fq", "👁️‍🗨️", true},
		{"zwj eye bubble minqual 1", "👁\u200D🗨️", true},
		{"zwj eye bubble minqual 2", "👁️\u200D🗨", true},
		{"zwj eye bubble uq", "👁\u200D🗨", true},
		// Apple Color Emoji composites dual-skin-tone handshakes from
		// two overlaid hand glyphs rather than a single ligature.
		{"dual skin tone handshake", "🫱🏻‍🫲🏿", false},
	}
	for _, tt := range sequences {
		t.Run(tt.name, func(t *testing.T) {
			g := f.lookup([]rune(tt.cluster))
			if hasNotdef(g) {
				t.Errorf("%q shaped with .notdef or no glyphs: %+v", tt.cluster, g.gs)
			}
			if g.advance <= 0 {
				t.Errorf("%q advance = %d, want > 0", tt.cluster, g.advance)
			}
			if tt.singleGID && len(g.gs) != 1 {
				t.Errorf("%q shaped to %d glyphs (%+v), want 1", tt.cluster, len(g.gs), g.gs)
			}
		})
	}

	// All four qualification variants of eye-in-speech-bubble should shape
	// identically as a single glyph.
	eyeBase := f.lookup([]rune("👁️‍🗨️")).gs[0]
	for _, variant := range []string{"👁\u200D🗨️", "👁️\u200D🗨", "👁\u200D🗨"} {
		g := f.lookup([]rune(variant))
		if len(g.gs) != 1 || g.gs[0].face.Font != eyeBase.face.Font || g.gs[0].gid != eyeBase.gid {
			t.Errorf("variant %q shaped to %+v, want face=%p gid=%v", variant, g.gs, eyeBase.face.Font, eyeBase.gid)
		}
	}

	// Plain text-presentation heart stays in the text font, while VS16
	// heart routes to the emoji font.
	plainHeart := f.lookup([]rune("❤"))
	emojiHeart := f.lookup([]rune("❤️"))
	if plainHeart.gs[0].face.Font == emojiHeart.gs[0].face.Font && plainHeart.gs[0].gid == emojiHeart.gs[0].gid {
		t.Errorf("plain ❤ and emoji ❤️ chose the same face and glyph %v", plainHeart.gs[0].gid)
	}
}

func TestPaintEmoji(t *testing.T) {
	if !systemFontCatalog(gofont.Collection()).has(fontscan.Emoji) {
		t.Skip("no system emoji font installed")
	}
	size := image.Pt(640, 320)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skipf("no way to draw off screen here: %v", err)
	}
	defer win.Release()

	shaper := NewShaper(true, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))

	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	content := "plain:  hello e\u0301 a\u0308\u0323\n" +
		"single: 😀 🔥 🕳 👁\n" +
		"vs16:   ❤ vs ❤️   ☺ vs ☺️   © vs ©️\n" +
		"zwj:    👨‍👩‍👧‍👦  ❤️‍🔥  ❤\u200D🔥\n" +
		"eye:    👁️‍🗨️ 👁\u200D🗨️ 👁️\u200D🗨 👁\u200D🗨\n" +
		"more:   🇺🇸 🏴󠁧󠁢󠁥󠁮󠁧󠁿 1️⃣ 1\u20E3 #️⃣ 👋🏽 🫱🏻‍🫲🏿\n"
	if err := os.WriteFile("emoji.txt", []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}

	p := &Painter{Font: f, Theme: DefaultTheme(), Scale: 1}
	s := newSession(t, f, size, "emoji.txt")
	s.term.Command("b emoji.txt")
	s.settle()

	// Focus the file window, then select the family emoji on the zwj line
	// to verify highlight alignment.
	sc := s.term.Scene()
	var fw *struct{ x0, x1, y int }
	for _, w := range sc.Windows {
		if !w.Command && len(w.Lines) >= 4 {
			l := w.Lines[3]
			// "zwj:    " is 8 runes, followed by 👨‍👩‍👧‍👦 (7 runes).
			fw = &struct{ x0, x1, y int }{l.X[8], l.X[8] + l.W[8], l.Y + f.LineHeight()/2}
			s.mouse(fw.x0, fw.y, keys.B1)
			s.mouse(fw.x0, fw.y, 0)
			s.mouse(fw.x0, fw.y, keys.B1)
			s.mouse(fw.x1, fw.y, keys.B1)
			s.mouse(fw.x1, fw.y, 0)
			break
		}
	}
	if fw == nil {
		t.Fatal("file window did not show emoji lines")
	}
	if sel := s.term.Scene().Windows[1].Selection; len(sel) != 1 || sel[0].Min.X != fw.x0 || sel[0].Max.X != fw.x1 {
		t.Errorf("family emoji selection = %v, want X=%d..%d", sel, fw.x0, fw.x1)
	}

	var ops op.Ops
	p.Paint(&ops, s.term.Scene())
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	if *pngDir != "" {
		out, err := os.Create(filepath.Join(*pngDir, "emoji.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		if err := png.Encode(out, img); err != nil {
			t.Fatal(err)
		}
	}

	// Verify pixels were actually drawn inside the emoji cell on line 1
	// ("single: 😀 ..."): some pixel differs from the window background.
	w := s.term.Scene().Windows[1]
	l := w.Lines[1]
	bg := p.Theme.Back[0]
	drawn := false
	for y := l.Y; y < l.Y+f.LineHeight(); y++ {
		for x := l.X[8]; x < l.X[8]+l.W[8]; x++ {
			c := img.RGBAAt(x, y)
			if c.R != bg.R || c.G != bg.G || c.B != bg.B {
				drawn = true
				break
			}
		}
		if drawn {
			break
		}
	}
	if !drawn {
		t.Errorf("no pixels drawn for 😀 in x=%d..%d y=%d..%d", l.X[8], l.X[8]+l.W[8], l.Y, l.Y+f.LineHeight())
	}
}

func TestParseFontFamilies(t *testing.T) {
	valid := []struct {
		input string
		want  []string
	}{
		{"Go Mono", []string{"Go Mono"}},
		{"  Go Mono  ", []string{"Go Mono"}},
		{"Cascadia Mono, monospace", []string{"Cascadia Mono", "monospace"}},
		{`Times New Roman  ,"Georgia Common"  , 'Helvetica Neue' ,"serif"`, []string{"Times New Roman", "Georgia Common", "Helvetica Neue", "serif"}},
		{`','`, []string{","}},
		{`","`, []string{","}},
		{`',,', ',,'`, []string{",,", ",,"}},
		{`\font\\`, []string{`\font\\`}},
		{`"\\font\\\\"`, []string{`\font\\`}},
		{`'\\font\\\\'`, []string{`\font\\`}},
		{`serif, serif's, serif"s`, []string{"serif", `serif's`, `serif"s`}},
		{`'serif', 'serif\'s', 'serif"s'`, []string{"serif", `serif's`, `serif"s`}},
		{`"serif", "serif's", "serif\"s"`, []string{"serif", `serif's`, `serif"s`}},
		{`"  Go Mono  "`, []string{"Go Mono"}},
		{`""`, []string{""}},
	}
	for _, tc := range valid {
		got, err := parseFontFamilies(tc.input)
		if err != nil {
			t.Errorf("parseFontFamilies(%q) error = %v, want %q", tc.input, err, tc.want)
		} else if !slices.Equal(got, tc.want) {
			t.Errorf("parseFontFamilies(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		",",
		",, ,,",
		"Go Mono,",
		"Go Mono, ",
		", Go Mono",
		"Go, , Mono",
		`"Go Mono`,
		`'Go Mono`,
		`"Go\nMono"`,
		`"Go\`,
		`"Foo" "Bar"`,
		`"Foo" Bar`,
		`"""`,
		`'''`,
		`"\\""`,
		`'\\''`,
	}
	for _, input := range invalid {
		if got, err := parseFontFamilies(input); err == nil {
			t.Errorf("parseFontFamilies(%q) = %q, nil; want error", input, got)
		}
	}
}

func TestResolveFontFamily(t *testing.T) {
	builtInOnly := collectionFontCatalog(gofont.Collection())
	withGenerics := collectionFontCatalog(gofont.Collection())
	withGenerics.families["cascadiamono"] = true
	withGenerics.hasGeneric = func(generic string) bool {
		return generic == fontscan.Monospace || generic == fontscan.SansSerif
	}

	tests := []struct {
		name        string
		spec        string
		cat         *fontCatalog
		wantFamily  string
		wantWarning string
	}{
		{"empty uses default", "", builtInOnly, "Go Mono", ""},
		{"built-in Go Mono", "Go Mono", builtInOnly, "Go Mono", ""},
		{"built-in Go", "Go", builtInOnly, "Go", ""},
		{"built-in Go Smallcaps", "Go Smallcaps", builtInOnly, "Go Smallcaps", ""},
		{"case and space normalized", "go  mono", builtInOnly, "go  mono", ""},
		{"no spaces normalized", "GoMono", builtInOnly, "GoMono", ""},
		{"quoted built-in", `"Go Mono"`, builtInOnly, `"Go Mono"`, ""},
		{"single missing", "NoSuchFont", builtInOnly, "Go Mono", `font "NoSuchFont" is not installed; using Go Mono`},
		{"fontconfig alias not installed", "Consolas", builtInOnly, "Go Mono", `font "Consolas" is not installed; using Go Mono`},
		{"multiple missing", "NoSuchA, NoSuchB", builtInOnly, "Go Mono", `none of the configured fonts ("NoSuchA", "NoSuchB") is installed; using Go Mono`},
		{"missing primary with built-in fallback", "NoSuchFont, Go Mono", builtInOnly, "NoSuchFont, Go Mono", ""},
		{"installed primary with missing fallback", "Go Mono, NoSuchFont", builtInOnly, "Go Mono, NoSuchFont", ""},
		{"quoted empty string", `""`, builtInOnly, "Go Mono", `font "" is not installed; using Go Mono`},
		{"generic without system fonts", "monospace", builtInOnly, "Go Mono", `font "monospace" is not installed; using Go Mono`},
		{"fallback generic without system fonts", "NoSuch, monospace", builtInOnly, "Go Mono", `none of the configured fonts ("NoSuch", "monospace") is installed; using Go Mono`},
		{"installed system font", "Cascadia Mono", withGenerics, "Cascadia Mono", ""},
		{"generic monospace available", "monospace", withGenerics, "monospace", ""},
		{"generic capitalized", "Monospace", withGenerics, "Monospace", ""},
		{"missing primary with generic fallback", "NoSuchFont, monospace", withGenerics, "NoSuchFont, monospace", ""},
		{"generic math unavailable", "math", withGenerics, "Go Mono", `font "math" is not installed; using Go Mono`},
		{"missing with unavailable generic", "NoSuchFont, math", withGenerics, "Go Mono", `none of the configured fonts ("NoSuchFont", "math") is installed; using Go Mono`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fam, warn := resolveFontFamily(tc.spec, tc.cat)
			if fam != tc.wantFamily || warn != tc.wantWarning {
				t.Errorf("resolveFontFamily(%q) = (%q, %q); want (%q, %q)", tc.spec, fam, warn, tc.wantFamily, tc.wantWarning)
			}
		})
	}

	for _, bad := range []string{"   ", "Go Mono,", `"Go Mono`} {
		fam, warn := resolveFontFamily(bad, builtInOnly)
		if fam != defaultFontFamily || !strings.HasPrefix(warn, "invalid font family ") || !strings.HasSuffix(warn, "; using Go Mono") {
			t.Errorf("resolveFontFamily(%q) = (%q, %q); want fallback and invalid font family warning", bad, fam, warn)
		}
	}
}

func TestResolveFontSystemFonts(t *testing.T) {
	cat := systemFontCatalog(gofont.Collection())
	if cat.hasGeneric == nil {
		t.Skip("no system fonts indexed")
	}

	if fam, warn := resolveFontFamily("Go Mono", cat); fam != "Go Mono" || warn != "" {
		t.Errorf("Go Mono: got (%q, %q), want no warning", fam, warn)
	}
	// An unknown family must not be satisfied by fontconfig's 49-sansserif
	// fallback.
	if fam, warn := resolveFontFamily("GamgeeNoSuchFontXYZ", cat); fam != defaultFontFamily || warn == "" {
		t.Errorf("unknown font: got (%q, %q), want fallback and warning", fam, warn)
	}
	// If the system has a monospace font, a fallback list ending in
	// monospace resolves quietly.
	if cat.hasGeneric(fontscan.Monospace) {
		spec := "GamgeeNoSuchFontXYZ, monospace"
		if fam, warn := resolveFontFamily(spec, cat); fam != spec || warn != "" {
			t.Errorf("%q: got (%q, %q), want (%q, \"\")", spec, fam, warn, spec)
		}
	}
}

type runeRangeCmap [][2]rune

func (c runeRangeCmap) Lookup(r rune) (gotextfont.GID, bool) {
	for _, rg := range c {
		if r >= rg[0] && r <= rg[1] {
			return 1, true
		}
	}
	return 0, false
}

func (c runeRangeCmap) Iter() gotextfont.CmapIter {
	return &runeRangeIter{ranges: c, cur: -1}
}

type runeRangeIter struct {
	ranges [][2]rune
	idx    int
	cur    rune
}

func (it *runeRangeIter) Next() bool {
	if it.idx >= len(it.ranges) {
		return false
	}
	if it.cur < 0 {
		it.cur = it.ranges[it.idx][0]
		return true
	}
	if it.cur < it.ranges[it.idx][1] {
		it.cur++
		return true
	}
	it.idx++
	if it.idx >= len(it.ranges) {
		return false
	}
	it.cur = it.ranges[it.idx][0]
	return true
}

func (it *runeRangeIter) Char() (rune, gotextfont.GID) {
	return it.cur, 1
}

func TestMatchGenericEmoji(t *testing.T) {
	fm := fontscan.NewFontMap(discardLogger{})
	regular := gotextfont.Aspect{
		Style:   gotextfont.StyleNormal,
		Weight:  gotextfont.WeightNormal,
		Stretch: gotextfont.StretchNormal,
	}
	sentinel := gofont.Regular()[0]
	fm.AddFace(sentinel.Face.Face(), sentinelLocation, gotextfont.Description{
		Family: sentinelFamily,
		Aspect: regular,
	})

	// A text font like DejaVu Sans that covers '😀' (and differs from
	// sansSerif) must not satisfy the generic "emoji" family.
	dejavu := &gotextfont.Face{Font: &gotextfont.Font{
		Cmap: runeRangeCmap{{'M', 'M'}, {'😀', '😀'}},
	}}
	fm.AddFace(dejavu, fontscan.Location{File: "DejaVuSans.ttf"}, gotextfont.Description{
		Family: "DejaVu Sans",
		Aspect: regular,
	})
	if matchGenericFamily(fm, "liberationsans", fontscan.Emoji) {
		t.Errorf("matchGenericFamily(emoji) = true with only DejaVu Sans covering '😀', want false")
	}

	// A font covering fontconfig's emoji orthography (und-zsye) satisfies
	// the generic "emoji" family.
	emoji := &gotextfont.Face{Font: &gotextfont.Font{
		Cmap: runeRangeCmap{{0x2300, 0x2BFF}, {0x1F000, 0x1F6FF}},
	}}
	fm.AddFace(emoji, fontscan.Location{File: "TestEmoji.ttf"}, gotextfont.Description{
		Family: "Test Emoji",
		Aspect: regular,
	})
	if !matchGenericFamily(fm, "liberationsans", fontscan.Emoji) {
		t.Errorf("matchGenericFamily(emoji) = false with und-zsye emoji font, want true")
	}
}

func TestStartupFontWarning(t *testing.T) {
	startUI := func(t *testing.T, o Options) (*ui, string) {
		t.Helper()
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		u := &ui{
			o:      o,
			shaper: NewShaper(false, gofont.Collection()),
			bridge: frontend.New(nil),
			size:   image.Pt(900, 400),
		}
		u.initFont(collectionFontCatalog(gofont.Collection()))
		u.setMetric(unit.Metric{PxPerDp: 1, PxPerSp: 1})
		u.start()
		t.Cleanup(func() {
			u.bridge.StopHost(os.Stderr)
			select {
			case <-u.bridge.HostDone():
			case <-time.After(10 * time.Second):
				t.Error("host did not exit")
			}
		})
		for {
			u.bridge.Link.WaitIdle()
			data := u.bridge.Link.Recv()
			if len(data) == 0 {
				break
			}
			u.term.HostData(data)
		}
		var cmd strings.Builder
		for _, w := range u.term.Scene().Windows {
			if w.Command {
				for _, l := range w.Lines {
					cmd.WriteString(string(l.Runes))
				}
			}
		}
		return u, cmd.String()
	}

	t.Run("missing font warns and falls back to Go Mono", func(t *testing.T) {
		prior := []string{"prior warning"}
		u, cmd := startUI(t, Options{
			Core:       core.Config{Warnings: prior},
			FontFamily: "NoSuchFontXYZ",
		})
		want := "?warning: prior warning\n?warning: font \"NoSuchFontXYZ\" is not installed; using Go Mono\n"
		if cmd != want {
			t.Errorf("command window = %q, want %q", cmd, want)
		}
		if len(u.o.Core.Warnings) != 1 {
			t.Errorf("Options.Core.Warnings was mutated: %q", u.o.Core.Warnings)
		}
		// Must render in Go Mono (monospaced), not Gio's fallback to
		// Go.
		if advI, advW := u.font.Advance([]rune{'i'}), u.font.Advance([]rune{'W'}); advI != advW {
			t.Errorf("fallback font is not monospaced: Advance('i')=%d Advance('W')=%d", advI, advW)
		}
		// A DPI change must keep the fallback font and not re-warn.
		u.setMetric(unit.Metric{PxPerDp: 2, PxPerSp: 2})
		if advI, advW := u.font.Advance([]rune{'i'}), u.font.Advance([]rune{'W'}); advI != advW {
			t.Errorf("after DPI change, fallback font is not monospaced: Advance('i')=%d Advance('W')=%d", advI, advW)
		}
	})

	t.Run("missing primary with installed fallback stays quiet", func(t *testing.T) {
		u, cmd := startUI(t, Options{FontFamily: "NoSuchFontXYZ, Go"})
		if cmd != "" {
			t.Errorf("command window = %q, want empty", cmd)
		}
		if advI, advW := u.font.Advance([]rune{'i'}), u.font.Advance([]rune{'W'}); advI >= advW {
			t.Errorf("expected proportional Go fallback: Advance('i')=%d Advance('W')=%d", advI, advW)
		}
	})
}

func TestPaintMonoBitmap(t *testing.T) {
	win, err := headless.NewWindow(20, 20)
	if err != nil {
		t.Skipf("no way to draw off screen here: %v", err)
	}
	defer win.Release()

	// 3x3 diagonal pattern:
	//   1 0 1
	//   0 1 0
	//   1 0 1
	want := [3][3]bool{
		{true, false, true},
		{false, true, false},
		{true, false, true},
	}
	cases := []struct {
		name string
		bm   gotextfont.GlyphBitmap
	}{
		{
			name: "byte aligned",
			bm: gotextfont.GlyphBitmap{
				Format: gotextfont.BlackAndWhiteByteAligned,
				Width:  3,
				Height: 3,
				Data:   []byte{0b10100000, 0b01000000, 0b10100000},
			},
		},
		{
			name: "bit aligned",
			bm: gotextfont.GlyphBitmap{
				Format: gotextfont.BlackAndWhite,
				Width:  3,
				Height: 3,
				// Bits: 101 010 10 1 -> 0b10101010, 0b10000000
				Data: []byte{0b10101010, 0b10000000},
			},
		},
	}
	fg := color.NRGBA{R: 0xEE, G: 0x22, B: 0x11, A: 0xFF}
	bg := color.NRGBA{R: 0x10, G: 0x20, B: 0x30, A: 0xFF}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var ops op.Ops
			paint.Fill(&ops, bg)
			var builder clip.Path
			builder.Begin(&ops)
			addMonoBitmap(&builder, f32.Pt(2, 2), 6, 6, tc.bm)
			outline := clip.Outline{Path: builder.End()}.Op().Push(&ops)
			paint.ColorOp{Color: fg}.Add(&ops)
			paint.PaintOp{}.Add(&ops)
			outline.Pop()
			if err := win.Frame(&ops); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rect(0, 0, 20, 20))
			if err := win.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			for row := range 3 {
				for col := range 3 {
					// Each bitmap pixel is 2x2 starting at
					// (2, 2); sample the interior.
					got := img.RGBAAt(2+col*2, 2+row*2)
					expect := bg
					if want[row][col] {
						expect = fg
					}
					if got.R != expect.R || got.G != expect.G || got.B != expect.B {
						t.Errorf("cell (%d,%d) = %v, want %v", col, row, got, expect)
					}
				}
			}
		})
	}
}

func TestPaintEmbeddedBitmapFonts(t *testing.T) {
	cat := systemFontCatalog(gofont.Collection())
	if cat.hasGeneric == nil {
		t.Skip("no system fonts indexed")
	}
	win, err := headless.NewWindow(240, 64)
	if err != nil {
		t.Skipf("no way to draw off screen here: %v", err)
	}
	defer win.Release()

	shaper := NewShaper(true, gofont.Collection())
	fg := color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0xFF}
	bg := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}

	checkFont := func(t *testing.T, family, pngName, sample string) {
		t.Helper()
		if !cat.has(family) {
			t.Skipf("%s is not installed", family)
		}
		f := NewFont(shaper, font.Font{Typeface: font.Typeface(family)}, fixed.I(16))
		var ops op.Ops
		paint.Fill(&ops, bg)
		f.DrawString(&ops, fg, sample, 8, 8)
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 240, 64))
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		if *pngDir != "" {
			out, err := os.Create(filepath.Join(*pngDir, pngName))
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			if err := png.Encode(out, img); err != nil {
				t.Fatal(err)
			}
		}
		// Every non-space character in sample must paint ink pixels in
		// its cell.
		x := 8
		for _, r := range sample {
			adv := f.Advance([]rune{r})
			if r != ' ' {
				ink := 0
				for y := 8; y < 8+f.LineHeight(); y++ {
					for cx := x; cx < x+adv; cx++ {
						c := img.RGBAAt(cx, y)
						if c.R < 250 || c.G < 250 || c.B < 250 {
							ink++
						}
					}
				}
				if ink == 0 {
					t.Errorf("%s: no pixels drawn for %q in x=%d..%d y=8..%d", family, r, x, x+adv, 8+f.LineHeight())
				}
			}
			x += adv
		}
	}

	// Fixedsys Excelsior 3.01 carries an EBDT monochrome bitmap alongside a
	// glyf outline for 'A' (and eight non-ASCII glyphs); all must render.
	t.Run("Fixedsys Excelsior 3.01", func(t *testing.T) {
		checkFont(t, "Fixedsys Excelsior 3.01", "fixedsys.png", "ABC abc 012 ₴")
	})

	// Pure 1-bit .otb bitmap fonts carry no vector outlines at all.
	t.Run("Tamsyn", func(t *testing.T) {
		checkFont(t, "Tamsyn", "tamsyn.png", "ABC abc 012")
	})
	t.Run("Tamzen", func(t *testing.T) {
		checkFont(t, "Tamzen", "tamzen.png", "ABC abc 012")
	})
}
