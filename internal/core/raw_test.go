package core

import (
	"bytes"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestRawText decodes text that is UTF-8 throughout, which gives raw runes
// only for NULs.
func TestRawText(t *testing.T) {
	for _, s := range []string{"", "plain\n", "café €😀\n", "�", "\U0010FFFF"} {
		text, used, raw := decode(nil, []byte(s), true)
		if string(text) != s || used != len(s) || raw != 0 {
			t.Errorf("decode(%q) = %q, %d, %d raw", s, string(text), used, raw)
		}
	}
	text, _, raw := decode(nil, []byte("a\x00b"), true)
	if !slices.Equal(text, []rune{'a', 0xDC00, 'b'}) || raw != 1 {
		t.Errorf("decode(a NUL b) = %U, %d raw", text, raw)
	}
}

// TestRawRoundTrip decodes random bytes, whole and in pieces as readio reads
// them, and checks that the pieces make the same runes and that encoding the
// runes gives the bytes back.
func TestRawRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	// Bytes that make characters, characters cut short or broken, encoded
	// surrogates (ED B0 80), U+FFFD itself (EF BF BD), and NULs.
	alphabet := []byte("a\n\x00\x80\xb0\xbd\xbf\xc3\xa9\xe2\x82\xac\xed\xef\xf0\x9f\x98\xff")
	for range 5000 {
		p := make([]byte, rng.IntN(24))
		for i := range p {
			p[i] = alphabet[rng.IntN(len(alphabet))]
		}
		whole, used, raw := decode(nil, p, true)
		if used != len(p) {
			t.Fatalf("% x: used %d bytes", p, used)
		}
		if got := encode(nil, whole); !bytes.Equal(got, p) {
			t.Fatalf("% x: decoded %U, encoded % x", p, whole, got)
		}
		n := 0
		for _, r := range whole {
			if israw(r) {
				n++
			} else if r != utf8.RuneError && !utf8.ValidRune(r) {
				t.Fatalf("% x: decoded %U", p, r)
			}
		}
		if n != raw {
			t.Fatalf("% x: %d raw runes, counted %d", p, n, raw)
		}

		var text []rune
		var held []byte
		pieceraw := 0
		for rest := p; len(rest) > 0; {
			k := 1 + rng.IntN(len(rest))
			buf := append(held, rest[:k]...)
			rest = rest[k:]
			var u, r int
			text, u, r = decode(text, buf, false)
			pieceraw += r
			held = slices.Clone(buf[u:])
			if len(held) >= utf8.UTFMax {
				t.Fatalf("% x: held back % x", p, held)
			}
		}
		text, _, r := decode(text, held, true)
		pieceraw += r
		if !slices.Equal(text, whole) || pieceraw != raw {
			t.Fatalf("% x: in pieces %U, %d raw; whole %U, %d raw", p, text, pieceraw, whole, raw)
		}
	}
}

// TestRawBlocks reads files whose characters, broken and whole, straddle the
// end of the first block that readio reads, both when the file is first
// loaded and when e reads it again into the loaded file, and writes them
// back.
func TestRawBlocks(t *testing.T) {
	tail := "é\xe9€\xe2\x82\n\x00\xed\xb0\x80\n\xc3"
	for n := BLOCKSIZE - 5; n <= BLOCKSIZE+1; n++ {
		t.Chdir(t.TempDir())
		data := strings.Repeat("x", n) + tail
		if err := os.WriteFile("input", []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		Run(Config{Line: true, Files: []string{"input"}}, strings.NewReader(",p\ne\n,p\nw\n"), &out, &errb)
		if got := out.String(); got != data+data {
			t.Errorf("%d x: printed %q, want %q twice", n, got, data)
		}
		warning := "?warning: 8 bytes that are not UTF-8 text are shown as �\n"
		if got := errb.String(); strings.Count(got, warning) != 2 {
			t.Errorf("%d x: warned %q, want %q twice", n, got, warning)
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
