package core

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/spf13/pflag"

	"github.com/ixtenu/gamgee/internal/rescue"
	"github.com/ixtenu/gamgee/internal/session"
)

// ErrInterrupt is returned by a LineReader (or input reader) when the user
// cancels input (for example, with Control-C).
var ErrInterrupt = errors.New("interrupt")

// ErrStopped is returned by a LineReader (or input reader) when the session is
// stopping due to a termination signal or lost controlling terminal.
var ErrStopped = errors.New("stopped")

// LineReader provides interactive line editing for line-editor mode (-d).
// ReadLine returns the next input line without a trailing newline, io.EOF at
// end of input, ErrInterrupt when the user cancels input, or ErrStopped when
// the session is terminating.  When history is false (such as while collecting
// multi-line a, c, or i text), the line should not be recorded in command
// history.
type LineReader interface {
	ReadLine(history bool) (string, error)
}

// IdleLineReader is an optional interface implemented by a LineReader that can
// invoke an idle callback while waiting for interactive input.  timedOut is
// true when the previous wait expired without input; the callback returns how
// long to wait before being called again, or a negative duration to wait
// indefinitely.
type IdleLineReader interface {
	LineReader
	SetIdle(func(timedOut bool) time.Duration)
}

// Config describes one editing session.
type Config struct {
	// Line selects line-editor mode (sam -d): commands are read from the
	// input and results are printed, with no terminal attached.  When
	// false (and Stream is false), the session speaks the terminal
	// protocol on its input and output.
	Line bool

	// LineReader, if non-nil in line-editor mode, reads interactive input
	// lines instead of reading raw bytes from the input stream.
	LineReader LineReader

	// Stream selects stream-editor mode (-S): input files (or standard
	// input) are read into a single nameless buffer with the entire input
	// selected, Scripts are run on it, and unless NoPrint is set the buffer
	// is written to standard output.  Setting NoPrint or Scripts implies
	// Stream.
	Stream bool

	// NoPrint suppresses the default output at the end of stream-editor
	// mode (-n).
	NoPrint bool

	// Scripts are the script pieces to run in stream-editor mode, in order
	// (-e, -f, or the first positional argument).
	Scripts []ScriptSource

	// Files are the files to open, in order.
	Files []string

	// Load is the path of a session file to restore at startup (-l).  If
	// Session is already populated (as when the caller pre-reads it to
	// inspect its window size), Session is used instead of reading Load.
	Load            string
	Session         *session.Session
	SessionWarnings []string

	// Options are the option settings from the configuration file.  They
	// override the built-in defaults and are overridden by the -o and -a
	// flags, by .editorconfig files, and by the o command.
	Options OptionSet

	// Shell is the program that runs shell commands, invoked as "shell -c
	// command".  The default is DefaultShell.
	Shell string

	// WinShell is the interactive shell program for bare W windows.  Empty
	// falls back to $SHELL, then Shell / DefaultShell.
	WinShell string

	// WinScrollback is the scrollback cap in bytes for shell windows.  Nil
	// uses DefaultWinScrollback; zero disables the limit.
	WinScrollback *int64

	// SaveDir is where files with unwritten changes are saved if the
	// session ends without them being written, as package rescue describes.
	// If it is empty they are saved as sam saves them, in a shell script,
	// $HOME/sam.save, that needs plan9port's samsave.
	SaveDir string

	// NoRescue are patterns naming files that are never saved, whatever
	// their rescue option says, as rescue.Excluded matches them.
	NoRescue []string

	// RescueMaxSize is the maximum size, in bytes, of a file that has
	// rescue enabled by default when opened.  Nil uses DefaultRescueMaxSize
	// (10 MiB); zero disables the limit.
	RescueMaxSize *int64

	// SaveIdle, if not 0, has the host also save the files with unwritten
	// changes in SaveDir as it goes, so that they survive the process being
	// killed outright: once input has been quiet for that long since a
	// change, or ten times that after the first change not yet saved if
	// input is never quiet for long enough.  In terminal mode it needs an
	// input with a SetReadDeadline method, as a net.Conn has; in
	// line-editor mode it needs a LineReader implementing IdleLineReader.
	SaveIdle time.Duration

	// Restore opens again, at the start of the session, the files saved in
	// SaveDir by sessions that ended with changes unwritten.
	Restore bool

	// NotifySaves, when true and Restore is false, prints a startup notice
	// if unclaimed saves exist in SaveDir (without claiming them), provided
	// the session's default rescue option is enabled.
	NotifySaves bool

	// Stop, if not nil, is closed when the terminal has gone or a
	// termination signal arrives.  Any running command (including shell
	// commands, searches, loops, and buffer updates) is canceled,
	// uncommitted edits are rolled back, and the host saves unwritten
	// changes and exits.
	Stop <-chan struct{}

	// Interrupt, if not nil, receives a signal when the user interrupts a
	// running command (for example, via SIGINT in interactive line-editor
	// mode).  Any running command (including shell commands, searches,
	// loops, and buffer updates) aborts with ?interrupt, rolling back
	// uncommitted changes.
	Interrupt <-chan struct{}

	// ShellWait, if not nil, is called just before the host starts a shell
	// command.  It returns extra environment variables (as "KEY=VALUE") for
	// the command and a function to call once the command has finished.
	ShellWait func() (env []string, done func())

	// Warnings are said at the start of the session, each as a ?warning
	// line in the command window, or on standard error in line-editor mode:
	// problems with the configuration file, say.
	Warnings []string

	// ReloadConfig, if not nil, is called by the C command to re-read the
	// configuration file and return the host's updated settings.  Any error
	// stops the reload and leaves the current configuration unchanged.
	ReloadConfig func() (HostConfig, error)

	flagOptions OptionSet // from -o and -a
}

// HostConfig is the subset of the configuration file that the host uses,
// returned by Config.ReloadConfig when the C command runs.
type HostConfig struct {
	Shell         string    // empty resets to DefaultShell
	WinShell      string    // empty falls back to $SHELL / Shell
	WinScrollback *int64    // nil resets to DefaultWinScrollback; 0 disables the limit
	Options       OptionSet // overrides built-in defaults, under -o and -a
	NoRescue      []string
	RescueMaxSize *int64 // nil resets to DefaultRescueMaxSize; 0 disables the limit
	Warnings      []string
}

// RegisterFlags adds the session flags to fs, so that the command and the test
// harness accept the same spelling.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	fs.BoolVarP(&c.Line, "line-editor", "d", false, "line-editor mode: edit with the command language only")
	fs.BoolVarP(&c.Stream, "stream", "S", false, "stream-editor mode: edit input with a script and print the result")
	fs.BoolVarP(&c.NoPrint, "no-print", "n", false, "suppress the default output in stream-editor mode; implies -S")
	fs.FuncP("script", "e", "add `script` to the stream-editing commands; implies -S; may be repeated", func(text string) error {
		c.Scripts = append(c.Scripts, ScriptSource{Value: text})
		return nil
	})
	fs.FuncP("script-file", "f", "read stream-editing commands from `file`; implies -S; may be repeated", func(path string) error {
		c.Scripts = append(c.Scripts, ScriptSource{Value: path, IsFile: true})
		return nil
	})
	fs.FuncP("options", "o", "set default `options`, as the o command does: tab=N [no]expand [no]indent [no]trim [no]finalnl [no]reload [no]crlf [no]rescue", func(text string) error {
		set, err := ParseOptions(text)
		if err != nil {
			return fmt.Errorf("bad option %q", err.Error())
		}
		c.flagOptions.Merge(set)
		return nil
	})
	fs.BoolFuncP("autoindent", "a", "autoindent; the same as -o indent", func(s string) error {
		b, err := strconv.ParseBool(s)
		if err != nil {
			return err
		}
		c.flagOptions.Indent = &b
		return nil
	})
	fs.FuncP("load", "l", "load the session saved in `file`", func(path string) error {
		if path == "" {
			return errors.New("empty session file name")
		}
		c.Load = path
		return nil
	})
}

// defaults returns the options for a file that sets none of its own.
func (c *Config) defaults() Options {
	o := defaultOptions
	c.Options.apply(&o)
	c.flagOptions.apply(&o)
	return o
}

// If compatMode is true, every Sam created by Run sets s.compat (Unix C-style
// error formatting).  The flag stays false in the real binary; the test binary
// sets it via an init in a _test.go file.
var compatMode bool

// newSam constructs a Sam with fresh state, wired to the given streams.
func newSam(in io.Reader, out, err io.Writer) *Sam {
	s := &Sam{
		in:     in,
		out:    out,
		err:    err,
		quitok: true,
		compat: compatMode,

		defaults:      defaultOptions,
		shellprog:     defaultShell(),
		winscrollback: DefaultWinScrollback,
		rescuemax:     DefaultRescueMaxSize,
	}
	s.inbr = bufio.NewReader(in)
	s.line = make([]rune, BLOCKSIZE)
	s.termline = make([]rune, BLOCKSIZE)
	s.cmdstr = nil
	s.lastpat = nil
	s.lastregexp = nil
	s.genstr = nil
	s.rhs = nil
	s.curwd = nil
	s.shellcmd = nil
	s.reginit()
	s.mesginit()
	return s
}

// Run executes one session over the given streams, returning the exit status
// string ("0" on success).
func Run(cfg Config, in io.Reader, out, err io.Writer) (status string) {
	s := newSam(in, out, err)
	return s.run(&cfg)
}

// run executes a session.  It takes *Config rather than Config by value so that
// cfg is not an address-taken stack object at run's frame pointer, working
// around Go runtime issue #82394 (where _panic.fp can keep dead stack objects
// reachable during panic unwinding and mark freed heap memory).
func (s *Sam) run(cfg *Config) (status string) {
	defer func() {
		s.closeAllShells()
		s.cleanupErrFile()
		if r := recover(); r != nil {
			if e, ok := r.(samExit); ok {
				status = e.status
				s.keepend(status)
				return
			}
			// A fault in the editor itself.  Save the user's work,
			// if the state it is in allows, before the process dies
			// of it.
			s.rescuefault()
			s.keepend("fault")
			panic(r)
		}
		s.keepend(status)
	}()

	if cfg.NoPrint || len(cfg.Scripts) > 0 {
		cfg.Stream = true
	}
	s.stream = cfg.Stream
	if cfg.Line && !cfg.Stream {
		s.liner = cfg.LineReader
	}
	s.flagOptions = cfg.flagOptions
	s.reloadConfig = cfg.ReloadConfig
	s.defaults = cfg.defaults()
	if cfg.Shell != "" {
		s.shellprog = cfg.Shell
	}
	s.winshell = cfg.WinShell
	if cfg.WinScrollback != nil {
		s.winscrollback = max(*cfg.WinScrollback, 0)
	}
	if w, ok := s.in.(waker); ok {
		s.wakein = w
	}
	if d, ok := s.in.(deadliner); ok {
		s.keepin = d
	}
	if !cfg.Stream {
		s.savedir = cfg.SaveDir
		s.norescue = cfg.NoRescue
		if cfg.RescueMaxSize != nil {
			s.rescuemax = max(*cfg.RescueMaxSize, 0)
		}
		s.stop = cfg.Stop
		s.intr = cfg.Interrupt
		s.shellwait = cfg.ShellWait
		if cfg.SaveIdle > 0 && s.savedir != "" {
			if !cfg.Line {
				if s.keepin != nil {
					s.keeper = rescue.NewKeeper(s.savedir, rescuePid())
					s.keepidle = cfg.SaveIdle
				}
			} else if ilr, ok := s.liner.(IdleLineReader); ok {
				s.keeper = rescue.NewKeeper(s.savedir, rescuePid())
				s.keepidle = cfg.SaveIdle
				ilr.SetIdle(s.keepstep)
				defer ilr.SetIdle(nil)
			}
		}
	}
	files := cfg.Files
	if !cfg.Line && !cfg.Stream {
		s.startup()
	}
	s.getcurwd()
	for _, w := range cfg.Warnings {
		s.dprint("?warning: %s\n", w)
	}
	if cfg.Stream {
		return s.runStream(cfg)
	}

	startSess := cfg.Session
	startWarn := cfg.SessionWarnings
	if startSess == nil && cfg.Load != "" {
		var err error
		startSess, startWarn, err = session.Read(cfg.Load)
		if err != nil {
			fmt.Fprintf(s.err, "gamgee: %v\n", err)
			return "1"
		}
	}

	if startSess != nil {
		// Resolve any extra command-line file arguments against the
		// launch directory before loading the session can change it.
		type extraFile struct {
			name    []rune
			line    Posn
			hasline bool
		}
		var extras []extraFile
		for _, arg := range files {
			if !utf8.ValidString(arg) {
				s.warnBadName(arg)
				continue
			}
			s.protect(func() {
				name, line, hasline := s.resolveStartFile(arg)
				if isDir(string(name)) {
					s.dprint("?warning: can't open \"%s\": %s\n", s.tilde(string(name)), s.oserr(errIsDir))
					return
				}
				full := []rune(cleanname(string(s.fullname(slices.Clone(name)))))
				extras = append(extras, extraFile{name: full, line: line, hasline: hasline})
			})
		}
		if s.downloaded {
			// Wait for the terminal's startup handshake (Tversion,
			// Tfeatures, Tstartcmdfile) so s.cmd and s.termfeatures
			// are known before restoring the layout.
			s.deferUnlock = true
			for s.cmd == nil {
				if s.rcv() == 0 {
					return "eof"
				}
			}
		}
		s.seq++
		s.loadSession(startSess, startWarn, true)
		var existingJumps []fileJump
		for _, ex := range extras {
			rel := s.fixname(slices.Clone(ex.name))
			if f := s.lookfile(rel); f != nil {
				if ex.hasline && !f.isShell() {
					if f.unread {
						f.initline, f.hasinitline = ex.line, true
					} else {
						existingJumps = addJump(existingJumps, f, ex.line)
					}
				}
				continue
			}
			f := s.newfile()
			if ex.hasline {
				f.initline, f.hasinitline = ex.line, true
			}
			s.logsetname(f, rel)
		}
		if len(existingJumps) > 0 {
			s.update()
			s.seq++
			for _, j := range existingJumps {
				s.protect(func() {
					s.gotoline(j.f, j.line)
				})
			}
		}
		s.layoutsent = false
	} else {
		for _, arg := range files {
			if !utf8.ValidString(arg) {
				s.warnBadName(arg)
				continue
			}
			s.protect(func() {
				name, line, hasline := s.resolveStartFile(arg)
				if isDir(string(name)) {
					s.dprint("?warning: can't open \"%s\": %s\n", s.tilde(string(name)), s.oserr(errIsDir))
					return
				}
				s.genstr = name
				f := s.newfile()
				if s.startfile == nil {
					s.startfile = f
				}
				if hasline {
					f.initline, f.hasinitline = line, true
				}
				s.logsetname(f, s.genstr)
			})
		}
		if len(files) == 0 && !s.downloaded {
			s.newfile()
		}
		s.seq++
		if len(s.file) > 0 {
			s.current(s.file[0])
		}
	}
	// A session that saves nothing unless told to opens no saves either:
	// one started to edit a secret, by gpgedit say, should neither take the
	// files of other sessions nor throw their changes away when it ends.
	if s.savedir != "" && s.defaults.Rescue {
		if cfg.Restore {
			s.restoresaves()
		} else if cfg.NotifySaves {
			s.notifysaves()
		}
	}

	for {
		if s.protect(func() {
			s.cmdloop()
			s.trytoquit() // if we already q'ed, quitok will be TRUE
		}) {
			break
		}
	}
	return "0"
}

// protect runs body at the command-loop boundary (C's setjmp(mainloop)).  An
// error deep in body calls s.error -> s.hiccough, which rolls the command back
// in place and then panics mainloopJump to unwind here -- C's longjmp(mainloop,
// 1) returning nonzero into setjmp.  protect catches it and reports
// completed=false so the caller re-runs; it returns true if body completed
// normally.  samExit and other panics propagate to run's recover.
func (s *Sam) protect(body func()) (completed bool) {
	defer func() {
		switch r := recover().(type) {
		case nil:
			// body completed normally
		case mainloopJump:
			completed = false
		default:
			panic(r)
		}
	}()
	body()
	return true
}
