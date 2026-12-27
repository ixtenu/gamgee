//go:build !nogui

package gui

import (
	"image"
	"os"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"golang.org/x/image/math/fixed"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/term"
)

func openTestFile(t *testing.T, s *session, name string) {
	t.Helper()
	s.term.Command("b " + name)
	s.settle()
	for _, w := range s.term.Scene().Windows {
		if !w.Command {
			s.mouse(w.Text.Min.X, w.Text.Min.Y, keys.B1)
			s.mouse(w.Text.Min.X, w.Text.Min.Y, 0)
			return
		}
	}
	t.Fatalf("no window opened for %s", name)
}

func newIMETestUI(t *testing.T, content string) (*ui, *session, *input.Router) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
	shaper := NewShaper(false, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))
	size := image.Pt(640, 400)
	s := newSession(t, f, size, "f.txt")
	openTestFile(t, s, "f.txt")
	u := &ui{
		term: s.term,
		font: f,
		size: size,
	}
	var r input.Router
	// Run two frames so the router gives focus to u and enables text input.
	for range 2 {
		runIMETestFrame(u, &r)
	}
	return u, s, &r
}

func runIMETestFrame(u *ui, r *input.Router) {
	var ops op.Ops
	gtx := layout.Context{
		Ops:    &ops,
		Source: r.Source(),
	}
	u.input(gtx)
	if !gtx.Focused(u) {
		gtx.Execute(key.FocusCmd{Tag: u})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
		gtx.Execute(op.InvalidateCmd{})
	}
	scene := u.term.Scene()
	if gtx.Focused(u) {
		caret, comp := u.imeGeometry(scene)
		u.ime.sync(gtx, u, u.term, caret, comp)
	}
	area := clip.Rect(image.Rectangle{Max: u.size}).Push(gtx.Ops)
	event.Op(gtx.Ops, u)
	area.Pop()
	r.Frame(gtx.Ops)
}

func TestIMEFocusEnablesTextInput(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("hello\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	shaper := NewShaper(false, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))
	size := image.Pt(640, 400)
	s := newSession(t, f, size, "f.txt")
	openTestFile(t, s, "f.txt")
	u := &ui{term: s.term, font: f, size: size}
	var r input.Router

	runIMETestFrame(u, &r)
	if got := r.TextInputState(); got != input.TextInputOpen {
		t.Fatalf("after first frame: TextInputState = %v, want TextInputOpen", got)
	}
	runIMETestFrame(u, &r)
	if got := r.TextInputState(); got != input.TextInputOpen {
		t.Fatalf("after FocusEvent: TextInputState = %v, want TextInputOpen", got)
	}
	es := r.EditorState()
	if es.Snippet.Text != "hello\n" || es.Selection.Range != (key.Range{Start: 0, End: 0}) {
		t.Fatalf("initial EditorState: snippet=%+v sel=%+v", es.Snippet, es.Selection.Range)
	}
	if es.Selection.Caret.Pos.Y <= 0 || es.Selection.Caret.Ascent <= 0 {
		t.Errorf("caret geometry not populated: %+v", es.Selection.Caret)
	}
}

func TestIMEWaylandSequence(t *testing.T) {
	u, s, r := newIMETestUI(t, "abc\n")

	// Move cursor to offset 3 ("abc|").
	for range 3 {
		u.term.Key(keys.Key{Name: "Right"})
	}
	s.settle()
	runIMETestFrame(u, r)

	// Step 1: preedit "ｎ".
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 3, End: 3}, Text: "ｎ"},
		key.SnippetEvent{Start: 0, End: 5},
		key.CompositionEvent{Start: 3, End: 4},
		key.SelectionEvent{Start: 4, End: 4},
	)
	runIMETestFrame(u, r)
	if es := r.EditorState(); es.Snippet.Text != "abcｎ\n" || es.Selection.Range != (key.Range{Start: 4, End: 4}) {
		t.Fatalf("after preedit 1: snippet=%+v sel=%+v", es.Snippet, es.Selection.Range)
	}

	// Step 2: Wayland clears old preedit and sets "日本語" with clause "日本" (0..2).
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 3, End: 4}, Text: ""},
		key.SnippetEvent{Start: 0, End: 4},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 3, End: 3},
		key.EditEvent{Range: key.Range{Start: 3, End: 3}, Text: "日本語"},
		key.SnippetEvent{Start: 0, End: 7},
		key.CompositionEvent{Start: 3, End: 6},
		key.SelectionEvent{Start: 3, End: 5},
	)
	runIMETestFrame(u, r)
	st := u.term.IMEState()
	if !st.Composing || st.Comp0 != 3 || st.Comp1 != 6 || st.Sel0 != 3 || st.Sel1 != 5 || st.Text != "abc日本語\n" {
		t.Fatalf("after clause convert: got %+v", st)
	}

	// Step 3: partial commit "日本" with continuing preedit "ご" in one batch.
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 3, End: 6}, Text: ""},
		key.SnippetEvent{Start: 0, End: 4},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 3, End: 3},
		key.EditEvent{Range: key.Range{Start: 3, End: 3}, Text: "日本"},
		key.SnippetEvent{Start: 0, End: 6},
		key.SelectionEvent{Start: 5, End: 5},
		key.EditEvent{Range: key.Range{Start: 5, End: 5}, Text: "ご"},
		key.SnippetEvent{Start: 0, End: 7},
		key.CompositionEvent{Start: 5, End: 6},
		key.SelectionEvent{Start: 6, End: 6},
	)
	runIMETestFrame(u, r)
	s.settle()
	st = u.term.IMEState()
	if !st.Composing || st.Comp0 != 5 || st.Comp1 != 6 || st.Sel0 != 6 || st.Sel1 != 6 || st.Text != "abc日本ご\n" {
		t.Fatalf("after partial commit: got %+v", st)
	}

	// Step 4: final commit "語".
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 5, End: 6}, Text: ""},
		key.SnippetEvent{Start: 0, End: 6},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 5, End: 5},
		key.EditEvent{Range: key.Range{Start: 5, End: 5}, Text: "語"},
		key.SnippetEvent{Start: 0, End: 7},
		key.SelectionEvent{Start: 6, End: 6},
	)
	runIMETestFrame(u, r)
	s.settle()
	st = u.term.IMEState()
	if st.Composing || st.Sel0 != 6 || st.Sel1 != 6 || st.Text != "abc日本語\n" {
		t.Fatalf("after final commit: got %+v", st)
	}
}

func TestIMEExternalCancelEcho(t *testing.T) {
	u, s, r := newIMETestUI(t, "hello world\n")
	for range 5 {
		u.term.Key(keys.Key{Name: "Right"})
	}
	s.settle()
	runIMETestFrame(u, r)

	// Start preedit "にほん" at offset 5.
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 5, End: 5}, Text: "にほん"},
		key.SnippetEvent{Start: 0, End: 15},
		key.CompositionEvent{Start: 5, End: 8},
		key.SelectionEvent{Start: 8, End: 8},
	)
	runIMETestFrame(u, r)

	// User moves cursor to start of line via a bound key, clearing preedit externally.
	r.Queue(key.Event{Name: key.NameHome, State: key.Press})
	runIMETestFrame(u, r)
	s.settle()
	if !u.ime.cancelPending || u.ime.cancelling != (key.Range{Start: 5, End: 8}) {
		t.Fatalf("expected cancelPending={5,8}, got pending=%v range=%+v", u.ime.cancelPending, u.ime.cancelling)
	}

	// Gio echoes clearPreedit for [5, 8), followed by an XKB key 'X' at Gio's bounced offset 5.
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 5, End: 8}, Text: ""},
		key.SnippetEvent{Start: 0, End: 12},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 5, End: 5},
		key.Event{Name: "X", State: key.Press},
		key.EditEvent{Range: key.Range{Start: 5, End: 5}, Text: "x"},
		key.SnippetEvent{Start: 0, End: 13},
		key.SelectionEvent{Start: 6, End: 6},
	)
	runIMETestFrame(u, r)
	s.settle()

	// Real file text at [5, 8) (" wo") must be untouched, and 'x' must land at cursor 0.
	st := u.term.IMEState()
	if st.Composing || st.Sel0 != 1 || st.Sel1 != 1 || st.Text != "xhello world\n" {
		t.Fatalf("after cancel echo + key: got %+v", st)
	}
}

func TestIMEIBusSequence(t *testing.T) {
	u, s, r := newIMETestUI(t, "hi\n")
	for range 2 {
		u.term.Key(keys.Key{Name: "Right"})
	}
	s.settle()
	runIMETestFrame(u, r)

	// IBus preedit "ｎ".
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 2, End: 2}, Text: "ｎ"},
		key.SnippetEvent{Start: 0, End: 4},
		key.CompositionEvent{Start: 2, End: 3},
		key.SelectionEvent{Start: 3, End: 3},
	)
	runIMETestFrame(u, r)

	// IBus replaces preedit directly without an intermediate clear EditEvent.
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 2, End: 3}, Text: "に"},
		key.SnippetEvent{Start: 0, End: 4},
		key.CompositionEvent{Start: 2, End: 3},
		key.SelectionEvent{Start: 3, End: 3},
	)
	runIMETestFrame(u, r)
	st := u.term.IMEState()
	if !st.Composing || st.Text != "hiに\n" {
		t.Fatalf("after IBus preedit update: got %+v", st)
	}

	// IBus commits directly by replacing preedit and clearing composition.
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 2, End: 3}, Text: "二"},
		key.SnippetEvent{Start: 0, End: 4},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 3, End: 3},
	)
	runIMETestFrame(u, r)
	s.settle()
	st = u.term.IMEState()
	if st.Composing || st.Sel0 != 3 || st.Sel1 != 3 || st.Text != "hi二\n" {
		t.Fatalf("after IBus commit: got %+v", st)
	}
}

func TestIMEDeleteSurroundingAndSuppress(t *testing.T) {
	u, s, r := newIMETestUI(t, "hello\n")
	for range 5 {
		u.term.Key(keys.Key{Name: "Right"})
	}
	s.settle()
	runIMETestFrame(u, r)

	// Wayland delete_surrounding_text(before=2, after=0) + commit_string("p!").
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 3, End: 5}, Text: ""},
		key.SnippetEvent{Start: 0, End: 4},
		key.SelectionEvent{Start: 3, End: 3},
		key.EditEvent{Range: key.Range{Start: 3, End: 3}, Text: "p!"},
		key.SnippetEvent{Start: 0, End: 6},
		key.SelectionEvent{Start: 5, End: 5},
	)
	runIMETestFrame(u, r)
	s.settle()
	if st := u.term.IMEState(); st.Text != "help!\n" || st.Sel0 != 5 || st.Sel1 != 5 {
		t.Fatalf("after surrounding delete+commit: got %+v", st)
	}

	// Suppressed EditEvent (from a bound key) must not insert text.
	u.suppressText = true
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 5, End: 5}, Text: " "},
		key.SnippetEvent{Start: 0, End: 7},
		key.SelectionEvent{Start: 6, End: 6},
	)
	runIMETestFrame(u, r)
	s.settle()
	if st := u.term.IMEState(); st.Text != "help!\n" || st.Sel0 != 5 || st.Sel1 != 5 {
		t.Fatalf("after suppressed edit: got %+v", st)
	}
	if es := r.EditorState(); es.Snippet.Text != "help!\n" || es.Selection.Range != (key.Range{Start: 5, End: 5}) {
		t.Fatalf("router not resynced after suppress: snippet=%+v sel=%+v", es.Snippet, es.Selection.Range)
	}
}

func TestPointerMoveFocusFollowsMouse(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("f.txt", []byte("hello\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	shaper := NewShaper(false, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))
	size := image.Pt(640, 400)
	s := &session{t: t, link: link.New(nil), done: make(chan string, 1), msec: 1000}
	s.term = term.New(term.Config{
		Measurer:          f,
		Metrics:           term.PixelMetrics(1),
		Screen:            image.Rectangle{Max: size},
		Send:              s.link.Send,
		FocusFollowsMouse: true,
	})
	go func() {
		status := core.Run(core.Config{Files: []string{"f.txt"}}, s.link.Host(), s.link.Host(), os.Stderr)
		s.link.Done()
		s.done <- status
	}()
	t.Cleanup(func() {
		s.link.Close()
		<-s.done
	})
	s.settle()
	s.term.Command("b f.txt")
	s.settle()

	u := &ui{term: s.term, font: f, size: size}
	var r input.Router
	for range 2 {
		runIMETestFrame(u, &r)
	}

	var cmdWin, fileWin term.Window
	for _, w := range s.term.Scene().Windows {
		if w.Command {
			cmdWin = w
		} else {
			fileWin = w
		}
	}

	// Move pointer over f.txt via Gio's router: f.txt becomes current and
	// IME snippet switches to it.
	r.Queue(pointer.Event{
		Kind:     pointer.Move,
		Source:   pointer.Mouse,
		Position: f32.Pt(float32(fileWin.Text.Min.X+5), float32(fileWin.Text.Min.Y+5)),
	})
	runIMETestFrame(u, &r)
	if es := r.EditorState(); es.Snippet.Text != "hello\n" {
		t.Fatalf("after hovering f.txt: snippet = %q, want %q", es.Snippet.Text, "hello\n")
	}

	// Start preedit in f.txt, then move pointer into the command window:
	// composition must be canceled and focus must move to the command window.
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "にほん"},
		key.SnippetEvent{Start: 0, End: 9},
		key.CompositionEvent{Start: 0, End: 3},
		key.SelectionEvent{Start: 3, End: 3},
	)
	runIMETestFrame(u, &r)
	r.Queue(pointer.Event{
		Kind:     pointer.Move,
		Source:   pointer.Mouse,
		Position: f32.Pt(float32(cmdWin.Text.Min.X+5), float32(cmdWin.Text.Min.Y+5)),
	})
	runIMETestFrame(u, &r)
	if !u.ime.cancelPending {
		t.Fatal("hovering into command window did not cancel Gio IME composition")
	}
	if st := u.term.IMEState(); st.Composing {
		t.Fatalf("expected preedit cleared after hover switch, got %+v", st)
	}
	for _, w := range s.term.Scene().Windows {
		if w.Current && !w.Command {
			t.Fatal("command window did not become current after pointer.Move")
		}
	}
}

// TestDarwinTextBeforeKey checks macOS event ordering, where Gio calls
// interpretKeyEvents (emitting EditEvent/CompositionEvent) before key.Event:
// bound Option+key, dead-key, and printable-key bindings must suppress the
// preceding text without dropping unbound Option text or normal typing before
// command keys, and ModCommand must not trigger unmodified bindings.
func TestDarwinTextBeforeKey(t *testing.T) {
	u, s, r := newIMETestUI(t, "hello\n")
	u.textBeforeKey = true

	kt := keys.Default()
	bind := func(spec string, cmd keys.Command) {
		k, err := keys.ParseKey(spec)
		if err != nil {
			t.Fatal(err)
		}
		kt.Bind(k, keys.Action{Command: cmd})
	}
	bind("A-r", keys.Eol)
	bind("A-e", keys.Bol)
	bind("Space", keys.CharRight)
	u.term.SetKeys(kt)

	// Bound Option+r: AppKit emits EditEvent("®") before key.Event(Alt+R).
	// It must run Eol without inserting "®".
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "®"},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 1, End: 1},
		key.Event{Name: "R", Modifiers: key.ModAlt, State: key.Press},
	)
	runIMETestFrame(u, r)
	s.settle()
	if st := u.term.IMEState(); st.Text != "hello\n" || st.Sel0 != 5 || st.Sel1 != 5 {
		t.Fatalf("after bound Option+r: got %+v, want text=%q sel=5", st, "hello\n")
	}

	// Bound dead key Option+e: AppKit emits EditEvent("´") + CompositionEvent
	// before key.Event(Alt+E).  It must discard preedit, run Bol, and leave
	// cancelPending set so sync cancels AppKit's marked text and swallows
	// Gio's resulting CompositionEvent(-1, -1).
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 5, End: 5}, Text: "´"},
		key.CompositionEvent{Start: 5, End: 6},
		key.SelectionEvent{Start: 6, End: 6},
		key.Event{Name: "E", Modifiers: key.ModAlt, State: key.Press},
	)
	runIMETestFrame(u, r)
	s.settle()
	if st := u.term.IMEState(); st.Composing || st.Text != "hello\n" || st.Sel0 != 0 || st.Sel1 != 0 {
		t.Fatalf("after bound dead-key Option+e: got %+v, want text=%q sel=0 not composing", st, "hello\n")
	}
	if !u.ime.cancelPending || u.ime.cancelling != (key.Range{Start: 5, End: 6}) {
		t.Fatalf("after bound dead-key Option+e: expected cancelPending={5,6}, got pending=%v range=%+v", u.ime.cancelPending, u.ime.cancelling)
	}
	r.Queue(key.CompositionEvent{Start: -1, End: -1})
	runIMETestFrame(u, r)
	if u.ime.cancelPending || u.ime.gioComposing {
		t.Fatalf("after CompositionEvent(-1,-1) cancel echo: cancelPending=%v gioComposing=%v", u.ime.cancelPending, u.ime.gioComposing)
	}

	// Bound printable key Space: EditEvent(" ") before key.Event(Space)
	// must run CharRight without inserting a space.
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: " "},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 1, End: 1},
		key.Event{Name: key.NameSpace, State: key.Press},
	)
	runIMETestFrame(u, r)
	s.settle()
	if st := u.term.IMEState(); st.Text != "hello\n" || st.Sel0 != 1 || st.Sel1 != 1 {
		t.Fatalf("after bound Space: got %+v, want text=%q sel=1", st, "hello\n")
	}

	// Unbound Option+3: EditEvent("£") before key.Event(Alt+3) must insert "£".
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 1, End: 1}, Text: "£"},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 2, End: 2},
		key.Event{Name: "3", Modifiers: key.ModAlt, State: key.Press},
	)
	runIMETestFrame(u, r)
	s.settle()
	if st := u.term.IMEState(); st.Text != "h£ello\n" || st.Sel0 != 2 || st.Sel1 != 2 {
		t.Fatalf("after unbound Option+3: got %+v, want text=%q sel=2", st, "h£ello\n")
	}

	// Fast typing 'x' followed by Backspace in one frame must commit 'x'
	// and then delete it rather than deleting '£'.
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 2, End: 2}, Text: "x"},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 3, End: 3},
		key.Event{Name: "X", State: key.Press},
		key.Event{Name: key.NameDeleteBackward, State: key.Press},
	)
	runIMETestFrame(u, r)
	s.settle()
	if st := u.term.IMEState(); st.Text != "h£ello\n" || st.Sel0 != 2 || st.Sel1 != 2 {
		t.Fatalf("after 'x'+Backspace: got %+v, want text=%q sel=2", st, "h£ello\n")
	}

	// ModCommand must not trigger unmodified bindings such as Backspace,
	// Return, or Space.
	r.Queue(
		key.Event{Name: key.NameDeleteBackward, Modifiers: key.ModCommand, State: key.Press},
		key.Event{Name: key.NameReturn, Modifiers: key.ModCommand, State: key.Press},
		key.Event{Name: key.NameSpace, Modifiers: key.ModCommand, State: key.Press},
	)
	runIMETestFrame(u, r)
	s.settle()
	if st := u.term.IMEState(); st.Text != "h£ello\n" || st.Sel0 != 2 || st.Sel1 != 2 {
		t.Fatalf("after ModCommand keys: got %+v, want unchanged", st)
	}
}

// TestIMEPreeditQueuedWhileBusy verifies that committing one syllable and
// starting the next in one event batch while the host is busy neither drops
// the preedit when kbdq drains nor pushes a mismatched pre-commit snippet to
// Gio during the busy frame.
func TestIMEPreeditQueuedWhileBusy(t *testing.T) {
	u, s, r := newIMETestUI(t, "abc\n")
	s.term.Command("!true")
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "한"},
		key.SelectionEvent{Start: 1, End: 1},
		key.EditEvent{Range: key.Range{Start: 1, End: 1}, Text: "그"},
		key.CompositionEvent{Start: 1, End: 2},
		key.SelectionEvent{Start: 2, End: 2},
	)
	runIMETestFrame(u, r)
	// During the busy frame, sync must not overwrite Gio's editor state with
	// the pre-commit snippet ("그abc\n").
	if es := r.EditorState(); es.Snippet.Text == "그abc\n" {
		t.Fatalf("sync pushed mismatched pre-commit snippet while busy: %+v", es)
	}
	s.settle()
	runIMETestFrame(u, r)
	st := u.term.IMEState()
	if !st.Composing || st.Text != "한그abc\n" || st.Comp0 != 1 || st.Comp1 != 2 || st.Sel0 != 2 || st.Sel1 != 2 {
		t.Fatalf("after host unlocks: got %+v, want Composing=true Text=%q Comp=[1,2] Sel=[2,2]", st, "한그abc\n")
	}
	if es := r.EditorState(); es.Snippet.Text != "한그abc\n" || es.Selection.Range != (key.Range{Start: 2, End: 2}) {
		t.Fatalf("Gio editor state after settle = %+v, want snippet %q sel [2,2]", es, "한그abc\n")
	}
}

// TestPointerCancel checks that Gio's pointer.Cancel (sent on focus loss) ends
// an active drag selection without getting stuck ticking, cancels a held mouse
// menu without executing its highlighted item, and does not move focus under
// focus-follows-mouse.
func TestPointerCancel(t *testing.T) {
	t.Run("drag selection ends cleanly", func(t *testing.T) {
		u, s, r := newIMETestUI(t, strings.Repeat("a line of text\n", 300))
		var x, y float32
		for _, w := range s.term.Scene().Windows {
			if !w.Command {
				x, y = float32(w.Text.Min.X+20), float32(w.Text.Min.Y+20)
			}
		}
		mouse := func(k pointer.Kind, b pointer.Buttons, py float32) {
			r.Queue(pointer.Event{Kind: k, Source: pointer.Mouse, Buttons: b, Position: f32.Pt(x, py)})
			runIMETestFrame(u, r)
			s.settle()
		}
		mouse(pointer.Move, 0, y)
		mouse(pointer.Press, pointer.ButtonPrimary, y)
		mouse(pointer.Move, pointer.ButtonPrimary, 900)
		if !u.term.Ticking() {
			t.Fatal("expected drag past bottom edge to start ticking")
		}
		// Gio emits Cancel + FocusEvent(false) on focus loss and drops the
		// later Release.
		r.Queue(pointer.Event{Kind: pointer.Cancel}, key.FocusEvent{Focus: false})
		runIMETestFrame(u, r)
		mouse(pointer.Release, 0, 900)
		if u.term.Ticking() {
			t.Fatal("still selecting/ticking after pointer.Cancel")
		}
		// Typing must not be held back after Cancel.
		u.term.Type("Z")
		s.settle()
		if !strings.Contains(u.term.IMEState().Text, "Z") {
			t.Errorf("typing was still blocked after pointer.Cancel")
		}
	})

	t.Run("mouse menu cancels without executing item", func(t *testing.T) {
		u, s, r := newIMETestUI(t, "hello world\n")
		// Select the whole line first so "cut" would delete text if fired.
		s.term.Command("1")
		s.settle()
		var x, y float32
		for _, w := range s.term.Scene().Windows {
			if !w.Command {
				x, y = float32(w.Text.Min.X+20), float32(w.Text.Min.Y+20)
			}
		}
		r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonTertiary, Position: f32.Pt(x, y)})
		runIMETestFrame(u, r)
		if u.term.Scene().Menu == nil {
			t.Fatal("expected button 2 menu to open")
		}
		r.Queue(pointer.Event{Kind: pointer.Cancel})
		runIMETestFrame(u, r)
		s.settle()
		if u.term.Scene().Menu != nil {
			t.Fatal("expected button 2 menu to close on pointer.Cancel")
		}
		if got := u.term.IMEState().Text; got != "hello world\n" {
			t.Errorf("canceling menu modified text: got %q, want %q", got, "hello world\n")
		}
	})
}

func TestIMESuppressSelectionDoesNotResurrectPreedit(t *testing.T) {
	u, s, r := newIMETestUI(t, "hello\n")

	kt := keys.Default()
	k, err := keys.ParseKey("Space")
	if err != nil {
		t.Fatal(err)
	}
	kt.Bind(k, keys.Action{Command: keys.CharRight})
	u.term.SetKeys(kt)

	// Start a preedit "あ".
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "あ"},
		key.CompositionEvent{Start: 0, End: 1},
		key.SelectionEvent{Start: 1, End: 1},
	)
	runIMETestFrame(u, r)
	if st := u.term.IMEState(); !st.Composing || st.Text != "あhello\n" {
		t.Fatalf("after starting preedit: got %+v", st)
	}

	// Press bound Space: u.key runs CharRight (which clears preedit) and
	// sets suppressText.  Gio's following EditEvent + SelectionEvent pair
	// must neither insert " " nor resurrect the cleared preedit.
	r.Queue(
		key.Event{Name: key.NameSpace, State: key.Press},
		key.EditEvent{Range: key.Range{Start: 1, End: 1}, Text: " "},
		key.SelectionEvent{Start: 2, End: 2},
	)
	runIMETestFrame(u, r)
	s.settle()
	if st := u.term.IMEState(); st.Composing || st.Text != "hello\n" || st.Sel0 != 1 || st.Sel1 != 1 {
		t.Fatalf("after bound Space during preedit: got %+v, want not composing text=%q sel=1", st, "hello\n")
	}
}

func TestWindowsAltGrBoundSuppressesText(t *testing.T) {
	u, s, r := newIMETestUI(t, "hello\n")
	u.windows = true

	kt := keys.Default()
	k, err := keys.ParseKey("C-A-q")
	if err != nil {
		t.Fatal(err)
	}
	kt.Bind(k, keys.Action{Command: keys.Eol})
	u.term.SetKeys(kt)

	// On Windows, AltGr+q arrives as Ctrl+Alt+Q followed by WM_CHAR "@".
	r.Queue(
		key.Event{Name: "Q", Modifiers: key.ModCtrl | key.ModAlt, State: key.Press},
		key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "@"},
		key.SelectionEvent{Start: 1, End: 1},
	)
	runIMETestFrame(u, r)
	s.settle()
	if st := u.term.IMEState(); st.Text != "hello\n" || st.Sel0 != 5 || st.Sel1 != 5 {
		t.Fatalf("after bound Windows AltGr+q: got %+v, want text=%q sel=5", st, "hello\n")
	}
}

func TestIMEStaleCancelPendingRecovery(t *testing.T) {
	u, s, r := newIMETestUI(t, "")

	// Start preedit in an empty file, then cancel externally via Escape so
	// sync sets cancelPending and nudges gioSel.
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "あ"},
		key.CompositionEvent{Start: 0, End: 1},
		key.SelectionEvent{Start: 1, End: 1},
	)
	runIMETestFrame(u, r)
	r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	runIMETestFrame(u, r)
	if !u.ime.cancelPending {
		t.Fatal("expected cancelPending after Escape during preedit")
	}

	// A SelectionEvent arriving while cancelPending is set must not call
	// SetPreedit.
	r.Queue(key.SelectionEvent{Start: 0, End: 0})
	runIMETestFrame(u, r)
	if st := u.term.IMEState(); st.Composing {
		t.Fatalf("SelectionEvent during cancelPending set preedit: %+v", st)
	}

	// If Gio never echoes clearPreedit and instead sends a new EditEvent,
	// imeState must abandon the stale cancelPending and commit normally.
	r.Queue(
		key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "x"},
		key.SelectionEvent{Start: 1, End: 1},
	)
	runIMETestFrame(u, r)
	s.settle()
	if u.ime.cancelPending || u.ime.gioComposing {
		t.Fatalf("stale cancelPending did not clear: cancelPending=%v gioComposing=%v", u.ime.cancelPending, u.ime.gioComposing)
	}
	if st := u.term.IMEState(); st.Composing || st.Text != "x" || st.Sel0 != 1 || st.Sel1 != 1 {
		t.Fatalf("after recovery edit: got %+v, want text=%q sel=1 not composing", st, "x")
	}
}
