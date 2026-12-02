package core

// Removing white space from the ends of lines when a file is written, for
// files whose trim option is set.
//
// The white space is removed from the file being edited as well as left out
// of what is written, so that the two agree afterwards. It is one change,
// which u undoes like any other. Only spaces and tabs count, and only when
// the whole file is written: w with an address writes just what it is given.

// A trim is the white space removed from one file, with what is needed to
// put dot and the mark right once the change has been applied.
type trim struct {
	f         *File
	cuts      []Range // in the text as it was, in order
	dot, mark Range   // as they were
}

// trailing returns the runs of spaces and tabs that end a line of text, or
// the text itself.
func trailing(text []rune) []Range {
	var cuts []Range
	start := Posn(-1)
	for i, c := range text {
		switch c {
		case ' ', '\t':
			if start < 0 {
				start = Posn(i)
			}
		case '\n':
			if start >= 0 {
				cuts = append(cuts, Range{start, Posn(i)})
			}
			start = -1
		default:
			start = -1
		}
	}
	if start >= 0 {
		cuts = append(cuts, Range{start, Posn(len(text))})
	}
	return cuts
}

// trimtrailing logs the removal of the white space that ends the lines of f
// and returns where it was. The caller leaves those ranges out of what it
// writes; the change itself is applied when the command's other changes are.
func (s *Sam) trimtrailing(f *File) []Range {
	cuts := trailing(f.b.c)
	if len(cuts) == 0 {
		return nil
	}
	s.trims = append(s.trims, trim{f: f, cuts: cuts, dot: f.dot.r, mark: f.mark})
	for _, c := range cuts {
		s.logdelete(f, c.p1, c.p2)
	}
	// The file will be written and so unmodified. Undoing the removal must
	// leave it marked modified, since the text will no longer be what is on
	// disk: record the state before this change as modified.
	f.prevmod = true
	return cuts
}

// move maps a position in the text as it was to where that text is now.
func (t *trim) move(p Posn) Posn {
	gone := Posn(0)
	for _, c := range t.cuts {
		if p <= c.p1 {
			break
		}
		gone += min(p, c.p2) - c.p1
	}
	return p - gone
}

// trimdone is called once the changes logged by trimtrailing have been
// applied. Applying a change moves dot and the mark only when it lies wholly
// before them; this puts them back on the text they were on.
func (s *Sam) trimdone() {
	for _, t := range s.trims {
		f := t.f
		f.dot.r = Range{t.move(t.dot.p1), t.move(t.dot.p2)}
		f.ndot = f.dot
		f.mark = Range{t.move(t.mark.p1), t.move(t.mark.p2)}
		if f.rasp.init {
			s.telldot(f)
		}
	}
	s.trims = nil
}
