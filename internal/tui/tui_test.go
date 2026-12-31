package tui

import (
	"bytes"
	"image"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/color"
	"github.com/gdamore/tcell/v3/vt"

	"github.com/ixtenu/gamgee/internal/cells"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/frame"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/remote"
	"github.com/ixtenu/gamgee/internal/rescue"
	"github.com/ixtenu/gamgee/internal/term"
)

// syncMockTty wraps a vt.MockTerm so Stop waits for any in-flight Read
// goroutine left behind by tcell's inputLoop to return before a subsequent
// Start reassigns the mock emulator's stopQ channel.
type syncMockTty struct {
	vt.MockTerm
	mu      sync.Mutex
	stopped bool
	reads   sync.WaitGroup
}

func (s *syncMockTty) Read(p []byte) (int, error) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return 0, io.EOF
	}
	s.reads.Add(1)
	s.mu.Unlock()
	defer s.reads.Done()
	return s.MockTerm.Read(p)
}

func (s *syncMockTty) Start() error {
	s.reads.Wait()
	err := s.MockTerm.Start()
	if err == nil {
		s.mu.Lock()
		s.stopped = false
		s.mu.Unlock()
	}
	return err
}

func (s *syncMockTty) Stop() error {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	err := s.MockTerm.Stop()
	s.reads.Wait()
	return err
}

func newMockScreen(t *testing.T, w, h int, opts ...vt.MockOpt) (vt.MockTerm, tcell.Screen) {
	t.Helper()
	all := append([]vt.MockOpt{vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)}}, opts...)
	mt := vt.NewMockTerm(all...)
	scr, err := tcell.NewTerminfoScreenFromTty(&syncMockTty{MockTerm: mt})
	if err != nil {
		t.Fatalf("NewTerminfoScreenFromTty: %v", err)
	}
	return mt, scr
}

func screenText(mt vt.MockTerm, w, h int) string {
	var b strings.Builder
	for y := range h {
		var row strings.Builder
		for x := range w {
			cell := mt.GetCell(vt.Coord{X: vt.Col(x), Y: vt.Row(y)})
			if cell.C == "" {
				row.WriteByte(' ')
			} else {
				row.WriteString(cell.C)
			}
		}
		b.WriteString(strings.TrimRight(row.String(), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

func waitForScreen(t *testing.T, mt vt.MockTerm, w, h int, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(screenText(mt, w, h), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q on screen:\n%s", want, screenText(mt, w, h))
}

func waitForScreenIdle(t *testing.T, mt vt.MockTerm, w, h int, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sc := screenText(mt, w, h)
		if strings.Contains(sc, want) && !strings.Contains(sc, "[busy]") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for idle screen with %q:\n%s", want, screenText(mt, w, h))
}

func TestWideMeasurerMatchesTcell(t *testing.T) {
	_, scr := newMockScreen(t, 20, 4)
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()

	m := cells.NewWideMeasurer()
	samples := []string{"a", " ", "e\u0301", "漢", "Ａ", "🇺🇸", "👨‍👩‍👧‍👦", "❤️", "\uFFFD", "─", "█", "…"}
	for _, s := range samples {
		want := m.Advance([]rune(s))
		_, got := scr.Put(0, 0, s, tcell.StyleDefault)
		if got != want {
			t.Errorf("cluster %q: WideMeasurer=%d, tcell.Put=%d", s, want, got)
		}
	}
}

func TestPaintEastAsianAmbiguous(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	m := cells.WideMeasurer{EastAsianWidth: true}
	var f frame.Frame
	textR := image.Rect(2, 1, 29, 3)
	f.Init(textR, m, 8)
	f.Insert([]rune("hello 漢"), 0)

	scene := &term.Scene{
		Screen: image.Rect(0, 0, 30, 8),
		Cursor: term.CursorSweep,
		Windows: []term.Window{
			{
				R:       image.Rect(0, 0, 30, 4),
				Border:  1,
				Command: true,
				Current: false,
				Scroll:  image.Rect(1, 1, 2, 3),
				Thumb:   image.Rect(1, 1, 2, 2),
				Text:    textR,
				Lines:   []frame.Line{f.Line(0)},
			},
			{
				R:       image.Rect(0, 4, 30, 8),
				Border:  1,
				Current: true,
				Scroll:  image.Rect(1, 5, 2, 7),
				Thumb:   image.Rect(1, 5, 2, 7),
				Text:    image.Rect(2, 5, 29, 7),
			},
		},
	}

	mt, scr := newMockScreen(t, 30, 8, vt.MockOptColors(256))
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()
	paint(scr, scene, m)
	scr.Show()

	screen := screenText(mt, 30, 8)
	lines := strings.Split(strings.TrimSuffix(screen, "\n"), "\n")
	if len(lines) < 8 {
		t.Fatalf("expected 8 rows, got %d:\n%s", len(lines), screen)
	}
	if !strings.HasPrefix(lines[0], "+-") || !strings.HasSuffix(lines[0], "[sweep]") {
		t.Errorf("top row = %q; want ASCII border ending in [sweep]", lines[0])
	}
	if !strings.HasPrefix(lines[1], "|#hello 漢") || !strings.HasSuffix(lines[1], "|") {
		t.Errorf("row 1 = %q; want intact left border, '#' thumb, text, and right border", lines[1])
	}
	if !strings.HasPrefix(lines[2], "|: ") || !strings.HasSuffix(lines[2], "|") {
		t.Errorf("row 2 = %q; want intact ':' scrollbar track and borders", lines[2])
	}
	if !strings.HasPrefix(lines[4], "+=") || !strings.HasSuffix(lines[4], "=+") {
		t.Errorf("row 4 = %q; want intact current-window ASCII border", lines[4])
	}
}

func TestPaintStylesAndBadge(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	m := cells.WideMeasurer{}
	var f frame.Frame
	textR := image.Rect(2, 1, 29, 3)
	f.Init(textR, m, 8)
	f.Insert([]rune("hello 漢"), 0)

	scene := &term.Scene{
		Screen: image.Rect(0, 0, 30, 8),
		Cursor: term.CursorPick,
		Windows: []term.Window{
			{
				R:       image.Rect(0, 0, 30, 4),
				Border:  1,
				Command: true,
				Current: false,
				Scroll:  image.Rect(1, 1, 2, 3),
				Thumb:   image.Rect(1, 1, 2, 3),
				Text:    textR,
				Lines:   []frame.Line{f.Line(0)},
				Tick:    true,
				TickAt:  image.Pt(2, 1),
			},
			{
				R:         image.Rect(0, 4, 30, 8),
				Border:    1,
				Current:   true,
				Scroll:    image.Rect(1, 5, 2, 7),
				Thumb:     image.Rect(1, 5, 2, 7),
				Text:      image.Rect(2, 5, 29, 7),
				Selection: []image.Rectangle{image.Rect(2, 5, 5, 6)},
				Tick:      false,
			},
			{
				R:       image.Rect(15, 4, 30, 8),
				Border:  1,
				Shell:   true,
				Current: false,
				Scroll:  image.Rect(16, 5, 17, 7),
				Thumb:   image.Rect(16, 5, 17, 7),
				Text:    image.Rect(17, 5, 29, 7),
			},
		},
	}

	// Color terminal: command border gets ANSI teal, shell border gets ANSI
	// green, inactive tick underlined, selection reversed, and top-right
	// shows [pick].
	mt, scr := newMockScreen(t, 30, 8, vt.MockOptColors(256))
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	paint(scr, scene, m)
	scr.Show()

	_, cmdBordStyle, _ := scr.Get(0, 0)
	if cmdBordStyle.GetForeground() != color.Teal || !cmdBordStyle.HasDim() {
		t.Errorf("inactive command border style = %+v; want Teal + Dim", cmdBordStyle)
	}
	_, tickStyle, _ := scr.Get(2, 1)
	if !tickStyle.HasUnderline() {
		t.Errorf("inactive tick cell style = %+v; want Underline", tickStyle)
	}
	_, curBordStyle, _ := scr.Get(0, 4)
	if !curBordStyle.HasBold() || curBordStyle.GetForeground() != color.Default {
		t.Errorf("current file border style = %+v; want Bold + default color", curBordStyle)
	}
	_, shellBordStyle, _ := scr.Get(15, 4)
	if shellBordStyle.GetForeground() != color.Green || !shellBordStyle.HasDim() {
		t.Errorf("inactive shell border style = %+v; want Green + Dim", shellBordStyle)
	}
	_, selStyle, _ := scr.Get(2, 5)
	if !selStyle.HasReverse() {
		t.Errorf("selected cell style = %+v; want Reverse", selStyle)
	}
	var badge strings.Builder
	for x := 24; x < 30; x++ {
		str, st, _ := scr.Get(x, 0)
		badge.WriteString(str)
		if !st.HasReverse() || !st.HasBold() {
			t.Errorf("badge cell (%d,0) style = %+v; want Reverse + Bold", x, st)
		}
	}
	if badge.String() != "[pick]" {
		t.Errorf("badge = %q, want [pick]", badge.String())
	}
	// Verify MockTerm actually received the rendered bytes.
	if !strings.Contains(screenText(mt, 30, 8), "[pick]") {
		t.Errorf("MockTerm screen missing [pick]:\n%s", screenText(mt, 30, 8))
	}
	scr.Fini()

	// Monochrome terminal (NO_COLOR / 0 colors): no foreground colors set, only attributes.
	t.Setenv("NO_COLOR", "1")
	_, mono := newMockScreen(t, 30, 8, vt.MockOptColors(0))
	if err := mono.Init(); err != nil {
		t.Fatal(err)
	}
	if mono.Colors() != 0 {
		t.Fatalf("mono.Colors() = %d, want 0", mono.Colors())
	}
	paint(mono, scene, m)
	mono.Show()
	_, monoCmdBord, _ := mono.Get(0, 0)
	if monoCmdBord.GetForeground() != color.Default {
		t.Errorf("monochrome command border fg = %v, want Default", monoCmdBord.GetForeground())
	}
	_, monoShellBord, _ := mono.Get(15, 4)
	if monoShellBord.GetForeground() != color.Default {
		t.Errorf("monochrome shell border fg = %v, want Default", monoShellBord.GetForeground())
	}
	mono.Fini()
}

func TestResolveKey(t *testing.T) {
	tests := []struct {
		ev   *tcell.EventKey
		want keys.Key
		ok   bool
	}{
		{tcell.NewEventKey(tcell.KeyUp, "", tcell.ModNone), keys.Key{Name: "Up"}, true},
		{tcell.NewEventKey(tcell.KeyLeft, "", tcell.ModAlt), keys.Key{Mods: keys.Alt, Name: "Left"}, true},
		{tcell.NewEventKey(tcell.KeyBacktab, "", tcell.ModNone), keys.Key{Mods: keys.Shift, Name: "Tab"}, true},
		{tcell.NewEventKey(tcell.KeyF2, "", tcell.ModNone), keys.Key{Name: "F2"}, true},
		{tcell.NewEventKey(tcell.KeyF3, "", tcell.ModNone), keys.Key{Name: "F3"}, true},
		{tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl), keys.Key{Mods: keys.Ctrl, Name: "K"}, true},
		{tcell.NewEventKey(tcell.KeyCtrlL, "", tcell.ModCtrl), keys.Key{Mods: keys.Ctrl, Name: "L"}, true},
		{tcell.NewEventKeyEx(tcell.KeyRune, "z", tcell.ModCtrl|tcell.ModShift, true, tcell.KeyZ, 1), keys.Key{Mods: keys.Ctrl | keys.Shift, Name: "Z"}, true},
		{tcell.NewEventKey(tcell.KeyRune, " ", tcell.ModNone), keys.Key{Name: "Space"}, true},
		{tcell.NewEventKey(tcell.KeyLF, "", tcell.ModCtrl), keys.Key{Mods: keys.Ctrl, Name: "J"}, true},
		{tcell.NewEventKey(tcell.KeyShift, "", tcell.ModShift), keys.Key{}, false},
		{tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModMeta), keys.Key{}, false},
	}
	for _, tc := range tests {
		got, _, ok := resolveKey(tc.ev)
		if ok != tc.ok || got != tc.want {
			t.Errorf("resolveKey(%v) = (%v, %v); want (%v, %v)", tc.ev.Name(), got, ok, tc.want, tc.ok)
		}
	}
}

func TestRunEditingMouseKeyboardAndReload(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("hello world\nline two\nline three\nline four\nline five\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	const W, H = 60, 20
	mt, scr := newMockScreen(t, W, H, vt.MockOptColors(256))

	customKeys := keys.Default()
	f8, _ := keys.ParseKey("F8")
	customKeys.Bind(f8, keys.Action{Command: keys.Cmd, Arg: "o"})

	var errBuf bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(Options{
			Core: core.Config{Files: []string{"f.txt"}},
			ReloadConfig: func() (core.HostConfig, DisplayConfig, error) {
				// Returning a warning lets the test wait until
				// the host has sent Hconfig and cmdupdate has
				// rendered in ~~sam~~, guaranteeing applyReloads
				// has installed customKeys before F8 is sent.
				return core.HostConfig{
					Warnings: []string{"config-reloaded"},
				}, DisplayConfig{
					Keys:              customKeys,
					WheelLines:        2,
					DoubleClick:       600,
					FocusFollowsMouse: true,
				}, nil
			},
			Commands:  []string{"B f.txt"},
			Screen:    scr,
			Stderr:    &errBuf,
			NoSignals: true,
			NoRemote:  true,
		})
	}()

	waitForScreenIdle(t, mt, W, H, "hello world")

	sendEv := func(ev tcell.Event) {
		scr.EventQ() <- ev
	}

	// Click in f.txt (row 5 is first text line below 4-row command window)
	// to focus it, then drag across "hello" (cols 2..7) and chord 1-2 to cut.
	sendEv(tcell.NewEventMouse(2, 5, tcell.ButtonPrimary, tcell.ModNone))
	sendEv(tcell.NewEventMouse(2, 5, tcell.ButtonNone, tcell.ModNone))
	// Sweep "hello" with button 1 and chord middle button (ButtonMiddle) to cut.
	sendEv(tcell.NewEventMouse(2, 5, tcell.ButtonPrimary, tcell.ModNone))
	sendEv(tcell.NewEventMouse(7, 5, tcell.ButtonPrimary, tcell.ModNone))
	sendEv(tcell.NewEventMouse(7, 5, tcell.ButtonPrimary|tcell.ButtonMiddle, tcell.ModNone))
	sendEv(tcell.NewEventMouse(7, 5, tcell.ButtonNone, tcell.ModNone))

	// Wait for OSC 52 clipboard to receive "hello".
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if string(mt.Backend().GetClipboard()) == "hello" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := string(mt.Backend().GetClipboard()); got != "hello" {
		t.Fatalf("OSC 52 clipboard = %q, want \"hello\"", got)
	}

	// Update terminal clipboard externally and paste with C-v.
	mt.Backend().SetClipboard([]byte("HOWDY"))
	sendEv(tcell.NewEventKey(tcell.KeyCtrlV, "", tcell.ModCtrl))
	waitForScreen(t, mt, W, H, "HOWDY world")

	// Keyboard F3 -> resize -> [pick] badge -> Return -> [sweep] badge -> 'l' -> Return.
	sendEv(tcell.NewEventKey(tcell.KeyF3, "", tcell.ModNone))
	waitForScreen(t, mt, W, H, "resize")
	sendEv(tcell.NewEventKey(tcell.KeyHome, "", tcell.ModNone))
	sendEv(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	sendEv(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	sendEv(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	waitForScreen(t, mt, W, H, "[pick]")
	sendEv(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	waitForScreen(t, mt, W, H, "[sweep]")
	sendEv(tcell.NewEventKey(tcell.KeyRune, "l", tcell.ModNone))
	sendEv(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))

	// Undo edits via C-z twice so f.txt is clean, then test focus -> CheckDisk reload.
	sendEv(tcell.NewEventKey(tcell.KeyCtrlZ, "", tcell.ModCtrl))
	sendEv(tcell.NewEventKey(tcell.KeyCtrlZ, "", tcell.ModCtrl))
	waitForScreenIdle(t, mt, W, H, "hello world")

	// Touch f.txt externally with a newer mtime and trigger focus-out + focus-in.
	if err := os.WriteFile("f.txt", []byte("reloaded from disk\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes("f.txt", future, future)
	sendEv(tcell.NewEventFocus(false))
	sendEv(tcell.NewEventFocus(true))
	waitForScreen(t, mt, W, H, "reloaded from disk")

	// Enable autoindent, test bracketed paste preserves indentation without doubling.
	sendEv(tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl)) // to cmd window
	for _, r := range "o indent\n" {
		if r == '\n' {
			sendEv(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
		} else {
			sendEv(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
		}
	}
	sendEv(tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl)) // back to f.txt
	sendEv(tcell.NewEventKey(tcell.KeyEnd, "", tcell.ModNone))
	sendEv(tcell.NewEventPaste(true))
	for _, r := range "\n  a\n  b" {
		if r == '\n' {
			sendEv(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
		} else {
			sendEv(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
		}
	}
	sendEv(tcell.NewEventPaste(false))
	waitForScreen(t, mt, W, H, "  b")

	// Verify C command reloads display config (F8 -> o).
	sendEv(tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl))
	sendEv(tcell.NewEventKey(tcell.KeyRune, "C", tcell.ModNone))
	sendEv(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	waitForScreen(t, mt, W, H, "config-reloaded")
	sendEv(tcell.NewEventKey(tcell.KeyF8, "", tcell.ModNone))
	waitForScreen(t, mt, W, H, "tab=8")

	// Quit cleanly (twice because f.txt is modified).
	sendEv(tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModNone))
	sendEv(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	waitForScreenIdle(t, mt, W, H, "?changed files")
	sendEv(tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModNone))
	sendEv(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("Run exit code = %d, want 0 (stderr=%q)", code, errBuf.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TUI did not exit after q")
	}
}

func TestRunRemoteOpen(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	runDir, err := os.MkdirTemp(base, "ggtui")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(runDir)
	t.Setenv("XDG_RUNTIME_DIR", runDir)
	t.Setenv(remote.EnvSocket, "")
	if err := os.WriteFile(filepath.Join(dir, "remote.txt"), []byte("opened remotely\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	const W, H = 50, 16
	mt, scr := newMockScreen(t, W, H)
	done := make(chan int, 1)
	go func() {
		done <- Run(Options{
			Screen:    scr,
			Stderr:    &bytes.Buffer{},
			NoSignals: true,
		})
	}()

	// Wait for the remote socket to accept connections (on Windows, where
	// Listen cannot rename a listening AF_UNIX socket into place, the file
	// may briefly appear before listen(2) completes).
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if matches, _ := filepath.Glob(filepath.Join(runDir, "gamgee", "*.sock")); len(matches) > 0 {
			if conn, err := net.DialTimeout("unix", matches[0], 100*time.Millisecond); err == nil {
				_ = conn.Close()
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}

	remotePath := filepath.Join(dir, "remote.txt")
	if runtime.GOOS == "windows" {
		remotePath = filepath.ToSlash(remotePath)
	}
	if err := remote.Send([]string{"B " + core.QuoteName(remotePath)}); err != nil {
		t.Fatalf("remote.Send: %v", err)
	}
	waitForScreen(t, mt, W, H, "opened remotely")

	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("Run exit code = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TUI did not exit after q")
	}
}

// noClipScreen wraps a tcell.Screen to drop GetClipboard requests, simulating a
// terminal that blocks or ignores OSC 52 clipboard reads.
type noClipScreen struct {
	tcell.Screen
	exported   chan struct{}
	readCalled atomic.Bool
}

func (s *noClipScreen) GetClipboard() {
	s.readCalled.Store(true)
}

func (s *noClipScreen) SetClipboard(b []byte) {
	s.Screen.SetClipboard(b)
	select {
	case s.exported <- struct{}{}:
	default:
	}
}

func (*noClipScreen) HasClipboard() bool { return false }

func TestClipboardTimeoutFallback(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("alpha beta\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	const W, H = 50, 14
	mt, baseScr := newMockScreen(t, W, H)
	scr := &noClipScreen{Screen: baseScr, exported: make(chan struct{}, 1)}
	done := make(chan int, 1)
	go func() {
		done <- Run(Options{
			Core:      core.Config{Files: []string{"f.txt"}},
			Screen:    scr,
			Stderr:    &bytes.Buffer{},
			NoSignals: true,
			NoRemote:  true,
		})
	}()
	// Wait until the host unlocks ([busy] clears); sending Ctrl-C while
	// hostlock is still set treats it as an interrupt instead of Snarf.
	waitForScreenIdle(t, mt, W, H, "alpha beta")

	// f.txt starts open and focused: select "alpha" and snarf, then wait
	// for the snarf export to finish so Ctrl-V must ask GetClipboard
	// instead of taking the in-flight export shortcut.
	for range 5 {
		scr.EventQ() <- tcell.NewEventKey(tcell.KeyRight, "", tcell.ModShift)
	}
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlC, "", tcell.ModCtrl)
	select {
	case <-scr.exported:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for snarf export")
	}
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyEnd, "", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, " ", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlV, "", tcell.ModCtrl)
	waitForScreen(t, mt, W, H, "alpha beta alpha")
	if !scr.readCalled.Load() {
		t.Fatal("expected GetClipboard to be called before timeout fallback")
	}

	// Quit cleanly (twice since f.txt is modified).
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)
	waitForScreenIdle(t, mt, W, H, "?changed files")
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("Run exit code = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TUI did not exit after q")
	}
}

type suspendTrackScreen struct {
	tcell.Screen
	mu         sync.Mutex
	suspended  bool
	suspends   int
	resumes    int
	suspendErr error
	resumeErr  error
}

func (s *suspendTrackScreen) Suspend() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.suspendErr != nil {
		return s.suspendErr
	}
	if err := s.Screen.Suspend(); err != nil {
		return err
	}
	s.suspended = true
	s.suspends++
	return nil
}

func (s *suspendTrackScreen) Resume() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resumeErr != nil {
		return s.resumeErr
	}
	if err := s.Screen.Resume(); err != nil {
		return err
	}
	s.suspended = false
	s.resumes++
	return nil
}

func TestRunSuspendResume(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("before suspend\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	const W, H = 60, 20
	const W2, H2 = 80, 24
	mt, baseScr := newMockScreen(t, W, H, vt.MockOptColors(256))
	scr := &suspendTrackScreen{Screen: baseScr}

	tab := keys.Default()
	az, _ := keys.ParseKey("A-z")
	tab.Bind(az, keys.Action{Command: keys.Suspend})

	stopped := make(chan struct{})
	resume := make(chan struct{})
	stopCount := 0

	var errBuf bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(Options{
			Core:      core.Config{Files: []string{"f.txt"}},
			Keys:      tab,
			Screen:    scr,
			Stderr:    &errBuf,
			NoSignals: true,
			NoRemote:  true,
			suspendStop: func() {
				scr.mu.Lock()
				wasSuspended := scr.suspended
				scr.mu.Unlock()
				if !wasSuspended {
					t.Errorf("screen was not suspended before stop")
				}
				stopCount++
				if stopCount == 1 {
					close(stopped)
					<-resume
				}
			},
		})
	}()

	// Wait for the host to unlock before suspending so CheckDisk runs on
	// resume instead of being skipped while hostlock is still set.
	waitForScreenIdle(t, mt, W, H, "before suspend")

	// Trigger suspend via the bound A-z key.
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "z", tcell.ModAlt)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for suspend")
	}

	// While suspended, resize the terminal and modify f.txt on disk.
	mt.Backend().SetSize(vt.Coord{X: W2, Y: H2})
	if err := os.WriteFile("f.txt", []byte("after suspend\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes("f.txt", future, future)

	// Resume and verify the TUI reflows to the new size and reloads f.txt.
	close(resume)
	waitForScreen(t, mt, W2, H2, "after suspend")

	isFullTopBorder := func(row string, width int) bool {
		if len([]rune(row)) != width {
			return false
		}
		return (strings.HasPrefix(row, "╔") && strings.HasSuffix(row, "╗")) ||
			(strings.HasPrefix(row, "┌") && strings.HasSuffix(row, "┐")) ||
			(strings.HasPrefix(row, "+") && strings.HasSuffix(row, "+"))
	}
	deadline := time.Now().Add(5 * time.Second)
	var first string
	for time.Now().Before(deadline) {
		sw, sh := scr.Size()
		if sw == W2 && sh == H2 {
			var row strings.Builder
			for x := range sw {
				s, _, _ := scr.Get(x, 0)
				row.WriteString(s)
			}
			first = row.String()
			if isFullTopBorder(first, W2) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if sw, sh := scr.Size(); sw != W2 || sh != H2 {
		t.Fatalf("scr.Size() = (%d, %d), want (%d, %d)", sw, sh, W2, H2)
	}
	if !isFullTopBorder(first, W2) {
		t.Fatalf("did not reflow to %d columns after resume; top row = %q", W2, first)
	}

	scr.mu.Lock()
	suspends, resumes, stillSuspended := scr.suspends, scr.resumes, scr.suspended
	scr.mu.Unlock()
	if suspends != 1 || resumes != 1 || stillSuspended {
		t.Fatalf("screen suspend state = (suspends=%d, resumes=%d, suspended=%v); want (1, 1, false)",
			suspends, resumes, stillSuspended)
	}

	// A stale out-of-order EventResize carrying the old size must not shrink
	// the layout while the TTY is at W2xH2.  Switch to ~~sam~~ and type 'q'
	// right after it so waiting for 'q' guarantees the stale resize has
	// been processed.
	scr.EventQ() <- tcell.NewEventResize(W, H)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModNone)
	waitForScreen(t, mt, W2, H2, "q")

	var afterStale strings.Builder
	for x := range W2 {
		s, _, _ := scr.Get(x, 0)
		afterStale.WriteString(s)
	}
	if row := afterStale.String(); !isFullTopBorder(row, W2) {
		t.Fatalf("stale EventResize shrank top row to %q", row)
	}

	// Verify normal input still works after resume, then quit cleanly.
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("Run exit code = %d, want 0 (stderr=%q)", code, errBuf.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TUI did not exit after q")
	}
}

// TestRunBracketedPasteNewlines checks raw bracketed pastes through tcell's
// input parser for LF (0x0A, reported by tcell v3 as KeyCtrlJ), CR, CRLF,
// CRLF+LF, and CR+CR line endings.
func TestRunBracketedPasteNewlines(t *testing.T) {
	cases := []struct {
		name  string
		paste string
		want  string
	}{
		{"LF", "one\ntwo\nthree\n", "one\ntwo\nthree\n"},
		{"CR", "one\rtwo\r", "one\ntwo\n"},
		{"CRLF", "one\r\ntwo\r\n", "one\ntwo\n"},
		{"CRLF_LF", "one\r\n\ntwo\n", "one\n\ntwo\n"},
		{"CR_CR", "one\r\rtwo\n", "one\n\ntwo\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			t.Setenv("HOME", dir)
			if err := os.WriteFile("f.txt", []byte("END\n"), 0o666); err != nil {
				t.Fatal(err)
			}
			const W, H = 60, 20
			mt, scr := newMockScreen(t, W, H, vt.MockOptColors(256))
			var errBuf bytes.Buffer
			done := make(chan int, 1)
			go func() {
				done <- Run(Options{
					Core:      core.Config{Files: []string{"f.txt"}},
					Keys:      keys.Default(),
					Screen:    scr,
					Stderr:    &errBuf,
					NoSignals: true,
					NoRemote:  true,
				})
			}()
			waitForScreen(t, mt, W, H, "END")
			// f.txt starts focused: paste raw bracketed sequence, C-s saves.
			mt.SendRaw([]byte("\x1b[200~" + tc.paste + "\x1b[201~\x13"))
			deadline := time.Now().Add(5 * time.Second)
			wantFull := tc.want + "END\n"
			for time.Now().Before(deadline) {
				if data, err := os.ReadFile("f.txt"); err == nil && string(data) == wantFull {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			// Quit via C-k back to ~~sam~~ and q.
			mt.SendRaw([]byte("\x0bq\r"))
			select {
			case code := <-done:
				if code != 0 {
					t.Fatalf("Run exit code = %d, stderr=%q", code, errBuf.String())
				}
			case <-time.After(5 * time.Second):
				t.Fatal("TUI did not exit")
			}
			got, err := os.ReadFile("f.txt")
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != wantFull {
				t.Errorf("pasted file = %q, want %q", string(got), wantFull)
			}
		})
	}
}

// TestRunEventErrorRescues checks that *tcell.EventError (emitted when tcell's
// TTY reader stops on an I/O error without a SIGHUP) exits promptly, rescues
// unwritten changes, and reports the error.
func TestRunEventErrorRescues(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	saveDir := filepath.Join(dir, "state")
	if err := os.WriteFile("f.txt", []byte("before\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	const W, H = 60, 20
	mt, scr := newMockScreen(t, W, H, vt.MockOptColors(256))
	var errBuf bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(Options{
			Core:          core.Config{Files: []string{"f.txt"}, SaveDir: saveDir},
			Keys:          keys.Default(),
			Commands:      []string{"B f.txt", ",c/unsaved\\n/"},
			QuietCommands: true,
			Screen:        scr,
			Stderr:        &errBuf,
			NoSignals:     true,
			NoRemote:      true,
		})
	}()
	waitForScreenIdle(t, mt, W, H, "unsaved")

	scr.EventQ() <- tcell.NewEventError(io.EOF)
	select {
	case code := <-done:
		if code != 1 {
			t.Fatalf("Run exit code = %d, want 1 (stderr=%q)", code, errBuf.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TUI hung after EventError")
	}
	if !strings.Contains(errBuf.String(), "terminal input") {
		t.Errorf("stderr = %q, want terminal input error", errBuf.String())
	}
	if saves := rescue.Pending(saveDir); len(saves) != 1 {
		t.Errorf("rescue.Pending = %q, want 1 save", saves)
	}
}

// TestRunBracketedPasteSplitEndMarker checks that a bracketed paste whose
// ESC [201~ end marker is split across tcell's 50 ms escape timeout still ends
// pasting and delivers subsequent typing normally.
func TestRunBracketedPasteSplitEndMarker(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("END\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	const W, H = 60, 20
	mt, scr := newMockScreen(t, W, H, vt.MockOptColors(256))
	var errBuf bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(Options{
			Core:      core.Config{Files: []string{"f.txt"}},
			Keys:      keys.Default(),
			Screen:    scr,
			Stderr:    &errBuf,
			NoSignals: true,
			NoRemote:  true,
		})
	}()
	waitForScreen(t, mt, W, H, "END")

	// f.txt starts focused: send start + text + ESC, wait past tcell's 50 ms
	// escape timeout, then send "[201~" and normal typing "XYZ".
	mt.SendRaw([]byte("\x1b[200~abc\x1b"))
	time.Sleep(100 * time.Millisecond)
	mt.SendRaw([]byte("[201~XYZ\x13"))

	wantFull := "abcXYZEND\n"
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile("f.txt"); err == nil && string(data) == wantFull {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mt.SendRaw([]byte("\x0bq\r"))
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("Run exit code = %d, stderr=%q", code, errBuf.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TUI did not exit")
	}
	got, err := os.ReadFile("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != wantFull {
		t.Errorf("file = %q, want %q", string(got), wantFull)
	}
}

type finiHookScreen struct {
	tcell.Screen
	onFini func()
}

func (s *finiHookScreen) Fini() {
	if s.onFini != nil {
		s.onFini()
	}
	s.Screen.Fini()
}

// TestRunSavesBeforeFini checks that host shutdown and rescue saving complete
// before Screen.Fini is called, while host diagnostics remain buffered until
// after Screen.Fini restores the terminal.
func TestRunSavesBeforeFini(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	saveDir := filepath.Join(dir, "state")
	if err := os.WriteFile("f.txt", []byte("before\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	const W, H = 60, 20
	mt, baseScr := newMockScreen(t, W, H, vt.MockOptColors(256))
	var errBuf bytes.Buffer
	var (
		finiCalled      bool
		savesAtFini     int
		stderrLenAtFini int
	)
	scr := &finiHookScreen{
		Screen: baseScr,
		onFini: func() {
			finiCalled = true
			savesAtFini = len(rescue.Pending(saveDir))
			stderrLenAtFini = errBuf.Len()
		},
	}

	done := make(chan int, 1)
	go func() {
		done <- Run(Options{
			Core:          core.Config{Files: []string{"f.txt"}, SaveDir: saveDir},
			Keys:          keys.Default(),
			Commands:      []string{"B f.txt", ",c/unsaved\\n/"},
			QuietCommands: true,
			Screen:        scr,
			Stderr:        &errBuf,
			NoSignals:     true,
			NoRemote:      true,
		})
	}()
	waitForScreenIdle(t, mt, W, H, "unsaved")

	scr.EventQ() <- tcell.NewEventError(io.EOF)
	select {
	case code := <-done:
		if code != 1 {
			t.Fatalf("Run exit code = %d, want 1 (stderr=%q)", code, errBuf.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TUI hung after EventError")
	}
	if !finiCalled {
		t.Fatal("Screen.Fini was not called")
	}
	if savesAtFini != 1 {
		t.Errorf("rescue saves present when Screen.Fini ran = %d, want 1", savesAtFini)
	}
	if stderrLenAtFini != 0 {
		t.Errorf("stderr bytes flushed before Screen.Fini = %d, want 0", stderrLenAtFini)
	}
	if errBuf.Len() == 0 {
		t.Errorf("expected diagnostics on stderr after Screen.Fini")
	}
}

func TestLateClipboardReplyClearsReadDead(t *testing.T) {
	u := &ui{clipReadDead: true}
	if err := u.handleEvent(tcell.NewEventClipboard([]byte("late")), func() {}); err != nil {
		t.Fatalf("handleEvent: %v", err)
	}
	if u.clipReadDead {
		t.Error("late EventClipboard did not clear clipReadDead")
	}
}

type syncTrackScreen struct {
	tcell.Screen
	mu    sync.Mutex
	syncs int
}

func (s *syncTrackScreen) Sync() {
	s.Screen.Sync()
	s.mu.Lock()
	s.syncs++
	s.mu.Unlock()
}

func (s *syncTrackScreen) syncCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.syncs
}

func TestRunRedraw(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("redraw test\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	const W, H = 60, 20
	const W2, H2 = 80, 24
	mt, baseScr := newMockScreen(t, W, H, vt.MockOptColors(256))
	scr := &syncTrackScreen{Screen: baseScr}

	var errBuf bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(Options{
			Core:      core.Config{Files: []string{"f.txt"}},
			Screen:    scr,
			Stderr:    &errBuf,
			NoSignals: true,
			NoRemote:  true,
		})
	}()

	waitForScreen(t, mt, W, H, "redraw test")

	waitSync := func(after int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if scr.syncCount() > after {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for Screen.Sync (count=%d, want >%d)", scr.syncCount(), after)
	}

	// 1. Default C-l calls Screen.Sync and keeps screen contents intact.
	before := scr.syncCount()
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlL, "", tcell.ModCtrl)
	waitSync(before)
	waitForScreen(t, mt, W, H, "redraw test")

	// 2. C-l works while a keyboard menu is open without closing the menu.
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyF3, "", tcell.ModNone)
	waitForScreen(t, mt, W, H, "resize")
	before = scr.syncCount()
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlL, "", tcell.ModCtrl)
	waitSync(before)
	waitForScreen(t, mt, W, H, "resize")
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone)

	// 3. C-l picks up a missed resize (TTY size changed without an
	// EventResize) and reflows to the new dimensions.
	mt.Backend().SetSize(vt.Coord{X: W2, Y: H2})
	before = scr.syncCount()
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlL, "", tcell.ModCtrl)
	waitSync(before)

	isFullTopBorder := func(row string, width int) bool {
		if len([]rune(row)) != width {
			return false
		}
		return (strings.HasPrefix(row, "╔") && strings.HasSuffix(row, "╗")) ||
			(strings.HasPrefix(row, "┌") && strings.HasSuffix(row, "┐")) ||
			(strings.HasPrefix(row, "+") && strings.HasSuffix(row, "+"))
	}
	deadline := time.Now().Add(5 * time.Second)
	var first string
	for time.Now().Before(deadline) {
		sw, sh := scr.Size()
		if sw == W2 && sh == H2 {
			var row strings.Builder
			for x := range sw {
				s, _, _ := scr.Get(x, 0)
				row.WriteString(s)
			}
			first = row.String()
			if isFullTopBorder(first, W2) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if sw, sh := scr.Size(); sw != W2 || sh != H2 {
		t.Fatalf("scr.Size() = (%d, %d), want (%d, %d)", sw, sh, W2, H2)
	}
	if !isFullTopBorder(first, W2) {
		t.Fatalf("did not reflow to %d columns after C-l; top row = %q", W2, first)
	}
	waitForScreen(t, mt, W2, H2, "redraw test")

	// Quit cleanly.
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("Run exit code = %d, want 0 (stderr=%q)", code, errBuf.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TUI did not exit after q")
	}
}
