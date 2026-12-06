package frame

import "github.com/go-text/typesetting/segmenter"

// EachCluster calls fn for each Unicode extended grapheme cluster (UAX #29) in
// text, passing its rune range [start, end), and stops early if fn returns
// false.  Newlines, carriage returns, and tabs are always single-rune clusters
// (breaking UAX #29 rule GB3's CR+LF) so that line layout can treat every '\n'
// and '\t' on its own.
func EachCluster(text []rune, fn func(start, end int) bool) {
	var seg segmenter.Segmenter
	eachCluster(&seg, text, fn)
}

func eachCluster(seg *segmenter.Segmenter, text []rune, fn func(start, end int) bool) {
	n := len(text)
	for i := 0; i < n; {
		r := text[i]
		if isStandalone(r) || (r < 0x80 && (i+1 == n || text[i+1] < 0x80)) {
			if !fn(i, i+1) {
				return
			}
			i++
			continue
		}
		// Scan to the end of the non-ASCII span, stopping before any
		// standalone separator or after an ASCII rune followed by
		// another ASCII rune (which cannot join under UAX #29 once
		// CR+LF is split).
		end := i + 1
		for end < n {
			c := text[end]
			if isStandalone(c) {
				break
			}
			if c < 0x80 && (end+1 == n || text[end+1] < 0x80) {
				end++
				break
			}
			end++
		}
		for segStart := i; segStart < end; {
			seg.Init(text[segStart:end])
			it := seg.GraphemeIterator()
			restarted := false
			for it.Next() {
				g := it.Grapheme()
				c0 := segStart + g.Offset
				c1 := c0 + len(g.Text)
				// Work around a bug in typesetting/segmenter's GB11
				// state machine (v0.3.5): two adjacent
				// Extended_Pictographic runes reset pictoSequence to
				// noPictoSequence, splitting a following ZWJ sequence
				// right after its ZWJ.  Restarting at c0 restores the
				// clean initial state.
				if c0 > segStart && c1 < end && text[c1-1] == '\u200D' {
					segStart = c0
					restarted = true
					break
				}
				if !fn(c0, c1) {
					return
				}
			}
			if !restarted {
				break
			}
		}
		i = end
	}
}

// NextCluster returns the rune offset immediately after the grapheme cluster
// containing pos, or len(text) if pos is at or past the end.
func NextCluster(text []rune, pos int) int {
	n := len(text)
	if pos < 0 {
		pos = 0
	}
	if pos >= n {
		return n
	}
	r := text[pos]
	if isStandalone(r) {
		return pos + 1
	}
	if r < 0x80 && (pos+1 == n || text[pos+1] < 0x80) && (pos == 0 || text[pos-1] < 0x80) {
		return pos + 1
	}
	lo, hi := spanAround(text, pos)
	out := pos + 1
	EachCluster(text[lo:hi], func(start, end int) bool {
		if lo+start <= pos && pos < lo+end {
			out = lo + end
			return false
		}
		return true
	})
	return out
}

// PrevCluster returns the start offset of the grapheme cluster containing
// pos-1, or 0 if pos <= 0.
func PrevCluster(text []rune, pos int) int {
	if pos <= 0 {
		return 0
	}
	if pos > len(text) {
		pos = len(text)
	}
	r := text[pos-1]
	if isStandalone(r) {
		return pos - 1
	}
	if r < 0x80 && (pos-1 == 0 || text[pos-2] < 0x80) {
		return pos - 1
	}
	lo, hi := spanAround(text, pos-1)
	out := pos - 1
	EachCluster(text[lo:hi], func(start, end int) bool {
		if lo+start <= pos-1 && pos-1 < lo+end {
			out = lo + start
			return false
		}
		return true
	})
	return out
}

// spanAround returns a subslice [lo, hi) containing idx whose boundaries are
// guaranteed to be grapheme cluster boundaries, preserving context needed for
// stateful UAX #29 rules such as regional-indicator pairing and ZWJ sequences.
func spanAround(text []rune, idx int) (lo, hi int) {
	n := len(text)
	lo = idx
	for lo > 0 {
		prev := text[lo-1]
		if isStandalone(prev) {
			break
		}
		if prev < 0x80 && text[lo] < 0x80 {
			break
		}
		lo--
	}
	hi = idx + 1
	for hi < n {
		cur := text[hi]
		if isStandalone(cur) {
			break
		}
		if text[hi-1] < 0x80 && cur < 0x80 {
			break
		}
		hi++
	}
	return lo, hi
}

func isStandalone(r rune) bool {
	return r == '\n' || r == '\r' || r == '\t'
}
