//go:build !nogui

package gui

import (
	"flag"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/gpu/headless"
	"gioui.org/op"
	"golang.org/x/image/math/fixed"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/term"
)

var pngDir = flag.String("png", "", "write the pictures TestPaint draws to this directory")

// A session is a terminal and host joined by a link, as in the real program but
// driven by the test rather than by a window.
type session struct {
	t    *testing.T
	link *link.Link
	term *term.Term
	done chan string
	msec uint32
}

func newSession(t *testing.T, f *Font, size image.Point, files ...string) *session {
	s := &session{t: t, link: link.New(nil), done: make(chan string, 1), msec: 1000}
	s.term = term.New(term.Config{
		Measurer: f,
		Metrics:  term.PixelMetrics(1),
		Screen:   image.Rectangle{Max: size},
		Send:     s.link.Send,
	})
	go func() {
		status := core.Run(core.Config{Files: files}, s.link.Host(), s.link.Host(), os.Stderr)
		s.link.Done()
		s.done <- status
	}()
	t.Cleanup(func() {
		s.link.Close()
		select {
		case <-s.done:
		case <-time.After(10 * time.Second):
			t.Error("host did not exit")
		}
	})
	s.settle()
	return s
}

func (s *session) settle() {
	for {
		s.link.WaitIdle()
		data := s.link.Recv()
		if len(data) == 0 {
			break
		}
		s.term.HostData(data)
	}
	for _, e := range s.term.Errors() {
		s.t.Errorf("terminal: %s", e)
	}
}

func (s *session) mouse(x, y, buttons int) {
	s.msec += 10
	s.term.Mouse(image.Pt(x, y), buttons, 0, s.msec)
	s.settle()
}

func (s *session) typ(text string) {
	for _, r := range text {
		s.term.Type(string(r))
		s.settle()
	}
}

// TestPaint draws a session with Gio's renderer, off screen, and checks a few
// pixels: enough to know that windows, text, and menus reach the screen in the
// right places and colors.  With -png it also saves the pictures, for a person
// to look at.
func TestPaint(t *testing.T) {
	size := image.Pt(640, 400)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skipf("no way to draw off screen here: %v", err)
	}
	defer win.Release()

	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("hello world\n\tindented\nsecond line\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	shaper := NewShaper(false, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))
	p := &Painter{Font: f, Theme: DefaultTheme(), Scale: 1}
	th := p.Theme
	s := newSession(t, f, size, "f.txt")

	shot := func(name string) *image.RGBA {
		t.Helper()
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
			out, err := os.Create(filepath.Join(*pngDir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			if err := png.Encode(out, img); err != nil {
				t.Fatal(err)
			}
		}
		return img
	}
	is := func(img *image.RGBA, x, y int, want color.NRGBA, what string) {
		t.Helper()
		got := img.RGBAAt(x, y)
		if got.R != want.R || got.G != want.G || got.B != want.B {
			t.Errorf("%s: pixel at %d,%d is %v, want %v", what, x, y, got, want)
		}
	}
	// ink reports whether any pixel in r is the text color.
	ink := func(img *image.RGBA, r image.Rectangle) bool {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				if c := img.RGBAAt(x, y); c.R == th.Text.R && c.G == th.Text.G && c.B == th.Text.B {
					return true
				}
			}
		}
		return false
	}

	// At first there is only the command window, across the top fifth.
	img := shot("1-start")
	is(img, 320, 40, th.CmdBack, "command window")
	is(img, 1, 40, th.CmdBorder, "command window's border")
	is(img, 320, 200, th.Screen, "below the command window")

	// The button 3 menu.
	s.mouse(320, 200, keys.B3)
	img = shot("2-menu")
	sc := s.term.Scene()
	if sc.Menu == nil {
		t.Fatal("no menu")
	}
	var file image.Point
	for _, it := range sc.Menu.Items {
		if it.Selected {
			is(img, it.R.Min.X+1, it.R.Min.Y+1, th.MenuHigh, "chosen menu item")
		}
		if len(it.Text) > 5 && it.Text[len(it.Text)-5:] == "f.txt" {
			file = it.At
		}
	}
	is(img, sc.Menu.R.Min.X, sc.Menu.R.Min.Y, th.MenuBorder, "menu's border")

	// Open the file in the default window and select a word.
	s.mouse(file.X, file.Y, keys.B3)
	s.mouse(file.X, file.Y, 0)
	s.mouse(320, 200, keys.B3)
	s.mouse(320, 200, 0)
	sc = s.term.Scene()
	if len(sc.Windows) != 2 {
		t.Fatalf("%d windows, want 2", len(sc.Windows))
	}
	w := sc.Windows[1]
	if len(w.Lines) < 3 {
		t.Fatalf("the file's window shows %d lines, want 3", len(w.Lines))
	}
	img = shot("3-file")
	is(img, w.R.Max.X-20, w.R.Max.Y-20, th.Back[0], "file window")
	is(img, w.R.Min.X+1, w.R.Min.Y+1, th.Border, "file window's border")
	advX := f.Advance([]rune{'x'})
	if first := image.Rect(w.Text.Min.X, w.Text.Min.Y, w.Text.Min.X+11*advX, w.Text.Min.Y+f.LineHeight()); !ink(img, first) {
		t.Errorf("no text drawn in %v", first)
	}
	// The second line begins with a tab: nothing is drawn in its width.
	l := w.Lines[1]
	if tab := image.Rect(l.X[0], l.Y, l.X[0]+l.W[0], l.Y+f.LineHeight()); ink(img, tab) {
		t.Errorf("something drawn inside the tab at %v", tab)
	}
	if want := 8 * f.Advance([]rune{'0'}); l.W[0] != want {
		t.Errorf("tab is %d wide, want %d", l.W[0], want)
	}

	x0 := w.Text.Min.X + 6*advX
	y0 := w.Text.Min.Y + f.LineHeight()/2
	s.mouse(x0, y0, keys.B1)
	s.mouse(x0+5*advX, y0, keys.B1)
	s.mouse(x0+5*advX, y0, 0)
	img = shot("4-selection")
	is(img, x0+1, w.Text.Min.Y+1, th.High, "selected text")
	is(img, x0-3, w.Text.Min.Y+1, th.Back[0], "left of the selection")

	// Typing replaces the selection and shows at once.
	s.typ("there")
	shot("5-typed")
	sc = s.term.Scene()
	if got := string(sc.Windows[1].Lines[0].Runes); got != "hello there\n" {
		t.Errorf("first line is %q after typing, want %q", got, "hello there\n")
	}
}

func TestPaintNegativeWindowColor(t *testing.T) {
	th := DefaultTheme()
	th.Back = []color.NRGBA{rgb(0xFFFFEA), rgb(0xEAFFEA)}
	p := Painter{Theme: th, Scale: 1}
	var ops op.Ops
	p.Paint(&ops, &term.Scene{
		Screen: image.Rect(0, 0, 100, 100),
		Windows: []term.Window{
			{R: image.Rect(0, 0, 100, 100), Color: -1},
		},
	})
}
