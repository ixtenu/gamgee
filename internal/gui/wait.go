//go:build !nogui

package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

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
func (u *ui) wait(req *remote.Request) {
	w := &fileWait{req: req}
	u.waits = append(u.waits, w)
	for _, cmd := range req.Commands {
		if req.Quiet {
			u.term.RunCommand(cmd)
		} else {
			u.term.Command(cmd)
		}
	}
	// The files are looked for as soon as the commands have run, before
	// anything sent later, which might close them.
	u.term.Then(func(files []term.File) {
		// The host's directory, since the host is in this process.  It
		// is waiting for the terminal, so it is not changing it.
		dir, _ := os.Getwd()
		w.found = true
		w.tags, w.err = findFiles(files, dir, req.Wait)
	})
}

// checkWaits answers the programs waiting for files that have all been closed,
// or that will never be because the files were not opened.  A file is followed
// by its tag, so a new name does not end the wait.  When the host ends with q,
// every file is closed.
func (u *ui) checkWaits() {
	if len(u.waits) == 0 {
		return
	}
	if u.term.Exiting() {
		for _, w := range u.waits {
			w.req.Done(nil)
		}
		u.waits = nil
		return
	}
	files := u.term.Files()
	keep := u.waits[:0]
	for _, w := range u.waits {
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
	clear(u.waits[len(keep):])
	u.waits = keep
}

// findFiles returns the tags of the files with the given names, which are
// absolute and clean, among files, whose names are as the host shows them:
// relative to dir unless they are absolute, and with ~ for the home directory.
func findFiles(files []term.File, dir string, names []string) ([]int, error) {
	var tags []int
	for _, name := range names {
		i := slices.IndexFunc(files, func(f term.File) bool {
			if f.Name == "" {
				return false
			}
			full := core.ExpandName(f.Name)
			if !filepath.IsAbs(full) {
				full = filepath.Join(dir, full)
			}
			return full == name
		})
		if i < 0 {
			return nil, fmt.Errorf("%s: the editor did not open it", name)
		}
		tags = append(tags, files[i].Tag)
	}
	return tags, nil
}
