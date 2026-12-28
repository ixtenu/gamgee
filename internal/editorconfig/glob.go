package editorconfig

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxPatternBytes = 4096
	maxBraceDepth   = 32
	maxNumBytes     = 20 // len("-9223372036854775808")
)

type stateOp uint8

const (
	stMatch stateOp = iota
	stLit
	stAny
	stAnyNonSlash
	stClass
	stNumRange
	stSplit
)

type runeRange struct {
	lo, hi rune
}

type charClass struct {
	neg    bool
	ranges []runeRange
}

func foldEqual(a, b rune) bool {
	if a == b {
		return true
	}
	if a < utf8.RuneSelf && b < utf8.RuneSelf {
		if 'A' <= a && a <= 'Z' {
			a += 'a' - 'A'
		}
		if 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		return a == b
	}
	for f := unicode.SimpleFold(a); f != a; f = unicode.SimpleFold(f) {
		if f == b {
			return true
		}
	}
	return false
}

func foldInRange(r, lo, hi rune) bool {
	if r >= lo && r <= hi {
		return true
	}
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		if f >= lo && f <= hi {
			return true
		}
	}
	return false
}

func (c charClass) match(r rune, fold bool) bool {
	if r == '/' {
		return false
	}
	in := false
	for _, rr := range c.ranges {
		if fold {
			if foldInRange(r, rr.lo, rr.hi) {
				in = true
				break
			}
		} else if r >= rr.lo && r <= rr.hi {
			in = true
			break
		}
	}
	return in != c.neg
}

type state struct {
	op    stateOp
	lit   rune
	class int
	lo    int64
	hi    int64
	out   int
	out1  int
}

type globProg struct {
	states  []state
	classes []charClass
	start   int
}

// Match reports whether name matches the EditorConfig glob pattern, using
// case-sensitive comparison and '/' as the path separator.  Malformed brackets
// or braces are treated as literal characters, matching the EditorConfig
// specification, and numeric ranges are checked without expanding them.
func Match(pattern, name string) bool {
	if len(pattern) > maxPatternBytes {
		return false
	}
	p := compileGlob(pattern)
	return p.match(name, false)
}

// MatchFold reports whether name matches the EditorConfig glob pattern using
// Unicode simple case folding without mutating character-class ranges in the
// pattern.
func MatchFold(pattern, name string) bool {
	if len(pattern) > maxPatternBytes {
		return false
	}
	p := compileGlob(pattern)
	return p.match(name, true)
}

func compileGlob(pattern string) globProg {
	var b globBuilder
	runes := []rune(pattern)
	start, end := b.compileSeq(runes, 0, true)
	m := b.add(state{op: stMatch})
	b.patch(end, m)
	return globProg{
		states:  b.states,
		classes: b.classes,
		start:   start,
	}
}

type globBuilder struct {
	states  []state
	classes []charClass
}

func (b *globBuilder) add(s state) int {
	id := len(b.states)
	b.states = append(b.states, s)
	return id
}

// patch connects every dangling state exit in exits to target.  Negative exit
// indices refer to out1 of state -(e+1); non-negative indices refer to out of
// state e.
func (b *globBuilder) patch(exits []int, target int) {
	for _, e := range exits {
		if e < 0 {
			b.states[-(e + 1)].out1 = target
		} else {
			b.states[e].out = target
		}
	}
}

func out1Ref(id int) int { return -(id + 1) }

// compileSeq compiles pat into an NFA fragment and returns its start state and
// list of dangling exits.  An empty pattern produces an epsilon pass-through
// state.
func (b *globBuilder) compileSeq(pat []rune, depth int, segStart bool) (int, []int) {
	start := -1
	var exits []int
	appendFrag := func(fStart int, fExits []int) {
		if start < 0 {
			start = fStart
		} else {
			b.patch(exits, fStart)
		}
		exits = fExits
	}

	i := 0
	n := len(pat)
	atSegStart := segStart

	for i < n {
		if atSegStart && i+2 < n && pat[i] == '*' && pat[i+1] == '*' && pat[i+2] == '/' {
			// Segment-initial "**/": match nothing or any prefix
			// ending in "/".
			s, e := b.starSlash()
			appendFrag(s, e)
			i += 3
			continue
		}
		r := pat[i]
		switch r {
		case '\\':
			if i+1 < n {
				id := b.add(state{op: stLit, lit: pat[i+1]})
				appendFrag(id, []int{id})
				i += 2
			} else {
				id := b.add(state{op: stLit, lit: '\\'})
				appendFrag(id, []int{id})
				i++
			}
			atSegStart = false
		case '?':
			id := b.add(state{op: stAnyNonSlash})
			appendFrag(id, []int{id})
			i++
			atSegStart = false
		case '*':
			if i+1 < n && pat[i+1] == '*' {
				s, e := b.anyLoop(stAny)
				appendFrag(s, e)
				i += 2
			} else {
				s, e := b.anyLoop(stAnyNonSlash)
				appendFrag(s, e)
				i++
			}
			atSegStart = false
		case '/':
			// "/**/" matches "/" or "/.../", leaving the second
			// "/" in pat so chained "/**/**/" patterns work.
			if i+3 < n && pat[i+1] == '*' && pat[i+2] == '*' && pat[i+3] == '/' {
				s, e := b.slashStar()
				appendFrag(s, e)
				i += 3
				atSegStart = false
			} else {
				id := b.add(state{op: stLit, lit: '/'})
				appendFrag(id, []int{id})
				i++
				atSegStart = true
			}
		case '[':
			if cc, end, ok := parseClass(pat, i); ok {
				ci := len(b.classes)
				b.classes = append(b.classes, cc)
				id := b.add(state{op: stClass, class: ci})
				appendFrag(id, []int{id})
				i = end + 1
			} else {
				id := b.add(state{op: stLit, lit: '['})
				appendFrag(id, []int{id})
				i++
			}
			atSegStart = false
		case '{':
			if depth < maxBraceDepth {
				if end, branches, ok := parseBraces(pat, i); ok {
					if len(branches) > 1 {
						s, e := b.compileAlt(branches, depth+1, atSegStart)
						appendFrag(s, e)
						i = end + 1
						atSegStart = false
						continue
					}
					if lo, hi, ok := parseNumRange(branches[0]); ok {
						id := b.add(state{op: stNumRange, lo: lo, hi: hi})
						appendFrag(id, []int{id})
						i = end + 1
						atSegStart = false
						continue
					}
					// Single non-range "{inner}": literal
					// braces around inner.
					open := b.add(state{op: stLit, lit: '{'})
					appendFrag(open, []int{open})
					is, ie := b.compileSeq(branches[0], depth+1, false)
					appendFrag(is, ie)
					cl := b.add(state{op: stLit, lit: '}'})
					appendFrag(cl, []int{cl})
					i = end + 1
					atSegStart = false
					continue
				}
			}
			id := b.add(state{op: stLit, lit: '{'})
			appendFrag(id, []int{id})
			i++
			atSegStart = false
		default:
			id := b.add(state{op: stLit, lit: r})
			appendFrag(id, []int{id})
			i++
			atSegStart = false
		}
	}

	if start < 0 {
		// Empty sequence: single unconditional epsilon forwarder.
		id := b.add(state{op: stSplit, out: -1, out1: -1})
		return id, []int{id}
	}
	return start, exits
}

func (b *globBuilder) anyLoop(op stateOp) (int, []int) {
	sp := b.add(state{op: stSplit, out: -1, out1: -1})
	body := b.add(state{op: op, out: sp})
	b.states[sp].out = body
	return sp, []int{out1Ref(sp)}
}

// starSlash builds (?:.*/)? for a leading "**/".
func (b *globBuilder) starSlash() (int, []int) {
	sp := b.add(state{op: stSplit, out: -1, out1: -1})
	loopStart, loopExits := b.anyLoop(stAny)
	slash := b.add(state{op: stLit, lit: '/'})
	b.patch(loopExits, slash)
	b.states[sp].out = loopStart
	return sp, []int{slash, out1Ref(sp)}
}

// slashStar builds (?:/.*)? for the "/**" prefix of "/**/".
func (b *globBuilder) slashStar() (int, []int) {
	sp := b.add(state{op: stSplit, out: -1, out1: -1})
	slash := b.add(state{op: stLit, lit: '/'})
	loopStart, loopExits := b.anyLoop(stAny)
	b.states[slash].out = loopStart
	b.states[sp].out = slash
	return sp, append(loopExits, out1Ref(sp))
}

func (b *globBuilder) compileAlt(branches [][]rune, depth int, segStart bool) (int, []int) {
	s, exits := b.compileSeq(branches[0], depth, segStart)
	for _, br := range branches[1:] {
		bs, be := b.compileSeq(br, depth, segStart)
		sp := b.add(state{op: stSplit, out: s, out1: bs})
		s = sp
		exits = append(exits, be...)
	}
	return s, exits
}

// parseClass parses an EditorConfig "[...]" character class starting at pat[i].
// It returns ok=false if there is no unescaped ']' or if an unescaped '/'
// appears inside the brackets.
func parseClass(pat []rune, i int) (charClass, int, bool) {
	n := len(pat)
	end := -1
	for p := i + 1; p < n; p++ {
		if pat[p] == '\\' && p+1 < n {
			p++
			continue
		}
		if pat[p] == '/' {
			return charClass{}, 0, false
		}
		if pat[p] == ']' {
			end = p
			break
		}
	}
	if end < 0 {
		return charClass{}, 0, false
	}

	var cc charClass
	p := i + 1
	if p < end && pat[p] == '!' {
		cc.neg = true
		p++
	}
	readItem := func() (r rune, escaped bool) {
		if pat[p] == '\\' && p+1 < end {
			r = pat[p+1]
			p += 2
			return r, true
		}
		r = pat[p]
		p++
		return r, false
	}
	for p < end {
		c1, _ := readItem()
		if p+1 < end && pat[p] == '-' {
			p++ // consume '-'
			c2, _ := readItem()
			if c1 <= c2 {
				cc.ranges = append(cc.ranges, runeRange{lo: c1, hi: c2})
			}
			continue
		}
		cc.ranges = append(cc.ranges, runeRange{lo: c1, hi: c1})
	}
	return cc, end, true
}

// parseBraces finds the matching unescaped '}' for pat[i] == '{' and splits
// top-level unescaped commas into branches.  Brackets and nested braces are
// respected.
func parseBraces(pat []rune, i int) (end int, branches [][]rune, ok bool) {
	n := len(pat)
	depth := 1
	inClass := false
	segStart := i + 1
	for p := i + 1; p < n; p++ {
		r := pat[p]
		if r == '\\' && p+1 < n {
			p++
			continue
		}
		if inClass {
			if r == '/' || r == ']' {
				inClass = false
			}
			continue
		}
		switch r {
		case '[':
			// Enter bracket mode only if '[' closes without '/'.
			if _, _, valid := parseClass(pat, p); valid {
				inClass = true
			}
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				branches = append(branches, pat[segStart:p])
				return p, branches, true
			}
		case ',':
			if depth == 1 {
				branches = append(branches, pat[segStart:p])
				segStart = p + 1
			}
		}
	}
	return 0, nil, false
}

// parseNumRange parses "num1..num2" where both endpoints are canonical base-10
// integers ("0" or optional '-' followed by [1-9][0-9]*) fitting in int64,
// matching the exact syntax accepted by matchNumRange.
func parseNumRange(inner []rune) (lo, hi int64, ok bool) {
	s := string(inner)
	a, b, found := strings.Cut(s, "..")
	if !found || !isCanonicalInt(a) || !isCanonicalInt(b) {
		return 0, 0, false
	}
	n1, err1 := strconv.ParseInt(a, 10, 64)
	n2, err2 := strconv.ParseInt(b, 10, 64)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	if n1 > n2 {
		n1, n2 = n2, n1
	}
	return n1, n2, true
}

func isCanonicalInt(s string) bool {
	if s == "" {
		return false
	}
	if s == "0" {
		return true
	}
	i := 0
	if s[0] == '-' {
		i = 1
	}
	if i >= len(s) || s[i] < '1' || s[i] > '9' {
		return false
	}
	for i++; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (p *globProg) match(s string, fold bool) bool {
	if len(p.states) == 0 {
		return false
	}
	const slots = maxNumBytes + 1
	var ring [slots][]int
	vis := make([]int, len(p.states))
	var stack []int

	ring[0] = append(ring[0], p.start)
	for pos := 0; pos <= len(s); pos++ {
		slot := pos % slots
		cur := ring[slot]
		ring[slot] = cur[:0]
		if len(cur) == 0 {
			continue
		}

		gen := pos + 1
		stack = append(stack[:0], cur...)
		var r rune
		var rlen int
		hasRune := pos < len(s)
		if hasRune {
			r, rlen = utf8.DecodeRuneInString(s[pos:])
		}

		for len(stack) > 0 {
			id := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if id < 0 || vis[id] == gen {
				continue
			}
			vis[id] = gen
			st := p.states[id]

			switch st.op {
			case stMatch:
				if !hasRune {
					return true
				}
			case stSplit:
				if st.out >= 0 {
					stack = append(stack, st.out)
				}
				if st.out1 >= 0 {
					stack = append(stack, st.out1)
				}
			case stLit:
				if hasRune && (r == st.lit || (fold && foldEqual(r, st.lit))) {
					next := (pos + rlen) % slots
					ring[next] = append(ring[next], st.out)
				}
			case stAny:
				if hasRune {
					next := (pos + rlen) % slots
					ring[next] = append(ring[next], st.out)
				}
			case stAnyNonSlash:
				if hasRune && r != '/' {
					next := (pos + rlen) % slots
					ring[next] = append(ring[next], st.out)
				}
			case stClass:
				if hasRune && p.classes[st.class].match(r, fold) {
					next := (pos + rlen) % slots
					ring[next] = append(ring[next], st.out)
				}
			case stNumRange:
				if !hasRune {
					continue
				}
				matchNumRange(s, pos, st.lo, st.hi, func(endPos int) {
					next := endPos % slots
					ring[next] = append(ring[next], st.out)
				})
			}
		}
	}
	return false
}

// matchNumRange calls fn with every end byte position in s starting at pos
// whose slice is a canonical base-10 integer in [lo, hi].
func matchNumRange(s string, pos int, lo, hi int64, fn func(endPos int)) {
	rem := s[pos:]
	if len(rem) == 0 {
		return
	}
	c0 := rem[0]
	if c0 == '0' {
		if lo <= 0 && 0 <= hi {
			fn(pos + 1)
		}
		return
	}
	start := 0
	if c0 == '-' {
		if lo >= 0 || len(rem) < 2 || rem[1] < '1' || rem[1] > '9' {
			return
		}
		start = 1
	} else if c0 < '1' || c0 > '9' {
		return
	}

	limit := min(len(rem), maxNumBytes)
	for end := start + 1; end <= limit; end++ {
		if rem[end-1] < '0' || rem[end-1] > '9' {
			break
		}
		v, err := strconv.ParseInt(rem[:end], 10, 64)
		if err != nil {
			break
		}
		if v >= lo && v <= hi {
			fn(pos + end)
		}
	}
}
