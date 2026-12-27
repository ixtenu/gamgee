package term

import (
	"image"

	"github.com/ixtenu/gamgee/internal/frame"
)

// A Scene is everything the terminal has on the screen.  A front end paints it;
// the terminal keeps no picture of its own.
type Scene struct {
	Screen  image.Rectangle
	Windows []Window         // from back to front
	Menu    *Menu            // the menu that is up, if any
	Sweep   *image.Rectangle // the rectangle being swept, if any
	Cursor  Cursor
}

// A Window is one window of text with its scroll bar.
type Window struct {
	R       image.Rectangle
	Border  int  // width of the border, drawn inside R
	Current bool // the window that the keyboard types into
	Command bool // the command window
	Shell   bool // a dumb-terminal shell window opened by W
	Color   int  // counts up from 0 as windows are made, for varying their backgrounds

	Scroll image.Rectangle // the scroll bar
	Thumb  image.Rectangle // the part of it that stands for the text in view
	Mark   image.Rectangle // where a scroll in progress would put Thumb; empty if none

	Text      image.Rectangle
	Lines     []frame.Line
	Selection []image.Rectangle // highlighted text
	Preedit   []image.Rectangle // uncommitted input-method text, underlined
	Tick      bool              // the selection is empty and shows as a tick
	TickAt    image.Point       // the top of the tick
}

// A Menu is a menu on the screen.
type Menu struct {
	R      image.Rectangle
	Border int
	Items  []MenuItem      // those in view
	Scroll image.Rectangle // the scroll bar of a long menu; empty if none
	Thumb  image.Rectangle
	Popup  bool // transient non-modal popup (e.g., completion candidates)
}

// A MenuItem is one line of a menu.
type MenuItem struct {
	R        image.Rectangle // the bar that is highlighted when Selected
	At       image.Point     // the top left of the text
	Text     string
	Selected bool
}

// Scene returns what the terminal shows now.  The result shares the terminal's
// storage and is valid until the next event.
func (t *Term) Scene() *Scene {
	s := &Scene{Screen: t.screen, Cursor: t.curnow}
	for i := len(t.llist) - 1; i >= 0; i-- {
		l := t.llist[i]
		if !l.open || l.visible == visNone {
			continue
		}
		w := Window{
			R:       l.entire,
			Border:  t.met.Border,
			Current: l == t.which,
			Command: l.text == &t.cmd,
			Shell:   l.text.shell,
			Color:   l.color,
			Scroll:  l.scroll,
			Thumb:   t.thumb(l),
			Text:    l.f.R,
		}
		if w.Current {
			w.Border = t.met.Margin
		}
		if l.marked {
			w.Mark = l.mark
		}
		if l == t.which && t.preedit.l == l && len(t.preedit.runes) > 0 {
			t.preeditWindow(&w, l)
		} else {
			for j := range l.f.Lines() {
				w.Lines = append(w.Lines, l.f.Line(j))
			}
			p0, p1, ticked := flfp0p1(l)
			w.Selection = l.f.SelectionRects(p0, p1)
			if ticked {
				w.TickAt = l.f.PointOf(p0)
				w.Tick = w.TickAt.Y+t.m.LineHeight() <= l.f.R.Max.Y
			}
		}
		s.Windows = append(s.Windows, w)
	}
	if m := t.menu; m != nil {
		s.Menu = t.menuscene(m)
	} else if p := t.popup; p != nil {
		s.Menu = t.popupscene(p)
	}
	if sw := t.sweep; sw != nil && sw.phase == 2 {
		r := sw.r
		s.Sweep = &r
	} else if pk, ok := t.mode.(*pickMode); ok && pk.showCandidate && pk.candidate != nil && pk.candidate.open {
		r := pk.candidate.entire
		s.Sweep = &r
	}
	return s
}

// preeditWindow fills w's lines, selection, preedit underlines, and tick with
// the active preedit text spliced into a temporary copy of l's frame.
func (t *Term) preeditWindow(w *Window, l *Flayer) {
	p0 := t.preedit.p0 - l.origin
	p1 := t.preedit.p1 - l.origin
	if p0 < 0 || p0 > l.f.NumChars {
		for j := range l.f.Lines() {
			w.Lines = append(w.Lines, l.f.Line(j))
		}
		return
	}
	p1 = min(max(p1, p0), l.f.NumChars)
	orig := make([]rune, 0, l.f.NumChars)
	for j := range l.f.Lines() {
		orig = append(orig, l.f.Line(j).Runes...)
	}
	runes := make([]rune, 0, len(orig)-(p1-p0)+len(t.preedit.runes))
	runes = append(runes, orig[:p0]...)
	runes = append(runes, t.preedit.runes...)
	runes = append(runes, orig[p1:]...)
	var tf frame.Frame
	tf.Init(l.f.R, t.m, t.tabwidth(l))
	tf.Insert(runes, 0)
	for j := range tf.Lines() {
		w.Lines = append(w.Lines, tf.Line(j))
	}
	preEnd := p0 + len(t.preedit.runes)
	w.Preedit = tf.SelectionRects(p0, preEnd)
	s0 := p0 + t.preedit.sel0
	s1 := p0 + t.preedit.sel1
	if s0 < s1 {
		w.Selection = tf.SelectionRects(s0, s1)
	} else if s0 <= tf.NumChars {
		w.TickAt = tf.PointOf(s0)
		w.Tick = w.TickAt.Y+t.m.LineHeight() <= l.f.R.Max.Y
	}
}

func (t *Term) menuscene(m *menuMode) *Menu {
	sm := &Menu{R: m.rect, Border: t.met.MenuBorder}
	ih := t.m.LineHeight() + t.met.MenuSpacing
	for i := range m.nshown {
		text := m.items[m.off+i]
		at := image.Pt((m.textr.Min.X+m.textr.Max.X-t.stringwidth(text))/2, m.textr.Min.Y+i*ih)
		r := image.Rect(m.textr.Min.X, at.Y, m.textr.Max.X, at.Y+ih)
		inset := t.met.MenuMargin - t.met.MenuBorder
		r.Min.X -= inset
		r.Max.X += inset
		sm.Items = append(sm.Items, MenuItem{R: r, At: at, Text: text, Selected: i == m.hi})
	}
	if m.scrolling {
		sm.Scroll = m.scrollr
		r := m.scrollr
		n := len(m.items)
		r.Min.Y = m.scrollr.Min.Y + m.scrollr.Dy()*m.off/n
		r.Max.Y = m.scrollr.Min.Y + m.scrollr.Dy()*(m.off+m.nshown)/n
		minh := min(t.met.MinThumb, max(m.scrollr.Dy(), 0))
		if r.Max.Y < r.Min.Y+minh {
			if r.Min.Y+minh <= m.scrollr.Max.Y {
				r.Max.Y = r.Min.Y + minh
			} else {
				r.Min.Y = r.Max.Y - minh
			}
		}
		sm.Thumb = r.Intersect(m.scrollr)
	}
	return sm
}

// A File is a file the host has open, as the menu of files shows it.
type File struct {
	Tag int // the host's tag for it, which stays the same when it is renamed
	// Name is relative to the host's directory if the file lies within it,
	// else absolute, with ~ for the home directory.
	Name string
}

// Files returns the files the host has open, without the command window, in the
// order of the menu.
func (t *Term) Files() []File {
	var files []File
	for i, tag := range t.tag {
		if t.text[i] == &t.cmd || tag == t.cmd.tag {
			continue
		}
		files = append(files, File{Tag: tag, Name: string(t.name[i][1:])})
	}
	return files
}

// Tag returns the host's tag for the current file window, the one that commands
// apply to, and whether there is one.
func (t *Term) Tag() (int, bool) {
	if t.work == nil || !t.bound(t.work) {
		return 0, false
	}
	return t.work.text.tag, true
}
