package core

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"unicode/utf8"
)

// DefaultShell is the program that runs shell commands unless the configuration
// names another.
var DefaultShell = defaultShell()

// DefaultWinScrollback is the default byte-size scrollback limit for shell
// windows (1 MiB, roughly 256 KiB of 4-byte runes or 1 MiB of ASCII/UTF-8).
// Zero disables the limit.
const DefaultWinScrollback int64 = 1 << 20

// maxSamWord is the maximum length, in runes, exported in $samword so a large
// selection or minified token cannot make execve fail with E2BIG.
const maxSamWord = 1024

func (s *Sam) setname(c *exec.Cmd, f *File) {
	var name, line, col, dot, word, mod string
	if f != nil {
		name = string(f.name)
		if isCmdExe(s.shellprog) {
			name = filepath.FromSlash(name)
		}
		if f != s.flist && !f.unread {
			nc := f.b.nc()
			p1 := min(max(f.dot.r.p1, 0), nc)
			p2 := min(max(f.dot.r.p2, p1), nc)
			line = strconv.Itoa(int(1 + nlcount(f, 0, p1)))
			bol := p1
			for bol > 0 && filereadc(f, bol-1) != '\n' {
				bol--
			}
			col = strconv.Itoa(int(1 + (p1 - bol)))
			dot = fmt.Sprintf("#%d,#%d", p1, p2)
			word = dotword(f, p1, p2)
			if fileisdirty(f) {
				mod = "1"
			} else {
				mod = "0"
			}
		}
	}
	c.Env = append(os.Environ(),
		"samfile="+name,
		"%="+name,
		"samline="+line,
		"samcol="+col,
		"samdot="+dot,
		"samword="+word,
		"sammod="+mod,
	)
}

func wordrune(c rune) bool {
	return !israw(c) && alnum(c)
}

// dotword returns the text to export in $samword for dot [p1, p2] in f.  A
// single-line UTF-8 selection up to maxSamWord runes is returned as selected;
// an empty dot expands across surrounding word characters (using sam's
// double-click word rule).  Multi-line selections, non-UTF-8 raw bytes, and
// spans longer than maxSamWord yield "".
func dotword(f *File, p1, p2 Posn) string {
	if p1 < p2 {
		if p2-p1 > maxSamWord {
			return ""
		}
		buf := make([]rune, p2-p1)
		for i := range buf {
			c := filereadc(f, p1+Posn(i))
			if c == '\n' || israw(c) {
				return ""
			}
			buf[i] = c
		}
		return string(buf)
	}
	nc := f.b.nc()
	lo, hi := p1, p1
	for lo > 0 && wordrune(filereadc(f, lo-1)) {
		lo--
		if hi-lo > maxSamWord {
			return ""
		}
	}
	for hi < nc && wordrune(filereadc(f, hi)) {
		hi++
		if hi-lo > maxSamWord {
			return ""
		}
	}
	if lo == hi {
		return ""
	}
	buf := make([]rune, hi-lo)
	for i := range buf {
		buf[i] = filereadc(f, lo+Posn(i))
	}
	return string(buf)
}

// createShellErrFile creates a private temporary file to collect a shell
// command's diagnostic output in downloaded mode.  Tests may override it for
// deterministic file names in recorded protocol cases.
var createShellErrFile = defaultCreateShellErrFile

func defaultCreateShellErrFile() (*os.File, error) {
	dir := os.TempDir()
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return os.CreateTemp(dir, "gamgee-*.err")
}

// cleanupErrFile removes any retained truncated shell output file on exit.
func (s *Sam) cleanupErrFile() {
	if s.errfile != "" {
		os.Remove(s.errfile)
		s.errfile = ""
	}
}

func (s *Sam) shell(f *File, typ rune, str []rune, nest int) int {
	if len(str) == 0 && len(s.shellcmd) == 0 {
		s.error(Enocmd)
	} else if len(str) != 0 {
		s.shellcmd = slices.Clone(str)
	}

	// In downloaded (GUI) mode the command's diagnostics must not reach the
	// protocol stream on s.out, so collect the child's stderr (and, for !
	// and >, its stdout) into a private temporary file and show it with
	// checkerrs.
	var errf *os.File
	errfile := ""
	keepErr := false
	if s.downloaded {
		if f, err := createShellErrFile(); err == nil {
			errf = f
			errfile = f.Name()
		} else {
			// untested: os.TempDir() is writable in the harness
			errf, _ = os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		}
	}
	closeErrf := func() {
		if errf != nil {
			errf.Close()
			errf = nil
		}
	}
	defer func() {
		closeErrf()
		if errfile != "" && !keepErr {
			os.Remove(errfile)
		}
	}()

	if typ == '|' {
		s.snarf(f, s.addr.r.p1, s.addr.r.p2, &s.plan9buf, true)
	}

	cmdline := string(s.shellcmd)
	c, sp := newShellCmd(s.shellprog, cmdline, s.stop != nil || s.intr != nil || s.downloaded)
	defer sp.close()
	s.setname(c, f)
	if s.shellwait != nil {
		extra, done := s.shellwait()
		if done != nil {
			defer done()
		}
		c.Env = append(c.Env, extra...)
	}

	// Whatever the command does to files on disk, notice it once the whole
	// editor command is finished.
	s.diskcheck = true

	var retcode int
	var stopped, interrupted bool
	var cstderr bytes.Buffer
	var outStrip, errStrip *crlfStripWriter
	flushStripped := func() {
		if outStrip != nil {
			_ = outStrip.Flush()
		}
		if errStrip != nil {
			_ = errStrip.Flush()
		}
	}
	switch typ {
	case '!':
		if s.downloaded {
			c.Stdout = errf
			c.Stderr = errf
		} else if stripCRLFOnShell {
			outStrip = &crlfStripWriter{w: s.out}
			errStrip = &crlfStripWriter{w: s.err}
			c.Stdout = outStrip
			c.Stderr = errStrip
		} else {
			c.Stdout = s.out
			c.Stderr = s.err
		}
		if err := c.Start(); err != nil {
			s.error(Efork)
		}
		sp.afterStart()
		finish := s.watchshell(sp)
		_ = c.Wait()
		stopped, interrupted = finish()
		flushStripped()
		retcode = exitcode(c)

	case '>':
		if s.downloaded {
			c.Stdout = errf
			c.Stderr = errf
		} else if stripCRLFOnShell {
			outStrip = &crlfStripWriter{w: s.out}
			errStrip = &crlfStripWriter{w: s.err}
			c.Stdout = outStrip
			c.Stderr = errStrip
		} else {
			c.Stdout = s.out
			c.Stderr = s.err
		}
		stdin, err := c.StdinPipe()
		if err != nil {
			s.error(Efork)
		}
		if err := c.Start(); err != nil {
			// untested: fork/exec of /bin/sh does not fail in tests
			s.error(Efork)
		}
		sp.afterStart()
		finish := s.watchshell(sp, stdin)
		finished := false
		endWatch := func() {
			if !finished {
				finished = true
				stopped, interrupted = finish()
			}
		}
		defer endWatch()
		waited := false
		defer func() {
			s.bpipeok = false
			stdin.Close()
			s.ioW = nil
			if !waited {
				sp.kill()
				_ = c.Wait()
			}
		}()
		s.ioW = stdin
		s.ioC = nil
		s.bpipeok = true
		s.writeio(f, nil, false)
		s.bpipeok = false
		stdin.Close()
		s.ioW = nil
		_ = c.Wait()
		waited = true
		flushStripped()
		endWatch()
		retcode = exitcode(c)

	case '<', '|':
		// Downloaded mode routes stderr to the error file (a separate
		// fd, no race with the readio below).  Otherwise read it via a
		// pipe we can close on stop or interrupt and flush to s.err
		// after Wait, so it can't interleave with readio's own s.err
		// writes or hold Wait open if a grandchild keeps stderr open.
		var stderrPipe io.ReadCloser
		var stderrDone chan struct{}
		if s.downloaded {
			c.Stderr = errf
		} else {
			var err error
			stderrPipe, err = c.StderrPipe()
			if err != nil {
				s.error(Efork)
			}
		}
		stdout, err := c.StdoutPipe()
		if err != nil {
			s.error(Efork)
		}
		closers := []io.Closer{stdout}
		if stderrPipe != nil {
			closers = append(closers, stderrPipe)
		}
		var stdin io.WriteCloser
		var pipedData []byte
		if typ == '|' {
			stdin, err = c.StdinPipe()
			if err != nil {
				s.error(Efork)
			}
			closers = append(closers, stdin)
			// Snapshot the piped text now, on this goroutine: C
			// forks a separate process to feed the pipe, but a Go
			// goroutine would share s.genbuf and the snarf buffers
			// with the readio below.  Collecting the bytes here
			// (sequential with the rest) leaves the writer
			// goroutine touching no Sam state.
			var piped bytes.Buffer
			s.pipeplan9buf(&piped)
			pipedData = piped.Bytes()
		}
		if err := c.Start(); err != nil {
			// untested: fork/exec of /bin/sh does not fail in tests
			s.error(Efork)
		}
		sp.afterStart()
		if stderrPipe != nil {
			stderrDone = make(chan struct{})
			go func() {
				_, _ = io.Copy(&cstderr, stderrPipe)
				close(stderrDone)
			}()
		}
		finish := s.watchshell(sp, closers...)
		finished := false
		endWatch := func() {
			if !finished {
				finished = true
				stopped, interrupted = finish()
			}
		}
		defer endWatch()
		waited := false
		defer func() {
			s.ioR = nil
			if !waited {
				sp.kill()
				for _, cl := range closers {
					cl.Close()
				}
				if stderrDone != nil {
					<-stderrDone
				}
				_ = c.Wait()
			}
		}()
		if stdin != nil {
			go func() {
				stdin.Write(pipedData)
				stdin.Close()
			}()
		}
		if s.downloaded && s.addr.r.p1 != s.addr.r.p2 {
			s.outTl(Hsnarflen, s.addr.r.p2-s.addr.r.p1)
		}
		s.snarf(f, s.addr.r.p1, s.addr.r.p2, &s.snarfbuf, false)
		s.logdelete(f, s.addr.r.p1, s.addr.r.p2)
		s.ioR = stdout
		s.ioC = nil
		f.tdot.p1 = -1
		var ends *lineends
		if stripCRLFOnShell {
			ends = new(lineends)
		}
		f.ndot.r.p2 = s.addr.r.p2 + s.readio(f, false, false, ends)
		f.ndot.r.p1 = s.addr.r.p2
		s.ioR = nil
		if stderrDone != nil {
			<-stderrDone
		}
		_ = c.Wait()
		waited = true
		endWatch()
		if !s.downloaded && !stopped && !interrupted {
			eb := cstderr.Bytes()
			if stripCRLFOnShell {
				eb = bytes.ReplaceAll(eb, []byte("\r\n"), []byte("\n"))
			}
			s.err.Write(eb)
		}
		retcode = exitcode(c)
	}

	if stopped || s.stopped() {
		s.abortstop()
	}
	if interrupted || s.interrupted() || (s.intr != nil && killedBySIGINT(c)) {
		s.error(Eintr)
	}
	if typ == '|' || typ == '<' {
		if retcode != 0 {
			s.warn(Wbadstatus)
		}
	}
	if s.downloaded && errf != nil && errfile != "" {
		if s.checkerrs(errf, errfile) {
			keepErr = true
			closeErrf()
			if s.errfile != "" && s.errfile != errfile {
				os.Remove(s.errfile)
			}
			s.errfile = errfile
		}
	}
	closeErrf()
	if nest == 0 && !s.stream && s.cmdin == nil {
		s.dprint("!\n")
	}
	return retcode
}

const (
	// Limits on how much shell command output checkerrs inserts into the
	// command window before pointing the user at the error file instead.
	// sam's original limits (25 lines, ~2 KiB) truncate typical search and
	// compiler output too aggressively.
	errMaxLines = 200
	errMaxBytes = 32 * 1024
)

// checkerrs reads the open error file fd and shows its output in the command
// window: up to errMaxLines lines and errMaxBytes bytes, then a
// "(sam: more in ...)" note if more remains.  It reports whether output was
// truncated and the file should be retained.
func (s *Sam) checkerrs(fd *os.File, errfile string) bool {
	if _, err := fd.Seek(0, io.SeekStart); err != nil {
		return false
	}
	fi, err := fd.Stat()
	if err != nil || fi.Size() == 0 {
		return false
	}
	buf := make([]byte, errMaxBytes)
	n, err := io.ReadFull(fd, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false
	}
	if n <= 0 {
		// untested: a non-empty file yields a read
		return false
	}
	size := max(fi.Size(), int64(n))
	nl, p := 0, 0
	for nl < errMaxLines && p < n {
		if buf[p] == '\n' {
			nl++
		}
		p++
	}
	if p == n && int64(n) < size {
		p = trimPartialUTF8(buf[:p])
	}
	// Insert in chunks smaller than STRSIZE so loginsert never overflows.
	shown := buf[:p]
	if stripCRLFOnShell {
		shown = bytes.ReplaceAll(shown, []byte("\r\n"), []byte("\n"))
		if int64(p) < size {
			shown = bytes.TrimSuffix(shown, []byte("\r"))
		}
	}
	for chunk := shown; len(chunk) > 0; {
		m := min(len(chunk), BLOCKSIZE-1)
		if m < len(chunk) {
			m = trimPartialUTF8(chunk[:m])
		}
		s.termwrite(string(chunk[:m]))
		chunk = chunk[m:]
	}
	if int64(p) < size {
		if len(shown) > 0 && shown[len(shown)-1] != '\n' {
			s.termwrite("\n")
		}
		s.dprint("(sam: more in %s)\n", errfile)
		return true
	}
	return false
}

// trimPartialUTF8 returns len(b) minus any incomplete multi-byte UTF-8 sequence
// at the end of b.
func trimPartialUTF8(b []byte) int {
	for i := 1; i <= utf8.UTFMax && i <= len(b); i++ {
		if tail := b[len(b)-i:]; utf8.RuneStart(tail[0]) {
			if !utf8.FullRune(tail) {
				return len(b) - i
			}
			break
		}
	}
	return len(b)
}

// pipeplan9buf writes the text for a shell command to w, raw runes as the bytes
// they stand for.
func (s *Sam) pipeplan9buf(w io.Writer) {
	var c []byte
	for l := Posn(0); l < s.plan9buf.nc(); {
		s.checkstop()
		m := min(s.plan9buf.nc()-l, BLOCKSIZE-1)
		s.bufread(&s.plan9buf, l, s.genbuf[:m])
		c = encode(c[:0], s.genbuf[:m])
		w.Write(c)
		l += m
	}
}

// watchshell kills c (and its process group), which has been started, if the
// session stops or the user interrupts the command before it finishes, and
// closes the host's ends of the pipes to it, which a process that c started may
// still hold.  The returned function stops the watcher, waits for it to exit,
// and reports whether stop or interrupt fired.
func (s *Sam) watchshell(sp *shellProc, pipes ...io.Closer) func() (stopped, interrupted bool) {
	if s.stop == nil && s.intr == nil {
		return func() (bool, bool) { return false, false }
	}
	done := make(chan struct{})
	wait := make(chan struct{})
	var stopped, interrupted bool
	go func() {
		defer close(wait)
		select {
		case <-s.stop:
			stopped = true
		case <-s.intr:
			interrupted = true
		case <-done:
			return
		}
		select {
		case <-done:
		default:
			killcmd(sp, pipes)
		}
	}()
	return func() (bool, bool) {
		close(done)
		<-wait
		return stopped, interrupted
	}
}

func killcmd(sp *shellProc, pipes []io.Closer) {
	sp.kill()
	for _, p := range pipes {
		_ = p.Close()
	}
}

func exitcode(c *exec.Cmd) int {
	if c.ProcessState == nil {
		// untested: ProcessState is never nil after Run/Wait here
		return 0
	}
	if c.ProcessState.Success() {
		return 0
	}
	return c.ProcessState.ExitCode()
}

// crlfStripWriter converts CR LF line endings to LF while writing to w,
// holding a trailing CR across writes until the next byte is seen or Flush is
// called.
type crlfStripWriter struct {
	w         io.Writer
	pendingCR bool
	buf       []byte
}

func (cw *crlfStripWriter) Write(p []byte) (int, error) {
	cw.buf = cw.buf[:0]
	for _, b := range p {
		if cw.pendingCR {
			if b == '\n' {
				cw.pendingCR = false
				cw.buf = append(cw.buf, '\n')
				continue
			}
			cw.buf = append(cw.buf, '\r')
			cw.pendingCR = false
		}
		if b == '\r' {
			cw.pendingCR = true
			continue
		}
		cw.buf = append(cw.buf, b)
	}
	if len(cw.buf) > 0 {
		if _, err := cw.w.Write(cw.buf); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (cw *crlfStripWriter) Flush() error {
	if !cw.pendingCR {
		return nil
	}
	cw.pendingCR = false
	_, err := cw.w.Write([]byte{'\r'})
	return err
}
