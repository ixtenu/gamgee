// Gamgee is a variant of the sam text editor.
package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/pflag"

	"github.com/ixtenu/gamgee/internal/config"
	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/lineedit"
	"github.com/ixtenu/gamgee/internal/remote"
	"github.com/ixtenu/gamgee/internal/rescue"
	"github.com/ixtenu/gamgee/internal/session"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// usageOrder lists visible flags in the grouped order printed by --help.
var usageOrder = []string{
	"tui", "line-editor", "load",
	"stream", "script", "script-file", "no-print",
	"open", "wait", "quiet",
	"options", "autoindent",
	"config", "version", "help",
}

func writeUsage(w io.Writer, flags *pflag.FlagSet) {
	var list []*pflag.Flag
	seen := make(map[string]bool, len(usageOrder))
	for _, name := range usageOrder {
		if f := flags.Lookup(name); f != nil && !f.Hidden {
			list = append(list, f)
			seen[name] = true
		}
	}
	flags.VisitAll(func(f *pflag.Flag) {
		if !f.Hidden && !seen[f.Name] {
			list = append(list, f)
		}
	})

	type entry struct {
		spec, desc string
	}
	entries := make([]entry, 0, len(list))
	width := 0
	for _, f := range list {
		var spec string
		if f.Shorthand != "" {
			spec = fmt.Sprintf("  -%s, --%s", f.Shorthand, f.Name)
		} else {
			spec = fmt.Sprintf("      --%s", f.Name)
		}
		name, desc := pflag.UnquoteUsage(f)
		if name != "" {
			spec += " " + name
		}
		if len(spec) > width {
			width = len(spec)
		}
		entries = append(entries, entry{spec, desc})
	}

	fmt.Fprintf(w, "usage: gamgee [options] [file ...]\n\n")
	indent := width + 2
	pad := strings.Repeat(" ", indent)
	for _, e := range entries {
		gap := strings.Repeat(" ", indent-len(e.spec))
		lines := wrapText(e.desc, 80-indent)
		fmt.Fprintf(w, "%s%s%s\n", e.spec, gap, lines[0])
		for _, line := range lines[1:] {
			fmt.Fprintf(w, "%s%s\n", pad, line)
		}
	}
}

func wrapText(s string, max int) []string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	lines := []string{words[0]}
	for _, w := range words[1:] {
		last := lines[len(lines)-1]
		if len(last)+1+len(w) <= max {
			lines[len(lines)-1] = last + " " + w
		} else {
			lines = append(lines, w)
		}
	}
	return lines
}

// A uiConfig is what the graphical or text-mode interface needs to start.
type uiConfig struct {
	core          core.Config
	file          *config.Config
	reload        func() (*config.Config, []string, error)
	logInput      bool
	commands      []string   // sam commands to run once the host has started
	quietCommands bool       // run commands without echoing them in the command window
	windowSize    [2]float32 // optional initial window dimensions in dp
	stdin         io.Reader
	stdout        io.Writer
}

// startGUI, startTUI, and hasGUI are variables so that tests can stand in for
// them; the real startGUI does not return.
var (
	startGUI = rungui
	startTUI = runtui
	hasGUI   = defaultHasGUI
)

// saveIdle is how long the window's host waits, after a change, for the user to
// stop before saving the files with unwritten changes as it goes.
const saveIdle = 2 * time.Second

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var cfg core.Config
	flags := pflag.NewFlagSet("gamgee", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	cfg.RegisterFlags(flags)
	configPath := flags.StringP("config", "c", "", "read the configuration from `file` instead of the default location")
	tuiMode := flags.BoolP("tui", "t", false, "text-mode interface: edit in the terminal")
	proto := flags.BoolP("protocol", "R", false, "speak the terminal protocol on standard input and output")
	version := flags.BoolP("version", "V", false, "print the version and exit")
	help := flags.BoolP("help", "h", false, "print this help message and exit")
	logInput := flags.Bool("debug-input", false, "print the window system's input events")
	remoteOpen := flags.BoolP("open", "B", false, "open the files in a gamgee that is already running; a name may end in :line")
	waitOpen := flags.BoolP("wait", "E", false, "as -B, but wait until the editor has closed them, as $EDITOR must; with none running, start one")
	quietOpen := flags.BoolP("quiet", "q", false, "with -B or -E, do not echo the open commands in the command window")
	_ = flags.MarkHidden("protocol")
	_ = flags.MarkHidden("debug-input")
	if err := flags.Parse(args); err != nil {
		fmt.Fprintf(stderr, "gamgee: %v\nTry 'gamgee --help' for more information.\n", err)
		return 2
	}
	if *help {
		writeUsage(stdout, flags)
		return 0
	}
	cfg.Files = flags.Args()

	if *version {
		fmt.Fprintf(stdout, "gamgee %s\n", buildVersion())
		return 0
	}
	if cfg.NoPrint || len(cfg.Scripts) > 0 {
		cfg.Stream = true
	}
	if *quietOpen && !*remoteOpen && !*waitOpen {
		fmt.Fprintf(stderr, "gamgee: -q requires -B or -E\n")
		return 2
	}
	var startCommands []string
	var startQuiet bool
	if *remoteOpen || *waitOpen {
		if cfg.Line || *proto || cfg.Stream || cfg.Load != "" {
			fmt.Fprintf(stderr, "gamgee: -B and -E cannot be used with -d, -l, -R, or stream mode (-S, -e, -f, -n)\n")
			return 2
		}
		if *remoteOpen && *tuiMode {
			fmt.Fprintf(stderr, "gamgee: -B cannot be used with -t\n")
			return 2
		}
		cmds, names, err := fileCommands(cfg.Files)
		if err == nil {
			switch {
			case *waitOpen && *quietOpen:
				err = remote.SendWaitQuiet(cmds, names)
			case *waitOpen:
				err = remote.SendWait(cmds, names)
			case *quietOpen:
				err = remote.SendQuiet(cmds)
			default:
				err = remote.Send(cmds)
			}
		}
		if !*waitOpen || (!errors.Is(err, remote.ErrNoEditor) && !errors.Is(err, remote.ErrDeadlock)) {
			if err != nil {
				fmt.Fprintf(stderr, "gamgee: %v\n", err)
				return 1
			}
			return 0
		}
		// With no editor to wait for (or only one waiting on us), be
		// one: it opens the files as one already running would, and
		// ends when the user is done with it.
		cfg.Files, startCommands, startQuiet = nil, cmds, *quietOpen
	}
	modes := 0
	if cfg.Line {
		modes++
	}
	if *tuiMode {
		modes++
	}
	if *proto {
		modes++
	}
	if cfg.Stream {
		modes++
	}
	if modes > 1 {
		fmt.Fprintf(stderr, "gamgee: -d, -t, -R, and stream mode (-S, -e, -f, -n) are mutually exclusive\n")
		return 2
	}
	if cfg.Load != "" && (*proto || cfg.Stream) {
		fmt.Fprintf(stderr, "gamgee: -l cannot be used with -R or stream mode (-S, -e, -f, -n)\n")
		return 2
	}
	var windowSize [2]float32
	if cfg.Load != "" {
		sess, warnings, err := session.Read(cfg.Load)
		if err != nil {
			fmt.Fprintf(stderr, "gamgee: %v\n", err)
			return 2
		}
		cfg.Session = sess
		cfg.SessionWarnings = warnings
		if sess.Screen != nil && sess.Screen.DpWidth > 0 && sess.Screen.DpHeight > 0 {
			windowSize = [2]float32{float32(sess.Screen.DpWidth), float32(sess.Screen.DpHeight)}
		}
	}
	if cfg.Stream {
		if err := cfg.SetStreamArgs(flags.Args()); err != nil {
			fmt.Fprintf(stderr, "gamgee: %v\n", err)
			return 2
		}
	}
	file, cfgSrc, err := loadConfig(*configPath, &cfg)
	if err != nil {
		fmt.Fprintf(stderr, "gamgee: %v\n", err)
		return 2
	}
	cfg.ReloadConfig = func() (core.HostConfig, error) {
		f, warnings, err := cfgSrc.reload()
		if err != nil {
			return core.HostConfig{}, err
		}
		return hostConfig(f, warnings), nil
	}
	if !*proto && !cfg.Stream {
		// Unwritten changes are saved in gamgee's state directory, and
		// the window opens them again.  -R is sam's host for a sam
		// terminal, so it saves them in sam.save, as sam does.
		cfg.SaveDir, _ = rescue.Dir()
	}
	if !cfg.Line && !*proto && !cfg.Stream {
		cfg.Restore = true
		cfg.SaveIdle = saveIdle
		uc := uiConfig{
			core:          cfg,
			file:          file,
			reload:        cfgSrc.reload,
			logInput:      *logInput,
			commands:      startCommands,
			quietCommands: startQuiet,
			windowSize:    windowSize,
			stdin:         stdin,
			stdout:        stdout,
		}
		if *tuiMode || !hasGUI() {
			return startTUI(uc, stderr)
		}
		return startGUI(uc, stderr)
	}

	var finishLine func() os.Signal
	if cfg.Line {
		var cleanup func()
		stdin, cleanup, finishLine = setupInteractiveLine(&cfg, stdin, stdout, stderr)
		defer cleanup()
	}

	status := core.Run(cfg, stdin, stdout, stderr)
	var stopSig os.Signal
	if finishLine != nil {
		stopSig = finishLine()
	}
	if stopSig != nil {
		fmt.Fprintf(stderr, "gamgee: %v\n", stopSig)
		return 1
	}
	if status != "0" && status != "" {
		return 1
	}
	return 0
}

type lineReaderAdapter struct {
	ed *lineedit.Editor
}

func (a *lineReaderAdapter) ReadLine(history bool) (string, error) {
	line, err := a.ed.ReadLine(history)
	switch {
	case errors.Is(err, lineedit.ErrInterrupt):
		return "", core.ErrInterrupt
	case errors.Is(err, lineedit.ErrStopped):
		return "", core.ErrStopped
	default:
		return line, err
	}
}

func (a *lineReaderAdapter) SetIdle(fn func(timedOut bool) time.Duration) {
	a.ed.SetIdle(fn)
}

func (a *lineReaderAdapter) Close() error {
	return a.ed.Close()
}

// openLineEditor returns an interactive line editor when stdin is a terminal,
// TERM is not "dumb", and either stderr or stdout is a terminal to write
// editing updates to (preferring stderr so redirecting stdout does not capture
// editing echoes).
func openLineEditor(stdin io.Reader, stdout, stderr io.Writer) *lineReaderAdapter {
	if os.Getenv("TERM") == "dumb" {
		return nil
	}
	inFile, ok := stdin.(*os.File)
	if !ok || !lineedit.IsTerminal(inFile.Fd()) {
		return nil
	}
	var outFile *os.File
	if f, ok := stderr.(*os.File); ok && lineedit.IsTerminal(f.Fd()) {
		outFile = f
	} else if f, ok := stdout.(*os.File); ok && lineedit.IsTerminal(f.Fd()) {
		outFile = f
	}
	if outFile == nil {
		return nil
	}
	return &lineReaderAdapter{ed: lineedit.New(inFile, outFile)}
}

// configSource identifies the configuration file a session reads and reloads.
type configSource struct {
	path     string // absolute path if known; empty if the default location was unavailable
	explicit bool   // true if specified via -c/--config
}

// reload re-reads the configuration file for the C command.  If the default
// file does not exist, it returns built-in defaults; a missing -c/--config file
// or any parse or validation error is returned as an error.
func (s configSource) reload() (*config.Config, []string, error) {
	none := &config.Config{Keys: keys.Default()}
	path := s.path
	if path == "" && !s.explicit {
		var err error
		if path, err = config.Path(); err != nil {
			return none, nil, nil
		}
	}
	file, warnings, err := config.Load(path)
	if err != nil {
		if !s.explicit && errors.Is(err, fs.ErrNotExist) {
			return none, nil, nil
		}
		return nil, nil, err
	}
	return file, warnings, nil
}

func hostConfig(f *config.Config, warnings []string) core.HostConfig {
	return core.HostConfig{
		Shell:         f.Shell,
		WinShell:      f.Win.Shell,
		WinScrollback: f.Win.Scrollback,
		Options:       f.Options,
		NoRescue:      f.NoRescue,
		RescueMaxSize: f.RescueMaxSize,
		Warnings:      warnings,
	}
}

// loadConfig reads the configuration file, applies what it says about the host
// to cfg, and returns it along with the source for reloading.  With no path it
// reads the default file, which need not exist.  A default file that cannot be
// used does not stop the editor from starting; what it says about saving
// unwritten changes is still used, and if that cannot be read, nothing is
// saved.  Problems with the file go in cfg.Warnings, for the command window.
func loadConfig(path string, cfg *core.Config) (*config.Config, configSource, error) {
	none := &config.Config{Keys: keys.Default()}
	explicit := path != ""
	if !explicit {
		var err error
		if path, err = config.Path(); err != nil {
			return none, configSource{}, nil // no home directory, so no configuration
		}
	}
	// Resolve the path before the editor can cd elsewhere, so reloading
	// with C later always reads the same file.
	abs := path
	if a, err := filepath.Abs(path); err == nil {
		abs = a
	}
	src := configSource{path: abs, explicit: explicit}
	file, warnings, err := config.Load(path)
	if err != nil {
		if explicit {
			return nil, configSource{}, err
		}
		if errors.Is(err, fs.ErrNotExist) {
			return none, src, nil
		}
		// Not knowing which files must never be saved, save none.
		patterns, option, maxSize, known := config.Rescue(path)
		switch {
		case !known:
			off := false
			cfg.Options.Rescue = &off
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("%v; the file is not used", err),
				"as it may name files never to save, unwritten changes are not saved this session")
		case len(patterns) != 0 || option != nil || maxSize != nil:
			cfg.NoRescue, cfg.Options.Rescue, cfg.RescueMaxSize = patterns, option, maxSize
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("%v; only its rescue settings are used", err))
		default:
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("%v; the file is not used", err))
		}
		return none, src, nil
	}
	cfg.Warnings = append(cfg.Warnings, warnings...)
	cfg.Options = file.Options
	cfg.NoRescue = file.NoRescue
	cfg.RescueMaxSize = file.RescueMaxSize
	cfg.Shell = file.Shell
	cfg.WinShell = file.Win.Shell
	cfg.WinScrollback = file.Win.Scrollback
	return file, src, nil
}

// fileCommands returns the sam commands that have a running gamgee open the
// files named on the command line, and the files' absolute names.
func fileCommands(args []string) (cmds, names []string, err error) {
	if len(args) == 0 {
		return nil, nil, errors.New("no files to open")
	}
	for _, arg := range args {
		c, name, err := openCommands(arg)
		if err != nil {
			return nil, nil, err
		}
		cmds = append(cmds, c...)
		names = append(names, name)
	}
	return cmds, names, nil
}

// openCommands returns the sam commands that open a file named on the command
// line: an absolute path, since the other process has its own directory, and
// the line to go to if the name ends in one.  It returns the absolute path as
// well.
func openCommands(name string) (cmds []string, path string, err error) {
	if !utf8.ValidString(name) {
		return nil, "", fmt.Errorf("%q: cannot open a file whose name is not valid UTF-8", name)
	}
	line := ""
	isDir := false
	if fi, err := os.Stat(name); err == nil {
		isDir = fi.IsDir()
	} else if refs := core.SplitLine(name); len(refs) > 0 {
		// name:12 (or name:12:3) means line 12 of name, unless a file
		// has that very name.
		chosen := refs[0]
		for _, ref := range refs {
			if fi, err := os.Stat(ref.Name); err == nil && !fi.IsDir() {
				chosen = ref
				break
			}
		}
		if fi, err := os.Stat(chosen.Name); err != nil || !fi.IsDir() {
			name, line = chosen.Name, strconv.Itoa(chosen.Line)
		}
	}
	path, err = core.Abs(name)
	if err != nil {
		return nil, "", err
	}
	if !utf8.ValidString(path) {
		return nil, "", fmt.Errorf("%q: cannot open a file whose name is not valid UTF-8", path)
	}
	if strings.ContainsRune(path, '\n') {
		// A command ends at a newline, and no quoting gets past one.
		return nil, "", fmt.Errorf("%q: cannot open a file whose name contains a newline", path)
	}
	if isDir {
		return nil, "", fmt.Errorf("%s: is a directory", name)
	}
	cmdPath := path
	if runtime.GOOS == "windows" {
		cmdPath = filepath.ToSlash(path)
	}
	cmds = []string{"B " + core.QuoteName(cmdPath)}
	if line != "" {
		cmds = append(cmds, line)
	}
	return cmds, path, nil
}

func buildVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
