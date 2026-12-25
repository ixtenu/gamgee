package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"testing"
)

func TestCompletename(t *testing.T) {
	dir := t.TempDir()
	names := []string{"alpha.txt", "alphabet.txt", "beta", "café", "cafë", ".profile"}
	if runtime.GOOS != "windows" {
		names = append(names, "new\nline", "bad\xffname")
	}
	for _, name := range names {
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
	hasSymlinks := true
	if err := os.Symlink("src", filepath.Join(dir, "srclink")); err != nil {
		if runtime.GOOS == "windows" {
			hasSymlinks = false
		} else {
			t.Fatal(err)
		}
	}
	if hasSymlinks {
		if err := os.Symlink("nowhere", filepath.Join(dir, "dangling")); err != nil {
			t.Fatal(err)
		}
	}
	allCands := []string{"alpha.txt", "alphabet.txt", "beta", "café", "cafë", "src/"}
	if hasSymlinks {
		allCands = []string{"alpha.txt", "alphabet.txt", "beta", "café", "cafë", "dangling", "src/", "srclink/"}
	}
	alpUpperWant := ""
	if runtime.GOOS == "windows" {
		alpUpperWant = "ha"
	}
	tests := []struct {
		base      string
		want      string
		wantCands []string
	}{
		{"alp", "ha", nil}, // two names agree on this much
		{"alpha", "", []string{"alpha.txt", "alphabet.txt"}}, // and no further
		{"alphab", "et.txt", nil},                            // one name
		{"alpha.txt", "", nil},                               // already whole
		{"be", "ta", nil},                                    // a file has nothing after it
		{"caf", "", []string{"café", "cafë"}},                // é and ë share a first byte, but not a character
		{"", "", allCands},
		{".", "", []string{".config/", ".profile"}}, // every name with a leading dot
		{".c", "onfig/", nil},
		{"n", "", nil},    // a name with a newline cannot be typed
		{"b", "eta", nil}, // nor can one that is not UTF-8
		{"x", "", nil},    // nothing matches
		{"ALP", alpUpperWant, nil},
		{"alp*", "", nil}, // not a pattern
	}
	if hasSymlinks {
		tests = append(tests,
			struct {
				base      string
				want      string
				wantCands []string
			}{"s", "rc", nil}, // a directory and a link to it
			struct {
				base      string
				want      string
				wantCands []string
			}{"src", "", []string{"src/", "srclink/"}}, // directory and symlink to directory
			struct {
				base      string
				want      string
				wantCands []string
			}{"srcl", "ink/", nil}, // a link to a directory is a directory
			struct {
				base      string
				want      string
				wantCands []string
			}{"srclink", "/", nil}, // whole, it still gets its slash
			struct {
				base      string
				want      string
				wantCands []string
			}{"d", "angling", nil}, // a link to nothing is a file
		)
	} else {
		tests = append(tests,
			struct {
				base      string
				want      string
				wantCands []string
			}{"s", "rc/", nil},
			struct {
				base      string
				want      string
				wantCands []string
			}{"src", "/", nil},
		)
	}
	for _, tt := range tests {
		got, cands, total := completename(dir, tt.base, true)
		if got != tt.want {
			t.Errorf("completename(%q, true) add = %q, want %q", tt.base, got, tt.want)
		}
		if !slices.Equal(cands, tt.wantCands) || total != len(tt.wantCands) {
			t.Errorf("completename(%q, true) cands=%q total=%d, want %q total=%d",
				tt.base, cands, total, tt.wantCands, len(tt.wantCands))
		}
		got2, cands2, total2 := completename(dir, tt.base, false)
		if got2 != tt.want || cands2 != nil || total2 != 0 {
			t.Errorf("completename(%q, false) = (%q, %q, %d), want (%q, nil, 0)",
				tt.base, got2, cands2, total2, tt.want)
		}
	}
	if got, cands, total := completename(filepath.Join(dir, "missing"), "a", true); got != "" || cands != nil || total != 0 {
		t.Errorf("completename in a missing directory = (%q, %q, %d), want empty", got, cands, total)
	}
}

func TestCompletenameCap(t *testing.T) {
	dir := t.TempDir()
	const n = 250
	for i := range n {
		name := fmt.Sprintf("file-%03d.txt", i)
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	add, cands, total := completename(dir, "file-", true)
	if add != "" {
		t.Fatalf("add = %q, want empty", add)
	}
	if total != n {
		t.Errorf("total = %d, want %d", total, n)
	}
	if len(cands) == 0 || len(cands) >= n {
		t.Errorf("len(cands) = %d, want capped below %d", len(cands), n)
	}
	nbytes := 0
	for i, c := range cands {
		if i > 0 {
			nbytes++
		}
		nbytes += len(c)
	}
	if nbytes > maxcandidatebytes {
		t.Errorf("candidate payload = %d bytes, exceeds %d", nbytes, maxcandidatebytes)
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
