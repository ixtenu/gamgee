package core

import (
	"errors"
	"io"
	"os"
	"slices"
)

// Buffer holds the runes of a file or transcript (sam.h struct Buffer).  The C
// version pages blocks to a temp file; the Go port keeps a flat in-memory slice
// instead, at least for now.
type Buffer struct {
	c []rune

	// ver stands for the text: each change takes a number from Sam.bufver,
	// which no other text has had, and an empty buffer has 0.  Saving as
	// one goes writes a text again only when its ver changes.
	ver uint64
}

// nc returns the number of runes in b.
func (b *Buffer) nc() Posn { return Posn(len(b.c)) }

// The buffer routines that guard an invariant are *Sam methods so they can
// reach s.panic (C's buff.c calls the global panic() directly); the receiver is
// otherwise unused.  bufreset/bufclose stay free.

// bufinsert inserts str into b before position q0.
func (s *Sam) bufinsert(b *Buffer, q0 Posn, str []rune) {
	if q0 > b.nc() {
		// unreachable
		s.panic("internal error: bufinsert")
	}
	b.c = slices.Insert(b.c, int(q0), str...)
	s.bufver++
	b.ver = s.bufver
}

// bufdelete removes the runes in [q0, q1) from b.
func (s *Sam) bufdelete(b *Buffer, q0, q1 Posn) {
	if !(q0 <= q1 && q0 <= b.nc() && q1 <= b.nc()) {
		// unreachable
		s.panic("internal error: bufdelete")
	}
	b.c = append(b.c[:q0], b.c[q1:]...)
	s.bufver++
	b.ver = s.bufver
}

// bufread copies len(str) runes starting at q0 from b into str.
func (s *Sam) bufread(b *Buffer, q0 Posn, str []rune) {
	n := Posn(len(str))
	if !(q0 <= b.nc() && q0+n <= b.nc()) {
		// unreachable
		s.panic("bufread: internal error")
	}
	copy(str, b.c[q0:q0+n])
}

// bufreset empties b, keeping its backing storage for reuse.
func bufreset(b *Buffer) { b.c, b.ver = b.c[:0], 0 }

// bufclose releases b's storage.
func bufclose(b *Buffer) { b.c, b.ver = nil, 0 }

// bufload reads all of r, converts it to runes (with ends, if not nil,
// converting line endings), inserts the result at q0, and returns the number of
// runes inserted and bytes read (C bufload).  Bytes that are not text become
// raw runes, which are counted in *raw.
func (s *Sam) bufload(b *Buffer, q0 Posn, r io.Reader, raw *int, ends *lineends) (Posn, int64) {
	if q0 > b.nc() {
		// unreachable
		s.panic("internal error: bufload")
	}
	var data []byte
	buf := make([]byte, 32*1024)
	for {
		s.checkstop()
		n, err := r.Read(buf)
		if n > 0 {
			data = append(data, buf[:n]...)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			s.checkstop()
			if s.ioC == nil && errors.Is(err, os.ErrClosed) {
				break
			}
			s.syserror("read", err)
		}
	}
	s.checkstop()
	runes, _, n := decode(make([]rune, 0, len(data)), data, true)
	*raw += n
	if ends != nil {
		runes = ends.all(runes)
	}
	s.bufinsert(b, q0, runes)
	return Posn(len(runes)), int64(len(data))
}
