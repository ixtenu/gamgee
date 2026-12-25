package rescue

// Files never to be saved, named by patterns in the configuration file: the
// files on an encrypted mount, say, whose text must not be copied out of it.

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/editorconfig/editorconfig-core-go/v2"
)

// CheckPattern reports what is wrong with p as a pattern of files never to be
// saved, if anything.  A pattern is a glob of the kind .editorconfig files use,
// matched against absolute names, so it starts with "/", with "~" for the home
// directory, or with "**" (and on Windows, a drive letter such as "C:/").
func CheckPattern(p string) error {
	norm := normPattern(p)
	if !strings.HasPrefix(norm, "/") && norm != "~" && !strings.HasPrefix(norm, "~/") &&
		!strings.HasPrefix(norm, "**") && !(runtime.GOOS == "windows" && isWindowsAbsPattern(norm)) {
		if runtime.GOOS == "windows" {
			return fmt.Errorf("%q does not start with /, ~/, **, or a drive letter", p)
		}
		return fmt.Errorf("%q does not start with /, ~/ or **", p)
	}
	if _, err := editorconfig.FnmatchCase(norm, "/"); err != nil {
		return err
	}
	return nil
}

func isWindowsAbsPattern(p string) bool {
	return len(p) >= 2 && isDriveLetter(p[0]) && p[1] == ':' && (len(p) == 2 || p[2] == '/')
}

func normPattern(p string) string {
	if runtime.GOOS == "windows" {
		return strings.ReplaceAll(p, `\`, "/")
	}
	return p
}

func normPath(p string) string {
	if runtime.GOOS == "windows" {
		return filepath.ToSlash(p)
	}
	return p
}

// Excluded reports whether one of patterns, each of which CheckPattern accepts,
// matches path, which is absolute, or a directory above it, so that a pattern
// naming a directory covers everything in it.  A leading ~ in a pattern stands
// for home.
//
// Symbolic links are followed both in path and in the part of a pattern before
// its first wildcard, and either way of writing each matches, so that a link to
// a directory, or a home directory that is itself a link, does not let a file
// escape a pattern.
func Excluded(patterns []string, home, path string) bool {
	path = filepath.Clean(path)
	names := []string{normPath(path)}
	if real := realpath(path); real != path {
		names = append(names, normPath(real))
	}
	home = normPath(home)
	for _, p := range patterns {
		globs := []string{expand(normPattern(p), home)}
		if lit, rest := literal(globs[0]); lit != "" {
			litOS := filepath.FromSlash(lit)
			if real := realpath(litOS); normPath(real) != lit {
				globs = append(globs, strings.TrimSuffix(normPath(real), "/")+rest)
			}
		}
		for _, g := range globs {
			for _, name := range names {
				if matchesOrIn(g, name) {
					return true
				}
			}
		}
	}
	return false
}

// expand replaces a leading ~ in p with home.
func expand(p, home string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return strings.TrimSuffix(home, "/") + p[1:]
	}
	return p
}

// literal splits glob before the first element of its path that has a wildcard
// in it.  The first part is "" if there is nothing before it.
func literal(glob string) (lit, rest string) {
	i := strings.IndexAny(glob, `*?[{\`)
	if i < 0 {
		return glob, ""
	}
	j := strings.LastIndexByte(glob[:i], '/')
	if j <= 0 {
		return "", glob
	}
	// On Windows, keep the trailing slash on a drive root ("C:/") so
	// realpath does not treat "C:" as drive-relative.
	if runtime.GOOS == "windows" && j == 2 && isDriveLetter(glob[0]) && glob[1] == ':' {
		return glob[:3], glob[2:]
	}
	return glob[:j], glob[j:]
}

// realpath returns path with every symbolic link in it followed, as far as the
// path exists.
func realpath(path string) string {
	rest := ""
	for {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			return filepath.Join(real, rest)
		}
		dir := filepath.Dir(path)
		if dir == path {
			return filepath.Join(path, rest)
		}
		rest = filepath.Join(filepath.Base(path), rest)
		path = dir
	}
}

// matchesOrIn reports whether glob matches name or a directory above it.
func matchesOrIn(glob, name string) bool {
	g := glob
	if runtime.GOOS == "windows" {
		g = strings.ToLower(g)
	}
	for {
		n := name
		if runtime.GOOS == "windows" {
			n = strings.ToLower(n)
		}
		if ok, _ := editorconfig.FnmatchCase(g, n); ok {
			return true
		}
		dir := normPath(filepath.Dir(filepath.FromSlash(name)))
		if dir == name {
			return false
		}
		name = dir
	}
}
