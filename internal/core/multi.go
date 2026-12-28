package core

import (
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

func (s *Sam) newfile() *File {
	f := s.fileopen()
	s.file = slices.Insert(s.file, 0, f)
	f.tag = s.tag
	s.tag++
	if s.downloaded {
		s.outTs(Hnewname, f.tag)
	}
	// already sorted; file name is ""
	return f
}

func (s *Sam) whichmenu(f *File) int {
	for i, g := range s.file {
		if g == f {
			return i
		}
	}
	// untested
	return -1
}

func (s *Sam) delfile(f *File) {
	w := s.whichmenu(f)
	if w < 0 { // e.g. x/./D
		// untested
		return
	}
	if f.isShell() {
		s.closeShell(f)
	}
	if s.downloaded {
		s.outTs(Hdelname, f.tag)
	}
	s.jumpDropFile(f)
	s.file = slices.Delete(s.file, w, w+1)
	s.fileclose(f)
}

func (s *Sam) fullname(name []rune) []rune {
	if len(name) == 0 || isAbsRunes(name) {
		return name
	}
	if isRootRelRunes(name) {
		if pre := drivePrefix(s.curwd); len(pre) > 0 {
			return s.insertString(name, pre, 0)
		}
		return name
	}
	if isDriveRelRunes(name) {
		return s.resolveDriveRel(name)
	}
	return s.insertString(name, s.curwd, 0)
}

func (s *Sam) fixname(name []rune) []rune {
	name = s.fullname(name)
	str := string(name)
	if len(str) > 0 {
		str = cleanname(str)
	}
	name = []rune(str)

	if len(s.curwd) > 0 && len(name) > len(s.curwd) && runesPathHasPrefix(name, s.curwd) {
		name = slices.Delete(name, 0, len(s.curwd))
	}
	return name
}

// ExpandName returns name as a command that takes file names reads it: a ~ that
// begins it, alone or before a slash, stands for the user's home directory, as
// in a shell.  ~user is left as it is.
func ExpandName(name string) string {
	return expandname(name, homedir())
}

func expandname(name, home string) string {
	if isTildeRel(name) {
		return joinTildeHome(home, name[1:])
	}
	return name
}

// expandS is ExpandName for a name that a command was given, typed or printed
// by the shell command of B <.  A file's own name is never expanded: it is a
// path, in which a ~ is a directory of that name.  If ~ expands against a home
// directory whose name is not valid UTF-8, ok is false.
func (s *Sam) expandS(name []rune) ([]rune, bool) {
	if len(name) == 0 || name[0] != '~' {
		return name, true
	}
	exp := expandname(string(name), s.home())
	if !utf8.ValidString(exp) {
		return nil, false
	}
	return []rune(exp), true
}

// tildename returns a file's name as it is shown, a path that is in home with ~
// in place of home.  A relative path whose first directory is called ~ is shown
// with ./ before it, so that every name shown names its file when it is given
// back to a command.
func tildename(name, home string) string {
	if isTildeRel(name) {
		return "./" + name
	}
	home = cleanname(home)
	if home == "" || isRootPath(home) || !isAbsPath(home) {
		return name
	}
	if rest, ok := cutPathPrefix(name, home); ok && (rest == "" || rest[0] == '/') {
		return "~" + rest
	}
	return name
}

// tilde returns name as it is shown: see tildename.
func (s *Sam) tilde(name string) string {
	return tildename(name, s.home())
}

// tildeS is tilde for a name in runes.
func (s *Sam) tildeS(name []rune) []rune {
	return []rune(s.tilde(string(name)))
}

func (s *Sam) sortname(f *File) {
	w := s.whichmenu(f)
	dupwarned := false
	s.file = slices.Delete(s.file, w, w+1)
	// The files are in the order of their names as shown, as they are in
	// the terminal's menu.
	name := f.name
	if !f.isShell() {
		name = s.tildeS(f.name)
	}
	var i int
	if f == s.cmd {
		i = 0
	} else if f.isShell() {
		if !f.shell.placed {
			f.shell.placed = true
			i = 0
			if s.cmd != nil {
				i = 1
			}
			for i < len(s.file) && s.file[i].isShell() {
				i++
			}
		} else {
			i = min(w, len(s.file))
		}
	} else {
		i = 0
		if s.cmd != nil {
			i = 1
		}
		for i < len(s.file) && s.file[i].isShell() {
			i++
		}
		for ; i < len(s.file); i++ {
			cmp := runesCompare(name, s.tildeS(s.file[i].name))
			if cmp == 0 && !dupwarned {
				dupwarned = true
				s.warn_S(Wdupname, name)
			} else if cmp < 0 {
				break
			}
		}
	}
	s.file = slices.Insert(s.file, i, f)
	if s.downloaded {
		wire := truncRunes(name, DATASIZE-2)
		// Hmovname (3+2+bytes) plus Hoptions (3+6) must fit in outdata.
		if s.outbuffered && s.outmsg+len(string(wire))+14 >= len(s.outdata) {
			s.raspflush(f)
		}
		s.outTsS(Hmovname, f.tag, wire)
		s.telloptions(f) // a new name may fall under a different .editorconfig
	}
}

func (s *Sam) state(f *File, cleandirty int) {
	if f == s.cmd || f.isShell() {
		return
	}
	f.unread = false
	if s.downloaded && s.whichmenu(f) >= 0 { // else flist or menu
		if f.mod && cleandirty != Dirty {
			s.outTs(Hclean, f.tag)
		} else if !f.mod && cleandirty == Dirty {
			s.outTs(Hdirty, f.tag)
		}
	}
	if cleandirty == Clean {
		f.mod = false
	} else {
		f.mod = true
	}
}

func (s *Sam) lookfile(str []rune) *File {
	for _, f := range s.file {
		if f == s.cmd || f.isShell() {
			continue
		}
		if runesPathEqual(f.name, str) {
			return f
		}
	}
	return nil
}

// lookfileFuzzy searches the file menu (skipping the command window and
// nameless files) for the first regular file (when shells is false) or shell
// window (when shells is true) whose displayed name matches query.  When
// baseOnly is true, query must match the displayed name's basename; otherwise,
// query must appear in it as a substring.
func (s *Sam) lookfileFuzzy(query string, baseOnly, shells bool) *File {
	if query == "" {
		return nil
	}
	for _, f := range s.file {
		if f == s.cmd || len(f.name) == 0 || f.isShell() != shells {
			continue
		}
		disp := s.tilde(string(f.name))
		if baseOnly {
			if pathEqual(path.Base(disp), query) {
				return f
			}
		} else {
			if pathContains(disp, query) {
				return f
			}
		}
	}
	return nil
}

// A LineRef is a file name and line number split from a reference such as
// foo.go:12 or foo.go:12:3.
type LineRef struct {
	Name string
	Line int
}

// SplitLine splits a trailing line reference (:line, :line:, :line:col, or
// :line:col:, as compilers and grep print them) from s.  Any column number is
// discarded.  When s ends in two numbers (such as name:12:5), SplitLine
// returns both interpretations: first (name, 12) as line and column, then
// (name:12, 5) in case the file's own name ends in :12.  It returns nil if s
// does not end in a line reference.
func SplitLine(s string) []LineRef {
	base, n, ok := splitNumSuffix(strings.TrimSuffix(s, ":"))
	if !ok {
		return nil
	}
	if base2, n2, ok2 := splitNumSuffix(base); ok2 {
		return []LineRef{{Name: base2, Line: n2}, {Name: base, Line: n}}
	}
	return []LineRef{{Name: base, Line: n}}
}

// splitNumSuffix splits a trailing ":digits" from s when the basename before
// the colon is non-empty and the digits fit in a 31-bit non-negative integer.
func splitNumSuffix(s string) (base string, n int, ok bool) {
	i := strings.LastIndexByte(s, ':')
	if i <= 0 || invalidLineColon(s, i) || i == len(s)-1 {
		return "", 0, false
	}
	digits := s[i+1:]
	for j := range len(digits) {
		if digits[j] < '0' || digits[j] > '9' {
			return "", 0, false
		}
	}
	v, err := strconv.ParseUint(digits, 10, 31)
	if err != nil {
		return "", 0, false
	}
	return s[:i], int(v), true
}

func fileExists(name string) bool {
	if name == "" {
		return false
	}
	_, err := os.Stat(name)
	return err == nil
}

func nonDirExists(name string) bool {
	if name == "" {
		return false
	}
	fi, err := os.Stat(name)
	return err == nil && !fi.IsDir()
}

func isDir(name string) bool {
	if name == "" {
		return false
	}
	fi, err := os.Stat(name)
	return err == nil && fi.IsDir()
}
