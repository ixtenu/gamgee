//go:build !nogui

package gui

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	gotextfont "github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/fontscan"
	"golang.org/x/image/math/fixed"

	"github.com/ixtenu/gamgee/internal/frame"
)

// A Font measures and draws text one grapheme cluster at a time.
//
// sam's display places every grapheme cluster at the sum of the widths before
// it.  Font keeps to that: each cluster is shaped on its own, so combining
// marks and multi-codepoint emoji sequences compose properly while there are
// still no cross-cluster ligatures or kerning, and where a cluster is drawn
// always agrees with where the frame thinks it is.  Emoji clusters prefer the
// system's emoji font automatically before falling back to the text font.
//
// It implements frame.Measurer, in pixels.
type Font struct {
	shaper      *text.Shaper
	params      text.Parameters
	emojiParams text.Parameters
	single      map[rune]*glyph
	clusters    map[string]*glyph
	ascent      int
	height      int
}

// A glyph is the shaped form of one grapheme cluster.
type glyph struct {
	gs      []text.Glyph // positions are relative to the cluster's left edge
	advance int          // in whole pixels
}

// NewFont returns a font that draws in the given face at a size in pixels.
func NewFont(shaper *text.Shaper, face font.Font, px fixed.Int26_6) *Font {
	f := &Font{shaper: shaper}
	f.Set(face, px)
	return f
}

// Set changes the face and size.  Frames that measure with f must be laid out
// again.
func (f *Font) Set(face font.Font, px fixed.Int26_6) {
	f.params = text.Parameters{
		Font:    face,
		PxPerEm: px,
		// Room for any one cluster; with no room the shaper draws an
		// ellipsis in its place.
		MaxWidth:         1 << 20,
		DisableSpaceTrim: true,
	}
	f.emojiParams = f.params
	if face.Typeface == "" {
		f.emojiParams.Font.Typeface = "emoji"
	} else {
		f.emojiParams.Font.Typeface = "emoji, " + face.Typeface
	}
	f.single = make(map[rune]*glyph)
	f.clusters = make(map[string]*glyph)
	f.ascent, f.height = 0, 0
	// The line's height comes from the face that draws ordinary text.
	f.lookup([]rune{'M'})
	if f.height == 0 {
		f.ascent = px.Ceil()
		f.height = (px * 5 / 4).Ceil()
	}
}

var _ frame.Measurer = (*Font)(nil)

func (f *Font) Advance(cluster []rune) int { return f.lookup(cluster).advance }
func (f *Font) LineHeight() int            { return f.height }

// lookup shapes cluster, the first time it is seen.
func (f *Font) lookup(cluster []rune) *glyph {
	if len(cluster) == 0 {
		return &glyph{}
	}
	if len(cluster) == 1 {
		r := cluster[0]
		if g, ok := f.single[r]; ok {
			return g
		}
		g := f.shapeCluster(cluster)
		f.single[r] = g
		return g
	}
	key := string(cluster)
	if g, ok := f.clusters[key]; ok {
		return g
	}
	g := f.shapeCluster(cluster)
	f.clusters[key] = g
	return g
}

func (f *Font) shapeCluster(cluster []rune) *glyph {
	g := new(glyph)
	var s string
	whitespace := false
	if len(cluster) == 1 {
		r := cluster[0]
		switch {
		case r == '\t' || r == '\n':
			s = " " // drawn as space, if at all; a tab's width is the frame's business
			whitespace = true
		case unicode.IsControl(r):
			s = "\uFFFD"
		default:
			s = string(r)
		}
	} else {
		s = string(cluster)
	}

	var (
		gs      []text.Glyph
		advance fixed.Int26_6
		notdefs int
	)
	if !whitespace && wantsEmoji(cluster) {
		gs, advance, notdefs = f.shape(f.emojiParams, s)
		if notdefs > 0 {
			if gs2, adv2, nd2 := f.shape(f.params, s); nd2 < notdefs {
				gs, advance = gs2, adv2
			}
		}
	} else {
		gs, advance, notdefs = f.shape(f.params, s)
		if !whitespace && notdefs > 0 {
			if gs2, adv2, nd2 := f.shape(f.emojiParams, s); nd2 < notdefs {
				gs, advance = gs2, adv2
			}
		}
	}

	if len(gs) > 0 {
		minX := gs[0].X
		for _, sg := range gs[1:] {
			if sg.X < minX {
				minX = sg.X
			}
		}
		for i := range gs {
			gs[i].X -= minX
		}
	}
	g.gs = gs
	g.advance = advance.Round()
	if g.advance <= 0 && !(len(cluster) == 1 && cluster[0] == '\n') {
		// A cluster with no width could not be selected or seen.  Bare
		// combining marks and joiners land here; give them room.
		g.advance = max(f.params.PxPerEm.Round()/2, 1)
	}
	if whitespace {
		g.gs = nil
	}
	return g
}

func (f *Font) shape(params text.Parameters, s string) (gs []text.Glyph, advance fixed.Int26_6, notdefs int) {
	f.shaper.LayoutString(params, s)
	for {
		sg, ok := f.shaper.NextGlyph()
		if !ok {
			break
		}
		if f.height == 0 {
			f.ascent = sg.Ascent.Ceil()
			f.height = f.ascent + sg.Descent.Ceil()
		}
		// Skip synthetic paragraph-break and empty-text sentinel glyphs
		// (not sg.Runes == 0, which Gio sets on all but the last glyph
		// of a multi-glyph cluster such as a base letter with combining
		// marks).
		if sg.Flags&text.FlagParagraphBreak != 0 || sg.ID == 0 {
			continue
		}
		if uint32(sg.ID) == 0 {
			notdefs++
		}
		advance += sg.Advance
		gs = append(gs, sg)
	}
	return gs, advance, notdefs
}

// Draw paints one laid-out line of text.
func (f *Font) Draw(ops *op.Ops, col color.NRGBA, l frame.Line) {
	// A new slice each time: the shaper's cache keeps the one it is given.
	gs := make([]text.Glyph, 0, len(l.Runes))
	for i := 0; i < len(l.Runes); {
		n := max(l.Len[i], 1)
		g := f.lookup(l.Runes[i : i+n])
		for _, sg := range g.gs {
			sg.X += fixed.I(l.X[i])
			gs = append(gs, sg)
		}
		i += n
	}
	f.drawGlyphs(ops, col, gs, l.Y)
}

// DrawString paints s on one line with its top left at (x, y).
func (f *Font) DrawString(ops *op.Ops, col color.NRGBA, s string, x, y int) {
	runes := []rune(s)
	gs := make([]text.Glyph, 0, len(runes))
	frame.EachCluster(runes, func(start, end int) bool {
		g := f.lookup(runes[start:end])
		for _, sg := range g.gs {
			sg.X += fixed.I(x)
			gs = append(gs, sg)
		}
		x += g.advance
		return true
	})
	f.drawGlyphs(ops, col, gs, y)
}

func (f *Font) drawGlyphs(ops *op.Ops, col color.NRGBA, gs []text.Glyph, y int) {
	if len(gs) == 0 {
		return
	}
	off := op.Offset(image.Pt(gs[0].X.Floor(), y+f.ascent)).Push(ops)
	path := f.shaper.Shape(gs)
	outline := clip.Outline{Path: path}.Op().Push(ops)
	paint.ColorOp{Color: col}.Add(ops)
	paint.PaintOp{}.Add(ops)
	outline.Pop()
	if call := f.shaper.Bitmaps(gs); call != (op.CallOp{}) {
		call.Add(ops)
	}
	off.Pop()
}

type discardLogger struct{}

func (discardLogger) Printf(string, ...any) {}

// A fontCatalog knows which font families are available to the shaper: built-in
// faces, installed system fonts, and CSS generic families backed by system
// fonts.
type fontCatalog struct {
	families   map[string]bool
	hasGeneric func(generic string) bool
}

// collectionFontCatalog builds a catalog containing only the faces in
// collection, with no system fonts.
func collectionFontCatalog(collection []font.FontFace) *fontCatalog {
	cat := &fontCatalog{families: make(map[string]bool)}
	for _, ff := range collection {
		if norm := gotextfont.NormalizeFamily(string(ff.Font.Typeface)); norm != "" {
			cat.families[norm] = true
		}
	}
	return cat
}

// systemFontCatalog builds a catalog containing collection and the system fonts
// indexed by fontscan (reusing the cache Gio's shaper populates).
func systemFontCatalog(collection []font.FontFace) *fontCatalog {
	cat := collectionFontCatalog(collection)
	cacheDir, _ := os.UserCacheDir()
	fps, err := fontscan.SystemFonts(discardLogger{}, cacheDir)
	if err != nil || len(fps) == 0 {
		return cat
	}
	for _, fp := range fps {
		if fp.Family != "" {
			cat.families[fp.Family] = true
		}
	}
	var (
		initOnce  bool
		sysMap    *fontscan.FontMap
		sansSerif string
	)
	cat.hasGeneric = func(generic string) bool {
		if !initOnce {
			initOnce = true
			sysMap, sansSerif = newGenericFontMap(cacheDir)
		}
		if sysMap == nil {
			return false
		}
		return matchGenericFamily(sysMap, sansSerif, generic)
	}
	return cat
}

const sentinelFamily = "\x00gamgee-sentinel"

var sentinelLocation = fontscan.Location{File: sentinelFamily}

// newGenericFontMap creates a FontMap populated with the system fonts and a
// sentinel user face.  fontscan tries exact matches and substitutions before
// user faces, so resolving the sentinel means no system font matched the query.
// It also returns the normalized family chosen for "sans-serif", which fontscan
// appends as a fallback for generic families other than serif, sans-serif, and
// monospace.
func newGenericFontMap(cacheDir string) (fm *fontscan.FontMap, sansSerif string) {
	fm = fontscan.NewFontMap(discardLogger{})
	if err := fm.UseSystemFonts(cacheDir); err != nil {
		return nil, ""
	}
	sentinel := gofont.Regular()[0]
	fm.AddFace(sentinel.Face.Face(), sentinelLocation, gotextfont.Description{
		Family: sentinelFamily,
		Aspect: gotextfont.Aspect{
			Style:   gotextfont.StyleNormal,
			Weight:  gotextfont.WeightNormal,
			Stretch: gotextfont.StretchNormal,
		},
	})
	fm.SetQuery(fontscan.Query{Families: []string{fontscan.SansSerif}})
	if face := fm.ResolveFace('M'); face != nil && fm.FontLocation(face.Font) != sentinelLocation {
		sansSerif, _ = fm.FontMetadata(face.Font)
	}
	return fm, sansSerif
}

func matchGenericFamily(fm *fontscan.FontMap, sansSerif, generic string) bool {
	switch generic {
	case fontscan.SansSerif:
		return sansSerif != ""
	case fontscan.Serif, fontscan.Monospace:
		fm.SetQuery(fontscan.Query{Families: []string{generic}})
		face := fm.ResolveFace('M')
		return face != nil && fm.FontLocation(face.Font) != sentinelLocation
	case fontscan.Cursive, fontscan.Fantasy, fontscan.Math:
		fm.SetQuery(fontscan.Query{Families: []string{generic}})
		face := fm.ResolveFace('M')
		if face == nil || fm.FontLocation(face.Font) == sentinelLocation {
			return false
		}
		fam, _ := fm.FontMetadata(face.Font)
		return fam != sansSerif
	case fontscan.Emoji:
		fm.SetQuery(fontscan.Query{Families: []string{fontscan.Emoji}})
		face := fm.ResolveFace('😀')
		if face == nil || fm.FontLocation(face.Font) == sentinelLocation {
			return false
		}
		if _, ok := face.Font.NominalGlyph('😀'); !ok {
			return false
		}
		fam, _ := fm.FontMetadata(face.Font)
		return fam != sansSerif
	default:
		return false
	}
}

func isGenericFamily(family string) bool {
	switch family {
	case fontscan.Serif, fontscan.SansSerif, fontscan.Monospace,
		fontscan.Cursive, fontscan.Fantasy, fontscan.Math, fontscan.Emoji:
		return true
	default:
		return false
	}
}

func (c *fontCatalog) has(family string) bool {
	norm := gotextfont.NormalizeFamily(family)
	if norm == "" {
		return false
	}
	if c.families[norm] {
		return true
	}
	if generic := strings.ToLower(family); isGenericFamily(generic) {
		return c.hasGeneric != nil && c.hasGeneric(generic)
	}
	return false
}

// resolveFontFamily validates a configured comma-separated typeface list
// against cat.  An empty spec selects defaultFontFamily without warning.  If
// spec is malformed or none of its listed families is available, it falls back
// to defaultFontFamily and returns a warning for the command window.
func resolveFontFamily(spec string, cat *fontCatalog) (family, warning string) {
	if spec == "" {
		return defaultFontFamily, ""
	}
	families, err := parseFontFamilies(spec)
	if err != nil {
		return defaultFontFamily, fmt.Sprintf("invalid font family %q: %v; using %s", spec, err, defaultFontFamily)
	}
	for _, f := range families {
		if cat.has(f) {
			return spec, ""
		}
	}
	if len(families) == 1 {
		return defaultFontFamily, fmt.Sprintf("font %q is not installed; using %s", families[0], defaultFontFamily)
	}
	quoted := make([]string, len(families))
	for i, f := range families {
		quoted[i] = fmt.Sprintf("%q", f)
	}
	return defaultFontFamily, fmt.Sprintf("none of the configured fonts (%s) is installed; using %s", strings.Join(quoted, ", "), defaultFontFamily)
}

// parseFontFamilies splits a comma-separated typeface list using the same
// grammar as Gio's text shaper: bare names (trimmed of surrounding whitespace)
// or single- or double-quoted names supporting \\ and escaped quotes.
func parseFontFamilies(spec string) ([]string, error) {
	var families []string
	i := 0
	skipSpace := func() {
		for i < len(spec) {
			r, sz := utf8.DecodeRuneInString(spec[i:])
			if !unicode.IsSpace(r) {
				break
			}
			i += sz
		}
	}
	for {
		skipSpace()
		if i >= len(spec) {
			return nil, errors.New("expected family name")
		}
		switch spec[i] {
		case ',':
			return nil, errors.New("expected family name before ','")
		case '"', '\'':
			quote := rune(spec[i])
			i++
			var b strings.Builder
			closed := false
			for i < len(spec) {
				r, sz := utf8.DecodeRuneInString(spec[i:])
				i += sz
				if r == quote {
					closed = true
					break
				}
				if r == '\\' {
					if i >= len(spec) {
						break
					}
					next, nsz := utf8.DecodeRuneInString(spec[i:])
					i += nsz
					if next != '\\' && next != quote {
						return nil, fmt.Errorf("illegal escape sequence \\%c", next)
					}
					b.WriteRune(next)
					continue
				}
				b.WriteRune(r)
			}
			if !closed {
				return nil, fmt.Errorf("unterminated %c-quoted family", quote)
			}
			families = append(families, strings.TrimSpace(b.String()))
		default:
			start := i
			for i < len(spec) && spec[i] != ',' {
				i++
			}
			families = append(families, strings.TrimSpace(spec[start:i]))
		}
		skipSpace()
		if i >= len(spec) {
			return families, nil
		}
		if spec[i] != ',' {
			return nil, fmt.Errorf("expected ',' before %q", spec[i:])
		}
		i++
	}
}
