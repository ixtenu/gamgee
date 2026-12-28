package cells

import (
	"image"
	"testing"

	"github.com/ixtenu/gamgee/internal/frame"
	"github.com/ixtenu/gamgee/internal/term"
)

func TestWideMeasurer(t *testing.T) {
	m := WideMeasurer{}
	if m.LineHeight() != 1 {
		t.Fatalf("LineHeight = %d, want 1", m.LineHeight())
	}
	cases := []struct {
		name string
		in   string
		want int
	}{
		{"ascii", "a", 1},
		{"space", " ", 1},
		{"tab", "\t", 1},
		{"control", "\x01", 1},
		{"combining", "e\u0301", 1},
		{"standalone-zwsp", "\u200B", 1},
		{"cjk", "漢", 2},
		{"fullwidth", "Ａ", 2},
		{"flag", "🇺🇸", 2},
		{"zwj-family", "👨‍👩‍👧‍👦", 2},
		{"emoji-vs16", "❤️", 2},
	}
	for _, tc := range cases {
		if got := m.Advance([]rune(tc.in)); got != tc.want {
			t.Errorf("%s (%q): Advance = %d, want %d", tc.name, tc.in, got, tc.want)
		}
	}
}

func makeFrameLine(r image.Rectangle, m frame.Measurer, s string) frame.Line {
	var f frame.Frame
	f.Init(r, m, 8)
	f.Insert([]rune(s), 0)
	return f.Line(0)
}

func TestRenderWideAndOverlap(t *testing.T) {
	m := WideMeasurer{}
	backRect := image.Rect(0, 0, 12, 4)
	backText := image.Rect(2, 1, 11, 3)
	line := makeFrameLine(backText, m, "a漢e\u0301b")

	// A foreground window overlaps the right half of '漢' (which sits at x=3,4).
	frontRect := image.Rect(4, 0, 12, 4)
	scene := &term.Scene{
		Screen: image.Rect(0, 0, 12, 4),
		Windows: []term.Window{
			{
				R:      backRect,
				Border: 1,
				Scroll: image.Rect(1, 1, 2, 3),
				Thumb:  image.Rect(1, 1, 2, 3),
				Text:   backText,
				Lines:  []frame.Line{line},
				Tick:   true,
				TickAt: image.Pt(2, 1),
			},
			{
				R:       frontRect,
				Border:  1,
				Current: true,
				Scroll:  image.Rect(5, 1, 6, 3),
				Thumb:   image.Rect(5, 1, 6, 3),
				Text:    image.Rect(6, 1, 11, 3),
				Tick:    true,
				TickAt:  image.Pt(6, 1),
			},
		},
	}

	g := RenderWith(scene, m)
	// Cell (2, 1) holds 'a' and the inactive window tick.
	if c := g.at(2, 1); c.R != 'a' || c.Width != 1 || !c.Tick {
		t.Errorf("cell(2,1) = %+v; want 'a' width 1 tick", *c)
	}
	// Cell (3, 1) was the left half of '漢'; because frontRect covered its
	// right half at (4, 1), (3, 1) must be cleared to a plain space.
	if c := g.at(3, 1); c.R != ' ' || c.Cluster != "" || c.Width != 1 {
		t.Errorf("cell(3,1) after right-half overlap = %+v; want space width 1", *c)
	}
	// Cell (4, 1) is the front window's left border.
	if c := g.at(4, 1); c.R != '║' || c.Width != 1 || c.Style != Border {
		t.Errorf("cell(4,1) = %+v; want '║' border", *c)
	}
	if g.CurrentTick == nil || *g.CurrentTick != image.Pt(6, 1) {
		t.Errorf("CurrentTick = %v, want (6,1)", g.CurrentTick)
	}
}

func TestRenderWideLeftOverlapAndMenu(t *testing.T) {
	m := WideMeasurer{}
	backRect := image.Rect(0, 0, 14, 5)
	backText := image.Rect(2, 1, 13, 4)
	line := makeFrameLine(backText, m, "漢字e\u0301")

	// Front window covers the left half of '字' (which spans x=4,5), ending at x=5.
	frontRect := image.Rect(0, 0, 5, 5)
	scene := &term.Scene{
		Screen: image.Rect(0, 0, 14, 5),
		Windows: []term.Window{
			{
				R:       backRect,
				Border:  1,
				Current: true,
				Scroll:  image.Rect(1, 1, 2, 4),
				Thumb:   image.Rect(1, 1, 2, 4),
				Text:    backText,
				Lines:   []frame.Line{line},
				Tick:    true,
				TickAt:  image.Pt(2, 1), // covered by frontRect
			},
			{
				R:      frontRect,
				Border: 1,
				Scroll: image.Rect(1, 1, 2, 4),
				Thumb:  image.Rect(1, 1, 2, 4),
				Text:   image.Rect(2, 1, 4, 4),
			},
		},
		Menu: &term.Menu{
			R:      image.Rect(7, 2, 14, 5),
			Border: 1,
			Items: []term.MenuItem{
				{
					R:        image.Rect(8, 3, 13, 4),
					At:       image.Pt(8, 3),
					Text:     "漢a",
					Selected: true,
				},
			},
		},
	}

	g := RenderWith(scene, m)
	// Cell (5, 1) was the continuation cell of '字'; since (4, 1) was
	// overwritten by frontRect's border, (5, 1) must be cleared to space.
	if c := g.at(5, 1); c.R != ' ' || c.Width != 1 {
		t.Errorf("cell(5,1) after left-half overlap = %+v; want space width 1", *c)
	}
	// Cell (6, 1) keeps the full combining cluster "e\u0301".
	if c := g.at(6, 1); c.Text() != "e\u0301" || c.Width != 1 {
		t.Errorf("cell(6,1) = %+v (Text=%q); want e+acute width 1", *c, c.Text())
	}
	// Covered CurrentTick must be cleared.
	if g.CurrentTick != nil {
		t.Errorf("CurrentTick = %v, want nil (covered by front window)", g.CurrentTick)
	}
	// Menu item "漢a" advances by 2 cells for '漢' and places 'a' at x=10.
	if c := g.at(8, 3); c.Text() != "漢" || c.Width != 2 || c.Style != MenuSel {
		t.Errorf("menu cell(8,3) = %+v; want '漢' width 2 MenuSel", *c)
	}
	if c := g.at(9, 3); c.Width != 0 || c.Style != MenuSel {
		t.Errorf("menu cell(9,3) = %+v; want continuation MenuSel", *c)
	}
	if c := g.at(10, 3); c.Text() != "a" || c.Width != 1 || c.Style != MenuSel {
		t.Errorf("menu cell(10,3) = %+v; want 'a' width 1 MenuSel", *c)
	}
}

func TestRenderWideNarrowClip(t *testing.T) {
	m := WideMeasurer{}
	textRect := image.Rect(2, 1, 3, 2) // 1 column wide
	line := makeFrameLine(textRect, m, "漢")
	scene := &term.Scene{
		Screen: image.Rect(0, 0, 5, 3),
		Windows: []term.Window{
			{
				R:       image.Rect(0, 0, 4, 3),
				Border:  1,
				Current: true,
				Scroll:  image.Rect(1, 1, 2, 2),
				Thumb:   image.Rect(1, 1, 2, 2),
				Text:    textRect,
				Lines:   []frame.Line{line},
			},
		},
	}
	g := RenderWith(scene, m)
	if c := g.at(2, 1); c.R != '…' || c.Width != 1 {
		t.Errorf("narrow-clipped wide cell = %+v; want '…' width 1", *c)
	}
	if c := g.at(3, 1); c.R != '║' || c.Style != Border {
		t.Errorf("border cell(3,1) = %+v; want intact '║' border", *c)
	}
}

func TestRenderEastAsianASCII(t *testing.T) {
	m := WideMeasurer{EastAsianWidth: true}
	textRect := image.Rect(2, 1, 3, 2) // 1 column wide
	line := makeFrameLine(textRect, m, "漢")
	sweep := image.Rect(0, 0, 5, 3)
	scene := &term.Scene{
		Screen: image.Rect(0, 0, 5, 3),
		Windows: []term.Window{
			{
				R:       image.Rect(0, 0, 4, 3),
				Border:  1,
				Current: true,
				Scroll:  image.Rect(1, 1, 2, 2),
				Thumb:   image.Rect(1, 1, 2, 2),
				Text:    textRect,
				Lines:   []frame.Line{line},
			},
		},
		Sweep: &sweep,
	}
	g := RenderWith(scene, m)
	if c := g.at(2, 1); c.R != '>' || c.Width != 1 {
		t.Errorf("narrow-clipped wide cell = %+v; want '>' width 1", *c)
	}
	if c := g.at(1, 1); c.R != '#' || c.Width != 1 || c.Style != Thumb {
		t.Errorf("thumb cell(1,1) = %+v; want '#' width 1 Thumb", *c)
	}
	if c := g.at(3, 1); c.R != '|' || c.Width != 1 || c.Style != Border {
		t.Errorf("border cell(3,1) = %+v; want '|' width 1 Border", *c)
	}
	if c := g.at(0, 0); c.R != '+' || c.Width != 1 || c.Style != SweepEdge {
		t.Errorf("sweep corner cell(0,0) = %+v; want '+' width 1 SweepEdge", *c)
	}
}

func TestCurrentTickClampedInsideTextClip(t *testing.T) {
	m := WideMeasurer{}
	textRect := image.Rect(2, 1, 5, 2) // 3 columns: X = 2, 3, 4; border at X = 5
	scene := &term.Scene{
		Screen: image.Rect(0, 0, 6, 3),
		Windows: []term.Window{
			{
				R:       image.Rect(0, 0, 6, 3),
				Border:  1,
				Current: true,
				Scroll:  image.Rect(1, 1, 2, 2),
				Thumb:   image.Rect(1, 1, 2, 2),
				Text:    textRect,
				Tick:    true,
				TickAt:  image.Pt(5, 1), // at textRect.Max.X (right border)
			},
		},
	}
	g := RenderWith(scene, m)
	if g.CurrentTick == nil || *g.CurrentTick != image.Pt(4, 1) {
		t.Fatalf("CurrentTick = %v, want (4,1)", g.CurrentTick)
	}

	// An empty text area must omit CurrentTick rather than placing it on a border.
	scene.Windows[0].Text = image.Rect(2, 1, 2, 2)
	scene.Windows[0].TickAt = image.Pt(2, 1)
	g = RenderWith(scene, m)
	if g.CurrentTick != nil {
		t.Fatalf("CurrentTick on empty text clip = %v, want nil", *g.CurrentTick)
	}
}
