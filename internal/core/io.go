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
		if f.disk.dev == g.disk.dev && f.disk.qid == g.disk.qid {
			s.warn_SS(Wdupfile, f.name, g.name)
		}
	}
}

func (s *Sam) writef(f *File) {
	newfile := false
	samename := runesCompare(s.genstr, f.name) == 0
	name := string(f.name)
	di, ok := statfile(name)
	if !ok {
		newfile = true
	} else if samename && (f.disk.dev != di.dev || f.disk.qid != di.qid || f.disk.mtime.Before(di.mtime)) {
		f.setdisk(di)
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
	// Now that the file is open, and so will be written.
	whole := s.addr.r.p1 == 0 && s.addr.r.p2 == f.b.nc()
	var skip []Range
	if whole && s.options(f).Trim {
		skip = s.trimtrailing(f)
	}
	n := s.writeio(f, skip)
	if len(f.name) == 0 || samename {
		if whole {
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
		if di, ok := statfile(s.genc); ok {
			f.setdisk(di)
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
		if di, ok := statfd(s.ioR); ok {
			f.setdisk(di)
			s.checkqid(f)
		}
	}
	return nt
}

// writeio writes the addressed text of f, leaving out the ranges in skip,
// which are in order. It returns the number of characters written.
func (s *Sam) writeio(f *File, skip []Range) Posn {
	var written Posn
	p := s.addr.r.p1
	for p < s.addr.r.p2 {
		end := s.addr.r.p2
		if len(skip) > 0 {
			if p >= skip[0].p1 {
				p = max(p, skip[0].p2)
				skip = skip[1:]
				continue
			}
			end = min(end, skip[0].p1)
		}
		n := min(end-p, BLOCKSIZE)
		s.bufread(&f.b, p, s.genbuf[:n])
		c := []byte(string(s.genbuf[:n]))
		// Note: C checked s.Write return value,
		// but the only way it can return short is if
		// there is already a different I/O error being
		// handled, and if so things are already hosed.
		s.Write(s.ioW, c)
		p += n
		written += n
	}
	return written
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
