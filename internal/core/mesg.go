package core

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ixtenu/gamgee/internal/plumbmsg"
	"github.com/ixtenu/gamgee/internal/proto"
)

// Sam terminal message protocol.  Tmesg is terminal -> host.  Hmesg is host ->
// terminal.  Messages are framed: type byte, count low, count high, then count
// bytes of payload (little-endian integers within).

const (
	VERSION    = 2
	TBLOCKSIZE = 512
	DATASIZE   = utf8.UTFMax*TBLOCKSIZE + 30
	SNARFSIZE  = 32000
)

// Tmesg is a message type originating at the terminal (mesg.h enum Tmesg).
type Tmesg = proto.Tmesg

// Tmesg values (mesg.h enum Tmesg).
const (
	Tversion Tmesg = iota
	Tstartcmdfile
	Tcheck
	Trequest
	Torigin
	Tstartfile
	Tworkfile
	Ttype
	Tcut
	Tpaste
	Tsnarf
	Tstartnewfile
	Twrite
	Tclose
	Tlook
	Tsearch
	Tsend
	Tdclick
	Tstartsnarf
	Tsetsnarf
	Tack
	Texit
	Tplumb
	Texportsnarf
	Timportsnarf
	Tfeatures
	Tcheckdisk
	Tquit
	Tmessage
	Tcomplete
	Tundo
	Tcmd
	Tlayout
	Tview
	Tshelltype
	Tshellcut
	Tshellsig
	Twinsize
	Tline
	TMAX
)

// Hmesg is a message type originating at the host (mesg.h enum Hmesg).
type Hmesg = proto.Hmesg

// Hmesg values (mesg.h enum Hmesg).
const (
	Hversion Hmesg = iota
	Hbindname
	Hcurrent
	Hnewname
	Hmovname
	Hgrow
	Hcheck0
	Hcheck
	Hunlock
	Hdata
	Horigin
	Hunlockfile
	Hsetdot
	Hgrowdata
	Hmoveto
	Hclean
	Hdirty
	Hcut
	Hsetpat
	Hdelname
	Hclose
	Hsetsnarf
	Hsnarflen
	Hack
	Hexit
	Hplumb
	Hsnarf
	Hoptions
	Hcomplete
	Hconfig
	Hgetlayout
	Hsetlayout
	Hjumpto
	Hcandidates
	Hshell
	Hline
	HMAX
)

func (s *Sam) mesginit() {
	s.indata = make([]byte, DATASIZE+1)
	s.outdata = make([]byte, 2*DATASIZE+3)
	s.outmsg = 0
	s.outp = 0
}

// samname is the command window's file name.
var samname = []rune("~~sam~~")

// deferredMsg is a terminal message read from the wire while outflush was
// waiting for Tack, queued so it runs in order once outflush returns instead
// of re-entering fileupdate or outflush.
type deferredMsg struct {
	typ      Tmesg
	data     []byte
	extra    []byte
	canceled bool
}

// shellEdit records a single insertion or deletion applied to a shell window
// during an outflush batch so deferred terminal messages sent before the
// terminal saw the edit can have their buffer offsets transformed.
type shellEdit struct {
	tag      int
	isDelete bool
	p0       Posn
	n        Posn
}

// rcvchar reads one raw byte from the protocol input, buffering like mesg.c.
func (s *Sam) rcvchar() int {
	if s.deferextrap < len(s.deferextra) {
		c := s.deferextra[s.deferextrap]
		s.deferextrap++
		return int(c)
	}
	if s.rcvn <= 0 {
		n, _ := s.in.Read(s.rcvbuf[:])
		if n <= 0 {
			return -1
		}
		s.rcvn = n
		s.rcvi = 0
	}
	s.rcvn--
	c := s.rcvbuf[s.rcvi]
	s.rcvi++
	return int(c)
}

// outflushSafe reports whether a terminal message of type typ can run while
// outflush is waiting for Tack without mutating buffer/undo state or nesting
// fileupdate/outflush.  Once any message has been deferred during the current
// outflush, only Tack and Texit run immediately so strict FIFO wire order is
// preserved across all other messages.
func (s *Sam) outflushSafe(typ Tmesg) bool {
	if typ == Tack || typ == Texit || typ > TMAX {
		return true
	}
	if len(s.deferred) > 0 {
		return false
	}
	switch typ {
	case Tcheck, Trequest, Torigin, Tview, Tcmd, Tlayout, Tversion, Tfeatures:
		return true
	}
	return false
}

// rcv reads one framed message (type byte, 2-byte count, count payload bytes)
// and dispatches it, returning inmesg's result, or 0 at EOF.  rcvchar buffers
// and blocks for input; it returns -1 only once the input has closed, which is
// permanent, so unlike C's static state machine rcv need not resume a partial
// message on a later call.
func (s *Sam) rcv() int {
	if !s.waitack && len(s.deferred) > 0 {
		msg := s.deferred[0]
		s.deferred[0] = deferredMsg{}
		s.deferred = s.deferred[1:]
		if len(s.deferred) == 0 {
			s.deferred = nil
		}
		if msg.canceled {
			if msg.typ == Tlook || msg.typ == Tsend {
				s.termlocked++
			}
			return 1
		}
		copy(s.indata, msg.data)
		s.indata[len(msg.data)] = 0
		s.deferextra = msg.extra
		s.deferextrap = 0
		defer func() {
			s.deferextra = nil
			s.deferextrap = 0
		}()
		return s.inmesg(msg.typ)
	}
	typ := s.rcvchar()
	if typ == -1 {
		return 0
	}
	var hdr [2]byte
	for i := range hdr {
		c := s.rcvchar()
		if c == -1 {
			return 0
		}
		hdr[i] = byte(c)
	}
	count := int(binary.LittleEndian.Uint16(hdr[:]))
	if count > DATASIZE {
		s.panic("count>DATASIZE")
	}
	for i := 0; i < count; i++ {
		c := s.rcvchar()
		if c == -1 {
			return 0
		}
		s.indata[i] = byte(c)
	}
	s.indata[count] = 0
	t := Tmesg(typ)
	if s.waitack && !s.outflushSafe(t) {
		var extra []byte
		switch t {
		case Tsetsnarf:
			if count >= 2 {
				if m := int(binary.LittleEndian.Uint16(s.indata[:2])); m <= SNARFSIZE {
					extra = make([]byte, m)
					for i := range extra {
						c := s.rcvchar()
						if c == -1 {
							return 0
						}
						extra[i] = byte(c)
					}
				}
			}
		case Timportsnarf, Tcmd, Tlayout:
			if count >= 4 {
				m := int(binary.LittleEndian.Uint32(s.indata[:4]))
				extra = make([]byte, m)
				for i := range extra {
					c := s.rcvchar()
					if c == -1 {
						return 0
					}
					extra[i] = byte(c)
				}
			}
		}
		s.deferred = append(s.deferred, deferredMsg{
			typ:   t,
			data:  slices.Clone(s.indata[:count]),
			extra: extra,
		})
		return 1
	}
	return s.inmesg(t)
}

func (s *Sam) looktag(tag int) *File {
	for _, f := range s.file {
		if f.tag == tag {
			return f
		}
	}
	return nil
}

func (s *Sam) whichfile(tag int) *File {
	if f := s.looktag(tag); f != nil {
		return f
	}
	s.hiccough("") // C: hiccough((char*)0)
	return nil
}

func (s *Sam) inmesg(typ Tmesg) int {
	if typ > TMAX {
		s.panic("inmesg")
	}

	s.inp = 0
	switch typ {
	default:
		// unreachable
		s.panic("rcv unknown")

	case Tversion:
		s.tversion = s.inshort()

	case Tstartcmdfile:
		v := s.invlong() // for 64-bit pointers
		s.genstr = slices.Clone(samname)
		s.cmd = s.newfile()
		s.cmd.unread = false
		s.outTsv(Hbindname, s.cmd.tag, v)
		s.outTs(Hcurrent, s.cmd.tag)
		s.logsetname(s.cmd, s.genstr)
		s.cmd.rasp = Rasp{p: []uint32{}, init: true}
		s.telloptions(s.cmd)
		s.cmd.mod = false
		for len(s.cmdstr) > 0 {
			n := min(len(s.cmdstr), STRSIZE)
			s.loginsert(s.cmd, 0, s.cmdstr[:n])
			s.cmdstr = s.cmdstr[n:]
		}
		s.cmdstr = nil
		s.fileupdate(s.cmd, false, true)
		if s.deferUnlock {
			s.deferUnlock = false
			s.termlocked++
		} else {
			if s.termfeatures&proto.FeatureStartOpen != 0 && s.startfile != nil && s.startfile != s.cmd {
				s.current(s.startfile)
				s.outTs(Hcurrent, s.startfile.tag)
			}
			s.startfile = nil
			s.outT0(Hunlock)
		}

	case Tcheck:
		tag := s.inshort()
		if s.waitack || s.waitlayout {
			if f := s.looktag(tag); f != nil {
				s.outTs(Hcheck, f.tag)
			}
			break
		}
		// go through whichfile to check the tag
		s.outTs(Hcheck, s.whichfile(tag).tag)

	case Trequest:
		tag := s.inshort()
		p0 := s.inposn()
		p1 := p0 + Posn(s.inshort())
		var f *File
		if s.waitack || s.waitlayout {
			f = s.looktag(tag)
			if f == nil {
				break
			}
		} else {
			f = s.whichfile(tag)
		}
		if f.unread {
			// unreachable
			s.panic("Trequest: unread")
		}
		if p1 > f.b.nc() {
			p1 = f.b.nc()
		}
		// can happen e.g. scrolling during command
		if p0 > f.b.nc() {
			p0 = f.b.nc()
		}
		var r Range
		var buf []rune
		if p0 == p1 {
			r.p1 = p0
			r.p2 = p0
		} else {
			r = s.rdata(&f.rasp, p0, p1-p0)
			buf = make([]rune, r.p2-r.p1)
			s.bufread(&f.b, r.p1, buf)
		}
		s.outTslS(Hdata, f.tag, r.p1, buf)

	case Torigin:
		sh := s.inshort()
		l := s.inposn()
		l1 := s.inposn()
		var f *File
		if s.waitack || s.waitlayout {
			f = s.looktag(sh)
			if f == nil {
				break
			}
		} else {
			f = s.whichfile(sh)
		}
		s.lookorigin(f, l, l1)

	case Tstartfile:
		s.termlocked++
		f := s.whichfile(s.inshort())
		if !f.rasp.init { // this might be a duplicate message
			f.rasp = Rasp{p: []uint32{}, init: true}
		}
		if s.curfile != nil && s.curfile != f && s.curfile != s.cmd && !s.curfile.isShell() && !s.curfile.unread {
			s.recordjump(s.curfile, s.curfile.dot.r)
			s.justSwitched = nil
		}
		s.current(f)
		f.torigin = 0
		f.hasOrigin = !f.isShell() && s.termfeatures&proto.FeatureJumpOrigin != 0
		s.outTsv(Hbindname, f.tag, s.invlong())
		s.telloptions(f)
		if f.isShell() {
			flags := 0
			if f.shell.alive {
				flags |= proto.ShellAlive
			}
			s.tellshell(f, flags)
		}
		s.outTs(Hcurrent, f.tag)
		if f.unread {
			s.load(f)
		} else {
			if f.b.nc() > 0 {
				s.rgrow(&f.rasp, 0, f.b.nc())
				s.outTsll(Hgrow, f.tag, 0, f.b.nc())
			}
			s.outTs(Hcheck0, f.tag)
			s.moveto(f, f.dot.r)
		}

	case Tworkfile:
		i := s.inshort()
		f := s.whichfile(i)
		oldf := s.curfile
		p1 := s.inposn()
		p2 := s.inposn()
		if f.isShell() {
			nc := f.b.nc()
			p1 = min(p1, nc)
			p2 = min(p2, nc)
			if p2 < p1 {
				p1 = p2
			}
		}
		if oldf != nil && oldf != f && oldf != s.cmd && !oldf.isShell() && !oldf.unread {
			s.recordjump(oldf, oldf.dot.r)
		}
		if f != s.justSwitched || p1 != f.dot.r.p1 || p2 != f.dot.r.p2 {
			s.justSwitched = nil
		}
		s.current(f)
		f.dot.r.p1 = p1
		f.dot.r.p2 = p2
		f.tdot = f.dot.r

	case Ttype:
		f := s.whichfile(s.inshort())
		if f != s.cmd {
			s.justSwitched = nil
		}
		p0 := s.inposn()
		str := []rune(s.indataString())
		i := Posn(len(str))
		s.loginsert(f, p0, str)
		if s.fileupdate(f, false, false) {
			s.seq++
		}
		if f == s.cmd && p0 == f.b.nc()-i && i > 0 && str[i-1] == '\n' {
			s.termlocked++
			s.termcommand()
		}
		// terminal knows this already
		f.dot.r.p1 = p0 + i
		f.dot.r.p2 = p0 + i
		f.tdot = f.dot.r

	case Tcut:
		f := s.whichfile(s.inshort())
		if f != s.cmd {
			s.justSwitched = nil
		}
		p0 := s.inposn()
		p1 := s.inposn()
		s.logdelete(f, p0, p1)
		if s.fileupdate(f, false, false) {
			f.cutseq = f.seq
			s.seq++
		}
		f.dot.r.p1 = p0
		f.dot.r.p2 = p0
		f.tdot = f.dot.r // terminal knows the value of dot already

	case Tundo:
		// A chord that undoes the one before it, as in acme: a paste
		// straight after a cut undoes the cut, and a cut after a paste
		// undoes the paste, with the Tcut that went before it if the
		// paste replaced a selection.  Each is undone only if nothing
		// else has changed the file since, and undoing it puts back the
		// file's changed state as well as the text.
		f := s.whichfile(s.inshort())
		if f != s.cmd {
			s.justSwitched = nil
		}
		bits := s.inshort()
		if bits&proto.UndoPaste != 0 && f.pasteseq != 0 && f.seq == f.pasteseq {
			f.dot.r.p1, f.dot.r.p2 = s.undostep(f, true)
			f.pasteseq = 0
		}
		if bits&proto.UndoCut != 0 && f.cutseq != 0 && f.seq == f.cutseq {
			f.dot.r.p1, f.dot.r.p2 = s.undostep(f, true)
			f.cutseq = 0
		}
		// The terminal's selection moved with the text it was told of;
		// tell it where the selection is, whatever it was told before.
		f.tdot.p1 = -1
		s.telldot(f)
		s.outTs(Hunlockfile, f.tag)

	case Tpaste:
		f := s.whichfile(s.inshort())
		if f != s.cmd {
			s.justSwitched = nil
		}
		p0 := s.inposn()
		if f.isShell() && p0 > f.b.nc() {
			p0 = f.b.nc()
		}
		if f.isShell() && f.shell.alive && p0 >= f.shell.outpt && s.shellPasswordMode(f, f.shell) {
			if n := s.snarfbuf.nc(); n > 0 {
				var raw []byte
				for l := Posn(0); l < n; {
					s.checkstop()
					m := min(n-l, BLOCKSIZE)
					s.bufread(&s.snarfbuf, l, s.genbuf[:m])
					raw = append(raw, string(s.genbuf[:m])...)
					l += m
				}
				f.shell.notePasswordBytes(raw)
				f.shell.enqueueWrite(shellWriteOp{data: raw})
			}
			s.outTs(Hunlockfile, f.tag)
			break
		}
		for l := Posn(0); l < s.snarfbuf.nc(); {
			s.checkstop()
			m := min(s.snarfbuf.nc()-l, BLOCKSIZE)
			s.bufread(&s.snarfbuf, l, s.genbuf[:m])
			s.loginsert(f, p0, s.genbuf[:m])
			l += m
		}
		if s.fileupdate(f, false, true) {
			f.pasteseq = f.seq
			s.seq++
		}
		f.dot.r.p1 = p0
		f.dot.r.p2 = p0 + s.snarfbuf.nc()
		f.tdot.p1 = -1 // force telldot to tell (arguably a BUG)
		s.telldot(f)
		s.outTs(Hunlockfile, f.tag)

	case Tsnarf:
		i := s.inshort()
		p0 := s.inposn()
		p1 := s.inposn()
		f := s.whichfile(i)
		if f.isShell() {
			nc := f.b.nc()
			p0 = min(p0, nc)
			p1 = min(p1, nc)
			if p1 < p0 {
				p0 = p1
			}
		}
		s.snarf(f, p0, p1, &s.snarfbuf, false)

	case Tstartnewfile:
		if s.termfeatures&proto.FeatureLockNewfile != 0 {
			s.termlocked++
		}
		v := s.invlong()
		if s.curfile != nil && s.curfile != s.cmd && !s.curfile.isShell() && !s.curfile.unread {
			s.recordjump(s.curfile, s.curfile.dot.r)
			s.justSwitched = nil
		}
		s.genstr = slices.Clone(empty)
		f := s.newfile()
		f.rasp = Rasp{p: []uint32{}, init: true}
		f.torigin = 0
		f.hasOrigin = s.termfeatures&proto.FeatureJumpOrigin != 0
		s.outTsv(Hbindname, f.tag, v)
		s.telloptions(f)
		s.logsetname(f, s.genstr)
		s.outTs(Hcurrent, f.tag)
		s.current(f)
		s.load(f)

	case Twrite:
		s.termlocked++
		i := s.inshort()
		f := s.whichfile(i)
		s.addr.r.p1 = 0
		s.addr.r.p2 = f.b.nc()
		if f.isShell() || len(f.name) == 0 {
			s.error(Enoname)
		}
		s.genstr = slices.Clone(f.name)
		s.writef(f)
		if len(s.tidies) > 0 {
			// No command is running to apply the change when it
			// ends.
			if s.fileupdate(f, false, true) {
				s.seq++
			}
			s.tidydone()
		}

	case Tclose:
		s.termlocked++
		i := s.inshort()
		f := s.whichfile(i)
		s.current(f)
		s.trytoclose(f)
		// if trytoclose fails, will error out
		s.delete(f)

	case Tlook:
		s.termlocked++
		f := s.whichfile(s.inshort())
		p0 := s.inposn()
		p1 := s.inposn()
		if f.isShell() {
			nc := f.b.nc()
			p0 = min(p0, nc)
			p1 = min(p1, nc)
			if p1 < p0 {
				p0 = p1
			}
		}
		s.setgenstr(f, p0, p1)
		for l := Posn(0); l < Posn(len(s.genstr)); l++ {
			if strings.ContainsRune(".*+?(|)\\[]^$", s.genstr[l]) {
				s.genstr = s.insertString(s.genstr, []rune("\\"), l)
				l++
			}
		}
		s.nextmatch(f, s.genstr, p1, 1)
		s.justSwitched = nil
		if s.sel.p[0] != (Range{p0, p1}) {
			s.recordjump(f, Range{p0, p1})
		}
		s.moveto(f, s.sel.p[0])

	case Tsearch:
		s.termlocked++
		if s.curfile == nil {
			// untested: no plumber / no current file /
			// always-NUL-terminated input
			s.error(Enofile)
		}
		if len(s.lastpat) == 0 {
			// unreachable
			s.panic("Tsearch")
		}
		oldr := s.curfile.dot.r
		s.nextmatch(s.curfile, s.lastpat, s.curfile.dot.r.p2, 1)
		s.justSwitched = nil
		if s.sel.p[0] != oldr {
			s.recordjump(s.curfile, oldr)
		}
		s.moveto(s.curfile, s.sel.p[0])

	case Tsend:
		s.termlocked++
		tag := s.inshort()
		p0 := s.inposn()
		p1 := s.inposn()
		if s.termfeatures&proto.FeatureShell != 0 && tag != s.cmd.tag {
			if f := s.looktag(tag); f != nil {
				if f.isShell() {
					s.shellSend(f, p0, p1)
					break
				}
			} else if tag != 0 {
				s.whichfile(tag)
			}
		}
		s.setgenstr(s.cmd, p0, p1)
		bufreset(&s.snarfbuf)
		s.bufinsert(&s.snarfbuf, 0, s.genstr)
		s.outTl(Hsnarflen, Posn(len(s.genstr)))
		if s.genstr[Posn(len(s.genstr))-1] != '\n' {
			s.genstr = s.appendString(s.genstr, '\n')
		}
		s.loginsert(s.cmd, s.cmd.b.nc(), s.genstr)
		s.fileupdate(s.cmd, false, true)
		s.cmd.dot.r.p1 = s.cmd.b.nc()
		s.cmd.dot.r.p2 = s.cmd.b.nc()
		s.telldot(s.cmd)
		s.termcommand()

	case Tdclick:
		f := s.whichfile(s.inshort())
		p1 := s.inposn()
		if f.isShell() && p1 > f.b.nc() {
			p1 = f.b.nc()
		}
		s.doubleclick(f, p1)
		f.tdot.p1 = p1
		f.tdot.p2 = p1
		s.telldot(f)
		s.outTs(Hunlockfile, f.tag)

	case Tstartsnarf:
		if s.snarfbuf.nc() <= 0 { // nothing to export
			s.outTs(Hsetsnarf, 0)
			break
		}
		m := s.snarfbuf.nc()
		truncated := false
		if m > SNARFSIZE {
			m = SNARFSIZE
			truncated = true
		}
		rp := make([]rune, m)
		s.bufread(&s.snarfbuf, 0, rp)
		c := string(rp)
		if len(c) > SNARFSIZE {
			c = string(truncRunes(rp, SNARFSIZE))
			truncated = true
		}
		if truncated {
			s.dprint("?warning: snarf buffer truncated\n")
		}
		s.outTs(Hsetsnarf, len(c))
		s.Write(s.out, []byte(c))

	case Tsetsnarf:
		m := s.inshort()
		if m > SNARFSIZE {
			s.error(Etoolong)
		}
		cb := make([]byte, m)
		for i := range m {
			cb[i] = byte(s.rcvchar())
		}
		bufreset(&s.snarfbuf)
		s.bufinsert(&s.snarfbuf, 0, []rune(string(cb)))
		s.outT0(Hunlock)

	case Texportsnarf:
		// Unlike Tstartsnarf, this sends the whole buffer and leaves it
		// alone.
		rp := make([]rune, s.snarfbuf.nc())
		s.bufread(&s.snarfbuf, 0, rp)
		c := []byte(string(rp))
		s.outTl(Hsnarf, Posn(len(c)))
		s.Write(s.out, c)

	case Timportsnarf:
		cb := make([]byte, s.inposn())
		for i := range cb {
			c := s.rcvchar()
			if c == -1 {
				return 0
			}
			cb[i] = byte(c)
		}
		bufreset(&s.snarfbuf)
		rs, _, _ := decode(nil, cb, true)
		s.bufinsert(&s.snarfbuf, 0, rs)
		s.outTl(Hsnarflen, s.snarfbuf.nc())

	case Tfeatures:
		s.termfeatures = uint32(s.inposn())
		for _, f := range s.file {
			s.telloptions(f)
		}

	case Tcheckdisk:
		// The terminal holds its typing until it is unlocked, after the
		// changes that reloading makes have reached it.
		s.termlocked++
		n := s.cmd.b.nc()
		s.checkdisk()
		s.cmdupdate()
		if end := s.cmd.b.nc(); end != n {
			// Bring what was said about it into view.
			s.moveto(s.cmd, Range{end, end})
		}

	case Tquit:
		// The window's close button.  As q, it warns once while files
		// have unwritten changes; asked again, it keeps them, as the
		// end of a lost terminal does, rather than throwing them away.
		s.termlocked++
		s.trytoquit()
		for _, f := range s.file {
			if f != s.cmd && fileisdirty(f) {
				s.rescue()
				s.exits("unwritten")
			}
		}
		s.exits("0")

	case Tmessage:
		// What the terminal has to say, such as why it could not open
		// what the user asked it to, goes where the host's own
		// complaints go.
		s.termlocked++
		s.dprint("%s\n", s.indataString())
		s.cmdupdate()
		end := s.cmd.b.nc()
		s.moveto(s.cmd, Range{end, end})

	case Tcomplete:
		// Completion of the file name before the terminal's cursor.
		// The answer is the text to type there, which the terminal
		// types once it is unlocked.  When the terminal understands
		// Hcandidates and ambiguity prevents further completion, the
		// matching names follow.
		s.termlocked++
		f := s.whichfile(s.inshort())
		p := s.inposn()
		if f.isShell() && p > f.b.nc() {
			p = f.b.nc()
		}
		wantList := s.termfeatures&proto.FeatureCompleteList != 0
		res := s.completion(f, p, wantList)
		s.outstart(Hcomplete)
		s.outshort(f.tag)
		s.outlong(int(p))
		s.outcopy([]byte(res.add))
		s.outsend()
		if wantList && len(res.candidates) > 0 {
			flags := 0
			if res.quote {
				flags |= proto.CompleteQuote
			}
			s.outstart(Hcandidates)
			s.outshort(f.tag)
			s.outlong(int(p))
			s.outlong(res.total)
			s.outshort(flags)
			s.outshort(res.prefixLen)
			for i, name := range res.candidates {
				if i > 0 {
					s.outcopy([]byte{'\n'})
				}
				s.outcopy([]byte(name))
			}
			s.outsend()
		}

	case Tcmd:
		// Commands to run without inserting them into the command
		// window.  They are queued rather than run here so they never
		// nest inside outflush, and wait until inputc regains control.
		cb := make([]byte, s.inposn())
		for i := range cb {
			c := s.rcvchar()
			if c == -1 {
				return 0
			}
			cb[i] = byte(c)
		}
		s.termlocked++
		r := decodeCmd(cb)
		if len(r) > 0 && r[len(r)-1] != '\n' {
			r = append(r, '\n')
		}
		if len(r) > 0 {
			s.cmdq = append(s.cmdq, r)
		}

	case Tlayout:
		cb := make([]byte, s.inposn())
		for i := range cb {
			c := s.rcvchar()
			if c == -1 {
				return 0
			}
			cb[i] = byte(c)
		}
		s.layoutdata = cb
		s.waitlayout = false

	case Tview:
		tag := s.inshort()
		origin := s.inposn()
		for _, f := range s.file {
			if f.tag == tag {
				if f != s.cmd && !f.isShell() && !f.unread {
					f.torigin = min(max(origin, 0), f.b.nc())
					f.hasOrigin = true
				}
				break
			}
		}

	case Tshelltype:
		f := s.whichfile(s.inshort())
		p0 := s.inposn()
		flags := s.inshort()
		str := []rune(s.indataString())
		s.justSwitched = nil
		s.shellType(f, p0, flags, str)

	case Tshellcut:
		f := s.whichfile(s.inshort())
		p0 := s.inposn()
		p1 := s.inposn()
		flags := s.inshort()
		s.justSwitched = nil
		s.shellCut(f, p0, p1, flags)

	case Tshellsig:
		f := s.whichfile(s.inshort())
		sig := s.inshort()
		s.shellSig(f, sig)

	case Twinsize:
		f := s.whichfile(s.inshort())
		cols := s.inshort()
		rows := s.inshort()
		s.shellWinsize(f, cols, rows)

	case Tline:
		f := s.whichfile(s.inshort())
		p := s.inposn()
		kind := s.inshort()
		target, flags := s.linepos(f, p, kind)
		s.outstart(Hline)
		s.outshort(f.tag)
		s.outlong(int(target))
		s.outshort(flags)
		s.outsend()

	case Tack:
		s.waitack = false

	case Tplumb:
		f := s.whichfile(s.inshort())
		p0 := s.inposn()
		p1 := s.inposn()
		// wdir is the directory holding the file.
		name := string(f.name)
		var wdir string
		if isAbsPath(name) {
			// untested: the test harness opens files by relative
			// path (the temp dir is dynamic), so f.name is never
			// absolute here.
			wdir = cleanname(name)
		} else {
			cwd, _ := Getwd()
			wdir = cleanname(cwd + "/" + name)
		}
		if i := strings.LastIndexByte(wdir, '/'); i >= 0 {
			if i == 2 && len(wdir) >= 3 && wdir[1] == ':' {
				wdir = wdir[:3]
			} else {
				wdir = wdir[:i]
			}
		}
		var attr *plumbmsg.Attribute
		if p1 <= p0 {
			// A click, not a sweep: expand to the surrounding
			// white-space-delimited word and record where in it
			// the click fell.
			p := p0
			for p0 > 0 {
				if i := filereadc(f, p0-1); i == ' ' || i == '\t' || i == '\n' {
					break
				}
				p0--
			}
			for p1 < f.b.nc() {
				if i := filereadc(f, p1); i == ' ' || i == '\t' || i == '\n' {
					break
				}
				p1++
			}
			attr = &plumbmsg.Attribute{Name: "click", Value: fmt.Sprintf("%d", p-p0)}
		}
		if p0 == p1 || p1-p0 >= BLOCKSIZE {
			break
		}
		s.setgenstr(f, p0, p1)
		m := &plumbmsg.Message{
			Src:  "sam",
			Dir:  wdir,
			Type: "text",
			Attr: attr,
			Data: []byte(string(s.genstr)),
		}
		var buf bytes.Buffer
		m.Send(&buf)
		s.outTs(Hplumb, buf.Len())
		s.Write(s.out, buf.Bytes())

	case Texit:
		s.exits("0")
	}
	return 1
}

// indataString returns the NUL-terminated text remaining at s.inp.
func (s *Sam) indataString() string {
	b := s.indata[s.inp:]
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	// untested: no plumber / no current file / always-NUL-terminated input
	return string(b)
}

// snarf copies f[p1:p2] into buf (mesg.c snarf).
func (s *Sam) snarf(f *File, p1, p2 Posn, buf *Buffer, emptyok bool) {
	if !emptyok && p1 == p2 {
		return
	}
	bufreset(buf)
	// stage through genbuf to avoid compaction problems (vestigial).
	// Defensive clamp: callers pass an addressed range, so p2 should
	// already be within the file; C flags this as "can't happen", warns,
	// then clamps.
	if p2 > f.b.nc() {
		fmt.Fprintf(s.err, "bad snarf addr p1=%d p2=%d f->b.nc=%d\n", p1, p2, f.b.nc())
		p2 = f.b.nc()
	}
	for l := p1; l < p2; {
		s.checkstop()
		i := min(p2-l, BLOCKSIZE)
		s.bufread(&f.b, l, s.genbuf[:i])
		s.bufinsert(buf, buf.nc(), s.genbuf[:i])
		l += i
	}
}

func (s *Sam) inshort() int {
	n := binary.LittleEndian.Uint16(s.indata[s.inp:])
	s.inp += 2
	return int(n)
}

func (s *Sam) inposn() Posn {
	n := binary.LittleEndian.Uint32(s.indata[s.inp:])
	s.inp += 4
	return Posn(n)
}

func (s *Sam) invlong() int64 {
	v := binary.LittleEndian.Uint64(s.indata[s.inp:])
	s.inp += 8
	return int64(v)
}

func (s *Sam) setgenstr(f *File, p0, p1 Posn) {
	if p0 != p1 {
		if p1-p0 >= TBLOCKSIZE {
			s.error(Etoolong)
		}
		s.extendString(p1 - p0)
		s.bufread(&f.b, p0, s.genbuf[:p1-p0])
		s.genstr = append(s.genstr[:0], s.genbuf[:p1-p0]...)
	} else {
		if s.snarfbuf.nc() == 0 {
			s.error(Eempty)
		}
		if s.snarfbuf.nc() > TBLOCKSIZE {
			s.error(Etoolong)
		}
		s.bufread(&s.snarfbuf, 0, s.genbuf[:s.snarfbuf.nc()])
		s.genstr = append(s.genstr[:0], s.genbuf[:s.snarfbuf.nc()]...)
	}
}

func (s *Sam) outT0(typ Hmesg) {
	s.outstart(typ)
	s.outsend()
}

func (s *Sam) outTl(typ Hmesg, l Posn) {
	s.outstart(typ)
	s.outlong(int(l))
	s.outsend()
}

func (s *Sam) outTs(typ Hmesg, sh int) {
	s.outstart(typ)
	s.outshort(sh)
	s.outsend()
}

func (s *Sam) outS(str []rune) {
	s.outcopy([]byte(string(str)))
}

// truncRunes returns the longest prefix of r whose UTF-8 encoding (as produced
// by string(r)) is at most maxBytes bytes.
func truncRunes(r []rune, maxBytes int) []rune {
	n := 0
	for i, c := range r {
		w := utf8.RuneLen(c)
		if w < 0 {
			w = utf8.RuneLen(utf8.RuneError)
		}
		if n+w > maxBytes {
			return r[:i]
		}
		n += w
	}
	return r
}

func (s *Sam) outTsS(typ Hmesg, s1 int, str []rune) {
	s.outstart(typ)
	s.outshort(s1)
	s.outS(str)
	s.outsend()
}

func (s *Sam) outTslS(typ Hmesg, s1 int, l1 Posn, str []rune) {
	s.outstart(typ)
	s.outshort(s1)
	s.outlong(int(l1))
	s.outS(str)
	s.outsend()
}

func (s *Sam) outTS(typ Hmesg, str []rune) {
	s.outstart(typ)
	s.outS(str)
	s.outsend()
}

func (s *Sam) outTsllS(typ Hmesg, s1 int, l1, l2 Posn, str []rune) {
	s.outstart(typ)
	s.outshort(s1)
	s.outlong(int(l1))
	s.outlong(int(l2))
	s.outS(str)
	s.outsend()
}

func (s *Sam) outTsll(typ Hmesg, sh int, l1, l2 Posn) {
	s.outstart(typ)
	s.outshort(sh)
	s.outlong(int(l1))
	s.outlong(int(l2))
	s.outsend()
}

func (s *Sam) outTsl(typ Hmesg, sh int, l Posn) {
	s.outstart(typ)
	s.outshort(sh)
	s.outlong(int(l))
	s.outsend()
}

func (s *Sam) outTsv(typ Hmesg, sh int, v int64) {
	s.outstart(typ)
	s.outshort(sh)
	s.outvlong(v)
	s.outsend()
}

func (s *Sam) outstart(typ Hmesg) {
	s.outdata[s.outmsg] = byte(typ)
	s.outp = s.outmsg + 3
}

func (s *Sam) outcopy(data []byte) {
	copy(s.outdata[s.outp:], data)
	s.outp += len(data)
}

func (s *Sam) outshort(v int) {
	binary.LittleEndian.PutUint16(s.outdata[s.outp:], uint16(v))
	s.outp += 2
}

func (s *Sam) outlong(l int) {
	binary.LittleEndian.PutUint32(s.outdata[s.outp:], uint32(l))
	s.outp += 4
}

func (s *Sam) outvlong(v int64) {
	binary.LittleEndian.PutUint64(s.outdata[s.outp:], uint64(v))
	s.outp += 8
}

func (s *Sam) outsend() {
	if s.outp >= len(s.outdata) {
		// unreachable
		s.panic("outsend")
	}
	outcount := s.outp - s.outmsg - 3
	binary.LittleEndian.PutUint16(s.outdata[s.outmsg+1:], uint16(outcount))
	s.outmsg = s.outp
	if !s.outbuffered {
		n := s.outmsg
		if _, err := s.out.Write(s.outdata[:n]); err != nil {
			// untested
			s.rescue()
		}
		s.outmsg = 0
	}
}

func (s *Sam) needoutflush() bool {
	return s.outmsg >= DATASIZE
}

func (s *Sam) outflush() {
	if s.outmsg == 0 {
		s.pendingShellEdits = s.pendingShellEdits[:0]
		return
	}
	edits := s.pendingShellEdits
	s.pendingShellEdits = nil
	s.outbuffered = false
	// flow control
	s.outT0(Hack)
	s.waitack = true
	defer func() {
		s.waitack = false
		s.outmsg = 0
		s.outbuffered = true
		if len(edits) > 0 && len(s.deferred) > 0 {
			s.transformDeferred(edits)
		}
	}()
	for s.waitack {
		if s.stopped() {
			s.abortstop()
		}
		if s.rcv() == 0 {
			// untested
			s.abortstopStatus("eof")
		}
	}
}

// transformDeferred updates buffer offsets inside deferred terminal messages
// targeting a shell window that was mutated by edits during the outflush that
// just received Tack.  Because the terminal processes edits before sending
// Tack, every user-action message deferred before Tack was computed against the
// pre-edit terminal buffer.
func (s *Sam) transformDeferred(edits []shellEdit) {
	for i := range s.deferred {
		msg := &s.deferred[i]
		if msg.canceled || len(msg.data) < 6 {
			continue
		}
		tag := int(binary.LittleEndian.Uint16(msg.data[0:2]))
		for _, ed := range edits {
			if ed.tag != tag || ed.n <= 0 {
				continue
			}
			transformShellMsg(msg, ed)
			if msg.canceled {
				break
			}
		}
	}
}

func transformShellPos(p Posn, ed shellEdit) Posn {
	if !ed.isDelete {
		if p >= ed.p0 {
			return p + ed.n
		}
		return p
	}
	if p >= ed.p0+ed.n {
		return p - ed.n
	}
	if p > ed.p0 {
		return ed.p0
	}
	return p
}

func transformShellRange(p0, p1 Posn, ed shellEdit) (r0, r1 Posn, straddled, emptied bool) {
	if p1 < p0 {
		p0, p1 = p1, p0
	}
	if p0 == p1 {
		p := transformShellPos(p0, ed)
		return p, p, false, false
	}
	if !ed.isDelete {
		if p1 <= ed.p0 {
			return p0, p1, false, false
		}
		if p0 >= ed.p0 {
			return p0 + ed.n, p1 + ed.n, false, false
		}
		// Insertion landed strictly inside [p0, p1).
		return p0, p1 + ed.n, true, false
	}
	r0 = transformShellPos(p0, ed)
	r1 = transformShellPos(p1, ed)
	return r0, r1, false, r0 == r1
}

func transformShellMsg(msg *deferredMsg, ed shellEdit) {
	d := msg.data
	switch msg.typ {
	case Tshelltype:
		if len(d) < 8 {
			return
		}
		flags := int(binary.LittleEndian.Uint16(d[6:8]))
		if flags&proto.ShellTypeAtEnd != 0 {
			return
		}
		p0 := Posn(binary.LittleEndian.Uint32(d[2:6]))
		binary.LittleEndian.PutUint32(d[2:6], uint32(transformShellPos(p0, ed)))

	case Tpaste, Tdclick, Tcomplete, Tline:
		if len(d) < 6 {
			return
		}
		p0 := Posn(binary.LittleEndian.Uint32(d[2:6]))
		binary.LittleEndian.PutUint32(d[2:6], uint32(transformShellPos(p0, ed)))

	case Tworkfile:
		if len(d) < 10 {
			return
		}
		p0 := Posn(binary.LittleEndian.Uint32(d[2:6]))
		p1 := Posn(binary.LittleEndian.Uint32(d[6:10]))
		r0, r1, _, _ := transformShellRange(p0, p1, ed)
		binary.LittleEndian.PutUint32(d[2:6], uint32(r0))
		binary.LittleEndian.PutUint32(d[6:10], uint32(r1))

	case Tshellcut, Tsnarf:
		if len(d) < 10 {
			return
		}
		p0 := Posn(binary.LittleEndian.Uint32(d[2:6]))
		p1 := Posn(binary.LittleEndian.Uint32(d[6:10]))
		r0, r1, straddled, _ := transformShellRange(p0, p1, ed)
		if straddled {
			// Avoid cutting or snarfing unseen output inserted
			// mid-selection.
			r1 = r0
		}
		binary.LittleEndian.PutUint32(d[2:6], uint32(r0))
		binary.LittleEndian.PutUint32(d[6:10], uint32(r1))

	case Tlook, Tsend, Tplumb:
		if len(d) < 10 {
			return
		}
		p0 := Posn(binary.LittleEndian.Uint32(d[2:6]))
		p1 := Posn(binary.LittleEndian.Uint32(d[6:10]))
		r0, r1, straddled, emptied := transformShellRange(p0, p1, ed)
		if straddled || emptied {
			// Cancel rather than acting on snarfbuf or unseen
			// output.
			msg.canceled = true
			return
		}
		binary.LittleEndian.PutUint32(d[2:6], uint32(r0))
		binary.LittleEndian.PutUint32(d[6:10], uint32(r1))
	}
}
