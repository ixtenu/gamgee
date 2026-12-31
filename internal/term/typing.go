package term

import (
	"image"
	"strings"
	"unicode/utf8"

	"github.com/ixtenu/gamgee/internal/frame"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/proto"
)

// A keystroke is one thing from the keyboard queue: a rune to insert or a
// command to run.  Chords put commands on the queue too, so that they wait
// their turn behind what was typed before them.
type keystroke struct {
	r         rune
	iscmd     bool
	cmd       keys.Command
	arg       string
	target    keys.Target
	pt        image.Point  // where the pointer was, for target Mouse
	chord     int          // the gesture of the chord that queued cmd; 0 if no chord did
	quit      bool         // in place of cmd: ask the host to end; see Quit
	say       bool         // in place of cmd: show arg in the command window; see Message
	then      func([]File) // in place of cmd: call back; see Then
	delBefore int          // in place of cmd: delete runes before p0 (and selection)
	delAfter  int          // and runes after p1
	delSel    bool         // delete the current selection (for empty IME commit)
	pasted    bool         // text came from a bracketed paste: skip autoindent
}

// KeyBound reports whether k has a binding (or is handled by the active
// keyboard mode, such as a keyboard-opened menu, pick, or sweep).
func (t *Term) KeyBound(k keys.Key) bool {
	if km, ok := t.mode.(keyMode); ok && km.wantsKey(k) {
		return true
	}
	_, ok := t.keys.Lookup(k)
	return ok
}

// Key reports a key press.  It returns false if the key has no binding, in
// which case the front end should let the key type its character.
func (t *Term) Key(k keys.Key) bool {
	a, ok := t.keys.Lookup(k)
	if ok && a.Raw == 0 && a.Command == keys.Redraw {
		t.triggerRedraw()
		return true
	}
	if km, ok := t.mode.(keyMode); ok && km.wantsKey(k) {
		km.key(t, k)
		t.pump()
		return true
	}
	if !ok {
		return false
	}
	if a.Raw == 0 && a.Command == keys.Suspend {
		t.triggerSuspend()
		return true
	}
	if a.Raw == 0 && (a.Command == keys.Interrupt || a.Command == keys.Snarf) {
		if t.hostInterruptible() {
			t.triggerInterrupt()
			return true
		}
		if tx := t.shellInterruptTarget(t.which, a.Command); tx != nil {
			t.triggerShellInterrupt(tx)
			return true
		}
	}
	t.dismissPopup()
	t.ClearPreedit()
	if a.Raw != 0 {
		t.kbdq = append(t.kbdq, keystroke{r: a.Raw})
	} else {
		t.kbdq = append(t.kbdq, keystroke{iscmd: true, cmd: a.Command, arg: a.Arg})
	}
	t.pump()
	return true
}

// Type reports text typed at the keyboard.
func (t *Term) Type(s string) {
	if km, ok := t.mode.(keyMode); ok {
		km.typeText(t, s)
		t.pump()
		return
	}
	t.dismissPopup()
	t.ClearPreedit()
	for _, r := range s {
		if r == 0 {
			continue
		}
		if r == '\r' {
			r = '\n'
		}
		t.kbdq = append(t.kbdq, keystroke{r: r})
	}
	t.pump()
}

// PasteText inserts literal text delivered by a terminal bracketed paste.
// CR LF and bare CR are normalized to LF, NULs are dropped, and autoindent is
// suppressed for pasted newlines.
func (t *Term) PasteText(s string) {
	if _, ok := t.mode.(keyMode); ok {
		return
	}
	t.dismissPopup()
	t.ClearPreedit()
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == 0 {
			continue
		}
		if r == '\r' {
			if i+1 < len(runes) && runes[i+1] == '\n' {
				i++
			}
			r = '\n'
		}
		t.kbdq = append(t.kbdq, keystroke{r: r, pasted: true})
	}
	t.pump()
}

// Command runs text as a sam command, as if it had been typed on a line of its
// own in the command window.
func (t *Term) Command(text string) {
	t.dismissPopup()
	t.ClearPreedit()
	t.kbdq = append(t.kbdq, keystroke{iscmd: true, cmd: keys.SendText, arg: text})
	t.pump()
}

// RunCommand runs text as a sam command without inserting it into the command
// window, as { cmd = "..." } bindings do.
func (t *Term) RunCommand(text string) {
	t.dismissPopup()
	t.ClearPreedit()
	t.kbdq = append(t.kbdq, keystroke{iscmd: true, cmd: keys.Cmd, arg: text})
	t.pump()
}

// Quit asks the host to end, as a front end does when the user closes its
// window.  The host ends as it does for q, unless files have unwritten changes:
// the first time, it says so in the command window and goes on; if asked again
// with nothing changed since, it saves them under the state directory, to be
// opened again next time, and ends.  Either way the request waits behind what
// was typed before it, so that the host knows of all of it, and is sent once
// the host is free.
func (t *Term) Quit() {
	t.dismissPopup()
	t.ClearPreedit()
	if _, ok := t.mode.(keyMode); ok {
		t.mode = nil
		t.menu = nil
		t.sweep = nil
		t.setcursor(t.cursor)
	}
	t.kbdq = append(t.kbdq, keystroke{iscmd: true, quit: true})
	t.pump()
}

// Message shows text, one line, in the command window, where the host puts its
// complaints.  A complaint starts with ?, as the host's do.  A front end uses
// it for what goes wrong on its side, such as text that "open" cannot open.
// The line waits behind what was typed before it, and a long one is cut short.
func (t *Term) Message(text string) {
	const longest = 1000 // bytes; a message to the host holds twice that
	if len(text) > longest {
		n := longest
		for n > 0 && !utf8.RuneStart(text[n]) {
			n--
		}
		text = text[:n] + "…"
	}
	t.kbdq = append(t.kbdq, keystroke{iscmd: true, say: true, arg: text})
	t.pump()
}

// Then calls fn once the host has run every command queued before it and the
// terminal has read what came of them, and before anything queued after it is
// sent.  fn is given the files open at that point.  It must not call back into
// the Term.  It is not called if the host ends first.
func (t *Term) Then(fn func(files []File)) {
	t.kbdq = append(t.kbdq, keystroke{iscmd: true, then: fn})
	t.pump()
}

// Busy reports whether the terminal has input it has not yet been able to pass
// on, or is waiting for the host to finish with what it has.
func (t *Term) Busy() bool {
	return len(t.kbdq) > 0 || t.hostlock != 0
}

// typing handles what is at the head of the keyboard queue: a run of typed
// text, or one command.  It leaves the queue alone, and blocks the keyboard, if
// the host or the file is busy.
func (t *Term) typing(l *Flayer) {
	tx := l.text
	if t.hostlock != 0 || tx.lock != 0 || !t.bound(l) {
		t.kbdblock()
		return
	}
	k := t.kbdq[0]
	if k.iscmd && (k.cmd == keys.SendText || k.cmd == keys.Send) {
		usesCmd := k.cmd == keys.SendText
		if k.cmd == keys.Send {
			target := l
			if k.target == keys.Mouse {
				target = t.flwhich(k.pt)
			}
			usesCmd = target != nil && !target.text.shell
		}
		if usesCmd && (t.cmd.lock != 0 || t.cmd.tag == Untagged) {
			t.kbdblock()
			return
		}
	}
	if !t.chordedit.follows(k) {
		// Anything else in between, and the edit stands.
		t.chordedit = chordEdit{}
	}
	if k.then != nil {
		// Not a key, and nothing for the host: the host is not locked,
		// so it has answered all that went before.
		t.kbdq = t.kbdq[1:]
		k.then(t.Files())
		return
	}
	t.dismissPopup()
	if !k.iscmd || k.cmd != keys.LineUp && k.cmd != keys.LineDown &&
		k.cmd != keys.SelectLineUp && k.cmd != keys.SelectLineDown {
		// Typing, or any other key, sets a new target offset for Up and
		// Down.
		l.cleargoal()
	}
	a := l.p0
	if a != l.p1 && !(k.iscmd && k.target == keys.Mouse) {
		switch {
		case !k.iscmd || k.cmd == keys.Tab:
			// Typing replaces the selection.  Cut it first; if
			// filling the window asks the host for text, the key
			// stays queued until the file unlocks.
			t.flushtyping(true)
			t.cut(tx, tx.front, keep, true)
			t.syncPreeditAnchor(l)
			if t.hostlock != 0 || tx.lock != 0 {
				t.kbdblock()
				return
			}
			a = l.p0
		case k.cmd == keys.DelBS || k.cmd == keys.Del || k.cmd == keys.DelWord || k.cmd == keys.DelWordFwd || k.cmd == keys.DelBol:
			// Delete only the selection (unlike sam's Backspace,
			// Delete, ^W, and ^U, which delete past it).
			t.kbdq = t.kbdq[1:]
			t.flushtyping(true)
			t.cut(tx, tx.front, keep, true)
			return
		}
	}

	var buf []rune
	pasted := false
	for len(t.kbdq) > 0 && len(buf) < 100 {
		k = t.kbdq[0]
		if k.iscmd {
			if k.cmd != keys.Tab || k.target == keys.Mouse || len(buf) > 0 {
				break
			}
			// Turn a tab into the runes it types, now that the text
			// before it is in place.
			t.kbdq = append(t.tabrunes(tx, a), t.kbdq[1:]...)
			continue
		}
		if len(buf) > 0 && k.pasted != pasted {
			break
		}
		pasted = k.pasted
		t.kbdq = t.kbdq[1:]
		buf = append(buf, k.r)
		if k.r == '\n' {
			break
		}
	}
	if len(buf) > 0 {
		if tx.shell {
			flags := 0
			if a == tx.rasp.nrunes {
				flags |= proto.ShellTypeAtEnd
				l.startfollow()
			}
			if pasted {
				flags |= proto.ShellTypePasted
			}
			tx.lock++
			t.outShellType(tx.tag, a, flags, buf)
			return
		}
		if t.typestart < 0 {
			t.typestart = a
		}
		if t.typeesc < 0 {
			t.typeesc = a
		}
		t.hgrow(tx.tag, a, len(buf), false)
		tx.lock++ // pretend we Trequest'ed for hdatarune
		t.hdatarune(tx.tag, a, buf)
		a += len(buf)
		l.p0 = a
		l.p1 = a
		l.selback = false
		t.typeend = a
		last := buf[len(buf)-1]
		if tx.indent && last == '\n' && tx != &t.cmd && !pasted {
			a = t.autoindent(l, a)
		}
		t.syncPreeditAnchor(l)
		if last == '\n' || t.typeend-t.typestart > 100 {
			t.flushtyping(false)
		}
		t.onethird(l, a)
		return
	}

	t.kbdq = t.kbdq[1:]
	if k.target == keys.Mouse {
		l = t.flwhich(k.pt)
		if l == nil || l.text.lock != 0 || !t.bound(l) {
			return
		}
	}
	t.command(l, k)
}

var (
	iCluster = []rune{'i'}
	wCluster = []rune{'W'}
)

// tabrunes returns what a tab typed at a inserts: a tab, or the spaces that
// reach the next tab stop if the file expands tabs.
func (t *Term) tabrunes(tx *Text, a int) []keystroke {
	if !tx.expand {
		return []keystroke{{r: '\t'}}
	}
	bol := t.linestart(&tx.rasp, a)
	line := t.load(&tx.rasp, bol, a)
	zero := 0
	mono := false
	if t.m != nil {
		zero = t.m.Advance(zeroCluster)
		mono = zero > 0 &&
			t.m.Advance(spaceCluster) == zero &&
			t.m.Advance(iCluster) == zero &&
			t.m.Advance(wCluster) == zero
	}
	col := 0
	frame.EachCluster(line, func(start, end int) bool {
		cluster := line[start:end]
		if len(cluster) == 1 && cluster[0] == '\t' {
			col += tx.tab - col%tx.tab
		} else if mono {
			col += max((t.m.Advance(cluster)+zero/2)/zero, 1)
		} else {
			col++
		}
		return true
	})
	ks := make([]keystroke, tx.tab-col%tx.tab)
	for i := range ks {
		ks[i].r = ' '
	}
	return ks
}

// delbs returns the start of what Backspace deletes before position a in tx:
// the grapheme cluster before a, or, when expand is enabled and a lies in
// leading indentation immediately after a space, the spaces back to the
// previous tab stop (stopping at any preceding tab).
func (t *Term) delbs(tx *Text, a int) int {
	r := &tx.rasp
	if !tx.expand || tx.tab <= 1 || a <= 0 || !t.have(r, a-1) || t.raspc(r, a-1) != ' ' {
		return t.prevcluster(r, a)
	}
	if a < r.nrunes && t.nextcluster(r, a-1) != a {
		return t.prevcluster(r, a)
	}
	bol := a - 1
	for bol > 0 {
		if !t.have(r, bol-1) {
			return t.prevcluster(r, a)
		}
		c := t.raspc(r, bol-1)
		if c == '\n' {
			break
		}
		if c != ' ' && c != '\t' {
			return t.prevcluster(r, a)
		}
		bol--
	}
	line := t.load(r, bol, a)
	col := 0
	for _, c := range line {
		if c == '\t' {
			col += tx.tab - col%tx.tab
		} else {
			col++
		}
	}
	target := ((col - 1) / tx.tab) * tx.tab
	p := a
	for col > target && p > bol && line[p-bol-1] == ' ' {
		p--
		col--
	}
	return p
}

// lineNavReq records an in-flight Tline query for a window so hline can finish
// moving or extending the selection once the host reports the target offset.
type lineNavReq struct {
	l         *Flayer
	kind      int
	extend    bool
	hasGoal   bool
	goal      int
	localGoal int
	stale     bool
}

func clearLineNavs(tx *Text, l *Flayer) {
	if tx == nil {
		return
	}
	for i := range tx.linenavs {
		if tx.linenavs[i].l == l {
			tx.linenavs[i].stale = true
		}
	}
}

// outline asks the host for a line boundary when local scanning hits an
// unloaded rasp hole.
func (t *Term) outline(l *Flayer, p, kind int, extend, hasGoal bool, goal, localGoal int) {
	tx := l.text
	tx.linenavs = append(tx.linenavs, lineNavReq{
		l:         l,
		kind:      kind,
		extend:    extend,
		hasGoal:   hasGoal,
		goal:      goal,
		localGoal: localGoal,
	})
	tx.lock++
	t.outTsls(proto.Tline, tx.tag, p, kind)
}

// hline finishes a pending Tline navigation request once the host answers.
func (t *Term) hline(m, target, flags int) {
	if !t.havetext(m) {
		return
	}
	tx := t.whichtext(m)
	if tx.lock != 0 {
		tx.lock--
	}
	if len(tx.linenavs) == 0 {
		return
	}
	req := tx.linenavs[0]
	tx.linenavs = tx.linenavs[1:]
	if len(tx.linenavs) == 0 {
		tx.linenavs = nil
	}
	l := req.l
	if req.stale || !l.open {
		return
	}
	found := flags&proto.LineFound != 0
	target = min(max(target, 0), tx.rasp.nrunes)
	switch req.kind {
	case proto.LineBol, proto.LineEol:
		t.moveto(l, target)
	case proto.LinePrev, proto.LineNext:
		goal := req.goal
		if !req.hasGoal {
			if flags&proto.LineAtBol != 0 {
				goal = req.localGoal
			} else {
				goal = 0
			}
		}
		a := target
		pend := false
		if !found {
			if req.extend {
				a = l.selactive()
			} else if req.kind == proto.LinePrev {
				a = l.p0
			} else {
				a = l.p1
			}
		} else if goal > 0 {
			a, pend = t.tox(tx, target, goal)
		}
		if req.extend {
			t.selectto(l, l.selanchor(), a)
		} else {
			t.moveto(l, a)
		}
		l.goal, l.goalat, l.goalpend, l.goalextend = goal, a, pend, req.extend
	}
}

// updown moves the cursor, or the active end of the selection when extend is
// true, in l to the line above or below, at the same horizontal offset.
// Offsets are measured with the terminal's Measurer and the file's tab stops,
// matching how package frame lays out an unwrapped line, so movement goes
// straight up and down across tabs, wide characters, and proportional fonts.
// Consecutive vertical moves aim for the offset the first started from, so that
// a line too short to reach it, or a character or tab that spans it, does not
// shift the cursor sideways for good.
func (t *Term) updown(l *Flayer, up, extend bool) {
	tx := l.text
	r := &tx.rasp
	anchor := 0
	a := l.p0
	if extend {
		anchor, a = l.selanchor(), l.selactive()
	} else if !up {
		a = l.p1
	}
	bol := t.linestart(r, a)
	bolHole := bol > 0 && !t.have(r, bol-1)
	hasGoal := l.goalat == a && (extend || l.p0 == l.p1)
	goal := l.goal
	localGoal := 0
	pend := false
	if !hasGoal {
		localGoal = t.xoffset(tx, bol, a)
		if !bolHole || bol == l.origin {
			goal = localGoal
		} else {
			goal = 0
		}
	}
	if up {
		if bolHole {
			t.outline(l, bol, proto.LinePrev, extend, hasGoal, goal, localGoal)
			return
		}
		if bol > 0 {
			prevbol := t.linestart(r, bol-1)
			if prevbol > 0 && !t.have(r, prevbol-1) {
				t.outline(l, bol, proto.LinePrev, extend, true, goal, goal)
				return
			}
			a, pend = t.tox(tx, prevbol, goal)
		}
	} else {
		eol := a
		eolHole := false
		for eol < r.nrunes {
			if !t.have(r, eol) {
				eolHole = true
				break
			}
			if t.raspc(r, eol) == '\n' {
				break
			}
			eol++
		}
		if eolHole {
			t.outline(l, eol, proto.LineNext, extend, true, goal, goal)
			return
		}
		if eol < r.nrunes {
			a, pend = t.tox(tx, eol+1, goal)
		}
	}
	if extend {
		t.selectto(l, anchor, a)
	} else {
		t.moveto(l, a)
	}
	l.goal, l.goalat, l.goalpend, l.goalextend = goal, a, pend, extend
}

// linestart returns the start of the line that holds position a, or of as much
// of it as the terminal holds.
func (t *Term) linestart(r *Rasp, a int) int {
	for a > 0 && t.have(r, a-1) && t.raspc(r, a-1) != '\n' {
		a--
	}
	return a
}

// xoffset returns the horizontal offset at which position p of tx is shown,
// given bol, the start of its line.
func (t *Term) xoffset(tx *Text, bol, p int) int {
	if p <= bol {
		return 0
	}
	r := &tx.rasp
	tab := max(tx.tab*t.m.Advance(zeroCluster), 1)
	space := t.m.Advance(spaceCluster)
	// Include the rest of any cluster containing p so a mid-cluster
	// position measures to its cluster's left edge, matching Frame.PointOf.
	end := p
	if p < r.nrunes && t.have(r, p) {
		_, hi := t.clusterSpan(r, p)
		end = max(end, hi)
	}
	line := t.load(r, bol, end)
	target := p - bol
	x := 0
	frame.EachCluster(line, func(c0, c1 int) bool {
		if c1 > target {
			return false
		}
		x = t.nextx(x, line[c0:c1], tab, space)
		return true
	})
	return x
}

// loadedLine returns the end of the contiguous loaded text starting at bol up
// to the first '\n', a hole, or the end of r, along with whether it stopped at
// a hole.
func loadedLine(r *Rasp, bol int) (end int, hole bool) {
	p := 0
	s := r.sect
	for ; s != nil && p+s.nrunes <= bol; s = s.next {
		p += s.nrunes
	}
	cur := bol
	for s != nil {
		if s.text == nil {
			return cur, true
		}
		for i := cur - p; i < s.nrunes; i++ {
			if s.text[i] == '\n' {
				return p + i, false
			}
		}
		p += s.nrunes
		cur = p
		s = s.next
	}
	return cur, false
}

// tox returns the position on the line of tx that starts at bol that is closest
// to horizontal offset goal: before a tab that spans goal, on the nearer side
// of any other grapheme cluster that spans goal (stopping before it on a tie),
// and at the end of a line too short to reach it.  hole reports whether the
// search stopped at unloaded text before reaching goal or the end of the line.
func (t *Term) tox(tx *Text, bol, goal int) (int, bool) {
	if goal <= 0 {
		return bol, false
	}
	r := &tx.rasp
	end, hitHole := loadedLine(r, bol)
	line := t.load(r, bol, end)
	tab := max(tx.tab*t.m.Advance(zeroCluster), 1)
	space := t.m.Advance(spaceCluster)
	p, x := bol, 0
	stopped := false
	frame.EachCluster(line, func(c0, c1 int) bool {
		cluster := line[c0:c1]
		nx := t.nextx(x, cluster, tab, space)
		if nx > goal {
			if !(len(cluster) == 1 && cluster[0] == '\t') && nx-goal < goal-x {
				p = bol + c1
			}
			stopped = true
			return false
		}
		x = nx
		p = bol + c1
		return true
	})
	return p, !stopped && hitHole
}

// nextx returns the horizontal offset after cluster starting at x, with tab
// stops every tab units and a tab at least space wide, as in package frame.
func (t *Term) nextx(x int, cluster []rune, tab, space int) int {
	if len(cluster) == 1 && cluster[0] == '\t' {
		stop := x + tab
		stop -= stop % tab
		if stop-x < space {
			stop = x + space
		}
		return stop
	}
	return x + t.m.Advance(cluster)
}

// prevcluster returns the start of the grapheme cluster containing a-1, or a-1
// if the surrounding text is not loaded.
func (t *Term) prevcluster(r *Rasp, a int) int {
	if a <= 0 {
		return 0
	}
	if !t.have(r, a-1) {
		return a - 1
	}
	c := t.raspc(r, a-1)
	if c == '\n' || c == '\r' || c == '\t' {
		return a - 1
	}
	if c < 0x80 && (a == 1 || (t.have(r, a-2) && t.raspc(r, a-2) < 0x80)) {
		return a - 1
	}
	lo, hi := t.clusterSpan(r, a-1)
	span := t.load(r, lo, hi)
	return lo + frame.PrevCluster(span, a-lo)
}

// nextcluster returns the end of the grapheme cluster containing a, or a+1 if
// the surrounding text is not loaded.
func (t *Term) nextcluster(r *Rasp, a int) int {
	if a >= r.nrunes {
		return r.nrunes
	}
	if !t.have(r, a) {
		return a + 1
	}
	c := t.raspc(r, a)
	if c == '\n' || c == '\r' || c == '\t' {
		return a + 1
	}
	if c < 0x80 &&
		(a+1 == r.nrunes || (t.have(r, a+1) && t.raspc(r, a+1) < 0x80)) &&
		(a == 0 || (t.have(r, a-1) && t.raspc(r, a-1) < 0x80)) {
		return a + 1
	}
	lo, hi := t.clusterSpan(r, a)
	span := t.load(r, lo, hi)
	return lo + frame.NextCluster(span, a-lo)
}

// clusterSpan returns a contiguous loaded range [lo, hi) containing idx whose
// endpoints are grapheme cluster boundaries (or a rasp hole, or the scan
// limit).
func (t *Term) clusterSpan(r *Rasp, idx int) (lo, hi int) {
	const limit = 256
	lo = idx
	cur := t.raspc(r, idx)
	for lo > 0 && idx-lo < limit && t.have(r, lo-1) {
		prev := t.raspc(r, lo-1)
		if prev == '\n' || prev == '\r' || prev == '\t' {
			break
		}
		if prev < 0x80 && cur < 0x80 {
			break
		}
		lo--
		cur = prev
	}
	hi = idx + 1
	cur = t.raspc(r, idx)
	for hi < r.nrunes && hi-idx < limit && t.have(r, hi) {
		next := t.raspc(r, hi)
		if next == '\n' || next == '\r' || next == '\t' {
			break
		}
		if cur < 0x80 && next < 0x80 {
			break
		}
		hi++
		cur = next
	}
	return lo, hi
}

// clusterIsWord reports whether the grapheme cluster covering [p, end) in r is
// a word cluster, judged by the cluster's base rune using sam's alnum rule.
func (t *Term) clusterIsWord(r *Rasp, p, end int) bool {
	if p >= end {
		return false
	}
	c := t.raspc(r, p)
	// If p fell inside a multi-rune cluster (for example, from a
	// rune-offset command address), inspect the cluster's base rune
	// instead.
	if c >= 0x80 && p > 0 && t.have(r, p-1) {
		if base := t.prevcluster(r, end); base < p {
			c = t.raspc(r, base)
		}
	}
	return alnum(c)
}

// wordleft moves backward from p in r across any non-word grapheme clusters
// (including newlines) and then across one word, returning the new position and
// whether the scan stopped at unloaded text before finding a word.
func (t *Term) wordleft(r *Rasp, p int) (pos int, hitHole bool) {
	for p > 0 {
		if !t.have(r, p-1) {
			return p, true
		}
		prev := t.prevcluster(r, p)
		if t.clusterIsWord(r, prev, p) {
			break
		}
		p = prev
	}
	for p > 0 {
		if !t.have(r, p-1) {
			return p, false
		}
		prev := t.prevcluster(r, p)
		if !t.clusterIsWord(r, prev, p) {
			break
		}
		p = prev
	}
	return p, false
}

// wordright moves forward from p in r across any non-word grapheme clusters
// (including newlines) and then across one word, returning the new position.
func (t *Term) wordright(r *Rasp, p int) int {
	for p < r.nrunes && t.have(r, p) {
		next := t.nextcluster(r, p)
		if t.clusterIsWord(r, p, next) {
			break
		}
		p = next
	}
	for p < r.nrunes && t.have(r, p) {
		next := t.nextcluster(r, p)
		if !t.clusterIsWord(r, p, next) {
			break
		}
		p = next
	}
	return p
}

// delwordfwd returns the end of what DelWordFwd deletes after position p in r.
// It mirrors ctlw: if p is at a newline, it deletes just that newline;
// otherwise it skips any non-word grapheme clusters up to the next newline
// (stopping before the newline) and then any following word clusters, stopping
// at the end of the file or at unloaded text.
func (t *Term) delwordfwd(r *Rasp, p int) int {
	if p >= r.nrunes || !t.have(r, p) {
		return p
	}
	if t.raspc(r, p) == '\n' {
		return p + 1
	}
	for p < r.nrunes && t.have(r, p) {
		if t.raspc(r, p) == '\n' {
			return p
		}
		next := t.nextcluster(r, p)
		if t.clusterIsWord(r, p, next) {
			break
		}
		p = next
	}
	for p < r.nrunes && t.have(r, p) {
		next := t.nextcluster(r, p)
		if !t.clusterIsWord(r, p, next) {
			break
		}
		p = next
	}
	return p
}

// autoindent, called after a newline has been typed at a-1, types the white
// space that begins the line before it.
func (t *Term) autoindent(l *Flayer, a int) int {
	tx := l.text
	bol := a - 1
	for bol > 0 && t.have(&tx.rasp, bol-1) && t.raspc(&tx.rasp, bol-1) != '\n' {
		bol--
	}
	var ws []rune
	for p := bol; p < a-1 && len(ws) < 100; p++ {
		c := t.raspc(&tx.rasp, p)
		if c != ' ' && c != '\t' {
			break
		}
		ws = append(ws, c)
	}
	if len(ws) == 0 {
		return a
	}
	t.hgrow(tx.tag, a, len(ws), false)
	tx.lock++
	t.hdatarune(tx.tag, a, ws)
	a += len(ws)
	l.p0 = a
	l.p1 = a
	t.typeend = a
	return a
}

// have reports whether the terminal holds the rune at p.
func (t *Term) have(r *Rasp, p int) bool {
	return r.contig(p, p+1, true) == 1
}

// trimtyping updates the buffered typing bounds after a local cut ends at pos.
func (t *Term) trimtyping(pos int) {
	if t.typeesc >= pos {
		t.typeesc = pos
	}
	if t.typestart >= 0 {
		if t.typestart >= pos {
			t.typestart = pos
		}
		t.typeend = pos
		if t.typestart == t.typeend {
			t.typestart = -1
			t.typeend = -1
			t.modified = false
		}
	}
}

// command runs a key or chord command in l, whose file is not locked.
func (t *Term) command(l *Flayer, k keystroke) {
	tx := l.text
	w := t.windex(tx, l)
	a := l.p0
	r := &tx.rasp
	if k.quit {
		t.flushtyping(false)
		t.outT0(proto.Tquit)
		t.setlock()
		return
	}
	if k.say {
		t.flushtyping(false)
		t.sendMessage(k.arg)
		return
	}
	if k.delBefore > 0 || k.delAfter > 0 || k.delSel {
		p0 := max(l.p0-k.delBefore, 0)
		p1 := min(l.p1+k.delAfter, r.nrunes)
		if p0 < p1 {
			if tx.shell {
				tx.lock++
				t.outShellCut(tx.tag, p0, p1, 0)
			} else if t.typestart >= 0 && t.typestart <= p0 && p1 == t.typeend {
				l.p0, l.p1 = p0, p1
				t.hcut(tx.tag, p0, p1-p0)
				// Shrink the typing run before hcheck: deleting
				// text can pull an unloaded rasp hole into view
				// and make hcheck send Trequest, which flushes
				// [typestart, typeend).
				t.trimtyping(l.p0)
				t.hcheck(tx.tag)
			} else {
				t.flushtyping(true)
				l.p0, l.p1 = p0, p1
				t.cut(tx, w, discard, true)
			}
			t.syncPreeditAnchor(l)
		}
		return
	}
	switch k.cmd {
	case keys.None:

	case keys.ScrollDown:
		// By a window, less a line to keep one's place by.
		t.flushtyping(false)
		t.scrollby(l, max(l.f.MaxLines-1, 1))

	case keys.ScrollUp:
		t.flushtyping(false)
		t.scrollby(l, -max(l.f.MaxLines-1, 1))

	case keys.ScrollUpLine:
		t.scrollby(l, -1)

	case keys.ScrollDownLine:
		t.scrollby(l, 1)

	case keys.CharLeft:
		t.flushtyping(true)
		if a == l.p1 && a > 0 {
			a = t.prevcluster(r, a)
		}
		t.moveto(l, a)

	case keys.CharRight:
		t.flushtyping(true)
		if a != l.p1 {
			a = l.p1
		} else if a < r.nrunes {
			a = t.nextcluster(r, a)
		}
		t.moveto(l, a)

	case keys.WordLeft:
		t.flushtyping(true)
		p, hitHole := t.wordleft(r, a)
		if hitHole {
			t.flsetselect(l, p, p)
			if p == l.origin {
				t.scrollby(l, -1)
			} else {
				t.show(l, p-1)
			}
			if l.text != &t.cmd {
				t.outcmd()
			}
		} else {
			t.moveto(l, p)
		}

	case keys.WordRight:
		t.flushtyping(true)
		t.moveto(l, t.wordright(r, l.p1))

	case keys.SelectCharLeft:
		t.flushtyping(true)
		anchor, active := l.selanchor(), l.selactive()
		if active > 0 {
			active = t.prevcluster(r, active)
		}
		t.selectto(l, anchor, active)

	case keys.SelectCharRight:
		t.flushtyping(true)
		anchor, active := l.selanchor(), l.selactive()
		if active < r.nrunes {
			active = t.nextcluster(r, active)
		}
		t.selectto(l, anchor, active)

	case keys.Eol:
		t.flushtyping(true)
		a = l.p1
		hitHole := false
		for a < r.nrunes {
			if !t.have(r, a) {
				hitHole = true
				break
			}
			if t.raspc(r, a) == '\n' {
				break
			}
			a++
		}
		if hitHole {
			t.outline(l, a, proto.LineEol, false, false, 0, 0)
		} else {
			t.moveto(l, a)
		}

	case keys.Bol:
		t.flushtyping(true)
		hitHole := false
		for a > 0 {
			if !t.have(r, a-1) {
				hitHole = true
				break
			}
			if t.raspc(r, a-1) == '\n' {
				break
			}
			a--
		}
		if hitHole {
			t.outline(l, a, proto.LineBol, false, false, 0, 0)
		} else {
			t.moveto(l, a)
		}

	case keys.LineUp, keys.LineDown:
		t.flushtyping(true)
		t.updown(l, k.cmd == keys.LineUp, false)

	case keys.SelectLineUp, keys.SelectLineDown:
		t.flushtyping(true)
		t.updown(l, k.cmd == keys.SelectLineUp, true)

	case keys.Jump:
		cl := &t.cmd.l[t.cmd.front]
		if t.which == cl {
			if t.flast != nil && t.flast.open {
				t.current(t.flast)
			} else if t.work != nil && t.work.open {
				t.current(t.work)
			}
			break
		}
		t.flast = t.which
		t.current(cl)
		t.flushtyping(false)
		t.flsetselect(cl, t.cmd.rasp.nrunes, t.cmd.rasp.nrunes)
		t.center(cl, t.cmd.rasp.nrunes)

	case keys.Escape:
		if l == t.which && t.typeesc >= 0 {
			// Normally the typing began before the cursor, but be
			// sure: a selection that runs backwards breaks
			// everything after.
			l.p0 = min(t.typeesc, a)
			l.p1 = max(t.typeesc, a)
			t.flushtyping(true)
		} else {
			t.flushtyping(false)
		}
		for i := range tx.l {
			if tx.l[i].open {
				t.flsetselect(&tx.l[i], tx.l[i].p0, tx.l[i].p1)
			}
		}
		if tx != &t.cmd {
			t.outcmd()
		}

	case keys.DelWord, keys.DelWordFwd, keys.DelBol, keys.DelBS, keys.Del:
		if a != l.p1 {
			t.flushtyping(true)
			t.cut(tx, w, keep, true)
			return
		}
		p0, p1 := a, a
		switch k.cmd {
		case keys.DelBS:
			p0 = t.delbs(tx, a)
		case keys.Del:
			p1 = t.nextcluster(r, a)
		case keys.DelWord:
			if a > l.origin {
				p0 = t.ctlw(r, l.origin, a)
			}
		case keys.DelWordFwd:
			p1 = t.delwordfwd(r, a)
		case keys.DelBol:
			if a > l.origin {
				p0 = t.ctlu(r, l.origin, a)
			}
		}
		if tx.shell {
			if k.cmd == keys.DelBS {
				tx.lock++
				t.outShellCut(tx.tag, p0, p1, proto.ShellCutPasswordBS)
			} else if p0 < p1 {
				tx.lock++
				t.outShellCut(tx.tag, p0, p1, 0)
			}
			break
		}
		if p0 != p1 {
			l.p0, l.p1 = p0, p1
			// cut locally if possible
			if l == t.which && t.typestart >= 0 && t.typestart <= p0 && p1 == t.typeend {
				t.hcut(tx.tag, p0, p1-p0)
				// Shrink the typing run before hcheck: deleting
				// text can pull an unloaded rasp hole into view
				// and make hcheck send Trequest, which flushes
				// [typestart, typeend).
				t.trimtyping(l.p0)
				t.hcheck(tx.tag)
			} else {
				t.flushtyping(false)
				t.cut(tx, w, discard, true)
			}
			if l == t.which {
				t.trimtyping(l.p0)
			}
		}

	case keys.Snarf:
		t.flushtyping(false)
		if tx.shell && tx.shellAlive && l.p0 == l.p1 {
			t.outShellSig(tx.tag, proto.ShellSigIntr)
		} else {
			t.snarf(tx, w, export)
		}

	case keys.Interrupt:
		t.flushtyping(false)
		if tx.shell && tx.shellAlive {
			t.outShellSig(tx.tag, proto.ShellSigIntr)
		}

	case keys.EOF:
		t.flushtyping(false)
		if tx.shell && tx.shellAlive {
			t.outShellSig(tx.tag, proto.ShellSigEOF)
		}

	case keys.Cut, keys.Paste:
		t.flushtyping(false)
		c := t.chordedit
		switch {
		case c.follows(k) && c.l == l && k.cmd == c.cmd:
			// A second cut or paste in a row in one gesture does
			// nothing, as in acme.
		case c.follows(k) && c.l == l:
			// A paste after a cut leaves what was cut snarfed, as
			// if copied.
			t.unchord(tx, c)
		case k.cmd == keys.Cut:
			cut := t.cut(tx, w, export, true)
			t.chorded(k.chord, tx, w, keys.Cut, cut, false)
		default:
			t.startpaste(tx, w, k.chord)
		}

	case keys.Exchange:
		t.flushtyping(false)
		t.startexchange(tx, w)

	case keys.Send:
		t.flushtyping(false)
		t.sendsel(l, k)

	case keys.SendText:
		t.flushtyping(false)
		t.sendcmd(k.arg)

	case keys.Cmd:
		t.flushtyping(false)
		t.runcmd(k.arg)

	case keys.Look:
		t.flushtyping(false)
		t.flushOrigins()
		t.outTsll(proto.Tlook, tx.tag, l.p0, l.p1)
		t.setlock()

	case keys.Search:
		t.flushtyping(false)
		if tx != &t.cmd && t.haspat() {
			t.outcmd()
			t.outT0(proto.Tsearch)
			t.setlock()
		}

	case keys.Write:
		t.flushtyping(false)
		if tx != &t.cmd && !tx.shell {
			t.outTs(proto.Twrite, tx.tag)
			t.setlock()
		}

	case keys.Open:
		t.flushtyping(false)
		t.open(l)

	case keys.Complete:
		// The host, which has the files, works out what to add to the
		// name before the cursor, and hcomplete types it.
		if l != t.which || a != l.p1 || tx.tag == Untagged {
			break
		}
		t.flushtyping(false)
		t.outTsl(proto.Tcomplete, tx.tag, a)
		t.setlock()

	case keys.ZoomIn:
		if t.zoomfn != nil {
			t.zoomfn(1)
		}

	case keys.ZoomOut:
		if t.zoomfn != nil {
			t.zoomfn(-1)
		}

	case keys.ZoomReset:
		if t.zoomfn != nil {
			t.zoomfn(0)
		}

	case keys.Menu2:
		t.flushtyping(true)
		t.menu2open(0)

	case keys.Menu3:
		t.flushtyping(true)
		t.menu3open(0)

	case keys.NextWin:
		t.cyclewin(1)

	case keys.PrevWin:
		t.cyclewin(-1)

	case keys.Suspend:
		t.triggerSuspend()

	case keys.Redraw:
		t.triggerRedraw()
	}
}

// triggerRedraw invokes Config.Redraw without disturbing typing, popups, or
// active modes.
func (t *Term) triggerRedraw() {
	if t.redrawfn != nil {
		t.redrawfn()
	}
}

// triggerSuspend flushes buffered typing when possible and invokes
// Config.Suspend.
func (t *Term) triggerSuspend() {
	if t.suspendfn == nil {
		return
	}
	if t.hostlock == 0 && t.which != nil && t.which.text.lock == 0 && t.bound(t.which) {
		t.flushtyping(false)
	}
	t.suspendfn()
}

func (t *Term) hostInterruptible() bool {
	return t.intrfn != nil && t.hostlock != 0 && t.cmd.tag != Untagged
}

// shellInterruptTarget reports the live shell Text to interrupt immediately if
// cmd targets an active shell window while the host itself is idle.  Bypassing
// kbdq lets Ctrl-C reach a flooding shell even while scroll/request replies
// keep tx.lock continuously nonzero.
func (t *Term) shellInterruptTarget(l *Flayer, cmd keys.Command) *Text {
	if t.hostlock != 0 || l == nil || !t.bound(l) {
		return nil
	}
	tx := l.text
	if !tx.shell || !tx.shellAlive {
		return nil
	}
	if cmd == keys.Snarf && l.p0 != l.p1 {
		return nil
	}
	return tx
}

func (t *Term) chordShellInterrupt(c keys.Chord, pt image.Point) *Text {
	if c.Action.Command != keys.Interrupt {
		return nil
	}
	l := t.which
	if c.Target == keys.Mouse {
		l = t.flwhich(pt)
	}
	return t.shellInterruptTarget(l, keys.Interrupt)
}

func (t *Term) triggerShellInterrupt(tx *Text) {
	t.dismissPopup()
	t.ClearPreedit()
	// Discard queued user typing and commands so typeahead entered while a
	// flooding shell kept tx.lock nonzero does not run after the interrupt,
	// while preserving internal callbacks, messages, and quit requests.
	n := 0
	for _, k := range t.kbdq {
		if k.then != nil || k.say || k.quit {
			t.kbdq[n] = k
			n++
		}
	}
	clear(t.kbdq[n:])
	t.kbdq = t.kbdq[:n]
	t.outShellSig(tx.tag, proto.ShellSigIntr)
}

func (t *Term) triggerInterrupt() {
	if !t.hostInterruptible() {
		return
	}
	t.dismissPopup()
	t.ClearPreedit()
	if _, ok := t.mode.(keyMode); ok {
		t.mode = nil
		t.menu = nil
		t.sweep = nil
		t.setcursor(t.cursor)
	}
	// Discard queued user typing and commands behind the interrupted
	// command so typeahead entered while the editor appeared hung does not
	// execute once the host unlocks, while preserving internal callbacks,
	// messages, and quit requests.
	n := 0
	for _, k := range t.kbdq {
		if k.then != nil || k.say || k.quit {
			t.kbdq[n] = k
			n++
		}
	}
	clear(t.kbdq[n:])
	t.kbdq = t.kbdq[:n]
	t.intrfn()
}

// hcomplete types text, which completes the file name that ends at p in the
// file with tag m, ahead of anything typed since completion was asked for.  If
// the cursor has moved from p in the meantime, the text is dropped.
func (t *Term) hcomplete(m, p int, text []byte) {
	l := t.which
	if l == nil || l.text.tag != m || l.p0 != p || l.p1 != p {
		return
	}
	t.ClearPreedit()
	var ks []keystroke
	for _, r := range string(text) {
		ks = append(ks, keystroke{r: r})
	}
	t.kbdq = append(ks, t.kbdq...)
}

// moveto puts the cursor at a in l, scrolls it into view, and tells the host.
func (t *Term) moveto(l *Flayer, a int) {
	t.flsetselect(l, a, a)
	t.show(l, a)
	if l.text != &t.cmd {
		t.outcmd()
	}
}

// selectto sets the selection of l from anchor to active, scrolls active into
// view, and tells the host.
func (t *Term) selectto(l *Flayer, anchor, active int) {
	t.flsetselect(l, min(anchor, active), max(anchor, active))
	l.selback = active < anchor
	t.show(l, active)
	if l.text != &t.cmd {
		t.outcmd()
	}
}

// show scrolls l, if need be, so that position a can be seen.
func (t *Term) show(l *Flayer, a int) {
	if l.text.lock != 0 {
		return
	}
	end := l.origin + l.f.NumChars
	switch {
	case a < l.origin:
		// Put its line at the top.
		t.outorigin(l, a, 1)
	case a < end || a == end && !l.f.LastLineFull:
		// in view
	default:
		// Put its line two thirds of the way down, which leaves room
		// for long lines above it to wrap.
		t.outorigin(l, min(a, l.text.rasp.nrunes), max(2*l.f.MaxLines/3, 2))
	}
}

// maxTypeBytes is the most UTF-8 text bytes a single Ttype message can carry:
// DATASIZE minus the 3-byte frame header, 2-byte tag, 4-byte offset, and
// trailing NUL byte.
const maxTypeBytes = DATASIZE - hsize - 7

// maxShellTypeBytes is the most UTF-8 text bytes a single Tshelltype message
// can carry: DATASIZE minus the 3-byte frame header, 2-byte tag, 4-byte offset,
// 2-byte flags, and trailing NUL byte.
const maxShellTypeBytes = DATASIZE - hsize - 9

// sendSpace reports whether c separates tokens for bare send expansion.
func sendSpace(c rune) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// sendToken expands [p0, p1) left and right across contiguous loaded
// non-whitespace runes in r.  hole reports whether expansion stopped at
// unloaded text.
func (t *Term) sendToken(r *Rasp, p0, p1 int) (int, int, bool) {
	hole := false
	for p0 > 0 {
		if !t.have(r, p0-1) {
			hole = true
			break
		}
		if sendSpace(t.raspc(r, p0-1)) {
			break
		}
		p0--
	}
	for p1 < r.nrunes {
		if !t.have(r, p1) {
			hole = true
			break
		}
		if sendSpace(t.raspc(r, p1)) {
			break
		}
		p1++
	}
	return p0, p1, hole
}

// sendMessage sends a one-line message to the command window via Tmessage.
func (t *Term) sendMessage(text string) {
	if t.cmd.tag == Untagged {
		return
	}
	t.outstart(proto.Tmessage)
	t.outcopy(append([]byte(text), 0))
	t.outsend()
	t.setlock()
}

// sendsel sends the selection (or surrounding non-whitespace token when empty)
// in l to the command window, or to l's PTY when l is a live shell window.
// When invoked by a mouse-targeted chord, it resolves the pointer position in
// l: sending l's selection if the pointer lands inside it, or expanding the
// token under the pointer otherwise, without changing focus or the work file.
func (t *Term) sendsel(l *Flayer, k keystroke) {
	tx := l.text
	if tx.shell {
		if !tx.shellAlive || tx.tag == Untagged {
			return
		}
	} else if t.cmd.tag == Untagged {
		return
	}
	r := &tx.rasp
	var p0, p1 int
	hole := false
	if k.target == keys.Mouse {
		if !t.flprepare(l) || !k.pt.In(l.f.R) {
			return
		}
		q := l.f.CharOf(k.pt)
		p := l.origin + q
		if l.p0 < l.p1 && l.p0 <= p && p < l.p1 {
			p0, p1 = l.p0, l.p1
		} else if q < l.f.NumChars && p < r.nrunes && t.have(r, p) && !sendSpace(t.raspc(r, p)) {
			p0, p1, hole = t.sendToken(r, p, p+1)
		} else {
			return
		}
	} else {
		p0, p1 = l.p0, l.p1
		if p0 == p1 {
			p0, p1, hole = t.sendToken(r, p0, p1)
		}
	}
	if hole || (p0 < p1 && r.contig(p0, p1, true) < p1-p0) {
		t.sendMessage("?send: text not loaded")
		return
	}
	if p0 == p1 {
		return
	}
	text := string(t.load(r, p0, p1))
	if tx.shell {
		t.sendshell(l, text)
		return
	}
	t.sendcmd(strings.TrimSuffix(text, "\n"))
}

// sendshell appends text (ensuring a trailing newline) at the end of live shell
// window l and submits it to the shell's PTY via Tshelltype.
func (t *Term) sendshell(l *Flayer, text string) {
	tx := l.text
	if !tx.shell || !tx.shellAlive || tx.tag == Untagged {
		return
	}
	r := make([]rune, 0, len(text)+1)
	for _, c := range text {
		if c != 0 {
			r = append(r, c)
		}
	}
	if len(r) == 0 || r[len(r)-1] != '\n' {
		r = append(r, '\n')
	}
	l.startfollow()
	for off := 0; off < len(r); {
		end, n := off, 0
		for end < len(r) {
			w := utf8.RuneLen(r[end])
			if w < 0 {
				w = utf8.RuneLen(utf8.RuneError)
			}
			if n+w > maxShellTypeBytes {
				break
			}
			n += w
			end++
		}
		flags := proto.ShellTypeAtEnd
		if end < len(r) {
			flags |= proto.ShellTypePasted
		}
		tx.lock++
		t.outShellType(tx.tag, tx.rasp.nrunes, flags, r[off:end])
		off = end
	}
}

// splitTypeChunks splits r (which ends with '\n') into chunks that each fit in
// one Ttype message.  No chunk before the last ends in '\n', so the host runs
// termcommand only once per sendcmd; if a full chunk of newlines forces an
// earlier boundary, the remaining runes are returned in rest to run after the
// host unlocks.
func splitTypeChunks(r []rune) (chunks [][]rune, rest []rune) {
	for off := 0; off < len(r); {
		end, n := off, 0
		for end < len(r) {
			w := utf8.RuneLen(r[end])
			if w < 0 {
				w = utf8.RuneLen(utf8.RuneError)
			}
			if n+w > maxTypeBytes {
				break
			}
			n += w
			end++
		}
		if end < len(r) && r[end-1] == '\n' {
			k := end
			for k > off && r[k-1] == '\n' {
				k--
			}
			if k > off {
				end = k
			} else {
				chunks = append(chunks, r[off:end])
				return chunks, r[end:]
			}
		}
		chunks = append(chunks, r[off:end])
		off = end
	}
	return chunks, nil
}

// sendcmd types text and a newline at the end of the command window and has the
// host run it.
func (t *Term) sendcmd(text string) {
	if t.cmd.tag == Untagged {
		return
	}
	cl := &t.cmd.l[t.cmd.front]
	r := make([]rune, 0, len(text)+1)
	for _, c := range text {
		if c != 0 {
			r = append(r, c)
		}
	}
	r = append(r, '\n')
	chunks, rest := splitTypeChunks(r)
	if len(rest) > 0 {
		r = r[:len(r)-len(rest)]
		t.kbdq = append([]keystroke{{
			iscmd: true,
			cmd:   keys.SendText,
			arg:   string(rest[:len(rest)-1]),
		}}, t.kbdq...)
	}
	a := t.cmd.rasp.nrunes
	t.hgrow(t.cmd.tag, a, len(r), false)
	t.cmd.lock++
	t.hdatarune(t.cmd.tag, a, r)
	t.flsetselect(cl, a+len(r), a+len(r))
	t.setlock()
	t.outcmd()
	off := 0
	for _, ch := range chunks {
		t.outTslS(proto.Ttype, t.cmd.tag, a+off, ch)
		off += len(ch)
	}
	t.center(cl, a+len(r))
}

// runcmd asks the host to run text as sam commands without inserting it into
// the command window.
func (t *Term) runcmd(text string) {
	if t.cmd.tag == Untagged {
		return
	}
	data := []byte(text)
	t.setlock()
	t.outcmd()
	t.outstart(proto.Tcmd)
	t.outlong(len(data))
	t.outsend()
	if len(data) > 0 {
		t.send(data)
	}
}
