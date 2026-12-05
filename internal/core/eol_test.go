package core

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// TestLineEnds converts texts in two pieces, split at every place, and checks
// that the result and the counts do not depend on where the split is.
func TestLineEnds(t *testing.T) {
	cases := []struct {
		in, out   string
		lf, crlf  int
		foundCRLF *bool
	}{
		{"", "", 0, 0, nil},
		{"no line end", "no line end", 0, 0, nil},
		{"a\r\nb\r\n", "a\nb\n", 0, 2, ptr(true)},
		{"a\nb\n", "a\nb\n", 2, 0, ptr(false)},
		{"a\r\nb\nc\r\n", "a\nb\nc\n", 1, 2, ptr(true)},
		{"a\r\nb\nc\n", "a\nb\nc\n", 2, 1, ptr(false)},
		{"a\r\nb\n", "a\nb\n", 1, 1, ptr(false)}, // a tie is not a majority
		{"\r", "\r", 0, 0, nil},
		{"\r\r\n", "\r\n", 0, 1, ptr(true)},
		{"a\rb\r\n\r", "a\rb\n\r", 0, 1, ptr(true)},
		{"\n\r\n\r\r", "\n\n\r\r", 1, 1, ptr(false)},
	}
	for _, c := range cases {
		in := []rune(c.in)
		for i := 0; i <= len(in); i++ {
			var e lineends
			got := string(e.convert(append([]rune(nil), in[:i]...)))
			got += string(e.convert(append([]rune(nil), in[i:]...)))
			got += string(e.finish())
			if got != c.out || e.lf != c.lf || e.crlf != c.crlf {
				t.Errorf("%q split at %d: got %q, %d LF, %d CR LF; want %q, %d LF, %d CR LF",
					c.in, i, got, e.lf, e.crlf, c.out, c.lf, c.crlf)
			}
			if f := e.found().CRLF; (f == nil) != (c.foundCRLF == nil) || f != nil && *f != *c.foundCRLF {
				t.Errorf("%q split at %d: found crlf = %v, want %v", c.in, i, deref(f), deref(c.foundCRLF))
			}
		}
	}
}

func ptr(b bool) *bool { return &b }

func deref(b *bool) any {
	if b == nil {
		return nil
	}
	return *b
}

// TestCRLFBlocks reads files whose CR LF pairs straddle the end of the first
// block that readio reads, both when the file is first loaded and when e reads
// it again into the loaded file, and writes them back.
func TestCRLFBlocks(t *testing.T) {
	for n := BLOCKSIZE - 3; n <= BLOCKSIZE+1; n++ {
		t.Chdir(t.TempDir())
		data := strings.Repeat("x", n) + "\r\n" + strings.Repeat("y\r\n", 3) + "z\r\n"
		if err := os.WriteFile("input", []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
		want := strings.ReplaceAll(data, "\r", "")
		var out, errb bytes.Buffer
		Run(Config{Line: true, Files: []string{"input"}}, strings.NewReader(",p\ne\n,p\nw\n"), &out, &errb)
		if got := out.String(); got != want+want {
			t.Errorf("%d x: printed %q, want %q twice", n, got, want)
		}
		if strings.Contains(errb.String(), "warning") {
			t.Errorf("%d x: %s", n, errb.String())
		}
		got, err := os.ReadFile("input")
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != data {
			t.Errorf("%d x: wrote %q, want %q", n, got, data)
		}
	}
}
