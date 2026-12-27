//go:build !nogui

package gui

import (
	"image"
	"image/color"
	"slices"

	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/ixtenu/gamgee/internal/config"
	"github.com/ixtenu/gamgee/internal/term"
)

// A Theme is the colors the editor is drawn in.
type Theme struct {
	Screen color.NRGBA // behind the windows

	Text   color.NRGBA
	Back   []color.NRGBA // backgrounds of file windows, taken in turn; not empty
	High   color.NRGBA   // behind selected text; if transparent, worked out from Back and Text
	Border color.NRGBA

	CmdText   color.NRGBA // the command window; if transparent, Text is used
	CmdBack   color.NRGBA
	CmdHigh   color.NRGBA // behind selected text; if transparent, worked out from CmdBack and CmdText
	CmdBorder color.NRGBA

	ShellText   color.NRGBA // shell windows; if transparent, Text is used
	ShellBack   color.NRGBA
	ShellHigh   color.NRGBA // behind selected text; if transparent, worked out from ShellBack and ShellText
	ShellBorder color.NRGBA

	MenuBack   color.NRGBA
	MenuText   color.NRGBA
	MenuHigh   color.NRGBA // behind the chosen item
	MenuHText  color.NRGBA // text of the chosen item
	MenuBorder color.NRGBA

	Sweep color.NRGBA // outline of a window being swept
}

func rgb(c uint32) color.NRGBA {
	return color.NRGBA{R: uint8(c >> 16), G: uint8(c >> 8), B: uint8(c), A: 0xFF}
}

// DefaultTheme is the colors of sam on Plan 9: pale yellow windows, a pale blue
// command window, and green menus.
func DefaultTheme() Theme {
	return Theme{
		Screen:      rgb(0xFFFFFF),
		Text:        rgb(0x000000),
		Back:        []color.NRGBA{rgb(0xFFFFEA)},
		High:        rgb(0xEEEE9E),
		Border:      rgb(0x99994C),
		CmdText:     rgb(0x000000),
		CmdBack:     rgb(0xEAFFFF),
		CmdHigh:     rgb(0x9EEEEE),
		CmdBorder:   rgb(0x8888CC),
		ShellText:   rgb(0x000000),
		ShellBack:   rgb(0xFFFFFF),
		ShellHigh:   rgb(0xD2EFEF),
		ShellBorder: rgb(0x55AAAA),
		MenuBack:    rgb(0xEAFFEA),
		MenuText:    rgb(0x000000),
		MenuHigh:    rgb(0x448844),
		MenuHText:   rgb(0xEAFFEA),
		MenuBorder:  rgb(0x88CC88),
		Sweep:       rgb(0xBB5D5D),
	}
}

// ThemeFromColors returns the default theme with the given colors put in place
// of its own.  Setting foreground or background in c switches to a custom
// scheme where the command window, shell windows, and menus inherit those
// colors unless overridden by c.Command, c.Shell, or c.Menu.  When neither
// foreground nor background is set in c, Gamgee keeps its default colors for
// any element not overridden.
func ThemeFromColors(c config.Colors) Theme {
	th := DefaultTheme()
	if c.Border != nil {
		th.Border, th.CmdBorder, th.ShellBorder, th.MenuBorder = *c.Border, *c.Border, *c.Border, *c.Border
	}
	if c.Foreground != nil || len(c.Background) > 0 {
		if len(c.Background) > 0 {
			th.Back = slices.Clone(c.Background)
		} else {
			th.Back = []color.NRGBA{rgb(0xFFFFFF)}
		}
		if c.Foreground != nil {
			th.Text = *c.Foreground
		} else {
			th.Text = autoText(th.Back[0])
		}
		th.Screen = mix(th.Back[0], th.Text, 0.15)
		th.High = color.NRGBA{} // worked out for each window
		if c.Border == nil {
			th.Border = mix(th.Back[0], th.Text, 0.5)
		}
		th.CmdText = th.Text
		th.CmdBack = th.Back[0]
		th.CmdHigh = color.NRGBA{}
		th.CmdBorder = th.Border
		th.ShellText = th.Text
		th.ShellBack = th.Back[0]
		th.ShellHigh = color.NRGBA{}
		th.ShellBorder = th.Border
		th.MenuBack = th.Back[0]
		th.MenuText = th.Text
		th.MenuHigh = th.Text
		th.MenuHText = th.Back[0]
		th.MenuBorder = th.Border
	}

	if c.Command.Border != nil {
		th.CmdBorder = *c.Command.Border
	}
	if c.Command.Foreground != nil || c.Command.Background != nil {
		if c.Command.Background != nil {
			th.CmdBack = *c.Command.Background
		}
		switch {
		case c.Command.Foreground != nil:
			th.CmdText = *c.Command.Foreground
		case c.Foreground != nil:
			th.CmdText = *c.Foreground
		default:
			th.CmdText = autoText(th.CmdBack)
		}
		th.CmdHigh = color.NRGBA{}
		if c.Command.Border == nil && c.Border == nil {
			th.CmdBorder = mix(th.CmdBack, th.CmdText, 0.5)
		}
	}

	if c.Shell.Border != nil {
		th.ShellBorder = *c.Shell.Border
	}
	if c.Shell.Foreground != nil || c.Shell.Background != nil {
		if c.Shell.Background != nil {
			th.ShellBack = *c.Shell.Background
		}
		switch {
		case c.Shell.Foreground != nil:
			th.ShellText = *c.Shell.Foreground
		case c.Foreground != nil:
			th.ShellText = *c.Foreground
		default:
			th.ShellText = autoText(th.ShellBack)
		}
		th.ShellHigh = color.NRGBA{}
		if c.Shell.Border == nil && c.Border == nil {
			th.ShellBorder = mix(th.ShellBack, th.ShellText, 0.5)
		}
	}

	if c.Menu.Border != nil {
		th.MenuBorder = *c.Menu.Border
	}
	if c.Menu.Foreground != nil || c.Menu.Background != nil {
		if c.Menu.Background != nil {
			th.MenuBack = *c.Menu.Background
		}
		switch {
		case c.Menu.Foreground != nil:
			th.MenuText = *c.Menu.Foreground
		case c.Foreground != nil:
			th.MenuText = *c.Foreground
		default:
			th.MenuText = autoText(th.MenuBack)
		}
		th.MenuHigh = th.MenuText
		th.MenuHText = th.MenuBack
		if c.Menu.Border == nil && c.Border == nil {
			th.MenuBorder = mix(th.MenuBack, th.MenuText, 0.5)
		}
	}

	return th
}

// autoText returns black on light backgrounds and white on dark ones.
func autoText(bg color.NRGBA) color.NRGBA {
	if int(bg.R)+int(bg.G)+int(bg.B) < 3*0x80 {
		return rgb(0xFFFFFF)
	}
	return rgb(0x000000)
}

// mix returns the color a fraction t of the way from a to b.
func mix(a, b color.NRGBA, t float32) color.NRGBA {
	f := func(x, y uint8) uint8 { return uint8(float32(x) + (float32(y)-float32(x))*t + 0.5) }
	return color.NRGBA{R: f(a.R, b.R), G: f(a.G, b.G), B: f(a.B, b.B), A: 0xFF}
}

// A Painter draws scenes.
type Painter struct {
	Font  *Font
	Theme Theme
	Scale int // pixels per unit of line width; at least 1
}

func fill(ops *op.Ops, r image.Rectangle, c color.NRGBA) {
	if r.Empty() {
		return
	}
	area := clip.Rect(r).Push(ops)
	paint.ColorOp{Color: c}.Add(ops)
	paint.PaintOp{}.Add(ops)
	area.Pop()
}

// border draws a border of width w just inside r.
func border(ops *op.Ops, r image.Rectangle, w int, c color.NRGBA) {
	if w <= 0 || r.Empty() {
		return
	}
	if 2*w >= r.Dx() || 2*w >= r.Dy() {
		fill(ops, r, c)
		return
	}
	fill(ops, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+w), c)
	fill(ops, image.Rect(r.Min.X, r.Max.Y-w, r.Max.X, r.Max.Y), c)
	fill(ops, image.Rect(r.Min.X, r.Min.Y+w, r.Min.X+w, r.Max.Y-w), c)
	fill(ops, image.Rect(r.Max.X-w, r.Min.Y+w, r.Max.X, r.Max.Y-w), c)
}

// Paint draws s.
func (p *Painter) Paint(ops *op.Ops, s *term.Scene) {
	th := &p.Theme
	screen := clip.Rect(s.Screen).Push(ops)
	fill(ops, s.Screen, th.Screen)
	for i := range s.Windows {
		p.window(ops, &s.Windows[i])
	}
	if s.Menu != nil {
		p.menu(ops, s.Menu)
	}
	if s.Sweep != nil {
		border(ops, *s.Sweep, 2*p.Scale, th.Sweep)
	}
	screen.Pop()
}

func (p *Painter) window(ops *op.Ops, w *term.Window) {
	th := &p.Theme
	fg, back, high, bord := th.Text, th.Back[max(w.Color, 0)%len(th.Back)], th.High, th.Border
	if w.Command {
		fg, back, high, bord = th.CmdText, th.CmdBack, th.CmdHigh, th.CmdBorder
		if fg.A == 0 {
			fg = th.Text
		}
	} else if w.Shell {
		fg, back, high, bord = th.ShellText, th.ShellBack, th.ShellHigh, th.ShellBorder
		if fg.A == 0 {
			fg = th.Text
		}
	}
	if high.A == 0 {
		high = mix(back, fg, 0.25)
	}
	area := clip.Rect(w.R).Push(ops)
	fill(ops, w.R, back)
	border(ops, w.R, w.Border, bord)

	// The scroll bar is a trough in the border's color with a gap in it,
	// the thumb, where the background shows through.
	fill(ops, w.Scroll, bord)
	thumb := w.Thumb
	thumb.Max.X -= p.Scale
	fill(ops, thumb.Intersect(w.Scroll), back)
	if !w.Mark.Empty() {
		mark := w.Mark
		mark.Max.X -= p.Scale
		fill(ops, mark.Intersect(w.Scroll), high)
	}

	text := clip.Rect(w.Text).Push(ops)
	for _, r := range w.Selection {
		fill(ops, r, high)
	}
	for _, l := range w.Lines {
		p.Font.Draw(ops, fg, l)
	}
	for _, r := range w.Preedit {
		fill(ops, image.Rect(r.Min.X, r.Max.Y-p.Scale, r.Max.X, r.Max.Y), fg)
	}
	text.Pop()
	if w.Tick {
		p.tick(ops, w.TickAt, fg)
	}
	area.Pop()
}

// tick draws the mark for an empty selection: a thin upright with a small box
// at each end, like sam's.
func (p *Painter) tick(ops *op.Ops, at image.Point, c color.NRGBA) {
	s := p.Scale
	h := p.Font.LineHeight()
	x := at.X - s/2
	fill(ops, image.Rect(x, at.Y, x+s, at.Y+h), c)
	fill(ops, image.Rect(x-s, at.Y, x+2*s, at.Y+3*s), c)
	fill(ops, image.Rect(x-s, at.Y+h-3*s, x+2*s, at.Y+h), c)
}

func (p *Painter) menu(ops *op.Ops, m *term.Menu) {
	th := &p.Theme
	area := clip.Rect(m.R).Push(ops)
	fill(ops, m.R, th.MenuBack)
	border(ops, m.R, m.Border, th.MenuBorder)
	if !m.Scroll.Empty() {
		border(ops, m.Thumb, p.Scale, th.MenuBorder)
		fill(ops, m.Thumb.Inset(p.Scale), th.MenuHigh)
	}
	for _, it := range m.Items {
		col := th.MenuText
		if it.Selected {
			fill(ops, it.R, th.MenuHigh)
			col = th.MenuHText
		}
		p.Font.DrawString(ops, col, it.Text, it.At.X, it.At.Y)
	}
	area.Pop()
}
