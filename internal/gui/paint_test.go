//go:build !nogui

package gui

import (
	"flag"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/gpu/headless"
	"gioui.org/op"
	"golang.org/x/image/math/fixed"

	"github.com/ixtenu/gamgee/internal/config"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/term"
)

var pngDir = flag.String("png", "", "write the pictures TestPaint draws to this directory")

func TestMain(m *testing.M) {
	// On headless Unix runs (no X11 or Wayland display), ask Mesa EGL to
	// use its surfaceless platform rather than failing initialization and
	// falling back to Gio's Vulkan headless path (which can panic under
	// software lavapipe on FreeBSD).
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" &&
		os.Getenv("EGL_PLATFORM") == "" &&
		os.Getenv("DISPLAY") == "" &&
		os.Getenv("WAYLAND_DISPLAY") == "" {
		os.Setenv("EGL_PLATFORM", "surfaceless")
	}
	os.Exit(m.Run())
}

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
	s := newSession(t, f, size)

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

	// With no files on the command line there is only the command window,
	// across the top fifth.
	img := shot("1-start")
	is(img, 320, 40, th.CmdBack, "command window")
	is(img, 1, 40, th.CmdBorder, "command window's border")
	is(img, 320, 200, th.Screen, "below the command window")

	// With a file on the command line, it opens automatically below the
	// command window with keyboard focus.
	s = newSession(t, f, size, "f.txt")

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

	// Choosing f.txt from menu 3 brings its window to the front.
	s.mouse(file.X, file.Y, keys.B3)
	s.mouse(file.X, file.Y, 0)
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

	// Completion popup below the command window, with hover highlight.
	for _, name := range []string{"alpha.txt", "alphabet.txt", "beta.txt", "gamma.txt"} {
		if err := os.WriteFile(name, nil, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir("sub", 0o777); err != nil {
		t.Fatal(err)
	}
	ck, _ := keys.ParseKey("C-k")
	cf, _ := keys.ParseKey("C-f")
	s.term.Key(ck)
	s.settle()
	s.typ("B ")
	s.term.Key(cf)
	s.settle()
	sc = s.term.Scene()
	if sc.Menu == nil || len(sc.Menu.Items) < 5 {
		t.Fatalf("expected completion popup with >=5 items, got %#v", sc.Menu)
	}
	hi := sc.Menu.Items[1].At
	s.mouse(hi.X, hi.Y, 0)
	img = shot("6-complete")
	sc = s.term.Scene()
	if sc.Menu == nil || !sc.Menu.Items[1].Selected {
		t.Fatalf("expected item 1 highlighted on hover, got %#v", sc.Menu)
	}
	is(img, sc.Menu.R.Min.X, sc.Menu.R.Min.Y, th.MenuBorder, "completion popup border")
	is(img, sc.Menu.Items[1].R.Min.X+1, sc.Menu.Items[1].R.Min.Y+1, th.MenuHigh, "hovered candidate")
	if !ink(img, sc.Menu.Items[0].R) {
		t.Errorf("no candidate text drawn in %v", sc.Menu.Items[0].R)
	}

	// Shell window uses ShellBack, ShellBorder, and ShellText.
	if runtime.GOOS == "windows" {
		return
	}
	s.term.RunCommand("W printf 'shell %s\\n' ok")
	deadline := time.Now().Add(5 * time.Second)
	var sw term.Window
	for time.Now().Before(deadline) {
		s.settle()
		sc = s.term.Scene()
		found := false
		for _, w := range sc.Windows {
			if w.Shell {
				sw = w
				for _, ln := range w.Lines {
					if string(ln.Runes) == "[exit]\n" {
						found = true
					}
				}
			}
		}
		if found {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sw.Shell {
		t.Fatal("no shell window opened")
	}
	img = shot("7-shell")
	is(img, sw.R.Max.X-20, sw.R.Max.Y-20, th.ShellBack, "shell window")
	is(img, sw.R.Min.X+1, sw.R.Min.Y+1, th.ShellBorder, "shell window's border")
	if first := image.Rect(sw.Text.Min.X, sw.Text.Min.Y, sw.Text.Min.X+8*advX, sw.Text.Min.Y+f.LineHeight()); !ink(img, first) {
		t.Errorf("no shell text drawn in %v", first)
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

func TestThemeFromColors(t *testing.T) {
	ptr := func(c color.NRGBA) *color.NRGBA { return &c }
	def := DefaultTheme()

	darkBG := rgb(0x1E1E1E)
	lightFG := rgb(0xE0E0E0)
	baseBord := rgb(0x555555)
	cmdBG := rgb(0x102030)
	cmdFG := rgb(0xFFD080)
	cmdBord := rgb(0x406080)
	shellBG := rgb(0x182420)
	shellFG := rgb(0xD8F8E8)
	shellBord := rgb(0x387860)
	menuBG := rgb(0x102818)
	menuFG := rgb(0xC0F0C0)
	menuBord := rgb(0x307040)
	lightCmdBG := rgb(0xEAF0FF)
	navy := rgb(0x000080)
	black := rgb(0x000000)
	white := rgb(0xFFFFFF)

	with := func(fn func(*Theme)) Theme {
		th := def
		th.Back = slices.Clone(def.Back)
		fn(&th)
		return th
	}

	cases := []struct {
		name string
		in   config.Colors
		want Theme
	}{
		{
			name: "empty uses default theme",
			in:   config.Colors{},
			want: def,
		},
		{
			name: "base border only overrides all borders",
			in:   config.Colors{Border: ptr(baseBord)},
			want: with(func(th *Theme) {
				th.Border, th.CmdBorder, th.ShellBorder, th.MenuBorder = baseBord, baseBord, baseBord, baseBord
			}),
		},
		{
			name: "base fg and bg unified scheme",
			in: config.Colors{
				Foreground: ptr(lightFG),
				Background: []color.NRGBA{darkBG, rgb(0x282828)},
			},
			want: with(func(th *Theme) {
				b := mix(darkBG, lightFG, 0.5)
				th.Screen = mix(darkBG, lightFG, 0.15)
				th.Text = lightFG
				th.Back = []color.NRGBA{darkBG, rgb(0x282828)}
				th.High = color.NRGBA{}
				th.Border = b
				th.CmdText = lightFG
				th.CmdBack = darkBG
				th.CmdHigh = color.NRGBA{}
				th.CmdBorder = b
				th.ShellText = lightFG
				th.ShellBack = darkBG
				th.ShellHigh = color.NRGBA{}
				th.ShellBorder = b
				th.MenuBack = darkBG
				th.MenuText = lightFG
				th.MenuHigh = lightFG
				th.MenuHText = darkBG
				th.MenuBorder = b
			}),
		},
		{
			name: "base dark bg only picks white text",
			in:   config.Colors{Background: []color.NRGBA{darkBG}},
			want: with(func(th *Theme) {
				b := mix(darkBG, white, 0.5)
				th.Screen = mix(darkBG, white, 0.15)
				th.Text = white
				th.Back = []color.NRGBA{darkBG}
				th.High = color.NRGBA{}
				th.Border = b
				th.CmdText = white
				th.CmdBack = darkBG
				th.CmdHigh = color.NRGBA{}
				th.CmdBorder = b
				th.ShellText = white
				th.ShellBack = darkBG
				th.ShellHigh = color.NRGBA{}
				th.ShellBorder = b
				th.MenuBack = darkBG
				th.MenuText = white
				th.MenuHigh = white
				th.MenuHText = darkBG
				th.MenuBorder = b
			}),
		},
		{
			name: "base fg only uses white background",
			in:   config.Colors{Foreground: ptr(navy)},
			want: with(func(th *Theme) {
				b := mix(white, navy, 0.5)
				th.Screen = mix(white, navy, 0.15)
				th.Text = navy
				th.Back = []color.NRGBA{white}
				th.High = color.NRGBA{}
				th.Border = b
				th.CmdText = navy
				th.CmdBack = white
				th.CmdHigh = color.NRGBA{}
				th.CmdBorder = b
				th.ShellText = navy
				th.ShellBack = white
				th.ShellHigh = color.NRGBA{}
				th.ShellBorder = b
				th.MenuBack = white
				th.MenuText = navy
				th.MenuHigh = navy
				th.MenuHText = white
				th.MenuBorder = b
			}),
		},
		{
			name: "base custom with distinct command, shell, and menu bg and border",
			in: config.Colors{
				Foreground: ptr(lightFG),
				Background: []color.NRGBA{darkBG},
				Border:     ptr(baseBord),
				Command:    config.ColorSet{Background: ptr(cmdBG), Border: ptr(cmdBord)},
				Shell:      config.ColorSet{Foreground: ptr(shellFG), Background: ptr(shellBG), Border: ptr(shellBord)},
				Menu:       config.ColorSet{Background: ptr(menuBG), Border: ptr(menuBord)},
			},
			want: with(func(th *Theme) {
				th.Screen = mix(darkBG, lightFG, 0.15)
				th.Text = lightFG
				th.Back = []color.NRGBA{darkBG}
				th.High = color.NRGBA{}
				th.Border = baseBord
				th.CmdText = lightFG
				th.CmdBack = cmdBG
				th.CmdHigh = color.NRGBA{}
				th.CmdBorder = cmdBord
				th.ShellText = shellFG
				th.ShellBack = shellBG
				th.ShellHigh = color.NRGBA{}
				th.ShellBorder = shellBord
				th.MenuBack = menuBG
				th.MenuText = lightFG
				th.MenuHigh = lightFG
				th.MenuHText = menuBG
				th.MenuBorder = menuBord
			}),
		},
		{
			name: "base custom without border derives command border from command colors",
			in: config.Colors{
				Foreground: ptr(lightFG),
				Background: []color.NRGBA{darkBG},
				Command:    config.ColorSet{Background: ptr(cmdBG)},
			},
			want: with(func(th *Theme) {
				b := mix(darkBG, lightFG, 0.5)
				th.Screen = mix(darkBG, lightFG, 0.15)
				th.Text = lightFG
				th.Back = []color.NRGBA{darkBG}
				th.High = color.NRGBA{}
				th.Border = b
				th.CmdText = lightFG
				th.CmdBack = cmdBG
				th.CmdHigh = color.NRGBA{}
				th.CmdBorder = mix(cmdBG, lightFG, 0.5)
				th.ShellText = lightFG
				th.ShellBack = darkBG
				th.ShellHigh = color.NRGBA{}
				th.ShellBorder = b
				th.MenuBack = darkBG
				th.MenuText = lightFG
				th.MenuHigh = lightFG
				th.MenuHText = darkBG
				th.MenuBorder = b
			}),
		},
		{
			name: "base custom with border inherited by command when unset",
			in: config.Colors{
				Foreground: ptr(lightFG),
				Background: []color.NRGBA{darkBG},
				Border:     ptr(baseBord),
				Command:    config.ColorSet{Background: ptr(cmdBG)},
			},
			want: with(func(th *Theme) {
				th.Screen = mix(darkBG, lightFG, 0.15)
				th.Text = lightFG
				th.Back = []color.NRGBA{darkBG}
				th.High = color.NRGBA{}
				th.Border = baseBord
				th.CmdText = lightFG
				th.CmdBack = cmdBG
				th.CmdHigh = color.NRGBA{}
				th.CmdBorder = baseBord
				th.ShellText = lightFG
				th.ShellBack = darkBG
				th.ShellHigh = color.NRGBA{}
				th.ShellBorder = baseBord
				th.MenuBack = darkBG
				th.MenuText = lightFG
				th.MenuHigh = lightFG
				th.MenuHText = darkBG
				th.MenuBorder = baseBord
			}),
		},
		{
			name: "base dark bg without fg and light command bg auto-contrasts command text",
			in: config.Colors{
				Background: []color.NRGBA{darkBG},
				Command:    config.ColorSet{Background: ptr(lightCmdBG)},
			},
			want: with(func(th *Theme) {
				b := mix(darkBG, white, 0.5)
				th.Screen = mix(darkBG, white, 0.15)
				th.Text = white
				th.Back = []color.NRGBA{darkBG}
				th.High = color.NRGBA{}
				th.Border = b
				th.CmdText = black
				th.CmdBack = lightCmdBG
				th.CmdHigh = color.NRGBA{}
				th.CmdBorder = mix(lightCmdBG, black, 0.5)
				th.ShellText = white
				th.ShellBack = darkBG
				th.ShellHigh = color.NRGBA{}
				th.ShellBorder = b
				th.MenuBack = darkBG
				th.MenuText = white
				th.MenuHigh = white
				th.MenuHText = darkBG
				th.MenuBorder = b
			}),
		},
		{
			name: "base custom with command fg override only",
			in: config.Colors{
				Foreground: ptr(lightFG),
				Background: []color.NRGBA{darkBG},
				Command:    config.ColorSet{Foreground: ptr(cmdFG)},
			},
			want: with(func(th *Theme) {
				b := mix(darkBG, lightFG, 0.5)
				th.Screen = mix(darkBG, lightFG, 0.15)
				th.Text = lightFG
				th.Back = []color.NRGBA{darkBG}
				th.High = color.NRGBA{}
				th.Border = b
				th.CmdText = cmdFG
				th.CmdBack = darkBG
				th.CmdHigh = color.NRGBA{}
				th.CmdBorder = mix(darkBG, cmdFG, 0.5)
				th.ShellText = lightFG
				th.ShellBack = darkBG
				th.ShellHigh = color.NRGBA{}
				th.ShellBorder = b
				th.MenuBack = darkBG
				th.MenuText = lightFG
				th.MenuHigh = lightFG
				th.MenuHText = darkBG
				th.MenuBorder = b
			}),
		},
		{
			name: "default theme with shell dark bg only keeps default buffer, command, and menu",
			in: config.Colors{
				Shell: config.ColorSet{Background: ptr(shellBG)},
			},
			want: with(func(th *Theme) {
				th.ShellBack = shellBG
				th.ShellText = white
				th.ShellHigh = color.NRGBA{}
				th.ShellBorder = mix(shellBG, white, 0.5)
			}),
		},
		{
			name: "default theme with shell border only keeps default shell bg and high",
			in: config.Colors{
				Shell: config.ColorSet{Border: ptr(shellBord)},
			},
			want: with(func(th *Theme) {
				th.ShellBorder = shellBord
			}),
		},
		{
			name: "default theme with command dark bg only keeps default buffer and menu",
			in: config.Colors{
				Command: config.ColorSet{Background: ptr(cmdBG)},
			},
			want: with(func(th *Theme) {
				th.CmdBack = cmdBG
				th.CmdText = white
				th.CmdHigh = color.NRGBA{}
				th.CmdBorder = mix(cmdBG, white, 0.5)
			}),
		},
		{
			name: "default theme with command border only keeps default command bg and high",
			in: config.Colors{
				Command: config.ColorSet{Border: ptr(cmdBord)},
			},
			want: with(func(th *Theme) {
				th.CmdBorder = cmdBord
			}),
		},
		{
			name: "default theme with command fg only keeps default command bg",
			in: config.Colors{
				Command: config.ColorSet{Foreground: ptr(navy)},
			},
			want: with(func(th *Theme) {
				th.CmdText = navy
				th.CmdHigh = color.NRGBA{}
				th.CmdBorder = mix(def.CmdBack, navy, 0.5)
			}),
		},
		{
			name: "default theme with menu dark bg only keeps default buffer and command",
			in: config.Colors{
				Menu: config.ColorSet{Background: ptr(menuBG)},
			},
			want: with(func(th *Theme) {
				th.MenuBack = menuBG
				th.MenuText = white
				th.MenuHigh = white
				th.MenuHText = menuBG
				th.MenuBorder = mix(menuBG, white, 0.5)
			}),
		},
		{
			name: "default theme with menu border only keeps default menu colors",
			in: config.Colors{
				Menu: config.ColorSet{Border: ptr(menuBord)},
			},
			want: with(func(th *Theme) {
				th.MenuBorder = menuBord
			}),
		},
		{
			name: "default theme with base border and command border",
			in: config.Colors{
				Border:  ptr(baseBord),
				Command: config.ColorSet{Border: ptr(cmdBord)},
			},
			want: with(func(th *Theme) {
				th.Border = baseBord
				th.CmdBorder = cmdBord
				th.ShellBorder = baseBord
				th.MenuBorder = baseBord
			}),
		},
		{
			name: "default theme with full menu override",
			in: config.Colors{
				Menu: config.ColorSet{
					Foreground: ptr(menuFG),
					Background: ptr(menuBG),
					Border:     ptr(menuBord),
				},
			},
			want: with(func(th *Theme) {
				th.MenuBack = menuBG
				th.MenuText = menuFG
				th.MenuHigh = menuFG
				th.MenuHText = menuBG
				th.MenuBorder = menuBord
			}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ThemeFromColors(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ThemeFromColors:\n got: %+v\nwant: %+v", got, tc.want)
			}
		})
	}
}

func TestPaintCustomColors(t *testing.T) {
	size := image.Pt(640, 400)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skipf("no way to draw off screen here: %v", err)
	}
	defer win.Release()

	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("hello world\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	ptr := func(c color.NRGBA) *color.NRGBA { return &c }
	th := ThemeFromColors(config.Colors{
		Foreground: ptr(rgb(0xE0E0E0)),
		Background: []color.NRGBA{rgb(0x1E1E1E)},
		Border:     ptr(rgb(0x555555)),
		Command: config.ColorSet{
			Foreground: ptr(rgb(0xFFD080)),
			Background: ptr(rgb(0x102030)),
			Border:     ptr(rgb(0x406080)),
		},
		Menu: config.ColorSet{
			Foreground: ptr(rgb(0xC0F0C0)),
			Background: ptr(rgb(0x102818)),
			Border:     ptr(rgb(0x307040)),
		},
	})

	shaper := NewShaper(false, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))
	p := &Painter{Font: f, Theme: th, Scale: 1}
	s := newSession(t, f, size, "f.txt")

	shot := func() *image.RGBA {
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
		return img
	}
	is := func(img *image.RGBA, x, y int, want color.NRGBA, what string) {
		t.Helper()
		got := img.RGBAAt(x, y)
		if got.R != want.R || got.G != want.G || got.B != want.B {
			t.Errorf("%s: pixel at %d,%d is %v, want %v", what, x, y, got, want)
		}
	}
	hasColor := func(img *image.RGBA, r image.Rectangle, want color.NRGBA) bool {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				if c := img.RGBAAt(x, y); c.R == want.R && c.G == want.G && c.B == want.B {
					return true
				}
			}
		}
		return false
	}

	// Jump to the command window, type in it, and verify CmdBack,
	// CmdBorder, CmdText, and tick color.
	ck, _ := keys.ParseKey("C-k")
	s.term.Key(ck)
	s.settle()
	s.typ("cmdtext")
	sc := s.term.Scene()
	var cw term.Window
	for _, w := range sc.Windows {
		if w.Command {
			cw = w
			break
		}
	}
	img := shot()
	is(img, cw.R.Max.X-20, cw.R.Min.Y+20, th.CmdBack, "command window background")
	is(img, cw.R.Min.X+1, cw.R.Min.Y+20, th.CmdBorder, "command window border")
	advX := f.Advance([]rune{'x'})
	// The line starts after " +. f.txt\n" in the command window.
	cmdLineY := cw.Lines[len(cw.Lines)-1].Y
	cmdTextRect := image.Rect(cw.Text.Min.X, cmdLineY, cw.Text.Min.X+7*advX, cmdLineY+f.LineHeight())
	if !hasColor(img, cmdTextRect, th.CmdText) {
		t.Errorf("command window text did not draw in CmdText (%v)", th.CmdText)
	}
	if !cw.Tick {
		t.Fatalf("command window missing tick")
	}
	is(img, cw.TickAt.X, cw.TickAt.Y+1, th.CmdText, "command window tick")

	// Select text in the command window and check its derived highlight.
	cx0 := cw.Text.Min.X + advX
	cy0 := cmdLineY + f.LineHeight()/2
	s.mouse(cx0, cy0, keys.B1)
	s.mouse(cx0+4*advX, cy0, keys.B1)
	s.mouse(cx0+4*advX, cy0, 0)
	img = shot()
	wantCmdHigh := mix(th.CmdBack, th.CmdText, 0.25)
	is(img, cx0+1, cmdLineY+1, wantCmdHigh, "command window selection highlight")

	// Open the button 3 menu and verify menu colors.
	s.mouse(320, 200, keys.B3)
	sc = s.term.Scene()
	if sc.Menu == nil {
		t.Fatal("no menu")
	}
	img = shot()
	is(img, sc.Menu.R.Min.X, sc.Menu.R.Min.Y, th.MenuBorder, "menu border")
	var fileAt image.Point
	checkedSel, checkedUnsel := false, false
	for _, it := range sc.Menu.Items {
		if it.Selected {
			is(img, it.R.Min.X+1, it.R.Min.Y+1, th.MenuHigh, "selected menu item background")
			if !hasColor(img, it.R, th.MenuHText) {
				t.Errorf("selected menu item %q missing MenuHText (%v)", it.Text, th.MenuHText)
			}
			checkedSel = true
		} else if !checkedUnsel {
			is(img, it.R.Min.X+1, it.R.Min.Y+1, th.MenuBack, "unselected menu item background")
			if !hasColor(img, it.R, th.MenuText) {
				t.Errorf("unselected menu item %q missing MenuText (%v)", it.Text, th.MenuText)
			}
			checkedUnsel = true
		}
		if len(it.Text) > 5 && it.Text[len(it.Text)-5:] == "f.txt" {
			fileAt = it.At
		}
	}
	if !checkedSel || !checkedUnsel {
		t.Fatalf("menu items not checked: selected=%v unselected=%v", checkedSel, checkedUnsel)
	}

	// Focus f.txt and verify buffer window uses base colors, distinct from
	// the command window.
	s.mouse(fileAt.X, fileAt.Y, keys.B3)
	s.mouse(fileAt.X, fileAt.Y, 0)
	sc = s.term.Scene()
	if len(sc.Windows) != 2 {
		t.Fatalf("%d windows, want 2", len(sc.Windows))
	}
	fw := sc.Windows[1]
	img = shot()
	is(img, fw.R.Max.X-20, fw.R.Max.Y-20, th.Back[0], "buffer window background")
	is(img, fw.R.Min.X+1, fw.R.Min.Y+1, th.Border, "buffer window border")
	bufTextRect := image.Rect(fw.Text.Min.X, fw.Text.Min.Y, fw.Text.Min.X+11*advX, fw.Text.Min.Y+f.LineHeight())
	if !hasColor(img, bufTextRect, th.Text) {
		t.Errorf("buffer window text did not draw in Text (%v)", th.Text)
	}

	// A Theme with zero CmdText falls back to Text in command windows.
	p.Theme.CmdText = color.NRGBA{}
	s.mouse(cw.Text.Min.X+advX, cmdLineY+f.LineHeight()/2, keys.B1)
	s.mouse(cw.Text.Min.X+advX, cmdLineY+f.LineHeight()/2, 0)
	img = shot()
	if !hasColor(img, cmdTextRect, th.Text) {
		t.Errorf("zero CmdText did not fall back to Text (%v)", th.Text)
	}
}

func TestBorderSmallRectStaysInsideBounds(t *testing.T) {
	win, err := headless.NewWindow(32, 32)
	if err != nil {
		t.Skipf("no way to draw off screen here: %v", err)
	}
	defer win.Release()

	bg := color.NRGBA{R: 0x10, G: 0x20, B: 0x30, A: 0xFF}
	red := color.NRGBA{R: 0xFF, G: 0x00, B: 0x00, A: 0xFF}
	box := image.Rect(10, 10, 12, 12)

	var ops op.Ops
	fill(&ops, image.Rect(0, 0, 32, 32), bg)
	border(&ops, box, 4, red)
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	for y := range 32 {
		for x := range 32 {
			got := img.RGBAAt(x, y)
			inside := image.Pt(x, y).In(box)
			if inside && (got.R < 200 || got.G > 40) {
				t.Fatalf("pixel (%d,%d) inside %v = %v, want red", x, y, box, got)
			}
			if !inside && got.R > 40 {
				t.Fatalf("border painted outside %v at (%d,%d): got %v", box, x, y, got)
			}
		}
	}
}
