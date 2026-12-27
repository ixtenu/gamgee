package core

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/editorconfig/editorconfig-core-go/v2"

	"github.com/ixtenu/gamgee/internal/proto"
	"github.com/ixtenu/gamgee/internal/rescue"
)

// Options are the editing options in effect for one file.
//
// Each file's options are worked out in layers, later layers overriding earlier
// ones: built-in defaults, the configuration file, the command line, what the
// file showed when it was read (its line endings and whether its size exceeded
// the rescue size limit), the file's .editorconfig, and finally whatever the o
// command has set for that file.
type Options struct {
	Tab     int  // width of a tab stop, in columns
	Expand  bool // tabs insert spaces, and backspace deletes leading spaces to a tab stop
	Indent  bool // a new line starts with the indentation of the one before
	Trim    bool // writing the file removes white space from the ends of its lines
	FinalNL bool // writing the file ends its last line with a newline if it has none
	Reload  bool // reload the file when it changes on disk and has no unsaved edits
	CRLF    bool // writing the file ends its lines in CR LF
	Rescue  bool // the file's unwritten changes are saved, as the editor goes and if it ends, to open again
}

// MaxTab is the widest tab stop that can be set.
const MaxTab = 32

// DefaultRescueMaxSize is the default maximum size, in bytes, of a file that
// has rescue enabled when opened (10 MiB).  Files larger than this default to
// norescue unless overridden with the o command.  Zero disables the limit.
const DefaultRescueMaxSize int64 = 10 << 20

var defaultOptions = Options{Tab: 8, Reload: true, Rescue: true}

// String formats o in the syntax that ParseOptions accepts.
func (o Options) String() string {
	flag := func(on bool, name string) string {
		if on {
			return name
		}
		return "no" + name
	}
	return fmt.Sprintf("tab=%d %s %s %s %s %s %s %s", o.Tab,
		flag(o.Expand, "expand"), flag(o.Indent, "indent"), flag(o.Trim, "trim"), flag(o.FinalNL, "finalnl"),
		flag(o.Reload, "reload"), flag(o.CRLF, "crlf"), flag(o.Rescue, "rescue"))
}

// An OptionSet holds settings for some of the options.  A nil field leaves that
// option as it was.
type OptionSet struct {
	Tab     *int  `toml:"tab"`
	Expand  *bool `toml:"expand"`
	Indent  *bool `toml:"indent"`
	Trim    *bool `toml:"trim"`
	FinalNL *bool `toml:"finalnl"`
	Reload  *bool `toml:"reload"`
	CRLF    *bool `toml:"crlf"`
	Rescue  *bool `toml:"rescue"`
}

// Merge copies the options that over sets into set.
func (set *OptionSet) Merge(over OptionSet) {
	if over.Tab != nil {
		set.Tab = over.Tab
	}
	if over.Expand != nil {
		set.Expand = over.Expand
	}
	if over.Indent != nil {
		set.Indent = over.Indent
	}
	if over.Trim != nil {
		set.Trim = over.Trim
	}
	if over.FinalNL != nil {
		set.FinalNL = over.FinalNL
	}
	if over.Reload != nil {
		set.Reload = over.Reload
	}
	if over.CRLF != nil {
		set.CRLF = over.CRLF
	}
	if over.Rescue != nil {
		set.Rescue = over.Rescue
	}
}

// apply overrides o with the options that set sets.
func (set OptionSet) apply(o *Options) {
	if set.Tab != nil {
		o.Tab = *set.Tab
	}
	if set.Expand != nil {
		o.Expand = *set.Expand
	}
	if set.Indent != nil {
		o.Indent = *set.Indent
	}
	if set.Trim != nil {
		o.Trim = *set.Trim
	}
	if set.FinalNL != nil {
		o.FinalNL = *set.FinalNL
	}
	if set.Reload != nil {
		o.Reload = *set.Reload
	}
	if set.CRLF != nil {
		o.CRLF = *set.CRLF
	}
	if set.Rescue != nil {
		o.Rescue = *set.Rescue
	}
}

// Validate reports whether every option that set sets has a legal value.
func (set OptionSet) Validate() error {
	if set.Tab != nil && (*set.Tab < 1 || *set.Tab > MaxTab) {
		return fmt.Errorf("tab=%d: tab width must be between 1 and %d", *set.Tab, MaxTab)
	}
	return nil
}

// ParseOptions parses a list of option settings separated by white space, as
// given to the o command and the -o flag: tab=N, and expand, indent, trim,
// finalnl, reload, crlf, and rescue, each of which may be prefixed with "no".
// On error, the returned error's text is the offending word.
func ParseOptions(text string) (OptionSet, error) {
	var set OptionSet
	for _, word := range strings.Fields(text) {
		if num, ok := strings.CutPrefix(word, "tab="); ok {
			n, err := strconv.Atoi(num)
			if err != nil || n < 1 || n > MaxTab {
				return OptionSet{}, optionError(word)
			}
			set.Tab = &n
			continue
		}
		name, off := strings.CutPrefix(word, "no")
		on := !off
		switch name {
		case "expand":
			set.Expand = &on
		case "indent":
			set.Indent = &on
		case "trim":
			set.Trim = &on
		case "finalnl":
			set.FinalNL = &on
		case "reload":
			set.Reload = &on
		case "crlf":
			set.CRLF = &on
		case "rescue":
			set.Rescue = &on
		default:
			return OptionSet{}, optionError(word)
		}
	}
	return set, nil
}

// An optionError is an option setting that could not be understood.
type optionError string

func (e optionError) Error() string { return string(e) }

// options returns the options in effect for f.
func (s *Sam) options(f *File) Options {
	return s.optionsnamed(f, f.name, f.found, f.opensize)
}

// optionsnamed returns the options that would be in effect for f if it had the
// given name, which decides the .editorconfig files that apply, its text had
// shown the options found when read, and it had the given byte size when
// opened.
func (s *Sam) optionsnamed(f *File, name []rune, found OptionSet, opensize int64) Options {
	o := s.defaults
	if s.oversized(opensize) {
		o.Rescue = false
	}
	found.apply(&o)
	s.editorconfig(f, name).apply(&o)
	f.opts.apply(&o)
	if o.Rescue && (s.stream || s.norescued(f, name) || s.unrescuable(name)) {
		o.Rescue = false // whatever o says
	}
	return o
}

// oversized reports whether a file of the given byte size exceeds the
// configured rescue size limit.
func (s *Sam) oversized(size int64) bool {
	return s.rescuemax > 0 && size > s.rescuemax
}

// warnoversized warns when opening a file of the given byte size disabled
// rescue because of the configured rescue size limit.  It stays silent when
// rescue would already be off (stream mode, session default, norescue pattern,
// non-UTF-8 cwd, or explicit o norescue) or remains on via o rescue.
func (s *Sam) warnoversized(f *File, name []rune, found OptionSet, size int64) {
	if !s.oversized(size) {
		return
	}
	if !s.optionsnamed(f, name, found, 0).Rescue || s.optionsnamed(f, name, found, size).Rescue {
		return
	}
	limit := formatSize(s.rescuemax)
	if len(name) == 0 {
		s.dprint("?warning: nameless file exceeds the %s rescue size limit; rescue disabled (use `o rescue' to enable)\n", limit)
		return
	}
	s.dprint("?warning: `%s' exceeds the %s rescue size limit; rescue disabled (use `o rescue' to enable)\n", s.tilde(string(name)), limit)
}

// formatSize formats a positive byte count using the largest exact IEC or SI
// unit (whole or to one decimal place), falling back to exact bytes.
func formatSize(n int64) string {
	units := []struct {
		size int64
		name string
	}{
		{1 << 40, "TiB"},
		{1_000_000_000_000, "TB"},
		{1 << 30, "GiB"},
		{1_000_000_000, "GB"},
		{1 << 20, "MiB"},
		{1_000_000, "MB"},
		{1 << 10, "KiB"},
		{1_000, "KB"},
	}
	for _, u := range units {
		if n < u.size {
			continue
		}
		q, r := n/u.size, n%u.size
		if r == 0 {
			return fmt.Sprintf("%d %s", q, u.name)
		}
		if (r*10)%u.size == 0 {
			return fmt.Sprintf("%d.%d %s", q, (r*10)/u.size, u.name)
		}
	}
	if n == 1 {
		return "1 byte"
	}
	return fmt.Sprintf("%d bytes", n)
}

// unrescuable reports whether a file with the given name cannot be saved for
// rescue because its full path cannot be represented in UTF-8: the name is
// relative and the working directory is not valid UTF-8 (or unknown).
func (s *Sam) unrescuable(name []rune) bool {
	return len(name) > 0 && !isAbsRunes(name) && len(s.curwd) == 0
}

// norescued reports whether the configuration file's norescue patterns name f
// if it has the given name, the name that a save would record.  The result is
// cached for that path and invalidated when f is read, checked on disk,
// queried by o, or saved for rescue, so retargeted symbolic links cannot bypass
// norescue.  A name that cannot be made absolute counts as named, since where
// the file is cannot be known.
func (s *Sam) norescued(f *File, name []rune) bool {
	if len(s.norescue) == 0 || len(name) == 0 {
		return false
	}
	path := cleanname(string(s.fullname(slices.Clone(name))))
	if path != f.nrpath {
		f.nrpath = path
		f.nr = !isAbsPath(path) || rescue.Excluded(s.norescue, s.home(), path)
	}
	return f.nr
}

// editorconfig returns the options that .editorconfig files set for f if it has
// the given name.  The lookup is repeated only when the absolute path changes.
func (s *Sam) editorconfig(f *File, name []rune) OptionSet {
	if f == s.cmd || f.isShell() || len(name) == 0 {
		return OptionSet{}
	}
	path := string(name)
	if !isAbsPath(path) {
		wd, err := Getwd()
		if err != nil {
			return OptionSet{}
		}
		path = filepath.Join(wd, path)
	} else {
		path = filepath.FromSlash(path)
	}
	if path != f.ecpath {
		f.ecpath = path
		f.ec = editorconfigOptions(path)
	}
	return f.ec
}

// editorconfigOptions reads the .editorconfig files that apply to path.
// Problems with those files are ignored: they are not the editor's to report.
func editorconfigOptions(path string) OptionSet {
	var set OptionSet
	def, _, err := editorconfig.GetDefinitionForFilenameGraceful(path)
	if err != nil || def == nil {
		return set
	}
	switch def.IndentStyle {
	case editorconfig.IndentStyleSpaces:
		on := true
		set.Expand = &on
	case editorconfig.IndentStyleTab:
		off := false
		set.Expand = &off
	}
	// There is one width here where EditorConfig has two.  With soft tabs
	// the indent size is what the Tab key should produce; with hard tabs
	// only the displayed width of a tab matters.
	size, _ := strconv.Atoi(def.IndentSize) // 0 if unset or "tab"
	tab := def.TabWidth
	if def.IndentStyle == editorconfig.IndentStyleSpaces && size > 0 || tab <= 0 {
		tab = size
	}
	if tab >= 1 && tab <= MaxTab {
		set.Tab = &tab
	}
	if def.TrimTrailingWhitespace != nil {
		trim := *def.TrimTrailingWhitespace
		set.Trim = &trim
	}
	// false leaves the end of the file as it is, as
	// trim_trailing_whitespace = false leaves white space: a final newline
	// is never taken away.
	if def.InsertFinalNewline != nil {
		nl := *def.InsertFinalNewline
		set.FinalNL = &nl
	}
	// Lines that end in CR alone are not provided for; "cr" is ignored.
	switch def.EndOfLine {
	case editorconfig.EndOfLineLf:
		off := false
		set.CRLF = &off
	case editorconfig.EndOfLineCrLf:
		on := true
		set.CRLF = &on
	}
	return set
}

// telloptions tells the terminal the options in effect for f, if the terminal
// has asked to be told, has the file, and has not heard them already.
func (s *Sam) telloptions(f *File) {
	if s.termfeatures&proto.FeatureOptions == 0 || !f.rasp.init {
		return
	}
	o := s.options(f)
	if f.isShell() {
		o.Expand = false
		o.Indent = false
	}
	if f.toldopts != nil && f.toldopts.Tab == o.Tab && f.toldopts.Expand == o.Expand && f.toldopts.Indent == o.Indent {
		return
	}
	f.toldopts = &o
	flags := 0
	if o.Expand {
		flags |= proto.OptionExpand
	}
	if o.Indent {
		flags |= proto.OptionIndent
	}
	s.outstart(Hoptions)
	s.outshort(f.tag)
	s.outshort(o.Tab)
	s.outshort(flags)
	s.outsend()
}
