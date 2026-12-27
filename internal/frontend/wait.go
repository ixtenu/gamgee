package frontend

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/remote"
	"github.com/ixtenu/gamgee/internal/term"
)

// A fileWait is a program that waits, through the socket, for files that it had
// the editor open to be closed: gamgee -E, run as another program's editor.
type fileWait struct {
	req   *remote.Request
	found bool  // the host has run the commands that open the files
	tags  []int // then, the host's tags for the files
	err   error // or why they cannot be waited for
}

// wait has the editor run the commands of a request whose program waits for
// files, and starts waiting for the files.
func (b *Bridge) wait(t *term.Term, req *remote.Request) {
	w := &fileWait{req: req}
	b.waits = append(b.waits, w)
	QueueCommands(t, req.Commands, req.Quiet)
	// The files are looked for as soon as the commands have run, before
	// anything sent later, which might close them.
	t.Then(func(files []term.File) {
		// The host's directory, since the host is in this process.  It
		// is waiting for the terminal, so it is not changing it.
		dir, _ := core.Getwd()
		w.found = true
		w.tags, w.err = findFiles(files, dir, req.Wait)
	})
}

// checkWaits answers the programs waiting for files that have all been closed,
// or that will never be because the files were not opened.  A file is followed
// by its tag, so a new name does not end the wait.  When the host ends with q,
// every file is closed.
func (b *Bridge) checkWaits(t *term.Term) {
	if len(b.waits) == 0 {
		return
	}
	if t.Exiting() {
		for _, w := range b.waits {
			if w.found {
				w.req.Done(w.err)
			}
		}
		b.waits = nil
		return
	}
	files := t.Files()
	keep := b.waits[:0]
	for _, w := range b.waits {
		switch {
		case !w.found:
			keep = append(keep, w)
		case w.err != nil:
			w.req.Done(w.err)
		case slices.ContainsFunc(files, func(f term.File) bool { return slices.Contains(w.tags, f.Tag) }):
			keep = append(keep, w)
		default:
			w.req.Done(nil)
		}
	}
	clear(b.waits[len(keep):])
	b.waits = keep
}

// findFiles returns the tags of the files with the given names, which are
// absolute and clean, among files, whose names are as the host shows them:
// relative to dir unless they are absolute, and with ~ for the home directory.
func findFiles(files []term.File, dir string, names []string) ([]int, error) {
	var tags []int
	for _, name := range names {
		want := filepath.Clean(name)
		i := slices.IndexFunc(files, func(f term.File) bool {
			if f.Name == "" {
				return false
			}
			full := core.ExpandName(f.Name)
			if !filepath.IsAbs(full) {
				full = filepath.Join(dir, full)
			} else {
				full = filepath.Clean(full)
			}
			if runtime.GOOS == "windows" {
				return strings.EqualFold(full, want)
			}
			return full == want
		})
		if i < 0 {
			return nil, fmt.Errorf("%s: the editor did not open it", name)
		}
		tags = append(tags, files[i].Tag)
	}
	return tags, nil
}
