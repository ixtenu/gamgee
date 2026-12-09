package term_test

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ixtenu/gamgee/internal/cells"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/link"
	sesspkg "github.com/ixtenu/gamgee/internal/session"
	"github.com/ixtenu/gamgee/internal/term"
)

func startSessionTerm(t *testing.T, size image.Point, pxPerDp float32, cfg core.Config) *sessionHarness {
	t.Helper()
	h := &sessionHarness{
		t:    t,
		size: size,
		link: link.New(nil),
		done: make(chan string, 1),
	}
	cfg.Line = false
	h.term = term.New(term.Config{
		Measurer: cells.Measurer{},
		Metrics:  term.CellMetrics,
		Screen:   image.Rectangle{Max: size},
		PxPerDp:  pxPerDp,
		Send:     h.link.Send,
	})
	go func() {
		status := core.Run(cfg, h.link.Host(), h.link.Host(), os.Stderr)
		h.link.Done()
		h.done <- status
	}()
	h.settle()
	return h
}

type sessionHarness struct {
	t    *testing.T
	size image.Point
	link *link.Link
	term *term.Term
	done chan string
}

func (h *sessionHarness) settle() {
	h.t.Helper()
	for i := 0; i < 2000; i++ {
		h.link.WaitIdle()
		data := h.link.Recv()
		if len(data) == 0 {
			break
		}
		h.term.HostData(data)
	}
	for _, e := range h.term.Errors() {
		h.t.Errorf("terminal error: %s", e)
	}
}

func (h *sessionHarness) stop() {
	h.link.Close()
	<-h.done
}

func (h *sessionHarness) cmd(s string) {
	h.term.Command(s)
	h.settle()
}

func (h *sessionHarness) drag(but int, x1, y1, x2, y2 int, msec *uint32) {
	*msec += 10
	h.term.Mouse(image.Pt(x1, y1), but, 0, *msec)
	h.settle()
	*msec += 10
	h.term.Mouse(image.Pt(x2, y2), but, 0, *msec)
	h.settle()
	*msec += 10
	h.term.Mouse(image.Pt(x2, y2), 0, 0, *msec)
	h.settle()
}

func (h *sessionHarness) click(but, x, y int, msec *uint32) {
	*msec += 10
	h.term.Mouse(image.Pt(x, y), but, 0, *msec)
	h.settle()
	*msec += 10
	h.term.Mouse(image.Pt(x, y), 0, 0, *msec)
	h.settle()
}

func (h *sessionHarness) menuHit(but, x, y int, needle string, msec *uint32) {
	h.t.Helper()
	*msec += 10
	h.term.Mouse(image.Pt(x, y), 0, 0, *msec)
	h.settle()
	*msec += 10
	h.term.Mouse(image.Pt(x, y), but, 0, *msec)
	h.settle()
	sc := h.term.Scene()
	if sc.Menu == nil {
		h.t.Fatalf("menu did not open at (%d,%d)", x, y)
	}
	for _, it := range sc.Menu.Items {
		if strings.Contains(it.Text, needle) {
			p := image.Pt((it.R.Min.X+it.R.Max.X)/2, (it.R.Min.Y+it.R.Max.Y)/2)
			*msec += 10
			h.term.Mouse(p, but, 0, *msec)
			h.settle()
			*msec += 10
			h.term.Mouse(p, 0, 0, *msec)
			h.settle()
			return
		}
	}
	h.t.Fatalf("menu item %q not found in %+v", needle, sc.Menu.Items)
}

func TestSessionLayoutSaveAndRestore(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", "")

	var aLines strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&aLines, "line %02d of file a\n", i)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(aLines.String()), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("hello from b\nsecond line b\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "unread.txt"), []byte("still unread\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	var msec uint32 = 100
	h1 := startSessionTerm(t, image.Pt(60, 20), 2.0, core.Config{Files: []string{"a.txt", "b.txt", "unread.txt"}})

	// Open a.txt in left half (0,4)-(30,20).
	h1.menuHit(keys.B3, 20, 10, "a.txt", &msec)
	h1.drag(keys.B3, 0, 4, 30, 20, &msec)

	// Zerox a.txt into right half (30,4)-(60,12), scroll it down.
	h1.menuHit(keys.B3, 20, 10, "zerox", &msec)
	h1.click(keys.B3, 10, 10, &msec)
	h1.drag(keys.B3, 30, 4, 60, 12, &msec)
	// Scroll the right zerox window down 10 lines with the wheel.
	for range 10 {
		msec += 10
		h1.term.Mouse(image.Pt(40, 8), keys.B5, 0, msec)
		h1.settle()
		msec += 10
		h1.term.Mouse(image.Pt(40, 8), 0, 0, msec)
		h1.settle()
	}

	// Open b.txt in bottom-right (30,12)-(60,20), overlapping nothing, and edit it.
	h1.menuHit(keys.B3, 20, 10, "b.txt", &msec)
	h1.drag(keys.B3, 30, 12, 60, 20, &msec)
	h1.click(keys.B1, 32, 13, &msec)
	h1.term.Type("EDITED ")
	h1.settle()

	// Jump to command window with C-k so flast points to b.txt.
	ck, _ := keys.ParseKey("C-k")
	h1.term.Key(ck)
	h1.settle()

	// Save session to sess.toml.
	h1.cmd("S sess.toml")
	wantScene := h1.term.Scene()
	wantRects := make([]image.Rectangle, len(wantScene.Windows))
	for i, w := range wantScene.Windows {
		wantRects[i] = w.R
	}
	h1.stop()

	// Check DpScreen was recorded cleanly (60/2 = 30, 20/2 = 10).
	sess, warnings, err := sesspkg.Read(filepath.Join(dir, "sess.toml"))
	if err != nil {
		t.Fatalf("session.Read: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("unexpected warnings: %v", warnings)
	}
	if sess.Screen == nil || sess.Screen.Width != 60 || sess.Screen.Height != 20 ||
		sess.Screen.DpWidth != 30 || sess.Screen.DpHeight != 10 {
		t.Fatalf("Screen = %+v", sess.Screen)
	}
	if len(sess.Windows) != 4 {
		t.Fatalf("len(Windows) = %d, want 4 (cmd + 2 a.txt + b.txt)", len(sess.Windows))
	}

	// Restore into a fresh editor of the SAME size via -l.
	h2 := startSessionTerm(t, image.Pt(60, 20), 2.0, core.Config{Load: filepath.Join(dir, "sess.toml")})
	defer h2.stop()

	gotScene := h2.term.Scene()
	if len(gotScene.Windows) != len(wantRects) {
		t.Fatalf("restored %d windows, want %d", len(gotScene.Windows), len(wantRects))
	}
	for i, w := range gotScene.Windows {
		if w.R != wantRects[i] {
			t.Errorf("window %d rect = %v, want %v (exact match at same screen size)", i, w.R, wantRects[i])
		}
	}
	// Verify all three files (including unread.txt) are in the menu.
	files := h2.term.Files()
	if len(files) != 3 {
		t.Fatalf("restored menu files = %+v, want 3", files)
	}
	// Verify the zerox clone kept its scrolled origin (not line 01) while
	// the left window of a.txt still shows line 01, and b.txt shows EDITED.
	sawLine01, sawScrolled, sawEdited := false, false, false
	for _, w := range gotScene.Windows {
		if w.Command || len(w.Lines) == 0 {
			continue
		}
		first := string(w.Lines[0].Runes)
		if strings.HasPrefix(first, "line 01 ") {
			sawLine01 = true
		}
		if strings.HasPrefix(first, "line 11 ") {
			sawScrolled = true
		}
		if strings.Contains(first, "EDITED ") {
			sawEdited = true
		}
	}
	if !sawLine01 || !sawScrolled || !sawEdited {
		t.Errorf("restored contents: line01=%v scrolled=%v edited=%v", sawLine01, sawScrolled, sawEdited)
	}

	// C-k from the command window should jump straight back to b.txt!
	h2.term.Key(ck)
	h2.settle()
	afterJump := h2.term.Scene()
	var curWin *term.Window
	for i := range afterJump.Windows {
		if afterJump.Windows[i].Current {
			curWin = &afterJump.Windows[i]
		}
	}
	if curWin == nil || curWin.Command || len(curWin.Lines) == 0 || !strings.Contains(string(curWin.Lines[0].Runes), "EDITED ") {
		t.Errorf("C-k did not jump to b.txt; current window = %+v", curWin)
	}

	// Restore into a LARGER screen (120x40 = 2x): every window rectangle
	// should scale proportionally by 2x!
	h3 := startSessionTerm(t, image.Pt(120, 40), 1.0, core.Config{Load: filepath.Join(dir, "sess.toml")})
	defer h3.stop()
	scaled := h3.term.Scene()
	if len(scaled.Windows) != len(wantRects) {
		t.Fatalf("scaled %d windows, want %d", len(scaled.Windows), len(wantRects))
	}
	for i, w := range scaled.Windows {
		want := image.Rect(wantRects[i].Min.X*2, wantRects[i].Min.Y*2, wantRects[i].Max.X*2, wantRects[i].Max.Y*2)
		if w.R != want {
			t.Errorf("scaled window %d rect = %v, want %v", i, w.R, want)
		}
	}
}

func TestSessionShrunkenFileClampsOrigin(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", "")

	var lines strings.Builder
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&lines, "row %02d\n", i)
	}
	path := filepath.Join(dir, "shrink.txt")
	if err := os.WriteFile(path, []byte(lines.String()), 0o666); err != nil {
		t.Fatal(err)
	}

	var msec uint32 = 100
	h1 := startSessionTerm(t, image.Pt(50, 16), 1.0, core.Config{Files: []string{"shrink.txt"}})
	h1.cmd("40") // opens shrink.txt and scrolls near line 40
	h1.cmd("S sess.toml")
	h1.stop()

	// Shrink file on disk to 2 lines (much shorter than saved origin).
	if err := os.WriteFile(path, []byte("first\nlast\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	h2 := startSessionTerm(t, image.Pt(50, 16), 1.0, core.Config{Load: filepath.Join(dir, "sess.toml")})
	defer h2.stop()
	sc := h2.term.Scene()
	found := false
	for _, w := range sc.Windows {
		if w.Command {
			continue
		}
		if len(w.Lines) > 0 && strings.Contains(string(w.Lines[0].Runes), "last") {
			found = true
		}
	}
	if !found {
		t.Errorf("shrunken file did not show its last line; windows = %+v", sc.Windows)
	}
	_ = msec
}
