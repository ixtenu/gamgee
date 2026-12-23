package tui

import (
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/color"

	"github.com/ixtenu/gamgee/internal/cells"
	"github.com/ixtenu/gamgee/internal/frame"
	"github.com/ixtenu/gamgee/internal/term"
)

// paint renders scene onto s using the terminal's default color palette,
// reverse video, bold/dim/underline attributes, and subtle 8-color ANSI accents
// when available.
func paint(s tcell.Screen, scene *term.Scene, m frame.Measurer) {
	g := cells.RenderWith(scene, m)
	useColor := s.Colors() >= 8

	for y := range g.Size.Y {
		rowOff := y * g.Size.X
		for x := range g.Size.X {
			c := g.Cells[rowOff+x]
			if c.Width == 0 {
				continue // trailing half of a wide cluster
			}
			s.Put(x, y, c.Text(), cellStyle(c, useColor))
		}
	}

	if badge := cursorBadge(scene.Cursor); badge != "" && g.Size.X > 0 && g.Size.Y > 0 {
		rs := []rune(badge)
		if len(rs) > g.Size.X {
			rs = rs[:g.Size.X]
		}
		startX := g.Size.X - len(rs)
		if startX > 0 && g.Cells[startX].Width == 0 {
			prev := g.Cells[startX-1]
			s.Put(startX-1, 0, " ", cellStyle(prev, useColor))
		}
		badgeStyle := tcell.StyleDefault.Reverse(true).Bold(true)
		for i, r := range rs {
			s.Put(startX+i, 0, string(r), badgeStyle)
		}
	}

	if g.CurrentTick != nil {
		s.ShowCursor(g.CurrentTick.X, g.CurrentTick.Y)
	} else {
		s.HideCursor()
	}
}

func cellStyle(c cells.Cell, useColor bool) tcell.Style {
	st := tcell.StyleDefault
	switch c.Style {
	case cells.Plain, cells.Text:
		if c.Tick {
			st = st.Underline(true)
		}
	case cells.Selected:
		st = st.Reverse(true)
	case cells.Preedit:
		st = st.Underline(true)
	case cells.Border:
		if useColor {
			if c.Command {
				st = st.Foreground(color.Teal)
			} else if c.Shell {
				st = st.Foreground(color.Green)
			}
		}
		if c.Current {
			st = st.Bold(true)
		} else {
			st = st.Dim(true)
		}
	case cells.Bar:
		st = st.Dim(true)
		if useColor {
			if c.Command {
				st = st.Foreground(color.Teal)
			} else if c.Shell {
				st = st.Foreground(color.Green)
			}
		}
	case cells.Thumb:
		if useColor {
			if c.Command {
				st = st.Foreground(color.Teal)
			} else if c.Shell {
				st = st.Foreground(color.Green)
			}
		}
	case cells.Mark:
		st = st.Reverse(true)
	case cells.MenuText:
		// default terminal fg/bg
	case cells.MenuBorder:
		if useColor {
			st = st.Foreground(color.Green)
		}
		st = st.Bold(true)
	case cells.MenuSel:
		st = st.Reverse(true).Bold(true)
	case cells.SweepEdge:
		if useColor {
			st = st.Foreground(color.Maroon)
		}
		st = st.Bold(true)
	}
	return st
}

func cursorBadge(c term.Cursor) string {
	switch c {
	case term.CursorPick:
		return "[pick]"
	case term.CursorSweep:
		return "[sweep]"
	case term.CursorLock:
		return "[busy]"
	case term.CursorWait:
		return "[wait]"
	default:
		return ""
	}
}
