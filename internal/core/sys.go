package core

import (
	"errors"
	"io"
	"os"
	"syscall"
)

func (s *Sam) resetsys() {
	s.inerror = false
	s.bpipeok = false
}

func (s *Sam) syserror(a string, e error) {
	if !s.inerror {
		s.inerror = true
		s.dprint("%s: ", a)
		s.error_s(Eio, s.oserr(e))
	}
}

// Write writes p to w, mirroring sam.c's Write(): a short write (or error) is
// routed through syserror("write"), which on the first failure unwinds via
// s.error_s like C's error_s(Eio) longjmp.  When s.bpipeok is set (writing to a
// > shell command), EPIPE and os.ErrClosed (when stop or interrupt closed the
// pipe) are not errors: Write returns the short count so writeio stops feeding
// it.
func (s *Sam) Write(w io.Writer, p []byte) int {
	m, err := w.Write(p)
	if m != len(p) {
		if s.bpipeok && (errors.Is(err, syscall.EPIPE) || errors.Is(err, os.ErrClosed)) {
			return m
		}
		s.syserror("write", err)
	}
	return m
}

// Close closes c, mirroring sam.c's Close(): a failure is routed through
// syserror("close").
func (s *Sam) Close(c io.Closer) {
	if err := c.Close(); err != nil {
		s.syserror("close", err)
	}
}
