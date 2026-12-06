package term

import (
	"image"
	"unicode/utf8"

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
}

// Key reports a key press.  It returns false if the key has no binding, in
// which case the front end should let the key type its character.
func (t *Term) Key(k keys.Key) bool {
	a, ok := t.keys.Lookup(k)
	if !ok {
		return false
	}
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
	t.ClearPreedit()
	for _, r := range s {
		if r == '\r' {
			r = '\n'
		}
		t.kbdq = append(t.kbdq, keystroke{r: r})
	}
	t.pump()
}

// Command runs text as a sam command, as if it had been typed on a line of its
// own in the command window.
func (t *Term) Command(text string) {
	t.ClearPreedit()
	t.kbdq = append(t.kbdq, keystroke{iscmd: true, cmd: keys.Send, arg: text})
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
	t.ClearPreedit()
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
	if t.hostlock != 0 || tx.lock != 0 {
		t.kbdblock()
		return
	}
	k := t.kbdq[0]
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
			// Typing replaces the selection.  The key stays queued
			// and is handled once the host has dealt with the cut.
			t.flushtyping(true)
			t.cut(tx, tx.front, keep, true)
			return
		case k.cmd == keys.DelBS || k.cmd == keys.Del:
			// Unlike sam, which goes on to delete one more
			// character.
			t.kbdq = t.kbdq[1:]
			t.flushtyping(true)
			t.cut(tx, tx.front, keep, true)
			return
		}
	}

	var buf []rune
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
		t.kbdq = t.kbdq[1:]
		buf = append(buf, k.r)
		if k.r == '\n' {
			break
		}
	}
	if len(buf) > 0 {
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
		if tx.indent && last == '\n' && tx != &t.cmd {
			a = t.autoindent(l, a)
		}
		if last == '\n' || t.typeend-t.typestart > 100 {
			t.flushtyping(false)
		}
		t.onethird(l, a)
		return
	}

	t.kbdq = t.kbdq[1:]
	if k.target == keys.Mouse {
		l = t.flwhich(k.pt)
		if l == nil || l.text.lock != 0 {
			return
		}
	}
	t.command(l, k)
}

// tabrunes returns what a tab typed at a inserts: a tab, or the spaces that
// reach the next tab stop if the file expands tabs.
func (t *Term) tabrunes(tx *Text, a int) []keystroke {
	if !tx.expand {
		return []keystroke{{r: '\t'}}
	}
	col := 0
	for q := t.linestart(&tx.rasp, a); q < a; q++ {
		if t.raspc(&tx.rasp, q) == '\t' {
			col += tx.tab - col%tx.tab
		} else {
			col++
		}
	}
	ks := make([]keystroke, tx.tab-col%tx.tab)
	for i := range ks {
		ks[i].r = ' '
	}
	return ks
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
	goal := l.goal
	pend := false
	if l.goalat != a || !extend && l.p0 != l.p1 {
		goal = t.xoffset(tx, bol, a)
	}
	if up {
		if bol > 0 && !t.have(r, bol-1) {
			// The line above has not been loaded; bring it in and
			// let the user try again.
			if bol == l.origin {
				t.scrollby(l, -1)
			} else {
				t.show(l, bol-1)
			}
			return
		}
		if bol > 0 {
			a, _ = t.tox(tx, t.linestart(r, bol-1), goal)
		}
	} else {
		eol := a
		for eol < r.nrunes && t.have(r, eol) && t.raspc(r, eol) != '\n' {
			eol++
		}
		if eol < r.nrunes && t.have(r, eol) {
			a, pend = t.tox(tx, eol+1, goal)
		} else if eol < r.nrunes {
			pend = l.goalpend && l.goalat == a && (extend || l.p0 == l.p1)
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
	tab := max(tx.tab*t.m.Advance('0'), 1)
	space := t.m.Advance(' ')
	x := 0
	for q := bol; q < p; q++ {
		x = t.nextx(x, t.raspc(&tx.rasp, q), tab, space)
	}
	return x
}

// tox returns the position on the line of tx that starts at bol that is closest
// to horizontal offset goal: before a tab that spans goal, on the nearer side
// of any other character that spans goal (stopping before it on a tie), and at
// the end of a line too short to reach it.  hole reports whether the search
// stopped at unloaded text before reaching goal or the end of the line.
func (t *Term) tox(tx *Text, bol, goal int) (int, bool) {
	if goal <= 0 {
		return bol, false
	}
	r := &tx.rasp
	tab := max(tx.tab*t.m.Advance('0'), 1)
	space := t.m.Advance(' ')
	p, x := bol, 0
	for p < r.nrunes {
		if !t.have(r, p) {
			return p, true
		}
		ch := t.raspc(r, p)
		if ch == '\n' {
			break
		}
		nx := t.nextx(x, ch, tab, space)
		if nx > goal {
			if ch != '\t' && nx-goal < goal-x {
				p++
			}
			break
		}
		x = nx
		p++
	}
	return p, false
}

// nextx returns the horizontal offset after character c starting at x, with tab
// stops every tab units and a tab at least space wide, as in package frame.
func (t *Term) nextx(x int, c rune, tab, space int) int {
	if c == '\t' {
		stop := x + tab
		stop -= stop % tab
		if stop-x < space {
			stop = x + space
		}
		return stop
	}
	return x + t.m.Advance(c)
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
		t.outstart(proto.Tmessage)
		t.outcopy(append([]byte(k.arg), 0))
		t.outsend()
		t.setlock()
		return
	}
	if k.delBefore > 0 || k.delAfter > 0 || k.delSel {
		p0 := max(l.p0-k.delBefore, 0)
		p1 := min(l.p1+k.delAfter, r.nrunes)
		if p0 < p1 {
			if t.typestart >= 0 && t.typestart <= p0 && p1 == t.typeend {
				l.p0, l.p1 = p0, p1
				tx.lock++ // to call hcut
				t.hcut(tx.tag, p0, p1-p0)
				t.hcheck(tx.tag)
				if t.typeesc >= l.p0 {
					t.typeesc = l.p0
				}
				if t.typestart >= l.p0 {
					t.typestart = l.p0
				}
				t.typeend = l.p0
				if t.typestart == t.typeend {
					t.typestart = -1
					t.typeend = -1
					t.modified = false
				}
			} else {
				t.flushtyping(true)
				l.p0, l.p1 = p0, p1
				t.cut(tx, w, discard, true)
			}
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
			a--
		}
		t.moveto(l, a)

	case keys.CharRight:
		t.flushtyping(true)
		if a != l.p1 {
			a = l.p1
		} else if a < r.nrunes {
			a++
		}
		t.moveto(l, a)

	case keys.SelectCharLeft:
		t.flushtyping(true)
		anchor, active := l.selanchor(), l.selactive()
		if active > 0 {
			active--
		}
		t.selectto(l, anchor, active)

	case keys.SelectCharRight:
		t.flushtyping(true)
		anchor, active := l.selanchor(), l.selactive()
		if active < r.nrunes {
			active++
		}
		t.selectto(l, anchor, active)

	case keys.Eol:
		t.flushtyping(true)
		a = l.p1
		for a < r.nrunes && t.have(r, a) && t.raspc(r, a) != '\n' {
			a++
		}
		t.moveto(l, a)

	case keys.Bol:
		t.flushtyping(true)
		for a > 0 && t.have(r, a-1) && t.raspc(r, a-1) != '\n' {
			a--
		}
		t.moveto(l, a)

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
			}
			break
		}
		t.flast = t.which
		t.current(cl)
		t.flushtyping(false)
		t.flsetselect(cl, t.cmd.rasp.nrunes, t.cmd.rasp.nrunes)
		t.center(cl, t.cmd.rasp.nrunes)

	case keys.Escape:
		if t.typeesc >= 0 {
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

	case keys.DelWord, keys.DelBol, keys.DelBS, keys.Del:
		p0, p1 := a, a
		switch k.cmd {
		case keys.DelBS:
			p0 = max(a-1, 0)
		case keys.Del:
			p1 = min(a+1, r.nrunes)
		case keys.DelWord:
			if a > l.origin {
				p0 = t.ctlw(r, l.origin, a)
			}
		case keys.DelBol:
			if a > l.origin {
				p0 = t.ctlu(r, l.origin, a)
			}
		}
		l.p0, l.p1 = p0, p1
		if p0 != p1 {
			// cut locally if possible
			if t.typestart >= 0 && t.typestart <= p0 && p1 <= t.typeend {
				tx.lock++ // to call hcut
				t.hcut(tx.tag, p0, p1-p0)
				// hcheck is local because we know rasp is
				// contiguous
				t.hcheck(tx.tag)
			} else {
				t.flushtyping(false)
				t.cut(tx, w, discard, true)
			}
		}
		if t.typeesc >= l.p0 {
			t.typeesc = l.p0
		}
		if t.typestart >= 0 {
			if t.typestart >= l.p0 {
				t.typestart = l.p0
			}
			t.typeend = l.p0
			if t.typestart == t.typeend {
				t.typestart = -1
				t.typeend = -1
				t.modified = false
			}
		}

	case keys.Snarf:
		t.flushtyping(false)
		t.snarf(tx, w, export)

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

	case keys.Send, keys.Cmd:
		t.flushtyping(false)
		t.sendcmd(k.arg)

	case keys.Look:
		t.flushtyping(false)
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
		if tx != &t.cmd {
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
	}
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

// sendcmd types text and a newline at the end of the command window and has the
// host run it.
func (t *Term) sendcmd(text string) {
	if t.cmd.tag == Untagged {
		return
	}
	cl := &t.cmd.l[t.cmd.front]
	r := []rune(text + "\n")
	a := t.cmd.rasp.nrunes
	t.hgrow(t.cmd.tag, a, len(r), false)
	t.cmd.lock++
	t.hdatarune(t.cmd.tag, a, r)
	t.flsetselect(cl, a+len(r), a+len(r))
	t.setlock()
	t.outcmd()
	t.outTslS(proto.Ttype, t.cmd.tag, a, r)
	t.center(cl, a+len(r))
}
