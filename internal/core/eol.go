package core

// Line endings.  A file whose lines end in CR LF is edited as though they ended
// in LF alone: reading a file turns each CR LF into LF, and writing a file
// whose crlf option is set turns each LF back into CR LF.  The option is set
// for a file whose lines mostly ended in CR LF when it was read, so the CRs
// never reach the text being edited, where they would show and get in the way
// of patterns such as /x$/.
//
// Only reading and writing files converts: text from shell commands and text
// sent to them are left alone.  A CR that does not come before an LF is kept,
// so a file all of whose lines end in CR LF is written back exactly as it was
// read; one that mixes the two endings is written with only one of them.

// A lineends converts the line endings of text read from a file, a piece at a
// time, and counts each kind as it goes.
type lineends struct {
	lf, crlf int  // lines that ended in LF alone, and in CR LF
	cr       bool // the last piece ended in a CR, held back until what follows is seen
}

// convert returns text with each CR LF made LF, reusing text's storage.  A CR
// at the end of text is held back; finish returns it if no more text follows.
func (e *lineends) convert(text []rune) []rune {
	if e.cr {
		e.cr = false
		text = append([]rune{'\r'}, text...)
	}
	out := text[:0]
	dropped := false // the character before was a CR, left out
	for i, c := range text {
		switch {
		case c == '\r' && i+1 == len(text):
			e.cr = true
			continue
		case c == '\r' && text[i+1] == '\n':
			dropped = true
			continue
		case c == '\n' && dropped:
			e.crlf++
		case c == '\n':
			e.lf++
		}
		dropped = false
		out = append(out, c)
	}
	return out
}

// finish returns the CR that convert held back, if any.
func (e *lineends) finish() []rune {
	if e.cr {
		e.cr = false
		return []rune{'\r'}
	}
	return nil
}

// all converts the whole of a text.
func (e *lineends) all(text []rune) []rune {
	return append(e.convert(text), e.finish()...)
}

// found returns the options implied by the line endings seen: crlf if most
// lines ended in CR LF, nocrlf if most ended in LF, and nothing if no line
// ended at all.
func (e *lineends) found() OptionSet {
	if e.lf == 0 && e.crlf == 0 {
		return OptionSet{}
	}
	crlf := e.crlf > e.lf
	return OptionSet{CRLF: &crlf}
}

// warneol warns if writing f, which has just been read as the file name, would
// change some of the line endings that e saw: if the file mixed the two kinds,
// or if an option set elsewhere asks for the other kind.  The name and what e
// found may not yet be f's: both are logged changes.
func (s *Sam) warneol(f *File, name []rune, e *lineends) {
	if s.optionsnamed(f, name, e.found(), 0).CRLF {
		if e.lf > 0 {
			s.warn(Wtocrlf)
		}
	} else if e.crlf > 0 {
		s.warn(Wtolf)
	}
}
