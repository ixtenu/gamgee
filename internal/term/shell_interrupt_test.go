package term

import (
	"encoding/binary"
	"image"
	"testing"

	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/proto"
)

func TestShellInterruptWhileLocked(t *testing.T) {
	tm, tx, l, sent := newBoundTerm(image.Pt(40, 15), "flood output\n")
	tm.clrlock()
	tx.shell = true
	tx.shellAlive = true
	tm.current(l)

	tab := keys.Default()
	ag, err := keys.ParseKey("A-g")
	if err != nil {
		t.Fatal(err)
	}
	tab.Bind(ag, keys.Action{Command: keys.Interrupt})
	tab.BindChord(keys.Chord{
		From:   keys.B2,
		To:     keys.B2 | keys.B1,
		Target: keys.Mouse,
		Action: keys.Action{Command: keys.Interrupt},
	})
	tm.SetKeys(tab)
	*sent = nil

	// Simulate an in-flight scroll/request lock (as happens continuously
	// while a shell window floods output), plus queued typeahead and a
	// Then callback.
	tx.lock = 1
	thenRan := false
	tm.Type("stale")
	tm.Then(func([]File) { thenRan = true })
	if len(*sent) != 0 {
		t.Fatalf("unexpected send while locked: %v", sentTypes(*sent))
	}

	// 1. C-c (keys.Snarf) with an empty selection must immediately emit
	//    Tshellsig(ShellSigIntr) and drop queued user typing while keeping
	//    internal callbacks.
	ctrlC, err := keys.ParseKey("C-c")
	if err != nil {
		t.Fatal(err)
	}
	if !tm.Key(ctrlC) {
		t.Fatal("C-c not handled")
	}
	if got := sentTypes(*sent); len(got) != 1 || got[0] != proto.Tshellsig {
		t.Fatalf("C-c while locked sent %v, want [Tshellsig]", got)
	}
	if sig := int(binary.LittleEndian.Uint16((*sent)[0][5:7])); sig != proto.ShellSigIntr {
		t.Fatalf("Tshellsig sig = %d, want ShellSigIntr (%d)", sig, proto.ShellSigIntr)
	}
	*sent = nil

	// Unlocking must run the preserved Then callback without sending the
	// discarded typeahead.
	tm.HostData(hunlockfileFrame(tx.tag))
	if !thenRan {
		t.Fatal("preserved Then callback did not run after unlock")
	}
	if got := sentTypes(*sent); len(got) != 0 {
		t.Fatalf("discarded typeahead sent %v after unlock", got)
	}

	// 2. C-c (keys.Snarf) with a non-empty selection must NOT bypass kbdq
	//    or emit Tshellsig while locked.
	tx.lock = 1
	tm.flsetselect(l, 0, 5)
	*sent = nil
	if !tm.Key(ctrlC) {
		t.Fatal("C-c with selection not handled")
	}
	if got := sentTypes(*sent); len(got) != 0 {
		t.Fatalf("C-c with selection while locked sent %v, want none", got)
	}
	// Clear the queued Snarf before testing explicit Interrupt bindings.
	tm.kbdq = nil
	tm.kbdblocked = false

	// 3. Explicit keys.Interrupt (key or mouse chord) must interrupt even
	//    with a non-empty selection and tx.lock > 0.
	if !tm.Key(ag) {
		t.Fatal("A-g not handled")
	}
	if got := sentTypes(*sent); len(got) != 1 || got[0] != proto.Tshellsig {
		t.Fatalf("A-g while locked sent %v, want [Tshellsig]", got)
	}
	*sent = nil

	pt := l.f.R.Min.Add(image.Pt(1, 0))
	tm.Mouse(pt, keys.B2, 0, 1000)
	tm.Mouse(pt, keys.B2|keys.B1, 0, 1010)
	tm.Mouse(pt, 0, 0, 1020)
	if got := sentTypes(*sent); len(got) != 1 || got[0] != proto.Tshellsig {
		t.Fatalf("Interrupt mouse chord while locked sent %v, want [Tshellsig]", got)
	}
	*sent = nil

	// 4. Exited shell must not emit Tshellsig.
	tx.shellAlive = false
	tm.flsetselect(l, 0, 0)
	tm.Key(ctrlC)
	if got := sentTypes(*sent); len(got) != 0 {
		t.Fatalf("C-c on exited shell while locked sent %v, want none", got)
	}
}
