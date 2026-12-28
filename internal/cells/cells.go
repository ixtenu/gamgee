// Package cells draws a terminal's scene on a grid of character cells.
//
// It serves two purposes.  Tests print the grid as text and compare it with a
// golden copy, which checks what the editor shows without a graphics stack.
// And the text-mode front end paints the same grid on a real terminal, using
// WideMeasurer and RenderWith to handle full grapheme clusters and wide
// characters.
package cells

import (
	"image"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/clipperhouse/displaywidth"

	"github.com/ixtenu/gamgee/internal/frame"
	"github.com/ixtenu/gamgee/internal/term"
)

// Measurer measures text for a unit-width grid: every grapheme cluster is one
// cell wide and every line one cell high.  Scenario tests use it so expected
// screens stay aligned column for column regardless of Unicode display widths.
type Measurer struct{}

func (Measurer) Advance([]rune) int { return 1 }
func (Measurer) LineHeight() int    { return 1 }

// WideMeasurer measures grapheme clusters by their terminal display width
// (1 or 2 columns), matching tcell's displaywidth calculation.  Control and
// standalone zero-width clusters occupy 1 column and render as U+FFFD so every
// cluster in a buffer occupies a clickable, selectable cell.
type WideMeasurer struct {
	EastAsianWidth bool
}

// NewWideMeasurer returns a WideMeasurer configured from RUNEWIDTH_EASTASIAN,
// matching tcell's width options.
func NewWideMeasurer() WideMeasurer {
	rw := strings.ToLower(os.Getenv("RUNEWIDTH_EASTASIAN"))
	return WideMeasurer{EastAsianWidth: rw == "1" || rw == "true" || rw == "yes"}
}

func (m WideMeasurer) opts() displaywidth.Options {
	return displaywidth.Options{EastAsianWidth: m.EastAsianWidth}
}

func (m WideMeasurer) LineHeight() int { return 1 }

func (m WideMeasurer) Advance(cluster []rune) int {
	_, w := measureCluster(cluster, m.opts())
	return w
}

func replacementWidth(opts displaywidth.Options) int {
	if !opts.EastAsianWidth {
		return 1
	}
	if w := opts.String("\uFFFD"); w == 2 {
		return 2
	}
	return 1
}

// measureCluster returns the sanitized terminal string and display width (1 or
// 2; 0 only for an empty cluster) for a grapheme cluster.
func measureCluster(cluster []rune, opts displaywidth.Options) (string, int) {
	if len(cluster) == 0 {
		return "", 0
	}
	if len(cluster) == 1 {
		r := cluster[0]
		if r >= ' ' && r <= '~' {
			return string(r), 1
		}
		if r == '\t' {
			return " ", 1
		}
		if r == '\n' {
			return "", 1
		}
		if unicode.IsControl(r) {
			return "\uFFFD", replacementWidth(opts)
		}
	}
	s := string(cluster)
	g := opts.StringGraphemes(s)
	var cl string
	w := 0
	for w == 0 && g.Next() {
		val := g.Value()
		cl += val
		w = g.Width()
	}
	if w <= 0 {
		return "\uFFFD", replacementWidth(opts)
	}
	if w > 2 {
		w = 2
	}
	return cl, w
}

// A Style says what a cell is part of.
type Style uint8

const (
	Plain      Style = iota
	Text             // text of a file
	Selected         // selected text
	Preedit          // uncommitted input-method text
	Border           // a window's border
	Bar              // a scroll bar
	Thumb            // the part of a scroll bar that stands for the text in view
	Mark             // where a scroll in progress would put the thumb
	MenuText         // a menu
	MenuBorder       // a menu's border
	MenuSel          // the menu item under the pointer
	SweepEdge        // the outline of a window being swept
)

// A Cell is one character position.
type Cell struct {
	R       rune   // primary rune (used by Grid.Rows for tests)
	Cluster string // full grapheme cluster when multi-rune or wide; empty means string(R)
	Width   uint8  // 1 normal, 2 leading half of a wide cluster, 0 trailing continuation cell
	Style   Style
	Command bool // belongs to the command window
	Shell   bool // belongs to a shell window
	Current bool // belongs to the current window
	Tick    bool // an inactive window's empty-selection tick stands at this cell
}

// Text returns the grapheme string stored in c, or " " for a continuation or
// blank cell.
func (c Cell) Text() string {
	if c.Cluster != "" {
		return c.Cluster
	}
	if c.R == 0 {
		return " "
	}
	return string(c.R)
}

// A Grid is a screen of cells.
type Grid struct {
	Size        image.Point
	Cells       []Cell        // row by row
	Ticks       []image.Point // where a tick stands, before the cell at each point
	CurrentTick *image.Point  // visible hardware cursor position for the current window, or nil
}

func (g *Grid) inBounds(x, y int) bool {
	return x >= 0 && y >= 0 && x < g.Size.X && y < g.Size.Y
}

func (g *Grid) at(x, y int) *Cell {
	if !g.inBounds(x, y) {
		return new(Cell) // off the screen; writes are dropped
	}
	return &g.Cells[y*g.Size.X+x]
}

// clearWide repairs the partner of a wide cell before (x, y) is overwritten so
// overlapping windows or menus never leave an orphaned half of a wide glyph.
func (g *Grid) clearWide(x, y int) {
	if !g.inBounds(x, y) {
		return
	}
	c := &g.Cells[y*g.Size.X+x]
	switch c.Width {
	case 2:
		if g.inBounds(x+1, y) {
			next := &g.Cells[y*g.Size.X+x+1]
			if next.Width == 0 {
				next.R = ' '
				next.Cluster = ""
				next.Width = 1
			}
		}
	case 0:
		if g.inBounds(x-1, y) {
			prev := &g.Cells[y*g.Size.X+x-1]
			if prev.Width == 2 {
				prev.R = ' '
				prev.Cluster = ""
				prev.Width = 1
			}
		}
	}
}

func (g *Grid) setCell(x, y int, r rune, s Style, cmd, shell, cur bool) {
	if !g.inBounds(x, y) {
		return
	}
	g.clearWide(x, y)
	g.Cells[y*g.Size.X+x] = Cell{
		R:       r,
		Width:   1,
		Style:   s,
		Command: cmd,
		Shell:   shell,
		Current: cur,
	}
}

func (g *Grid) putCluster(x, y int, r rune, cluster string, w int, s Style, cmd, shell, cur bool, clip image.Rectangle, trunc rune) {
	if y < clip.Min.Y || y >= clip.Max.Y || x < clip.Min.X || x >= clip.Max.X {
		return
	}
	if w <= 0 {
		w = 1
	}
	if w > 1 && x+w > clip.Max.X {
		// A wide character at the last column of its clip rectangle
		// would bleed into the border; substitute a single-width mark.
		g.setCell(x, y, trunc, s, cmd, shell, cur)
		return
	}
	if !g.inBounds(x, y) {
		return
	}
	g.clearWide(x, y)
	c := Cell{
		R:       r,
		Width:   uint8(w),
		Style:   s,
		Command: cmd,
		Shell:   shell,
		Current: cur,
	}
	if cluster != "" && (len(cluster) != utf8.RuneLen(r) || w > 1) {
		c.Cluster = cluster
	}
	g.Cells[y*g.Size.X+x] = c
	for dx := 1; dx < w; dx++ {
		if !g.inBounds(x+dx, y) {
			break
		}
		g.clearWide(x+dx, y)
		g.Cells[y*g.Size.X+x+dx] = Cell{
			R:       0,
			Width:   0,
			Style:   s,
			Command: cmd,
			Shell:   shell,
			Current: cur,
		}
	}
}

func (g *Grid) fill(r image.Rectangle, c rune, s Style, cmd, shell, cur bool) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			g.setCell(x, y, c, s, cmd, shell, cur)
		}
	}
}

// box draws the outline of r with the six runes of edges: horizontal, vertical,
// and the corners from the top left clockwise.
func (g *Grid) box(r image.Rectangle, edges string, s Style, cmd, shell, cur bool) {
	e := []rune(edges)
	if r.Dx() < 1 || r.Dy() < 1 {
		return
	}
	x0, y0, x1, y1 := r.Min.X, r.Min.Y, r.Max.X-1, r.Max.Y-1
	for x := x0; x <= x1; x++ {
		g.setCell(x, y0, e[0], s, cmd, shell, cur)
		g.setCell(x, y1, e[0], s, cmd, shell, cur)
	}
	for y := y0; y <= y1; y++ {
		g.setCell(x0, y, e[1], s, cmd, shell, cur)
		g.setCell(x1, y, e[1], s, cmd, shell, cur)
	}
	g.setCell(x0, y0, e[2], s, cmd, shell, cur)
	g.setCell(x1, y0, e[3], s, cmd, shell, cur)
	g.setCell(x1, y1, e[4], s, cmd, shell, cur)
	g.setCell(x0, y1, e[5], s, cmd, shell, cur)
}

const (
	thinBox  = "─│┌┐┘└"
	thickBox = "═║╔╗╝╚"
	dotBox   = "┄┆┌┐┘└"

	// ASCII chrome for terminals with East Asian ambiguous width (where
	// box-drawing, block, and ellipsis characters occupy two columns).
	asciiThinBox  = "-|++++"
	asciiThickBox = "=|++++"
	asciiDotBox   = ".:++++"
)

// Render draws a scene using the unit-width Measurer.  The scene's coordinates
// must be in cells, as they are when the terminal was given Measurer and
// term.CellMetrics.
func Render(s *term.Scene) *Grid {
	return RenderWith(s, Measurer{})
}

// RenderWith draws a scene whose coordinates are in cells measured with m.
func RenderWith(s *term.Scene, m frame.Measurer) *Grid {
	if m == nil {
		m = Measurer{}
	}
	wm, isWide := m.(WideMeasurer)
	var dwOpts displaywidth.Options
	if isWide {
		dwOpts = wm.opts()
	}
	thin, thick, dot := thinBox, thickBox, dotBox
	barRune, thumbRune, markRune, truncRune := '░', '█', '▒', '…'
	if isWide && wm.EastAsianWidth {
		thin, thick, dot = asciiThinBox, asciiThickBox, asciiDotBox
		barRune, thumbRune, markRune, truncRune = ':', '#', '=', '>'
	}

	g := &Grid{Size: s.Screen.Size()}
	g.Cells = make([]Cell, g.Size.X*g.Size.Y)
	for i := range g.Cells {
		g.Cells[i].R = ' '
		g.Cells[i].Width = 1
	}
	screenRect := image.Rectangle{Max: g.Size}
	off := image.Point{}.Sub(s.Screen.Min)
	for _, w := range s.Windows {
		r := w.R.Add(off)
		textClip := w.Text.Add(off).Intersect(screenRect)
		g.fill(r, ' ', Plain, w.Command, w.Shell, w.Current)
		if g.CurrentTick != nil && g.CurrentTick.In(r) {
			g.CurrentTick = nil
		}
		if w.Current {
			g.box(r, thick, Border, w.Command, w.Shell, w.Current)
		} else {
			g.box(r, thin, Border, w.Command, w.Shell, w.Current)
		}
		scrollR := w.Scroll.Add(off)
		g.fill(scrollR, barRune, Bar, w.Command, w.Shell, w.Current)
		g.fill(w.Thumb.Add(off).Intersect(scrollR), thumbRune, Thumb, w.Command, w.Shell, w.Current)
		if !w.Mark.Empty() {
			g.fill(w.Mark.Add(off).Intersect(scrollR), markRune, Mark, w.Command, w.Shell, w.Current)
		}
		for _, l := range w.Lines {
			y := l.Y + off.Y
			for i := 0; i < len(l.Runes); {
				n := max(l.Len[i], 1)
				cluster := l.Runes[i : i+n]
				c := cluster[0]
				if c != '\n' {
					x := l.X[i] + off.X
					cw := 1
					if i < len(l.W) && l.W[i] > 0 {
						cw = l.W[i]
					}
					if c == '\t' {
						// Tabs occupy l.W[i] blank cells in the frame.
						end := min(x+cw, textClip.Max.X)
						for tx := max(x, textClip.Min.X); tx < end; tx++ {
							g.setCell(tx, y, ' ', Text, w.Command, w.Shell, w.Current)
						}
					} else if isWide {
						str, dw := measureCluster(cluster, dwOpts)
						r0, _ := utf8.DecodeRuneInString(str)
						g.putCluster(x, y, r0, str, dw, Text, w.Command, w.Shell, w.Current, textClip, truncRune)
					} else {
						str := ""
						if n > 1 {
							str = string(cluster)
						}
						g.putCluster(x, y, c, str, cw, Text, w.Command, w.Shell, w.Current, textClip, truncRune)
					}
				}
				i += n
			}
		}
		for _, pre := range w.Preedit {
			pre = pre.Add(off).Intersect(textClip)
			for y := pre.Min.Y; y < pre.Max.Y; y++ {
				for x := pre.Min.X; x < pre.Max.X; x++ {
					g.at(x, y).Style = Preedit
				}
			}
		}
		for _, sel := range w.Selection {
			sel = sel.Add(off).Intersect(textClip)
			for y := sel.Min.Y; y < sel.Max.Y; y++ {
				for x := sel.Min.X; x < sel.Max.X; x++ {
					g.at(x, y).Style = Selected
				}
			}
		}
		if w.Tick {
			pt := w.TickAt.Add(off)
			g.Ticks = append(g.Ticks, pt)
			if w.Current {
				if !textClip.Empty() && pt.Y >= textClip.Min.Y && pt.Y < textClip.Max.Y {
					if pt.X == textClip.Max.X {
						pt.X = textClip.Max.X - 1
					}
					if pt.In(textClip) {
						p := pt
						g.CurrentTick = &p
					}
				}
			} else if pt.In(textClip) {
				g.at(pt.X, pt.Y).Tick = true
			}
		}
	}
	if mn := s.Menu; mn != nil {
		r := mn.R.Add(off)
		g.fill(r, ' ', MenuText, false, false, false)
		g.box(r, thin, MenuBorder, false, false, false)
		if g.CurrentTick != nil && (!mn.Popup || g.CurrentTick.In(r)) {
			g.CurrentTick = nil
		}
		if !mn.Scroll.Empty() {
			mScroll := mn.Scroll.Add(off)
			g.fill(mScroll, barRune, Bar, false, false, false)
			g.fill(mn.Thumb.Add(off).Intersect(mScroll), thumbRune, Thumb, false, false, false)
		}
		menuClip := r.Inset(mn.Border).Intersect(screenRect)
		for _, it := range mn.Items {
			style := MenuText
			if it.Selected {
				style = MenuSel
				g.fill(it.R.Add(off).Intersect(menuClip), ' ', style, false, false, false)
			}
			x := it.At.X + off.X
			y := it.At.Y + off.Y
			runes := []rune(it.Text)
			frame.EachCluster(runes, func(start, end int) bool {
				cluster := runes[start:end]
				if isWide {
					str, dw := measureCluster(cluster, dwOpts)
					r0, _ := utf8.DecodeRuneInString(str)
					g.putCluster(x, y, r0, str, dw, style, false, false, false, menuClip, truncRune)
					x += dw
				} else {
					cw := max(m.Advance(cluster), 1)
					str := ""
					if end-start > 1 {
						str = string(cluster)
					}
					g.putCluster(x, y, cluster[0], str, cw, style, false, false, false, menuClip, truncRune)
					x += cw
				}
				return true
			})
		}
	}
	if s.Sweep != nil {
		g.box(s.Sweep.Add(off), dot, SweepEdge, false, false, false)
	}
	return g
}

// Rows returns the grid as text: one string per row with trailing blanks
// removed, and for each a line of marks, empty if the row needs none.  The
// marks are '~' under each cell of selected text or of the chosen menu item,
// '_' under uncommitted preedit text, and '^' under the cell a tick stands
// before.
func (g *Grid) Rows() (rows, marks []string) {
	for y := range g.Size.Y {
		row := g.Cells[y*g.Size.X : (y+1)*g.Size.X]
		line := make([]rune, len(row))
		mark := make([]rune, len(row)+1)
		for i := range mark {
			mark[i] = ' '
		}
		for x, c := range row {
			if c.Width == 0 {
				line[x] = ' '
			} else {
				line[x] = c.R
			}
			switch c.Style {
			case Selected, MenuSel:
				mark[x] = '~'
			case Preedit:
				mark[x] = '_'
			}
		}
		for _, p := range g.Ticks {
			if p.Y == y && 0 <= p.X && p.X < len(mark) {
				mark[p.X] = '^'
			}
		}
		rows = append(rows, strings.TrimRight(string(line), " "))
		marks = append(marks, strings.TrimRight(string(mark), " "))
	}
	return rows, marks
}

// String returns the rows of the grid, each followed by its marks if it has
// any.
func (g *Grid) String() string {
	var b strings.Builder
	rows, marks := g.Rows()
	for i, row := range rows {
		b.WriteString(row)
		b.WriteByte('\n')
		if marks[i] != "" {
			b.WriteString(marks[i])
			b.WriteByte('\n')
		}
	}
	return b.String()
}
