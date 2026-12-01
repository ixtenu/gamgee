package core

import (
	"io/fs"
	"os"
	"unicode/utf8"
)

func (s *Sam) checkqid(f *File) {
	w := s.whichmenu(f)
	for i := 1; i < len(s.file); i++ {
		g := s.file[i]
		if w == i {
			continue
		}
		if f.dev == g.dev && f.qidpath == g.qidpath {
			s.warn_SS(Wdupfile, f.name, g.name)
		}
	}
}

func (s *Sam) writef(f *File) {
	newfile := false
	samename := runesCompare(s.genstr, f.name) == 0
	name := string(f.name)
	dev, qid, mtime, _, ok := statfile(name)
	if !ok {
		newfile = true
	} else if samename && (f.dev != dev || f.qidpath != qid || f.mtime < mtime) {
		f.dev = dev
		f.qidpath = qid
		f.mtime = mtime
		s.warn_S(Wdate, s.genstr)
		return
	}
	s.genc = string(s.genstr)
	fd, err := os.OpenFile(s.genc, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0666)
	if err != nil {
		s.error_r(Ecreate, s.genc, s.oserr(err))
	}
	s.ioW = fd
	s.ioC = fd
	s.dprint("%s: ", s.genc)
	if fi, statErr := fd.Stat(); statErr == nil && fi.Mode()&fs.ModeAppend != 0 {
		// untested: writing a file with the append-only attribute set
		s.error(Eappend)
	}
	n := s.writeio(f)
	if len(f.name) == 0 || samename {
		if s.addr.r.p1 == 0 && s.addr.r.p2 == f.b.nc() {
			f.cleanseq = f.seq
		}
		if f.cleanseq == f.seq {
			s.state(f, Clean)
		} else {
			s.state(f, Dirty)
		}
	}
	if newfile {
		s.dprint("(new file) ")
	}
	if s.addr.r.p2 > 0 && filereadc(f, s.addr.r.p2-1) != '\n' {
		s.warn(Wnotnewline)
	}
	s.closeio(n)
	if len(f.name) == 0 || samename {
		if dev, qid, mtime, _, ok := statfile(s.genc); ok {
			f.dev = dev
			f.qidpath = qid
			f.mtime = mtime
			s.checkqid(f)
		}
	}
}

func (s *Sam) readio(f *File, nulls *bool, setdate, toterm bool) Posn {
	nt := Posn(0)
	p := s.addr.r.p2

	*nulls = false
	if f.unread {
		nt = s.fileload(f, 0, s.ioR, nulls)
		if toterm {
			s.raspload(f)
		}
	} else {
		buf := make([]byte, BLOCKSIZE)
		b := 0
		for {
			n, _ := s.ioR.Read(buf[b:])
			if n <= 0 {
				break
			}
			n += b
			b = 0
			var runes []rune
			// Convert as many complete runes as possible, keeping a partial
			// rune for the next read.
			i := 0
			for i < n {
				if buf[i] < utf8.RuneSelf {
					if buf[i] != 0 {
						runes = append(runes, rune(buf[i]))
					} else {
						*nulls = true
					}
					i++
					continue
				}
				if !utf8.FullRune(buf[i:n]) {
					break
				}
				// Note: NUL already handled above.
				r, w := utf8.DecodeRune(buf[i:n])
				runes = append(runes, r)
				i += w
			}
			b = n - i
			copy(buf, buf[i:n])
			s.loginsert(f, p, runes)
			nt += Posn(len(runes))
		}
		if b != 0 {
			// TODO: Why does this set nulls?
			*nulls = true
		}
	}
	if *nulls {
		s.warn(Wnulls)
	}
	if setdate {
		if dev, qid, mtime, _, ok := statfd(s.ioR); ok {
			f.dev = dev
			f.qidpath = qid
			f.mtime = mtime
			s.checkqid(f)
		}
	}
	return nt
}

func (s *Sam) writeio(f *File) Posn {
	p := s.addr.r.p1
	for p < s.addr.r.p2 {
		var n Posn
		n = min(s.addr.r.p2-p, BLOCKSIZE)
		s.bufread(&f.b, p, s.genbuf[:n])
		c := []byte(string(s.genbuf[:n]))
		// Note: C checked s.Write return value,
		// but the only way it can return short is if
		// there is already a different I/O error being
		// handled, and if so things are already hosed.
		s.Write(s.ioW, c)
		p += n
	}
	return p - s.addr.r.p1
}

func (s *Sam) closeio(p Posn) {
	if s.ioC != nil {
		s.Close(s.ioC)
	}
	s.ioR = nil
	s.ioW = nil
	s.ioC = nil
	if p >= 0 {
		s.dprint("#%d\n", p)
	}
}

// startup attaches the terminal: from here on the session speaks the
// terminal protocol on its input and output.
func (s *Sam) startup() {
	s.downloaded = true
	s.outTs(Hversion, VERSION)
}
