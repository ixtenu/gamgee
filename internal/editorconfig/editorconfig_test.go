package editorconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMatch(t *testing.T) {
	cases := []struct {
		pat  string
		name string
		want bool
	}{
		// Basic wildcards.
		{"a*e.c", "abce.c", true},
		{"a*e.c", "a/e.c", false},
		{"a**z.c", "a/b/c/z.c", true},
		{"d/**/z.c", "d/z.c", true},
		{"d/**/z.c", "d/a/z.c", true},
		{"d/**/z.c", "d/a/b/z.c", true},
		{"d/**/z.c", "dx/z.c", false},
		{"**/z.c", "z.c", true},
		{"**/z.c", "/z.c", true},
		{"**/z.c", "a/b/z.c", true},
		{"/**/z.c", "/z.c", true},
		{"/**/z.c", "/a/b/z.c", true},
		{"/**/z.c", "z.c", false},
		{"a/**/**/b", "a/b", true},
		{"a/**/**/b", "a/x/y/b", true},
		{"som?.c", "some.c", true},
		{"som?.c", "som/.c", false},
		{"som?.c", "somé.c", true},

		// Character classes and malformed brackets.
		{"[abc].c", "b.c", true},
		{"[abc].c", "d.c", false},
		{"[!abc].c", "d.c", true},
		{"[!abc].c", "a.c", false},
		{"[!abc].c", "/.c", false},
		{"[a-z].c", "m.c", true},
		{"[a-z].c", "M.c", false},
		{`[\]ab].g`, "].g", true},
		{"[ab]].g", "b].g", true},
		{"ab[/c", "ab[/c", true},
		{"foo[", "foo[", true},
		{"foo[", "foo", false},
		{"~/x[", "~/x[", true},
		{"[!", "[!", true},
		{"[a", "[a", true},

		// Brace alternation, nesting, escaping, and literal braces.
		{"*.{py,js,html}", "app.js", true},
		{"*.{py,js,html}", "app.go", false},
		{"{single}.b", "{single}.b", true},
		{"{single}.b", "single.b", false},
		{"{*.go}", "{main.go}", true},
		{"{{,b,c{d}.i", "{{,b,c{d}.i", true},
		{`{a\,b,cd}`, "a,b", true},
		{`{a\,b,cd}`, "cd", true},
		{`{e,\},f}`, "}", true},
		{"{a,{b,c}}", "c", true},
		{"{{a,b},c}", "b", true},
		{"foo{,.bak}", "foo", true},
		{"foo{,.bak}", "foo.bak", true},
		{"{[a,b],c}", ",", true},
		{"{[a,b],c}", "a", true},
		{"{[a,b],c}", "c", true},

		// Numeric ranges, including negative and huge ranges.
		{"f{1..10}", "f1", true},
		{"f{1..10}", "f10", true},
		{"f{1..10}", "f0", false},
		{"f{1..10}", "f01", false},
		{"f{1..10}", "f11", false},
		{"f{1..10}0", "f100", true},
		{"f{1..10}0", "f10", true},
		{"f{-3..3}", "f-3", true},
		{"f{-3..3}", "f0", true},
		{"f{-3..3}", "f-0", false},
		{"f{-3..3}", "f3", true},
		{"f{-3..3}", "f-4", false},
		{"f{10..1}", "f5", true},
		{"f{1..2000000000}", "f1234567890", true},
		{"f{1..2000000000}", "f2000000001", false},
		{"f{1..2000000000}", "f0", false},
		{"f{1..99999999999999999999999999}", "f{1..99999999999999999999999999}", true},
	}

	for _, c := range cases {
		if got := Match(c.pat, c.name); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.pat, c.name, got, c.want)
		}
	}
}

func TestMatchNoReDoSOrHugeRangeStall(t *testing.T) {
	start := time.Now()
	if !Match("f{1..2000000000}", "f1999999999") {
		t.Fatal("huge numeric range did not match")
	}
	evil := strings.Repeat("a*", 40) + "b"
	if Match(evil, strings.Repeat("a", 80)) {
		t.Fatal("evil pattern unexpectedly matched")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("matching took too long: %v", d)
	}
}

func writeEC(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".editorconfig"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLookupSpecCompliance(t *testing.T) {
	// Trailing '[' and huge numeric ranges in .editorconfig must not panic
	// or stall.
	t.Run("trailing bracket and huge range", func(t *testing.T) {
		dir := t.TempDir()
		writeEC(t, dir, "root = true\n[foo[]\nindent_size = 2\n[f{1..2000000000}]\nindent_size = 3\n")
		def := Lookup(filepath.Join(dir, "x"))
		if def.TabWidth != 0 || def.IndentSize != "" {
			t.Fatalf("unexpected def for x: %+v", def)
		}
		def2 := Lookup(filepath.Join(dir, "foo["))
		if def2.TabWidth != 2 || def2.IndentSize != "2" {
			t.Fatalf("foo[ got %+v, want TabWidth=2 IndentSize=2", def2)
		}
		def3 := Lookup(filepath.Join(dir, "f42"))
		if def3.TabWidth != 3 || def3.IndentSize != "3" {
			t.Fatalf("f42 got %+v, want TabWidth=3 IndentSize=3", def3)
		}
	})

	// indent_size = unset cancels a parent's indent_size (including the
	// implied tab_width).
	t.Run("indent_size unset cancels parent", func(t *testing.T) {
		root := t.TempDir()
		sub := filepath.Join(root, "sub")
		writeEC(t, root, "root = true\n[*]\nindent_size = 4\n")
		writeEC(t, sub, "[*]\nindent_size = unset\n")
		def := Lookup(filepath.Join(sub, "a.txt"))
		if def.IndentSize != "" || def.TabWidth != 0 {
			t.Fatalf("got %+v, want empty IndentSize and TabWidth=0", def)
		}
	})

	// Case-insensitive property names (and root).
	t.Run("case-insensitive keys and values", func(t *testing.T) {
		parent := t.TempDir()
		child := filepath.Join(parent, "child")
		writeEC(t, parent, "root = true\n[*]\nindent_size = 7\n")
		writeEC(t, child, "\xef\xbb\xbfROOT = TRUE\r\n[*]\r\nINDENT_STYLE = SPACE\r\nINDENT_SIZE = 2\r\nEND_OF_LINE = CRLF\r\nTRIM_TRAILING_WHITESPACE = TRUE\r\nINSERT_FINAL_NEWLINE = FALSE\r\n")
		def := Lookup(filepath.Join(child, "a.txt"))
		if def.IndentStyle != "space" || def.IndentSize != "2" || def.TabWidth != 2 ||
			def.EndOfLine != "crlf" || def.TrimTrailingWhitespace == nil || !*def.TrimTrailingWhitespace ||
			def.InsertFinalNewline == nil || *def.InsertFinalNewline {
			t.Fatalf("unexpected def: %+v", def)
		}
	})

	// Duplicate sections preserve file order.
	t.Run("duplicate sections preserve order", func(t *testing.T) {
		dir := t.TempDir()
		writeEC(t, dir, "root = true\n[*]\nindent_size = 2\n[*.c]\nindent_size = 3\n[*]\nindent_size = 5\n")
		def := Lookup(filepath.Join(dir, "a.c"))
		if def.TabWidth != 5 || def.IndentSize != "5" {
			t.Fatalf("got %+v, want TabWidth=5 IndentSize=5", def)
		}
	})

	// Malformed lines are ignored without aborting the file.
	t.Run("malformed lines ignored", func(t *testing.T) {
		dir := t.TempDir()
		writeEC(t, dir, "root = true\nthis line has no equals\n[*]\nstill garbage\nindent_size = 3\n")
		def := Lookup(filepath.Join(dir, "a.txt"))
		if def.TabWidth != 3 || def.IndentSize != "3" {
			t.Fatalf("got %+v, want TabWidth=3 IndentSize=3", def)
		}
	})

	// Path anchoring for sections with and without '/'.
	t.Run("section path anchoring", func(t *testing.T) {
		dir := t.TempDir()
		writeEC(t, dir, "root = true\n[/top.txt]\nindent_size = 2\n[sub/*.txt]\nindent_size = 3\n[*.txt]\ntrim_trailing_whitespace = true\n")
		d1 := Lookup(filepath.Join(dir, "top.txt"))
		if d1.TabWidth != 2 || d1.TrimTrailingWhitespace == nil || !*d1.TrimTrailingWhitespace {
			t.Fatalf("top.txt got %+v", d1)
		}
		d2 := Lookup(filepath.Join(dir, "sub", "top.txt"))
		if d2.TabWidth != 3 || d2.TrimTrailingWhitespace == nil || !*d2.TrimTrailingWhitespace {
			t.Fatalf("sub/top.txt got %+v", d2)
		}
		d3 := Lookup(filepath.Join(dir, "other", "top.txt"))
		if d3.TabWidth != 0 || d3.TrimTrailingWhitespace == nil || !*d3.TrimTrailingWhitespace {
			t.Fatalf("other/top.txt got %+v", d3)
		}
	})
}

func TestDoubleStarInBracesAndChained(t *testing.T) {
	cases := []struct {
		pat  string
		name string
		want bool
	}{
		{"{**/foo.go,bar.go}", "foo.go", true},
		{"{**/foo.go,bar.go}", "a/b/foo.go", true},
		{"{**/foo.go,bar.go}", "bar.go", true},
		{"src/{**/a,**/b}", "src/a", true},
		{"src/{**/a,**/b}", "src/x/y/a", true},
		{"src/{**/a,**/b}", "src/b", true},
		{"src/{**/a,**/b}", "src/x/b", true},
		{"/{**/a,b}", "/a", true},
		{"/{**/a,b}", "/x/a", true},
		{"src/{**/a,{**/b,c}}", "src/b", true},
		{"src/{**/a,{**/b,c}}", "src/x/b", true},
		{"**/**/a", "a", true},
		{"**/**/a", "x/a", true},
		{"**/**/a", "x/y/a", true},
		{"foo{**/a,b}", "fooa", false},
		{"foo{**/a,b}", "foo/a", true},
		{"foo{**/a,b}", "foox/a", true},
	}
	for _, tc := range cases {
		if got := Match(tc.pat, tc.name); got != tc.want {
			t.Errorf("Match(%q, %q) = %v, want %v", tc.pat, tc.name, got, tc.want)
		}
	}
}

func TestMaxLenSlashlessSection(t *testing.T) {
	// A 4096-byte slashless pattern is accepted by parseFile and must still
	// match when matchSection prepends "**/".
	pad := maxPatternBytes - len("{,x.go}")
	pat := "{" + strings.Repeat("a", pad) + ",x.go}"
	if len(pat) != maxPatternBytes {
		t.Fatalf("len(pat) = %d, want %d", len(pat), maxPatternBytes)
	}
	if !matchSection(pat, "dir/x.go") {
		t.Error("matchSection rejected 4096-byte slashless section")
	}
	if !matchSection(pat, "x.go") {
		t.Error("matchSection rejected top-level 4096-byte slashless section")
	}
}

func TestNumRangeRejectsLeadingZerosAndPlus(t *testing.T) {
	cases := []struct {
		pat  string
		name string
		want bool
	}{
		// Leading zeros and '+' fall back to literal text instead of
		// matching unpadded numbers.
		{"f{01..05}", "f1", false},
		{"f{01..05}", "f01", false},
		{"f{01..05}", "f{01..05}", true},
		{"f{+1..+5}", "f1", false},
		{"f{+1..+5}", "f+1", false},
		{"f{+1..+5}", "f{+1..+5}", true},
		{"f{-0..3}", "f0", false},
		{"f{-0..3}", "f{-0..3}", true},
		{"f{0..3}", "f0", true},
		{"f{0..3}", "f3", true},
	}
	for _, tc := range cases {
		if got := Match(tc.pat, tc.name); got != tc.want {
			t.Errorf("Match(%q, %q) = %v, want %v", tc.pat, tc.name, got, tc.want)
		}
	}
}

func TestMatchFold(t *testing.T) {
	cases := []struct {
		pat  string
		name string
		want bool
	}{
		{"[A-_]secret.txt", "Asecret.txt", true},
		{"[A-_]secret.txt", "asecret.txt", true},
		{"[A-_]secret.txt", "_SECRET.TXT", true},
		{"[A-_]secret.txt", "^secret.txt", true},
		{"[A-_]secret.txt", "~secret.txt", false},
		{"[0-Z]key", "5key", true},
		{"[0-Z]key", "mKEY", true},
		{"[0-Z]key", "@key", true},
		{"[!A-_]x", "ax", false},
		{"[!A-_]x", "_x", false},
		{"[!A-_]x", "0x", true},
		{"[Ä-Ö].txt", "ä.TXT", true},
	}
	for _, tc := range cases {
		if got := MatchFold(tc.pat, tc.name); got != tc.want {
			t.Errorf("MatchFold(%q, %q) = %v, want %v", tc.pat, tc.name, got, tc.want)
		}
	}
}
