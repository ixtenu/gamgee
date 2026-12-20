package core

// Saving as one goes: while input is quiet, the host saves the files with
// unwritten changes in the save directory (rescue.Keeper), so that little is
// lost if the process is killed outright, with no chance to save at the end.
// See Config.SaveIdle.

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/ixtenu/gamgee/internal/rescue"
)

// A deadliner is an input that can stop waiting, as a net.Conn can: once the
// deadline has passed, Read returns an error that wraps os.ErrDeadlineExceeded.
type deadliner interface {
	SetReadDeadline(t time.Time) error
}

// keepMax is how many times Config.SaveIdle the host waits at most, from the
// first change not yet saved, for the terminal to be quiet.
const keepMax = 10

// keepdeadline checks whether the files to save differ from those saved last
// and, if so, returns them along with when the next save is due.  If nothing
// needs saving, due is false.
func (s *Sam) keepdeadline() (files []*File, bufs []rescue.Buffer, deadline time.Time, due bool) {
	if s.keeper == nil || s.rescuing != 0 {
		return nil, nil, time.Time{}, false
	}
	files, bufs, _ = s.savelist()
	if sameSave(bufs, s.kept) {
		s.keepsince = time.Time{}
		return nil, nil, time.Time{}, false
	}
	now := time.Now()
	if s.keepsince.IsZero() {
		s.keepsince = now
	}
	deadline = now.Add(s.keepidle)
	if latest := s.keepsince.Add(keepMax * s.keepidle); latest.Before(deadline) {
		deadline = latest
	}
	return files, bufs, deadline, true
}

// keepwait is called when the host is about to wait for the terminal.  If the
// files to save are not those saved last, it waits only until the terminal has
// been quiet for long enough, and saves them.  It reports whether it saved; if
// not, there is input to read, or the input has ended.
func (s *Sam) keepwait() bool {
	if s.rcvn > 0 {
		return false
	}
	files, bufs, deadline, due := s.keepdeadline()
	if !due {
		return false
	}
	if deadline.After(time.Now()) {
		if s.keepin.SetReadDeadline(deadline) != nil {
			return false
		}
		n, err := s.in.Read(s.rcvbuf[:])
		s.keepin.SetReadDeadline(time.Time{})
		if n > 0 {
			s.rcvn, s.rcvi = n, 0
			return false
		}
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			return false // the end of the input, which rcv will find
		}
	}
	s.keep(files, bufs, false)
	return true
}

// keepstep drives periodic saving from an interactive LineReader's idle poll.
// timedOut reports whether the previous poll wait expired without input.  It
// returns how long to wait before being called again, or -1 if nothing needs
// saving.
func (s *Sam) keepstep(timedOut bool) time.Duration {
	files, bufs, deadline, due := s.keepdeadline()
	if !due {
		return -1
	}
	rem := time.Until(deadline)
	if timedOut || rem <= 0 {
		s.keep(files, bufs, true)
		return -1
	}
	return rem
}

// keep saves files as one goes.  bufs are what savelist gave for them.  What it
// saves is recorded whether it works or not, so that a save that fails is tried
// again only once something has changed; the first failure after a success is
// reported (deferred in s.keepwarn when deferWarn is true so output does not
// disturb a raw-mode LineReader).
func (s *Sam) keep(files []*File, bufs []rescue.Buffer, deferWarn bool) {
	s.kept = slices.Clone(bufs)
	s.keepsince = time.Time{}
	s.addtexts(files, bufs)
	err := s.keeper.Update(rescueTime(), bufs)
	if err != nil && !s.keepfailed {
		msg := fmt.Sprintf("?warning: saving unwritten changes: %v\n", err)
		if deferWarn {
			s.keepwarn = msg
		} else {
			s.dprint("%s", msg)
		}
	}
	s.keepfailed = err != nil
}

func (s *Sam) flushkeepwarn() {
	if s.keepwarn != "" {
		w := s.keepwarn
		s.keepwarn = ""
		s.dprint("%s", w)
	}
}

// keepend stops saving as one goes, as the session ends with the given status.
// A session that ends with "0" has nothing to keep: it was quit with every file
// written, or with q twice, which throws the changes away.  Otherwise rescue
// has saved what it could, and if it could not, what was saved as the session
// went is left for the next session to open.
func (s *Sam) keepend(status string) {
	if s.keeper == nil {
		return
	}
	if status == "0" {
		if err := s.keeper.Discard(); err != nil {
			fmt.Fprintf(s.err, "gamgee: deleting the changes saved as they were made: %v\n", err)
		}
	} else {
		s.keeper.Close()
	}
}

// savelist returns the files that a save would hold now: those with unwritten
// changes, but not the command window, empty files, or those with norescue, of
// which it returns how many there are.  For each file it gives a Buffer with
// the file's full name, the version on disk the text changes, and the version
// of the text, but not the text.
func (s *Sam) savelist() (files []*File, bufs []rescue.Buffer, unsaved int) {
	for _, f := range s.file {
		if f == s.cmd || f.b.nc() == 0 || !fileisdirty(f) {
			continue
		}
		if !s.options(f).Rescue {
			unsaved++
			continue
		}
		b := rescue.Buffer{Version: f.b.ver}
		if len(f.name) != 0 {
			b.Name = cleanname(string(s.fullname(slices.Clone(f.name))))
			if f.disk.known() {
				b.Disk = &rescue.Disk{Dev: uint64(f.disk.dev), Ino: f.disk.qid, Mtime: f.disk.mtime, Size: f.disk.size}
			}
		}
		files = append(files, f)
		bufs = append(bufs, b)
	}
	return files, bufs, unsaved
}

// addtexts gives bufs, which savelist returned for files, the texts that the
// save as one goes does not already hold.
func (s *Sam) addtexts(files []*File, bufs []rescue.Buffer) {
	for i, f := range files {
		if s.keeper == nil || !s.keeper.Has(bufs[i].Version) {
			bufs[i].Text = encode(nil, f.b.c)
		}
	}
}

// sameSave reports whether two lists from savelist would make the same save.
func sameSave(a, b []rescue.Buffer) bool {
	return slices.EqualFunc(a, b, func(x, y rescue.Buffer) bool {
		return x.Name == y.Name && x.Version == y.Version && sameDisk(x.Disk, y.Disk)
	})
}

func sameDisk(a, b *rescue.Disk) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Size == b.Size && a.Mtime.Equal(b.Mtime)
}
