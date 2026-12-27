package core

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ixtenu/gamgee/internal/proto"
	"github.com/ixtenu/gamgee/internal/pty"
)

// A waker is a host protocol reader (such as link.Link's host end) that can be
// interrupted from another goroutine while waiting for terminal input.
type waker interface {
	SetWakeable(bool)
	Wake()
}

// shellEvent is one asynchronous update pushed from a shell PTY reader
// goroutine to the host goroutine.
type shellEvent struct {
	f    *File
	sh   *shellWin
	data []byte
	exit bool
	code int
}

// shellWriteOp is one queued PTY input operation drained by writeShellLoop so
// the host goroutine never blocks on a full kernel PTY input buffer while
// readShellLoop is waiting for the host to drain shellEv.
type shellWriteOp struct {
	gen     uint64
	data    []byte
	eof     bool
	atStart bool
}

// shellWin holds the live PTY and prompt state for a shell window File.
type shellWin struct {
	pty         *pty.PTY
	san         *pty.Sanitizer
	stopCh      chan struct{}
	writeMu     sync.Mutex
	writeCond   *sync.Cond
	writeQ      []shellWriteOp
	writeClosed bool
	alive       bool
	interactive bool   // true for bare W, false for W cmd
	cmd         string // command text for W cmd (empty for bare W)
	pwd         string // tracked absolute working directory
	outpt       Posn   // output insertion point (history < outpt <= pending input)
	outptadv    Posn   // pending outpt advance applied in raspdone
	placed      bool   // already placed in menu order by sortname
	lastCwdPoll time.Time
	pwdCheckDue time.Time // one-shot deferred CWD check after input/output settles
	exited      bool
	exitCode    int
	closed      bool
}

const (
	shellEventCap   = 64
	shellDrainBatch = 16
	cwdPollInterval = 150 * time.Millisecond
	cwdSettleDelay  = 50 * time.Millisecond
)

func (f *File) isShell() bool { return f != nil && f.shell != nil }

// W_cmd opens a dumb-terminal shell window backed by a PTY.  With no
// arguments, it starts an interactive shell; with arguments, it runs them via
// the configured shell's -c flag.
func (s *Sam) W_cmd(f *File, cp *Cmd) bool {
	if s.stream {
		s.hiccough("?W is not allowed in stream mode")
	}
	if !s.downloaded {
		s.hiccough("?W requires terminal mode")
	}
	if s.termfeatures&proto.FeatureShell == 0 {
		s.hiccough("?terminal does not support shell windows")
	}
	cmdline := strings.TrimSpace(string(cp.ctext))
	dir := ""
	if len(s.curwd) > 0 {
		dir = cleanname(string(s.curwd))
	} else if wd, err := Getwd(); err == nil && utf8.ValidString(wd) {
		dir = cleanname(wd)
	}
	wf, err := s.startShell(cmdline, dir, f, true)
	if err != nil {
		s.hiccough("?W: " + err.Error())
	}
	s.current(wf)
	return true
}

// interactiveShell returns the program to launch for bare W: [win].shell from
// config.toml, falling back to $SHELL, then top-level shell / DefaultShell.
func (s *Sam) interactiveShell() string {
	if s.winshell != "" {
		return s.winshell
	}
	if env := os.Getenv("SHELL"); env != "" {
		if p, err := exec.LookPath(env); err == nil {
			return p
		}
	}
	return s.shellprog
}

// startShell allocates a PTY, starts the shell or command in dir, creates and
// registers its File, and announces it to the terminal.  When focus is true,
// Hshell includes ShellFocus so the terminal moves keyboard focus into the new
// window once opened.
func (s *Sam) startShell(cmdline, dir string, ctxFile *File, focus bool) (*File, error) {
	interactive := cmdline == ""
	var prog string
	var args []string
	if interactive {
		prog = s.interactiveShell()
		args = []string{filepath.Base(prog), "-i"}
	} else {
		prog = s.shellprog
		args = []string{filepath.Base(prog), "-c", cmdline}
	}

	env := s.shellEnv(ctxFile, !interactive)
	p, err := pty.Start(pty.StartConfig{
		Path: prog,
		Args: args,
		Dir:  dir,
		Env:  env,
		Cols: 80,
		Rows: 24,
	})
	if err != nil {
		return nil, err
	}

	sh := &shellWin{
		pty:         p,
		san:         pty.NewSanitizer(""),
		stopCh:      make(chan struct{}),
		alive:       true,
		interactive: interactive,
		cmd:         cmdline,
		pwd:         dir,
	}
	sh.writeCond = sync.NewCond(&sh.writeMu)

	wf := s.newfile()
	wf.unread = false
	wf.closeok = true
	wf.shell = sh

	flags := proto.ShellAlive
	if focus {
		flags |= proto.ShellFocus
	}
	s.tellshell(wf, flags)
	wf.name = []rune(s.shellDisplayName(sh))
	s.sortname(wf)

	if s.shellEv == nil {
		s.shellEv = make(chan shellEvent, shellEventCap)
	}
	go writeShellLoop(sh)
	go s.readShellLoop(wf, sh)
	return wf, nil
}

// shellEnv constructs the environment for a shell window process, exporting
// dumb-terminal variables alongside optional samfile context for W cmd.
func (s *Sam) shellEnv(f *File, withSamVars bool) []string {
	overrides := map[string]string{
		"TERM":      "dumb",
		"CLICOLOR":  "0",
		"NO_COLOR":  "1",
		"PAGER":     "cat",
		"GIT_PAGER": "cat",
		"MANPAGER":  "cat",
	}
	base := os.Environ()
	if withSamVars {
		var dummy exec.Cmd
		s.setname(&dummy, f)
		base = dummy.Env
	}
	env := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, drop := overrides[strings.ToUpper(k)]; drop && stripCRLFOnShell {
			continue
		}
		if _, drop := overrides[k]; drop {
			continue
		}
		env = append(env, kv)
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	return env
}

// shellDisplayName formats a shell window's menu-3 label:
// "$ ~/dir" for bare W, or "!cmd  ~/dir" for W cmd, with an exit suffix once
// the process has terminated.
func (s *Sam) shellDisplayName(sh *shellWin) string {
	dir := ""
	if sh.pwd != "" {
		dir = s.tilde(sh.pwd)
	}
	var b strings.Builder
	if sh.interactive {
		b.WriteString("$")
		if dir != "" {
			b.WriteByte(' ')
			b.WriteString(dir)
		}
	} else {
		b.WriteByte('!')
		b.WriteString(abbreviateCmd(sh.cmd, 24))
		if dir != "" {
			b.WriteString("  ")
			b.WriteString(dir)
		}
	}
	if sh.exited {
		if sh.exitCode == 0 {
			b.WriteString(" [exit]")
		} else {
			fmt.Fprintf(&b, " [exit %d]", sh.exitCode)
		}
	}
	return b.String()
}

func abbreviateCmd(cmd string, maxRunes int) string {
	fields := strings.Fields(cmd)
	joined := strings.Join(fields, " ")
	r := []rune(joined)
	if len(r) <= maxRunes {
		return joined
	}
	return string(r[:maxRunes-1]) + "…"
}

func (s *Sam) tellshell(f *File, flags int) {
	if !s.downloaded || s.termfeatures&proto.FeatureShell == 0 || !f.isShell() {
		return
	}
	pwd := truncRunes([]rune(f.shell.pwd), DATASIZE-4)
	s.outstart(Hshell)
	s.outshort(f.tag)
	s.outshort(flags)
	s.outS(pwd)
	s.outsend()
}

func (sh *shellWin) enqueueWrite(op shellWriteOp) {
	sh.writeMu.Lock()
	if !sh.writeClosed {
		op.gen = sh.pty.WriteGen()
		sh.writeQ = append(sh.writeQ, op)
		sh.writeCond.Signal()
	}
	sh.writeMu.Unlock()
}

func (sh *shellWin) clearWrites() {
	sh.writeMu.Lock()
	sh.writeQ = nil
	sh.writeMu.Unlock()
}

func (sh *shellWin) closeWrites() {
	sh.writeMu.Lock()
	sh.writeClosed = true
	sh.writeQ = nil
	sh.writeCond.Broadcast()
	sh.writeMu.Unlock()
}

func writeShellLoop(sh *shellWin) {
	for {
		sh.writeMu.Lock()
		for !sh.writeClosed && len(sh.writeQ) == 0 {
			sh.writeCond.Wait()
		}
		if sh.writeClosed {
			sh.writeMu.Unlock()
			return
		}
		op := sh.writeQ[0]
		sh.writeQ = sh.writeQ[1:]
		if len(sh.writeQ) == 0 {
			sh.writeQ = nil
		}
		sh.writeMu.Unlock()

		if op.eof {
			_ = sh.pty.SendEOFChecked(op.gen, op.atStart)
		} else if len(op.data) > 0 {
			_, _ = sh.pty.WriteChecked(op.gen, op.data)
		}
	}
}

func (s *Sam) readShellLoop(f *File, sh *shellWin) {
	defer sh.pty.Wait()
	var buf [4096]byte
	for {
		n, err := sh.pty.Read(buf[:])
		if n > 0 {
			ev := shellEvent{f: f, sh: sh, data: slices.Clone(buf[:n])}
			select {
			case s.shellEv <- ev:
				if s.wakein != nil {
					s.wakein.Wake()
				}
			case <-sh.stopCh:
				return
			}
		}
		if err != nil {
			code, _ := sh.pty.Wait()
			ev := shellEvent{f: f, sh: sh, exit: true, code: code}
			select {
			case s.shellEv <- ev:
				if s.wakein != nil {
					s.wakein.Wake()
				}
			case <-sh.stopCh:
			}
			return
		}
	}
}

// drainShells processes up to shellDrainBatch queued PTY events and reports
// whether any events were applied.
func (s *Sam) drainShells() bool {
	if s.shellEv == nil {
		return false
	}
	did := false
	for range shellDrainBatch {
		if len(s.deferred) > 0 {
			return did
		}
		select {
		case ev := <-s.shellEv:
			did = true
			if ev.f == nil || ev.f.shell != ev.sh || ev.f.deleted || s.whichmenu(ev.f) < 0 {
				continue
			}
			if ev.exit {
				s.handleShellExit(ev.f, ev.sh, ev.code)
			} else {
				s.handleShellOutput(ev.f, ev.sh, ev.data)
			}
		default:
			return did
		}
	}
	return did
}

func (s *Sam) handleShellOutput(f *File, sh *shellWin, data []byte) {
	res := sh.san.Feed(data)
	for _, op := range res.Ops {
		switch op.Kind {
		case pty.OpText:
			if len(op.Text) == 0 {
				continue
			}
			oldOutpt := sh.outpt
			atOutpt := f.dot.r.p1 == oldOutpt && f.dot.r.p2 == oldOutpt
			p := oldOutpt
			for off := 0; off < len(op.Text); {
				n := min(len(op.Text)-off, STRSIZE)
				s.loginsert(f, p, op.Text[off:off+n])
				off += n
			}
			sh.outptadv = Posn(len(op.Text))
			s.fileupdate(f, false, s.downloaded)
			if atOutpt && f.dot.r.p1 == oldOutpt && f.dot.r.p2 == oldOutpt {
				f.dot.r = Range{sh.outpt, sh.outpt}
				f.ndot.r = f.dot.r
				if f.rasp.init {
					s.telldot(f)
				}
			}

		case pty.OpBackspace:
			if op.N <= 0 || sh.outpt == 0 {
				continue
			}
			start := sh.outpt
			for range op.N {
				if start == 0 || filereadc(f, start-1) == '\n' {
					break
				}
				start--
			}
			if start < sh.outpt {
				atOutpt := f.dot.r.p1 == sh.outpt && f.dot.r.p2 == sh.outpt
				s.logdelete(f, start, sh.outpt)
				s.fileupdate(f, false, s.downloaded)
				if atOutpt && f.dot.r.p1 == start && f.dot.r.p2 == start {
					f.dot.r = Range{sh.outpt, sh.outpt}
					f.ndot.r = f.dot.r
					if f.rasp.init {
						s.telldot(f)
					}
				}
			}

		case pty.OpClearLine:
			if sh.outpt == 0 {
				continue
			}
			start := sh.outpt
			for start > 0 && filereadc(f, start-1) != '\n' {
				start--
			}
			if start < sh.outpt {
				atOutpt := f.dot.r.p1 == sh.outpt && f.dot.r.p2 == sh.outpt
				s.logdelete(f, start, sh.outpt)
				s.fileupdate(f, false, s.downloaded)
				if atOutpt && f.dot.r.p1 == start && f.dot.r.p2 == start {
					f.dot.r = Range{sh.outpt, sh.outpt}
					f.ndot.r = f.dot.r
					if f.rasp.init {
						s.telldot(f)
					}
				}
			}
		}
	}

	s.trimShellScrollback(f, sh)

	if res.PWD != "" {
		sh.pwdCheckDue = time.Time{}
		s.setShellPWD(f, sh, res.PWD)
	} else if len(res.Ops) > 0 {
		if time.Since(sh.lastCwdPoll) >= cwdPollInterval {
			s.refreshShellPWD(f)
		}
		sh.pwdCheckDue = time.Now().Add(cwdSettleDelay)
	}
}

func (s *Sam) handleShellExit(f *File, sh *shellWin, code int) {
	if sh.exited {
		return
	}
	sh.alive = false
	sh.exited = true
	sh.exitCode = code
	sh.pwdCheckDue = time.Time{}
	sh.closeWrites()
	sh.pty.Close()

	var msg string
	if code == 0 {
		msg = "[exit]\n"
	} else {
		msg = fmt.Sprintf("[exit status %d]\n", code)
	}
	if sh.outpt > 0 && filereadc(f, sh.outpt-1) != '\n' {
		msg = "\n" + msg
	}
	runes := []rune(msg)
	oldOutpt := sh.outpt
	atOutpt := f.dot.r.p1 == oldOutpt && f.dot.r.p2 == oldOutpt
	s.loginsert(f, oldOutpt, runes)
	sh.outptadv = Posn(len(runes))
	s.fileupdate(f, false, s.downloaded)
	if atOutpt && f.dot.r.p1 == oldOutpt && f.dot.r.p2 == oldOutpt {
		f.dot.r = Range{sh.outpt, sh.outpt}
		f.ndot.r = f.dot.r
		if f.rasp.init {
			s.telldot(f)
		}
	}

	s.tellshell(f, 0)
	f.name = []rune(s.shellDisplayName(sh))
	s.sortname(f)
}

// trimShellScrollback drops the oldest lines from offset 0 when a shell
// window's buffer exceeds winscrollback, trimming down to 3/4 of the limit on
// a newline boundary for hysteresis.
func (s *Sam) trimShellScrollback(f *File, sh *shellWin) {
	if s.winscrollback <= 0 {
		return
	}
	// Each rune occupies 4 bytes in memory; cap at winscrollback/4 runes
	// (at least 1024 runes so tiny test values remain practical).
	limit := Posn(s.winscrollback / 4)
	if limit < 1024 {
		limit = Posn(s.winscrollback)
	}
	if limit <= 0 || f.b.nc() <= limit {
		return
	}
	target := limit * 3 / 4
	cut := f.b.nc() - target
	if cut > sh.outpt {
		cut = sh.outpt
	}
	if cut <= 0 {
		return
	}
	// Advance cut to the next newline (up to outpt) so we trim whole lines.
	for cut < sh.outpt && filereadc(f, cut-1) != '\n' {
		cut++
	}
	if cut <= 0 {
		return
	}
	s.logdelete(f, 0, cut)
	s.fileupdate(f, false, s.downloaded)
	if f.rasp.init {
		s.telldot(f)
	}
}

func (s *Sam) setShellPWD(f *File, sh *shellWin, dir string) {
	if dir == "" || dir == sh.pwd {
		return
	}
	sh.pwd = dir
	flags := 0
	if sh.alive {
		flags |= proto.ShellAlive
	}
	s.tellshell(f, flags)
	f.name = []rune(s.shellDisplayName(sh))
	s.sortname(f)
}

// refreshShellPWD queries the OS for the shell's current working directory and
// updates the terminal if it changed.
func (s *Sam) refreshShellPWD(f *File) {
	if !f.isShell() || !f.shell.alive {
		return
	}
	sh := f.shell
	sh.lastCwdPoll = time.Now()
	if dir := sh.pty.CWD(); dir != "" {
		s.setShellPWD(f, sh, dir)
	}
}

// shellPromptLine returns the text on the current line immediately before
// sh.outpt (for password-prompt heuristics).
func (s *Sam) shellPromptLine(f *File, sh *shellWin) string {
	p := sh.outpt
	if p > f.b.nc() {
		p = f.b.nc()
	}
	start := p
	for start > 0 && p-start < 256 && filereadc(f, start-1) != '\n' {
		start--
	}
	if start == p {
		return ""
	}
	buf := make([]rune, p-start)
	s.bufread(&f.b, start, buf)
	return string(buf)
}

func (s *Sam) shellPasswordMode(f *File, sh *shellWin) bool {
	if !sh.alive {
		return false
	}
	hint := pty.LooksLikePasswordPrompt(s.shellPromptLine(f, sh))
	return sh.pty.PasswordMode(hint)
}

// shellType handles Tshelltype: host-routed typing in a shell window.
func (s *Sam) shellType(f *File, p0 Posn, flags int, str []rune) {
	if !f.isShell() {
		s.outTs(Hunlockfile, f.tag)
		return
	}
	sh := f.shell
	if flags&proto.ShellTypeAtEnd != 0 {
		p0 = f.b.nc()
	} else if p0 > f.b.nc() {
		p0 = f.b.nc()
	}
	if sh.alive && p0 >= sh.outpt && s.shellPasswordMode(f, sh) {
		if len(str) > 0 {
			sh.enqueueWrite(shellWriteOp{data: []byte(string(str))})
		}
		s.outTs(Hunlockfile, f.tag)
		return
	}

	n := Posn(len(str))
	if n > 0 {
		s.loginsert(f, p0, str)
		s.fileupdate(f, false, s.downloaded)
	}
	f.dot.r = Range{p0 + n, p0 + n}
	f.ndot.r = f.dot.r
	f.tdot.p1 = -1
	s.telldot(f)
	s.outTs(Hunlockfile, f.tag)

	if sh.alive && p0 >= sh.outpt && flags&proto.ShellTypePasted == 0 && slices.Contains(str, '\n') {
		s.submitShellInput(f, sh)
	}
}

// submitShellInput writes every newline-terminated line starting at sh.outpt
// to the PTY and advances sh.outpt past the last newline sent.
func (s *Sam) submitShellInput(f *File, sh *shellWin) {
	nc := f.b.nc()
	if sh.outpt >= nc {
		return
	}
	lastNL := Posn(-1)
	for p := nc - 1; p >= sh.outpt; p-- {
		if filereadc(f, p) == '\n' {
			lastNL = p
			break
		}
	}
	if lastNL < sh.outpt {
		return
	}
	end := lastNL + 1
	runes := make([]rune, end-sh.outpt)
	s.bufread(&f.b, sh.outpt, runes)
	raw := []byte(string(runes))
	sh.outpt = end
	sh.san.RecordSent(raw)
	sh.enqueueWrite(shellWriteOp{data: raw})
	// Poll on the next non-echo output (such as the prompt after cd) and
	// schedule a one-shot settle check in case the command produces none.
	sh.lastCwdPoll = time.Time{}
	sh.pwdCheckDue = time.Now().Add(cwdSettleDelay)
}

// shellCut handles Tshellcut: host-routed deletion/cut in a shell window.
func (s *Sam) shellCut(f *File, p0, p1 Posn, flags int) {
	if !f.isShell() {
		s.outTs(Hunlockfile, f.tag)
		return
	}
	sh := f.shell
	nc := f.b.nc()
	if p0 > nc {
		p0 = nc
	}
	if p1 > nc {
		p1 = nc
	}
	if p1 < p0 {
		p0, p1 = p1, p0
	}
	if flags&proto.ShellCutPasswordBS != 0 && sh.alive && p1 >= sh.outpt && s.shellPasswordMode(f, sh) {
		sh.enqueueWrite(shellWriteOp{data: []byte{sh.pty.EraseByte()}})
		s.outTs(Hunlockfile, f.tag)
		return
	}
	if p0 < p1 {
		if flags&proto.ShellCutSnarf != 0 {
			s.snarf(f, p0, p1, &s.snarfbuf, false)
			s.outTl(Hsnarflen, s.snarfbuf.nc())
		}
		s.logdelete(f, p0, p1)
		s.fileupdate(f, false, s.downloaded)
	}
	f.dot.r = Range{p0, p0}
	f.ndot.r = f.dot.r
	f.tdot.p1 = -1
	s.telldot(f)
	s.outTs(Hunlockfile, f.tag)
}

// shellSend handles Tsend targeting a shell window: copies the selected range
// (or snarf buffer if empty) to the end of the shell buffer with a trailing
// newline and submits it to the PTY.
func (s *Sam) shellSend(f *File, p0, p1 Posn) {
	if !f.isShell() || !f.shell.alive {
		return
	}
	sh := f.shell
	nc := f.b.nc()
	p0 = min(p0, nc)
	p1 = min(p1, nc)
	if p1 < p0 {
		p0 = p1
	}
	s.setgenstr(f, p0, p1)
	bufreset(&s.snarfbuf)
	s.bufinsert(&s.snarfbuf, 0, s.genstr)
	s.outTl(Hsnarflen, Posn(len(s.genstr)))
	if len(s.genstr) > 0 && s.genstr[len(s.genstr)-1] != '\n' {
		s.genstr = s.appendString(s.genstr, '\n')
	}
	s.loginsert(f, f.b.nc(), s.genstr)
	s.fileupdate(f, false, s.downloaded)
	end := f.b.nc()
	f.dot.r = Range{end, end}
	f.ndot.r = f.dot.r
	f.tdot.p1 = -1
	s.telldot(f)
	s.submitShellInput(f, sh)
}

// shellSig handles Tshellsig (SIGINT or VEOF).
func (s *Sam) shellSig(f *File, sig int) {
	if !f.isShell() || !f.shell.alive {
		return
	}
	sh := f.shell
	switch sig {
	case proto.ShellSigIntr:
		sh.san.ClearEcho()
		// Discard uncommitted input after outpt so the next prompt starts clean.
		if nc := f.b.nc(); sh.outpt < nc {
			s.logdelete(f, sh.outpt, nc)
			s.fileupdate(f, false, s.downloaded)
			f.dot.r = Range{sh.outpt, sh.outpt}
			f.ndot.r = f.dot.r
			f.tdot.p1 = -1
			s.telldot(f)
		}
		sh.clearWrites()
		_ = sh.pty.Interrupt()

	case proto.ShellSigEOF:
		atStart := sh.outpt == 0 || filereadc(f, sh.outpt-1) == '\n'
		if nc := f.b.nc(); sh.outpt < nc {
			runes := make([]rune, nc-sh.outpt)
			s.bufread(&f.b, sh.outpt, runes)
			raw := []byte(string(runes))
			sh.outpt = nc
			sh.san.RecordSent(raw)
			sh.enqueueWrite(shellWriteOp{data: raw})
			atStart = runes[len(runes)-1] == '\n'
		}
		sh.enqueueWrite(shellWriteOp{eof: true, atStart: atStart})
	}
}

func (s *Sam) shellWinsize(f *File, cols, rows int) {
	if !f.isShell() || !f.shell.alive {
		return
	}
	_ = f.shell.pty.SetSize(cols, rows)
}

func (s *Sam) closeShell(f *File) {
	if !f.isShell() || f.shell.closed {
		return
	}
	sh := f.shell
	sh.closed = true
	sh.alive = false
	sh.pwdCheckDue = time.Time{}
	sh.closeWrites()
	close(sh.stopCh)
	_ = sh.pty.Hangup()
}

// shellCwdDeadline returns the earliest pending one-shot CWD settle deadline
// across alive shell windows.
func (s *Sam) shellCwdDeadline() (time.Time, bool) {
	if s.shellEv == nil {
		return time.Time{}, false
	}
	var earliest time.Time
	for _, f := range s.file {
		if !f.isShell() || !f.shell.alive || f.shell.pwdCheckDue.IsZero() {
			continue
		}
		if earliest.IsZero() || f.shell.pwdCheckDue.Before(earliest) {
			earliest = f.shell.pwdCheckDue
		}
	}
	return earliest, !earliest.IsZero()
}

// checkShellPWDs runs any one-shot deferred CWD checks whose settle deadline
// has passed and reports whether any check ran.
func (s *Sam) checkShellPWDs() bool {
	if s.shellEv == nil {
		return false
	}
	now := time.Now()
	did := false
	for _, f := range s.file {
		if !f.isShell() || !f.shell.alive || f.shell.pwdCheckDue.IsZero() {
			continue
		}
		if !f.shell.pwdCheckDue.After(now) {
			f.shell.pwdCheckDue = time.Time{}
			s.refreshShellPWD(f)
			did = true
		}
	}
	return did
}

func (s *Sam) closeAllShells() {
	for _, f := range s.file {
		if f.isShell() {
			s.closeShell(f)
		}
	}
}
