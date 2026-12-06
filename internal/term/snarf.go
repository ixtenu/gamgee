package term

import (
	"bytes"
	"slices"

	"github.com/ixtenu/gamgee/internal/proto"
)

// The snarf buffer lives in the host.  The terminal keeps the system clipboard
// in step with it:
//
//   - After a cut or snarf that the user asked for, it fetches the buffer from
//     the host and puts it on the clipboard.
//   - Before a paste, it reads the clipboard, and if another program has
//     changed it since, sends it to the host to be the snarf buffer.
//
// Text that is cut as a side effect of typing over a selection goes to the
// snarf buffer, as in sam, but not to the clipboard.  A paste straight after it
// therefore brings that text back, unless the clipboard has changed.

// A clipReq is something waiting for the clipboard's contents.
type clipReq struct {
	exchange bool // exchange the snarf buffer and clipboard, rather than paste
	tx       *Text
	w        int
	chord    int // the gesture of the chord that asked for a paste, if one did
}

// exportSnarf asks the host for the snarf buffer, to put on the clipboard.
func (t *Term) exportSnarf() {
	if t.clip == nil {
		return
	}
	t.exporting++
	t.outT0(proto.Texportsnarf)
}

// hsnarf receives the snarf buffer that exportSnarf asked for.
func (t *Term) hsnarf(data []byte) {
	if t.exporting > 0 {
		t.exporting--
	}
	if t.clip == nil || len(data) == 0 {
		return
	}
	t.onclipboard = slices.Clone(data)
	t.clip.Write(data)
}

// importSnarf makes data from the system clipboard the host's snarf buffer,
// turning CR LF line endings into LF as file reads do.  The raw clipboard
// contents are remembered in onclipboard so a later paste can still tell
// whether another program has changed the clipboard.
func (t *Term) importSnarf(data []byte) {
	snarf := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	t.outstart(proto.Timportsnarf)
	t.outlong(len(snarf))
	t.outsend()
	t.send(snarf)
	t.snarflen = len(snarf)
	t.onclipboard = slices.Clone(data)
}

// startpaste replaces the selection of window w of tx with the snarf buffer,
// after bringing in the clipboard if it has changed.  If a chord asked for it,
// chord is its gesture.
func (t *Term) startpaste(tx *Text, w int, chord int) {
	if t.clip == nil || t.exporting > 0 {
		// With an export on its way the clipboard is about to be ours.
		t.paste(tx, w, chord)
		return
	}
	t.askclipboard(clipReq{tx: tx, w: w, chord: chord})
}

// startexchange snarfs the selection, puts it on the clipboard, and makes what
// was on the clipboard the snarf buffer.
func (t *Term) startexchange(tx *Text, w int) {
	if t.clip == nil {
		return
	}
	t.askclipboard(clipReq{exchange: true, tx: tx, w: w})
}

// askclipboard reads the clipboard for req.  Nothing else may happen until the
// answer comes, so the terminal is locked as it is when the host is busy.
func (t *Term) askclipboard(req clipReq) {
	t.clipq = append(t.clipq, req)
	t.setlock()
	t.clip.Read()
}

// Clipboard gives the terminal the contents of the system clipboard, in answer
// to Clipboard.Read.  A front end that cannot read the clipboard must still
// answer, with nil.
func (t *Term) Clipboard(text []byte) {
	t.clipdata = slices.Clone(text)
	t.cliphave = true
	t.pump()
}

func (t *Term) clipboardArrived() {
	data := t.clipdata
	t.cliphave = false
	t.clipdata = nil
	if len(t.clipq) == 0 {
		return
	}
	req := t.clipq[0]
	t.clipq = t.clipq[1:]
	t.clrlock()
	t.kbdblocked = false
	tx := req.tx
	if !tx.l[req.w].open || t.hostlock != 0 || tx.lock != 0 {
		return // things have moved on
	}
	if req.exchange {
		t.snarf(tx, req.w, export)
		t.importSnarf(data)
		return
	}
	if len(data) > 0 && !bytes.Equal(data, t.onclipboard) {
		t.importSnarf(data)
	}
	t.paste(tx, req.w, req.chord)
}

// hsetsnarf answers sam's own request to exchange snarf buffers, which a host
// sends only in reply to a Tstartsnarf.  Gamgee's terminal does not send that,
// so this exists only to keep the conversation in step: it hands the buffer
// straight back.
func (t *Term) hsetsnarf(data []byte) {
	t.snarflen = len(data)
	t.outTs(proto.Tsetsnarf, len(data))
	if len(data) > 0 {
		t.send(slices.Clone(data))
	}
}
