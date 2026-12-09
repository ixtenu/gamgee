package term

import (
	"encoding/binary"
	"image"
	"testing"

	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/proto"
)

type fixedMeasurer struct{ w, h int }

func (m fixedMeasurer) Advance([]rune) int { return m.w }
func (m fixedMeasurer) LineHeight() int    { return m.h }

func hsetdotFrame(tag, p0, p1 int) []byte {
	b := []byte{byte(proto.Hsetdot), 10, 0}
	b = binary.LittleEndian.AppendUint16(b, uint16(tag))
	b = binary.LittleEndian.AppendUint32(b, uint32(p0))
	b = binary.LittleEndian.AppendUint32(b, uint32(p1))
	return b
}

func hunlockfileFrame(tag int) []byte {
	b := []byte{byte(proto.Hunlockfile), 2, 0}
	b = binary.LittleEndian.AppendUint16(b, uint16(tag))
	return b
}

func sentTypes(sent [][]byte) []proto.Tmesg {
	var out []proto.Tmesg
	for _, p := range sent {
		if len(p) > 0 {
			out = append(out, proto.Tmesg(p[0]))
		}
	}
	return out
}

func TestDoubleClickSlop(t *testing.T) {
	// Use PixelMetrics(1) so Metrics.Click is 5 pixels and characters are
	// 10x20 pixels.
	tm := New(Config{
		Measurer: fixedMeasurer{w: 10, h: 20},
		Metrics:  PixelMetrics(1),
		Screen:   image.Rect(0, 0, 400, 200),
		Send:     func([]byte) {},
	})
	tm.clrlock()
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
	tm.flinit(l, image.Rect(0, 40, 400, 200))
	tx.nwin = 1
	runes := []rune("hello world\n")
	tm.hgrow(1, 0, len(runes), false)
	tx.lock++
	tm.hdatarune(1, 0, runes)
	tm.current(l)

	// Click on 'l' (index 2) of "hello": x = l.f.R.Min.X + 25, y = l.f.R.Min.Y + 10.
	pt := image.Pt(l.f.R.Min.X+25, l.f.R.Min.Y+10)
	tm.Mouse(pt, keys.B1, 0, 1000)
	tm.Mouse(pt, 0, 0, 1020)

	// Second press within 500 ms sends Tdclick; deliver host's reply.
	tm.Mouse(pt, keys.B1, 0, 1100)
	tm.HostData(append(hsetdotFrame(1, 0, 5), hunlockfileFrame(1)...))
	if l.p0 != 0 || l.p1 != 5 {
		t.Fatalf("after eager Tdclick reply: sel = (%d, %d), want (0, 5)", l.p0, l.p1)
	}

	// Jitter within Metrics.Click (5 px) keeps the double-click highlight.
	tm.Mouse(pt.Add(image.Pt(5, -4)), keys.B1, 0, 1120)
	if l.p0 != 0 || l.p1 != 5 {
		t.Fatalf("after jitter within slop: sel = (%d, %d), want (0, 5)", l.p0, l.p1)
	}
	tm.Mouse(pt.Add(image.Pt(5, -4)), 0, 0, 1140)
	if l.p0 != 0 || l.p1 != 5 {
		t.Fatalf("after release within slop: sel = (%d, %d), want (0, 5)", l.p0, l.p1)
	}

	// Double-click again and move 6 px (> Metrics.Click) into the next
	// character: abandons the double-click highlight and sweeps from index 2.
	tm.Mouse(pt, keys.B1, 0, 2000)
	tm.Mouse(pt, 0, 0, 2020)
	tm.Mouse(pt, keys.B1, 0, 2100)
	tm.HostData(append(hsetdotFrame(1, 0, 5), hunlockfileFrame(1)...))
	if l.p0 != 0 || l.p1 != 5 {
		t.Fatalf("second double-click: sel = (%d, %d), want (0, 5)", l.p0, l.p1)
	}
	tm.Mouse(pt.Add(image.Pt(10, 0)), keys.B1, 0, 2120)
	if l.p0 != 2 || l.p1 != 3 {
		t.Fatalf("after drag past slop: sel = (%d, %d), want (2, 3)", l.p0, l.p1)
	}
	tm.Mouse(pt.Add(image.Pt(10, 0)), 0, 0, 2140)
	if l.p0 != 2 || l.p1 != 3 {
		t.Fatalf("after releasing drag: sel = (%d, %d), want (2, 3)", l.p0, l.p1)
	}
}

func TestDoubleClickCancelBeforeReply(t *testing.T) {
	tm, tx, l, sent := newBoundTerm(image.Pt(40, 15), "hello world\n")
	tm.clrlock()
	tm.current(l)
	*sent = nil

	// First click on index 2 ('l') of "hello".
	pt := image.Pt(l.f.R.Min.X+2, l.f.R.Min.Y)
	tm.Mouse(pt, keys.B1, 0, 1000)
	tm.Mouse(pt, 0, 0, 1010)
	*sent = nil

	// Second press sends Tdclick eagerly; drag before the host answers.
	tm.Mouse(pt, keys.B1, 0, 1100)
	if tx.lock != 1 || tx.dclick != dclickActive {
		t.Fatalf("after eager press: lock=%d dclick=%v, want 1 active", tx.lock, tx.dclick)
	}
	if got := sentTypes(*sent); len(got) != 1 || got[0] != proto.Tdclick {
		t.Fatalf("after eager press: sent %v, want [Tdclick]", got)
	}
	*sent = nil

	// Drag to index 8 and release before Hsetdot/Hunlockfile arrive.
	pt2 := image.Pt(l.f.R.Min.X+8, l.f.R.Min.Y)
	tm.Mouse(pt2, keys.B1, 0, 1110)
	if tx.dclick != dclickCanceled {
		t.Fatalf("after drag before reply: dclick=%v, want canceled", tx.dclick)
	}
	if l.p0 != 2 || l.p1 != 8 {
		t.Fatalf("during drag: sel=(%d,%d), want (2,8)", l.p0, l.p1)
	}
	tm.Mouse(pt2, 0, 0, 1120)
	if got := sentTypes(*sent); len(got) != 1 || got[0] != proto.Tworkfile {
		t.Fatalf("after releasing canceled drag: sent %v, want [Tworkfile]", got)
	}

	// Late Hsetdot(0, 5) from the canceled Tdclick must be ignored, and
	// Hunlockfile must unlock the file and clear dclick state.
	tm.HostData(append(hsetdotFrame(1, 0, 5), hunlockfileFrame(1)...))
	if l.p0 != 2 || l.p1 != 8 {
		t.Fatalf("late Hsetdot clobbered drag: sel=(%d,%d), want (2,8)", l.p0, l.p1)
	}
	if tx.lock != 0 || tx.dclick != dclickNone {
		t.Fatalf("after Hunlockfile: lock=%d dclick=%v, want 0 none", tx.lock, tx.dclick)
	}

	// A later normal Hsetdot must apply as usual.
	tm.HostData(hsetdotFrame(1, 6, 11))
	if l.p0 != 6 || l.p1 != 11 {
		t.Fatalf("subsequent Hsetdot: sel=(%d,%d), want (6,11)", l.p0, l.p1)
	}
}

func TestDoubleClickChordBeforeReply(t *testing.T) {
	tm, tx, l, sent := newBoundTerm(image.Pt(40, 15), "hello world\n")
	tm.clrlock()
	tm.current(l)
	*sent = nil

	pt := image.Pt(l.f.R.Min.X+2, l.f.R.Min.Y)
	tm.Mouse(pt, keys.B1, 0, 1000)
	tm.Mouse(pt, 0, 0, 1010)
	*sent = nil

	// Second press sends Tdclick; chord B2 before the host replies.
	tm.Mouse(pt, keys.B1, 0, 1100)
	tm.Mouse(pt, keys.B1|keys.B2, 0, 1110)
	if got := sentTypes(*sent); len(got) != 1 || got[0] != proto.Tdclick {
		t.Fatalf("before reply: sent %v, want only [Tdclick]", got)
	}
	if tx.lock != 1 || tx.dclick != dclickActive {
		t.Fatalf("before reply: lock=%d dclick=%v, want 1 active", tx.lock, tx.dclick)
	}
	*sent = nil

	// Once Hsetdot + Hunlockfile arrive, the queued Cut runs on (0, 5).
	tm.HostData(append(hsetdotFrame(1, 0, 5), hunlockfileFrame(1)...))
	if got := sentTypes(*sent); len(got) != 2 || got[0] != proto.Tsnarf || got[1] != proto.Tcut {
		t.Fatalf("after reply: sent %v, want [Tsnarf Tcut]", got)
	}
	if got := string(frameRunes(l)); got != " world\n" {
		t.Fatalf("text after fast 1-1-2 = %q, want %q", got, " world\n")
	}
}

func TestDoubleClickLockedFallback(t *testing.T) {
	tm, tx, l, sent := newBoundTerm(image.Pt(40, 15), "hello world\n")
	tm.current(l)
	// Host is still locked (hostlock == 1): Tdclick waits until release.
	pt := image.Pt(l.f.R.Min.X+2, l.f.R.Min.Y)
	tm.Mouse(pt, keys.B1, 0, 1000)
	tm.Mouse(pt, 0, 0, 1010)
	*sent = nil

	tm.Mouse(pt, keys.B1, 0, 1100)
	if len(*sent) != 0 || tx.dclick != dclickNone {
		t.Fatalf("while host locked, press sent %v (dclick=%v), want nothing", sentTypes(*sent), tx.dclick)
	}
	tm.Mouse(pt, 0, 0, 1110)
	if got := sentTypes(*sent); len(got) != 1 || got[0] != proto.Tdclick {
		t.Fatalf("on release while host locked: sent %v, want [Tdclick]", got)
	}
}

func TestDoubleClickMarginNoTick(t *testing.T) {
	tm, tx, l, _ := newBoundTerm(image.Pt(40, 15), "line1\nline2\nline3\n")
	tm.clrlock()
	tm.current(l)
	tm.horigin(l, 6) // l.origin > 0 so pointer above l.f.R would scroll up
	tx.lock = 0

	// Double-click in the top border/margin of l (inside l.entire, above l.f.R).
	pt := image.Pt(l.f.R.Min.X+1, l.entire.Min.Y)
	tm.Mouse(pt, keys.B1, 0, 1000)
	tm.Mouse(pt, 0, 0, 1010)
	tm.Mouse(pt, keys.B1, 0, 1100)
	tm.HostData(append(hsetdotFrame(1, 6, 12), hunlockfileFrame(1)...))

	if tm.Ticking() {
		t.Errorf("Ticking() = true while holding double-click in top margin")
	}
	tm.Tick()
	if l.p0 != 6 || l.p1 != 12 || l.origin != 6 {
		t.Errorf("Tick altered double-click hold: origin=%d sel=(%d,%d), want 6 (6,12)", l.origin, l.p0, l.p1)
	}
}

func TestDoubleClickIntervalAndWindowSwitch(t *testing.T) {
	tm, tx, l, sent := newBoundTerm(image.Pt(40, 15), "hello world\n")
	tm.clrlock()
	tm.current(l)
	pt := image.Pt(l.f.R.Min.X+2, l.f.R.Min.Y)

	tryDclick := func(gap uint32) bool {
		t.Helper()
		tm.HostData(hsetdotFrame(1, 0, 0))
		*sent = nil
		tm.Mouse(pt, keys.B1, 0, 1000)
		tm.Mouse(pt, 0, 0, 1010)
		*sent = nil
		tm.Mouse(pt, keys.B1, 0, 1010+gap)
		eager := len(*sent) == 1 && proto.Tmesg((*sent)[0][0]) == proto.Tdclick
		if eager {
			tm.HostData(append(hsetdotFrame(1, 0, 5), hunlockfileFrame(1)...))
		}
		tm.Mouse(pt, 0, 0, 1010+gap+10)
		if tx.lock != 0 {
			tm.HostData(hunlockfileFrame(1))
		}
		return eager
	}

	// Default 500 ms: 499 ms triggers, 500 ms does not.
	if !tryDclick(499) {
		t.Errorf("499 ms with default 500 ms interval did not double-click")
	}
	if tryDclick(500) {
		t.Errorf("500 ms with default 500 ms interval double-clicked")
	}

	// Custom 1000 ms interval (sam's classic value).
	tm.SetDoubleClick(1000)
	if !tryDclick(800) {
		t.Errorf("800 ms with 1000 ms interval did not double-click")
	}
	if tryDclick(1000) {
		t.Errorf("1000 ms with 1000 ms interval double-clicked")
	}

	// Resetting with 0 restores 500 ms.
	tm.SetDoubleClick(0)
	if tryDclick(600) {
		t.Errorf("600 ms after SetDoubleClick(0) double-clicked")
	}

	// Switching windows clears l.click so returning quickly does not
	// double-click.
	*sent = nil
	tm.Mouse(pt, keys.B1, 0, 5000)
	tm.Mouse(pt, 0, 0, 5010)
	tm.focus(&tm.cmd.l[0])
	tm.focus(l)
	*sent = nil
	tm.Mouse(pt, keys.B1, 0, 5100)
	if len(*sent) != 0 {
		t.Errorf("click after window switch sent %v, want no Tdclick", sentTypes(*sent))
	}
	tm.Mouse(pt, 0, 0, 5110)

	// Config.DoubleClick sets the initial double-click interval.
	tm2 := New(Config{
		Measurer:    unitMeasurer{},
		Metrics:     CellMetrics,
		Screen:      image.Rect(0, 0, 40, 15),
		Send:        func([]byte) {},
		DoubleClick: 1200,
	})
	if tm2.clicktime != 1200 {
		t.Errorf("Config.DoubleClick=1200 gave clicktime=%d, want 1200", tm2.clicktime)
	}
}
