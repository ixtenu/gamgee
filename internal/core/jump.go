package core

import "slices"

// Jump history: a per-session navigation stack for the j command (j / j N to
// jump back, j- / j-N to jump forward, matching u's signed-count syntax).
// Positions are recorded as (*File, Range, origin) entries, kept up to date
// across edits by raspInsert/raspDelete and pruned when files are closed.

const maxJumps = 100

type jumpPos struct {
	f         *File
	r         Range
	origin    Posn
	hasOrigin bool
}

func makeJumpPos(f *File, r Range, origin Posn, hasOrigin bool) jumpPos {
	nc := f.b.nc()
	r.p1 = min(max(r.p1, 0), nc)
	r.p2 = min(max(r.p2, r.p1), nc)
	jp := jumpPos{f: f, r: r}
	if hasOrigin {
		jp.origin = min(max(origin, 0), nc)
		jp.hasOrigin = true
	}
	return jp
}

// recordjump records (f, r) and f's current scroll origin as the position left
// before a navigation jump, discarding any forward history beyond jumpIdx.
func (s *Sam) recordjump(f *File, r Range) {
	if f == nil {
		return
	}
	s.recordjumpOrigin(f, r, f.torigin, f.hasOrigin)
}

func (s *Sam) recordjumpOrigin(f *File, r Range, origin Posn, hasOrigin bool) {
	if s.nest > 0 || s.stream || f == nil || f == s.cmd || f.isShell() || f.unread {
		return
	}
	jp := makeJumpPos(f, r, origin, hasOrigin)
	if s.jumpIdx < len(s.jumps) {
		s.jumps = s.jumps[:s.jumpIdx]
	}
	if n := len(s.jumps); n > 0 && s.jumps[n-1].f == jp.f && s.jumps[n-1].r == jp.r {
		if jp.hasOrigin {
			s.jumps[n-1].origin = jp.origin
			s.jumps[n-1].hasOrigin = true
		}
		return
	}
	s.jumps = append(s.jumps, jp)
	if len(s.jumps) > maxJumps {
		s.jumps = s.jumps[len(s.jumps)-maxJumps:]
	}
	s.jumpIdx = len(s.jumps)
}

func (s *Sam) saveJumpSlot(idx int, f *File) {
	jp := makeJumpPos(f, f.dot.r, f.torigin, f.hasOrigin)
	if !jp.hasOrigin {
		prev := s.jumps[idx]
		if prev.f == jp.f && prev.r == jp.r && prev.hasOrigin {
			jp.origin = prev.origin
			jp.hasOrigin = true
		}
	}
	s.jumps[idx] = jp
}

func shiftOriginDelete(f *File, origin, p1, p2 Posn) Posn {
	if p2 < origin {
		return origin - (p2 - p1)
	}
	if p1 < origin {
		// The deletion crossed origin or removed the rune immediately
		// before it; clamp to p1 and snap to the start of that line so
		// restoring the view does not begin mid-line.
		o := min(p1, f.b.nc())
		for o > 0 && filereadc(f, o-1) != '\n' {
			o--
		}
		return o
	}
	return origin
}

func (s *Sam) clearjumps() {
	s.jumps = nil
	s.jumpIdx = 0
	s.justSwitched = nil
}

func (s *Sam) jumpInsert(f *File, p1, n Posn) {
	for i := range s.jumps {
		if s.jumps[i].f != f {
			continue
		}
		if p1 < s.jumps[i].r.p1 {
			s.jumps[i].r.p1 += n
			s.jumps[i].r.p2 += n
		} else if p1 < s.jumps[i].r.p2 {
			s.jumps[i].r.p2 += n
		}
		if s.jumps[i].hasOrigin && p1 < s.jumps[i].origin {
			s.jumps[i].origin += n
		}
	}
}

func (s *Sam) jumpDelete(f *File, p1, p2 Posn) {
	n := p2 - p1
	for i := range s.jumps {
		if s.jumps[i].f != f {
			continue
		}
		r := s.jumps[i].r
		if p2 <= r.p1 {
			r.p1 -= n
			r.p2 -= n
		} else if p1 < r.p2 {
			if p1 < r.p1 {
				r.p1 = p1
			}
			if p2 >= r.p2 {
				r.p2 = p1
			} else {
				r.p2 -= n
			}
		}
		s.jumps[i].r = r
		if s.jumps[i].hasOrigin {
			s.jumps[i].origin = shiftOriginDelete(f, s.jumps[i].origin, p1, p2)
		}
	}
}

func (s *Sam) jumpClamp(f *File) {
	nc := f.b.nc()
	for i := range s.jumps {
		if s.jumps[i].f != f {
			continue
		}
		if s.jumps[i].r.p1 > nc {
			s.jumps[i].r.p1 = nc
		}
		if s.jumps[i].r.p2 > nc {
			s.jumps[i].r.p2 = nc
		}
		if s.jumps[i].hasOrigin && s.jumps[i].origin > nc {
			s.jumps[i].origin = nc
		}
	}
}

func (s *Sam) jumpDropFile(f *File) {
	if s.justSwitched == f {
		s.justSwitched = nil
	}
	if len(s.jumps) == 0 {
		return
	}
	kept := s.jumps[:0]
	idx := s.jumpIdx
	for i, jp := range s.jumps {
		if jp.f == f || (len(kept) > 0 && kept[len(kept)-1].f == jp.f && kept[len(kept)-1].r == jp.r) {
			if i < s.jumpIdx {
				idx--
			}
			continue
		}
		kept = append(kept, jp)
	}
	clear(s.jumps[len(kept):])
	s.jumps = kept
	s.jumpIdx = min(max(idx, 0), len(s.jumps))
}

// j_cmd moves backward (n > 0) or forward (n < 0) in the session's jump
// history.  Like u, it takes an optional signed count and is a no-op at either
// end of the history.
func (s *Sam) j_cmd(f *File, cp *Cmd) bool {
	if s.stream {
		s.hiccough("?j is not allowed in stream mode")
	}
	n := cp.num
	if n == 0 || len(s.jumps) == 0 {
		return true
	}
	s.justSwitched = nil
	oldf := s.curfile
	if n > 0 {
		if s.jumpIdx == 0 {
			return true
		}
		if s.jumpIdx == len(s.jumps) {
			if oldf != nil && oldf != s.cmd && !oldf.isShell() && !oldf.unread {
				s.jumps = append(s.jumps, makeJumpPos(oldf, oldf.dot.r, oldf.torigin, oldf.hasOrigin))
				if len(s.jumps) > maxJumps+1 {
					s.jumps = s.jumps[1:]
					s.jumpIdx--
				}
			}
		} else if oldf != nil && oldf != s.cmd && !oldf.isShell() && !oldf.unread {
			s.saveJumpSlot(s.jumpIdx, oldf)
		}
		if n >= s.jumpIdx {
			s.jumpIdx = 0
		} else {
			s.jumpIdx -= n
		}
	} else {
		if s.jumpIdx >= len(s.jumps)-1 {
			return true
		}
		if oldf != nil && oldf != s.cmd && !oldf.isShell() && !oldf.unread {
			s.saveJumpSlot(s.jumpIdx, oldf)
		}
		rem := len(s.jumps) - 1 - s.jumpIdx
		if n < -rem {
			s.jumpIdx = len(s.jumps) - 1
		} else {
			s.jumpIdx -= n
		}
	}
	target := s.jumps[s.jumpIdx]
	s.current(target.f)
	if target.f.unread {
		s.load(target.f)
	} else if target.f != oldf && s.nest == 0 {
		s.genstr = slices.Clone(target.f.name)
		s.filename(target.f)
	}
	r := target.r
	nc := target.f.b.nc()
	r.p1 = min(max(r.p1, 0), nc)
	r.p2 = min(max(r.p2, r.p1), nc)
	origin := min(max(target.origin, 0), nc)
	s.jumpto(target.f, r, origin, target.hasOrigin)
	target.f.ndot = target.f.dot
	return true
}
