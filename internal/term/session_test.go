package term_test

import (
	"bytes"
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
		status := core.Run(cfg, h.link.Host(), h.link.Host(), &h.stderr)
		h.link.Done()
		h.done <- status
	}()
	h.settle()
	return h
}

type sessionHarness struct {
	t      *testing.T
	size   image.Point
	link   *link.Link
	term   *term.Term
	done   chan string
	stderr bytes.Buffer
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
	t.Setenv("LOCALAPPDATA", dir)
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
	t.Setenv("LOCALAPPDATA", dir)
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

func TestSessionDirtyNamelessRestoreAndClose(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("XDG_STATE_HOME", "")

	sub := filepath.Join(dir, "gone-dir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello from a\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gone.txt"), []byte("gone\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	var msec uint32 = 100
	h1 := startSessionTerm(t, image.Pt(60, 20), 1.0, core.Config{Files: []string{"a.txt", "gone.txt"}})
	// Read gone.txt first so it is saved as read (and warns when missing),
	// then open the dirty nameless window and a.txt in front of it.
	h1.cmd("b gone.txt")
	h1.cmd("cd gone-dir")

	h1.menuHit(keys.B3, 20, 10, "new", &msec)
	h1.drag(keys.B3, 0, 5, 30, 20, &msec)
	h1.term.Type("scratch text\n")
	h1.settle()

	h1.menuHit(keys.B3, 20, 10, "a.txt", &msec)
	h1.drag(keys.B3, 30, 5, 60, 20, &msec)

	h1.cmd("S ../sess.toml")
	h1.stop()

	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	// Remove gone-dir (warning before the dirty nameless file) and gone.txt
	// (warning after it) so loadSession emits warnings across s.seq++.
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}

	h2 := startSessionTerm(t, image.Pt(60, 20), 1.0, core.Config{})
	defer h2.stop()
	h2.cmd("L sess.toml")

	// The dirty nameless window must be restored and visible, not dropped
	// at menu slot 0.
	sc := h2.term.Scene()
	var namelessRect image.Rectangle
	for _, w := range sc.Windows {
		if w.Command || len(w.Lines) == 0 {
			continue
		}
		if strings.Contains(string(w.Lines[0].Runes), "scratch text") {
			namelessRect = w.R
			break
		}
	}
	if namelessRect.Empty() {
		t.Fatalf("dirty nameless window was not restored; windows = %+v", sc.Windows)
	}

	// Open Menu 3 and verify ~~sam~~ is still the first file entry.
	msec += 10
	h2.term.Mouse(image.Pt(20, 10), keys.B3, 0, msec)
	h2.settle()
	menuScene := h2.term.Scene()
	if menuScene.Menu == nil || len(menuScene.Menu.Items) < 6 {
		t.Fatalf("expected menu 3 with files, got %+v", menuScene.Menu)
	}
	if got := menuScene.Menu.Items[5].Text; got != "~~sam~~" {
		t.Errorf("first file entry in menu 3 = %q, want %q", got, "~~sam~~")
	}
	esc, _ := keys.ParseKey("Escape")
	h2.term.Key(esc)
	h2.settle()
	msec += 10
	h2.term.Mouse(image.Pt(20, 10), 0, 0, msec)
	h2.settle()

	// Attempt to close the dirty nameless window via Menu 3 -> close.
	// First attempt must warn in ~~sam~~ without panicking.
	cx := (namelessRect.Min.X + namelessRect.Max.X) / 2
	cy := (namelessRect.Min.Y + namelessRect.Max.Y) / 2
	h2.menuHit(keys.B3, 20, 10, "close", &msec)
	h2.click(keys.B3, cx, cy, &msec)

	if errText := h2.stderr.String(); errText != "" {
		t.Fatalf("host wrote to stderr (panic?): %q", errText)
	}
	cmdText := func(sc *term.Scene) string {
		var b strings.Builder
		for _, w := range sc.Windows {
			if !w.Command {
				continue
			}
			for _, ln := range w.Lines {
				b.WriteString(string(ln.Runes))
				b.WriteByte('\n')
			}
		}
		return b.String()
	}
	afterFirstClose := cmdText(h2.term.Scene())
	if !strings.Contains(afterFirstClose, `?changes to "nameless file"`) {
		t.Errorf("command window missing dirty-close error:\n%s", afterFirstClose)
	}

	// Second close attempt closes the dirty nameless window cleanly.
	h2.menuHit(keys.B3, 20, 10, "close", &msec)
	h2.click(keys.B3, cx, cy, &msec)
	if errText := h2.stderr.String(); errText != "" {
		t.Fatalf("host wrote to stderr after second close: %q", errText)
	}
	for _, w := range h2.term.Scene().Windows {
		if !w.Command && len(w.Lines) > 0 && strings.Contains(string(w.Lines[0].Runes), "scratch text") {
			t.Errorf("dirty nameless window remained open after second close")
		}
	}
}

// TestResizeRoundTripPreservesBounds verifies that repeatedly resizing back and
// forth (including through small sizes that trigger minimum-dimension clamping)
// does not progressively drift window boundaries.
func TestResizeRoundTripPreservesBounds(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("sample\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	h := startSessionTerm(t, image.Pt(40, 20), 1.0, core.Config{Files: []string{"f.txt"}})
	defer h.stop()
	h.cmd("B f.txt")

	findRects := func() (cmdR, fileR image.Rectangle) {
		for _, w := range h.term.Scene().Windows {
			if w.Command {
				cmdR = w.R
			} else {
				fileR = w.R
			}
		}
		return cmdR, fileR
	}

	wantCmd := image.Rect(0, 0, 40, 4)
	wantFile := image.Rect(0, 4, 40, 20)
	cmdR, fileR := findRects()
	if cmdR != wantCmd || fileR != wantFile {
		t.Fatalf("initial rects = (cmd=%v, file=%v), want (%v, %v)", cmdR, fileR, wantCmd, wantFile)
	}

	for range 20 {
		h.term.Resize(image.Rect(0, 0, 40, 21))
		h.settle()
		h.term.Resize(image.Rect(0, 0, 40, 20))
		h.settle()
	}
	cmdR, fileR = findRects()
	if cmdR != wantCmd || fileR != wantFile {
		t.Fatalf("after 20 resize cycles: rects = (cmd=%v, file=%v), want (%v, %v)", cmdR, fileR, wantCmd, wantFile)
	}

	// Shrinking to a very short screen clamps the command window to minimum
	// height (3 rows) rather than full height, and restoring recovers the
	// exact original bounds.
	h.term.Resize(image.Rect(0, 0, 40, 6))
	h.settle()
	cmdR, _ = findRects()
	if cmdR != image.Rect(0, 0, 40, 3) {
		t.Fatalf("at 40x6: cmd rect = %v, want (0,0)-(40,3)", cmdR)
	}
	h.term.Resize(image.Rect(0, 0, 40, 20))
	h.settle()
	cmdR, fileR = findRects()
	if cmdR != wantCmd || fileR != wantFile {
		t.Fatalf("after restore from 40x6: rects = (cmd=%v, file=%v), want (%v, %v)", cmdR, fileR, wantCmd, wantFile)
	}

	// Explicitly reshaping the file window updates its resize anchor.
	var msec uint32 = 100
	h.menuHit(keys.B3, 20, 10, "resize", &msec)
	h.click(keys.B3, 20, 10, &msec)
	h.drag(keys.B3, 0, 10, 40, 20, &msec)
	wantReshaped := image.Rect(0, 10, 40, 20)
	_, fileR = findRects()
	if fileR != wantReshaped {
		t.Fatalf("after reshape: file rect = %v, want %v", fileR, wantReshaped)
	}
	h.term.Resize(image.Rect(0, 0, 40, 21))
	h.settle()
	h.term.Resize(image.Rect(0, 0, 40, 20))
	h.settle()
	_, fileR = findRects()
	if fileR != wantReshaped {
		t.Fatalf("after reshape + resize cycle: file rect = %v, want %v", fileR, wantReshaped)
	}
}
