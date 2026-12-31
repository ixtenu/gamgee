package core

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ixtenu/gamgee/internal/rescue"
)

const BLOCKSIZE = 2048

// Sam holds all of sam's state.  In C these are global variables; gathering
// them here lets the Go sam run in-process so each test gets a fresh Sam.
type Sam struct {
	// I/O.  These replace fds 0/1/2 (and the protocol connection for -R).
	in  io.Reader
	out io.Writer
	err io.Writer

	// flags / mode (sam.c)
	downloaded  bool
	quitok      bool
	exiting     bool // q sent Hexit; stop or EOF ends cleanly without rescue
	loadok      bool
	loadpath    string
	stream      bool
	deferUnlock bool // hold Hunlock in Tstartcmdfile until startup session finishes
	layoutsent  bool // L sent Hsetlayout; suppress cmdloop's trailing Hcurrent

	// session settings (Config)
	defaults      Options                    // options for a file that sets none of its own
	flagOptions   OptionSet                  // options from -o and -a, kept for C
	reloadConfig  func() (HostConfig, error) // called by C to re-read the configuration file
	shellprog     string                     // program that runs shell commands
	winshell      string                     // interactive shell override for W
	winscrollback int64                      // scrollback limit in bytes for W; 0 = unlimited
	wakein        waker                      // s.in, if it can wake from idle waits
	shellEv       chan shellEvent            // asynchronous PTY output/exit events from shell windows
	savedir       string                     // where rescue saves files; "" for sam.save
	norescue      []string                   // patterns naming files never saved (rescue.Excluded)
	rescuemax     int64                      // max byte size of a file rescued by default; 0 for no limit
	keeper        *rescue.Keeper             // saves files as one goes; nil if not (keep.go)
	keepidle      time.Duration              // how long the terminal must be quiet before saving
	keepin        deadliner                  // s.in, which can stop waiting for the terminal
	kept          []rescue.Buffer            // what the last save as one goes was asked to hold, without the texts
	keepsince     time.Time                  // when a change not yet saved was first seen; zero if none
	keepfailed    bool                       // the last save as one goes failed
	keepwarn      string                     // periodic-save warning deferred while LineReader is in raw mode
	bufver        uint64                     // the last Buffer.ver given out
	stop          <-chan struct{}            // closed when the terminal has gone or a fatal signal arrived
	intr          <-chan struct{}            // signaled when the user interrupts a running command (SIGINT)
	stopchecks    uint32                     // throttles stop/interrupt checks in hot loops
	undoing       *undoGuard                 // active fileundo, for linear rollback on stop or interrupt
	inupdate      bool                       // inside update() or undo(), tracking completed files in updated
	updated       []*undoGuard               // files already committed in the current update() or undo() pass
	prevQuitok    bool                       // quitok before the current update() or undo() pass
	prevLoadok    bool                       // loadok before the current update() or undo() pass
	shellwait     func() ([]string, func())  // called around each shell command
	diskcheck     bool                       // a shell command ran: look for files changed on disk
	termfeatures  uint32                     // the protocol additions the terminal understands
	tidies        []tidy                     // changes made by w, awaiting tidydone
	editjumps     []fileJump                 // pending :line jumps from e, awaiting editjumpdone

	// compat makes error text match the C sam byte-for-byte (capitalized %r
	// strings).  Off in ordinary use (Go's lowercase errors read better and
	// match Plan 9); the tests turn it on to compare against the C oracle.
	compat     bool
	panicking  int
	rescuing   int
	bpipeok    bool
	termlocked int

	// core editor state (sam.c).  The C global fd `io` becomes ioR/ioW/ioC.
	genbuf    [BLOCKSIZE]rune
	ioR       io.Reader
	ioW       io.Writer
	ioC       io.Closer
	openWrite func(string) (io.WriteCloser, error) // test hook for writef; nil uses os.OpenFile
	inbr      *bufio.Reader                        // buffered command input (non-downloaded)
	inpend    [utf8.UTFMax]byte                    // unread bytes after an invalid UTF-8 sequence in inbr
	inpendn   int
	genstr    []rune
	rhs       []rune
	curwd     []rune
	badwd     bool // working directory is not valid UTF-8
	cmdstr    []rune
	genc      string
	curfile   *File
	startfile *File // first valid command-line file, opened on startup when FeatureStartOpen is set
	loading   *File // the file load is reading, if an error comes while it does
	flist     *File
	cmd       *File
	lastfile  *File
	seq       int

	// command list / input buffer (cmd.c)
	line      []rune // pending input line (runes), consumed via linep
	linep     int
	eof       bool
	liner     LineReader // interactive line editor in -d mode, if attached to a terminal
	intext    bool       // collecting multi-line a/c/i text
	parsenest int        // brace nesting depth in parsecmd
	termline  []rune
	terminp   int
	termoutp  int
	cmdin     []rune   // current Tcmd command being run, if any
	cmdinp    int      // index into cmdin
	cmdq      [][]rune // Tcmd commands waiting to run when control returns to inputc

	// addressing (address.c)
	addr    Address
	lastpat []rune
	patset  bool
	menu    *File

	// regexp machine (regexp.c)
	sel         Rangeset
	lastregexp  []rune
	program     []Inst
	progp       int
	startinst   *Inst // first inst. of program; might not be program[0]
	bstartinst  *Inst // same for backwards machine
	relist      [2][]Ilist
	sempty      Rangeset
	andstack    []Node
	andp        int
	atorstack   []int
	atorp       int
	subidstack  []int
	subidp      int
	lastwasand  bool // last token was operand
	cursubid    int
	backwards   bool
	nbra        int
	exprp       []rune // source expression
	exprpos     int    // index of next character in exprp
	class       [][]rune
	negateclass bool

	// undo merge state (file.c)
	merge Merge

	// file menu (multi.c)
	file []*File
	tag  int

	// jump history (jump.go)
	jumps        []jumpPos
	jumpIdx      int
	justSwitched *File

	// executor (xec.c)
	glooping int
	nest     int
	inbrace  int

	// shell (shell.c)
	errfile  string
	shellcmd []rune
	plan9buf Buffer

	// wire protocol (mesg.c)
	indata            []byte
	outdata           []byte
	inp               int
	outp              int
	outmsg            int
	cmdpt             Posn
	cmdptadv          Posn
	snarfbuf          Buffer
	waitack           bool
	waitlayout        bool
	layoutdata        []byte
	outbuffered       bool
	tversion          int
	deferred          []deferredMsg // T messages received while outflush waited for Tack
	deferextra        []byte        // raw trailing bytes for a deferred message
	deferextrap       int
	pendingShellEdits []shellEdit // shell edits in the current outflush batch
	// rcvchar's 64-byte read buffer (mesg.c rcvchar static locals)
	rcvbuf [64]byte
	rcvn   int
	rcvi   int

	// rasp (rasp.c)
	growpos   Posn
	grown     Posn
	shrinkpos Posn
	shrunk    Posn

	// sys.c
	inerror bool
}

// samExit models C exits(): unwinds to the top-level Run.
type samExit struct{ status string }

func (s *Sam) exits(status string) {
	panic(samExit{status})
}

func (s *Sam) stopped() bool {
	if s.stop == nil {
		return false
	}
	select {
	case <-s.stop:
		return true
	default:
		return false
	}
}

func (s *Sam) interrupted() bool {
	if s.intr == nil {
		return false
	}
	select {
	case <-s.intr:
		return true
	default:
		return false
	}
}

func (s *Sam) drainintr() {
	if s.intr == nil {
		return
	}
	for {
		select {
		case <-s.intr:
		default:
			return
		}
	}
}

// checkstop aborts immediately when a stop or interrupt signal has arrived.
func (s *Sam) checkstop() {
	if s.rescuing != 0 {
		return
	}
	if s.stopped() {
		s.abortstop()
	}
	if !s.exiting && (!s.downloaded || s.termlocked > 0) && s.interrupted() {
		s.error(Eintr)
	}
}

// pollstop checks for stop or interrupt periodically so hot inner loops (such
// as regexp matching) do not pay a channel select on every character.  The
// counter lives on Sam so millions of short matches still trigger a check.
func (s *Sam) pollstop() {
	s.pollstopN(1)
}

// pollstopN advances the polling counter by work units (e.g., active NFA
// threads) and checks for stop or interrupt whenever it crosses a 4096-unit
// boundary, keeping worst-case latency to a few milliseconds without slowing
// fast literal scans.
func (s *Sam) pollstopN(work uint32) {
	if s.stop == nil && s.intr == nil {
		return
	}
	prev := s.stopchecks
	s.stopchecks += work
	if s.stopchecks>>12 != prev>>12 {
		s.checkstop()
	}
}

func (s *Sam) abortstop() {
	s.abortstopStatus("stop")
}

// abortstopStatus rolls back any uncommitted or half-applied edits, rescues
// unwritten changes, and exits the host with status.  Once q has sent Hexit,
// the host has already committed to a clean quit, so a racing stop or EOF from
// the front end exits with "0" instead of rescuing or failing the shutdown.
func (s *Sam) abortstopStatus(status string) {
	if s.exiting {
		if s.ioC != nil {
			_ = s.ioC.Close()
			s.ioR, s.ioW, s.ioC = nil, nil, nil
		}
		s.exits("0")
	}
	if s.rescuing != 0 {
		s.exits(status)
	}
	if s.ioC != nil {
		_ = s.ioC.Close()
		s.ioR, s.ioW, s.ioC = nil, nil, nil
	}
	s.rollbackPending()
	s.rescue()
	s.exits(status)
}

// rollbackPending reverts any in-progress fileundo, any files already updated
// in the current update/undo pass, and any uncommitted edits logged for the
// current command so rescue saves a consistent pre-command snapshot without
// spuriously saving clean files.
func (s *Sam) rollbackPending() {
	if g := s.undoing; g != nil {
		s.undoing = nil
		g.rollback(s, false)
	}
	if len(s.updated) > 0 {
		updated := s.updated
		s.updated = nil
		for i := len(updated) - 1; i >= 0; i-- {
			updated[i].rollback(s, false)
		}
	}
	s.merge = Merge{}
	s.tidies = nil
	s.editjumps = nil
	for _, f := range s.file {
		if f == s.cmd || f.isShell() {
			continue
		}
		if f.seq == s.seq || f.prevsaved == s.seq {
			if f.seq == s.seq {
				f.epsilon = f.epsilon[:0]
				f.seq = f.prevseq
			}
			f.cleanseq = f.prevcleanseq
			f.disk = f.prevdisk
			f.diskseen = f.prevdiskseen
			f.mod = f.prevmod
			f.closeok = f.prevcloseok
			f.found = f.prevfound
			f.opensize = f.prevopensize
			f.prevepsilon = nil
			f.prevsaved = 0
			f.prevwrote = false
		}
	}
}

// rollbackInterruptedUndo reverts an in-progress fileundo (and any files
// already committed in the same update/undo pass) before hiccough unwinds on
// SIGINT in interactive line-editor mode.
func (s *Sam) rollbackInterruptedUndo() {
	if g := s.undoing; g != nil {
		s.undoing = nil
		g.rollback(s, true)
	}
	if len(s.updated) > 0 {
		updated := s.updated
		s.updated = nil
		for i := len(updated) - 1; i >= 0; i-- {
			updated[i].rollback(s, true)
		}
	}
	if s.inupdate {
		s.quitok = s.prevQuitok
		s.loadok = s.prevLoadok
	}
	for _, f := range s.file {
		if f == s.cmd || f.isShell() {
			continue
		}
		if f.seq == s.seq || f.prevsaved == s.seq {
			f.cleanseq = f.prevcleanseq
			f.disk = f.prevdisk
			f.diskseen = f.prevdiskseen
			f.closeok = f.prevcloseok
			f.found = f.prevfound
			f.opensize = f.prevopensize
		}
	}
}

// rescue saves every unsaved, dirty, non-empty file, then marks the files
// unusable (sam.c rescue()).  With a save directory they are saved there
// (savefiles); otherwise, as sam does, to $HOME/sam.save as a shell script that
// pipes each file's contents back through $PLAN9/bin/samsave.  Either way a
// file whose rescue option is off is left out.
func (s *Sam) rescue() {
	if s.stream || s.rescuing != 0 {
		// untested
		return
	}
	s.rescuing++
	for _, f := range s.file {
		f.rescuing = true
	}
	// C sets io = -1 here, abandoning any in-progress I/O.
	s.ioR, s.ioW, s.ioC = nil, nil, nil
	if s.savedir != "" {
		s.savefiles()
		return
	}
	var save *os.File
	nblank := 0
	for _, f := range s.file {
		f.nrpath = ""
		if f == s.cmd || f.isShell() || f.b.nc() == 0 || !fileisdirty(f) || !s.options(f).Rescue {
			continue
		}
		if save == nil {
			fd, err := os.OpenFile(s.home()+"/sam.save", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0777)
			if err != nil {
				// untested
				return
			}
			save = fd
			s.ioW = save
		}
		var name string
		if len(f.name) != 0 {
			name = string(f.name)
			if len(name) > 255 {
				// untested
				name = name[:255]
			}
		} else {
			name = fmt.Sprintf("nameless.%d", nblank)
			nblank++
		}
		root := os.Getenv("PLAN9")
		if root == "" {
			// untested
			root = "/usr/local/plan9"
		}
		fmt.Fprintf(save, "#!/bin/sh\n%s/bin/samsave '%s' $* <<'---%s'\n", root, name, name)
		s.addr.r.p1 = 0
		s.addr.r.p2 = f.b.nc()
		s.writeio(f, nil, false)
		fmt.Fprintf(save, "\n---%s\n", name)
	}
	if save != nil {
		save.Close()
		s.ioW = nil
	}
}

// panic is a fatal internal error: it prints the message, rescues unsaved work,
// and exits.  It is mainly for "can't happen" situations but is also reachable
// via malformed protocol messages.  Mirrors sam.c panic():
//
//	if(!panicking++ && !setjmp(mainloop)){
//		wasd = downloaded; downloaded = 0;
//		dprint("sam: panic: %s: %r\n", s);
//		if(wasd) fprint(2, "sam: panic: %s: %r\n", s);
//		rescue();
//		abort();
//	}
//
// We drop C's ": %r" (Go has no global errstr) and abort() becomes
// exits("panic").
func (s *Sam) panic(msg string) {
	if s.panicking == 0 {
		s.panicking++
		func() {
			// C's setjmp(mainloop): the dprint below goes through
			// Write, which can fail and panic (syserror -> error_s
			// -> hiccough).  C catches that longjmp here so the
			// abort() at the end of the block is skipped and panic
			// returns instead of resuming the command loop; we
			// recover the equivalent mainloopJump for the same
			// reason.  The samExit from exits (and real panics)
			// still propagate.
			defer func() {
				if r := recover(); r != nil {
					if _, ok := r.(mainloopJump); !ok {
						panic(r)
					}
				}
			}()
			wasd := s.downloaded
			s.downloaded = false
			s.dprint("sam: panic: %s\n", msg)
			if wasd {
				// dprint's command-window target is unusable
				// mid-panic, so C also writes the message
				// straight to stderr (fprint(2, ...)).
				fmt.Fprintf(s.err, "sam: panic: %s\n", msg)
			}
			s.rescue()
			s.exits("abort")
		}()
	}
	// A re-entrant panic (panicking != 0), or one whose body was
	// interrupted by the recovered mainloopJump, returns to its caller --
	// as in C, where the if is false and panic() falls off the end.
}

// hiccough is error.c's hiccough(): bail out if already rescuing, print the
// message (unless quiet), reset parser/executor/sys state, close any open io,
// back out logged changes, resync, and finally unwind to the command loop.
// error*/whichfile call it directly, deep in the call stack, so the rollback
// happens at the point of the error as in C, and the closing
// panic(mainloopJump) is C's longjmp(mainloop, 1).  msg=="" is C's
// hiccough((char*)0) (whichfile's quiet case): roll back without printing.
func (s *Sam) hiccough(msg string) {
	if s.rescuing != 0 {
		// untested
		s.exits("rescue")
	}
	if msg != "" {
		s.dprint("%s\n", msg)
	}
	s.resetcmd()
	s.resetxec()
	s.resetsys()
	s.tidies = nil
	s.editjumps = nil
	if s.ioC != nil {
		// untested
		s.ioC.Close()
		s.ioR = nil
		s.ioW = nil
		s.ioC = nil
	}
	// back out any logged changes & restore old sequences
	for _, f := range s.file {
		if f == s.cmd {
			continue
		}
		if f.isShell() {
			if f.seq == s.seq {
				if s.merge.f == f {
					s.merge.f = nil
					s.merge.n = 0
					s.merge.nbuf = 0
				}
				f.epsilon = f.epsilon[:0]
				f.seq = 0
			}
			continue
		}
		if f.seq == s.seq || f.prevsaved == s.seq {
			if f.seq == s.seq {
				if s.merge.f == f {
					// The changes still being merged go too: left,
					// they would be logged with the next change to
					// f, or crash the host at the next change to
					// another file.  sam leaves them.
					s.merge.f = nil
					s.merge.n = 0
					s.merge.nbuf = 0
				}
				f.epsilon = f.prevepsilon
				f.seq = f.prevseq
			}
			f.cleanseq = f.prevcleanseq
			f.disk = f.prevdisk
			f.diskseen = f.prevdiskseen
			f.closeok = f.prevcloseok
			f.found = f.prevfound
			f.opensize = f.prevopensize
			f.dot.r = f.prevdot
			f.mark = f.prevmark
			f.prevepsilon = nil
			f.prevsaved = 0
			if f.prevwrote {
				s.quitok = false
				s.loadok = false
				f.prevwrote = false
			}
			if f.prevmod {
				s.state(f, Dirty)
			} else {
				s.state(f, Clean)
			}
		}
	}
	s.update()
	if s.loading != nil {
		if msg == "?"+emsg[Eintr] {
			// Loading was canceled by an interrupt before the file
			// was read: keep it unread so a later command reads it
			// from disk instead of treating an empty buffer as the
			// file's contents.  If Tstartfile already bound a
			// window to it, close that empty window too.
			if s.downloaded && s.loading.rasp.init {
				s.outTs(Hclose, s.loading.tag)
				s.loading.rasp = Rasp{}
			}
			if !s.downloaded && s.curfile == s.loading {
				s.current(nil)
			}
		} else {
			// A file that could not be read is not read again.  sam
			// marks the current file read whatever went wrong, so
			// that one not yet read, as at the start, was then
			// shown empty, and what was typed there, once written,
			// replaced the file.
			s.loading.unread = false
			s.loading.hasinitline = false
		}
	}
	if s.curfile != nil && !s.curfile.unread && s.downloaded {
		s.outTs(Hcurrent, s.curfile.tag)
	}
	s.loading = nil
	panic(mainloopJump{})
}

func (s *Sam) trytoclose(f *File) {
	if f == s.cmd { // possible?
		// untested: rescue/dead/menu edge not reached by the
		// differential cases
		return
	}
	if f.deleted {
		// untested: rescue/dead/menu edge not reached by the
		// differential cases
		return
	}
	if fileisdirty(f) && !f.closeok {
		f.closeok = true
		var buf string
		if len(f.name) != 0 {
			buf = s.tilde(string(f.name))
		} else {
			buf = "nameless file"
		}
		s.error_s(Emodified, buf)
	}
	f.deleted = true
}

func (s *Sam) trytoquit() {
	if s.stream {
		return
	}
	if !s.quitok {
		for _, f := range s.file {
			if f != s.cmd && !f.isShell() && fileisdirty(f) {
				s.quitok = true
				s.eof = false
				s.error(Echanges)
			}
		}
	}
}

func (s *Sam) load(f *File) {
	line, hasline := f.initline, f.hasinitline
	s.genstr = slices.Clone(f.name)
	s.filename(f)
	if len(f.name) != 0 {
		saveaddr := s.addr
		s.loading = f
		s.edit(f, 'I')
		s.loading = nil
		s.addr = saveaddr
	} else {
		f.unread = false
		f.cleanseq = f.seq
	}
	f.hasinitline = false
	s.fileupdate(f, true, true)
	if hasline {
		s.gotoline(f, line)
	}
}

// gotoline selects line in f and, if f has a window, scrolls it into view.
func (s *Sam) gotoline(f *File, line Posn) {
	a := s.lineaddr(line, f.dot, 0)
	s.moveto(f, a.r)
	f.ndot = f.dot
}

// editjumpdone resolves line jumps queued by line-qualified e commands once
// update has committed each read to its file's buffer.
func (s *Sam) editjumpdone() {
	jumps := s.editjumps
	s.editjumps = nil
	for _, j := range jumps {
		if j.f.deleted || s.whichmenu(j.f) < 0 {
			continue
		}
		j.f.tdot.p1 = -1 // Hcut/Hgrow moved the terminal's selection
		s.gotoline(j.f, j.line)
	}
}

// resolveStartFile resolves a command-line file argument, splitting a trailing
// line reference when the literal path does not exist and the base file does.
func (s *Sam) resolveStartFile(arg string) (name []rune, line Posn, hasline bool) {
	name = s.fixname([]rune(arg))
	if fileExists(string(name)) {
		return name, 0, false
	}
	for _, ref := range SplitLine(arg) {
		ct := s.fixname([]rune(ref.Name))
		if nonDirExists(string(ct)) {
			return ct, Posn(ref.Line), true
		}
	}
	return name, 0, false
}

func (s *Sam) cmdupdate() {
	if s.cmd != nil && s.cmd.seq != 0 {
		s.fileupdate(s.cmd, false, s.downloaded)
		s.cmd.dot.r.p1 = s.cmd.b.nc()
		s.cmd.dot.r.p2 = s.cmd.b.nc()
		s.telldot(s.cmd)
	}
}

func (s *Sam) delete(f *File) {
	if s.downloaded && f.rasp.init {
		s.outTs(Hclose, f.tag)
	}
	s.delfile(f)
	if f == s.curfile {
		s.current(nil)
	}
}

func (s *Sam) update() {
	files := slices.Clone(s.file)
	anymod := false
	prevInUpdate, prevUpdated := s.inupdate, s.updated
	prevQuitok, prevLoadok := s.prevQuitok, s.prevLoadok
	s.inupdate = true
	s.updated = nil
	s.prevQuitok, s.prevLoadok = s.quitok, s.loadok
	defer func() {
		s.inupdate = prevInUpdate
		s.updated = prevUpdated
		s.prevQuitok, s.prevLoadok = prevQuitok, prevLoadok
	}()
	for _, f := range files {
		if f == s.cmd { // cmd gets done in main()
			continue
		}
		if f.deleted {
			s.delete(f)
			continue
		}
		if f.seq == s.seq && s.fileupdate(f, false, s.downloaded) {
			anymod = true
		}
		f.prevepsilon = nil
		f.prevsaved = 0
		f.prevwrote = false
		if f.rasp.init {
			s.telldot(f)
		}
	}
	if anymod {
		s.seq++
	}
}

func (s *Sam) current(f *File) *File {
	s.curfile = f
	return f
}

func (s *Sam) edit(f *File, cmd rune) {
	if !f.unread {
		s.saveprev(f)
	}
	empty := true
	if cmd == 'r' {
		s.logdelete(f, s.addr.r.p1, s.addr.r.p2)
	}
	if cmd == 'e' || cmd == 'I' {
		s.logdelete(f, 0, f.b.nc())
		s.addr.r.p2 = f.b.nc()
	} else if f.b.nc() != 0 || (len(f.name) != 0 && !runesPathEqual(s.genstr, f.name)) {
		empty = false
	}
	fd, err := os.Open(s.genc)
	if err != nil {
		s.error_r(Eopen, s.tilde(s.genc), s.oserr(err))
	}
	if fi, statErr := fd.Stat(); statErr == nil && fi.IsDir() {
		fd.Close()
		s.error_r(Eopen, s.tilde(s.genc), s.oserr(errIsDir))
	}
	s.ioR = fd
	s.ioC = fd
	var ends lineends
	p := s.readio(f, empty, true, &ends)
	if cmd == 'e' || cmd == 'I' {
		s.closeio(-1)
	} else {
		s.closeio(p)
	}
	if cmd == 'r' {
		f.ndot.r.p1 = s.addr.r.p2
		f.ndot.r.p2 = s.addr.r.p2 + p
	} else {
		f.ndot.r.p1 = 0
		f.ndot.r.p2 = 0
	}
	if empty {
		f.closeok = true
		s.state(f, Clean)
		f.cleanseq = f.seq
	} else if f.seq == s.seq {
		f.closeok = false
		s.quitok = false
		s.loadok = false
		s.state(f, Dirty)
	}
	if cmd == 'e' {
		s.filename(f)
	}
}

func (s *Sam) getname(f *File, t []rune, save bool) Posn {
	n, _, _ := s.getname1(f, t, save, false)
	return n
}

func (s *Sam) getname1(f *File, t []rune, save, allowLine bool) (n, line Posn, hasline bool) {
	s.genstr = nil
	s.genc = ""
	if len(t) == 0 { // no name provided
		if f != nil {
			s.genstr = slices.Clone(f.name)
		}
	} else {
		if t[0] != ' ' && t[0] != '\t' {
			s.error(Eblank)
		}
		i := 0
		for i < len(t) && (t[i] == ' ' || t[i] == '\t') {
			i++
		}
		var raw []rune
		raw, i = scanname(t, i, func(c rune) bool { return c <= ' ' })
		if i < len(t) {
			// untested
			s.error(Enewline)
		}
		if hasraw(raw) {
			s.errorBadName(string(encode(nil, raw)))
		}
		expanded, ok := s.expandS(raw)
		if !ok {
			s.errorBadName(expandname(string(raw), s.home()))
		}
		s.genstr = s.fixname(expanded)
		if allowLine && !fileExists(string(s.genstr)) {
			for _, ref := range SplitLine(string(raw)) {
				ce, ok := s.expandS([]rune(ref.Name))
				if !ok {
					continue
				}
				ct := s.fixname(ce)
				if nonDirExists(string(ct)) {
					s.genstr = ct
					line, hasline = Posn(ref.Line), true
					break
				}
			}
		}
		if f != nil && (save || len(f.name) == 0) {
			s.logsetname(f, s.genstr)
			if runesCompare(f.name, s.genstr) != 0 {
				s.quitok = false
				s.loadok = false
				f.closeok = false
				f.disk = diskInfo{}
				s.state(f, Dirty) // if it's 'e', fix later
			}
		}
	}
	s.genc = string(s.genstr)
	return Posn(len(s.genstr)), line, hasline // strlen(name)
}

// scanname reads a file name from t, starting at i and ending before the first
// rune for which end is true, and returns it with the index after it.  A
// backslash before a space, a tab, or another backslash makes that rune part of
// the name; any other backslash is itself part of the name.  On Windows, a
// leading "\\" followed by a character that is not a space, tab, or backslash
// is kept as a UNC prefix while QuoteName's "\\\\" still unescapes to "\\".
// sam has no way to give a name with a space in it; deadpixi's sam takes a
// backslash before any rune.
func scanname(t []rune, i int, end func(rune) bool) ([]rune, int) {
	return scannameOS(t, i, end, runtime.GOOS == "windows")
}

func scannameOS(t []rune, i int, end func(rune) bool, windows bool) ([]rune, int) {
	var name []rune
	if windows && i+2 < len(t) && t[i] == '\\' && t[i+1] == '\\' && !quotedname(t[i+2]) {
		name = append(name, '\\', '\\')
		i += 2
	}
	for i < len(t) {
		c := t[i]
		if c == '\\' && i+1 < len(t) && quotedname(t[i+1]) {
			i++
			c = t[i]
		} else if end(c) {
			break
		}
		name = append(name, c)
		i++
	}
	return name, i
}

func quotedname(c rune) bool {
	return c == ' ' || c == '\t' || c == '\\'
}

// QuoteName returns name as it is given to a command that takes file names,
// such as B or w: with a backslash before each space, tab, and backslash, and
// with ./ before a ~ that the command would take for the home directory.  A
// name with a newline in it cannot be given at all.
func QuoteName(name string) string {
	if isTildeRel(name) {
		name = "./" + name
	}
	if !strings.ContainsAny(name, " \t\\") {
		return name
	}
	var b strings.Builder
	for _, c := range name {
		if quotedname(c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

func (s *Sam) filename(f *File) {
	s.genc = string(s.genstr)
	mc := byte(' ')
	if f.mod {
		mc = '\''
	}
	rc := byte('-')
	if f.rasp.init {
		rc = '+'
	}
	cc := byte(' ')
	if f == s.curfile {
		cc = '.'
	}
	s.dprint("%c%c%c %s\n", mc, rc, cc, s.tilde(s.genc))
}

// undostep undoes or redoes f's latest change and returns where the text it
// touched last now is.
func (s *Sam) undostep(f *File, isundo bool) (q0, q1 Posn) {
	mod := f.mod
	q0, q1 = s.fileundo(f, isundo, true, true)
	f.ndot = f.dot
	dirty := fileisdirty(f)
	if dirty {
		f.closeok = false
		s.quitok = false
		s.loadok = false
	} else {
		f.closeok = true
	}
	if dirty != mod {
		f.mod = mod
		var cd int
		if mod {
			cd = Clean
		} else {
			cd = Dirty
		}
		s.state(f, cd)
	} else {
		f.mod = dirty
	}
	return q0, q1
}

func (s *Sam) undo(isundo bool) bool {
	max := s.undoseq(s.curfile, isundo)
	if max == 0 {
		return false
	}
	files := slices.Clone(s.file)
	prevInUpdate, prevUpdated := s.inupdate, s.updated
	prevQuitok, prevLoadok := s.prevQuitok, s.prevLoadok
	s.inupdate = true
	s.updated = nil
	s.prevQuitok, s.prevLoadok = s.quitok, s.loadok
	defer func() {
		s.inupdate = prevInUpdate
		s.updated = prevUpdated
		s.prevQuitok, s.prevLoadok = prevQuitok, prevLoadok
	}()
	for _, f := range files {
		if f != s.cmd && s.undoseq(f, isundo) == max {
			s.undostep(f, isundo)
		}
	}
	return true
}

func (s *Sam) readcmd(t []rune) int {
	if s.flist != nil {
		s.fileclose(s.flist)
	}
	s.flist = s.fileopen()
	s.addr.r.p1 = 0
	s.addr.r.p2 = s.flist.b.nc()
	retcode := s.shell(s.flist, '<', t, 0)
	s.fileupdate(s.flist, false, false)
	s.flist.seq = 0
	if s.flist.b.nc() > BLOCKSIZE {
		s.error(Etoolong)
	}
	s.genstr = nil
	s.extendString(s.flist.b.nc())
	s.genstr = append(s.genstr[:0], s.flist.b.c...)
	return retcode
}

func (s *Sam) warnBadName(name string) {
	if !utf8.ValidString(name) {
		s.dprint("?warning: skipping file whose name is not valid UTF-8: %q\n", name)
		return
	}
	s.dprint("?warning: skipping file whose name contains a NUL byte: %q\n", name)
}

func (s *Sam) errorBadName(name string) {
	if !utf8.ValidString(name) {
		s.hiccough(fmt.Sprintf("?file name is not valid UTF-8: %q", name))
	}
	s.hiccough(fmt.Sprintf("?file name contains a NUL byte: %q", name))
}

func (s *Sam) getcurwd() {
	buf, _ := Getwd()
	if !utf8.ValidString(buf) {
		if !s.badwd && !s.stream {
			s.dprint("?warning: working directory %q is not valid UTF-8; unwritten changes to relative files will not be saved\n", buf)
		}
		s.badwd = true
		s.curwd = nil
		return
	}
	s.badwd = false
	s.curwd = []rune(buf)
	if len(s.curwd) == 0 {
		// untested
		s.warn(Wpwd)
	} else if s.curwd[Posn(len(s.curwd))-1] != '/' {
		s.curwd = s.appendString(s.curwd, '/')
	}
}

func (s *Sam) cd(str []rune) {
	s.getcurwd()
	var dir string
	if s.getname(nil, str, false) != 0 {
		dir = s.genc
	} else {
		dir = s.home()
		if !utf8.ValidString(dir) {
			s.errorBadName(dir)
		}
	}
	if s.badwd {
		for _, f := range s.file {
			if f == s.cmd || f.isShell() {
				continue
			}
			if len(f.name) != 0 && !isAbsRunes(f.name) {
				s.hiccough("?can't cd while relative files are open in a non-UTF-8 directory")
			}
			if f.seq == s.seq {
				for _, u := range f.epsilon {
					if u.typ == Filename && len(u.buf) != 0 && !isAbsRunes(u.buf) {
						s.hiccough("?can't cd while relative files are open in a non-UTF-8 directory")
					}
				}
			}
		}
	}
	if err := os.Chdir(dir); err != nil {
		s.syserror("chdir", err)
	}
	if !s.stream && s.cmdin == nil {
		s.dprint("!\n")
	}
	var owd []rune
	owd = nil
	owd = slices.Clone(s.curwd)
	s.getcurwd()
	files := slices.Clone(s.file)
	// Two passes so that if we have open /a/foo.c and /b/foo.c and cd from
	// /b to /a, we don't ever have two foo.c simultaneously.
	for _, f := range files {
		if f != s.cmd && !f.isShell() && len(f.name) != 0 && !isAbsRunes(f.name) {
			f.name = s.insertString(f.name, owd, 0)
			f.name = s.fixname(f.name)
			s.sortname(f)
		}
	}
	if len(s.curwd) > 0 {
		for _, f := range files {
			if f != s.cmd && !f.isShell() && runesPathHasPrefix(f.name, s.curwd) {
				// untested: rescue/dead/menu edge not reached by the
				// differential cases
				f.name = s.fixname(f.name)
				s.sortname(f)
			}
		}
	}
	owd = nil
}

func (s *Sam) loadflist(str []rune) rune {
	var c rune
	if len(str) > 0 {
		c = str[0]
	}
	i := 0
	for i < len(str) && (str[i] == ' ' || str[i] == '\t') {
		i++
	}
	if (c == ' ' || c == '\t') && (i >= len(str) || str[i] != '\n') {
		if i < len(str) && str[i] == '<' {
			s.readcmd(str[i+1:])
		} else {
			s.genstr = nil
			for i < len(str) {
				c = str[i]
				i++
				if c == '\n' {
					break
				}
				s.genstr = s.appendString(s.genstr, c)
			}
		}
	} else {
		if c != '\n' {
			s.error(Eblank)
		}
		// untested: rescue/dead/menu edge not reached by the
		// differential cases
		s.genstr = slices.Clone(empty)
	}
	s.genc = string(s.genstr)
	if len(s.genstr) == 0 {
		return 0
	}
	return s.genstr[0]
}

// fileJump records a line jump to perform on an already-loaded file after
// readflist finishes scanning its list of names.
type fileJump struct {
	f    *File
	line Posn
}

func addJump(jumps []fileJump, f *File, line Posn) []fileJump {
	for i := range jumps {
		if jumps[i].f == f {
			jumps[i].line = line
			return jumps
		}
	}
	return append(jumps, fileJump{f: f, line: line})
}

func (s *Sam) readflist(readall, delete bool) (f *File, jumps []fileJump, skipped, tried bool) {
	var t []rune
	t = nil

	i := Posn(0)
	var shown []rune // the last name read, before fixname
	var skippedDirs []string
	for f == nil || readall || delete {
		s.genstr = slices.Delete(s.genstr, 0, int(i))
		for i = 0; i < Posn(len(s.genstr)); i++ {
			c := s.genstr[i]
			if c != ' ' && c != '\t' && c != '\n' {
				break
			}
		}
		if i >= Posn(len(s.genstr)) {
			break
		}
		s.genstr = slices.Delete(s.genstr, 0, int(i))
		var raw []rune
		var n int
		raw, n = scanname(s.genstr, 0, func(c rune) bool { return c == ' ' || c == '\t' || c == '\n' })
		i = Posn(n)
		if i == 0 {
			// unreachable: the preceding blank skip+delete leaves a
			// non-blank first char, so the name scan always
			// advances past 0
			break
		}
		if hasraw(raw) {
			s.warnBadName(string(encode(nil, raw)))
			skipped = true
			if i < Posn(len(s.genstr)) {
				i++ // skip the separating blank
			}
			continue
		}
		exp, ok := s.expandS(raw)
		if !ok {
			s.warnBadName(expandname(string(raw), s.home()))
			skipped = true
			if i < Posn(len(s.genstr)) {
				i++ // skip the separating blank
			}
			continue
		}
		tried = true
		shown = exp
		t = s.fixname(slices.Clone(shown))
		cf := s.lookfile(t)
		if delete {
			if cf == nil {
				s.warn_S(Wfile, s.tildeS(t))
			} else {
				s.trytoclose(cf)
			}
		} else {
			var line Posn
			hasline := false
			if cf == nil && (!readall || !fileExists(string(t))) {
				for _, ref := range SplitLine(string(raw)) {
					ce, ok := s.expandS([]rune(ref.Name))
					if !ok {
						continue
					}
					ct := s.fixname(slices.Clone(ce))
					if lf := s.lookfile(ct); lf != nil {
						cf = lf
						shown = ce
						t = ct
						line, hasline = Posn(ref.Line), true
						break
					}
					if readall && nonDirExists(string(ct)) {
						shown = ce
						t = ct
						line, hasline = Posn(ref.Line), true
						break
					}
				}
			}
			if cf == nil && readall {
				if isDir(string(t)) {
					skippedDirs = append(skippedDirs, s.tilde(string(t)))
					skipped = true
					if i < Posn(len(s.genstr)) {
						i++ // skip the separating blank
					}
					continue
				}
				cf = s.newfile()
				s.logsetname(cf, t)
			}
			if cf != nil {
				f = cf
				if hasline {
					if cf.unread {
						cf.initline, cf.hasinitline = line, true
					} else {
						jumps = addJump(jumps, cf, line)
					}
				}
			}
		}
		if i < Posn(len(s.genstr)) {
			i++ // skip the separating blank
		}
	}
	if len(skippedDirs) > 0 {
		if f != nil {
			for _, d := range skippedDirs {
				s.dprint("?warning: can't open \"%s\": %s\n", d, s.oserr(errIsDir))
			}
		} else {
			for _, d := range skippedDirs[:len(skippedDirs)-1] {
				s.dprint("?can't open \"%s\": %s\n", d, s.oserr(errIsDir))
			}
			s.error_r(Eopen, skippedDirs[len(skippedDirs)-1], s.oserr(errIsDir))
		}
	}
	// The C code wrote a NUL over the matched name's separating blank, so a
	// later read of genstr (e.g. via filename) yielded just that name.
	// Without NULs, make genstr the matched name in the single-file case:
	// as typed (without any stripped line suffix), without the backslashes
	// that quoted it, and with ~ expanded.
	if !readall && !delete && shown != nil {
		s.genstr = shown
	}
	t = nil
	return f, jumps, skipped, tried
}

func isShellFlist(str []rune) bool {
	i := 0
	for i < len(str) && (str[i] == ' ' || str[i] == '\t') {
		i++
	}
	return i < len(str) && str[i] == '<'
}

// splitflist splits a file list using the same whitespace and backslash-escape
// rules as readflist, leaving out names with raw runes.
func splitflist(buf []rune) []string {
	var words []string
	i := 0
	for {
		for i < len(buf) && (buf[i] == ' ' || buf[i] == '\t' || buf[i] == '\n') {
			i++
		}
		if i >= len(buf) {
			break
		}
		raw, n := scanname(buf, i, func(c rune) bool { return c == ' ' || c == '\t' || c == '\n' })
		if !hasraw(raw) {
			words = append(words, string(raw))
		}
		i = n
		if i < len(buf) {
			i++ // skip the separating blank
		}
	}
	return words
}

// fuzzyflist tries to match a word from buf against the menu when exact lookup
// in b found nothing: regular files first (basename, then substring), falling
// back to shell windows only if no regular file matches, checking a trailing
// :line reference if the literal word does not match.
func (s *Sam) fuzzyflist(buf []rune) (*File, []fileJump) {
	words := splitflist(buf)
	for _, shells := range []bool{false, true} {
		for _, baseOnly := range []bool{true, false} {
			for _, w := range words {
				if f := s.lookfileFuzzy(w, baseOnly, shells); f != nil {
					s.genstr = slices.Clone(f.name)
					return f, nil
				}
				if shells {
					continue
				}
				for _, ref := range SplitLine(w) {
					if f := s.lookfileFuzzy(ref.Name, baseOnly, false); f != nil {
						s.genstr = slices.Clone(f.name)
						line := Posn(ref.Line)
						if f.unread {
							f.initline, f.hasinitline = line, true
							return f, nil
						}
						return f, []fileJump{{f: f, line: line}}
					}
				}
			}
		}
	}
	return nil, nil
}

func (s *Sam) tofile(str []rune) (*File, []fileJump) {
	if len(str) == 0 || str[0] != ' ' {
		s.error(Eblank)
	}
	var f *File
	var jumps []fileJump
	var skipped, tried bool
	if s.loadflist(str) == 0 {
		f = s.lookfile(s.genstr) // empty string ==> nameless file
	} else {
		var raw []rune
		if !isShellFlist(str) {
			raw = slices.Clone(s.genstr)
		}
		f, jumps, skipped, tried = s.readflist(false, false)
		if f == nil && raw != nil {
			f, jumps = s.fuzzyflist(raw)
		}
	}
	if f == nil {
		if skipped {
			if !tried {
				s.hiccough("")
			}
			s.error_s(Emenu, string(s.genstr))
		}
		s.error_s(Emenu, s.genc)
	}
	return s.current(f), jumps
}

func (s *Sam) getfile(str []rune) (*File, []fileJump) {
	var f *File
	var jumps []fileJump
	if s.loadflist(str) == 0 {
		f = s.newfile()
		s.logsetname(f, s.genstr)
	} else {
		var skipped bool
		if f, jumps, skipped, _ = s.readflist(true, false); f == nil {
			if skipped {
				return nil, nil
			}
			// untested: rescue/dead/menu edge not reached by the
			// differential cases
			s.error(Eblank)
		}
	}
	return s.current(f), jumps
}

func (s *Sam) closefiles(f *File, str []rune) {
	if len(str) == 0 {
		if f == nil {
			s.error(Enofile)
		}
		s.trytoclose(f)
		return
	}
	if str[0] != ' ' {
		s.error(Eblank)
	}
	if s.loadflist(str) == 0 {
		s.error(Enewline)
	}
	s.readflist(false, true)
}

func (s *Sam) copy(f *File, addr2 Address) {
	for p := s.addr.r.p1; p < s.addr.r.p2; {
		s.checkstop()
		ni := min(s.addr.r.p2-p, BLOCKSIZE)
		s.bufread(&f.b, p, s.genbuf[:ni])
		s.loginsert(addr2.f, addr2.r.p2, s.genbuf[:ni])
		p += ni
	}
	addr2.f.ndot.r.p2 = addr2.r.p2 + (s.addr.r.p2 - s.addr.r.p1)
	addr2.f.ndot.r.p1 = addr2.r.p2
}

func (s *Sam) move(f *File, addr2 Address) {
	if addr2.f != f {
		s.logdelete(f, s.addr.r.p1, s.addr.r.p2)
		s.copy(f, addr2)
		return
	}
	if s.addr.r.p2 <= addr2.r.p2 {
		s.logdelete(f, s.addr.r.p1, s.addr.r.p2)
		s.copy(f, addr2)
	} else if s.addr.r.p1 >= addr2.r.p2 {
		s.copy(f, addr2)
		s.logdelete(f, s.addr.r.p1, s.addr.r.p2)
	} else {
		s.error(Eoverlap)
	}
}

func nlcount(f *File, p0, p1 Posn) Posn {
	nl := Posn(0)
	for p0 < p1 {
		if filereadc(f, p0) == '\n' {
			nl++
		}
		p0++
	}
	return nl
}

func (s *Sam) printposn(f *File, charsonly bool) {
	if !charsonly {
		l1 := 1 + nlcount(f, 0, s.addr.r.p1)
		l2 := l1 + nlcount(f, s.addr.r.p1, s.addr.r.p2)
		// check if addr ends with '\n'
		if s.addr.r.p2 > 0 && s.addr.r.p2 > s.addr.r.p1 && filereadc(f, s.addr.r.p2-1) == '\n' {
			l2--
		}
		s.dprint("%d", l1)
		if l2 != l1 {
			s.dprint(",%d", l2)
		}
		s.dprint("; ")
	}
	s.dprint("#%d", s.addr.r.p1)
	if s.addr.r.p2 != s.addr.r.p1 {
		s.dprint(",#%d", s.addr.r.p2)
	}
	s.dprint("\n")
}

func (s *Sam) home() string {
	return homedir()
}
