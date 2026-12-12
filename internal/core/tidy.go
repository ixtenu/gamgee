package core

// Changes made to a file's text as it is written: removing white space from the
// ends of lines, for files whose trim option is set, and ending the last line
// with a newline, for files whose finalnl option is set.
//
// The text is changed in the file being edited as well as in what is written,
// so that the two agree afterwards.  Both are one change, which u undoes like
// any other.  Only spaces and tabs count as white space.  Neither is done
// unless the whole file is written: w with an address writes just what it is
// given.

// A tidy is what writing changes in one file, with what is needed to put dot
// and the mark right once the change has been applied.
type tidy struct {
	f         *File
	cuts      []Range // in the text as it was, in order
	dot, mark Range   // as they were
}

// trailing returns the runs of spaces and tabs that end a line of text, or the
// text itself.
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

// tidy logs the changes that the options o make to f as the whole of it is
// written: the removal of the white space that ends its lines, which it
// returns, and the addition of a final newline, which it reports.  The caller
// leaves the ranges out of what it writes and adds the newline; the change
// itself is applied when the command's other changes are.  A file that would be
// written empty is not given a newline.
func (s *Sam) tidy(f *File, o Options) (cuts []Range, nl bool) {
	if o.Trim {
		cuts = trailing(f.b.c)
	}
	if o.FinalNL {
		end := f.b.nc()
		if len(cuts) > 0 && cuts[len(cuts)-1].p2 == end {
			end = cuts[len(cuts)-1].p1 // a run of white space follows no other
		}
		nl = end > 0 && f.b.c[end-1] != '\n'
	}
	if len(cuts) == 0 && !nl {
		return nil, false
	}
	s.tidies = append(s.tidies, tidy{f: f, cuts: cuts, dot: f.dot.r, mark: f.mark})
	for _, c := range cuts {
		s.logdelete(f, c.p1, c.p2)
	}
	if nl {
		s.loginsert(f, f.b.nc(), []rune{'\n'})
	}
	// The file will be written and so unmodified.  Undoing the change must
	// leave it marked modified, since the text will no longer be what is on
	// disk: record the state before this change as modified.
	f.prevmod = true
	return cuts, nl
}

// move maps a position in the text as it was to where that text is now.  A
// final newline is added after every position that dot or the mark can hold, so
// it moves none of them.
func (t *tidy) move(p Posn) Posn {
	gone := Posn(0)
	for _, c := range t.cuts {
		if p <= c.p1 {
			break
		}
		gone += min(p, c.p2) - c.p1
	}
	return p - gone
}

// tidydone is called once the changes logged by tidy have been applied.
// Applying a change moves dot and the mark only when it lies wholly before
// them; this puts them back on the text they were on.
func (s *Sam) tidydone() {
	for _, t := range s.tidies {
		f := t.f
		if f.deleted || s.whichmenu(f) < 0 {
			continue
		}
		nc := f.b.nc()
		f.dot.r = Range{min(t.move(t.dot.p1), nc), min(t.move(t.dot.p2), nc)}
		f.ndot = f.dot
		f.mark = Range{min(t.move(t.mark.p1), nc), min(t.move(t.mark.p2), nc)}
		if f.rasp.init {
			s.telldot(f)
		}
	}
	s.tidies = nil
}
