package term_test

import (
	"bytes"
	"flag"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/cells"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/frame"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/proto"
	"github.com/ixtenu/gamgee/internal/term"
	"github.com/ixtenu/gamgee/internal/testar"
)

var updateScenarios = flag.Bool("update-scenarios", false, "rewrite the want sections of testdata/scenario")

// TestScenario runs each testdata/scenario/*.txtar against a terminal joined to
// a real host, on a screen of character cells, and compares what its script
// prints with the "want" section.
//
// An archive holds a "script" section, a "want" section, and any number of
// files, which are written to the directory the editor starts in.  The script
// has one command per line:
//
//	size W H		the screen, in cells; must come first (default 60 20)
//	args ARG...		arguments for the editor, such as file names
//	focusmouse		enable focus-follows-mouse; must come before any
//				command that starts the editor
//	warning TEXT		a warning for the host to give as it starts, as for a
//				configuration file it could not use; must come before
//				any command but size, args, focusmouse, and bind
//	bind KEY ACTION		bind KEY before the editor starts: a command name, or
//				"cmd TEXT" or "send TEXT" (with Go string escapes)
//	type TEXT		type TEXT; Go string escapes such as \n and \t apply
//	paste TEXT		bracketed-paste TEXT (skips autoindent)
//	key KEY [TEXT]		press a bound key, such as C-a or Escape, and type
//				TEXT before the host can answer, as in the same frame
//	mouse X Y [BUTTONS]	move the pointer, holding BUTTONS (digits, as "13")
//	click B X Y		press and release button B at a point
//	drag B X1 Y1 X2 Y2	press B at one point, move to another, release
//	menu B X Y ITEM		raise the menu with button B at a point, move to the
//				item whose text contains ITEM, and release
//	wheel up|down X Y [N]	turn the wheel N lines (default 1) with the pointer at
//				a point, all at once: the host gets no chance to
//				answer one before the next
//	wait MS			let time pass (events are 10 ms apart otherwise)
//	tick [N]		let term.TickInterval pass N times (default 1) with the
//				mouse still, calling Tick each time if the terminal is
//				Ticking and otherwise printing "not ticking"
//	resize W H		change the screen's size
//	clipboard TEXT		put TEXT on the system clipboard
//	command TEXT		run TEXT as a sam command, as a front end may
//	queue TEXT		run TEXT as a sam command, and go on to the next line
//				without letting the host answer
//	then			print the files the terminal knows, as files does, once
//				the host has answered what was queued before; go on at
//				once, like queue
//	message TEXT		show TEXT in the command window, as a front end does
//				when it cannot open something
//	write FILE TEXT		write TEXT to FILE behind the editor's back
//	focus [TEXT]		tell the editor that its window has the focus again,
//				and type TEXT before the host can answer, as in the
//				same frame
//	quit			ask the host to end, as the window's close button does,
//				and print its status if it does
//	show			print the screen
//	showclip		print the system clipboard
//	files			print the tag and name of each file the terminal knows
//	showfile FILE		print a file as it is on disk
//	trace on|off		print the protocol messages exchanged
//	# ...			comment
//
// The host is given time to finish after every command, so a script never needs
// to wait for output.  The screen is printed at the end of every script.
func TestScenario(t *testing.T) {
	files, err := filepath.Glob("testdata/scenario/*.txtar")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no testdata/scenario/*.txtar cases")
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".txtar")
		t.Run(name, func(t *testing.T) {
			if runtime.GOOS == "windows" && name == "cmdshell" {
				t.Skip("scenario runs POSIX shell commands")
			}
			path, err := filepath.Abs(file)
			if err != nil {
				t.Fatal(err)
			}
			ar := testar.Open(t, path)
			dir := t.TempDir()
			if real, err := filepath.EvalSymlinks(dir); err == nil {
				dir = real
			}
			for _, f := range ar.Files {
				if f.Name == "script" || f.Name == "want" {
					continue
				}
				name := filepath.Join(dir, f.Name)
				if err := os.MkdirAll(filepath.Dir(name), 0o777); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(name, f.Data, 0o666); err != nil {
					t.Fatal(err)
				}
			}
			// The host works in the process's directory.  Give each
			// test binary its own $USER so parallel test packages
			// do not collide on /tmp/sam.<user>.err.
			t.Chdir(dir)
			t.Setenv("HOME", dir)
			user := fmt.Sprintf("gamgee-term-%d", os.Getpid())
			t.Setenv("USER", user)
			errDir := "/tmp"
			if runtime.GOOS == "windows" {
				errDir = os.TempDir()
			}
			t.Cleanup(func() { os.Remove(filepath.Join(errDir, "sam."+user+".err")) })

			got := runScenario(t, string(ar.ReadFile("script")))
			if *updateScenarios {
				ar.WriteFile("want", []byte(got))
				ar.Save(t)
				return
			}
			if want := string(ar.ReadFile("want")); got != want {
				t.Errorf("wrong output (-update-scenarios rewrites it)\nhave:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// A session is a terminal and a host joined by a link.
type session struct {
	t      *testing.T
	link   *link.Link
	term   *term.Term
	out    strings.Builder
	size   image.Point
	pt     image.Point
	msec   uint32
	trace  bool
	hostio bytes.Buffer // H bytes not yet decoded for the trace
	done   chan string
	ended  bool // the host's status has been taken from done

	clipboard []byte
	clipread  bool // the terminal has asked for the clipboard

	future time.Time // modification time for the next file written

	warnings          []string       // for the host to say as it starts
	keys              *keys.Table    // key bindings; nil means keys.Default()
	measurer          frame.Measurer // nil means cells.Measurer{}
	focusFollowsMouse bool
	reloadConfig      func() (core.HostConfig, error)
	onReload          func()
	onZoom            func(delta int)
	onSuspend         func()
}

func (s *session) Read()             { s.clipread = true }
func (s *session) Write(text []byte) { s.clipboard = bytes.Clone(text) }

func (s *session) start(args []string) {
	s.link = link.New(nil)
	s.done = make(chan string, 1)
	cfg := core.Config{Files: args, Warnings: s.warnings, ReloadConfig: s.reloadConfig}
	var flags []string
	for len(cfg.Files) > 0 && strings.HasPrefix(cfg.Files[0], "-") {
		flags = append(flags, cfg.Files[0])
		cfg.Files = cfg.Files[1:]
	}
	fs := flag.NewFlagSet("gamgee", flag.ContinueOnError)
	cfg.RegisterFlags(fs)
	if err := fs.Parse(flags); err != nil {
		s.t.Fatal(err)
	}
	cfg.Line = false
	meas := s.measurer
	if meas == nil {
		meas = cells.Measurer{}
	}
	s.term = term.New(term.Config{
		Measurer:          meas,
		Metrics:           term.CellMetrics,
		Screen:            image.Rectangle{Max: s.size},
		Clipboard:         s,
		Keys:              s.keys,
		FocusFollowsMouse: s.focusFollowsMouse,
		Open: func(text, file string) {
			fmt.Fprintf(&s.out, "open %q found in %q\n", text, file)
		},
		Reload:  s.onReload,
		Zoom:    s.onZoom,
		Suspend: s.onSuspend,
		Send: func(p []byte) {
			if s.trace {
				s.traceT(p)
			}
			s.link.Send(p)
		},
	})
	go func() {
		status := core.Run(cfg, s.link.Host(), s.link.Host(), os.Stderr)
		s.link.Done()
		s.done <- status
	}()
	s.settle()
}

// settle lets the host and terminal talk until neither has anything to say.  An
// exchange that does not end is a failure; its last messages are printed.
func (s *session) settle() {
	const limit = 5000
	for i := 0; ; i++ {
		if i == limit-40 && !s.trace {
			// Something is going round in circles.  Record how.
			s.trace = true
			s.out.Reset()
		}
		if i == limit {
			s.t.Fatalf("the host and terminal are still talking after %d exchanges; the last of them:\n%s", limit, s.out.String())
		}
		s.link.WaitIdle()
		data := s.link.Recv()
		if len(data) > 0 {
			if s.trace {
				s.traceH(data)
			}
			s.term.HostData(data)
			continue
		}
		if s.clipread {
			s.clipread = false
			s.term.Clipboard(s.clipboard)
			continue
		}
		break
	}
	for _, e := range s.term.Errors() {
		s.t.Errorf("terminal: %s", e)
	}
}

func (s *session) stop() {
	s.link.Close()
	if s.ended {
		return
	}
	select {
	case <-s.done:
	case <-time.After(10 * time.Second):
		s.t.Error("host did not exit")
	}
}

func (s *session) traceT(p []byte) {
	if len(p) >= 3 {
		typ := proto.Tmesg(p[0])
		n := int(p[1]) | int(p[2])<<8
		if len(p) == 3+n {
			fmt.Fprintf(&s.out, "\t-> %v %s\n", typ, traceData(p[3:]))
			return
		}
	}
	fmt.Fprintf(&s.out, "\t-> raw %q\n", p)
}

func traceData(d []byte) string {
	if len(d) == 0 {
		return ""
	}
	return fmt.Sprintf("% x", d)
}

func (s *session) traceH(p []byte) {
	s.hostio.Write(p)
	for {
		r := bytes.NewReader(s.hostio.Bytes())
		m, err := proto.ReadHframe(r)
		if err != nil {
			return // an incomplete message; wait for the rest
		}
		s.hostio.Next(s.hostio.Len() - r.Len())
		fmt.Fprintf(&s.out, "\t<- %v\n", m)
	}
}

func (s *session) mouse(pt image.Point, buttons int) {
	s.mouseMod(pt, buttons, 0)
}

func (s *session) mouseMod(pt image.Point, buttons int, mods keys.Mod) {
	s.msec += 10
	s.pt = pt
	s.term.Mouse(pt, buttons, mods, s.msec)
	s.settle()
}

// show prints the screen with a ruler above and row numbers down the side, so
// that a reader can find the coordinates a script uses.
func (s *session) show() {
	sc := s.term.Scene()
	if sc.Cursor != term.CursorArrow {
		fmt.Fprintf(&s.out, "cursor %v\n", cursorNames[sc.Cursor])
	}
	var tens, ones strings.Builder
	for x := range s.size.X {
		if x%10 == 0 {
			tens.WriteByte(byte('0' + x/10%10))
		} else {
			tens.WriteByte(' ')
		}
		ones.WriteByte(byte('0' + x%10))
	}
	fmt.Fprintf(&s.out, "   %s\n   %s\n", strings.TrimRight(tens.String(), " "), ones.String())
	rows, marks := cells.Render(sc).Rows()
	for y, row := range rows {
		fmt.Fprintf(&s.out, "%s\n", strings.TrimRight(fmt.Sprintf("%2d %s", y, row), " "))
		if marks[y] != "" {
			fmt.Fprintf(&s.out, "   %s\n", marks[y])
		}
	}
}

var cursorNames = map[term.Cursor]string{
	term.CursorArrow: "arrow",
	term.CursorLock:  "lock",
	term.CursorPick:  "pick",
	term.CursorSweep: "sweep",
	term.CursorWait:  "wait",
}

func runScenario(t *testing.T, script string) string {
	s := &session{t: t, size: image.Pt(60, 20), msec: 1000, future: time.Now()}
	started := false
	var args []string
	defer func() {
		if started {
			s.stop()
		}
	}()
	atoi := func(a string) int {
		n, err := strconv.Atoi(a)
		if err != nil {
			t.Fatalf("bad number %q", a)
		}
		return n
	}
	point := func(x, y string) image.Point { return image.Pt(atoi(x), atoi(y)) }
	buttons := func(a string) int {
		b, err := keys.ParseButtons(a)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for line := range strings.Lines(script) {
		line = strings.TrimRight(line, "\n")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cmd, rest, _ := strings.Cut(line, " ")
		f := strings.Fields(rest)
		need := func(n int) {
			if len(f) < n {
				t.Fatalf("%q: too few arguments", line)
			}
		}
		if !started {
			switch cmd {
			case "size":
				need(2)
				s.size = point(f[0], f[1])
				continue
			case "warning":
				s.warnings = append(s.warnings, rest)
				continue
			case "args":
				args = f
				continue
			case "focusmouse":
				s.focusFollowsMouse = true
				continue
			case "bind":
				need(2)
				k, err := keys.ParseKey(f[0])
				if err != nil {
					t.Fatal(err)
				}
				if s.keys == nil {
					s.keys = keys.Default()
				}
				_, afterKey, _ := strings.Cut(rest, " ")
				afterKey = strings.TrimLeft(afterKey, " ")
				kind, arg, hasArg := strings.Cut(afterKey, " ")
				switch kind {
				case "cmd":
					text := ""
					if hasArg {
						text, err = strconv.Unquote(`"` + strings.ReplaceAll(arg, `"`, `\"`) + `"`)
						if err != nil {
							t.Fatalf("%q: %v", line, err)
						}
					}
					s.keys.Bind(k, keys.Action{Command: keys.Cmd, Arg: text})
				case "send":
					if !hasArg {
						s.keys.Bind(k, keys.Action{Command: keys.Send})
					} else {
						text, err := strconv.Unquote(`"` + strings.ReplaceAll(arg, `"`, `\"`) + `"`)
						if err != nil {
							t.Fatalf("%q: %v", line, err)
						}
						s.keys.Bind(k, keys.Action{Command: keys.SendText, Arg: text})
					}
				default:
					c, ok := keys.ParseCommand(kind)
					if !ok {
						t.Fatalf("%q: unknown command %q", line, kind)
					}
					s.keys.Bind(k, keys.Action{Command: c})
				}
				continue
			}
			started = true
			s.start(args)
		}
		switch cmd {
		case "type":
			text, err := strconv.Unquote(`"` + strings.ReplaceAll(rest, `"`, `\"`) + `"`)
			if err != nil {
				t.Fatalf("%q: %v", line, err)
			}
			// One rune at a time, as from a keyboard.
			for _, r := range text {
				s.term.Type(string(r))
				s.settle()
			}
		case "paste":
			text, err := strconv.Unquote(`"` + strings.ReplaceAll(rest, `"`, `\"`) + `"`)
			if err != nil {
				t.Fatalf("%q: %v", line, err)
			}
			s.term.PasteText(text)
			s.settle()
		case "key":
			need(1)
			k, err := keys.ParseKey(f[0])
			if err != nil {
				t.Fatal(err)
			}
			if !s.term.Key(k) {
				t.Fatalf("%q: key is not bound", line)
			}
			if _, text, ok := strings.Cut(rest, " "); ok {
				text, err := strconv.Unquote(`"` + strings.ReplaceAll(text, `"`, `\"`) + `"`)
				if err != nil {
					t.Fatalf("%q: %v", line, err)
				}
				s.term.Type(text)
			}
			s.settle()
		case "mouse":
			need(2)
			b := 0
			if len(f) > 2 {
				b = buttons(f[2])
			}
			s.mouse(point(f[0], f[1]), b)
		case "click":
			need(3)
			b := buttons(f[0])
			p := point(f[1], f[2])
			s.mouse(p, 0)
			s.mouse(p, b)
			s.mouse(p, 0)
		case "drag":
			need(5)
			b := buttons(f[0])
			p, q := point(f[1], f[2]), point(f[3], f[4])
			s.mouse(p, 0)
			s.mouse(p, b)
			s.mouse(q, b)
			s.mouse(q, 0)
		case "menu":
			need(4)
			b := buttons(f[0])
			p := point(f[1], f[2])
			s.mouse(p, 0)
			s.mouse(p, b)
			m := s.term.Scene().Menu
			if m == nil {
				t.Fatalf("%q: no menu came up", line)
			}
			found := false
			for _, it := range m.Items {
				if strings.Contains(it.Text, f[3]) {
					p = it.At
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("%q: no such item in view", line)
			}
			s.mouse(p, b)
			s.mouse(p, 0)
		case "wheel":
			need(3)
			b := keys.B4
			if f[0] == "down" {
				b = keys.B5
			}
			p := point(f[1], f[2])
			n := 1
			if len(f) > 3 {
				n = atoi(f[3])
			}
			for range n {
				s.msec += 10
				s.term.Mouse(p, b, 0, s.msec)
				s.term.Mouse(p, 0, 0, s.msec)
			}
			s.pt = p
			s.settle()
		case "tick":
			n := 1
			if len(f) > 0 {
				n = atoi(f[0])
			}
			for range n {
				s.msec += uint32(term.TickInterval / time.Millisecond)
				if !s.term.Ticking() {
					fmt.Fprintf(&s.out, "not ticking\n")
					continue
				}
				s.term.Tick()
				s.settle()
			}
		case "wait":
			need(1)
			s.msec += uint32(atoi(f[0]))
		case "resize":
			need(2)
			s.size = point(f[0], f[1])
			s.term.Resize(image.Rectangle{Max: s.size})
			s.settle()
		case "clipboard":
			text, err := strconv.Unquote(`"` + rest + `"`)
			if err != nil {
				t.Fatalf("%q: %v", line, err)
			}
			s.clipboard = []byte(text)
		case "command":
			s.term.Command(rest)
			s.settle()
		case "queue":
			s.term.Command(rest)
		case "then":
			s.term.Then(func(files []term.File) {
				fmt.Fprintf(&s.out, "then:%s\n", fileList(files))
			})
		case "message":
			s.term.Message(rest)
			s.settle()
		case "write":
			name, text, _ := strings.Cut(rest, " ")
			text, err := strconv.Unquote(`"` + text + `"`)
			if err != nil {
				t.Fatalf("%q: %v", line, err)
			}
			if err := os.WriteFile(name, []byte(text), 0o666); err != nil {
				t.Fatal(err)
			}
			// Well into the future, so that the change does not
			// depend on the clock's resolution.
			s.future = s.future.Add(time.Hour)
			if err := os.Chtimes(name, s.future, s.future); err != nil {
				t.Fatal(err)
			}
		case "focus":
			s.term.CheckDisk()
			if rest != "" {
				text, err := strconv.Unquote(`"` + strings.ReplaceAll(rest, `"`, `\"`) + `"`)
				if err != nil {
					t.Fatalf("%q: %v", line, err)
				}
				s.term.Type(text)
			}
			s.settle()
		case "quit":
			s.term.Quit()
			s.settle()
			if s.link.Finished() {
				fmt.Fprintf(&s.out, "the host ended with status %q\n", <-s.done)
				s.ended = true
			}
		case "show":
			s.show()
		case "showfile":
			need(1)
			data, err := os.ReadFile(f[0])
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&s.out, "%s holds %q\n", f[0], data)
		case "showclip":
			fmt.Fprintf(&s.out, "clipboard %q\n", s.clipboard)
		case "files":
			fmt.Fprintf(&s.out, "files:%s\n", fileList(s.term.Files()))
		case "trace":
			s.trace = rest == "on"
		default:
			t.Fatalf("unknown command %q", line)
		}
	}
	if !started {
		started = true
		s.start(args)
	}
	s.show()
	return s.out.String()
}

// TestQuitBusy checks what the window relies on to tell whether the host has
// answered a request to end: the terminal is busy from the request until the
// answer comes.
func TestQuitBusy(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("hello\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	s := &session{t: t, size: image.Pt(40, 10), msec: 1000, future: time.Now()}
	s.start([]string{"f.txt"})
	defer s.stop()
	s.term.Command("1d")
	s.settle()
	for i, want := range []string{"", "unwritten"} {
		s.term.Quit()
		if !s.term.Busy() {
			t.Errorf("request %d: not busy before the host answered", i+1)
		}
		s.settle()
		if s.link.Finished() != (want != "") {
			t.Fatalf("request %d: the host ended: %v", i+1, s.link.Finished())
		}
		if want != "" {
			s.ended = true
			if status := <-s.done; status != want {
				t.Errorf("request %d: status %q, want %q", i+1, status, want)
			}
		} else if s.term.Busy() {
			t.Errorf("request %d: still busy after the host answered", i+1)
		}
	}
}

// TestMessageLong checks that a message too long for the protocol reaches the
// host cut short at a whole character, rather than making the terminal panic.
func TestMessageLong(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	s := &session{t: t, size: image.Pt(40, 10), msec: 1000, future: time.Now()}
	s.start(nil)
	defer s.stop()
	s.trace = true
	s.term.Message("?" + strings.Repeat("é", 3000))
	s.settle()
	_, sent, ok := strings.Cut(s.out.String(), "-> Tmessage ")
	if !ok {
		t.Fatalf("no Tmessage sent:\n%s", s.out.String())
	}
	sent, _, _ = strings.Cut(sent, "\n")
	var data []byte
	for _, x := range strings.Fields(sent) {
		b, err := strconv.ParseUint(x, 16, 8)
		if err != nil {
			t.Fatalf("%q: %v", sent, err)
		}
		data = append(data, byte(b))
	}
	if want := "?" + strings.Repeat("é", 499) + "…\x00"; string(data) != want {
		t.Errorf("sent %d bytes %q..., want %d bytes %q...", len(data), data[len(data)-8:], len(want), want[len(want)-8:])
	}
	if s.term.Busy() {
		t.Error("still busy after the host answered")
	}
}

// TestCmdLong checks that a { cmd = "..." } binding longer than one protocol
// frame runs without panicking or echoing in the command window.
func TestCmdLong(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("start\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	// A multi-line command well past DATASIZE (2078 bytes), with short
	// lines.
	var cmd strings.Builder
	cmd.WriteString("a\n")
	for i := range 60 {
		fmt.Fprintf(&cmd, "line %02d: %s\n", i, strings.Repeat("x", 40))
	}
	cmd.WriteString(".\n")
	tab := keys.Default()
	k, _ := keys.ParseKey("F5")
	tab.Bind(k, keys.Action{Command: keys.Cmd, Arg: cmd.String()})
	s := &session{t: t, size: image.Pt(40, 20), msec: 1000, future: time.Now(), keys: tab}
	s.start([]string{"f.txt"})
	defer s.stop()
	s.term.Command("w")
	s.settle()
	cmdRows := func() string {
		sc := s.term.Scene()
		rows, _ := cells.Render(sc).Rows()
		for _, w := range sc.Windows {
			if w.Command {
				return strings.Join(rows[w.R.Min.Y:w.R.Max.Y], "\n")
			}
		}
		t.Fatal("no command window")
		return ""
	}
	before := cmdRows()
	// Run the long silent command and check it was not echoed in ~~sam~~.
	s.term.Key(k)
	s.settle()
	if s.term.Busy() {
		t.Error("still busy after the long command finished")
	}
	if after := cmdRows(); after != before {
		t.Errorf("command window changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	s.term.Command("w")
	s.settle()
	data, err := os.ReadFile("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "line 59: ") {
		t.Errorf("long cmd did not append all lines; got %d bytes", len(data))
	}
}

// TestReloadConfig checks Hconfig notification (including deferral while a
// button-1 drag is in progress) and SetKeys / SetFocusFollowsMouse.
func TestReloadConfig(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("alpha\nbeta\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	reloads := 0
	s := &session{
		t:    t,
		size: image.Pt(40, 15),
		msec: 1000,
		reloadConfig: func() (core.HostConfig, error) {
			return core.HostConfig{}, nil
		},
		onReload: func() {
			reloads++
		},
	}
	s.start([]string{"f.txt"})
	defer s.stop()
	s.term.Command("B f.txt")
	s.settle()

	// Normal reload notifies Reload immediately.
	s.term.Command("C")
	s.settle()
	if reloads != 1 {
		t.Fatalf("after C: reloads = %d, want 1", reloads)
	}

	// SetFocusFollowsMouse switches windows on hover once enabled and stops
	// once disabled.
	s.term.SetFocusFollowsMouse(true)
	// Pointer into f.txt (below the command window).
	s.mouse(image.Pt(10, 6), 0)
	curCmd := func() bool {
		for _, w := range s.term.Scene().Windows {
			if w.Current {
				return w.Command
			}
		}
		return false
	}
	if curCmd() {
		t.Errorf("hovering file window with focus-follows-mouse on kept command window current")
	}
	s.mouse(image.Pt(10, 1), 0)
	if !curCmd() {
		t.Errorf("hovering command window with focus-follows-mouse on did not make it current")
	}
	s.term.SetFocusFollowsMouse(false)
	s.mouse(image.Pt(10, 6), 0)
	if !curCmd() {
		t.Errorf("hovering file window with focus-follows-mouse off changed current window")
	}

	// SetKeys replaces bindings immediately, and nil restores defaults.
	custom := keys.Default()
	f7, _ := keys.ParseKey("F7")
	custom.Bind(f7, keys.Action{Command: keys.Cmd, Arg: "C"})
	s.term.SetKeys(custom)
	if !s.term.Key(f7) {
		t.Fatalf("F7 was not bound after SetKeys")
	}
	s.settle()
	if reloads != 2 {
		t.Errorf("after F7 -> C: reloads = %d, want 2", reloads)
	}
	s.term.SetKeys(nil)
	if s.term.Key(f7) {
		t.Errorf("F7 remained bound after SetKeys(nil)")
	}

	// An Hconfig arriving while button 1 is selecting text must wait until
	// the drag ends before invoking Reload.
	s.mouse(image.Pt(5, 4), keys.B1) // focus f.txt
	s.mouse(image.Pt(5, 4), 0)
	s.mouse(image.Pt(5, 4), keys.B1) // start selectMode drag
	// Queue C directly on the host as if arrived asynchronously during drag.
	s.term.HostData([]byte{byte(proto.Hconfig), 0, 0})
	if reloads != 2 {
		t.Errorf("Hconfig fired Reload during selectMode drag: reloads = %d, want 2", reloads)
	}
	s.mouse(image.Pt(7, 4), 0) // end drag
	if reloads != 3 {
		t.Errorf("Reload did not fire after drag ended: reloads = %d, want 3", reloads)
	}
}

// fileList formats the files a terminal knows, each after a space, for the
// files and then commands.
func fileList(files []term.File) string {
	var b strings.Builder
	for _, f := range files {
		fmt.Fprintf(&b, " %d %q", f.Tag, f.Name)
	}
	return b.String()
}
