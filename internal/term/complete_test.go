package term_test

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/term"
)

func newCompleteSession(t *testing.T, size image.Point, focusFollowsMouse bool, args ...string) *session {
	t.Helper()
	s := &session{
		t:                 t,
		size:              size,
		msec:              1000,
		future:            time.Now(),
		focusFollowsMouse: focusFollowsMouse,
	}
	s.start(args)
	t.Cleanup(s.stop)
	return s
}

func pressCtrlF(t *testing.T, s *session) {
	t.Helper()
	k, err := keys.ParseKey("C-f")
	if err != nil {
		t.Fatal(err)
	}
	s.term.Key(k)
	s.settle()
}

// TestCompletePopupTruncation checks that a large directory is packed into a
// multi-column grid capped to the screen and host limits, with a footer giving
// the exact number of omitted matches.
func TestCompletePopupTruncation(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	const n = 250
	for i := range n {
		name := fmt.Sprintf("item-%03d.txt", i)
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	s := newCompleteSession(t, image.Pt(50, 20), false)
	s.term.Type("B item-")
	s.settle()
	pressCtrlF(t, s)

	sc := s.term.Scene()
	if sc.Menu == nil {
		t.Fatal("expected completion popup, got nil")
	}
	if !sc.Menu.R.In(sc.Screen) {
		t.Errorf("popup rect %v outside screen %v", sc.Menu.R, sc.Screen)
	}
	if len(sc.Menu.Items) < 2 {
		t.Fatalf("expected items + footer, got %d items", len(sc.Menu.Items))
	}
	shown := len(sc.Menu.Items) - 1
	last := sc.Menu.Items[shown].Text
	wantFooter := fmt.Sprintf("… (%d more)", n-shown)
	if last != wantFooter {
		t.Errorf("footer = %q, want %q (shown=%d)", last, wantFooter, shown)
	}
	// Clicking the footer dismisses the popup without inserting anything,
	// and releasing button 1 does not start a selection behind it.
	footerPt := sc.Menu.Items[shown].At
	s.mouse(footerPt, keys.B1)
	if s.term.Scene().Menu != nil {
		t.Errorf("clicking footer did not dismiss popup")
	}
	s.mouse(footerPt, 0)
	if msg := s.term.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}
}

// TestCompletePopupLongName checks that an entry wider than the screen is
// truncated with "…" while clicking it still inserts the full untruncated
// suffix.
func TestCompletePopupLongName(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	longA := "long-" + strings.Repeat("a", 50) + "-1.txt"
	longB := "long-" + strings.Repeat("a", 50) + "-2.txt"
	// Make them diverge immediately after "long-" so C-f stalls on "long-".
	longA = "long-1-" + strings.Repeat("a", 50) + ".txt"
	longB = "long-2-" + strings.Repeat("b", 50) + ".txt"
	for _, name := range []string{longA, longB} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("ok\n"), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	s := newCompleteSession(t, image.Pt(30, 20), false)
	s.term.Type("B long-")
	s.settle()
	pressCtrlF(t, s)

	sc := s.term.Scene()
	if sc.Menu == nil || len(sc.Menu.Items) != 2 {
		t.Fatalf("expected 2 popup items, got %#v", sc.Menu)
	}
	if !sc.Menu.R.In(sc.Screen) {
		t.Errorf("popup rect %v outside screen %v", sc.Menu.R, sc.Screen)
	}
	if !strings.HasSuffix(sc.Menu.Items[0].Text, "…") {
		t.Errorf("expected truncated display text with ellipsis, got %q", sc.Menu.Items[0].Text)
	}
	// Click the second candidate and press Return to open the full name.
	pt := sc.Menu.Items[1].At
	s.mouse(pt, keys.B1)
	s.mouse(pt, 0)
	s.term.Type("\n")
	s.settle()
	found := false
	for _, f := range s.term.Files() {
		if f.Name == longB {
			found = true
		}
	}
	if !found {
		t.Errorf("expected %q to be opened, files = %#v", longB, s.term.Files())
	}
}

// TestCompletePopupFocusFollowsMouse checks that moving the pointer from the
// command window across a file window into the completion popup does not
// switch focus or dismiss the popup, and clicking a candidate still inserts
// into the command window.
func TestCompletePopupFocusFollowsMouse(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	for _, name := range []string{"alpha.txt", "alphabet.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("hi\n"), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	s := newCompleteSession(t, image.Pt(50, 20), true, "alpha.txt")
	// Open alpha.txt below the command window.
	s.term.Command("b alpha.txt")
	s.settle()
	// Move into the command window to focus it.
	s.mouse(image.Pt(5, 2), 0)
	s.term.Type("B alpha")
	s.settle()
	pressCtrlF(t, s)

	sc := s.term.Scene()
	if sc.Menu == nil || len(sc.Menu.Items) != 2 {
		t.Fatalf("expected 2 popup items, got %#v", sc.Menu)
	}
	// Move pointer over the file window (outside the popup) first: with the
	// popup open, focus_follows_mouse must stay suspended.
	s.mouse(image.Pt(5, 12), 0)
	if s.term.Scene().Menu == nil {
		t.Fatal("pointer motion dismissed popup under focus_follows_mouse")
	}
	// Hover the second candidate and verify it highlights.
	pt := sc.Menu.Items[1].At
	s.mouse(pt, 0)
	sc = s.term.Scene()
	if sc.Menu == nil || !sc.Menu.Items[1].Selected || sc.Menu.Items[0].Selected {
		t.Fatalf("expected item 1 highlighted on hover, got %#v", sc.Menu)
	}
	// Click it and press Return to open alphabet.txt.
	s.mouse(pt, keys.B1)
	s.mouse(pt, 0)
	s.term.Type("\n")
	s.settle()
	found := false
	for _, f := range s.term.Files() {
		if f.Name == "alphabet.txt" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected alphabet.txt to be opened, files = %#v", s.term.Files())
	}
}

// TestCompletePopupFlipAboveMoreRoom checks that when the space below the
// cursor would truncate candidates and more rows are available above, the popup
// flips above the cursor line without covering it.
func TestCompletePopupFlipAboveMoreRoom(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	for i := range 12 {
		name := fmt.Sprintf("f%02d-longname.txt", i)
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	// Open a file window with cursor 4 lines from the bottom of the screen.
	var body strings.Builder
	for range 13 {
		body.WriteByte('\n')
	}
	body.WriteString("f")
	if err := os.WriteFile("work.txt", []byte(body.String()), 0o666); err != nil {
		t.Fatal(err)
	}
	s := newCompleteSession(t, image.Pt(40, 22), false, "work.txt")
	s.term.Command("b work.txt")
	s.settle()
	// Focus the file window and jump to end of text.
	s.mouse(image.Pt(5, 10), keys.B1)
	s.mouse(image.Pt(5, 10), 0)
	endKey, _ := keys.ParseKey("End")
	downKey, _ := keys.ParseKey("Down")
	for range 20 {
		s.term.Key(downKey)
		s.settle()
	}
	s.term.Key(endKey)
	s.settle()
	pressCtrlF(t, s)

	sc := s.term.Scene()
	if sc.Menu == nil {
		t.Fatal("expected completion popup")
	}
	var tickY int
	for _, w := range sc.Windows {
		if w.Current && w.Tick {
			tickY = w.TickAt.Y
		}
	}
	if sc.Menu.R.Max.Y > tickY {
		t.Errorf("expected popup above cursor line (tickY=%d), got rect %v", tickY, sc.Menu.R)
	}
	if len(sc.Menu.Items) != 12 {
		t.Errorf("expected all 12 items shown above cursor, got %d", len(sc.Menu.Items))
	}
}

// TestCompletePopupTypeaheadDropped checks that typing before the host answers
// an ambiguous Tcomplete drops the stale candidate popup cleanly.
func TestCompletePopupTypeaheadDropped(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	for _, name := range []string{"alpha.txt", "alphabet.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	s := newCompleteSession(t, image.Pt(50, 20), false)
	s.term.Type("B alpha")
	s.settle()
	// Press C-f and immediately type "b" before settling (same frame).
	k, _ := keys.ParseKey("C-f")
	s.term.Key(k)
	s.term.Type("b")
	s.settle()

	if s.term.Scene().Menu != nil {
		t.Errorf("stale popup remained after typeahead: %#v", s.term.Scene().Menu)
	}
	if msg := s.term.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}
}

// TestCompletePopupPixelMetrics checks popup geometry under PixelMetrics,
// ensuring column highlight rectangles have padding without overlapping each
// other or the outer border.
func TestCompletePopupPixelMetrics(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	for _, name := range []string{"alpha.txt", "alphabet.txt", "alps.txt", "alto.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	s := &session{
		t:        t,
		size:     image.Pt(600, 400),
		msec:     1000,
		future:   time.Now(),
		measurer: fixedMeasurer{w: 8, h: 16},
	}
	s.start(nil)
	defer s.stop()
	s.term.SetMetrics(term.PixelMetrics(1))
	s.settle()

	s.term.Type("B al")
	s.settle()
	pressCtrlF(t, s)

	sc := s.term.Scene()
	if sc.Menu == nil || len(sc.Menu.Items) != 4 {
		t.Fatalf("expected 4 popup items, got %#v", sc.Menu)
	}
	inner := sc.Menu.R.Inset(sc.Menu.Border)
	for i, it := range sc.Menu.Items {
		if !it.R.In(inner) {
			t.Errorf("item %d rect %v outside inner menu rect %v", i, it.R, inner)
		}
		for j := i + 1; j < len(sc.Menu.Items); j++ {
			if it.R.Overlaps(sc.Menu.Items[j].R) {
				t.Errorf("items %d (%v) and %d (%v) overlap", i, it.R, j, sc.Menu.Items[j].R)
			}
		}
	}
}

type fixedMeasurer struct{ w, h int }

func (m fixedMeasurer) Advance([]rune) int { return m.w }
func (m fixedMeasurer) LineHeight() int    { return m.h }
