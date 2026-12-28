// Package editorconfig reads .editorconfig files and matches EditorConfig glob
// patterns without compiling regular expressions or expanding numeric ranges.
package editorconfig

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Definition holds the resolved EditorConfig properties that Gamgee uses.
type Definition struct {
	IndentStyle            string // "space", "tab", or ""
	IndentSize             string // positive integer string, "tab", or ""
	TabWidth               int    // positive integer, or 0 if unset
	EndOfLine              string // "lf", "crlf", "cr", or ""
	TrimTrailingWhitespace *bool
	InsertFinalNewline     *bool
}

type prop struct {
	key string
	val string
}

type section struct {
	pattern string
	props   []prop
}

type ecFile struct {
	dir      string
	root     bool
	sections []section
}

// Lookup reads the .editorconfig files that apply to path, climbing parent
// directories up to root = true or the filesystem root, and returns the merged
// properties.  Unreadable files and malformed lines are skipped.
func Lookup(path string) Definition {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Definition{}
	}
	abs = filepath.Clean(abs)

	var files []ecFile
	dir := filepath.Dir(abs)
	for {
		data, err := os.ReadFile(filepath.Join(dir, ".editorconfig"))
		if err == nil {
			f := parseFile(dir, data)
			files = append(files, f)
			if f.root {
				break
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	// Merge properties from outermost (closest to root) to innermost, and
	// within each file from top to bottom.
	props := make(map[string]string)
	for i := len(files) - 1; i >= 0; i-- {
		f := files[i]
		rel, err := filepath.Rel(f.dir, abs)
		if err != nil {
			continue
		}
		relSlash := filepath.ToSlash(rel)
		for _, sec := range f.sections {
			if !matchSection(sec.pattern, relSlash) {
				continue
			}
			for _, p := range sec.props {
				if p.val == "unset" {
					delete(props, p.key)
				} else {
					props[p.key] = p.val
				}
			}
		}
	}
	return resolveDefinition(props)
}

func parseFile(dir string, data []byte) ecFile {
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	f := ecFile{dir: dir}
	inSection := false

	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.Trim(line, " \t")
		if trimmed == "" || trimmed[0] == '#' || trimmed[0] == ';' {
			continue
		}
		if trimmed[0] == '[' && trimmed[len(trimmed)-1] == ']' {
			pat := trimmed[1 : len(trimmed)-1]
			inSection = true
			if len(pat) > maxPatternBytes {
				// An oversized header still ends the previous
				// section so its properties are not attributed
				// to that section.
				f.sections = append(f.sections, section{pattern: ""})
				continue
			}
			f.sections = append(f.sections, section{pattern: pat})
			continue
		}
		key, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.Trim(key, " \t"))
		val = strings.Trim(val, " \t")
		if key == "" {
			continue
		}
		if !inSection {
			if key == "root" {
				if strings.EqualFold(val, "true") {
					f.root = true
				} else if strings.EqualFold(val, "false") {
					f.root = false
				}
			}
			continue
		}
		if !isKnownKey(key) {
			continue
		}
		cur := &f.sections[len(f.sections)-1]
		if cur.pattern == "" {
			continue
		}
		cur.props = append(cur.props, prop{key: key, val: strings.ToLower(val)})
	}
	return f
}

func isKnownKey(k string) bool {
	switch k {
	case "indent_style", "indent_size", "tab_width", "end_of_line",
		"trim_trailing_whitespace", "insert_final_newline":
		return true
	}
	return false
}

// matchSection matches an .editorconfig section pattern against rel, which is
// slash-separated and relative to the directory containing the .editorconfig
// file (without a leading slash).
func matchSection(sec, rel string) bool {
	if sec == "" || len(sec) > maxPatternBytes {
		return false
	}
	if !strings.ContainsRune(sec, '/') {
		p := compileGlob("**/" + sec)
		return p.match(rel, false)
	}
	if sec[0] == '/' {
		sec = sec[1:]
	}
	p := compileGlob(sec)
	return p.match(rel, false)
}

func resolveDefinition(props map[string]string) Definition {
	var def Definition

	switch props["indent_style"] {
	case "space", "tab":
		def.IndentStyle = props["indent_style"]
	}

	if v, ok := props["indent_size"]; ok {
		if v == "tab" {
			def.IndentSize = "tab"
		} else if n, err := strconv.Atoi(v); err == nil && n > 0 {
			def.IndentSize = strconv.Itoa(n)
		}
	} else if def.IndentStyle == "tab" {
		def.IndentSize = "tab"
	}

	if v, ok := props["tab_width"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			def.TabWidth = n
		}
	} else if def.IndentSize != "" && def.IndentSize != "tab" {
		if n, err := strconv.Atoi(def.IndentSize); err == nil && n > 0 {
			def.TabWidth = n
		}
	}

	switch props["end_of_line"] {
	case "lf", "crlf", "cr":
		def.EndOfLine = props["end_of_line"]
	}

	if b, ok := parseBool(props["trim_trailing_whitespace"]); ok {
		def.TrimTrailingWhitespace = &b
	}
	if b, ok := parseBool(props["insert_final_newline"]); ok {
		def.InsertFinalNewline = &b
	}
	return def
}

func parseBool(s string) (bool, bool) {
	switch s {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}
