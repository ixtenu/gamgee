package core

import "slices"

// Jump history: a per-session navigation stack for the j command (j / j N to
// jump back, j- / j-N to jump forward, matching u's signed-count syntax).
// Positions are recorded as (*File, Range) pairs, kept up to date across edits
// by raspInsert/raspDelete and pruned when files are closed.

const maxJumps = 100

type jumpPos struct {
	f *File
	r Range
}

// recordjump records (f, r) as the position left before a navigation jump,
// discarding any forward history beyond jumpIdx.
func (s *Sam) recordjump(f *File, r Range) {
	if s.nest > 0 || s.stream || f == nil || f == s.cmd || f.unread {
		return
	}
	nc := f.b.nc()
	r.p1 = min(max(r.p1, 0), nc)
	r.p2 = min(max(r.p2, r.p1), nc)
	if s.jumpIdx < len(s.jumps) {
		s.jumps = s.jumps[:s.jumpIdx]
	}
	if n := len(s.jumps); n > 0 && s.jumps[n-1].f == f && s.jumps[n-1].r == r {
		return
	}
	s.jumps = append(s.jumps, jumpPos{f: f, r: r})
	if len(s.jumps) > maxJumps {
		s.jumps = s.jumps[len(s.jumps)-maxJumps:]
	}
	s.jumpIdx = len(s.jumps)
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
		if jp.f == f || (len(kept) > 0 && kept[len(kept)-1] == jp) {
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
			if oldf != nil && oldf != s.cmd && !oldf.unread {
				s.jumps = append(s.jumps, jumpPos{f: oldf, r: oldf.dot.r})
				if len(s.jumps) > maxJumps+1 {
					s.jumps = s.jumps[1:]
					s.jumpIdx--
				}
			}
		} else if oldf != nil && oldf != s.cmd && !oldf.unread {
			s.jumps[s.jumpIdx] = jumpPos{f: oldf, r: oldf.dot.r}
		}
		s.jumpIdx = max(s.jumpIdx-n, 0)
	} else {
		if s.jumpIdx >= len(s.jumps)-1 {
			return true
		}
		if oldf != nil && oldf != s.cmd && !oldf.unread {
			s.jumps[s.jumpIdx] = jumpPos{f: oldf, r: oldf.dot.r}
		}
		s.jumpIdx = min(s.jumpIdx-n, len(s.jumps)-1)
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
	s.moveto(target.f, r)
	target.f.ndot = target.f.dot
	return true
}
