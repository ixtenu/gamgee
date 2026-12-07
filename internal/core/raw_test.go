package core

import (
	"bytes"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"unicode/utf8"
)

// TestRawText decodes text that is UTF-8 throughout, which gives raw runes only
// for NULs.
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
// end of the first block that readio reads, both when the file is first loaded
// and when e reads it again into the loaded file, and writes them back.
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

// TestRawSearch checks that U+FFFD in a regular expression matches preserved
// raw bytes (invalid UTF-8 and NULs) as well as literal U+FFFD characters, in
// forward and backward searches, character classes, and substitutions.
func TestRawSearch(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	// Lines with: Latin-1 0xE9, NUL, literal U+FFFD, and plain UTF-8.
	input := "caf\xe9\na\x00b\nlit\ufffdend\nplain é\n"
	writeFile(t, "input", input)

	run := func(cmds string) string {
		t.Helper()
		var out, errb bytes.Buffer
		Run(Config{Line: true, Files: []string{"input"}}, strings.NewReader(cmds), &out, &errb)
		if strings.Contains(errb.String(), "?search") {
			t.Fatalf("commands %q failed search; stderr = %q", cmds, errb.String())
		}
		return out.String()
	}

	// Forward search starting with U+FFFD (startchar fast path) finds each
	// raw byte and literal U+FFFD in order, skipping plain UTF-8.
	if got := run(",x/.*\ufffd.*\\n/ p\n"); got != "caf\xe9\na\x00b\nlit\ufffdend\n" {
		t.Errorf("forward match lines = %q, want all 3 non-plain lines", got)
	}
	if got := run("0/\ufffd/p\n/\ufffd/p\n/\ufffd/p\n"); got != "\xe9\x00\ufffd" {
		t.Errorf("forward /U+FFFD/ = %q, want %q", got, "\xe9\x00\ufffd")
	}
	// Backward search starting with U+FFFD and with a prefix.
	if got := run("$?\ufffd?p\n?\ufffd?p\n?\ufffd?p\n"); got != "\ufffd\x00\xe9" {
		t.Errorf("backward ?U+FFFD? = %q, want %q", got, "\ufffd\x00\xe9")
	}
	if got := run("$?caf\ufffd?p\n"); got != "caf\xe9" {
		t.Errorf("backward ?cafU+FFFD? = %q, want %q", got, "caf\xe9")
	}
	// Character classes: positive, negated, and ranges spanning U+FFFD.
	if got := run(",x/[\ufffd]/ p\n"); got != "\xe9\x00\ufffd" {
		t.Errorf("[U+FFFD] = %q, want %q", got, "\xe9\x00\ufffd")
	}
	if got := run("1x/[^\ufffd]+/ p\n"); got != "caf" {
		t.Errorf("[^U+FFFD]+ on line 1 = %q, want %q", got, "caf")
	}
	if got := run(",x/[\ue000-\uffff]/ p\n"); got != "\xe9\x00\ufffd" {
		t.Errorf("[U+E000-U+FFFF] = %q, want %q", got, "\xe9\x00\ufffd")
	}
	if got := run("1x/[a-z]+/ p\n"); got != "caf" {
		t.Errorf("[a-z]+ on line 1 = %q, want %q", got, "caf")
	}
	// Backreferences in substitution preserve the original raw bytes.
	if got := run(",s/(\ufffd)/[\\1]/g\n,p\n"); got != "caf[\xe9]\na[\x00]b\nlit[\ufffd]end\nplain é\n" {
		t.Errorf("substitution with \\1 = %q", got)
	}
}

// TestRawLook checks that Tlook on a selection containing a raw byte still
// matches only that exact raw byte, rather than every raw byte or U+FFFD.
func TestRawLook(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	// Positions:
	//   0..4:   caf\xe9
	//   5..9:   caf\xe8
	//   10..14: caf\ufffd
	//   15..19: caf\xe9
	writeFile(t, "input", "caf\xe9\ncaf\xe8\ncaf\ufffd\ncaf\xe9\n")

	var gotDot string
	synctest.Test(t, func(t *testing.T) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		var errb bytes.Buffer
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(Config{Files: []string{"input"}}, inR, outW, &errb)
			outW.Close()
		}()
		term := NewTerm(outR, inW)
		settle := func() []string {
			var all []string
			for {
				got := term.Wait()
				all = append(all, got...)
				if len(got) != 0 && got[len(got)-1] == "Hack" {
					term.Send(Tack)
					continue
				}
				return all
			}
		}
		settle()
		term.Send(Tversion, uint16(2))
		term.Send(Tstartcmdfile, uint64(CmdFile))
		settle()
		term.Send(Tstartfile, uint16(0), uint64(100))
		settle()
		// Look for caf\xe9 at [0, 4): should jump to [15, 19), skipping
		// caf\xe8 at [5, 9) and caf\ufffd at [10, 14).
		term.Send(Tlook, uint16(0), uint32(0), uint32(4))
		for _, msg := range settle() {
			if strings.HasPrefix(msg, "Hsetdot tag=0 ") {
				gotDot = msg
			}
		}
		term.Shutdown()
		<-done
	})
	if want := "Hsetdot tag=0 p=15 n=19"; gotDot != want {
		t.Errorf("Tlook on caf\\xe9 moved dot to %q, want %q", gotDot, want)
	}
}
