package core

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestCompletename(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"alpha.txt", "alphabet.txt", "beta", "café", "cafë", ".profile",
		"new\nline", "bad\xffname",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o666); err != nil {
			if name == "bad\xffname" && errors.Is(err, syscall.EILSEQ) {
				continue
			}
			t.Fatal(err)
		}
	}
	for _, name := range []string{"src", ".config"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("src", filepath.Join(dir, "srclink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nowhere", filepath.Join(dir, "dangling")); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		base, want string
	}{
		{"alp", "ha"},        // two names agree on this much
		{"alpha", ""},        // and no further
		{"alphab", "et.txt"}, // one name
		{"alpha.txt", ""},    // already whole
		{"be", "ta"},         // a file has nothing after it
		{"s", "rc"},          // a directory and a link to it
		{"srcl", "ink/"},     // a link to a directory is a directory
		{"srclink", "/"},     // whole, it still gets its slash
		{"d", "angling"},     // a link to nothing is a file
		{"caf", ""},          // é and ë share a first byte, but not a character
		{"", ""},             // every name without a dot at the start
		{".", ""},            // every name with one: .config and .profile
		{".c", "onfig/"},     //
		{"n", ""},            // a name with a newline cannot be typed
		{"b", "eta"},         // nor can one that is not UTF-8
		{"x", ""},            // nothing matches
		{"ALP", ""},          // case counts
		{"alp*", ""},         // not a pattern
	}
	for _, tt := range tests {
		if got := completename(dir, tt.base); got != tt.want {
			t.Errorf("completename(%q) = %q, want %q", tt.base, got, tt.want)
		}
	}
	if got := completename(filepath.Join(dir, "missing"), "a"); got != "" {
		t.Errorf("completename in a missing directory = %q, want nothing", got)
	}
}

func TestCommonprefix(t *testing.T) {
	tests := []struct{ a, b, want string }{
		{"", "", ""},
		{"abc", "abd", "ab"},
		{"abc", "abc", "abc"},
		{"ab", "abc", "ab"},
		{"abc", "ab", "ab"},
		{"café", "cafë", "caf"},
		{"日本", "日曜", "日"},
		{"日本", "旧", ""},
	}
	for _, tt := range tests {
		if got := commonprefix(tt.a, tt.b); got != tt.want {
			t.Errorf("commonprefix(%q, %q) = %q, want %q", tt.a, tt.b, got, tt.want)
		}
	}
}
