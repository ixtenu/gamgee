package term_test

import (
	"image"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/cells"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/term"
)

func newIMESession(t *testing.T, content string) *session {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
	s := &session{t: t, size: image.Pt(40, 12), msec: 1000, future: time.Now()}
	s.start([]string{"f.txt"})
	t.Cleanup(s.stop)
	s.term.Command("b f.txt")
	s.settle()
	for _, w := range s.term.Scene().Windows {
		if !w.Command {
			s.mouse(w.Text.Min, keys.B1)
			s.mouse(w.Text.Min, 0)
			return s
		}
	}
	t.Fatal("no window opened for f.txt")
	return s
}

func currentWindow(t *testing.T, sc *term.Scene) term.Window {
	t.Helper()
	for _, w := range sc.Windows {
		if w.Current {
			return w
		}
	}
	t.Fatal("no current window in scene")
	return term.Window{}
}

func TestIMEPreeditAndCommit(t *testing.T) {
	s := newIMESession(t, "hello world\n")
	// Move cursor after "hello ".
	for range 6 {
		s.term.Key(keys.Key{Name: "Right"})
	}
	s.settle()

	// Unconverted preedit with caret at the end.
	s.term.SetPreedit("にほん", 3, 3)
	st := s.term.IMEState()
	if !st.Composing || st.Comp0 != 6 || st.Comp1 != 9 || st.Sel0 != 9 || st.Sel1 != 9 || st.Text != "hello にほんworld\n" {
		t.Fatalf("after SetPreedit: got %+v", st)
	}
	sc := s.term.Scene()
	w := currentWindow(t, sc)
	if len(w.Lines) == 0 || string(w.Lines[0].Runes) != "hello にほんworld\n" {
		t.Fatalf("scene line = %q, want %q", string(w.Lines[0].Runes), "hello にほんworld\n")
	}
	if len(w.Preedit) != 1 || len(w.Selection) != 0 || !w.Tick {
		t.Fatalf("scene preedit=%v selection=%v tick=%v", w.Preedit, w.Selection, w.Tick)
	}
	_, marks := cells.Render(sc).Rows()
	if !strings.Contains(strings.Join(marks, "\n"), "___^") {
		t.Errorf("expected preedit underline and tick in cell marks:\n%s", cells.Render(sc).String())
	}

	// Conversion with active clause [0, 2) ("日本").
	s.term.SetPreedit("日本語", 0, 2)
	st = s.term.IMEState()
	if !st.Composing || st.Comp0 != 6 || st.Comp1 != 9 || st.Sel0 != 6 || st.Sel1 != 8 || st.Text != "hello 日本語world\n" {
		t.Fatalf("after clause SetPreedit: got %+v", st)
	}
	sc = s.term.Scene()
	w = currentWindow(t, sc)
	if len(w.Preedit) != 1 || len(w.Selection) != 1 || w.Tick {
		t.Fatalf("clause scene preedit=%v selection=%v tick=%v", w.Preedit, w.Selection, w.Tick)
	}
	_, marks = cells.Render(sc).Rows()
	if !strings.Contains(strings.Join(marks, "\n"), "~~_") {
		t.Errorf("expected selected clause + preedit marks:\n%s", cells.Render(sc).String())
	}

	// Commit text and write file to verify the host received it.
	s.term.IMECommit(0, 0, "日本語")
	s.settle()
	st = s.term.IMEState()
	if st.Composing || st.Sel0 != 9 || st.Sel1 != 9 || st.Text != "hello 日本語world\n" {
		t.Fatalf("after IMECommit: got %+v", st)
	}
	s.term.Key(keys.Key{Mods: keys.Ctrl, Name: "S"})
	s.settle()
	got, err := os.ReadFile("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello 日本語world\n" {
		t.Errorf("file holds %q, want %q", got, "hello 日本語world\n")
	}
}

func TestIMEPreeditOverSelection(t *testing.T) {
	s := newIMESession(t, "hello world\n")
	// Select "world" ([6, 11)).
	for range 6 {
		s.term.Key(keys.Key{Name: "Right"})
	}
	for range 5 {
		s.term.Key(keys.Key{Mods: keys.Shift, Name: "Right"})
	}
	s.settle()

	// Preedit visually replaces the selection without modifying the file.
	s.term.SetPreedit("世界", 2, 2)
	st := s.term.IMEState()
	if !st.Composing || st.Comp0 != 6 || st.Comp1 != 8 || st.Sel0 != 8 || st.Sel1 != 8 || st.Text != "hello 世界\n" {
		t.Fatalf("preedit over selection: got %+v", st)
	}
	// Canceling preedit restores the original selection untouched.
	s.term.ClearPreedit()
	st = s.term.IMEState()
	if st.Composing || st.Sel0 != 6 || st.Sel1 != 11 || st.Text != "hello world\n" {
		t.Fatalf("after ClearPreedit: got %+v", st)
	}

	// Committing replaces the selection.
	s.term.SetPreedit("世界", 2, 2)
	s.term.IMECommit(0, 0, "世界")
	s.settle()
	st = s.term.IMEState()
	if st.Composing || st.Sel0 != 8 || st.Sel1 != 8 || st.Text != "hello 世界\n" {
		t.Fatalf("after commit over selection: got %+v", st)
	}

	// Replacing a selection again while the file is already dirty also
	// inserts the committed text immediately.
	s.term.Key(keys.Key{Mods: keys.Shift, Name: "Left"})
	s.term.Key(keys.Key{Mods: keys.Shift, Name: "Left"})
	s.settle()
	s.term.IMECommit(0, 0, "地球")
	s.settle()
	st = s.term.IMEState()
	if st.Composing || st.Sel0 != 8 || st.Sel1 != 8 || st.Text != "hello 地球\n" {
		t.Fatalf("after dirty commit over selection: got %+v", st)
	}
}

func TestIMEDeleteSurrounding(t *testing.T) {
	s := newIMESession(t, "abcdef\n")
	for range 4 {
		s.term.Key(keys.Key{Name: "Right"})
	}
	s.settle()

	// Delete "cd" before and "e" after, then insert "XY".
	s.term.IMECommit(2, 1, "XY")
	s.settle()
	st := s.term.IMEState()
	if st.Sel0 != 4 || st.Sel1 != 4 || st.Text != "abXYf\n" {
		t.Fatalf("after surrounding replace: got %+v", st)
	}

	// Buffered typing followed by surrounding deletion inside the typing run.
	s.term.Type("123")
	s.term.IMECommit(2, 0, "Z")
	s.settle()
	st = s.term.IMEState()
	if st.Sel0 != 6 || st.Sel1 != 6 || st.Text != "abXY1Zf\n" {
		t.Fatalf("after local surrounding replace: got %+v", st)
	}
	s.term.Key(keys.Key{Mods: keys.Ctrl, Name: "S"})
	s.settle()
	got, err := os.ReadFile("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "abXY1Zf\n" {
		t.Errorf("file holds %q, want %q", got, "abXY1Zf\n")
	}
}

func TestIMEExternalCancel(t *testing.T) {
	s := newIMESession(t, "hello\n")
	s.term.SetPreedit("にほん", 3, 3)

	// Plain pointer motion must not clear preedit.
	s.mouse(image.Pt(10, 6), 0)
	if !s.term.IMEState().Composing {
		t.Fatal("pointer motion cleared preedit")
	}

	// Clicking clears preedit without modifying the file.
	w := currentWindow(t, s.term.Scene())
	s.mouse(w.Text.Min, keys.B1)
	s.mouse(w.Text.Min, 0)
	st := s.term.IMEState()
	if st.Composing || st.Text != "hello\n" {
		t.Fatalf("after click: got %+v", st)
	}

	// Bound key also clears preedit.
	s.term.SetPreedit("にほん", 3, 3)
	s.term.Key(keys.Key{Name: "Right"})
	s.settle()
	st = s.term.IMEState()
	if st.Composing || st.Text != "hello\n" {
		t.Fatalf("after bound key: got %+v", st)
	}
}

func TestIMEFocusFollowsMouse(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("hello\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	s := &session{t: t, size: image.Pt(40, 12), msec: 1000, future: time.Now(), focusFollowsMouse: true}
	s.start([]string{"f.txt"})
	t.Cleanup(s.stop)
	s.term.Command("b f.txt")
	s.settle()

	var cmdWin, fileWin term.Window
	for _, w := range s.term.Scene().Windows {
		if w.Command {
			cmdWin = w
		} else {
			fileWin = w
		}
	}

	// Moving into f.txt activates it without clicking.
	s.mouse(fileWin.Text.Min, 0)
	if !currentWindow(t, s.term.Scene()).R.Eq(fileWin.R) {
		t.Fatal("hovering over f.txt did not make it current")
	}
	s.term.SetPreedit("にほん", 3, 3)

	// Moving within f.txt must not clear preedit.
	s.mouse(fileWin.Text.Min.Add(image.Pt(2, 0)), 0)
	if !s.term.IMEState().Composing {
		t.Fatal("pointer motion within the current window cleared preedit")
	}

	// Moving into the command window switches focus and clears preedit.
	s.mouse(cmdWin.Text.Min, 0)
	if !currentWindow(t, s.term.Scene()).Command {
		t.Fatal("hovering over the command window did not make it current")
	}
	if s.term.IMEState().Composing {
		t.Fatal("hovering into another window did not clear preedit")
	}
}

func TestIMELargeSelectionLocal(t *testing.T) {
	s := newIMESession(t, strings.Repeat("a", 5000)+"\n")
	// Select the whole file via the command window.
	s.term.Command(",")
	s.settle()
	if w := currentWindow(t, s.term.Scene()); len(w.Selection) == 0 {
		t.Fatal("expected non-empty selection after , command")
	}
	st := s.term.IMEState()
	if st.Start != 0 || st.End != 0 || st.Sel0 != 0 || st.Sel1 != 0 || st.Text != "" {
		t.Fatalf("large selection should fall back to empty local snippet, got %+v", st)
	}

	// Preedit over a large selection stays in 0-based local coordinates.
	s.term.SetPreedit("日本", 2, 2)
	st = s.term.IMEState()
	if !st.Composing || st.Start != 0 || st.End != 2 || st.Comp0 != 0 || st.Comp1 != 2 || st.Sel0 != 2 || st.Sel1 != 2 || st.Text != "日本" {
		t.Fatalf("preedit over large selection: got %+v", st)
	}
}

// TestIMEPreeditPreservedAcrossBusyCommit checks that committing one syllable
// and starting the next composition while the host is busy keeps the new
// preedit anchored after the committed text once the host unlocks.
func TestIMEPreeditPreservedAcrossBusyCommit(t *testing.T) {
	s := newIMESession(t, "abc\n")
	// Lock the host via a command, then queue a commit and start a new preedit.
	s.term.Command("!true")
	s.term.IMECommit(0, 0, "한")
	s.term.SetPreedit("그", 1, 1)
	s.settle()

	st := s.term.IMEState()
	if !st.Composing || st.Text != "한그abc\n" || st.Comp0 != 1 || st.Comp1 != 2 || st.Sel0 != 2 || st.Sel1 != 2 {
		t.Fatalf("after queued commit + preedit: got %+v, want Composing=true Text=%q Comp=[1,2] Sel=[2,2]", st, "한그abc\n")
	}

	// Same check when the queued commit also deletes a rune before the cursor.
	s.term.Command("!true")
	s.term.IMECommit(1, 0, "글")
	s.term.SetPreedit("자", 1, 1)
	s.settle()

	st = s.term.IMEState()
	if !st.Composing || st.Text != "글자abc\n" || st.Comp0 != 1 || st.Comp1 != 2 || st.Sel0 != 2 || st.Sel1 != 2 {
		t.Fatalf("after queued delBefore commit + preedit: got %+v, want Composing=true Text=%q Comp=[1,2] Sel=[2,2]", st, "글자abc\n")
	}
}

func TestIMEEmptyPreeditModeAndCRLF(t *testing.T) {
	s := newIMESession(t, "end\n")

	// Empty SetPreedit must clear composing state.
	s.term.SetPreedit("ab", 2, 2)
	if !s.term.IMEState().Composing {
		t.Fatal("expected Composing=true")
	}
	s.term.SetPreedit("", 0, 0)
	if s.term.IMEState().Composing {
		t.Error("SetPreedit(\"\", 0, 0) left Composing=true")
	}

	// IMECommit normalizes CRLF to a single LF.
	s.term.IMECommit(0, 0, "x\r\ny")
	s.settle()
	if got := s.term.IMEState().Text; got != "x\nyend\n" {
		t.Errorf("after CRLF IMECommit: Text = %q, want %q", got, "x\nyend\n")
	}

	// While in keyboard sweep mode, SetPreedit is cleared and IMECommit
	// routes to the mode instead of inserting into the buffer.
	s.term.Key(keys.Key{Name: "F3"})
	s.term.Key(keys.Key{Name: "Home"})
	s.term.Key(keys.Key{Name: "Down"})
	s.term.Key(keys.Key{Name: "Down"})
	s.term.Key(keys.Key{Name: "Return"}) // resize -> pick
	s.term.Key(keys.Key{Name: "Return"}) // pick -> sweep
	if s.term.Scene().Cursor != term.CursorSweep {
		t.Fatalf("cursor = %v, want CursorSweep", s.term.Scene().Cursor)
	}
	s.term.SetPreedit("z", 1, 1)
	if s.term.IMEState().Composing {
		t.Error("SetPreedit during sweep mode set Composing=true")
	}
	s.term.IMECommit(0, 0, "f") // full-screen preset
	if s.term.Scene().Sweep == nil || *s.term.Scene().Sweep != image.Rect(0, 0, 40, 12) {
		t.Errorf("IMECommit(\"f\") in sweep mode: Sweep = %v, want (0,0)-(40,12)", s.term.Scene().Sweep)
	}
	s.term.Key(keys.Key{Name: "Escape"})
	s.settle()
	if got := s.term.IMEState().Text; got != "x\nyend\n" {
		t.Errorf("IMECommit in sweep mode modified buffer: %q", got)
	}
}
