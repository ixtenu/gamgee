package rescue

// Saving as one goes, so that an editor killed outright, by SIGKILL, the
// kernel's out-of-memory killer, or a power cut, loses only what changed since
// it last saved.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

// lockName is the file in a directory of running that its editor holds a lock
// on for as long as it runs.
const lockName = "lock"

// A Keeper keeps a save of the files of an editor that is running, and updates
// it as they change.  The save is in a directory of Dir()/running, named as a
// save in saved is, and in the same form, with two additions: the editor holds
// a lock on the file "lock" in it for as long as it runs, and each text is
// written once, under the number of the update that wrote it:
//
//	running/20261204-101500-4711/
//		lock
//		index
//		3/files/home/u/src/notes.txt
//		5/nameless/1
//
// An update writes the texts that have changed, then a new index in place of
// the old, and then deletes the texts that only the old index listed, so that
// the index lists complete texts whenever the editor is killed.  Claim takes
// the save once no editor holds its lock.
//
// When the editor stops, Finish moves the save to saved, where it is like any
// other, or Discard deletes it if there is nothing to keep.  A Keeper is used
// from one goroutine.
type Keeper struct {
	base     string
	pid      int
	name     string   // the save's directory in running; "" if there is none
	lock     *os.File // held while there is a directory
	lockPath string   // sibling lock path when !lockInsideDir
	update   int      // the number of the last update
	index    []kept   // what the index lists
	hasIndex bool     // whether an index has been written
	done     bool     // Finish, Discard, or Close has been called
}

// kept is a file in a Keeper's index.
type kept struct {
	File
	version uint64
	id      uint64
}

// NewKeeper returns a Keeper that saves under base, as the process pid.  It
// makes nothing until the first update.
func NewKeeper(base string, pid int) *Keeper {
	return &Keeper{base: base, pid: pid}
}

// Has reports whether the save holds a text of the given version.
func (k *Keeper) Has(version uint64) bool {
	_, ok := k.find(version)
	return ok
}

func (k *Keeper) find(version uint64) (kept, bool) {
	for _, f := range k.index {
		if version != 0 && f.version == version {
			return f, true
		}
	}
	return kept{}, false
}

func (k *Keeper) dir() string { return filepath.Join(k.base, "running", k.name) }

// Update makes the save hold bufs, saved at when, in place of what it held.  A
// text that the save holds already, by its version, is not written again.  It
// saves what it can: a file whose text cannot be written keeps the text that
// the save held for a file of its name, if any, and is reported in err.  With
// no bufs, the save is deleted.
func (k *Keeper) Update(when time.Time, bufs []Buffer) error {
	if k.done {
		return errors.New("saving as one goes: already stopped")
	}
	if len(bufs) == 0 {
		return k.remove()
	}
	if k.lock == nil {
		if err := k.create(when); err != nil {
			return err
		}
	}
	dir := k.dir()
	k.update++
	prefix := strconv.Itoa(k.update)
	var index []kept
	var errs []error
	used := make(map[string]bool)
	claimed := make(map[string]bool)
	for _, b := range bufs {
		if f, ok := k.find(b.Version); ok {
			claimed[f.Text] = true
		}
	}
	nameless := 0
	for i, b := range bufs {
		if b.Name == "" {
			nameless++
		}
		if f, ok := k.find(b.Version); ok {
			index = append(index, kept{File{Name: b.Name, Text: f.Text, Disk: b.Disk}, b.Version, b.ID})
			continue
		}
		var rel string
		err := errors.New("no text given")
		if b.Text != nil || b.Version == 0 {
			rel, err = writeBuffer(dir, prefix, b, i, nameless, used)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", displayName(b.Name), err))
			if f, ok := k.previous(b, claimed); ok {
				claimed[f.Text] = true
				index = append(index, f)
			}
			continue
		}
		index = append(index, kept{File{Name: b.Name, Text: rel, Disk: b.Disk}, b.Version, b.ID})
	}
	if err := writeIndex(dir, header{Time: when, Pid: k.pid}, index); err != nil {
		// The old index stands, and the texts it lists.
		return errors.Join(append(errs, err)...)
	}
	k.index = index
	k.hasIndex = true
	k.tidy()
	return errors.Join(errs...)
}

// previous returns the prior saved entry for b that is not already claimed by
// another buffer in this update.  When b.ID is nonzero it matches by buffer ID
// (handling nameless and renamed buffers); otherwise it matches by name,
// including empty names.
func (k *Keeper) previous(b Buffer, claimed map[string]bool) (kept, bool) {
	for _, f := range k.index {
		if claimed[f.Text] {
			continue
		}
		if b.ID != 0 {
			if f.id == b.ID {
				return f, true
			}
		} else if f.id == 0 && f.Name == b.Name {
			return f, true
		}
	}
	return kept{}, false
}

// create makes the save's directory, under a hidden name until it holds the
// lock, and takes the lock.
func (k *Keeper) create(when time.Time) error {
	running := filepath.Join(k.base, "running")
	if err := os.MkdirAll(running, 0700); err != nil {
		return err
	}
	baseName := when.Format("20060102-150405") + "-" + strconv.Itoa(k.pid)
	for n := 1; n <= 1000; n++ {
		name := baseName
		if n > 1 {
			name = fmt.Sprintf("%s-%d", baseName, n)
		}
		dst := filepath.Join(running, name)
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		part := filepath.Join(running, "."+name+".part")
		if lockInsideDir {
			if err := os.Mkdir(part, 0700); err != nil {
				if errors.Is(err, fs.ErrExist) {
					continue
				}
				return err
			}
			lock, err := os.OpenFile(filepath.Join(part, lockName), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
			if err == nil {
				if err = lockFile(lock); err == nil {
					err = os.Rename(part, dst)
				}
				if err != nil {
					lock.Close()
				}
			}
			if err != nil {
				os.RemoveAll(part)
				if _, serr := os.Lstat(dst); serr == nil {
					continue
				}
				return err
			}
			syncDir(running)
			k.name, k.lock, k.lockPath, k.update, k.index, k.hasIndex = name, lock, "", 0, nil, false
			return nil
		}
		// On Windows, hold the lock in a sibling file outside the
		// directory so part can be renamed and later removed or moved
		// to saved/ while locked.
		lp := filepath.Join(running, name+".lock")
		lock, err := os.OpenFile(lp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return err
		}
		if err := lockFile(lock); err != nil {
			lock.Close()
			os.Remove(lp)
			return err
		}
		if err := os.Mkdir(part, 0700); err != nil {
			lock.Close()
			os.Remove(lp)
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return err
		}
		if err := os.Rename(part, dst); err != nil {
			os.RemoveAll(part)
			lock.Close()
			os.Remove(lp)
			if _, serr := os.Lstat(dst); serr == nil {
				continue
			}
			return err
		}
		syncDir(running)
		k.name, k.lock, k.lockPath, k.update, k.index, k.hasIndex = name, lock, lp, 0, nil, false
		return nil
	}
	return fmt.Errorf("too many saves named %s", baseName)
}

// writeIndex replaces the index in dir with one that lists files.
func writeIndex(dir string, h header, files []kept) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(h); err != nil {
		return err
	}
	for _, f := range files {
		if err := enc.Encode(f.File); err != nil {
			return err
		}
	}
	tmp := filepath.Join(dir, "index.new")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(buf.Bytes())
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(dir, "index"))
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	syncDir(dir)
	return nil
}

// tidy deletes from the save's directory whatever the index does not need: the
// texts of earlier updates that have changed since, or are no longer to be
// saved, and whatever an update that failed left.
func (k *Keeper) tidy() {
	need := map[string]bool{"index": true}
	if lockInsideDir {
		need[lockName] = true
	}
	for _, f := range k.index {
		need[f.Text] = true
	}
	dir := k.dir()
	var needInfo []os.FileInfo
	loaded := false
	needed := func(path, rel string) bool {
		if need[rel] {
			return true
		}
		if !loaded {
			loaded = true
			for r := range need {
				if fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(r))); err == nil {
					needInfo = append(needInfo, fi)
				}
			}
		}
		fi, err := os.Lstat(path)
		if err != nil {
			return false
		}
		for _, nfi := range needInfo {
			if os.SameFile(fi, nfi) {
				return true
			}
		}
		return false
	}
	var dirs []string
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(dir, path)
		switch {
		case err != nil || rel == ".":
		case d.IsDir():
			dirs = append(dirs, path)
		case !needed(path, filepath.ToSlash(rel)):
			os.Remove(path)
		}
		return nil
	})
	// Those left empty, deepest first.
	for _, d := range slices.Backward(dirs) {
		os.Remove(d)
	}
}

// remove deletes the save, first renaming it to a hidden name, which Claim
// knows holds nothing to keep, and lets go of the lock.
func (k *Keeper) remove() error {
	if k.lock == nil {
		return nil
	}
	dir := k.dir()
	gone := filepath.Join(k.base, "running", "."+k.name+".gone")
	err := os.Rename(dir, gone)
	if err == nil {
		err = os.RemoveAll(gone)
	} else if rerr := os.Remove(filepath.Join(dir, "index")); rerr == nil || errors.Is(rerr, os.ErrNotExist) {
		// Without its index the save holds nothing that could be opened
		// again.
		err = os.RemoveAll(dir)
	}
	k.release(true)
	return err
}

// release lets go of the lock.  When removeLock is true and the lock sits
// beside the directory, it deletes the sibling lock file as well.
func (k *Keeper) release(removeLock bool) {
	if k.lock != nil {
		k.lock.Close()
	}
	if removeLock && k.lockPath != "" {
		os.Remove(k.lockPath)
	}
	k.name, k.lock, k.lockPath, k.index, k.hasIndex = "", nil, "", nil, false
}

// Finish ends the save as the editor stops: it updates the save to hold bufs,
// saved at when, and moves it to saved, where it is like the saves that Write
// makes, and returns its directory there.  With no bufs it deletes the save and
// returns "".  If the save cannot be moved, it is left in running for the next
// editor to claim, and that is the directory returned.
func (k *Keeper) Finish(when time.Time, bufs []Buffer) (dir string, err error) {
	if k.done {
		return "", errors.New("saving as one goes: already stopped")
	}
	err = k.Update(when, bufs)
	k.done = true
	if k.lock == nil {
		return "", err
	}
	if !k.hasIndex {
		return "", errors.Join(err, k.remove())
	}
	from := k.dir()
	saved := filepath.Join(k.base, "saved")
	var to string
	merr := os.MkdirAll(saved, 0700)
	if merr == nil {
		to, merr = renameUnique(from, saved, k.name)
	}
	k.release(merr == nil)
	if merr != nil {
		return from, errors.Join(err, merr)
	}
	syncDir(saved)
	syncDir(filepath.Dir(from))
	return to, err
}

// Discard deletes the save: the editor has stopped with nothing to keep.
func (k *Keeper) Discard() error {
	k.done = true
	return k.remove()
}

// Close lets go of the save, leaving it for the next editor to claim.
func (k *Keeper) Close() {
	k.done = true
	k.release(false)
}
