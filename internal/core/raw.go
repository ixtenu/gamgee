package core

import (
	"slices"
	"unicode/utf8"
)

// Bytes that are not text.  A file need not be UTF-8 throughout: it may be in
// Latin-1, end in a character cut short, or hold NUL bytes.  sam makes each
// byte that is not part of a character U+FFFD and drops each NUL, so writing
// such a file changes it.  Gamgee keeps them instead.  Each is read as a raw
// rune, U+DC00 plus the byte, and writing turns the raw rune back into the
// byte, as Python's surrogateescape does.  Raw runes are surrogates, which
// UTF-8 cannot encode, so decoding text never makes one, and no character of
// the file can be taken for one.
//
// This applies to whatever is read as the text of a file: files, the output of
// shell commands, and saves of unwritten changes.  Writing files and saves,
// sending text to shell commands, and p in line-editor mode give the bytes
// back.  Text sent to the terminal, to be shown or put on the clipboard, is
// UTF-8, in which a surrogate becomes U+FFFD, so a raw rune is shown as �.

const rawbase = 0xDC00

// rawrune returns the raw rune for byte c.
func rawrune(c byte) rune { return rawbase + rune(c) }

// israw reports whether r is a raw rune.
func israw(r rune) bool { return r&^0xFF == rawbase }

// hasraw reports whether text contains any raw rune.
func hasraw(text []rune) bool { return slices.ContainsFunc(text, israw) }

// decodeCmd decodes bytes of command input, turning each byte that is not part
// of a UTF-8 character into a raw rune while leaving NUL bytes as 0 for inputc
// to drop.
func decodeCmd(p []byte) []rune {
	text := make([]rune, 0, len(p))
	for i := 0; i < len(p); {
		c := p[i]
		if c < utf8.RuneSelf {
			text = append(text, rune(c))
			i++
			continue
		}
		r, w := utf8.DecodeRune(p[i:])
		if r == utf8.RuneError && w == 1 {
			r = rawrune(c)
		}
		text = append(text, r)
		i += w
	}
	return text
}

// decode appends the runes of the bytes p to text, each NUL and each byte that
// is not part of a UTF-8 character as a raw rune.  It returns the runes, how
// many bytes of p it used, and how many raw runes it made.  Unless all is set,
// a character cut short at the end of p is left unused, for the caller to give
// again with the bytes that complete it.
func decode(text []rune, p []byte, all bool) (_ []rune, used, raw int) {
	i := 0
	for i < len(p) {
		c := p[i]
		if c < utf8.RuneSelf {
			if c == 0 {
				text = append(text, rawrune(c))
				raw++
			} else {
				text = append(text, rune(c))
			}
			i++
			continue
		}
		if !all && !utf8.FullRune(p[i:]) {
			break
		}
		r, w := utf8.DecodeRune(p[i:])
		if r == utf8.RuneError && w == 1 {
			r = rawrune(c)
			raw++
		}
		text = append(text, r)
		i += w
	}
	return text, i, raw
}

// encode appends to p the bytes of text: UTF-8, but each raw rune as the byte
// it stands for.
func encode(p []byte, text []rune) []byte {
	for _, r := range text {
		if israw(r) {
			p = append(p, byte(r))
		} else {
			p = utf8.AppendRune(p, r)
		}
	}
	return p
}

// warnraw warns that n bytes just read were not UTF-8 text.
func (s *Sam) warnraw(n int) {
	switch {
	case n == 1:
		s.dprint("?warning: 1 byte that is not UTF-8 text is shown as �\n")
	case n > 1:
		s.dprint("?warning: %d bytes that are not UTF-8 text are shown as �\n", n)
	}
}
