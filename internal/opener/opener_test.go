package opener

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/core"
)

func TestResolve(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, data, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	write("main.go", []byte("package main\n"))
	write("src/lib/util.c", []byte("int x;\n"))
	if runtime.GOOS != "windows" {
		write("odd:12", []byte("a file whose name looks like a line reference\n"))
		write("18:37:29.log", []byte("timestamped log\n"))
		write(`back\slash`, []byte("text\n"))
		write("two\nlines/x.txt", []byte("text\n"))
	}
	write("pic.png", []byte{0x89, 'P', 'N', 'G', 0, 0, 0})
	write("latin1.txt", []byte{'c', 'a', 'f', 0xE9, '\n'})
	write("my file.txt", []byte("text\n"))
	nonUTF8 := runtime.GOOS != "windows"
	if nonUTF8 {
		if err := os.MkdirAll("caf\xe9", 0o777); err != nil {
			if errors.Is(err, syscall.EILSEQ) {
				nonUTF8 = false
			} else {
				t.Fatal(err)
			}
		}
	}
	if nonUTF8 {
		write("caf\xe9/x.txt", []byte("text\n"))
		write("caf\xe9/pic.png", []byte{0x89, 'P', 'N', 'G', 0, 0, 0})
	}
	write("empty", nil)
	// Valid UTF-8 that is cut in the middle of a rune by the 8192-byte
	// look.
	write("long.txt", []byte(strings.Repeat("x", 8191)+"é and more\n"))
	in := func(name string) string { return filepath.Join(dir, name) }
	// B is the command that opens the file name in dir, whose name may have
	// spaces in it as well.
	B := func(name string) string {
		p := in(name)
		if runtime.GOOS == "windows" {
			p = filepath.ToSlash(p)
		}
		return "B " + core.QuoteName(p)
	}

	tests := []struct {
		text, base string
		cmds       []string
		external   string
		err        string
	}{
		{text: "main.go", cmds: []string{B("main.go")}},
		{text: "  main.go:7  ", cmds: []string{B("main.go"), "7"}},
		{text: "main.go:7:3", cmds: []string{B("main.go"), "7"}},
		{text: "main.go:7:3:", cmds: []string{B("main.go"), "7"}},
		{text: "main.go:7:3:package", cmds: []string{B("main.go"), "7"}},
		{text: "main.go:7:3:##", cmds: []string{B("main.go"), "7"}},
		{text: "main.go:7:3:123", cmds: []string{B("main.go"), "7"}},
		{text: "main.go:7:3://comment", cmds: []string{B("main.go"), "7"}},
		{text: "main.go:7:package", cmds: []string{B("main.go"), "7"}},
		{text: "main.go:7:addr:20", cmds: []string{B("main.go"), "7"}},
		{text: "./main.go", cmds: []string{B("main.go")}},
		{text: in("main.go"), cmds: []string{B("main.go")}},
		{text: "~/main.go", cmds: []string{B("main.go")}},
		{text: "~/main.go:7:3:package", cmds: []string{B("main.go"), "7"}},
		{text: "util.c:3", base: "src/lib/other.c", cmds: []string{B("src/lib/util.c"), "3"}},
		{text: "util.c:3:1:int", base: "src/lib/other.c", cmds: []string{B("src/lib/util.c"), "3"}},
		{text: "../../main.go", base: in("src/lib/other.c"), cmds: []string{B("main.go")}},
		// The editor shows a file in the home directory with ~.
		{text: "util.c:3", base: "~/src/lib/other.c", cmds: []string{B("src/lib/util.c"), "3"}},
		// Shell windows pass their working directory with a trailing slash.
		{text: "util.c:3", base: in("src/lib") + "/", cmds: []string{B("src/lib/util.c"), "3"}},
		{text: "main.go", base: in("") + "/", cmds: []string{B("main.go")}},
		{text: "nonexistent-root-check", base: "/", err: "nonexistent-root-check: no such file"},
		{text: "util.c", base: "./~/src/lib/other.c", err: "util.c: no such file"}, // a directory called ~
		{text: "main.go.", cmds: []string{B("main.go")}},
		{text: "main.go:7),", cmds: []string{B("main.go"), "7"}},
		{text: "empty", cmds: []string{B("empty")}},
		{text: "long.txt", cmds: []string{B("long.txt")}},
		{text: "pic.png", external: in("pic.png")},
		{text: "latin1.txt", external: in("latin1.txt")},
		{text: "src", external: in("src")},
		{text: "src:12", err: "src: no such file"},
		{text: "src:12:foo", err: "src:12:foo: no such file"},
		{text: "https://example.com/a?b=1", external: "https://example.com/a?b=1"},
		{text: "https://example.com/a:1:b", external: "https://example.com/a:1:b"},
		{text: "https://example.com/docs).", external: "https://example.com/docs"},
		{text: "https://example.com/docs,", external: "https://example.com/docs"},
		{text: `https://example.com/page";`, external: "https://example.com/page"},
		{text: "https://en.wikipedia.org/wiki/Sam_(text_editor).", external: "https://en.wikipedia.org/wiki/Sam_(text_editor)"},
		{text: "https://en.wikipedia.org/wiki/Sam_(text_editor)).", external: "https://en.wikipedia.org/wiki/Sam_(text_editor)"},
		{text: "http://localhost:8080", external: "http://localhost:8080"},
		{text: "mailto:someone@example.com", external: "mailto:someone@example.com"},
		{text: "mailto:someone@example.com.", external: "mailto:someone@example.com"},
		{text: "nothere.go:3", err: "nothere.go: no such file"},
		{text: "nothere.go:3:1:foo", err: "nothere.go:3:1:foo: no such file"},
		{text: "nothere", err: "nothere: no such file"},
		{text: "main.go:7foo", err: "main.go:7foo: no such file"},
		{text: "main.go:999999999999:foo", err: "main.go:999999999999:foo: no such file"},
		{text: ":7:foo", err: ":7:foo: no such file"},
		{text: "src/:7:foo", err: "src/:7:foo: no such file"},
		{text: "my file.txt", cmds: []string{B("my file.txt")}},
		{text: "my file.txt:3", cmds: []string{B("my file.txt"), "3"}},
		{text: "my file.txt:3:1:text here\n", cmds: []string{B("my file.txt"), "3"}},
		{text: "   ", err: "nothing to open"},
		{text: "a\nb", err: "spans lines"},
	}
	if runtime.GOOS != "windows" {
		tests = append(tests,
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: "odd:12", cmds: []string{B("odd:12")}},
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: "odd:12:5", cmds: []string{B("odd:12"), "5"}},
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: "odd:12:5:hello", cmds: []string{B("odd:12"), "5"}},
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: "odd:12:5:3:hello", cmds: []string{B("odd:12"), "5"}},
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: "18:37:29.log", cmds: []string{B("18:37:29.log")}},
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: "18:37:29.log:42:hello", cmds: []string{B("18:37:29.log"), "42"}},
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: `back\slash`, cmds: []string{B(`back\slash`)}},
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: "x.txt", base: in("two\nlines/other.txt"), err: "contains a newline"},
		)
	} else {
		tests = append(tests,
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: in("main.go") + ":7:3", cmds: []string{B("main.go"), "7"}},
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: in("main.go") + ":7:package", cmds: []string{B("main.go"), "7"}},
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: `src\lib\util.c:3`, cmds: []string{B("src/lib/util.c"), "3"}},
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: `C:\definitely\not\a\url.txt`, err: "no such file"},
		)
	}
	if nonUTF8 {
		tests = append(tests,
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: "x.txt", base: in("caf\xe9/other.txt"), err: "not valid UTF-8"},
			struct {
				text, base string
				cmds       []string
				external   string
				err        string
			}{text: "pic.png", base: in("caf\xe9/other.txt"), external: in("caf\xe9/pic.png")},
		)
	}
	for _, tt := range tests {
		got, err := Resolve(tt.text, tt.base)
		if tt.err != "" {
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Errorf("Resolve(%q, %q) = %+v, %v; want an error containing %q", tt.text, tt.base, got, err, tt.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("Resolve(%q, %q): %v", tt.text, tt.base, err)
			continue
		}
		if !slices.Equal(got.Commands, tt.cmds) || got.External != tt.external {
			t.Errorf("Resolve(%q, %q) = %+v; want commands %q, external %q", tt.text, tt.base, got, tt.cmds, tt.external)
		}
	}
}

// TestLaunch checks that Launch reports an opener that cannot be started, and
// one that starts and then fails.  An xdg-open of its own stands in for the
// system's.
func TestLaunch(t *testing.T) {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		t.Skip("the opener is not xdg-open here")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := Launch("x:y", nil); err == nil || !strings.HasPrefix(err.Error(), "x:y: ") {
		t.Errorf("with no xdg-open: error %v; want one that names x:y", err)
	}

	script := "#!/bin/sh\ncase $1 in fail:*) exit 3;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "xdg-open"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	failed := make(chan error, 2)
	report := func(err error) { failed <- err }
	// The one that works goes first, so that a report of it would most
	// likely come before the other's.
	for _, target := range []string{"fine:1", "fail:1"} {
		if err := Launch(target, report); err != nil {
			t.Fatalf("Launch(%q): %v", target, err)
		}
	}
	select {
	case err := <-failed:
		if want := "fail:1: xdg-open failed (exit status 3)"; err.Error() != want {
			t.Errorf("reported %q, want %q", err, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the opener's failure was not reported")
	}
}

// TestResolveSymlinkCwd verifies that relative paths resolved via a working
// directory reached through a symbolic link match the host's physical path.
func TestResolveSymlinkCwd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX $PWD symlink handling")
	}
	base := t.TempDir()
	if real, err := filepath.EvalSymlinks(base); err == nil {
		base = real
	}
	realDir := filepath.Join(base, "real")
	linkDir := filepath.Join(base, "link")
	if err := os.MkdirAll(realDir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "foo.c"), []byte("int x;\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	t.Chdir(linkDir)
	t.Setenv("PWD", linkDir)

	want := []string{"B " + core.QuoteName(filepath.Join(realDir, "foo.c")), "2"}
	for _, baseArg := range []string{"", "foo.c"} {
		got, err := Resolve("foo.c:2", baseArg)
		if err != nil || !slices.Equal(got.Commands, want) {
			t.Errorf("Resolve(foo.c:2, %q) = %+v, %v; want commands %q", baseArg, got, err, want)
		}
	}
}

func TestAbsWindowsPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path semantics")
	}
	if got := abs(`\foo\bar.txt`, `D:\work\sub\main.go`); !strings.EqualFold(got, `D:\foo\bar.txt`) {
		t.Errorf("abs(\\foo\\bar.txt, D:\\work\\sub\\main.go) = %q, want D:\\foo\\bar.txt", got)
	}
	if got := abs(`/foo/bar.txt`, `D:/work/sub/main.go`); !strings.EqualFold(got, `D:\foo\bar.txt`) {
		t.Errorf("abs(/foo/bar.txt, D:/work/sub/main.go) = %q, want D:\\foo\\bar.txt", got)
	}
	if got := abs(`C:rel.txt`, `D:\work\sub\main.go`); strings.Contains(strings.ToLower(got), `\work\sub\`) {
		t.Errorf("abs(C:rel.txt, D:\\work\\sub\\main.go) = %q, incorrectly joined onto base", got)
	}
}
