package term_test

import (
	"fmt"
	"image"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/term"
)

type menuSession struct {
	t    *testing.T
	link *link.Link
	term *term.Term
	done chan string
	msec uint32
}

func newMenuSession(t *testing.T, size image.Point, files []string) *menuSession {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	for _, name := range files {
		if err := os.WriteFile(name, []byte("hello world\n"), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	s := &menuSession{
		t:    t,
		link: link.New(nil),
		done: make(chan string, 1),
		msec: 1000,
	}
	m := &tableMeasurer{def: 8, height: 16, scale: 1}
	s.term = term.New(term.Config{
		Measurer: m,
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

func (s *menuSession) settle() {
	s.t.Helper()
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

func (s *menuSession) mouse(pt image.Point, buttons int) {
	s.msec += 10
	s.term.Mouse(pt, buttons, 0, s.msec)
	s.settle()
}

// selectedMenuItem returns the selected item's index and text, or (-1, "") if
// no item is highlighted.
func selectedMenuItem(t *testing.T, m *term.Menu) (int, string) {
	t.Helper()
	if m == nil {
		t.Fatal("expected a menu on screen")
	}
	for i, it := range m.Items {
		if it.Selected {
			return i, it.Text
		}
	}
	return -1, ""
}

func TestShiftedMenuPixels(t *testing.T) {
	// With def=8, height=16, PixelMetrics(1) gives MenuMargin=4,
	// MenuSpacing=2, ih=18, LineHeight/2=8.  Button 3 has 7 items: new,
	// zerox, resize, close, write, ~~sam~~, and f.txt (total height
	// 7*18 + 8 = 134).  Initially lasthit3 is 5 (~~sam~~).
	s := newMenuSession(t, image.Pt(400, 300), []string{"f.txt"})

	// 1. Small vertical shift (3px up) that leaves ~~sam~~ under the
	// pointer: unshifted Max.Y at y=271 is 271 + (7*18+4) - (5*18+8) = 303
	// (3px past 300), so d.Y = -3; ~~sam~~ spans [260, 278) and still
	// contains y=271.
	s.mouse(image.Pt(200, 271), keys.B3)
	sc := s.term.Scene()
	if sc.Menu.R.Max.Y != 300 {
		t.Fatalf("small shift: menu Max.Y = %d, want 300", sc.Menu.R.Max.Y)
	}
	if i, text := selectedMenuItem(t, sc.Menu); i != 5 {
		t.Errorf("small shift keeping lasthit under pointer: selected %d (%q), want 5 (~~sam~~)", i, text)
	}
	// Cancel by dragging off the menu.
	s.mouse(image.Pt(10, 271), keys.B3)
	s.mouse(image.Pt(10, 271), 0)

	// 2. Larger vertical shift moving ~~sam~~ above the pointer: at y=280,
	// ~~sam~~ still spans [260, 278) while f.txt spans [278, 296).  Nothing
	// should start selected.
	origin := image.Pt(200, 280)
	s.mouse(origin, keys.B3)
	if i, text := selectedMenuItem(t, s.term.Scene().Menu); i != -1 {
		t.Errorf("shifted menu at %v: selected %d (%q), want -1", origin, i, text)
	}
	// Duplicate events at the exact same integer point (as from subpixel
	// motion in Gio) and another button press at the same point must not
	// select the item under origin.
	s.mouse(origin, keys.B3)
	if i, text := selectedMenuItem(t, s.term.Scene().Menu); i != -1 {
		t.Errorf("duplicate event at origin: selected %d (%q), want -1", i, text)
	}
	s.mouse(origin, keys.B3|keys.B1)
	if i, text := selectedMenuItem(t, s.term.Scene().Menu); i != -1 {
		t.Errorf("extra button at origin: selected %d (%q), want -1", i, text)
	}
	// Releasing without moving cancels the menu and preserves lasthit3.
	s.mouse(origin, 0)
	if s.term.Scene().Cursor != term.CursorArrow {
		t.Errorf("releasing shifted menu changed cursor to %v, want arrow", s.term.Scene().Cursor)
	}

	// Confirm lasthit3 is still ~~sam~~ by opening in the middle.
	s.mouse(image.Pt(200, 150), keys.B3)
	if i, text := selectedMenuItem(t, s.term.Scene().Menu); i != 5 {
		t.Errorf("after canceled shifted menu: selected %d (%q), want 5 (~~sam~~)", i, text)
	}
	// Pick "new" (item 0) so lasthit3 becomes 0, then cancel the sweep.
	newAt := s.term.Scene().Menu.Items[0].At
	s.mouse(newAt, keys.B3)
	s.mouse(newAt, 0)
	if s.term.Scene().Cursor != term.CursorSweep {
		t.Fatalf("choosing new: cursor = %v, want sweep", s.term.Scene().Cursor)
	}
	s.mouse(image.Pt(200, 150), keys.B1)
	s.mouse(image.Pt(200, 150), 0)

	// 3. Even when lasthit3 is 0 ("new"), clicking at y=0 places the
	// pointer in the top margin ([0, 4)) above item 0 ([4, 22)), so nothing
	// starts selected.
	s.mouse(image.Pt(200, 0), keys.B3)
	if i, text := selectedMenuItem(t, s.term.Scene().Menu); i != -1 {
		t.Errorf("top-margin click (y=0, lasthit=0): selected %d (%q), want -1", i, text)
	}
	// Moving into item 0 selects it, and moving back to (200, 0) unselects
	// it again.
	s.mouse(image.Pt(200, 5), keys.B3)
	if i, text := selectedMenuItem(t, s.term.Scene().Menu); i != 0 {
		t.Errorf("after moving into item 0: selected %d (%q), want 0", i, text)
	}
	s.mouse(image.Pt(200, 0), keys.B3)
	if i, text := selectedMenuItem(t, s.term.Scene().Menu); i != -1 {
		t.Errorf("after moving back to top margin: selected %d (%q), want -1", i, text)
	}
	s.mouse(image.Pt(200, 0), 0)

	// 4. Horizontal shift on a non-scrolling menu (near left edge, d.Y=0)
	// leaves lasthit3 ("new") under the pointer, so it stays highlighted.
	// Use x=25 to stay right of f.txt's scrollbar while still clamping Min.X to 0.
	s.mouse(image.Pt(25, 100), keys.B3)
	sc = s.term.Scene()
	if sc.Menu.R.Min.X != 0 {
		t.Fatalf("left-edge shift: menu Min.X = %d, want 0", sc.Menu.R.Min.X)
	}
	if i, text := selectedMenuItem(t, sc.Menu); i != 0 {
		t.Errorf("horizontal shift keeping lasthit under pointer: selected %d (%q), want 0", i, text)
	}
	s.mouse(image.Pt(300, 100), keys.B3)
	s.mouse(image.Pt(300, 100), 0)

	// 5. Moving 1px on a shifted menu selects the item under the pointer,
	// and moving back to origin continues selecting normally.
	s.mouse(origin, keys.B3)
	if i, text := selectedMenuItem(t, s.term.Scene().Menu); i != -1 {
		t.Fatalf("shifted menu (lasthit=0) at %v: selected %d (%q), want -1", origin, i, text)
	}
	s.mouse(origin.Add(image.Pt(1, 0)), keys.B3)
	wantIdx, _ := selectedMenuItem(t, s.term.Scene().Menu)
	if wantIdx != 6 {
		t.Errorf("after 1px move at %v: selected %d, want 6 (f.txt)", origin, wantIdx)
	}
	s.mouse(origin, keys.B3)
	if i, text := selectedMenuItem(t, s.term.Scene().Menu); i != 6 {
		t.Errorf("after moving back to origin: selected %d (%q), want 6", i, text)
	}
	s.mouse(image.Pt(10, 280), keys.B3)
	s.mouse(image.Pt(10, 280), 0)
}

func TestShiftedScrollingMenuScrollbar(t *testing.T) {
	// Enough files to trigger a scrolling button 3 menu (> 25 items total).
	// Close the auto-opened first file so x=8 is open canvas rather than a
	// file window's scrollbar.
	files := make([]string, 26)
	for i := range files {
		files[i] = fmt.Sprintf("f%02d.txt", i+1)
	}
	s := newMenuSession(t, image.Pt(400, 600), files)
	s.term.Command("D f01.txt")
	s.settle()

	// Clicking near the left edge (x=8) shifts the scrolling menu right so
	// its scroll bar ([2, 16)) lands under the pointer rather than item
	// text ([22, ...)).  No item should start selected, and a duplicate
	// event at the same point must not scroll the menu.
	origin := image.Pt(8, 300)
	s.mouse(origin, keys.B3)
	sc := s.term.Scene()
	if sc.Menu == nil || sc.Menu.Scroll.Empty() {
		t.Fatalf("expected scrolling menu, got %+v", sc.Menu)
	}
	if !origin.In(sc.Menu.Scroll) {
		t.Fatalf("origin %v is not inside menu scrollbar %v", origin, sc.Menu.Scroll)
	}
	if i, text := selectedMenuItem(t, sc.Menu); i != -1 {
		t.Errorf("scrolling menu with pointer in scrollbar: selected %d (%q), want -1", i, text)
	}
	firstBefore := sc.Menu.Items[0].Text

	// Duplicate event at origin must not jump the scroll position.
	s.mouse(origin, keys.B3)
	sc = s.term.Scene()
	if got := sc.Menu.Items[0].Text; got != firstBefore {
		t.Errorf("duplicate event in scrollbar scrolled from %q to %q", firstBefore, got)
	}
	if i, text := selectedMenuItem(t, sc.Menu); i != -1 {
		t.Errorf("duplicate event in scrollbar: selected %d (%q), want -1", i, text)
	}

	// Moving down inside the scroll bar scrolls the menu.
	barBottom := image.Pt(origin.X, sc.Menu.Scroll.Max.Y-2)
	s.mouse(barBottom, keys.B3)
	sc = s.term.Scene()
	if got := sc.Menu.Items[0].Text; got == firstBefore {
		t.Errorf("moving to bottom of scrollbar did not scroll (still starts at %q)", got)
	}
	s.mouse(barBottom, 0)
}

// TestUnboundWindowInput checks that clicking, typing, or double-clicking in a
// newly swept window before the host's Hbindname arrives does not panic in
// whichtext or permanently lock the window.
func TestUnboundWindowInput(t *testing.T) {
	t.Run("click and type in new window before Hbindname", func(t *testing.T) {
		s := newMenuSession(t, image.Pt(400, 300), nil)

		// Open button 3 menu and pick "new" (item 0).
		s.mouse(image.Pt(200, 150), keys.B3)
		newAt := s.term.Scene().Menu.Items[0].At
		s.mouse(newAt, keys.B3)
		s.mouse(newAt, 0)

		// Sweep the new window without settling host responses yet,
		// simulating input arriving before Hbindname comes back.
		s.msec += 10
		s.term.Mouse(image.Pt(20, 80), keys.B3, 0, s.msec)
		s.msec += 10
		s.term.Mouse(image.Pt(380, 280), keys.B3, 0, s.msec)
		s.msec += 10
		s.term.Mouse(image.Pt(380, 280), 0, 0, s.msec)

		// Click and type in the still-unbound window.
		s.msec += 10
		s.term.Mouse(image.Pt(100, 150), keys.B1, 0, s.msec)
		s.msec += 10
		s.term.Mouse(image.Pt(100, 150), 0, 0, s.msec)
		s.term.Type("hello")
		s.settle()

		// Once bound, the window must accept typing normally.
		s.term.Type(" world")
		s.settle()
		if s.term.Busy() {
			t.Fatal("terminal remained busy after binding new window")
		}
		var fileText string
		for _, w := range s.term.Scene().Windows {
			if !w.Command && len(w.Lines) > 0 {
				fileText = string(w.Lines[0].Runes)
			}
		}
		if fileText != "hello world" {
			t.Errorf("new window text = %q, want %q", fileText, "hello world")
		}
	})

	t.Run("double click in command window before initial Hbindname", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		lnk := link.New(nil)
		done := make(chan string, 1)
		tm := term.New(term.Config{
			Measurer: &tableMeasurer{def: 8, height: 16, scale: 1},
			Metrics:  term.PixelMetrics(1),
			Screen:   image.Rect(0, 0, 400, 300),
			Send:     lnk.Send,
		})
		go func() {
			status := core.Run(core.Config{}, lnk.Host(), lnk.Host(), os.Stderr)
			lnk.Done()
			done <- status
		}()
		t.Cleanup(func() {
			lnk.Close()
			<-done
		})

		// Double-click in the command window before receiving any host
		// bytes (so cmd.tag is still Untagged).
		pt := image.Pt(40, 20)
		tm.Mouse(pt, keys.B1, 0, 1000)
		tm.Mouse(pt, 0, 0, 1010)
		tm.Mouse(pt, keys.B1, 0, 1050)
		tm.Mouse(pt, 0, 0, 1060)

		// Now drain host responses and verify typing in cmd works.
		settle := func() {
			for {
				lnk.WaitIdle()
				data := lnk.Recv()
				if len(data) == 0 {
					break
				}
				tm.HostData(data)
			}
		}
		settle()
		tm.Type("ok")
		settle()
		if tm.Busy() {
			t.Fatal("command window permanently locked after early double-click")
		}
		if len(tm.Scene().Windows) == 0 || len(tm.Scene().Windows[0].Lines) == 0 ||
			string(tm.Scene().Windows[0].Lines[0].Runes) != "ok" {
			t.Fatalf("command window did not accept typing after startup")
		}
	})
}

// TestMenuWriteCommandWindow checks that choosing "write" from the button 3
// menu and picking the command window does not write a literal "~~sam~~" file
// to disk.
func TestMenuWriteCommandWindow(t *testing.T) {
	s := newMenuSession(t, image.Pt(400, 300), nil)

	// Open button 3 menu and pick "write" (item 4).
	s.mouse(image.Pt(200, 150), keys.B3)
	writeAt := s.term.Scene().Menu.Items[4].At
	s.mouse(writeAt, keys.B3)
	s.mouse(writeAt, 0)

	// Pick the command window at the top of the screen.
	cmdPt := s.term.Scene().Windows[0].Text.Min.Add(image.Pt(4, 4))
	s.mouse(cmdPt, keys.B3)
	s.mouse(cmdPt, 0)

	if _, err := os.Stat("~~sam~~"); err == nil {
		t.Fatal("button 3 write on command window created ~~sam~~ on disk")
	}
}

// TestLoadSessionClearsMenu2Search checks that loading a session saved with no
// search pattern removes the /pattern entry from the button 2 menu.
func TestLoadSessionClearsMenu2Search(t *testing.T) {
	s := newMenuSession(t, image.Pt(400, 300), []string{"f.txt"})
	s.term.Command("B f.txt")
	s.settle()
	s.term.Command("S init.sess")
	s.settle()
	s.term.Command("/hello/")
	s.settle()

	hasSearchItem := func() (string, bool) {
		// Focus f.txt first so button 2 opens the file editing menu.
		s.mouse(image.Pt(200, 150), keys.B1)
		s.mouse(image.Pt(200, 150), 0)
		s.mouse(image.Pt(200, 150), keys.B2)
		mn := s.term.Scene().Menu
		if mn == nil {
			t.Fatal("button 2 did not open menu 2")
		}
		var found string
		var ok bool
		for _, it := range mn.Items {
			if strings.HasPrefix(it.Text, "/") {
				found = it.Text
				ok = true
			}
		}
		s.mouse(image.Pt(10, 290), keys.B2)
		s.mouse(image.Pt(10, 290), 0)
		return found, ok
	}

	if got, ok := hasSearchItem(); !ok || got != "/hello" {
		t.Fatalf("after /hello/: button 2 search item = (%q, %v), want (\"/hello\", true)", got, ok)
	}

	s.term.Command("L init.sess")
	s.settle()

	if got, ok := hasSearchItem(); ok {
		t.Fatalf("after L init.sess: button 2 still has search item %q", got)
	}
}

func TestSweepPresetsFAndMAndResizeFromZero(t *testing.T) {
	s := newMenuSession(t, image.Pt(400, 300), []string{"f.txt"})

	// f.txt starts open and focused: enter keyboard sweep via F3 -> resize -> Return.
	s.term.Key(keys.Key{Name: "F3"})
	s.term.Key(keys.Key{Name: "Home"})
	s.term.Key(keys.Key{Name: "Down"})
	s.term.Key(keys.Key{Name: "Down"})
	s.term.Key(keys.Key{Name: "Return"})
	s.term.Key(keys.Key{Name: "Return"})
	if s.term.Scene().Cursor != term.CursorSweep {
		t.Fatalf("cursor = %v, want CursorSweep", s.term.Scene().Cursor)
	}
	// 'f' snaps to full screen (starting at Y=0).
	s.term.Key(keys.Key{Name: "F"})
	sw := s.term.Scene().Sweep
	if sw == nil || *sw != image.Rect(0, 0, 400, 300) {
		t.Errorf("preset 'f' = %v, want (0,0)-(400,300)", sw)
	}
	// 'm' snaps to main area below command window (Min.Y > 0).
	s.term.Key(keys.Key{Name: "M"})
	sw = s.term.Scene().Sweep
	if sw == nil || sw.Min.Y == 0 || sw.Max.Y != 300 {
		t.Errorf("preset 'm' = %v, want main area below command window", sw)
	}
	s.term.Key(keys.Key{Name: "Escape"})

	// Resizing to 0x0 and back must restore non-empty window rectangles.
	s.term.Resize(image.Rect(0, 0, 0, 0))
	s.term.Resize(image.Rect(0, 0, 500, 350))
	s.settle()
	for _, w := range s.term.Scene().Windows {
		if w.R.Empty() {
			t.Errorf("window had empty rect after 0x0 -> 500x350 resize: %+v", w)
		}
	}
}
