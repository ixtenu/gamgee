package pty

import (
	"slices"
	"strings"
	"testing"
)

func applyOps(buf []rune, ops []Op) []rune {
	for _, op := range ops {
		switch op.Kind {
		case OpText:
			buf = append(buf, op.Text...)
		case OpBackspace:
			for range op.N {
				if len(buf) == 0 || buf[len(buf)-1] == '\n' {
					break
				}
				buf = buf[:len(buf)-1]
			}
		case OpClearLine:
			for len(buf) > 0 && buf[len(buf)-1] != '\n' {
				buf = buf[:len(buf)-1]
			}
		}
	}
	return buf
}

func TestSanitizerBasicAndSplit(t *testing.T) {
	s := NewSanitizer("myhost.example.com")

	var buf []rune
	feed := func(chunks ...string) string {
		var pwd string
		for _, ch := range chunks {
			res := s.Feed([]byte(ch))
			buf = applyOps(buf, res.Ops)
			if res.PWD != "" {
				pwd = res.PWD
			}
		}
		return pwd
	}

	// Plain text, CRLF, NUL, BEL, CSI color codes, OSC title.
	feed("hello\r\n", "\x00\x07", "\x1b[1;31mred\x1b[0m", "\x1b]0;window title\x07", "!\n")
	if got := string(buf); got != "hello\nred!\n" {
		t.Fatalf("got %q, want %q", got, "hello\nred!\n")
	}

	// Bare CR overwriting progress line across chunks, plus split CRLF.
	buf = nil
	feed("10%\r", "50%\r", "100%\r", "\nnext")
	if got := string(buf); got != "100%\nnext" {
		t.Fatalf("progress got %q, want %q", got, "100%\nnext")
	}

	// Backspace stops at newline and works across chunks.
	buf = nil
	feed("line1\nabc", "\b\b", "XY", "\b\b\b\b\bZ")
	if got := string(buf); got != "line1\nZ" {
		t.Fatalf("backspace got %q, want %q", got, "line1\nZ")
	}

	// Multi-byte UTF-8 and CSI/OSC sequences split 1 byte at a time.
	buf = nil
	in := "café 🚀 \x1b[38;5;196mhi\x1b[0m\x1b]7;file://myhost/tmp/my%20dir\x1b\\done"
	var lastPWD string
	for i := range len(in) {
		res := s.Feed([]byte{in[i]})
		buf = applyOps(buf, res.Ops)
		if res.PWD != "" {
			lastPWD = res.PWD
		}
	}
	if got := string(buf); got != "café 🚀 hidone" {
		t.Fatalf("split utf8/esc got %q, want %q", got, "café 🚀 hidone")
	}
	if lastPWD != "/tmp/my dir" {
		t.Fatalf("OSC 7 pwd = %q, want %q", lastPWD, "/tmp/my dir")
	}
}

func TestSanitizerOSC7AndAWD(t *testing.T) {
	s := NewSanitizer("workstation")

	cases := []struct {
		in   string
		want string
	}{
		{"\x1b]7;file:///tmp/a\x07", "/tmp/a"},
		{"\x1b]7;file://localhost/var/log\x1b\\", "/var/log"},
		{"\x1b]7;file://workstation.local/home/u/dir\x07", "/home/u/dir"},
		{"\x1b]7;file://otherhost/etc\x07", ""}, // remote host ignored
		{"\x1b];/home/u/proj/-workstation\x07", "/home/u/proj"},
		{"\x1b];/-workstation\x07", "/"},
		{"\x1b];*9term-hold+\x07", ""},
		{"\x1b];/plain/path\x07", "/plain/path"},
	}
	for _, tc := range cases {
		res := s.Feed([]byte(tc.in))
		if len(res.Ops) != 0 {
			t.Errorf("%q emitted unexpected ops %+v", tc.in, res.Ops)
		}
		if res.PWD != tc.want {
			t.Errorf("%q pwd = %q, want %q", tc.in, res.PWD, tc.want)
		}
	}
}

func TestSanitizerEchoCancel(t *testing.T) {
	s := NewSanitizer("host")
	s.RecordSent([]byte("echo hi\n"))
	// PTY may echo CRLF for LF.
	res := s.Feed([]byte("echo hi\r\nhi\n"))
	got := string(applyOps(nil, res.Ops))
	if got != "hi\n" {
		t.Fatalf("got %q, want %q", got, "hi\n")
	}

	// Partial echo across chunks, then mismatch stops cancelling.
	s.RecordSent([]byte("ls\n"))
	r1 := s.Feed([]byte("l"))
	r2 := s.Feed([]byte("s\nfoo\n"))
	got = string(applyOps(applyOps(nil, r1.Ops), r2.Ops))
	if got != "foo\n" {
		t.Fatalf("split echo got %q, want %q", got, "foo\n")
	}

	// Invalid UTF-8 produces U+FFFD without panicking.
	res = s.Feed([]byte{0xff, 'a', 0xc3, 'b'})
	got = string(applyOps(nil, res.Ops))
	if got != "\ufffda\ufffdb" {
		t.Fatalf("invalid utf8 got %q, want %q", got, "\ufffda\ufffdb")
	}
}

func TestSanitizerCoalesce(t *testing.T) {
	s := NewSanitizer("host")
	res := s.Feed([]byte("abc\bd\rXY"))
	if len(res.Ops) != 2 || res.Ops[0].Kind != OpClearLine || !slices.Equal(res.Ops[1].Text, []rune("XY")) {
		t.Fatalf("unexpected ops: %+v", res.Ops)
	}
	// Clear line after newline stays inside chunk.
	res = s.Feed([]byte("keep\ndrop\rkept"))
	if got := string(applyOps(nil, res.Ops)); got != "keep\nkept" {
		t.Fatalf("got %q, want %q", got, "keep\nkept")
	}
	if len(res.Ops) != 1 || res.Ops[0].Kind != OpText || !strings.HasPrefix(string(res.Ops[0].Text), "keep\n") {
		t.Fatalf("expected single coalesced OpText, got %+v", res.Ops)
	}
}

func TestSanitizerEchoMismatchPreservesBytes(t *testing.T) {
	// Partial match within one chunk returns the tentatively matched bytes.
	s := NewSanitizer("host")
	s.RecordSent([]byte("ls\n"))
	got := string(applyOps(nil, s.Feed([]byte("late output\n")).Ops))
	if got != "late output\n" {
		t.Errorf("single-chunk mismatch: got %q, want %q", got, "late output\n")
	}

	// Partial match across chunks returns bytes held from the first chunk.
	s = NewSanitizer("host")
	s.RecordSent([]byte("ls\n"))
	r1 := s.Feed([]byte("l"))
	r2 := s.Feed([]byte("ate output\n"))
	got = string(applyOps(applyOps(nil, r1.Ops), r2.Ops))
	if got != "late output\n" {
		t.Errorf("cross-chunk mismatch: got %q, want %q", got, "late output\n")
	}

	// Skipped CR before mismatch is preserved too.
	s = NewSanitizer("host")
	s.RecordSent([]byte("ls\n"))
	got = string(applyOps(nil, s.Feed([]byte("ls\rfoo\n")).Ops))
	if got != "foo\n" {
		t.Errorf("CR mismatch: got %q, want %q", got, "foo\n")
	}

	// Line 1 committed before line 2 mismatches keeps line 1 canceled.
	s = NewSanitizer("host")
	s.RecordSent([]byte("ls\npwd\n"))
	got = string(applyOps(nil, s.Feed([]byte("ls\r\nother\n")).Ops))
	if got != "other\n" {
		t.Errorf("multi-line mismatch: got %q, want %q", got, "other\n")
	}

	// No-op space-backspace pairs emitted mid-echo (as by ksh93 under
	// TERM=dumb) cancel cleanly, and still restore cleanly on mismatch.
	s = NewSanitizer("host")
	s.RecordSent([]byte("printf 'RES_%s\\n' GAMGEE\n"))
	got = string(applyOps(nil, s.Feed([]byte("printf 'RES \b_%s\\n' GAMGEE\nRES_GAMGEE\n")).Ops))
	if got != "RES_GAMGEE\n" {
		t.Errorf("ksh93 space-bs echo: got %q, want %q", got, "RES_GAMGEE\n")
	}
	s = NewSanitizer("host")
	s.RecordSent([]byte("ab_cd\n"))
	got = string(applyOps(nil, s.Feed([]byte("ab \bXY\n")).Ops))
	if got != "abXY\n" {
		t.Errorf("space-bs mismatch: got %q, want %q", got, "abXY\n")
	}

	// Readline SIGWINCH prompt redraws (CR + blanking spaces + CR + prompt)
	// before, mid-way through, or right before the newline of an echoed
	// command cancel cleanly, both whole and byte-by-byte, and restore
	// bytes losslessly on mismatch.
	redrawCases := []struct {
		name   string
		prompt string
		sent   string
		in     string
		want   string
	}{
		{
			name:   "before echo",
			prompt: "$ ",
			sent:   "printf 'RES_%s\\n' GAMGEE\n",
			in:     "\r" + strings.Repeat(" ", 77) + "\r$ printf 'RES_%s\\n' GAMGEE\r\nRES_GAMGEE\r\n$ ",
			want:   "RES_GAMGEE\n$ ",
		},
		{
			name:   "mid echo",
			prompt: "$ ",
			sent:   "printf 'RES_%s\\n' GAMGEE\n",
			in:     "printf \r" + strings.Repeat(" ", 77) + "\r$ printf 'RES_%s\\n' GAMGEE\r\nRES_GAMGEE\r\n$ ",
			want:   "RES_GAMGEE\n$ ",
		},
		{
			name:   "before newline",
			prompt: "$ ",
			sent:   "ls\n",
			in:     "ls\r   \r$ ls\r\nOUT\n",
			want:   "OUT\n",
		},
		{
			name:   "space-prefixed prompt",
			prompt: " > ",
			sent:   "pwd\n",
			in:     "\r     \r > pwd\r\n/tmp\n",
			want:   "/tmp\n",
		},
		{
			name:   "mismatch after redraw preserves output",
			prompt: "$ ",
			sent:   "ls\n",
			in:     "\r   \r$ other\n",
			want:   "$ other\n",
		},
		{
			name:   "mismatch after CR at EOL preserves output",
			prompt: "$ ",
			sent:   "ls\n",
			in:     "ls\rfoo\n",
			want:   "foo\n",
		},
	}
	for _, tc := range redrawCases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewSanitizer("host")
			s.RecordSentPrompt([]byte(tc.prompt), []byte(tc.sent))
			got := string(applyOps(nil, s.Feed([]byte(tc.in)).Ops))
			if got != tc.want {
				t.Errorf("whole: got %q, want %q", got, tc.want)
			}
			s = NewSanitizer("host")
			s.RecordSentPrompt([]byte(tc.prompt), []byte(tc.sent))
			var buf []rune
			for i := 0; i < len(tc.in); i++ {
				buf = applyOps(buf, s.Feed([]byte{tc.in[i]}).Ops)
			}
			if string(buf) != tc.want {
				t.Errorf("byte-by-byte: got %q, want %q", string(buf), tc.want)
			}
		})
	}
}

func TestSanitizerStringsIntermediatesAndEraseLine(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"nF ESC % G", "a\x1b%Gb", "ab"},
		{"nF ESC # 8", "a\x1b#8b", "ab"},
		{"DCS", "a\x1bP1$r0m\x1b\\b", "ab"},
		{"APC", "a\x1b_app data\x1b\\b", "ab"},
		{"PM", "a\x1b^private\x1b\\b", "ab"},
		{"SOS", "a\x1bXstart\x1b\\b", "ab"},
		{"screen title", "a\x1bkmy title\x1b\\b", "ab"},
		{"CR CSI K NL", "abc\r\x1b[K\n", "\n"},
		{"CR CSI 0 K NL", "abc\r\x1b[0K\n", "\n"},
		{"CSI 2 K NL", "abc\x1b[2K\n", "\n"},
		{"CR CSI K text", "abc\r\x1b[Kdef", "def"},
		{"CSI K at EOL", "abc\x1b[K\n", "abc\n"},
		{"CSI 1 K", "abc\x1b[1Kdef", "def"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Whole chunk.
			s := NewSanitizer("host")
			got := string(applyOps(nil, s.Feed([]byte(tc.in)).Ops))
			if got != tc.want {
				t.Errorf("whole %q: got %q, want %q", tc.in, got, tc.want)
			}
			// One byte at a time.
			s = NewSanitizer("host")
			var buf []rune
			for i := 0; i < len(tc.in); i++ {
				buf = applyOps(buf, s.Feed([]byte{tc.in[i]}).Ops)
			}
			if string(buf) != tc.want {
				t.Errorf("byte-by-byte %q: got %q, want %q", tc.in, string(buf), tc.want)
			}
		})
	}
}

func TestSanitizerEscEdgeCasesAndUTF8(t *testing.T) {
	// Back-to-back ESC followed by CSI must strip the CSI sequence.
	s := NewSanitizer("host")
	if got := string(applyOps(nil, s.Feed([]byte("a\x1b\x1b[31mb\x1b[0mc")).Ops)); got != "abc" {
		t.Errorf("double ESC: got %q, want %q", got, "abc")
	}

	// Overflowed OSC 7 must not report a truncated path.
	longPath := "/" + strings.Repeat("a", maxEscLen+100)
	s = NewSanitizer("host")
	res := s.Feed([]byte("\x1b]7;file://" + longPath + "\x07"))
	if res.PWD != "" {
		t.Errorf("overflowed OSC 7 reported PWD %q, want empty", res.PWD)
	}
	// A subsequent valid OSC 7 must still work after escOverflow resets.
	res = s.Feed([]byte("\x1b]7;file:///tmp\x07"))
	if res.PWD != "/tmp" {
		t.Errorf("valid OSC 7 after overflow: got %q, want /tmp", res.PWD)
	}

	// Control characters (including percent-encoded NUL/newline) in OSC 7
	// and awd paths must be rejected.
	for _, seq := range []string{
		"\x1b]7;file:///tmp/bad%00dir\x07",
		"\x1b]7;file:///tmp/bad%0adir\x07",
		"\x1b];/tmp/bad\x00dir\x07",
		"\x1b];/tmp/bad\ndir\x07",
		"\x1b];/tmp/bad\x7fdir\x07",
	} {
		s = NewSanitizer("host")
		if got := s.Feed([]byte(seq)).PWD; got != "" {
			t.Errorf("control char in %q reported PWD %q, want empty", seq, got)
		}
	}

	// Invalid UTF-8 lead bytes must emit U+FFFD immediately without
	// stalling in utf8Buf.
	for _, b := range []byte{0xC0, 0xC1, 0xF5, 0xFF} {
		s = NewSanitizer("host")
		got := string(applyOps(nil, s.Feed([]byte{b}).Ops))
		if got != "\uFFFD" {
			t.Errorf("invalid lead byte 0x%02x: got %q, want U+FFFD", b, got)
		}
	}
}
