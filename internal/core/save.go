package core

// Gamgee's own way of keeping unwritten changes when a session ends without
// them being written: the files are saved whole under a directory of their own
// (package rescue) instead of in sam.save, and the next session opens them
// again, changed, so that w puts them back.

import (
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/ixtenu/gamgee/internal/rescue"
)

// The time and process a save is named after.  Tests replace them.
var (
	rescueTime = time.Now
	rescuePid  = os.Getpid
)

// savefiles is rescue for a session with a save directory.  A file with
// norescue is not saved, and only how many there were is said, since the name
// of a secret can be a secret too.  A session that saves as it goes brings that
// save up to date and moves it to where the saves of sessions that have ended
// are.
func (s *Sam) savefiles() {
	for _, f := range s.file {
		f.nrpath = ""
	}
	files, bufs, unsaved := s.savelist()
	s.addtexts(files, bufs)
	var dir string
	var err error
	if s.keeper != nil {
		dir, err = s.keeper.Finish(rescueTime(), bufs)
	} else if len(bufs) != 0 {
		dir, err = rescue.Write(s.savedir, rescueTime(), rescuePid(), bufs)
	}
	if dir != "" {
		fmt.Fprintf(s.err, "gamgee: unwritten changes saved in %s\n", s.tilde(cleanname(dir)))
	}
	if err != nil {
		fmt.Fprintf(s.err, "gamgee: saving unwritten changes: %v\n", err)
	}
	switch {
	case unsaved == 1:
		fmt.Fprintf(s.err, "gamgee: unwritten changes to 1 file not saved (norescue)\n")
	case unsaved > 1:
		fmt.Fprintf(s.err, "gamgee: unwritten changes to %d files not saved (norescue)\n", unsaved)
	}
}

// rescuefault is rescue after a fault in the editor, when its state may be
// broken: whatever goes wrong while saving is ignored.
func (s *Sam) rescuefault() {
	defer func() { recover() }()
	s.rescue()
}

// notifysaves prints a one-line notice at startup if unclaimed saves exist in
// s.savedir, without claiming or modifying them.
func (s *Sam) notifysaves() {
	dirs := rescue.Pending(s.savedir)
	switch len(dirs) {
	case 0:
		return
	case 1:
		s.dprint("gamgee: unwritten changes from an earlier session in %s\n", s.tilde(cleanname(dirs[0])))
	default:
		s.dprint("gamgee: unwritten changes from %d earlier sessions in %s\n", len(dirs), s.tilde(cleanname(s.savedir)))
	}
}

// restoresaves opens again the files that sessions which ended with changes
// unwritten saved in the save directory.  Each file has the text that was
// saved, as a change to what is on disk now, so that w puts it back and u shows
// what is there.
func (s *Sam) restoresaves() {
	rescue.Prune(s.savedir, rescue.Keep)
	dirs, err := rescue.Claim(s.savedir)
	if err != nil {
		s.dprint("?warning: saved changes: %v\n", err)
	}
	for _, dir := range dirs {
		save, err := rescue.Read(dir)
		if err != nil {
			s.dprint("?warning: saved changes: %v\n", err)
			continue
		}
		if len(save.Files) == 0 {
			continue
		}
		s.dprint("changes not written when gamgee stopped on %s:\n", save.Time.Format("Mon Jan _2 15:04"))
		for _, sf := range save.Files {
			s.protect(func() { s.restorefile(save, sf) })
		}
	}
}

// restorefile opens one file of a save again.
func (s *Sam) restorefile(save *rescue.Save, sf rescue.File) {
	path := save.TextPath(sf)
	text, _, size, err := readrunes(path)
	if err != nil {
		s.dprint("?warning: can't read `%s': %s\n", s.tilde(path), s.oserr(err))
		return
	}

	// A file named on the command line takes the text; otherwise it gets a
	// buffer of its own.
	var name []rune
	var f *File
	if sf.Name != "" {
		name = s.fixname([]rune(sf.Name))
		if g := s.lookfile(name); g != nil && g != s.cmd && g.unread {
			f = g
		}
	}
	if f == nil {
		f = s.newfile()
		s.logsetname(f, name)
	}

	// Start from what is on disk now, if anything, as load does.
	if f.unread && len(name) != 0 {
		if fd, err := os.Open(string(name)); err == nil {
			fi, statErr := fd.Stat()
			fd.Close()
			if statErr == nil && !fi.IsDir() {
				s.genstr = slices.Clone(name)
				s.genc = string(name)
				saveaddr := s.addr
				s.edit(f, 'I')
				s.addr = saveaddr
				s.fileupdate(f, true, true)
			}
		}
	}
	if f.unread {
		f.unread = false
		f.opensize = size
		f.cleanseq = f.seq
		s.warnoversized(f, name, f.found, size)
	}

	// Then change it to what was saved, as one change, with dot on the part
	// that differs.
	old := f.b.c
	oldn, newn := Posn(len(old)), Posn(len(text))
	var pre, suf Posn // lengths of the common prefix and suffix
	for pre < oldn && pre < newn && old[pre] == text[pre] {
		pre++
	}
	for suf < oldn-pre && suf < newn-pre && old[oldn-1-suf] == text[newn-1-suf] {
		suf++
	}
	s.logdelete(f, pre, oldn-suf)
	for p := pre; p < newn-suf; {
		n := min(newn-suf-p, BLOCKSIZE)
		s.loginsert(f, oldn-suf, text[p:p+n])
		p += n
	}
	f.ndot.r = Range{pre, newn - suf}
	if s.fileupdate(f, false, s.downloaded) {
		s.seq++
	}

	// The text was a change of the version on disk when it was saved, so
	// the first w warns if the file has changed on disk since, or was made
	// since.
	var di diskInfo
	if d := sf.Disk; d != nil {
		di = diskInfo{dev: uint32(d.Dev), qid: d.Ino, mtime: time.Unix(0, d.Mtime.UnixNano()), size: d.Size}
	}
	f.setdisk(di)

	s.genstr = slices.Clone(f.name)
	s.filename(f)
}
