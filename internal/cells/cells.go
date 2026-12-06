// Package cells draws a terminal's scene on a grid of character cells.
//
// It serves two purposes.  Tests print the grid as text and compare it with a
// golden copy, which checks what the editor shows without a graphics stack.
// And a text-mode front end can paint the same grid on a real terminal.
package cells

import (
	"image"
	"strings"

	"github.com/ixtenu/gamgee/internal/frame"
	"github.com/ixtenu/gamgee/internal/term"
)

// Measurer measures text for a grid: every grapheme cluster is one cell wide
// and every line one cell high.
type Measurer struct{}

func (Measurer) Advance([]rune) int { return 1 }
func (Measurer) LineHeight() int    { return 1 }

// A Style says what a cell is part of.
type Style uint8

const (
	Plain     Style = iota
	Text            // text of a file
	Selected        // selected text
	Preedit         // uncommitted input-method text
	Border          // a window's border
	Bar             // a scroll bar
	Thumb           // the part of a scroll bar that stands for the text in view
	Mark            // where a scroll in progress would put the thumb
	MenuText        // a menu
	MenuSel         // the menu item under the pointer
	SweepEdge       // the outline of a window being swept
)

// A Cell is one character position.
type Cell struct {
	R     rune
	Style Style
}

// A Grid is a screen of cells.
type Grid struct {
	Size  image.Point
	Cells []Cell        // row by row
	Ticks []image.Point // where a tick stands, before the cell at each point
}

func (g *Grid) at(x, y int) *Cell {
	if x < 0 || y < 0 || x >= g.Size.X || y >= g.Size.Y {
		return new(Cell) // off the screen; writes are dropped
	}
	return &g.Cells[y*g.Size.X+x]
}

func (g *Grid) set(x, y int, r rune, s Style) { *g.at(x, y) = Cell{r, s} }

func (g *Grid) fill(r image.Rectangle, c rune, s Style) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			g.set(x, y, c, s)
		}
	}
}

// box draws the outline of r with the six runes of edges: horizontal, vertical,
// and the corners from the top left clockwise.
func (g *Grid) box(r image.Rectangle, edges string, s Style) {
	e := []rune(edges)
	if r.Dx() < 1 || r.Dy() < 1 {
		return
	}
	x0, y0, x1, y1 := r.Min.X, r.Min.Y, r.Max.X-1, r.Max.Y-1
	for x := x0; x <= x1; x++ {
		g.set(x, y0, e[0], s)
		g.set(x, y1, e[0], s)
	}
	for y := y0; y <= y1; y++ {
		g.set(x0, y, e[1], s)
		g.set(x1, y, e[1], s)
	}
	g.set(x0, y0, e[2], s)
	g.set(x1, y0, e[3], s)
	g.set(x1, y1, e[4], s)
	g.set(x0, y1, e[5], s)
}

const (
	thinBox  = "─│┌┐┘└"
	thickBox = "═║╔╗╝╚"
	dotBox   = "┄┆┌┐┘└"
)

// Render draws a scene.  The scene's coordinates must be in cells, as they are
// when the terminal was given Measurer and term.CellMetrics.
func Render(s *term.Scene) *Grid {
	g := &Grid{Size: s.Screen.Size()}
	g.Cells = make([]Cell, g.Size.X*g.Size.Y)
	for i := range g.Cells {
		g.Cells[i].R = ' '
	}
	off := image.Point{}.Sub(s.Screen.Min)
	for _, w := range s.Windows {
		r := w.R.Add(off)
		g.fill(r, ' ', Plain)
		if w.Current {
			g.box(r, thickBox, Border)
		} else {
			g.box(r, thinBox, Border)
		}
		g.fill(w.Scroll.Add(off), '░', Bar)
		g.fill(w.Thumb.Add(off), '█', Thumb)
		if !w.Mark.Empty() {
			g.fill(w.Mark.Add(off), '▒', Mark)
		}
		for _, l := range w.Lines {
			for i := 0; i < len(l.Runes); {
				n := max(l.Len[i], 1)
				c := l.Runes[i]
				if c != '\n' {
					if c == '\t' {
						c = ' '
					}
					g.set(l.X[i]+off.X, l.Y+off.Y, c, Text)
				}
				i += n
			}
		}
		for _, pre := range w.Preedit {
			pre = pre.Add(off)
			for y := pre.Min.Y; y < pre.Max.Y; y++ {
				for x := pre.Min.X; x < pre.Max.X; x++ {
					g.at(x, y).Style = Preedit
				}
			}
		}
		for _, sel := range w.Selection {
			sel = sel.Add(off)
			for y := sel.Min.Y; y < sel.Max.Y; y++ {
				for x := sel.Min.X; x < sel.Max.X; x++ {
					g.at(x, y).Style = Selected
				}
			}
		}
		if w.Tick {
			g.Ticks = append(g.Ticks, w.TickAt.Add(off))
		}
	}
	if m := s.Menu; m != nil {
		r := m.R.Add(off)
		g.fill(r, ' ', MenuText)
		g.box(r, thinBox, MenuText)
		if !m.Scroll.Empty() {
			g.fill(m.Scroll.Add(off), '░', Bar)
			g.fill(m.Thumb.Add(off), '█', Thumb)
		}
		for _, it := range m.Items {
			style := MenuText
			if it.Selected {
				style = MenuSel
				g.fill(it.R.Add(off), ' ', style)
			}
			x := it.At.X + off.X
			runes := []rune(it.Text)
			frame.EachCluster(runes, func(start, _ int) bool {
				g.set(x, it.At.Y+off.Y, runes[start], style)
				x++
				return true
			})
		}
	}
	if s.Sweep != nil {
		g.box(s.Sweep.Add(off), dotBox, SweepEdge)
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
			line[x] = c.R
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
