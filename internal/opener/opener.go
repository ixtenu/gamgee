// Package opener decides what to do with a piece of text that the user asks to
// open, such as a file name in a compiler's message.  It stands in for Plan 9's
// plumber: text that names a text file is opened in the editor, and anything
// else is handed to the system's opener, as xdg-open would.
package opener

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ixtenu/gamgee/internal/core"
)

// An Action is what to do with a piece of text.
type Action struct {
	// Commands are sam commands that open a file in the editor and go to a
	// line in it.
	Commands []string
	// External, if Commands is empty, is a file name or URL for the
	// system's opener.
	External string
}

var urlRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]+:(//|[^/0-9])`)

// Resolve works out what text refers to.  A relative file name is taken to be
// relative to the directory of base, the name of the file the text was found
// in, or to the current directory if base is empty.
func Resolve(text, base string) (Action, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Action{}, errors.New("nothing to open")
	}
	if strings.ContainsAny(text, "\n\r") {
		return Action{}, errors.New("cannot open text that spans lines")
	}
	name, line := text, ""
	path := abs(name, base)
	fi, err := os.Stat(path)
	if err != nil {
		for i, ref := range core.SplitLine(text) {
			p := abs(ref.Name, base)
			f, e := os.Stat(p)
			if e == nil && !f.IsDir() {
				name, line, path, fi, err = ref.Name, strconv.Itoa(ref.Line), p, f, nil
				break
			}
			if i == 0 {
				name = ref.Name
			}
		}
	}
	if err != nil {
		for _, ref := range splitLinePrefix(text) {
			p := abs(ref.Name, base)
			f, e := os.Stat(p)
			if e == nil && !f.IsDir() {
				name, line, path, fi, err = ref.Name, strconv.Itoa(ref.Line), p, f, nil
				break
			}
		}
	}
	if err != nil {
		if urlRE.MatchString(text) {
			if trimmed := trimURL(text); urlRE.MatchString(trimmed) {
				return Action{External: trimmed}, nil
			}
			return Action{External: text}, nil
		}
		// Text picked out of prose may have brought punctuation with
		// it.
		if trimmed := strings.TrimRight(text, ".,;:)]}>\"'"); trimmed != text && trimmed != "" {
			return Resolve(trimmed, base)
		}
		return Action{}, fmt.Errorf("%s: no such file", name)
	}
	if fi.IsDir() || !fi.Mode().IsRegular() || !isText(path) {
		return Action{External: path}, nil
	}
	if !utf8.ValidString(path) {
		return Action{}, fmt.Errorf("%q: cannot open a file whose name is not valid UTF-8", path)
	}
	if strings.ContainsRune(path, '\n') {
		// A command ends at a newline, and no quoting gets past one.
		return Action{}, fmt.Errorf("%q: cannot open a file whose name contains a newline", path)
	}
	cmdPath := path
	if runtime.GOOS == "windows" {
		cmdPath = filepath.ToSlash(path)
	}
	a := Action{Commands: []string{"B " + core.QuoteName(cmdPath)}}
	if line != "" {
		a.Commands = append(a.Commands, line)
	}
	return a, nil
}

// trimURL strips trailing prose punctuation (.,;:"') and unbalanced closing
// delimiters ()]}>) from a URL while preserving balanced delimiters such as
// parentheses in Wikipedia links.
func trimURL(s string) string {
	for len(s) > 0 {
		last := s[len(s)-1]
		switch last {
		case '.', ',', ';', ':', '"', '\'':
			s = s[:len(s)-1]
		case ')', ']', '}', '>':
			var open byte
			switch last {
			case ')':
				open = '('
			case ']':
				open = '['
			case '}':
				open = '{'
			case '>':
				open = '<'
			}
			if strings.Count(s, string(last)) > strings.Count(s, string(open)) {
				s = s[:len(s)-1]
				continue
			}
			return s
		default:
			return s
		}
	}
	return s
}

// splitLinePrefix returns each file:line: prefix in s, where file is non-empty
// and does not end in / and line is a 31-bit non-negative decimal integer
// followed by a colon.  This handles grep and compiler output where line
// contents follow the colon with no space, as in README.md:14:27:to or
// README.md:456:4:##.
func splitLinePrefix(s string) []core.LineRef {
	var refs []core.LineRef
	for i := range len(s) {
		if s[i] != ':' || i == 0 || s[i-1] == '/' || (runtime.GOOS == "windows" && s[i-1] == '\\') {
			continue
		}
		j := i + 1
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j == i+1 || j >= len(s) || s[j] != ':' {
			continue
		}
		v, err := strconv.ParseUint(s[i+1:j], 10, 31)
		if err != nil {
			continue
		}
		refs = append(refs, core.LineRef{Name: s[:i], Line: int(v)})
	}
	return refs
}

// abs returns name as an absolute path.  A name that starts with ~ is in the
// home directory; base, a file's name as the editor shows it, may be too.
func abs(name, base string) string {
	name = core.ExpandName(name)
	base = core.ExpandName(base)
	if !filepath.IsAbs(name) && base != "" {
		if runtime.GOOS == "windows" {
			if filepath.VolumeName(name) == "" {
				if len(name) > 0 && os.IsPathSeparator(name[0]) {
					if vol := filepath.VolumeName(base); vol != "" {
						name = vol + name
					}
				} else {
					name = filepath.Join(filepath.Dir(base), name)
				}
			}
		} else {
			name = filepath.Join(filepath.Dir(base), name)
		}
	}
	if a, err := core.Abs(name); err == nil {
		return a
	}
	return name
}

// isText reports whether the file at path looks like text: its first few
// kilobytes are valid UTF-8 with no NUL bytes.
func isText(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 8192)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false
	}
	buf = buf[:n]
	if strings.IndexByte(string(buf), 0) >= 0 {
		return false
	}
	if n == cap(buf) {
		// The look may have stopped part of the way through a rune.
		for i := 1; i <= utf8.UTFMax && i <= len(buf); i++ {
			if tail := buf[len(buf)-i:]; utf8.RuneStart(tail[0]) {
				if !utf8.FullRune(tail) {
					buf = buf[:len(buf)-i]
				}
				break
			}
		}
	}
	return utf8.Valid(buf)
}

// Launch hands target, a file name or URL, to the system's opener and does not
// wait for it.  It returns an error if the opener cannot be started.  If the
// opener starts and then fails, as xdg-open does when no program is set up to
// open target, failed is called with the reason, on a goroutine of its own.
// That may be long after: some openers wait for the program they start to end.
func Launch(target string, failed func(error)) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %v", target, err)
	}
	go func() {
		if err := cmd.Wait(); err != nil && failed != nil {
			failed(fmt.Errorf("%s: %s failed (%v)", target, cmd.Args[0], err))
		}
	}()
	return nil
}
