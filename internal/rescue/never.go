package rescue

// Files never to be saved, named by patterns in the configuration file: the
// files on an encrypted mount, say, whose text must not be copied out of it.

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/editorconfig/editorconfig-core-go/v2"
)

// CheckPattern reports what is wrong with p as a pattern of files never to be
// saved, if anything.  A pattern is a glob of the kind .editorconfig files use,
// matched against absolute names, so it starts with "/", with "~" for the home
// directory, or with "**".
func CheckPattern(p string) error {
	if !strings.HasPrefix(p, "/") && p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, "**") {
		return fmt.Errorf("%q does not start with /, ~/ or **", p)
	}
	if _, err := editorconfig.FnmatchCase(p, "/"); err != nil {
		return err
	}
	return nil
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
	names := []string{path}
	if real := realpath(path); real != path {
		names = append(names, real)
	}
	for _, p := range patterns {
		globs := []string{expand(p, home)}
		if lit, rest := literal(globs[0]); lit != "" {
			if real := realpath(lit); real != lit {
				globs = append(globs, real+rest)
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
	for {
		if ok, _ := editorconfig.FnmatchCase(glob, name); ok {
			return true
		}
		dir := filepath.Dir(name)
		if dir == name {
			return false
		}
		name = dir
	}
}
