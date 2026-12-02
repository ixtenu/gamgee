package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/editorconfig/editorconfig-core-go/v2"

	"github.com/ixtenu/gamgee/internal/proto"
)

// Options are the editing options in effect for one file.
//
// Each file's options are worked out in layers, later layers overriding
// earlier ones: built-in defaults, the configuration file, the command
// line, the file's .editorconfig, and finally whatever the o command has
// set for that file.
type Options struct {
	Tab    int  // width of a tab stop, in columns
	Expand bool // typing a tab inserts spaces up to the next tab stop
	Indent bool // a new line starts with the indentation of the one before
	Trim   bool // writing the file removes white space from the ends of its lines
	Reload bool // reload the file when it changes on disk and has no unsaved edits
}

// MaxTab is the widest tab stop that can be set.
const MaxTab = 32

var defaultOptions = Options{Tab: 8, Reload: true}

// String formats o in the syntax that ParseOptions accepts.
func (o Options) String() string {
	flag := func(on bool, name string) string {
		if on {
			return name
		}
		return "no" + name
	}
	return fmt.Sprintf("tab=%d %s %s %s %s", o.Tab,
		flag(o.Expand, "expand"), flag(o.Indent, "indent"), flag(o.Trim, "trim"), flag(o.Reload, "reload"))
}

// An OptionSet holds settings for some of the options. A nil field leaves
// that option as it was.
type OptionSet struct {
	Tab    *int  `toml:"tab"`
	Expand *bool `toml:"expand"`
	Indent *bool `toml:"indent"`
	Trim   *bool `toml:"trim"`
	Reload *bool `toml:"reload"`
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
	if over.Reload != nil {
		set.Reload = over.Reload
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
	if set.Reload != nil {
		o.Reload = *set.Reload
	}
}

// Validate reports whether every option that set sets has a legal value.
func (set OptionSet) Validate() error {
	if set.Tab != nil && (*set.Tab < 1 || *set.Tab > MaxTab) {
		return fmt.Errorf("tab=%d: tab width must be between 1 and %d", *set.Tab, MaxTab)
	}
	return nil
}

// ParseOptions parses a list of option settings separated by white space,
// as given to the o command and the -o flag: tab=N, and expand, indent,
// trim and reload, each of which may be prefixed with "no". On error, the
// returned error's text is the offending word.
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
		case "reload":
			set.Reload = &on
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
	o := s.defaults
	s.editorconfig(f).apply(&o)
	f.opts.apply(&o)
	return o
}

// editorconfig returns the options that .editorconfig files set for f.
// The lookup is repeated only when the file's absolute path changes.
func (s *Sam) editorconfig(f *File) OptionSet {
	if len(f.name) == 0 {
		return OptionSet{}
	}
	path := string(f.name)
	if !filepath.IsAbs(path) {
		wd, err := os.Getwd()
		if err != nil {
			return OptionSet{}
		}
		path = filepath.Join(wd, path)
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
	// There is one width here where EditorConfig has two. With soft tabs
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
	return set
}

// telloptions tells the terminal the options in effect for f, if the
// terminal has asked to be told, has the file, and has not heard them
// already.
func (s *Sam) telloptions(f *File) {
	if s.termfeatures&proto.FeatureOptions == 0 || !f.rasp.init {
		return
	}
	o := s.options(f)
	if f.toldopts != nil && *f.toldopts == o {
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
