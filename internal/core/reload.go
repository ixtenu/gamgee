package core

import (
	"os"
	"slices"
	"time"
	"unicode/utf8"
)

// racyWindow is how recently a file must have been modified, relative to
// when the editor looked at it, for its modification time to be useless
// for detecting a further change: a second write within the file system's
// timestamp granularity leaves the time, and perhaps the size, as they were.
const racyWindow = 2 * time.Second

// checkdisk looks at every loaded file for a change on disk made behind
// the editor's back, typically by a shell command that rewrote the file.
// A file with no unsaved edits is reloaded; one with unsaved edits is left
// alone with a warning, and the usual check when it is next written still
// protects the version on disk. Files with the noreload option are skipped.
//
// It must be called between commands, after update. All the reloads it
// makes are applied together, as one undo step.
func (s *Sam) checkdisk() {
	var reloaded []reloaded
	for _, f := range slices.Clone(s.file) {
		if f == s.cmd || f.unread || f.rescuing || f.deleted ||
			len(f.name) == 0 || !f.disk.known() || !s.options(f).Reload {
			continue
		}
		name := string(f.name)
		di, ok := statfile(name)
		if !ok {
			continue
		}
		if f.mod {
			// With unsaved edits the text says nothing about what is on
			// disk, so only a changed stat shows that the disk moved on.
			if di != f.disk && di != f.diskwarned {
				f.diskwarned = di
				s.warn_S(Wreload, f.name)
			}
			continue
		}
		if di == f.disk && f.diskseen.Sub(f.disk.mtime) >= racyWindow {
			continue
		}
		// A clean file's text is what was on disk, so comparing it with
		// what is there now settles whether anything really changed.
		text, nulls, err := readrunes(name)
		if err != nil {
			continue
		}
		// The line endings may have changed though the text has not, as
		// when dos2unix has been run on the file: what w writes follows them.
		var ends lineends
		text = ends.all(text)
		f.found = ends.found()
		if slices.Equal(text, f.b.c) {
			f.setdisk(di)
			continue
		}
		reloaded = append(reloaded, s.reload(f, text, nulls, &ends, di))
	}
	if len(reloaded) == 0 {
		return
	}
	s.cmdupdate()
	s.update()

	// Applying a change moves dot and the mark only when the change lies
	// wholly before them, and a command normally says where dot goes next.
	// A reload instead wants them left on the text they were on.
	for _, r := range reloaded {
		f := r.f
		f.dot.r = Range{r.move(r.dot.p1), r.move(r.dot.p2)}
		f.ndot = f.dot
		f.mark = Range{r.move(r.mark.p1), r.move(r.mark.p2)}
		if f.rasp.init {
			s.telldot(f)
		}
	}
}

// A reloaded describes one reload: old[pre:oldn-suf] was replaced, leaving
// newn characters, and dot and mark are where they were beforehand.
type reloaded struct {
	f          *File
	pre, suf   Posn
	oldn, newn Posn
	dot, mark  Range
}

// move maps a position in the old text to the corresponding one in the new:
// unchanged before the replaced part, shifted after it, and inside it no
// further than the end of the replacement.
func (r *reloaded) move(p Posn) Posn {
	switch {
	case p <= r.pre:
		return p
	case p >= r.oldn-r.suf:
		return p + r.newn - r.oldn
	default:
		return min(p, r.newn-r.suf)
	}
}

// reload logs the change that replaces f's text with text, the contents of
// version di of the file on disk, whose line endings ends counted. Only the
// part that differs is changed, so that the terminal's view of the rest of
// the file is undisturbed.
func (s *Sam) reload(f *File, text []rune, nulls bool, ends *lineends, di diskInfo) reloaded {
	old := f.b.c
	oldn, newn := Posn(len(old)), Posn(len(text))
	var pre, suf Posn // lengths of the common prefix and suffix
	for pre < oldn && pre < newn && old[pre] == text[pre] {
		pre++
	}
	for suf < oldn-pre && suf < newn-pre && old[oldn-1-suf] == text[newn-1-suf] {
		suf++
	}
	r := reloaded{f: f, pre: pre, suf: suf, oldn: oldn, newn: newn, dot: f.dot.r, mark: f.mark}

	// Replace old[pre:oldn-suf] with text[pre:newn-suf]. Insertions are
	// logged at the end of the deleted range, a block at a time, as edit does.
	s.logdelete(f, pre, oldn-suf)
	for p := pre; p < newn-suf; {
		n := min(newn-suf-p, BLOCKSIZE)
		s.loginsert(f, oldn-suf, text[p:p+n])
		p += n
	}

	// The text now matches the disk, so the file is clean. But undoing the
	// reload must leave it marked modified, since the old text is no longer
	// what is on disk: record the state before this change as modified.
	f.prevmod = true
	if nulls {
		s.warn(Wnulls)
	} else {
		s.state(f, Clean)
		f.cleanseq = f.seq
	}
	f.setdisk(di)
	s.dprint("%s: reloaded\n", string(f.name))
	s.warneol(f, f.name, ends)
	return r
}

// readrunes reads the named file as readio does: NUL bytes are dropped,
// as is an incomplete character at the end, and nulls reports whether
// either happened. Line endings are left as they are.
func readrunes(name string) (text []rune, nulls bool, err error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, false, err
	}
	text = make([]rune, 0, len(data))
	for i := 0; i < len(data); {
		if data[i] < utf8.RuneSelf {
			if data[i] != 0 {
				text = append(text, rune(data[i]))
			} else {
				nulls = true
			}
			i++
			continue
		}
		if !utf8.FullRune(data[i:]) {
			nulls = true
			break
		}
		r, w := utf8.DecodeRune(data[i:])
		text = append(text, r)
		i += w
	}
	return text, nulls, nil
}
