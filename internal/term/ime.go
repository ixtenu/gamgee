package term

import "strings"

// preedit is uncommitted text from an input method, displayed inline in l in
// place of [p0, p1) without modifying the file's rasp or notifying the host.
type preedit struct {
	l          *Flayer // window being composed in; nil when not composing
	p0, p1     int     // selection in l visually replaced by runes
	runes      []rune  // composing text
	sel0, sel1 int     // active clause or caret within runes (0 <= sel0 <= sel1 <= len(runes))
	local      bool    // IMEState uses 0-based local coordinates (selection spans holes or is huge)
}

// An IMESnippet is the text around the current window's cursor for an input
// method.  Start and End are rune offsets, with any active preedit spliced in
// at [Comp0, Comp1).  Text holds the runes in [Start, End), and [Sel0, Sel1)
// is the selection (or the caret/active clause within the preedit) in the same
// coordinate space.
type IMESnippet struct {
	Start, End   int
	Text         string
	Sel0, Sel1   int
	Composing    bool
	Comp0, Comp1 int
}

// maxIMEContext is the most surrounding runes reported on each side of the
// selection, matching Gio's 4000-byte surrounding-text limit.
const maxIMEContext = 2000

// SetPreedit displays uncommitted input-method text in the current window,
// highlighting [sel0, sel1) (in runes within text) as the active clause or
// placing the caret there when sel0 == sel1.
func (t *Term) SetPreedit(text string, sel0, sel1 int) {
	l := t.which
	runes := []rune(text)
	if l == nil || t.mode != nil || len(runes) == 0 {
		t.ClearPreedit()
		return
	}
	sel0 = min(max(sel0, 0), len(runes))
	sel1 = min(max(sel1, 0), len(runes))
	if sel0 > sel1 {
		sel0, sel1 = sel1, sel0
	}
	if t.preedit.l != l {
		r := &l.text.rasp
		local := l.p1-l.p0 > 2*maxIMEContext || r.contig(l.p0, l.p1, true) < l.p1-l.p0
		t.preedit = preedit{
			l:     l,
			p0:    l.p0,
			p1:    l.p1,
			local: local,
		}
	}
	t.preedit.runes = runes
	t.preedit.sel0 = sel0
	t.preedit.sel1 = sel1
	if len(runes) > 0 {
		t.dismissPopup()
		t.onethird(l, l.p0)
	}
}

// ClearPreedit discards any uncommitted input-method text without altering the
// file.
func (t *Term) ClearPreedit() {
	t.preedit = preedit{}
}

// syncPreeditAnchor keeps an active preedit on l anchored to l's updated
// selection after queued local edits (such as an IMECommit drained once the
// host unlocks) or shell window updates shift the cursor.
func (t *Term) syncPreeditAnchor(l *Flayer) {
	if t.preedit.l != l {
		return
	}
	r := &l.text.rasp
	t.preedit.p0 = l.p0
	t.preedit.p1 = l.p1
	t.preedit.local = l.p1-l.p0 > 2*maxIMEContext || r.contig(l.p0, l.p1, true) < l.p1-l.p0
}

// shiftPreeditGrow keeps an active preedit in a shell window anchored across
// host-inserted text (such as a PTY echo of a prior IMECommit) instead of
// canceling composition.
func (t *Term) shiftPreeditGrow(m, pos, n int) {
	l := t.preedit.l
	if l == nil || l.text.tag != m || !l.text.shell {
		return
	}
	if pos <= t.preedit.p0 {
		t.preedit.p0 += n
		t.preedit.p1 += n
	} else if pos < t.preedit.p1 {
		t.preedit.p1 += n
	}
	r := &l.text.rasp
	t.preedit.local = t.preedit.p1-t.preedit.p0 > 2*maxIMEContext || r.contig(t.preedit.p0, t.preedit.p1, true) < t.preedit.p1-t.preedit.p0
}

// shiftPreeditCut keeps an active preedit in a shell window anchored across
// host-deleted text (such as scrollback trimming or Tshellcut).
func (t *Term) shiftPreeditCut(m, pos, n int) {
	l := t.preedit.l
	if l == nil || l.text.tag != m || !l.text.shell {
		return
	}
	shift := func(p int) int {
		if p <= pos {
			return p
		}
		if p <= pos+n {
			return pos
		}
		return p - n
	}
	t.preedit.p0 = shift(t.preedit.p0)
	t.preedit.p1 = shift(t.preedit.p1)
	r := &l.text.rasp
	t.preedit.local = t.preedit.p1-t.preedit.p0 > 2*maxIMEContext || r.contig(t.preedit.p0, t.preedit.p1, true) < t.preedit.p1-t.preedit.p0
}

// IMECommit clears any active preedit, optionally deletes delBefore runes
// before the selection and delAfter runes after it (along with any existing
// selection), and inserts text.
func (t *Term) IMECommit(delBefore, delAfter int, text string) {
	t.dismissPopup()
	t.ClearPreedit()
	text = strings.ReplaceAll(text, "\x00", "")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if km, ok := t.mode.(keyMode); ok {
		if delBefore == 0 && delAfter == 0 && text != "" {
			km.typeText(t, text)
			t.pump()
		}
		return
	}
	if delBefore > 0 || delAfter > 0 {
		t.kbdq = append(t.kbdq, keystroke{
			iscmd:     true,
			delBefore: delBefore,
			delAfter:  delAfter,
		})
	} else if text == "" && t.which != nil && t.which.p0 < t.which.p1 {
		t.kbdq = append(t.kbdq, keystroke{
			iscmd:     true,
			delBefore: 0,
			delAfter:  0,
			delSel:    true,
		})
	}
	for _, r := range text {
		t.kbdq = append(t.kbdq, keystroke{r: r})
	}
	t.pump()
}

// IMEState returns the surrounding text, selection, and preedit state of the
// current window for an input method.
func (t *Term) IMEState() IMESnippet {
	l := t.which
	if l == nil {
		return IMESnippet{}
	}
	r := &l.text.rasp
	if t.preedit.l == l {
		pre := t.preedit.runes
		if t.preedit.local {
			return IMESnippet{
				Start:     0,
				End:       len(pre),
				Text:      string(pre),
				Sel0:      t.preedit.sel0,
				Sel1:      t.preedit.sel1,
				Composing: true,
				Comp0:     0,
				Comp1:     len(pre),
			}
		}
		p0 := min(max(t.preedit.p0, 0), r.nrunes)
		p1 := min(max(t.preedit.p1, p0), r.nrunes)
		lo := r.loadedBefore(p0, p0-maxIMEContext)
		hi := p1 + r.contig(p1, min(p1+maxIMEContext, r.nrunes), true)
		var b strings.Builder
		if lo < p0 {
			for _, c := range t.load(r, lo, p0) {
				b.WriteRune(c)
			}
		}
		for _, c := range pre {
			b.WriteRune(c)
		}
		if p1 < hi {
			for _, c := range t.load(r, p1, hi) {
				b.WriteRune(c)
			}
		}
		compEnd := p0 + len(pre)
		return IMESnippet{
			Start:     lo,
			End:       compEnd + (hi - p1),
			Text:      b.String(),
			Sel0:      p0 + t.preedit.sel0,
			Sel1:      p0 + t.preedit.sel1,
			Composing: true,
			Comp0:     p0,
			Comp1:     compEnd,
		}
	}
	p0, p1 := l.p0, l.p1
	if p1-p0 > 2*maxIMEContext || r.contig(p0, p1, true) < p1-p0 {
		// The selection is too large for surrounding text or spans
		// unloaded text; report an empty local snippet so the selection
		// stays within it.
		return IMESnippet{}
	}
	lo := r.loadedBefore(p0, p0-maxIMEContext)
	hi := p1 + r.contig(p1, min(p1+maxIMEContext, r.nrunes), true)
	var text string
	if lo < hi {
		text = string(t.load(r, lo, hi))
	}
	return IMESnippet{
		Start: lo,
		End:   hi,
		Text:  text,
		Sel0:  p0,
		Sel1:  p1,
	}
}

// loadedBefore returns the smallest offset in [max(minLo, 0), p] such that
// every rune in [lo, p) is present in r.
func (r *Rasp) loadedBefore(p, minLo int) int {
	minLo = max(minLo, 0)
	if p <= minLo {
		return p
	}
	lo := 0
	off := 0
	for s := r.sect; s != nil && off < p; s = s.next {
		end := off + s.nrunes
		if s.text == nil {
			lo = min(end, p)
		}
		off = end
	}
	if off < p {
		return p
	}
	return max(lo, minLo)
}
