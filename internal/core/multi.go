package core

import (
	"path"
	"slices"
	"strings"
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
	if s.downloaded {
		s.outTs(Hdelname, f.tag)
	}
	s.file = slices.Delete(s.file, w, w+1)
	s.fileclose(f)
}

func (s *Sam) fullname(name []rune) []rune {
	if len(name) > 0 && name[0] != '/' {
		name = s.insertString(name, s.curwd, 0)
	}
	return name
}

func (s *Sam) fixname(name []rune) []rune {
	name = s.fullname(name)
	str := string(name)
	if len(str) > 0 {
		str = cleanname(str)
	}
	name = []rune(str)

	if runesHasPrefix(name, s.curwd) {
		name = slices.Delete(name, 0, len(s.curwd))
	}
	return name
}

// cleanname is plan9's cleanname; path.Clean matches it for the paths sam sees.
func cleanname(p string) string {
	return path.Clean(p)
}

// ExpandName returns name as a command that takes file names reads it: a ~ that
// begins it, alone or before a slash, stands for the user's home directory, as
// in a shell.  ~user is left as it is.
func ExpandName(name string) string {
	return expandname(name, homedir())
}

func expandname(name, home string) string {
	if name == "~" || strings.HasPrefix(name, "~/") {
		return path.Join(home, name[1:])
	}
	return name
}

// expandS is ExpandName for a name that a command was given, typed or printed
// by the shell command of B <.  A file's own name is never expanded: it is a
// path, in which a ~ is a directory of that name.
func (s *Sam) expandS(name []rune) []rune {
	if len(name) == 0 || name[0] != '~' {
		return name
	}
	return []rune(expandname(string(name), s.home()))
}

// tildename returns a file's name as it is shown, a path that is in home with ~
// in place of home.  A relative path whose first directory is called ~ is shown
// with ./ before it, so that every name shown names its file when it is given
// back to a command.
func tildename(name, home string) string {
	if name == "~" || strings.HasPrefix(name, "~/") {
		return "./" + name
	}
	home = path.Clean(home)
	if home == "/" || !path.IsAbs(home) {
		return name
	}
	if rest, ok := strings.CutPrefix(name, home); ok && (rest == "" || rest[0] == '/') {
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
	name := s.tildeS(f.name)
	var i int
	if f == s.cmd {
		i = 0
	} else {
		for i = 0; i < len(s.file); i++ {
			cmp := runesCompare(name, s.tildeS(s.file[i].name))
			if cmp == 0 && !dupwarned {
				dupwarned = true
				s.warn_S(Wdupname, name)
			} else if cmp < 0 && (i > 0 || s.cmd == nil) {
				break
			}
		}
	}
	s.file = slices.Insert(s.file, i, f)
	if s.downloaded {
		s.outTsS(Hmovname, f.tag, name)
		s.telloptions(f) // a new name may fall under a different .editorconfig
	}
}

func (s *Sam) state(f *File, cleandirty int) {
	if f == s.cmd {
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
		if runesCompare(f.name, str) == 0 {
			return f
		}
	}
	return nil
}
