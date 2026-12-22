package term

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/proto"
)

type unitMeasurer struct{}

func (unitMeasurer) Advance([]rune) int { return 1 }
func (unitMeasurer) LineHeight() int    { return 1 }

func frameRunes(l *Flayer) []rune {
	var out []rune
	for j := range l.f.Lines() {
		out = append(out, l.f.Line(j).Runes...)
	}
	return out
}

// CheckInvariants verifies that every open, visible frame stays in sync with
// its rasp: the frame's runes must always be a prefix of the present runes
// starting at its origin (skipping unloaded holes), and when no protocol
// exchange is pending for the file there must be no holes inside the frame.
func (t *Term) CheckInvariants() string {
	for idx, tx := range t.text {
		if tx == nil {
			continue
		}
		sum := 0
		for s := tx.rasp.sect; s != nil; s = s.next {
			if s.nrunes <= 0 {
				return fmt.Sprintf("text[%d] tag=%d: non-positive section nrunes=%d", idx, tx.tag, s.nrunes)
			}
			if s.text != nil && len(s.text) != s.nrunes {
				return fmt.Sprintf("text[%d] tag=%d: len(s.text)=%d != s.nrunes=%d", idx, tx.tag, len(s.text), s.nrunes)
			}
			sum += s.nrunes
		}
		if sum != tx.rasp.nrunes {
			return fmt.Sprintf("text[%d] tag=%d: sum(sect)=%d != rasp.nrunes=%d", idx, tx.tag, sum, tx.rasp.nrunes)
		}
		for wi := range tx.l {
			l := &tx.l[wi]
			if !l.open || l.visible == visNone || !l.ready {
				continue
			}
			if l.origin < 0 || l.origin > tx.rasp.nrunes {
				return fmt.Sprintf("text[%d] tag=%d win=%d: origin=%d out of [0,%d]", idx, tx.tag, wi, l.origin, tx.rasp.nrunes)
			}
			got := frameRunes(l)
			if len(got) != l.f.NumChars {
				return fmt.Sprintf("text[%d] tag=%d win=%d: len(frameRunes)=%d != NumChars=%d", idx, tx.tag, wi, len(got), l.f.NumChars)
			}
			present := append([]rune(nil), t.load(&tx.rasp, l.origin, tx.rasp.nrunes)...)
			if len(got) > len(present) {
				return fmt.Sprintf("text[%d] tag=%d win=%d: frame has %d runes > %d present runes from origin=%d",
					idx, tx.tag, wi, len(got), len(present), l.origin)
			}
			for i := range got {
				if got[i] != present[i] {
					return fmt.Sprintf("text[%d] tag=%d win=%d: frame[%d] mismatch at origin=%d: got %q, want %q",
						idx, tx.tag, wi, i, l.origin,
						string(got[max(0, i-10):min(len(got), i+40)]),
						string(present[max(0, i-10):min(len(present), i+40)]))
				}
			}
			if tx.lock == 0 && len(tx.origins) == 0 && len(t.hostq) == 0 {
				if c := tx.rasp.contig(l.origin, l.origin+l.f.NumChars, true); c < l.f.NumChars {
					return fmt.Sprintf("text[%d] tag=%d win=%d: unloaded hole in settled frame (origin=%d, NumChars=%d, contig=%d)",
						idx, tx.tag, wi, l.origin, l.f.NumChars, c)
				}
			}
		}
	}
	if p := t.popup; p != nil {
		if t.menu != nil || t.mode != nil {
			return "popup active alongside menu or pointer mode"
		}
		if p.l == nil || p.l != t.which || !p.l.open || p.l.visible == visNone {
			return "popup anchored to inactive or hidden window"
		}
		if p.l.p0 != p.p || p.l.p1 != p.p {
			return fmt.Sprintf("popup cursor moved: popup=%d selection=[%d,%d)", p.p, p.l.p0, p.l.p1)
		}
		if !p.rect.In(t.screen) {
			return fmt.Sprintf("popup rect %v outside screen %v", p.rect, t.screen)
		}
	}
	return ""
}

type whiteboxSession struct {
	t    *testing.T
	link *link.Link
	term *Term
	done chan string
}

func startWhitebox(t *testing.T, size image.Point, content string) (*whiteboxSession, *Text) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("a.txt", []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
	s := &whiteboxSession{
		t:    t,
		link: link.New(nil),
		done: make(chan string, 1),
	}
	s.term = New(Config{
		Measurer: unitMeasurer{},
		Metrics:  CellMetrics,
		Screen:   image.Rectangle{Max: size},
		Send:     s.link.Send,
	})
	go func() {
		status := core.Run(core.Config{Files: []string{"a.txt"}}, s.link.Host(), s.link.Host(), &bytes.Buffer{})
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
	s.term.Command("b a.txt")
	s.settle()
	if len(s.term.text) < 2 || s.term.text[1] == nil {
		t.Fatal("a.txt did not open")
	}
	return s, s.term.text[1]
}

func (s *whiteboxSession) settle() {
	s.t.Helper()
	for range 5000 {
		s.link.WaitIdle()
		data := s.link.Recv()
		if len(data) == 0 {
			break
		}
		s.term.HostData(data)
		if msg := s.term.CheckInvariants(); msg != "" {
			s.t.Fatalf("mid-flight invariant failure: %s", msg)
		}
	}
	if msg := s.term.CheckInvariants(); msg != "" {
		s.t.Fatalf("settled invariant failure: %s", msg)
	}
	for _, e := range s.term.Errors() {
		s.t.Errorf("terminal error: %s", e)
	}
}

func (s *whiteboxSession) verifyAgainstDisk(tx *Text) {
	s.t.Helper()
	os.Remove("check.txt")
	s.term.Command("w check.txt")
	s.settle()
	raw, err := os.ReadFile("check.txt")
	if err != nil {
		s.t.Fatalf("read check.txt: %v", err)
	}
	disk := []rune(string(raw))
	if tx.rasp.nrunes != len(disk) {
		s.t.Fatalf("rasp.nrunes = %d, want %d", tx.rasp.nrunes, len(disk))
	}
	for wi := range tx.l {
		l := &tx.l[wi]
		if !l.open || l.visible == visNone || !l.ready {
			continue
		}
		got := string(frameRunes(l))
		want := string(disk[l.origin : l.origin+len(frameRunes(l))])
		if got != want {
			s.t.Fatalf("win %d (origin=%d): displayed text does not match file\ngot:\n%q\nwant:\n%q", wi, l.origin, got, want)
		}
	}
}

func makeNumberedFile(lines int) string {
	var b strings.Builder
	for i := 1; i <= lines; i++ {
		fmt.Fprintf(&b, "L%03d text of line %03d with padding abcdefghij\n", i, i)
	}
	return b.String()
}

// newBoundTerm creates a standalone Term (with no host) containing one open
// window on a file with tag 1 and the given initial runes.
func newBoundTerm(size image.Point, content string) (*Term, *Text, *Flayer, *[][]byte) {
	var sent [][]byte
	tm := New(Config{
		Measurer: unitMeasurer{},
		Metrics:  CellMetrics,
		Screen:   image.Rectangle{Max: size},
		Send: func(p []byte) {
			sent = append(sent, append([]byte(nil), p...))
		},
	})
	tm.menuins(0, []byte("~~sam~~"), &tm.cmd, ' ', 0)
	tm.cmd.tag = 0
	tm.menuins(1, []byte("a.txt"), nil, ' ', 1)
	tx := new(Text)
	tm.inittext(tx)
	tx.tag = 1
	tx.rasp.init()
	tm.text[1] = tx
	l := &tx.l[0]
	tm.flnew(l, tx)
	tm.flinit(l, image.Rect(0, size.Y/5, size.X, size.Y))
	tx.nwin = 1
	if len(content) > 0 {
		runes := []rune(content)
		tm.hgrow(1, 0, len(runes), false)
		tx.lock++
		tm.hdatarune(1, 0, runes)
	}
	sent = nil
	return tm, tx, l, &sent
}

func TestHoriginForwardAcrossHole(t *testing.T) {
	t.Run("unit", func(t *testing.T) {
		tm, tx, l, _ := newBoundTerm(image.Pt(60, 20), makeNumberedFile(40))
		// Create a 200-rune hole at offset 50 inside the visible
		// window.
		tm.hgrow(1, 50, 200, false)
		// Scroll forward past the hole to offset 300.  horigin must
		// delete only the 100 present runes in [0, 300), not 300.
		tm.horigin(l, 300)
		if msg := tm.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
		// Fill the hole before origin; the frame must still match the
		// file starting at offset 300.
		fill := []rune(strings.Repeat("H", 200))
		tx.lock++
		tm.hdatarune(1, 50, fill)
		tm.hcheck(1)
		if msg := tm.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
		got := string(frameRunes(l))
		want := string(tm.load(&tx.rasp, 300, 300+l.f.NumChars))
		if got != want {
			t.Fatalf("frame after horigin across hole:\ngot:  %q\nwant: %q", got[:min(len(got), 80)], want[:min(len(want), 80)])
		}
	})

	t.Run("compound edit and move", func(t *testing.T) {
		s, tx := startWhitebox(t, image.Pt(60, 24), makeNumberedFile(120))
		// Jump to line 50 so lines 49..66 are visible.
		s.term.Command("50")
		s.settle()
		// A compound command that inserts >GROWDATASIZE runes inside
		// the visible area and moves point further down: nl_cmd emits
		// Hmoveto before update() emits Hgrow, so Horigin arrives while
		// the Hgrow hole is still unloaded.
		s.term.Command("{\n51a/" + strings.Repeat("X", 120) + "\\n/\n62\n}")
		s.settle()
		s.verifyAgainstDisk(tx)
	})
}

func TestHdataStraddlingOrigin(t *testing.T) {
	t.Run("unit", func(t *testing.T) {
		content := makeNumberedFile(60)
		runes := []rune(content)
		tm, tx, l, _ := newBoundTerm(image.Pt(60, 20), "")
		// Mark the whole file unloaded, load [1000, 2000), and place
		// the window at origin 1000 so l.f holds [1000, ...).
		tx.rasp.resize(0, 0, len(runes))
		l.origin = 1000
		tx.lock++
		tm.hdatarune(1, 1000, runes[1000:2000])
		// Move origin back into the unloaded region to 800 (keeping
		// [1000, ...) in l.f), simulating a scroll up followed by a
		// response for an earlier request starting at 600.
		tm.horigin(l, 800)
		// Deliver [600, 1000), which straddles l.origin = 800.
		tx.lock++
		tm.hdatarune(1, 600, runes[600:1000])
		tm.hcheck(1)
		if msg := tm.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
		got := string(frameRunes(l))
		want := string(runes[800 : 800+l.f.NumChars])
		if got != want {
			t.Fatalf("frame after straddling Hdata:\ngot:  %q\nwant: %q", got[:min(len(got), 80)], want[:min(len(want), 80)])
		}
	})

	t.Run("overlapping jumps", func(t *testing.T) {
		s, tx := startWhitebox(t, image.Pt(60, 24), makeNumberedFile(200))
		// Jump down to line 150 so [0..~6500) is largely unloaded, then
		// issue overlapping jumps above and forward in the same batch.
		s.term.Command("150")
		s.settle()
		s.term.Command("{\n140\n145\n}")
		s.settle()
		s.verifyAgainstDisk(tx)
	})

	t.Run("zerox straddling request", func(t *testing.T) {
		content := makeNumberedFile(100)
		runes := []rune(content)
		tm, tx, l0, _ := newBoundTerm(image.Pt(60, 30), "")
		tx.rasp.resize(0, 0, len(runes))
		// Two open visible windows: l0 at top (origin 1000), l1 at
		// bottom (origin 1200) already holding text from 1400..2000.
		tm.flinit(l0, image.Rect(0, 6, 60, 18))
		l0.origin = 1000
		l1 := &tx.l[1]
		tm.flnew(l1, tx)
		tm.flinit(l1, image.Rect(0, 18, 60, 30))
		tx.nwin = 2
		l1.origin = 1400
		tx.lock++
		tm.hdatarune(1, 1400, runes[1400:2200])
		tm.horigin(l1, 1200)
		// Host answers l0's request for [1000, 1400), straddling
		// l1.origin = 1200.
		tx.lock++
		tm.hdatarune(1, 1000, runes[1000:1400])
		tm.hcheck(1)
		if msg := tm.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
		got := string(frameRunes(l1))
		want := string(runes[1200 : 1200+l1.f.NumChars])
		if got != want {
			t.Fatalf("zerox win 1 after straddling Hdata:\ngot:  %q\nwant: %q", got[:min(len(got), 80)], want[:min(len(want), 80)])
		}
	})
}

func TestHgrowLargeMultiWindow(t *testing.T) {
	s, tx := startWhitebox(t, image.Pt(60, 30), makeNumberedFile(120))
	// Split the file area into two non-overlapping windows on a.txt.
	// duplicate(..., false) opens tx.l[1] at the bottom;
	// duplicate(..., true) replaces tx.l[0] with tx.l[2] at the top.
	s.term.duplicate(&tx.l[0], image.Rect(0, 18, 60, 30), false)
	s.term.duplicate(&tx.l[0], image.Rect(0, 6, 60, 18), true)
	s.settle()

	// Scroll the second window (tx.l[2]) down to line 30 while tx.l[1]
	// stays at the top of the file (origin 0).
	s.term.current(&tx.l[2])
	s.term.current(&s.term.cmd.l[0])
	s.term.Command("30")
	s.settle()
	if tx.l[1].origin != 0 || tx.l[2].origin == 0 {
		t.Fatalf("unexpected origins before insert: l1=%d l2=%d", tx.l[1].origin, tx.l[2].origin)
	}

	// Insert >TBLOCKSIZE runes at line 2 (visible in l[1], before
	// l[2].origin).  hgrow must not clamp new for l[2].
	insertLen := TBLOCKSIZE + 200
	origL2 := tx.l[2].origin
	s.term.Command("2a/" + strings.Repeat("Z", insertLen) + "\\n/")
	s.settle()
	if want := origL2 + insertLen + 1; tx.l[2].origin != want {
		t.Errorf("l[2].origin = %d, want %d", tx.l[2].origin, want)
	}
	s.verifyAgainstDisk(tx)
}

func TestHcutPreservesLock(t *testing.T) {
	tm, tx, _, sent := newBoundTerm(image.Pt(60, 20), makeNumberedFile(40))
	// Host sends Hgrow (which sends Trequest and increments tx.lock)
	// followed by Hcut in the same update, as happens for a c command.
	tm.hgrow(1, 100, 80, true)
	if tx.lock != 1 {
		t.Fatalf("tx.lock after hgrow = %d, want 1", tx.lock)
	}
	if len(*sent) != 1 || proto.Tmesg((*sent)[0][0]) != proto.Trequest {
		t.Fatalf("expected one Trequest from hgrow, got %d messages", len(*sent))
	}
	tm.hcut(1, 0, 50)
	if tx.lock != 1 {
		t.Errorf("tx.lock after host Hcut = %d, want 1 (Trequest still in flight)", tx.lock)
	}

	// Local cut must leave tx.lock unchanged when no Trequest is needed.
	tx.lock = 0
	tx.l[0].p0, tx.l[0].p1 = 0, 10
	tm.cut(tx, 0, discard, false)
	if tx.lock != 0 {
		t.Errorf("tx.lock after local cut = %d, want 0", tx.lock)
	}
}
