package rescue

// Files never to be saved, named by patterns in the configuration file: the
// files on an encrypted mount, say, whose text must not be copied out of it.

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ixtenu/gamgee/internal/editorconfig"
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
	for _, p := range patterns {
		lit, rest, ok := splitPattern(p, home)
		if !ok {
			continue
		}
		matchers := []matcher{{prefix: lit, glob: rest}}
		if lit != "" {
			litOS := filepath.FromSlash(lit)
			if real := trimTrailingSlashes(normPath(realpath(litOS))); real != lit {
				matchers = append(matchers, matcher{prefix: real, glob: rest})
			}
		}
		for _, m := range matchers {
			for _, name := range names {
				if m.matchesOrIn(name) {
					return true
				}
			}
		}
	}
	return false
}

// matcher matches paths against a literal directory prefix (never interpreted
// as a glob, so metacharacters in $HOME or symlink targets stay literal) and an
// optional glob suffix starting with "/".
type matcher struct {
	prefix string
	glob   string
}

func isWindowsVolumeRoot(p string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	vol := filepath.ToSlash(filepath.VolumeName(filepath.FromSlash(p)))
	return vol != "" && len(p) == len(vol)+1 && p[len(vol)] == '/'
}

func trimTrailingSlashes(p string) string {
	for len(p) > 1 && strings.HasSuffix(p, "/") {
		if isWindowsVolumeRoot(p) {
			break
		}
		p = p[:len(p)-1]
	}
	return p
}

// splitPattern normalizes p, expands a leading ~ using home as a literal
// prefix, and separates any literal directory prefix from the first wildcard
// element.
func splitPattern(p, home string) (lit, glob string, ok bool) {
	p = trimTrailingSlashes(normPattern(p))
	if runtime.GOOS == "windows" {
		vol := filepath.ToSlash(filepath.VolumeName(filepath.FromSlash(p)))
		if vol != "" && p == vol {
			p += "/"
		}
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home == "" {
			return "", "", false
		}
		h := trimTrailingSlashes(normPath(filepath.Clean(home)))
		subLit, rest := literal(p[1:])
		if subLit == "" {
			return h, rest, true
		}
		return trimTrailingSlashes(strings.TrimSuffix(h, "/") + subLit), rest, true
	}
	lit, rest := literal(p)
	if lit != "" {
		lit = trimTrailingSlashes(lit)
	}
	return lit, rest, true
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
	// On Windows, keep the trailing slash on a drive or UNC share root
	// ("C:/" or "//server/share/") so realpath and matchesOrIn treat it as
	// a volume root.
	if runtime.GOOS == "windows" {
		vol := filepath.ToSlash(filepath.VolumeName(filepath.FromSlash(glob)))
		if vol != "" && j == len(vol) {
			return glob[:j+1], glob[j:]
		}
	}
	return glob[:j], glob[j:]
}

// realpath returns path with every symbolic link in it followed, including
// dangling symbolic links whose target does not yet exist.
func realpath(path string) string {
	orig := filepath.Clean(path)
	path = orig
	rest := ""
	for hops := 0; hops < 255; {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			return filepath.Join(real, rest)
		}
		if target, err := os.Readlink(path); err == nil && target != "" {
			hops++
			if !filepath.IsAbs(target) {
				dir := filepath.Dir(path)
				if realDir, err := filepath.EvalSymlinks(dir); err == nil {
					dir = realDir
				}
				if runtime.GOOS == "windows" && os.IsPathSeparator(target[0]) {
					target = filepath.VolumeName(dir) + target
				} else {
					target = filepath.Join(dir, target)
				}
			}
			path = filepath.Join(target, rest)
			rest = ""
			continue
		}
		dir := filepath.Dir(path)
		if dir == path {
			return filepath.Join(path, rest)
		}
		rest = filepath.Join(filepath.Base(path), rest)
		path = dir
	}
	return orig
}

// matchesOrIn reports whether m matches name or a directory above it.
func (m matcher) matchesOrIn(name string) bool {
	return m.matchesOrInFold(name, runtime.GOOS == "windows")
}

func (m matcher) matchesOrInFold(name string, fold bool) bool {
	prefix, glob := m.prefix, m.glob
	pfx := strings.TrimSuffix(prefix, "/")
	matchGlob := editorconfig.Match
	if fold {
		matchGlob = editorconfig.MatchFold
	}
	for {
		switch {
		case glob == "":
			if !fold {
				if name == prefix {
					return true
				}
			} else if strings.EqualFold(name, prefix) || (pfx != "" && strings.EqualFold(name, pfx)) {
				return true
			}
		case prefix == "":
			if matchGlob(glob, name) {
				return true
			}
		default:
			if rest, ok := trimPrefixDir(name, pfx, fold); ok {
				if matchGlob(glob, rest) {
					return true
				}
			}
		}
		dir := normPath(filepath.Dir(filepath.FromSlash(name)))
		if dir == name {
			return false
		}
		name = dir
	}
}

// trimPrefixDir reports whether name begins with pfx followed by '/', returning
// the suffix starting at that '/'.
func trimPrefixDir(name, pfx string, fold bool) (string, bool) {
	if !fold {
		if strings.HasPrefix(name, pfx+"/") {
			return name[len(pfx):], true
		}
		return "", false
	}
	ni, pi := 0, 0
	for pi < len(pfx) {
		if ni >= len(name) {
			return "", false
		}
		pr, pn := utf8.DecodeRuneInString(pfx[pi:])
		nr, nn := utf8.DecodeRuneInString(name[ni:])
		if pr != nr && !foldRuneEqual(pr, nr) {
			return "", false
		}
		pi += pn
		ni += nn
	}
	if ni < len(name) && name[ni] == '/' {
		return name[ni:], true
	}
	return "", false
}

func foldRuneEqual(a, b rune) bool {
	for f := unicode.SimpleFold(a); f != a; f = unicode.SimpleFold(f) {
		if f == b {
			return true
		}
	}
	return false
}
