package opener

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ixtenu/gamgee/internal/core"
)

func TestResolve(t *testing.T) {
	dir := t.TempDir()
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
	write("odd:12", []byte("a file whose name looks like a line reference\n"))
	write("pic.png", []byte{0x89, 'P', 'N', 'G', 0, 0, 0})
	write("latin1.txt", []byte{'c', 'a', 'f', 0xE9, '\n'})
	write("my file.txt", []byte("text\n"))
	write(`back\slash`, []byte("text\n"))
	write("two\nlines/x.txt", []byte("text\n"))
	write("empty", nil)
	// Valid UTF-8 that is cut in the middle of a rune by the 8192-byte look.
	write("long.txt", []byte(strings.Repeat("x", 8191)+"é and more\n"))
	in := func(name string) string { return filepath.Join(dir, name) }
	// B is the command that opens the file name in dir, whose name may
	// have spaces in it as well.
	B := func(name string) string { return "B " + core.QuoteName(in(name)) }

	tests := []struct {
		text, base string
		cmds       []string
		external   string
		err        string
	}{
		{text: "main.go", cmds: []string{B("main.go")}},
		{text: "  main.go:7  ", cmds: []string{B("main.go"), "7"}},
		{text: "main.go:7:3:", cmds: []string{B("main.go"), "7"}},
		{text: "./main.go", cmds: []string{B("main.go")}},
		{text: in("main.go"), cmds: []string{B("main.go")}},
		{text: "~/main.go", cmds: []string{B("main.go")}},
		{text: "util.c:3", base: "src/lib/other.c", cmds: []string{B("src/lib/util.c"), "3"}},
		{text: "../../main.go", base: in("src/lib/other.c"), cmds: []string{B("main.go")}},
		{text: "main.go.", cmds: []string{B("main.go")}},
		{text: "main.go:7),", cmds: []string{B("main.go"), "7"}},
		{text: "odd:12", cmds: []string{B("odd:12")}},
		{text: "empty", cmds: []string{B("empty")}},
		{text: "long.txt", cmds: []string{B("long.txt")}},
		{text: "pic.png", external: in("pic.png")},
		{text: "latin1.txt", external: in("latin1.txt")},
		{text: "src", external: in("src")},
		{text: "https://example.com/a?b=1", external: "https://example.com/a?b=1"},
		{text: "mailto:someone@example.com", external: "mailto:someone@example.com"},
		{text: "nothere.go:3", err: "nothere.go: no such file"},
		{text: "nothere", err: "nothere: no such file"},
		{text: "my file.txt", cmds: []string{B("my file.txt")}},
		{text: "my file.txt:3", cmds: []string{B("my file.txt"), "3"}},
		{text: `back\slash`, cmds: []string{B(`back\slash`)}},
		{text: "x.txt", base: in("two\nlines/other.txt"), err: "contains a newline"},
		{text: "   ", err: "nothing to open"},
		{text: "a\nb", err: "spans lines"},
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
