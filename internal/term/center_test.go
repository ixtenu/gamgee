package term_test

import (
	"image"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/cells"
)

// TestCenterEdgeCases checks hmoveto centering in edge cases that the cell
// scenario does not cover: a 1-line-tall window with wrapped lines, a single
// long line with no newlines, and a covered window jumped in the background.
func TestCenterEdgeCases(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// One-line-tall window with wrapped lines above the target.
	var longLines strings.Builder
	for i := 1; i <= 10; i++ {
		longLines.WriteString(strings.Repeat("x", 45))
		longLines.WriteByte('\n')
	}
	longLines.WriteString("TARGET_LINE\n")
	longLines.WriteString("after\n")
	if err := os.WriteFile("wrapped.txt", []byte(longLines.String()), 0o666); err != nil {
		t.Fatal(err)
	}

	// Single long line with no newlines before TARGET.
	single := strings.Repeat("a", 400) + "TARGET" + strings.Repeat("b", 100) + "\n"
	if err := os.WriteFile("single.txt", []byte(single), 0o666); err != nil {
		t.Fatal(err)
	}

	// 1. Resize wrapped.txt to a 3-row-tall window (1 text row: MaxLines == 1)
	// and jump to line 11.  TARGET_LINE must be visible on that single row.
	s := &session{t: t, size: image.Pt(30, 12), msec: 1000, future: time.Now()}
	s.start([]string{"wrapped.txt"})
	defer s.stop()
	// Resize wrapped.txt to a 3-row window (y=4..7 -> 1 text row).
	s.mouse(image.Pt(10, 6), 0)
	s.mouse(image.Pt(10, 6), 4) // B3
	m := s.term.Scene().Menu
	if m == nil {
		t.Fatal("expected button 3 menu")
	}
	var itemPt image.Point
	for _, it := range m.Items {
		if strings.Contains(it.Text, "resize") {
			itemPt = it.At
			break
		}
	}
	s.mouse(itemPt, 4)
	s.mouse(itemPt, 0)
	// Pick wrapped.txt, then sweep rectangle (0,4)-(25,7): height 3 -> 1 text row.
	s.mouse(image.Pt(10, 6), 4)
	s.mouse(image.Pt(10, 6), 0)
	s.mouse(image.Pt(0, 4), 4)
	s.mouse(image.Pt(25, 7), 4)
	s.mouse(image.Pt(25, 7), 0)

	s.term.Command("11")
	s.settle()
	rows, _ := cells.Render(s.term.Scene()).Rows()
	if !strings.Contains(rows[5], "TARGET_LINE") {
		t.Errorf("1-line window did not show TARGET_LINE on row 5:\n%s", strings.Join(rows, "\n"))
	}

	// 2. Single line with no newlines: /TARGET/ must bring TARGET into view
	// near the middle of the default window.
	s.term.Command("B single.txt")
	s.settle()
	s.term.Command("/TARGET/")
	s.settle()
	sc := s.term.Scene()
	var fileWin *struct {
		text string
		sel  int
	}
	for _, w := range sc.Windows {
		if w.Command {
			continue
		}
		var b strings.Builder
		for _, ln := range w.Lines {
			b.WriteString(string(ln.Runes))
		}
		fileWin = &struct {
			text string
			sel  int
		}{text: b.String(), sel: len(w.Selection)}
	}
	if fileWin == nil || !strings.Contains(fileWin.text, "TARGET") || fileWin.sel == 0 {
		rows, _ = cells.Render(sc).Rows()
		t.Errorf("single-line /TARGET/ not visible/selected:\n%s", strings.Join(rows, "\n"))
	}

	// 3. Background jump on a covered window: B wrapped.txt:11 single.txt
	// leaves single.txt on top, and switching back to wrapped.txt via B
	// must show TARGET_LINE (not pushed off-screen by wrapped lines).
	s.term.Command("B wrapped.txt:11 single.txt")
	s.settle()
	s.term.Command("B wrapped.txt")
	s.settle()
	rows, _ = cells.Render(s.term.Scene()).Rows()
	if !strings.Contains(rows[5], "TARGET_LINE") {
		t.Errorf("uncovered wrapped.txt did not show TARGET_LINE on row 5:\n%s", strings.Join(rows, "\n"))
	}

	if msg := s.term.CheckInvariants(); msg != "" {
		t.Fatal(msg)
	}
}
