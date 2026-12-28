package core

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
)

func (s *Sam) checkqid(f *File) {
	w := s.whichmenu(f)
	for i := 1; i < len(s.file); i++ {
		g := s.file[i]
		if w == i {
			continue
		}
		if f.disk.dev == g.disk.dev && f.disk.qid == g.disk.qid {
			s.warn_SS(Wdupfile, s.tildeS(f.name), s.tildeS(g.name))
		}
	}
}

func (s *Sam) writef(f *File) {
	newfile := false
	samename := !f.isShell() && runesPathEqual(s.genstr, f.name)
	di, ok := statfile(string(s.genstr))
	if !ok {
		newfile = true
	} else if samename && !f.disk.equal(di) {
		f.setdisk(di)
		s.warn_S(Wdate, s.tildeS(s.genstr))
		return
	}
	s.genc = string(s.genstr)
	var wc io.WriteCloser
	var err error
	if s.openWrite != nil {
		wc, err = s.openWrite(s.genc)
	} else {
		wc, err = os.OpenFile(s.genc, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0666)
	}
	if err != nil {
		s.error_r(Ecreate, s.tilde(s.genc), s.oserr(err))
	}
	s.ioW = wc
	s.ioC = wc
	wroteOK := false
	defer func() {
		if !wroteOK && !f.isShell() && (len(f.name) == 0 || samename) {
			f.cleanseq = -1
			s.state(f, Dirty)
			f.closeok = false
			s.quitok = false
			s.loadok = false
			if samename {
				if di, ok := statfile(s.genc); ok {
					f.setdisk(di)
				}
			}
		}
	}()
	s.dprint("%s: ", s.tilde(s.genc))
	if fd, ok := wc.(*os.File); ok {
		if fi, statErr := fd.Stat(); statErr == nil && fi.Mode()&fs.ModeAppend != 0 {
			// untested: writing a file with the append-only attribute set
			s.error(Eappend)
		}
	}
	// Now that the file is open, and so will be written.
	whole := s.addr.r.p1 == 0 && s.addr.r.p2 == f.b.nc()
	opts := s.options(f)
	samefile := !f.isShell() && (len(f.name) == 0 || samename)
	if !f.isShell() && len(f.name) == 0 {
		// A nameless buffer acquires s.genstr as its own name on this
		// write (logged by getname1, pending fileupdate); look up
		// .editorconfig for that name so trim, finalnl, and crlf apply
		// on the first write.
		opts = s.optionsnamed(f, s.genstr, f.found, f.opensize)
	}
	var skip []Range
	nl := false
	if whole && !f.isShell() {
		skip, nl = s.tidy(f, opts, samefile)
	}
	// What the file will end in, once what skip says is left out.
	end := s.addr.r.p2
	if len(skip) > 0 && skip[len(skip)-1].p2 == end {
		end = skip[len(skip)-1].p1
	}
	n := s.writeio(f, skip, opts.CRLF)
	if nl {
		if opts.CRLF {
			s.Write(s.ioW, []byte("\r\n"))
		} else {
			s.Write(s.ioW, []byte("\n"))
		}
		n++
	}
	s.closeio(-1)
	wroteOK = true
	if len(f.name) == 0 || samename {
		if whole {
			f.cleanseq = f.seq
		} else {
			f.cleanseq = -1
		}
		if f.cleanseq == f.seq {
			s.state(f, Clean)
			f.closeok = true
		} else {
			s.state(f, Dirty)
			f.closeok = false
			s.quitok = false
			s.loadok = false
		}
	}
	if newfile {
		s.dprint("(new file) ")
	}
	if !nl && end > 0 && filereadc(f, end-1) != '\n' {
		s.warn(Wnotnewline)
	}
	s.dprint("#%d\n", n)
	if len(f.name) == 0 || samename {
		if di, ok := statfile(s.genc); ok {
			f.setdisk(di)
			s.checkqid(f)
		}
		if samename && f.prevsaved == s.seq && (len(skip) > 0 || nl || !whole) {
			// The file on disk now holds what was written, which
			// differs from the pre-command buffer.  If a later
			// command in the same group or loop fails and rolls
			// back pending edits, keep the buffer dirty against
			// the new on-disk version.
			f.prevcleanseq = -1
			f.prevmod = true
			f.prevcloseok = false
			f.prevdisk = f.disk
			f.prevdiskseen = f.diskseen
			f.prevwrote = true
		}
	}
}

// readio reads s.ioR into f at the end of the address.  If ends is not nil,
// what is read is a file, whose CR LF line endings are made LF and counted in
// ends; text from a shell command is read as it is.  With setdate, what is read
// is the version of the file on disk that f now holds.  Either way, bytes that
// are not text become raw runes, with a warning.
func (s *Sam) readio(f *File, setdate, toterm bool, ends *lineends) Posn {
	nt := Posn(0)
	p := s.addr.r.p2

	raw := 0
	var nbytes int64
	if f.unread {
		nt, nbytes = s.fileload(f, 0, s.ioR, &raw, ends)
		if toterm {
			s.raspload(f)
		}
	} else {
		buf := make([]byte, BLOCKSIZE)
		b := 0
		insert := func(runes []rune, n int) {
			raw += n
			if ends != nil {
				runes = ends.convert(runes)
			}
			s.loginsert(f, p, runes)
			nt += Posn(len(runes))
		}
		for {
			s.checkstop()
			n, err := s.ioR.Read(buf[b:])
			if n > 0 {
				nbytes += int64(n)
				n += b
				// Convert as many complete runes as possible, keeping a
				// partial rune for the next read.
				runes, used, r := decode(nil, buf[:n], false)
				b = copy(buf, buf[used:n])
				insert(runes, r)
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				s.checkstop()
				if s.ioC == nil && errors.Is(err, os.ErrClosed) {
					break
				}
				s.syserror("read", err)
			}
		}
		if b != 0 {
			// A character cut short at the end.
			runes, _, r := decode(nil, buf[:b], true)
			insert(runes, r)
		}
		if ends != nil {
			if cr := ends.finish(); cr != nil {
				s.loginsert(f, p, cr)
				nt += Posn(len(cr))
			}
		}
	}
	if f != s.flist {
		s.warnraw(raw)
	}
	if setdate {
		f.nrpath = ""
	}
	if setdate && ends != nil {
		found := ends.found()
		s.logfound(f, found, nbytes)
		s.warneol(f, s.genstr, ends)
		s.warnoversized(f, s.genstr, found, nbytes)
	}
	if setdate {
		if di, ok := statfd(s.ioR); ok {
			f.setdisk(di)
			s.checkqid(f)
		}
	}
	return nt
}

// writeio writes the addressed text of f, leaving out the ranges in skip, which
// are in order, and with each LF made CR LF if crlf is set.  Raw runes are
// written as the bytes they stand for.  It returns the number of characters of
// f written.
func (s *Sam) writeio(f *File, skip []Range, crlf bool) Posn {
	var written Posn
	var c []byte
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
		c = encode(c[:0], s.genbuf[:n])
		if crlf {
			c = bytes.ReplaceAll(c, []byte("\n"), []byte("\r\n"))
		}
		// Write returns short without unwinding only on an expected
		// broken pipe (s.bpipeok) when a > command exits early.
		if s.Write(s.ioW, c) != len(c) {
			break
		}
		p += n
		written += n
	}
	return written
}

func (s *Sam) closeio(p Posn) {
	c := s.ioC
	s.ioR = nil
	s.ioW = nil
	s.ioC = nil
	if c != nil {
		s.Close(c)
	}
	if p >= 0 {
		s.dprint("#%d\n", p)
	}
}

// startup attaches the terminal: from here on the session speaks the terminal
// protocol on its input and output.
func (s *Sam) startup() {
	s.downloaded = true
	s.outTs(Hversion, VERSION)
}
