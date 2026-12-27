package core

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/ixtenu/gamgee/internal/proto"
)

func (s *Sam) resetxec() {
	s.glooping = 0
	s.nest = 0
	s.inbrace = 0
}

func (s *Sam) cmdexec(f *File, cp *Cmd) bool {
	s.checkstop()
	if f != nil && f.unread {
		s.load(f)
	}
	if f == nil && (cp.addr == nil || cp.addr.typ != '"') &&
		!strings.ContainsRune("bBCLjnqSUXYW!", cp.cmdc) &&
		cp.cmdc != ('c'|0x100) && !(cp.cmdc == 'D' && cp.ctext != nil) {
		s.error(Enofile)
	}
	prevf := f
	var prevr Range
	if prevf != nil && !prevf.unread {
		prevr = prevf.dot.r
	}
	if cp.cmdc != '\n' && cp.cmdc != 'b' && cp.cmdc != 'B' {
		s.justSwitched = nil
	}
	i := lookup(cp.cmdc)
	if i >= 0 && cmdtab[i].defaddr != aNo {
		ap := cp.addr
		if ap == nil && cp.cmdc != '\n' {
			cp.addr = newaddr()
			ap = cp.addr
			ap.typ = '.'
			if cmdtab[i].defaddr == aAll {
				ap.typ = '*'
			}
		} else if ap != nil && ap.typ == '"' && ap.next == nil && cp.cmdc != '\n' {
			ap.next = newaddr()
			ap.next.typ = '.'
			if cmdtab[i].defaddr == aAll {
				ap.next.typ = '*'
			}
		}
		if cp.addr != nil { // may be false for '\n' (only)
			var none Address
			if f != nil {
				s.addr = s.address(ap, f.dot, 0)
			} else { // a "
				s.addr = s.address(ap, none, 0)
			}
			f = s.addr.f
		}
	}
	s.current(f)
	if cp.cmdc == '\n' {
		if cp.addr != nil {
			coalesced := s.justSwitched == f && prevf == f
			s.justSwitched = nil
			if !coalesced && prevf != nil && !prevf.unread && (prevf != f || s.addr.r != prevr) {
				s.recordjump(prevf, prevr)
			}
		} else {
			s.justSwitched = nil
		}
	}
	switch cp.cmdc {
	case '{':
		var a Address
		if cp.addr != nil {
			if f != nil {
				a = s.address(cp.addr, f.dot, 0)
			} else { // a "
				var none Address
				a = s.address(cp.addr, none, 0)
			}
			s.current(a.f)
		} else {
			a = f.dot
		}
		s.inbrace++
		for cp = cp.ccmd; cp != nil; cp = cp.next {
			a.f.dot = a
			s.cmdexec(a.f, cp)
		}
		s.inbrace--
	default:
		return cmdtab[i].fn(s, f, cp)
	}
	return true
}

func (s *Sam) a_cmd(f *File, cp *Cmd) bool {
	return s.append(f, cp, s.addr.r.p2)
}

func (s *Sam) b_cmd(f *File, cp *Cmd) bool {
	oldf := s.curfile
	var oldr Range
	if oldf != nil && !oldf.unread {
		oldr = oldf.dot.r
	}
	var jumps []fileJump
	if cp.cmdc == 'b' {
		f, jumps = s.tofile(cp.ctext)
	} else {
		f, jumps = s.getfile(cp.ctext)
		if f == nil {
			return true
		}
	}
	switched := oldf != nil && !oldf.unread && oldf != f
	if switched {
		s.recordjump(oldf, oldr)
	}
	hasline := f.hasinitline || len(jumps) > 0
	if f.unread {
		s.load(f)
	} else if s.nest == 0 {
		if cp.cmdc == 'B' {
			s.genstr = slices.Clone(f.name)
		}
		s.filename(f)
	}
	for _, j := range jumps {
		if j.f == f && !switched {
			olddot := f.dot.r
			oldOrigin, oldHasOrigin := f.torigin, f.hasOrigin
			s.gotoline(j.f, j.line)
			if f.dot.r != olddot {
				s.recordjumpOrigin(f, olddot, oldOrigin, oldHasOrigin)
			}
			continue
		}
		s.gotoline(j.f, j.line)
	}
	if switched && !hasline && s.nest == 0 {
		s.justSwitched = f
	} else {
		s.justSwitched = nil
	}
	return true
}

func (s *Sam) c_cmd(f *File, cp *Cmd) bool {
	s.logdelete(f, s.addr.r.p1, s.addr.r.p2)
	f.ndot.r.p1 = s.addr.r.p2
	f.ndot.r.p2 = s.addr.r.p2
	return s.append(f, cp, s.addr.r.p2)
}

// C_cmd reloads the configuration file (via Config.ReloadConfig, if set) and
// re-reads .editorconfig files for open files.  Like o and cd, it is not
// recorded for undo.
func (s *Sam) C_cmd(f *File, cp *Cmd) bool {
	var wasRescued map[*File]bool
	if s.reloadConfig != nil {
		hc, err := s.reloadConfig()
		if err != nil {
			s.hiccough("?" + err.Error())
		}
		wasRescued = make(map[*File]bool, len(s.file))
		for _, g := range s.file {
			if g != s.cmd && !g.isShell() && !g.unread {
				wasRescued[g] = s.options(g).Rescue
			}
		}
		for _, w := range hc.Warnings {
			s.dprint("?warning: %s\n", w)
		}
		if hc.Shell != "" {
			s.shellprog = hc.Shell
		} else {
			s.shellprog = defaultShell()
		}
		s.winshell = hc.WinShell
		if hc.WinScrollback != nil {
			s.winscrollback = max(*hc.WinScrollback, 0)
		} else {
			s.winscrollback = DefaultWinScrollback
		}
		if !s.stream {
			s.norescue = hc.NoRescue
			if hc.RescueMaxSize != nil {
				s.rescuemax = max(*hc.RescueMaxSize, 0)
			} else {
				s.rescuemax = DefaultRescueMaxSize
			}
		}
		o := defaultOptions
		hc.Options.apply(&o)
		s.flagOptions.apply(&o)
		s.defaults = o
	}
	for _, g := range s.file {
		g.ecpath = ""
		g.ec = OptionSet{}
		g.nrpath = ""
		g.nr = false
		s.telloptions(g)
		if wasRescued[g] {
			s.warnoversized(g, g.name, g.found, g.opensize)
		}
	}
	if s.reloadConfig != nil && s.downloaded && s.termfeatures&proto.FeatureConfig != 0 {
		s.outT0(Hconfig)
	}
	return true
}

func (s *Sam) d_cmd(f *File, cp *Cmd) bool {
	s.logdelete(f, s.addr.r.p1, s.addr.r.p2)
	f.ndot.r.p1 = s.addr.r.p1
	f.ndot.r.p2 = s.addr.r.p1
	return true
}

func (s *Sam) D_cmd(f *File, cp *Cmd) bool {
	s.closefiles(f, cp.ctext)
	return true
}

func (s *Sam) e_cmd(f *File, cp *Cmd) bool {
	if cp.cmdc == 'e' && f.isShell() {
		s.hiccough("?e is not allowed in a shell window")
	}
	n, line, hasline := s.getname1(f, cp.ctext, cp.cmdc == 'e', cp.cmdc == 'e')
	if n == 0 {
		s.error(Enoname)
	}
	s.edit(f, cp.cmdc)
	if hasline {
		// Defer resolving the line until cmdloop commits the read via
		// update, so subcommands in a group or loop still see the
		// pre-command buffer while an out-of-range line still leaves
		// the file open.
		s.editjumps = addJump(s.editjumps, f, line)
	}
	return true
}

func (s *Sam) f_cmd(f *File, cp *Cmd) bool {
	if f.isShell() {
		if len(strings.TrimSpace(string(cp.ctext))) > 0 {
			s.hiccough("?f cannot rename a shell window")
		}
		s.genstr = slices.Clone(f.name)
		s.filename(f)
		return true
	}
	s.getname(f, cp.ctext, true)
	s.filename(f)
	return true
}

func (s *Sam) g_cmd(f *File, cp *Cmd) bool {
	if f != s.addr.f {
		// unreachable
		s.panic("g_cmd f!=addr.f")
	}
	s.compile(cp.re)
	if s.execute(f, s.addr.r.p1, s.addr.r.p2) != (cp.cmdc == 'v') {
		f.dot = s.addr
		return s.cmdexec(f, cp.ccmd)
	}
	return true
}

func (s *Sam) i_cmd(f *File, cp *Cmd) bool {
	return s.append(f, cp, s.addr.r.p1)
}

func (s *Sam) k_cmd(f *File, cp *Cmd) bool {
	f.mark = s.addr.r
	return true
}

func (s *Sam) m_cmd(f *File, cp *Cmd) bool {
	addr2 := s.address(cp.caddr, f.dot, 0)
	if cp.cmdc == 'm' {
		s.move(f, addr2)
	} else {
		s.copy(f, addr2)
	}
	return true
}

func (s *Sam) n_cmd(f *File, cp *Cmd) bool {
	for _, g := range s.file {
		if g == s.cmd {
			continue
		}
		s.genstr = slices.Clone(g.name)
		s.filename(g)
	}
	return true
}

// o_cmd prints the current file's options, or sets the ones named.  Like cd, it
// is not recorded for undo.
func (s *Sam) o_cmd(f *File, cp *Cmd) bool {
	set, err := ParseOptions(string(cp.ctext))
	if err != nil {
		s.error_s(Eoption, err.Error())
	}
	f.nrpath = ""
	if set == (OptionSet{}) {
		s.dprint("%s\n", s.options(f))
		return true
	}
	f.opts.Merge(set)
	if set.Rescue != nil && *set.Rescue {
		switch {
		case s.stream:
			s.dprint("?warning: rescue is disabled in stream mode\n")
		case s.norescued(f, f.name):
			s.dprint("?warning: norescue in the configuration file covers this file\n")
		case s.unrescuable(f.name):
			if s.badwd {
				s.dprint("?warning: working directory is not valid UTF-8; this file cannot be rescued\n")
			} else {
				s.dprint("?warning: working directory is unknown; this file cannot be rescued\n")
			}
		}
	}
	s.telloptions(f)
	return true
}

func (s *Sam) p_cmd(f *File, cp *Cmd) bool {
	return s.display(f)
}

func (s *Sam) P_cmd(f *File, cp *Cmd) bool {
	s.genstr = slices.Clone(f.name)
	s.filename(f)
	return true
}

func (s *Sam) q_cmd(f *File, cp *Cmd) bool {
	s.trytoquit()
	if s.downloaded {
		s.outT0(Hexit)
		return true
	}
	return false
}

func (s *Sam) s_cmd(f *File, cp *Cmd) bool {
	n := cp.num
	op := Posn(-1)
	didsub := false
	delta := Posn(0)
	s.compile(cp.re)
	for p1 := s.addr.r.p1; p1 <= s.addr.r.p2 && s.execute(f, p1, s.addr.r.p2); {
		s.pollstop()
		if s.sel.p[0].p1 == s.sel.p[0].p2 { // empty match?
			if s.sel.p[0].p1 == op {
				p1++
				continue
			}
			p1 = s.sel.p[0].p2 + 1
		} else {
			p1 = s.sel.p[0].p2
		}
		op = s.sel.p[0].p2
		n--
		if n > 0 {
			continue
		}
		s.genstr = nil
		for i := Posn(0); i < Posn(len(cp.ctext)); i++ {
			c := cp.ctext[i]
			if c == '\\' && i < Posn(len(cp.ctext))-1 {
				i++
				c = cp.ctext[i]
				if '1' <= c && c <= '9' {
					j := int(c - '0')
					if s.sel.p[j].p2-s.sel.p[j].p1 > BLOCKSIZE {
						s.error(Elongtag)
					}
					nn := s.sel.p[j].p2 - s.sel.p[j].p1
					s.bufread(&f.b, s.sel.p[j].p1, s.genbuf[:nn])
					s.genstr = s.insertString(s.genstr, s.genbuf[:nn], Posn(len(s.genstr)))
				} else {
					s.genstr = s.appendString(s.genstr, c)
				}
			} else if c != '&' {
				s.genstr = s.appendString(s.genstr, c)
			} else {
				if s.sel.p[0].p2-s.sel.p[0].p1 > BLOCKSIZE {
					s.error(Elongrhs)
				}
				nn := s.sel.p[0].p2 - s.sel.p[0].p1
				s.bufread(&f.b, s.sel.p[0].p1, s.genbuf[:nn])
				s.genstr = s.insertString(s.genstr, s.genbuf[:nn], Posn(len(s.genstr)))
			}
		}
		if s.sel.p[0].p1 != s.sel.p[0].p2 {
			s.logdelete(f, s.sel.p[0].p1, s.sel.p[0].p2)
			delta -= s.sel.p[0].p2 - s.sel.p[0].p1
		}
		if len(s.genstr) != 0 {
			s.loginsert(f, s.sel.p[0].p2, s.genstr)
			delta += Posn(len(s.genstr))
		}
		didsub = true
		if cp.flag == 0 {
			break
		}
	}
	if !didsub && s.nest == 0 && !s.stream {
		s.error(Enosub)
	}
	f.ndot.r.p1 = s.addr.r.p1
	f.ndot.r.p2 = s.addr.r.p2 + delta
	return true
}

func (s *Sam) u_cmd(f *File, cp *Cmd) bool {
	if s.inbrace > 0 || s.nest > s.glooping {
		s.hiccough("?u is not allowed inside a brace group or x/y loop")
	}
	for _, g := range s.file {
		if g != s.cmd && !g.isShell() && g.seq == s.seq {
			s.hiccough("?can't undo while changing")
		}
	}
	n := cp.num
	if n >= 0 {
		for range n {
			s.checkstop()
			if !s.undo(true) {
				break
			}
		}
	} else {
		for ; n < 0; n++ {
			s.checkstop()
			if !s.undo(false) {
				break
			}
		}
	}
	return true
}

func (s *Sam) w_cmd(f *File, cp *Cmd) bool {
	fseq := f.seq
	if f.isShell() {
		if len(strings.TrimSpace(string(cp.ctext))) == 0 {
			s.error(Enoname)
		}
		if s.getname(nil, cp.ctext, false) == 0 {
			s.error(Enoname)
		}
	} else if s.getname(f, cp.ctext, false) == 0 {
		s.error(Enoname)
	}
	if fseq == s.seq {
		s.error_s(Ewseq, s.tilde(s.genc))
	}
	s.writef(f)
	return true
}

func (s *Sam) x_cmd(f *File, cp *Cmd) bool {
	if cp.re != nil {
		s.looper(f, cp, cp.cmdc == 'x')
	} else {
		s.linelooper(f, cp)
	}
	return true
}

func (s *Sam) X_cmd(f *File, cp *Cmd) bool {
	s.filelooper(cp, cp.cmdc == 'X')
	return true
}

func (s *Sam) shell_cmd(f *File, cp *Cmd) bool {
	s.shell(f, cp.cmdc, cp.ctext, s.nest)
	return true
}

func (s *Sam) eq_cmd(f *File, cp *Cmd) bool {
	charsonly := false
	switch Posn(len(cp.ctext)) {
	case 0:
		charsonly = false
	case 1:
		if cp.ctext[0] == '#' {
			charsonly = true
			break
		}
		s.error(Enewline)
	default:
		s.error(Enewline)
	}
	s.printposn(f, charsonly)
	return true
}

func (s *Sam) nl_cmd(f *File, cp *Cmd) bool {
	if cp.addr == nil {
		// First put it on newline boundaries
		s.addr = s.lineaddr(0, f.dot, -1)
		a := s.lineaddr(0, f.dot, 1)
		s.addr.r.p2 = a.r.p2
		if s.addr.r.p1 == f.dot.r.p1 && s.addr.r.p2 == f.dot.r.p2 {
			s.addr = s.lineaddr(1, f.dot, 1)
		}
		s.display(f)
	} else if s.downloaded {
		s.moveto(f, s.addr.r)
	} else {
		s.display(f)
	}
	return true
}

func (s *Sam) cd_cmd(f *File, cp *Cmd) bool {
	s.cd(cp.ctext)
	return true
}

func (s *Sam) append(f *File, cp *Cmd, p Posn) bool {
	if len(cp.ctext) > 0 {
		s.loginsert(f, p, cp.ctext)
	}
	f.ndot.r.p1 = p
	f.ndot.r.p2 = p + Posn(len(cp.ctext))
	return true
}

func (s *Sam) display(f *File) bool {
	p1 := s.addr.r.p1
	p2 := s.addr.r.p2
	if p2 > f.b.nc() {
		// unreachable
		fmt.Fprintf(s.err, "bad display addr p1=%d p2=%d f->b.nc=%d\n", p1, p2, f.b.nc())
		p2 = f.b.nc()
	}
	crlf := s.stream && s.options(f).CRLF
	for p1 < p2 {
		s.checkstop()
		np := min(p2-p1, BLOCKSIZE-1)
		s.bufread(&f.b, p1, s.genbuf[:np])
		if s.downloaded {
			s.termwrite(string(s.genbuf[:np]))
		} else {
			// Raw runes are printed as the bytes they stand for.
			c := encode(nil, s.genbuf[:np])
			if crlf {
				c = bytes.ReplaceAll(c, []byte("\n"), []byte("\r\n"))
			}
			s.Write(s.out, c)
		}
		p1 += np
	}
	f.dot = s.addr
	return true
}

func (s *Sam) looper(f *File, cp *Cmd, xy bool) {
	r := s.addr.r
	var op Posn
	if xy {
		op = -1
	} else {
		op = r.p1
	}
	s.nest++
	s.compile(cp.re)
	for p := r.p1; p <= r.p2; {
		if !s.execute(f, p, r.p2) { // no match, but y should still run
			if xy || op > r.p2 {
				break
			}
			f.dot.r.p1 = op
			f.dot.r.p2 = r.p2
			p = r.p2 + 1 // exit next loop
		} else {
			if s.sel.p[0].p1 == s.sel.p[0].p2 { // empty match?
				if s.sel.p[0].p1 == op {
					p++
					continue
				}
				p = s.sel.p[0].p2 + 1
			} else {
				p = s.sel.p[0].p2
			}
			if xy {
				f.dot.r = s.sel.p[0]
			} else {
				f.dot.r.p1 = op
				f.dot.r.p2 = s.sel.p[0].p1
			}
		}
		op = s.sel.p[0].p2
		s.cmdexec(f, cp.ccmd)
		s.compile(cp.re)
	}
	s.nest--
}

func (s *Sam) linelooper(f *File, cp *Cmd) {
	s.nest++
	r := s.addr.r
	var a, a3 Address
	a3.f = f
	a3.r.p1 = r.p1
	a3.r.p2 = r.p1
	var linesel Range
	for p := r.p1; p < r.p2; p = a3.r.p2 {
		a3.r.p1 = a3.r.p2
		if p != r.p1 {
			a = s.lineaddr(1, a3, 1)
			linesel = a.r
		} else {
			a = s.lineaddr(0, a3, 1)
			linesel = a.r
			if linesel.p2 == p {
				a = s.lineaddr(1, a3, 1)
				linesel = a.r
			}
		}
		if linesel.p1 >= r.p2 {
			// untested: linelooper boundary not reached by the
			// differential cases
			break
		}
		if linesel.p2 >= r.p2 {
			linesel.p2 = r.p2
		}
		if linesel.p2 > linesel.p1 {
			if linesel.p1 >= a3.r.p2 && linesel.p2 > a3.r.p2 {
				f.dot.r = linesel
				s.cmdexec(f, cp.ccmd)
				a3.r = linesel
				continue
			}
		}
		// untested: linelooper boundary not reached by the differential
		// cases
		break
	}
	s.nest--
}

func (s *Sam) filelooper(cp *Cmd, XY bool) {
	old := s.glooping
	s.glooping++
	if old != 0 {
		s.error(EnestXY)
	}
	s.nest++
	s.settempfile()
	cur := s.curfile

	// TODO: This is not range because it is possible for a cmdexec to
	// reassign tempfile, such as with append.  However, we need to think
	// about when that is actually okay beyond being sure to look at the
	// latest backing store of tempfile.
	for i := 0; i < len(s.tempfile); i++ {
		s.checkstop()
		f := s.tempfile[i]
		if f == s.cmd || f.isShell() {
			continue
		}
		if cp.re == nil || s.filematch(f, cp.re) == XY {
			s.cmdexec(f, cp.ccmd)
		}
	}
	if cur != nil && s.whichmenu(cur) >= 0 { // check that cur is still a file
		s.current(cur)
	}
	s.glooping--
	s.nest--
}
