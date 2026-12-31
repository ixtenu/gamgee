package term

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/ixtenu/gamgee/internal/proto"
)

// The wire protocol between the host and the terminal.  The terminal sends T
// messages and receives H messages, each framed as type[1] count[2]
// data[count].
//
// Where the C protocol carries a Text pointer as an opaque 64-bit value (the
// terminal sends its own pointer in Tstartfile and Tstartnewfile and the host
// echoes it back in Hbindname), each Text here is given an integer token.

const hsize = 3 // type + short count

// token assigns (if needed) and returns tx's protocol id.
func (t *Term) token(tx *Text) int64 {
	if t.texttoken == nil {
		t.texttoken = make(map[int64]*Text)
	}
	if tx.token == 0 {
		t.nexttoken++
		tx.token = t.nexttoken
		t.texttoken[tx.token] = tx
	}
	return tx.token
}

// rcvchar returns the next byte from the host, or -1 if there is none yet.
func (t *Term) rcvchar() int {
	if len(t.hostq) == 0 {
		return -1
	}
	c := int(t.hostq[0])
	t.hostq = t.hostq[1:]
	if len(t.hostq) == 0 {
		t.hostq = nil
	}
	return c
}

// rcv interprets the bytes waiting in hostq.  It stops early if a message puts
// the terminal into a mode other than a selection, leaving the rest for later;
// see pump.
func (t *Term) rcv() {
	for !t.exiting {
		if _, ok := t.mode.(*selectMode); t.mode != nil && !ok {
			return
		}
		if t.rawneed > 0 {
			n := min(t.rawneed, len(t.hostq))
			if n == 0 {
				return
			}
			t.rawbuf = append(t.rawbuf, t.hostq[:n]...)
			t.hostq = t.hostq[n:]
			if t.rawneed -= n; t.rawneed == 0 {
				done, buf := t.rawdone, t.rawbuf
				t.rawdone, t.rawbuf = nil, nil
				done(buf)
			}
			continue
		}
		c := t.rcvchar()
		if c < 0 {
			return
		}
		switch t.rcvstate {
		case 0:
			t.h.htype = proto.Hmesg(c)
			t.rcvstate++

		case 1:
			t.h.count0 = c
			t.rcvstate++

		case 2:
			t.h.count1 = c
			t.rcvcount = t.h.count0 | (t.h.count1 << 8)
			t.rcvi = 0
			if t.rcvcount > DATASIZE {
				t.rcverrs++
				t.errs = append(t.errs, fmt.Sprintf("type %d count %d: count exceeds %d", t.h.htype, t.rcvcount, DATASIZE))
				if t.rcverrs >= 5 {
					panic("term: host is not speaking the protocol")
				}
				t.rcvstate = 0
				continue
			}
			t.indata = t.indata[:t.rcvcount]
			if t.rcvcount == 0 {
				t.complete()
				continue
			}
			t.rcvstate++

		case 3:
			t.indata[t.rcvi] = byte(c)
			if t.rcvi++; t.rcvi == t.rcvcount {
				t.complete()
			}
		}
	}
}

func (t *Term) complete() {
	t.rcvstate = 0
	t.rcvcount = 0
	t.inmesg(t.h.htype)
}

// wantraw arranges for the next n bytes from the host, which follow a message
// outside any frame, to be collected and passed to done.
func (t *Term) wantraw(n int, done func([]byte)) {
	if n == 0 {
		done(nil)
		return
	}
	t.rawneed = n
	t.rawbuf = make([]byte, 0, n)
	t.rawdone = done
}

func (t *Term) inmesg(typ proto.Hmesg) {
	m := t.inshort(0)
	l := t.inlong(2)
	switch typ {
	default:
		t.errs = append(t.errs, fmt.Sprintf("unknown message type %d", typ))

	case proto.Hversion:
		t.hversion = m

	case proto.Hbindname:
		l := t.invlong(2)
		i := t.whichmenu(m)
		if i < 0 {
			break
		}
		// in case of a race, a bindname may already have occurred.
		tx := t.text[i]
		if tx == nil {
			tx = t.texttoken[l]
		} else {
			// let the old one win; clean up the new one.
			nw := t.texttoken[l]
			for nw != nil && nw != tx && nw.nwin > 0 {
				t.close(&nw.l[nw.front])
			}
		}
		if tx == nil {
			break
		}
		t.text[i] = tx
		t.text[i].tag = m
		if meta := t.menuShell[i]; meta.shell {
			tx.shell = true
			tx.shellAlive = meta.alive
			tx.shellPWD = meta.pwd
			t.sendWinsize(tx)
		}

	case proto.Hcurrent:
		idx := t.whichmenu(m)
		if idx < 0 {
			break
		}
		wantFocus := t.menuShell[idx].focus || !t.hasunlocked
		t.menuShell[idx].focus = false
		tx := t.whichtext(m)
		if tx == nil {
			tx = t.pendingtext(m)
		}
		i := t.which != nil && t.which.text == &t.cmd && m != t.cmd.tag && !wantFocus
		if tx == nil {
			// The file has no window, as after B or at startup.
			// samterm has the user sweep one; Gamgee opens one
			// where a click would.  Either way it is the work
			// window from here on, so that a command that follows,
			// such as the line that gamgee -B sends after B,
			// applies to this file.
			r, ok := t.placerect()
			if !ok {
				break
			}
			tx = t.newtext(r, false, m)
		}
		if !tx.l[tx.front].open {
			break
		}
		lp := &tx.l[tx.front]
		if i {
			t.flupfront(lp)
			t.work = lp
		} else {
			t.current(lp)
		}

	case proto.Hmovname:
		m := t.whichmenu(m)
		if m < 0 {
			break
		}
		meta := t.menuShell[m]
		if meta.shell && meta.placed {
			// Update a shell window's label (PWD or exit status) in
			// place without reordering or disturbing menu-3's last hit.
			mod := t.name[m][0]
			t.name[m] = append([]byte{mod}, t.indata[2:]...)
			break
		}
		tx := t.text[m]
		tag := t.tag[m]
		mod := t.name[m][0]
		t.text[m] = nil // suppress panic in menudel
		t.menudel(m)
		if tx == &t.cmd {
			m = 0
		} else if meta.shell {
			m = cond(len(t.text) > 0 && t.text[0] == &t.cmd, 1, 0)
			for m < len(t.menuShell) && t.menuShell[m].shell {
				m++
			}
			meta.placed = true
		} else {
			m = cond(len(t.text) > 0 && t.text[0] == &t.cmd, 1, 0)
			for m < len(t.menuShell) && t.menuShell[m].shell {
				m++
			}
			for ; m < len(t.text); m++ {
				if bytes.Compare(t.indata[2:], t.name[m][1:]) < 0 {
					break
				}
			}
		}
		t.menuins(m, t.indata[2:], tx, mod, tag)
		t.menuShell[m] = meta

	case proto.Hgrow:
		if t.havetext(m) {
			if t.preedit.l != nil && t.preedit.l.text.tag == m && !t.preedit.l.text.shell {
				t.ClearPreedit()
			}
			n := t.inlong(6)
			t.shiftTypingGrow(m, l, n)
			t.hgrow(m, l, n, true)
			t.shiftPreeditGrow(m, l, n)
		}

	case proto.Hnewname:
		t.menuins(0, nil, nil, ' ', m)

	case proto.Hcheck0:
		i := t.whichmenu(m)
		if i >= 0 {
			tx := t.text[i]
			if tx != nil {
				tx.lock++
			}
			t.outTs(proto.Tcheck, m)
		}

	case proto.Hcheck:
		i := t.whichmenu(m)
		if i >= 0 {
			tx := t.text[i]
			if tx != nil && tx.lock != 0 {
				tx.lock--
			}
			t.hcheck(m)
		}

	case proto.Hunlock:
		t.clrlock()

	case proto.Hdata:
		if t.havetext(m) {
			l += t.hdata(m, l, t.indata[6:])
		}
		t.checkscroll(m, l)

	case proto.Horigin:
		if t.havetext(m) {
			tx := t.whichtext(m)
			req := originReq{l: &tx.l[tx.front]}
			if len(tx.origins) > 0 {
				req = tx.origins[0]
				tx.origins = tx.origins[1:]
			}
			if req.l.open {
				if req.stale {
					if req.scroll {
						t.scrolled(req.l)
					}
					break
				}
				// The host worked the origin out from the file
				// as it was when it was asked.  If text has
				// been cut since, it may lie beyond the end.
				p0 := min(l, tx.rasp.nrunes)
				if req.center && !hasOriginReq(tx, req.l) {
					req.l.clearjump()
					req.l.centering = true
					req.l.centerAt = min(req.target, tx.rasp.nrunes)
					req.l.centerSteps = maxCenterSteps
					t.setorigin(req.l, p0)
				} else {
					t.horigin(req.l, p0)
				}
				if req.scroll {
					t.scrolled(req.l)
				}
			}
		}

	case proto.Hunlockfile:
		if t.havetext(m) {
			if tx := t.whichtext(m); tx.lock != 0 {
				tx.lock--
				if tx.dclick != dclickNone {
					tx.dclick = dclickNone
				}
				t.checkscroll(m, -1)
				if tx.lock == 0 {
					for i := range tx.l {
						if tx.l[i].open && (tx.l[i].jumpCheck || tx.l[i].centering) {
							t.hcheck(m)
							break
						}
					}
				}
			}
		}

	case proto.Hsetdot:
		if t.havetext(m) {
			tx := t.whichtext(m)
			if tx.dclick == dclickCanceled {
				break
			}
			if sm, ok := t.mode.(*selectMode); ok && sm.l == &tx.l[tx.front] && !sm.dclick {
				break
			}
			t.hsetdot(m, l, t.inlong(6))
		}

	case proto.Hgrowdata:
		if !t.havetext(m) {
			break
		}
		if t.preedit.l != nil && t.preedit.l.text.tag == m && !t.preedit.l.text.shell {
			t.ClearPreedit()
		}
		n := t.inlong(6)
		pos := l
		t.shiftTypingGrow(m, pos, n)
		t.hgrow(m, pos, n, false)
		t.whichtext(m).lock++ // fake the request
		l += t.hdata(m, pos, t.indata[10:])
		t.shiftPreeditGrow(m, pos, n)
		t.checkscroll(m, l)

	case proto.Hmoveto:
		if t.havetext(m) {
			t.hmoveto(m, l)
		}

	case proto.Hclean:
		if mm := t.whichmenu(m); mm >= 0 {
			t.name[mm][0] = ' '
		}

	case proto.Hdirty:
		if mm := t.whichmenu(m); mm >= 0 {
			t.name[mm][0] = '\''
		}

	case proto.Hdelname:
		if mm := t.whichmenu(m); mm >= 0 {
			t.menudel(mm)
		}

	case proto.Hcut:
		if t.havetext(m) {
			if t.preedit.l != nil && t.preedit.l.text.tag == m && !t.preedit.l.text.shell {
				t.ClearPreedit()
			}
			old := t.inlong(6)
			t.hcut(m, l, old)
			t.shiftTypingCut(m, l, old)
			t.shiftPreeditCut(m, l, old)
		}

	case proto.Hclose:
		if !t.havetext(m) {
			break
		}
		tx := t.whichtext(m)
		nw := tx.nwin
		for i := 0; nw > 0 && i < NL; i++ {
			if tx.l[i].open {
				t.close(&tx.l[i])
				nw--
			}
		}

	case proto.Hsetpat:
		t.setpat(string(t.indata))

	case proto.Hsetsnarf:
		t.wantraw(m, t.hsetsnarf)

	case proto.Hsnarflen:
		t.snarflen = t.inlong(0)

	case proto.Hack:
		t.outT0(proto.Tack)

	case proto.Hexit:
		t.exiting = true
		t.outT0(proto.Texit)

	case proto.Hplumb:
		t.wantraw(m, func([]byte) {})

	case proto.Hsnarf:
		t.wantraw(t.inlong(0), t.hsnarf)

	case proto.Hoptions:
		if t.havetext(m) {
			t.hoptions(t.whichtext(m), t.inshort(2), t.inshort(4))
		}

	case proto.Hcomplete:
		if len(t.indata) >= 6 {
			t.hcomplete(m, l, t.indata[6:])
		}

	case proto.Hconfig:
		t.reloaded++

	case proto.Hgetlayout:
		t.hgetlayout()

	case proto.Hsetlayout:
		t.wantraw(t.inlong(0), t.hsetlayout)

	case proto.Hjumpto:
		if t.havetext(m) {
			t.hjumpto(m, l, t.inlong(6))
		}

	case proto.Hcandidates:
		if len(t.indata) >= 14 {
			t.hcandidates(m, l, t.inlong(6), t.inshort(10), t.inshort(12), t.indata[14:])
		}

	case proto.Hshell:
		if len(t.indata) < 4 {
			break
		}
		flags := t.inshort(2)
		pwd := string(t.indata[4:])
		if i := t.whichmenu(m); i >= 0 {
			meta := &t.menuShell[i]
			meta.shell = true
			meta.alive = flags&proto.ShellAlive != 0
			if flags&proto.ShellFocus != 0 {
				meta.focus = true
			}
			meta.pwd = pwd
			if tx := t.text[i]; tx != nil {
				tx.shell = true
				tx.shellAlive = meta.alive
				tx.shellPWD = pwd
				if tx.shellAlive {
					t.sendWinsize(tx)
				}
			}
		}

	case proto.Hline:
		if len(t.indata) >= 8 {
			t.hline(m, l, t.inshort(6))
		}
	}
}

// havetext reports whether the file with tag m has a Text, which is to say a
// window, in the terminal.
func (t *Term) havetext(m int) bool {
	i := t.whichmenu(m)
	return i >= 0 && t.text[i] != nil
}

func (t *Term) checkscroll(m, l int) {
	if m == t.cmd.tag {
		for i := range t.cmd.l {
			lp := &t.cmd.l[i]
			if lp.open {
				t.center(lp, cond(l >= 0, l, lp.p1))
			}
		}
		return
	}
	if t.havetext(m) {
		if tx := t.whichtext(m); tx.shell {
			t.checkShellScroll(tx)
		}
	}
}

// checkShellScroll scrolls any shell window of tx that was following the
// bottom before new output arrived, keeping scrolled-up windows stationary.
func (t *Term) checkShellScroll(tx *Text) {
	if !tx.shell || tx.lock != 0 {
		return
	}
	n := tx.rasp.nrunes
	for i := range tx.l {
		l := &tx.l[i]
		if !l.open || !l.follow || l.visible == visNone || !l.ready {
			continue
		}
		if hasOriginReq(tx, l) {
			continue
		}
		end := l.origin + l.f.NumChars
		if end >= n && !l.f.LastLineFull {
			l.clearfollow()
			continue
		}
		if l.followAt != n {
			l.followAt = n
			l.followSteps = maxCenterSteps
			t.outorigin(l, n, max(l.f.MaxLines-1, 1))
			continue
		}
		// Horigin has landed for n, but long wrapped lines above the
		// end can still push it past the bottom of the frame.
		if l.followSteps <= 0 || l.f.MaxLines <= 0 {
			l.clearfollow()
			continue
		}
		adv := l.f.LineStart(1)
		if adv <= 0 || l.origin+adv > n {
			l.clearfollow()
			continue
		}
		l.followSteps--
		t.setorigin(l, l.origin+adv)
		if tx.lock != 0 {
			return
		}
	}
}

func (t *Term) setlock() {
	t.hostlock++
	t.cursor = CursorLock
	t.setcursor(t.cursor)
}

func (t *Term) clrlock() {
	t.hasunlocked = true
	if t.hostlock > 0 {
		t.hostlock--
	}
	if t.hostlock == 0 {
		t.cursor = CursorArrow
		t.setcursor(t.cursor)
	}
}

func (t *Term) startfile(tx *Text) {
	t.flushOrigins()
	t.outTsv(proto.Tstartfile, tx.tag, t.token(tx))
	t.setlock()
}

func (t *Term) startnewfile(typ proto.Tmesg, tx *Text) {
	tx.tag = Untagged
	if typ == proto.Tstartnewfile {
		t.flushOrigins()
	}
	t.outTv(typ, t.token(tx))
	if typ == proto.Tstartnewfile {
		t.setlock()
	}
}

// The high bounds reach past len(indata) into its capacity: like the C version,
// inmesg reads the m and l header fields before switching on the type, even for
// messages too short to carry them.  The stale values go unused.
func (t *Term) inshort(n int) int {
	return int(binary.LittleEndian.Uint16(t.indata[n : n+2]))
}

func (t *Term) inlong(n int) int {
	return int(binary.LittleEndian.Uint32(t.indata[n : n+4]))
}

func (t *Term) invlong(n int) int64 {
	return int64(binary.LittleEndian.Uint64(t.indata[n : n+8]))
}

func (t *Term) outT0(typ proto.Tmesg) {
	t.outstart(typ)
	t.outsend()
}

func (t *Term) outTs(typ proto.Tmesg, s int) {
	t.outstart(typ)
	t.outshort(s)
	t.outsend()
}

func (t *Term) outTsll(typ proto.Tmesg, s1, l1, l2 int) {
	t.outstart(typ)
	t.outshort(s1)
	t.outlong(l1)
	t.outlong(l2)
	t.outsend()
}

func (t *Term) outTsl(typ proto.Tmesg, s1, l1 int) {
	t.outstart(typ)
	t.outshort(s1)
	t.outlong(l1)
	t.outsend()
}

func (t *Term) outTsv(typ proto.Tmesg, s1 int, v1 int64) {
	t.outstart(typ)
	t.outshort(s1)
	t.outvlong(v1)
	t.outsend()
}

func (t *Term) outTv(typ proto.Tmesg, v1 int64) {
	t.outstart(typ)
	t.outvlong(v1)
	t.outsend()
}

func (t *Term) outTslS(typ proto.Tmesg, s1, l1 int, s []rune) {
	t.outstart(typ)
	t.outshort(s1)
	t.outlong(l1)
	var buf []byte
	for _, r := range s {
		buf = utf8.AppendRune(buf, r)
	}
	buf = append(buf, 0)
	t.outcopy(buf)
	t.outsend()
}

func (t *Term) outTsls(typ proto.Tmesg, s1, l1, s2 int) {
	t.outstart(typ)
	t.outshort(s1)
	t.outlong(l1)
	t.outshort(s2)
	t.outsend()
}

func (t *Term) outShellType(tag, p0, flags int, s []rune) {
	t.outstart(proto.Tshelltype)
	t.outshort(tag)
	t.outlong(p0)
	t.outshort(flags)
	var buf []byte
	for _, r := range s {
		buf = utf8.AppendRune(buf, r)
	}
	buf = append(buf, 0)
	t.outcopy(buf)
	t.outsend()
}

func (t *Term) outShellCut(tag, p0, p1, flags int) {
	t.outstart(proto.Tshellcut)
	t.outshort(tag)
	t.outlong(p0)
	t.outlong(p1)
	t.outshort(flags)
	t.outsend()
}

func (t *Term) outShellSig(tag, sig int) {
	t.outstart(proto.Tshellsig)
	t.outshort(tag)
	t.outshort(sig)
	t.outsend()
}

// sendWinsize reports tx's front window geometry (columns and rows) to the
// host when tx is a live shell window and its dimensions have changed.
func (t *Term) sendWinsize(tx *Text) {
	if !tx.shell || !tx.shellAlive || tx.tag == Untagged || tx.nwin == 0 {
		return
	}
	l := &tx.l[tx.front]
	if !l.open {
		return
	}
	cw := t.m.Advance(zeroCluster)
	if cw <= 0 {
		return
	}
	cols := l.f.R.Dx() / cw
	rows := l.f.MaxLines
	if cols <= 0 || rows <= 0 {
		return
	}
	cols = min(cols, 65535)
	rows = min(rows, 65535)
	if cols == tx.cols && rows == tx.rows {
		return
	}
	tx.cols, tx.rows = cols, rows
	t.outstart(proto.Twinsize)
	t.outshort(tx.tag)
	t.outshort(cols)
	t.outshort(rows)
	t.outsend()
}

// outstart begins a message to the host.
//
// Text that has been typed is in the terminal's copy of the file at once but is
// reported to the host, with Ttype, only every so often.  Until it is, the two
// disagree about every position after it, and anything the terminal said about
// such a position would be misunderstood: a request for text would be answered
// with text from one place along.  So whatever else the terminal has to say, it
// reports the typing first.
func (t *Term) outstart(typ proto.Tmesg) {
	if !t.flushing && t.typestart != t.typeend && t.which != nil {
		t.flushtyping(false)
	}
	t.outdata = append(t.outdata[:0], byte(typ), 0, 0)
}

func (t *Term) outcopy(data []byte) {
	t.outdata = append(t.outdata, data...)
}

func (t *Term) outshort(s int) {
	t.outdata = binary.LittleEndian.AppendUint16(t.outdata, uint16(s))
}

func (t *Term) outlong(l int) {
	t.outdata = binary.LittleEndian.AppendUint32(t.outdata, uint32(l))
}

func (t *Term) outvlong(v int64) {
	t.outdata = binary.LittleEndian.AppendUint64(t.outdata, uint64(v))
}

func (t *Term) outsend() {
	outcount := len(t.outdata) - hsize
	if outcount > DATASIZE-hsize {
		panic("term: message too long")
	}
	t.outdata[1] = byte(outcount)
	t.outdata[2] = byte(outcount >> 8)
	t.send(slices.Clone(t.outdata))
}

func (t *Term) hsetdot(m, p0, p1 int) {
	if t.popup != nil && t.popup.l.text.tag == m {
		t.dismissPopup()
	}
	tx := t.whichtext(m)
	if t.preedit.l != nil && t.preedit.l.text.tag == m && !tx.shell {
		t.ClearPreedit()
	}
	l := &tx.l[tx.front]
	t.flushtyping(true)
	t.flsetselect(l, p0, p1)
	if tx.shell {
		t.syncPreeditAnchor(l)
	}
}

const maxCenterSteps = 256

// horigin makes p0 the first position shown in l, canceling any hmoveto
// centering adjustment or hjumpto check in progress.
func (t *Term) horigin(l *Flayer, p0 int) {
	l.clearcenter()
	l.clearjump()
	t.setorigin(l, p0)
}

// setorigin makes p0 the first position shown in l without canceling a
// centering adjustment in progress.
func (t *Term) setorigin(l *Flayer, p0 int) {
	if t.popup != nil && t.popup.l == l {
		t.dismissPopup()
	}
	tx := l.text
	if !t.flprepare(l) {
		l.origin = p0
		return
	}
	a := p0 - l.origin
	if a >= 0 {
		// l.f holds only present runes (skipping holes), so delete
		// only the present runes in [l.origin, p0).
		b := a - tx.rasp.missing(l.origin, p0)
		if b < l.f.NumChars {
			l.f.Delete(0, b)
		} else {
			l.f.Delete(0, l.f.NumChars)
		}
	} else if -a < l.f.NumChars {
		r := t.load(&tx.rasp, p0, l.origin)
		l.f.Insert(r, 0)
	} else {
		l.f.Delete(0, l.f.NumChars)
	}
	l.origin = p0
	t.hcheck(tx.tag)
}

func (t *Term) hmoveto(m, p0 int) {
	tx := t.whichtext(m)
	l := &tx.l[tx.front]
	clearLineNavs(tx, l)
	if tx == &t.cmd {
		if p0 < l.origin || p0-l.origin > l.f.NumChars*9/10 {
			t.outorigin(l, p0, 2)
		}
		return
	}
	if tx.shell && p0 >= tx.rasp.nrunes {
		l.startfollow()
		t.checkShellScroll(tx)
		return
	}
	tx.reportedOrigin = -1
	if !t.comfortable(l, p0) {
		t.outcenter(l, p0)
	}
}

// hjumpto restores a saved scroll origin for a jump-history step to p0, falling
// back to centering p0 if edits, a resize, or font zoom prevent p0 from fitting
// in view at origin.
func (t *Term) hjumpto(m, p0, origin int) {
	tx := t.whichtext(m)
	l := &tx.l[tx.front]
	clearLineNavs(tx, l)
	if tx == &t.cmd {
		t.hmoveto(m, p0)
		return
	}
	tx.reportedOrigin = -1
	p0 = min(max(p0, 0), tx.rasp.nrunes)
	origin = min(max(origin, 0), tx.rasp.nrunes)
	// Any unanswered Torigin for l (such as from an earlier scroll or
	// center) is superseded by this jump.
	for i := range tx.origins {
		if tx.origins[i].l == l {
			tx.origins[i].stale = true
			tx.origins[i].center = false
		}
	}
	if origin > p0 || (origin == tx.rasp.nrunes && tx.rasp.nrunes > 0) {
		t.outcenter(l, p0)
		return
	}
	l.clearcenter()
	l.jumpCheck = true
	l.jumpTarget = p0
	t.setorigin(l, origin)
}

// checkjump verifies that l.jumpTarget is visible in l after an hjumpto origin
// restore finishes loading, falling back to outcenter only if it fell out of
// view.
func (t *Term) checkjump(l *Flayer) {
	if !l.jumpCheck || !l.open || l.visible == visNone || !l.ready {
		return
	}
	tx := l.text
	p0 := min(l.jumpTarget, tx.rasp.nrunes)
	l.clearjump()
	if l.f.MaxLines <= 0 {
		return
	}
	end := l.origin + l.f.NumChars
	if (l.origin == tx.rasp.nrunes && tx.rasp.nrunes > 0) ||
		p0 < l.origin || p0 > end || (p0 == end && (l.f.LastLineFull || end < tx.rasp.nrunes)) {
		t.outcenter(l, p0)
	}
}

// comfortable reports whether position p0 is already shown in l with enough
// context above and below that jumping to it need not scroll.
func (t *Term) comfortable(l *Flayer, p0 int) bool {
	tx := l.text
	if hasOriginReq(tx, l) {
		return false
	}
	if l.origin == 0 && p0 == 0 {
		return true
	}
	if !l.ready || l.visible == visNone || l.f.MaxLines <= 0 || l.f.NumChars == 0 {
		return false
	}
	end := l.origin + l.f.NumChars
	if p0 < l.origin || p0 > end || (p0 == end && (l.f.LastLineFull || end < tx.rasp.nrunes)) {
		return false
	}
	h := t.m.LineHeight()
	if h <= 0 {
		return true
	}
	row := (l.f.PointOf(p0-l.origin).Y - l.f.R.Min.Y) / h
	if row < 0 || row >= l.f.MaxLines {
		return false
	}
	margin := 0
	if l.f.MaxLines >= 4 {
		margin = max(l.f.MaxLines/10, 1)
	}
	if l.origin > 0 && row < margin {
		return false
	}
	if end < tx.rasp.nrunes && row >= l.f.MaxLines-margin {
		return false
	}
	return true
}

// adjustcenter refines l.origin after an hmoveto jump when wrapped lines above
// l.centerAt push it below the middle of the window (or past the bottom).  It
// runs once the frame has finished loading its text from the host.
func (t *Term) adjustcenter(l *Flayer) {
	if !l.centering || !l.open || l.visible == visNone || !l.ready {
		return
	}
	tx := l.text
	p0 := min(l.centerAt, tx.rasp.nrunes)
	if p0 < l.origin || l.f.MaxLines <= 0 || l.f.NumChars == 0 {
		l.clearcenter()
		return
	}
	targetRow := centerLine(l) - 1
	end := l.origin + l.f.NumChars
	if p0 < end || (p0 == end && !l.f.LastLineFull) {
		// p0 is in the frame.  If wrapped lines above it pushed it
		// below the middle row, advance l.origin by the excess visual
		// rows so it lands on targetRow.
		h := t.m.LineHeight()
		if h <= 0 {
			l.clearcenter()
			return
		}
		row := (l.f.PointOf(p0-l.origin).Y - l.f.R.Min.Y) / h
		if row <= targetRow {
			l.clearcenter()
			return
		}
		adv := l.f.LineStart(row - targetRow)
		l.clearcenter()
		if adv > 0 && l.origin+adv <= p0 {
			t.setorigin(l, l.origin+adv)
		}
		return
	}
	// p0 was pushed past the bottom of the frame by wrapped lines above it.
	// Advance l.origin downward while leaving at least targetRow visual
	// rows above p0, then let hcheck load the newly exposed text.
	if !l.f.LastLineFull || l.centerSteps <= 0 {
		l.clearcenter()
		return
	}
	step := max(l.f.Lines()-targetRow, 1)
	adv := l.f.LineStart(step)
	if adv <= 0 || l.origin+adv > p0 {
		l.clearcenter()
		return
	}
	l.centerSteps--
	t.setorigin(l, l.origin+adv)
}

// hcheck fills the windows of the file with tag m from the rasp, and asks the
// host for the first piece of text that is missing.
func (t *Term) hcheck(m int) {
	if m == Untagged {
		return
	}
	if !t.havetext(m) {
		return
	}
	tx := t.whichtext(m)
	reqd := false
	for i := range tx.l {
		l := &tx.l[i]
		if !l.open || !t.flprepare(l) {
			continue
		}
		a := l.origin
		n := tx.rasp.contig(a, a+l.f.NumChars, true)
		if n < l.f.NumChars {
			// text missing in middle of screen
			a += n
		} else {
			// text missing at end of screen?
			for {
				if l.f.LastLineFull {
					goto Checksel // all's well
				}
				a = l.origin + l.f.NumChars
				n = tx.rasp.nrunes - a
				if n == 0 {
					goto Checksel
				}
				if n > TBLOCKSIZE {
					n = TBLOCKSIZE
				}
				n = tx.rasp.contig(a, a+n, true)
				if n <= 0 {
					break
				}
				r := t.load(&tx.rasp, a, a+n)
				nl := l.f.NumChars
				t.flinsert(l, r, l.origin+nl)
				if nl == l.f.NumChars { // made no progress
					goto Checksel
				}
			}
		}
		if !reqd {
			n = tx.rasp.contig(a, a+TBLOCKSIZE, false)
			if n <= 0 {
				// Nothing is missing where the frame ends;
				// there is nothing to ask for.
				goto Checksel
			}
			t.outTsls(proto.Trequest, m, a, n)
			t.outTs(proto.Tcheck, m)
			tx.lock++ // for the Trequest
			tx.lock++ // for the Tcheck
			reqd = true
		}
	Checksel:
		// Refresh the frame's selection without resetting the Up/Down
		// target offset: scrolling and loading text do not move the
		// cursor on their own.
		l.click = 0
		if l.goalpend && tx.lock == 0 && !hasOriginReq(tx, l) {
			l.goalpend = false
			cur := l.selactive()
			if l.goalat == cur && (l.goalextend || l.p0 == l.p1) {
				if a, _ := t.tox(tx, t.linestart(&tx.rasp, cur), l.goal); a != cur {
					if l.goalextend {
						anc := l.selanchor()
						l.p0, l.p1 = min(anc, a), max(anc, a)
						l.selback = a < anc
					} else {
						l.p0, l.p1 = a, a
						l.selback = false
					}
					l.goalat = a
					t.show(l, a)
					if l == t.work {
						t.outcmd()
					}
				}
			}
		}
		l.f.P0, l.f.P1, _ = flfp0p1(l)
	}
	if tx.lock == 0 {
		for i := range tx.l {
			l := &tx.l[i]
			if hasOriginReq(tx, l) {
				continue
			}
			if l.jumpCheck {
				t.checkjump(l)
				if tx.lock != 0 {
					break
				}
			}
			if l.centering {
				t.adjustcenter(l)
				if tx.lock != 0 {
					break
				}
			}
		}
		if tx.shell && tx.lock == 0 {
			t.checkShellScroll(tx)
		}
	}
}

func (t *Term) flnewlyvisible(l *Flayer) {
	t.hcheck(l.text.tag)
}

// shiftTypingGrow adjusts unflushed local typing bounds when a host Hgrow or
// Hgrowdata inserts text into the active window.  Must run before hgrow sends
// Trequest (which flushes typing).
func (t *Term) shiftTypingGrow(m, a, n int) {
	if n <= 0 || t.which == nil || t.which.text.tag != m {
		return
	}
	if t.typestart >= 0 {
		if a <= t.typestart {
			t.typestart += n
			t.typeend += n
		} else if a < t.typeend {
			t.typeend += n
		}
	}
	if t.typeesc >= 0 && a <= t.typeesc {
		t.typeesc += n
	}
}

// shiftTypingCut adjusts unflushed local typing bounds after a host Hcut
// deletes [a, a+old) in the active window.
func (t *Term) shiftTypingCut(m, a, old int) {
	if old <= 0 || t.which == nil || t.which.text.tag != m {
		return
	}
	shift := func(p int) int {
		if p >= a+old {
			return p - old
		}
		if p > a {
			return a
		}
		return p
	}
	if t.typestart >= 0 {
		t.typestart = shift(t.typestart)
		t.typeend = shift(t.typeend)
		if t.typestart == t.typeend {
			t.typestart = -1
			t.typeend = -1
		}
	}
	if t.typeesc >= 0 {
		t.typeesc = shift(t.typeesc)
	}
}

func (t *Term) hgrow(m, a, new int, req bool) {
	if new <= 0 {
		panic("hgrow")
	}
	if t.popup != nil && t.popup.l.text.tag == m {
		t.dismissPopup()
	}
	tx := t.whichtext(m)
	clearCenterReqs(tx)
	if tx.shell {
		oldN := tx.rasp.nrunes
		for i := range tx.l {
			l := &tx.l[i]
			if l.open && l.ready && l.visible != visNone && (l.follow || l.origin+l.f.NumChars >= oldN) {
				l.startfollow()
			}
		}
	}
	tx.rasp.resize(a, 0, new)
	for i := range tx.l {
		l := &tx.l[i]
		if !l.open {
			continue
		}
		l.cleargoal()
		o := l.origin
		b := a - o - tx.rasp.missing(o, a)
		if a < o {
			l.origin += new
			if i == tx.front {
				tx.reportedOrigin = -1
			}
		}
		if a < l.p0 {
			l.p0 += new
		}
		if a < l.p1 {
			l.p1 += new
		}
		// must prevent b temporarily becoming unsigned
		if !req || a < o || (b > 0 && b > l.f.NumChars) ||
			(l.f.NumChars == 0 && a-o > 0) {
			continue
		}
		t.outTsls(proto.Trequest, m, a, min(new, TBLOCKSIZE))
		tx.lock++
		req = false
	}
}

func (t *Term) hdata1(tx *Text, a int, r []rune) int {
	for i := range tx.l {
		l := &tx.l[i]
		if !l.open {
			continue
		}
		o := l.origin
		if a < o {
			// If the incoming span straddles the window's origin,
			// insert the portion starting at o before tx.rasp.data
			// marks it present.
			if a+len(r) > o {
				t.flinsert(l, r[o-a:], o)
			}
			continue
		}
		b := a - o - tx.rasp.missing(o, a)
		if b > l.f.NumChars {
			continue
		}
		t.flinsert(l, r, o+b)
	}
	tx.rasp.data(a, a+len(r), r)
	tx.rasp.clean()
	return len(r)
}

func (t *Term) hdata(m, a int, s []byte) int {
	tx := t.whichtext(m)
	if tx.lock != 0 {
		tx.lock--
	}
	if len(s) == 0 {
		return 0
	}
	r := make([]rune, 0, len(s))
	for i := 0; i < len(s); {
		ru, w := utf8.DecodeRune(s[i:])
		r = append(r, ru)
		i += w
	}
	return t.hdata1(tx, a, r)
}

func (t *Term) hdatarune(m, a int, r []rune) int {
	tx := t.whichtext(m)
	if tx.lock != 0 {
		tx.lock--
	}
	if len(r) == 0 {
		return 0
	}
	return t.hdata1(tx, a, r)
}

func (t *Term) hcut(m, a, old int) {
	if t.popup != nil && t.popup.l.text.tag == m {
		t.dismissPopup()
	}
	tx := t.whichtext(m)
	clearCenterReqs(tx)
	for i := range tx.l {
		l := &tx.l[i]
		if !l.open {
			continue
		}
		l.cleargoal()
		o := l.origin
		b := a - o - tx.rasp.missing(o, a)
		// must prevent b temporarily becoming unsigned
		if (b < 0 || b < l.f.NumChars) && a+old >= o {
			t.fldelete(l, cond(b < 0, o, o+b), a+old-tx.rasp.missing(o, a+old))
		}
		if a+old < o {
			l.origin -= old
			if i == tx.front {
				tx.reportedOrigin = -1
			}
		} else if a <= o {
			l.origin = a
			if i == tx.front && a < o {
				tx.reportedOrigin = -1
			}
		}
		if a+old < l.p0 {
			l.p0 -= old
		} else if a <= l.p0 {
			l.p0 = a
		}
		if a+old < l.p1 {
			l.p1 -= old
		} else if a <= l.p1 {
			l.p1 = a
		}
		if l.p0 == l.p1 {
			l.selback = false
		}
	}
	tx.rasp.resize(a, old, 0)
	tx.rasp.clean()
}

// hoptions records the editing options of a file, and lays its windows out
// again if the tab stops have moved.
func (t *Term) hoptions(tx *Text, tab, flags int) {
	tx.expand = flags&proto.OptionExpand != 0
	tx.indent = flags&proto.OptionIndent != 0
	if tab <= 0 || tab == tx.tab {
		return
	}
	if t.popup != nil && t.popup.l.text == tx {
		t.dismissPopup()
	}
	tx.tab = tab
	for i := range tx.l {
		l := &tx.l[i]
		if l.open {
			l.cleargoal()
			if t.flprepare(l) {
				l.f.SetTab(t.tabwidth(l))
			}
		}
	}
	t.hcheck(tx.tag)
}
