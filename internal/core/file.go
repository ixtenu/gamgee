package core

import (
	"io"
	"slices"
	"time"
)

// Undo record types.
const (
	Null     = '-'
	Delete   = 'd'
	Insert   = 'i'
	Filename = 'f'
	Dot      = 'D'
	Mark     = 'm'
	Found    = 'o' // the options the text showed when read; not in sam
)

const (
	Maxblock = 8 * 1024
	BUFSIZE  = Maxblock
	RBUFSIZE = BUFSIZE / 4 // sizeof(rune) == 4
)

// State of a file in the menu.
const (
	Clean  = ' '
	Dirty  = '\''
	Unread = '-'
)

// File is a file and its undo state.
type File struct {
	b           Buffer   // the data
	delta       []Undo   // transcript of changes (undo)
	epsilon     []Undo   // inverse of delta (redo)
	name        []rune   // name of associated file
	disk        diskInfo // the version on disk when last read or written
	unread      bool     // file has not been read from disk
	initline    Posn     // line to select when first loaded, if hasinitline is set
	hasinitline bool

	opts     OptionSet // options set explicitly with the o command
	ec       OptionSet // options from .editorconfig for ecpath
	ecpath   string    // absolute path that ec was looked up for
	found    OptionSet // options the text showed when last read from disk: crlf
	opensize int64     // byte size of the file when opened (decides rescue default)
	nr       bool      // the configuration file says never to save the file at nrpath
	nrpath   string    // absolute name that nr was worked out for

	diskseen   time.Time // when disk was recorded
	diskwarned diskInfo  // disk version last warned about, to warn only once
	toldopts   *Options  // the options the terminal was last told, if any

	seq      int  // if seq==0, File acts like Buffer
	cleanseq int  // f.seq at last read/write of file
	cutseq   int  // f.seq of the last Tcut, which Tundo can undo
	pasteseq int  // f.seq of the last Tpaste, which Tundo can undo
	mod      bool // file appears modified in menu
	rescuing bool // sam exiting; this file unusable

	hiposn    Posn    // highest address touched this Mod
	edits     uint64  // text edits logged via loginsert/logdelete
	dot       Address // current position
	ndot      Address // new current position after update
	tdot      Range   // what terminal thinks is current range
	torigin   Posn    // front window's scroll origin reported by terminal
	hasOrigin bool    // torigin is valid for f's front window
	mark      Range   // tagged spot in text

	rasp    Rasp      // map of what terminal's got (rasp.init false if no terminal)
	tag     int       // for communicating with terminal
	shell   *shellWin // non-nil for a shell window opened by W
	closeok bool      // ok to close file?
	deleted bool      // delete at completion of command

	prevdot      Range // state before start of change
	prevmark     Range
	prevseq      int
	prevcleanseq int
	prevdisk     diskInfo
	prevdiskseen time.Time
	prevmod      bool
	prevcloseok  bool
	prevfound    OptionSet
	prevopensize int64
	prevepsilon  []Undo // redo log saved before filemark replaces f.epsilon
	prevsaved    int    // s.seq when prev* was snapshotted, or 0
	prevwrote    bool   // writef wrote different bytes to f's own path at s.seq
}

// A diskInfo identifies one version of a file on disk.
type diskInfo struct {
	dev     uint32
	qid     uint64
	mtime   time.Time
	size    int64
	regular bool
}

// known reports whether d describes a version that the file's text was read
// from or written to.  It is false for a file that has never been on disk and
// after the file is renamed.
func (d diskInfo) known() bool { return d.qid != 0 || !d.mtime.IsZero() }

// equal reports whether d and o describe the same on-disk version (device,
// file ID, size, and modification time).
func (d diskInfo) equal(o diskInfo) bool {
	return d.dev == o.dev && d.qid == o.qid && d.size == o.size && d.mtime.Equal(o.mtime)
}

// setdisk records di as the version on disk that f's text corresponds to.
func (f *File) setdisk(di diskInfo) {
	f.disk = di
	f.diskseen = time.Now()
}

// Undo transcript.  delta/epsilon are stacks of Undo.  During a command,
// loginsert/logdelete batch changes through s.merge, and flushmerge appends
// them to f.epsilon.  Fileupdate then replays epsilon onto f.b via
// fileundo(isundo=false), recording inverses into f.delta.

// Undo is one entry in a File's undo/redo transcript.  The C code packs an Undo
// struct into a rune Buffer that is read backwards; we use a typed slice
// consumed LIFO instead.  Behavior (sequence grouping, replay chunking) is
// preserved.
type Undo struct {
	typ      int  // Delete, Insert, Filename, Dot, Mark, Found
	mod      bool // modify bit at time of change
	seq      int  // sequence number
	p0       Posn
	n        Posn      // # runes in buf, or count for Delete/Dot/Mark
	buf      []rune    // payload for Insert / Filename
	found    OptionSet // payload for Found
	opensize int64     // payload for Found
}

// Merge batches adjacent log changes.
type Merge struct {
	f    *File
	seq  int
	p0   Posn
	n    Posn
	nbuf Posn
	buf  [RBUFSIZE]rune
}

const (
	Maxmerge = 50
)

func (s *Sam) fileopen() *File {
	f := &File{}
	f.dot.f = f
	f.ndot.f = f
	f.seq = 0
	f.mod = false
	f.unread = true
	f.name = nil
	return f
}

func fileisdirty(f *File) bool {
	return f.seq != f.cleanseq
}

func wrinsert(delta []Undo, seq int, mod bool, p0 Posn, s []rune) []Undo {
	return append(delta, Undo{
		typ: Insert,
		mod: mod,
		seq: seq,
		p0:  p0,
		n:   Posn(len(s)),
		buf: slices.Clone(s),
	})
}

func wrdelete(delta []Undo, seq int, mod bool, p0, p1 Posn) []Undo {
	return append(delta, Undo{
		typ: Delete,
		mod: mod,
		seq: seq,
		p0:  p0,
		n:   p1 - p0,
	})
}

func (s *Sam) flushmerge() {
	m := &s.merge
	f := m.f
	if f == nil {
		return
	}
	if m.seq != f.seq {
		// unreachable
		s.panic("flushmerge seq mismatch")
	}
	if m.n != 0 {
		f.epsilon = wrdelete(f.epsilon, f.seq, true, m.p0, m.p0+m.n)
	}
	if m.nbuf != 0 {
		f.epsilon = wrinsert(f.epsilon, f.seq, true, m.p0+m.n, m.buf[:m.nbuf])
	}
	m.f = nil
	m.n = 0
	m.nbuf = 0
}

func (s *Sam) mergeextend(f *File, p0 Posn) {
	m := &s.merge
	mp0n := m.p0 + m.n
	if mp0n != p0 {
		s.bufread(&f.b, mp0n, m.buf[m.nbuf:m.nbuf+p0-mp0n])
		m.nbuf += p0 - mp0n
		m.n = p0 - m.p0
	}
}

// loginsert is like fileundelete, but it gets the data from arguments.
func (s *Sam) loginsert(f *File, p0 Posn, str []rune) {
	ns := Posn(len(str))
	if f.rescuing {
		// unreachable: rescue() is always followed by exits(), so
		// nothing is logged while rescuing
		return
	}
	if ns == 0 {
		return
	}
	if ns > STRSIZE {
		// unreachable
		s.panic("loginsert")
	}
	if f.seq < s.seq {
		s.filemark(f)
	}
	if p0 < f.hiposn {
		s.error(Esequence)
	}

	merge := &s.merge
	if merge.f != f ||
		p0-(merge.p0+merge.n) > Maxmerge || // too far
		merge.nbuf+((p0+ns)-(merge.p0+merge.n)) >= RBUFSIZE { // too long
		s.flushmerge()
	}

	if ns >= RBUFSIZE {
		if !(merge.n == 0 && merge.nbuf == 0 && merge.f == nil) {
			// unreachable
			s.panic("loginsert bad merge state")
		}
		f.epsilon = wrinsert(f.epsilon, f.seq, true, p0, str)
	} else {
		if merge.f != f {
			merge.f = f
			merge.p0 = p0
			merge.seq = f.seq
		}
		s.mergeextend(f, p0)

		// append string to merge
		copy(merge.buf[merge.nbuf:], str)
		merge.nbuf += ns
	}

	f.hiposn = p0
	f.edits++
	if !f.unread {
		if f != s.cmd && !f.isShell() && f.cleanseq == f.seq {
			f.cleanseq = -1
		}
		if !f.mod {
			s.state(f, Dirty)
		}
	}
}

func (s *Sam) logdelete(f *File, p0, p1 Posn) {
	if f.rescuing {
		// unreachable: rescue() is always followed by exits(), so
		// nothing is logged while rescuing
		return
	}
	if p0 == p1 {
		return
	}
	if f.seq < s.seq {
		s.filemark(f)
	}
	if p0 < f.hiposn {
		s.error(Esequence)
	}

	merge := &s.merge
	if merge.f != f ||
		p0-(merge.p0+merge.n) > Maxmerge || // too far
		merge.nbuf+(p0-(merge.p0+merge.n)) >= RBUFSIZE { // too long
		s.flushmerge()
		merge.f = f
		merge.p0 = p0
		merge.seq = f.seq
	}

	s.mergeextend(f, p0)

	// add to deletion
	merge.n = p1 - merge.p0

	f.hiposn = p1
	f.edits++
	if !f.unread {
		if f != s.cmd && !f.isShell() && f.cleanseq == f.seq {
			f.cleanseq = -1
		}
		if !f.mod {
			s.state(f, Dirty)
		}
	}
}

// logsetname is like fileunsetname, but gets the data from arguments.
func (s *Sam) logsetname(f *File, str []rune) {
	if f.rescuing {
		// unreachable: rescue() is always followed by exits(), so
		// nothing is logged while rescuing
		return
	}

	if f.unread { // setting initial file name
		s.filesetname(f, str)
		return
	}

	if f.seq < s.seq {
		s.filemark(f)
	}

	// Resolve relative names against the current working directory now,
	// matching fileunsetname, so a cd before fileupdate does not re-resolve
	// the pending name in the new directory.
	ss := slices.Clone(str)
	if f != s.cmd && !f.isShell() {
		ss = s.fullname(ss)
	}

	// The new name goes into epsilon (the pending-change log); fileupdate's
	// fileundo(redo) applies it and records the old name into delta.
	f.epsilon = append(f.epsilon, Undo{
		typ: Filename,
		mod: true,
		seq: f.seq,
		p0:  0,
		n:   Posn(len(ss)),
		buf: ss,
	})
	if !f.unread {
		if f != s.cmd && !f.isShell() && f.cleanseq == f.seq {
			f.cleanseq = -1
		}
		if !f.mod {
			s.state(f, Dirty)
		}
	}
}

// logfound records found and opensize as what f's file showed when it was read
// from disk.  As with a new name, the change is pending until the command's
// changes to f are applied, and goes with them: an error discards it, and
// undoing them restores what was found before, so that the text is written
// with the line endings it was read with and keeps its previous open size.
// When nothing else in f is changing there is no change to go with, and they
// are set at once.
func (s *Sam) logfound(f *File, found OptionSet, opensize int64) {
	if f.unread || f.seq < s.seq {
		f.found = found
		f.opensize = opensize
		return
	}
	f.epsilon = append(f.epsilon, Undo{
		typ:      Found,
		mod:      true,
		seq:      f.seq,
		found:    found,
		opensize: opensize,
	})
}

func (s *Sam) fileuninsert(f *File, delta *[]Undo, p0 Posn, ns Posn) {
	// undo an insertion by deleting
	*delta = append(*delta, Undo{
		typ: Delete,
		mod: f.mod,
		seq: f.seq,
		p0:  p0,
		n:   ns,
	})
}

func (s *Sam) fileundelete(f *File, delta *[]Undo, p0, p1 Posn) {
	// undo a deletion by inserting
	buf := make([]rune, p1-p0)
	s.bufread(&f.b, p0, buf)
	*delta = append(*delta, Undo{
		typ: Insert,
		mod: f.mod,
		seq: f.seq,
		p0:  p0,
		n:   p1 - p0,
		buf: buf,
	})
}

func filereadc(f *File, q Posn) rune {
	if q < 0 || q >= f.b.nc() {
		return -1
	}
	return f.b.c[q]
}

func (s *Sam) filesetname(f *File, str []rune) {
	if !f.unread {
		// unreachable: the only caller (logsetname) calls filesetname
		// only when f.unread
		s.fileunsetname(f, &f.delta)
	}
	f.name = slices.Clone(str)
	s.sortname(f)
	f.unread = true
}

func (s *Sam) fileunsetname(f *File, delta *[]Undo) {
	// undo a file name change by restoring the old name
	var ss []rune
	ss = nil
	ss = slices.Clone(f.name)
	ss = s.fullname(ss)
	*delta = append(*delta, Undo{
		typ: Filename,
		mod: f.mod,
		seq: f.seq,
		p0:  0,
		n:   Posn(len(ss)),
		buf: slices.Clone(ss),
	})
}

func (s *Sam) fileunsetfound(f *File, delta *[]Undo) {
	// undo a change to the options found by restoring the old ones
	*delta = append(*delta, Undo{
		typ:      Found,
		mod:      f.mod,
		seq:      f.seq,
		found:    f.found,
		opensize: f.opensize,
	})
}

func (s *Sam) fileunsetdot(f *File, delta *[]Undo, dot Range) {
	*delta = append(*delta, Undo{
		typ: Dot,
		mod: f.mod,
		seq: f.seq,
		p0:  dot.p1,
		n:   dot.p2 - dot.p1,
	})
}

func (s *Sam) fileunsetmark(f *File, delta *[]Undo, mark Range) {
	*delta = append(*delta, Undo{
		typ: Mark,
		mod: f.mod,
		seq: f.seq,
		p0:  mark.p1,
		n:   mark.p2 - mark.p1,
	})
}

func (s *Sam) fileload(f *File, p0 Posn, r io.Reader, raw *int, ends *lineends) (Posn, int64) {
	if f.seq > 0 {
		// unreachable
		s.panic("undo in file.load unimplemented")
	}
	return s.bufload(&f.b, p0, r, raw, ends)
}

// undoGuard records an in-progress (or just-finished, within an update/undo
// pass) fileundo so abortstop, an EOF in outflush, or an interactive interrupt
// can restore the file's buffer and metadata in a single linear pass instead
// of leaving a half-applied buffer or spending O(edits * len(f.b)) rolling it
// back.
type undoGuard struct {
	f            *File
	isundo       bool // true for u (f.delta -> f.epsilon); false for fileupdate/redo
	fromUpdate   bool // true when called from fileupdate
	invStart     int  // len of inverse log (*epsilon) when fileundo began
	deltaStart   int  // len(f.delta) before fileupdate pushed Dot/Mark
	origDeltaLen int  // len(*delta) when fileundo began
	origVer      uint64
	origSeq      int
	origMod      bool
	origCloseok  bool
	origCleanseq int
	origDisk     diskInfo
	origDiskSeen time.Time
	origName     []rune
	nameChanged  bool
	origFound    OptionSet
	origOpensize int64
	origDot      Range
	origMark     Range
	origEpsilon  []Undo
	hasJumps     bool
	origJumps    []jumpPos
	origJumpIdx  int
}

// rollback restores g.f to its state before fileundo began.  When keep is true
// (an interactive interrupt that returns to the command loop), the undo/redo
// slices, menu order, and jump history are also restored.
func (g *undoGuard) rollback(s *Sam, keep bool) {
	f := g.f
	var delta, epsilon *[]Undo
	if g.isundo {
		delta = &f.delta
		epsilon = &f.epsilon
	} else {
		delta = &f.epsilon
		epsilon = &f.delta
	}
	f.b.c = rollbackUndoBuffer(f.b.c, (*epsilon)[g.invStart:], g.isundo)
	f.b.ver = g.origVer
	f.seq = g.origSeq
	f.mod = g.origMod
	f.closeok = g.origCloseok
	f.cleanseq = g.origCleanseq
	f.disk = g.origDisk
	f.diskseen = g.origDiskSeen
	f.found = g.origFound
	f.opensize = g.origOpensize
	f.dot.r = g.origDot
	f.ndot.r = g.origDot
	f.mark = g.origMark
	if g.nameChanged {
		f.name = g.origName
		if keep {
			s.sortname(f)
		}
	}
	if keep {
		if g.fromUpdate {
			f.delta = f.delta[:g.deltaStart]
			f.epsilon = g.origEpsilon
		} else {
			*epsilon = (*epsilon)[:g.invStart]
			*delta = (*delta)[:g.origDeltaLen]
		}
		if g.hasJumps {
			s.jumps = g.origJumps
			s.jumpIdx = g.origJumpIdx
		}
	} else if g.fromUpdate {
		f.epsilon = f.epsilon[:0]
	}
}

// rollbackUndoBuffer reverses the Insert/Delete records in inv against cur in
// one linear pass.  When isundo is false (fileupdate or redo, popping high p0
// to low p0), inv is in descending p0 order and lower-p0 edits have shifted
// higher-p0 positions in cur, so scanning backwards with a cumulative shift
// restores the pre-call buffer.  When isundo is true (u, popping low p0 to
// high p0), inv is in ascending p0 order and already in cur's coordinates, so
// scanning forwards with no shift restores the pre-call buffer.
func rollbackUndoBuffer(cur []rune, inv []Undo, isundo bool) []rune {
	var deltaLen Posn
	hasText := false
	for i := range inv {
		switch inv[i].typ {
		case Insert:
			deltaLen += inv[i].n
			hasText = true
		case Delete:
			deltaLen -= inv[i].n
			hasText = true
		}
	}
	if !hasText {
		return cur
	}

	out := make([]rune, 0, max(Posn(len(cur))+deltaLen, 0))
	var pos Posn
	if !isundo {
		var shift Posn
		for i := len(inv) - 1; i >= 0; i-- {
			u := &inv[i]
			switch u.typ {
			case Delete:
				p := u.p0 + shift
				out = append(out, cur[pos:p]...)
				pos = p + u.n
				shift += u.n
			case Insert:
				p := u.p0 + shift
				out = append(out, cur[pos:p]...)
				out = append(out, u.buf[:u.n]...)
				pos = p
				shift -= u.n
			}
		}
	} else {
		for i := range inv {
			u := &inv[i]
			switch u.typ {
			case Delete:
				p := u.p0
				out = append(out, cur[pos:p]...)
				pos = p + u.n
			case Insert:
				p := u.p0
				out = append(out, cur[pos:p]...)
				out = append(out, u.buf[:u.n]...)
				pos = p
			}
		}
	}
	out = append(out, cur[pos:]...)
	return out
}

func (s *Sam) fileupdate(f *File, notrans, toterm bool) bool {
	if f.rescuing {
		// unreachable: rescue() is always followed by exits(), so no
		// update runs while rescuing
		return false
	}

	s.flushmerge()

	// Fix the modification bit.  Subtle point: don't save it away in the
	// log.
	//
	// If another change is made, the correct f.mod state is saved in the
	// undo log by filemark when setting the dot and mark.
	//
	// If the change is undone, the correct state is saved from f in the
	// fileun... routines.
	deltaStart := len(f.delta)
	mod := f.mod
	f.mod = f.prevmod
	if f == s.cmd || f.isShell() {
		notrans = true
	} else {
		s.fileunsetdot(f, &f.delta, f.prevdot)
		s.fileunsetmark(f, &f.delta, f.prevmark)
	}
	f.dot = f.ndot
	s.fileundo1(f, false, !notrans, toterm, true, deltaStart)
	f.mod = mod
	f.prevepsilon = nil
	f.prevsaved = 0
	f.prevwrote = false

	if len(f.delta) == 0 {
		f.seq = 0
	}

	if f == s.cmd || f.isShell() {
		return false
	}

	if f.mod {
		f.closeok = false
		s.quitok = false
		s.loadok = false
	} else {
		f.closeok = true
	}
	return true
}

func prevseq(b []Undo) int {
	if len(b) == 0 {
		return 0
	}
	return b[len(b)-1].seq
}

func (s *Sam) undoseq(f *File, isundo bool) int {
	if isundo {
		return f.seq
	}
	return prevseq(f.epsilon)
}

func (s *Sam) fileundo(f *File, isundo, canredo, flag bool) (q0p, q1p Posn) {
	return s.fileundo1(f, isundo, canredo, flag, false, 0)
}

func (s *Sam) fileundo1(f *File, isundo, canredo, flag, fromUpdate bool, deltaStart int) (q0p, q1p Posn) {
	var delta, epsilon *[]Undo
	var stop int

	if isundo {
		// undo; reverse delta onto epsilon, seq decreases
		delta = &f.delta
		epsilon = &f.epsilon
		stop = f.seq
	} else {
		// redo; reverse epsilon onto delta, seq increases
		delta = &f.epsilon
		epsilon = &f.delta
		stop = 0 // don't know yet
	}

	var guard *undoGuard
	completed := false
	if canredo && len(*delta) > 0 && f != s.cmd && !f.isShell() && f != s.flist && (s.stop != nil || s.intr != nil || s.downloaded) {
		guard = &undoGuard{
			f:            f,
			isundo:       isundo,
			fromUpdate:   fromUpdate,
			invStart:     len(*epsilon),
			deltaStart:   deltaStart,
			origDeltaLen: len(*delta),
			origVer:      f.b.ver,
			origCloseok:  f.closeok,
			origFound:    f.found,
			origOpensize: f.opensize,
		}
		if fromUpdate {
			guard.origSeq = f.prevseq
			guard.origMod = f.prevmod
			guard.origCleanseq = f.prevcleanseq
			guard.origDisk = f.prevdisk
			guard.origDiskSeen = f.prevdiskseen
			guard.origDot = f.prevdot
			guard.origMark = f.prevmark
			guard.origEpsilon = f.prevepsilon
		} else {
			guard.origSeq = f.seq
			guard.origMod = f.mod
			guard.origCleanseq = f.cleanseq
			guard.origDisk = f.disk
			guard.origDiskSeen = f.diskseen
			guard.origDot = f.dot.r
			guard.origMark = f.mark
		}
		if s.intr != nil {
			guard.hasJumps = true
			guard.origJumps = slices.Clone(s.jumps)
			guard.origJumpIdx = s.jumpIdx
		}
		s.undoing = guard
		defer func() {
			if s.undoing == guard {
				s.undoing = nil
				if completed && s.inupdate {
					s.updated = append(s.updated, guard)
				}
			}
		}()
	}

	s.raspstart(f)
	for len(*delta) > 0 {
		if guard != nil {
			if s.stopped() {
				s.abortstop()
			}
			if !s.downloaded && s.interrupted() {
				s.rollbackInterruptedUndo()
				s.error(Eintr)
			}
		}
		// rasp and buffer are in sync; sync with wire if needed
		if s.needoutflush() {
			s.raspflush(f)
		}
		u := (*delta)[len(*delta)-1]
		if isundo {
			if u.seq < stop {
				f.seq = u.seq
				s.raspdone(f, flag)
				completed = true
				return
			}
		} else {
			if stop == 0 {
				stop = u.seq
			}
			if u.seq > stop {
				s.raspdone(f, flag)
				completed = true
				return
			}
		}
		switch u.typ {
		default:
			// unreachable
			s.panic("undo unknown u.type")

		case Delete:
			f.seq = u.seq
			if canredo {
				s.fileundelete(f, epsilon, u.p0, u.p0+u.n)
			}
			f.mod = u.mod
			s.bufdelete(&f.b, u.p0, u.p0+u.n)
			s.raspdelete(f, u.p0, u.p0+u.n, flag)
			q0p = u.p0
			q1p = u.p0

		case Insert:
			f.seq = u.seq
			if canredo {
				s.fileuninsert(f, epsilon, u.p0, u.n)
			}
			f.mod = u.mod
			for i := Posn(0); i < u.n; {
				n := min(u.n-i, RBUFSIZE)
				s.bufinsert(&f.b, u.p0+i, u.buf[i:i+n])
				s.raspinsert(f, u.p0+i, u.buf[i:i+n], flag)
				i += n
			}
			q0p = u.p0
			q1p = u.p0 + u.n

		case Filename:
			if guard != nil && !guard.nameChanged {
				guard.origName = slices.Clone(f.name)
				guard.nameChanged = true
			}
			f.seq = u.seq
			if canredo {
				s.fileunsetname(f, epsilon)
			}
			f.mod = u.mod
			f.name = append(f.name[:0], u.buf[:u.n]...)
			f.name = s.fixname(f.name)
			s.sortname(f)

		case Found:
			f.seq = u.seq
			if canredo {
				s.fileunsetfound(f, epsilon)
			}
			f.mod = u.mod
			f.found = u.found
			f.opensize = u.opensize

		case Dot:
			f.seq = u.seq
			if canredo {
				s.fileunsetdot(f, epsilon, f.dot.r)
			}
			f.mod = u.mod
			f.dot.r.p1 = u.p0
			f.dot.r.p2 = u.p0 + u.n

		case Mark:
			f.seq = u.seq
			if canredo {
				s.fileunsetmark(f, epsilon, f.mark)
			}
			f.mod = u.mod
			f.mark.p1 = u.p0
			f.mark.p2 = u.p0 + u.n
		}
		*delta = (*delta)[:len(*delta)-1]
	}
	if isundo {
		// unreachable: every edit leaves seq-0 baseline dot/mark
		// records, so an undo (stop>=1) always early-returns above
		// before delta drains.
		f.seq = 0
	}
	s.raspdone(f, flag)
	completed = true
	return
}

func (s *Sam) fileclose(f *File) {
	if s.merge.f == f {
		s.merge = Merge{}
	}
	f.name = nil
	bufclose(&f.b)
	f.delta = nil
	f.epsilon = nil
	f.prevepsilon = nil
	f.rasp = Rasp{}
}

// saveprev snapshots f's rollback state once per command sequence so hiccough
// and rollbackPending can restore metadata changed by edit or getname1 even if
// no text edits were logged.
func (s *Sam) saveprev(f *File) {
	if f == s.cmd || f.isShell() || f.prevsaved == s.seq {
		return
	}
	f.prevdot = f.dot.r
	f.prevmark = f.mark
	f.prevseq = f.seq
	f.prevcleanseq = f.cleanseq
	f.prevdisk = f.disk
	f.prevdiskseen = f.diskseen
	f.prevmod = f.mod
	f.prevcloseok = f.closeok
	f.prevfound = f.found
	f.prevopensize = f.opensize
	f.prevepsilon = f.epsilon
	f.prevsaved = s.seq
	f.prevwrote = false
}

func (s *Sam) filemark(f *File) {
	if f.unread {
		// unreachable: a file is always loaded (unread=false) before
		// its first edit
		return
	}
	if f == s.cmd || f.isShell() {
		// The command window and shell windows have no undo or redo
		// (fileupdate forces notrans=true), so f.epsilon holds only
		// unapplied edits rather than a redo log.  Flush s.merge while
		// f.seq still matches it and keep f.epsilon intact so an
		// intervening s.seq advance never drops pending output or
		// leaves s.cmdptadv ahead of s.cmd.b.
		if s.merge.f == f {
			s.flushmerge()
		}
	} else {
		s.saveprev(f)
		if len(f.epsilon) != 0 {
			// Detach f.epsilon so pending edits for this command do
			// not overwrite the redo history saved in f.prevepsilon.
			f.epsilon = nil
		}
	}

	f.ndot = f.dot
	f.seq = s.seq
	if (f != s.cmd && !f.isShell()) || len(f.epsilon) == 0 {
		f.hiposn = 0
	}
}
