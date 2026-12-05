package core

import (
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

// File name completion.  The terminal sends Tcomplete with a position in a
// file, its cursor, and the host answers with Hcomplete and the text to type
// there: as much more of the name that ends at the position as the names in
// its directory agree on, and a slash once that is the whole name of a
// directory.  The terminal types the text, so that it becomes part of what
// the user is typing.
//
// In the command window a name is read as commands read one: it starts after
// the last blank on its line that no backslash quotes, and the text typed is
// quoted in the same way.  In a file it is a run of the runes that namerune
// accepts.  A relative name is looked for in the directory of the file it is
// typed in, as open looks for it, and in the command window, or a file with
// no name, in the current directory.  A ~ at its start is the home directory.

// maxcomplete is the longest name, in runes, that is completed, the longest
// line it can be on in the command window, and the most bytes added to it.
const maxcomplete = 1024

// completion returns the text that completes the file name ending at p in f,
// or "" if there is nothing to add.  Nothing is added unless p is at the end
// of the name.
func (s *Sam) completion(f *File, p Posn) string {
	text := f.b.c
	if p < 0 || p > Posn(len(text)) {
		return ""
	}
	var word []rune
	if f == s.cmd {
		if p < Posn(len(text)) && text[p] != ' ' && text[p] != '\t' && text[p] != '\n' {
			return ""
		}
		bol := p
		for bol > 0 && text[bol-1] != '\n' {
			if p-bol >= maxcomplete {
				return ""
			}
			bol--
		}
		start := bol
		for i := bol; i < p; i++ {
			switch c := text[i]; {
			case c == '\\' && i+1 < p && quotedname(text[i+1]):
				i++
			case c == ' ' || c == '\t':
				start = i + 1
			}
		}
		word, _ = scanname(text[start:p], 0, func(rune) bool { return false })
	} else {
		if p < Posn(len(text)) && namerune(text[p]) {
			return ""
		}
		start := p
		for start > 0 && namerune(text[start-1]) {
			if p-start >= maxcomplete {
				return ""
			}
			start--
		}
		word = text[start:p]
	}
	for _, c := range word {
		if israw(c) {
			return "" // no name that is not UTF-8 is offered
		}
	}
	dir, base := path.Split(string(word))
	dir = expandname(dir, s.home())
	if !path.IsAbs(dir) && f != s.cmd && len(f.name) > 0 {
		dir = path.Join(path.Dir(string(f.name)), dir)
	}
	if dir == "" {
		dir = "."
	}
	add := completename(dir, base)
	if f == s.cmd {
		var b strings.Builder
		for _, c := range add {
			if quotedname(c) {
				b.WriteByte('\\')
			}
			b.WriteRune(c)
		}
		add = b.String()
	}
	if len(add) > maxcomplete {
		return "" // it would not fit in a message
	}
	return add
}

// namerune reports whether c can be part of a file name to be completed in
// a file's text.  These are the runes that the terminal's open takes a name
// to be made of, but for : and =, which more often join a name to what is
// before it, as in PATH=/bin:/usr/bin or --file=name, than appear in one.
func namerune(c rune) bool {
	return alnum(c) || strings.ContainsRune("_-./~+@%#?&,", c)
}

// completename returns what to add to base, the start of a name in
// directory dir, to give as much of the name as the names there that start
// with it agree on, with a slash after it if it is the whole name of a
// directory.  Names that start with a dot are left out unless base does too,
// as a shell leaves them out, and so are names that cannot be typed: those
// with a newline in them or that are not UTF-8.
func completename(dir, base string) string {
	ents, _ := os.ReadDir(dir) // what was read before an error is still of use
	var match []os.DirEntry
	for _, e := range ents {
		n := e.Name()
		if !strings.HasPrefix(n, base) || strings.HasPrefix(n, ".") && !strings.HasPrefix(base, ".") {
			continue
		}
		if !utf8.ValidString(n) || strings.ContainsRune(n, '\n') {
			continue
		}
		match = append(match, e)
	}
	if len(match) == 0 {
		return ""
	}
	common := match[0].Name()
	for _, e := range match[1:] {
		common = commonprefix(common, e.Name())
	}
	add := common[len(base):]
	if len(match) == 1 && isdir(dir, match[0]) {
		add += "/"
	}
	return add
}

// commonprefix returns the longest prefix of a, made of whole characters,
// that b starts with too.
func commonprefix(a, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	for i > 0 && i < len(a) && !utf8.RuneStart(a[i]) {
		i--
	}
	return a[:i]
}

// isdir reports whether e, an entry of dir, is a directory or a symbolic
// link to one.
func isdir(dir string, e os.DirEntry) bool {
	if e.Type()&os.ModeSymlink == 0 {
		return e.IsDir()
	}
	fi, err := os.Stat(path.Join(dir, e.Name()))
	return err == nil && fi.IsDir()
}
