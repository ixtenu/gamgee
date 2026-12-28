// Package rescue keeps the text of files that had unwritten changes when the
// editor stopped, so that the next editor started can open them again.
//
// Each time the editor stops with such files it writes a save, a directory
// under Dir()/saved named after the time and the process:
//
//	saved/20261202-143005-4711/
//		index                       what follows, one JSON object a line
//		files/home/u/src/notes.txt  a file's text, byte for byte
//		nameless/1                  the text of a file with no name
//
// The texts can be copied back by hand.  The first line of index gives the time
// of the save and each further line one file: its name, where its text is, and
// which version on disk the text was a change of.  A save is written under a
// hidden name and renamed when complete.
//
// An editor with a window also saves as it goes, so as to lose little if it is
// killed outright, with no chance to save at the end.  A Keeper keeps that save
// under Dir()/running; when the editor stops, it is moved to saved, or deleted
// if there is nothing to save.
//
// An editor that starts takes the saves with Claim, which moves them to
// Dir()/restored, and Prune deletes them from there once they are old.
package rescue

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Keep is how long a save is kept after it has been restored.
const Keep = 14 * 24 * time.Hour

// abandoned is how long a save must have been left alone, still under its
// hidden name, for it to be taken as cut off rather than being written.
const abandoned = time.Minute

// Dir returns the directory that holds the saves: $XDG_STATE_HOME/gamgee, or
// ~/.local/state/gamgee on Unix and %LOCALAPPDATA%\gamgee on Windows.
func Dir() (string, error) {
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "gamgee"), nil
	}
	return defaultStateDir()
}

// Disk identifies a version of a file on disk.
type Disk struct {
	Dev   uint64    `json:"dev"`
	Ino   uint64    `json:"ino"`
	Mtime time.Time `json:"mtime"`
	Size  int64     `json:"size"`
}

// A Buffer is a file to save.
type Buffer struct {
	Name string // absolute; "" if the file has no name
	Text []byte
	Disk *Disk // the version on disk that Text changes; nil if none

	// Version, if not 0, stands for Text: two buffers with the same Version
	// have the same text.  A Keeper that holds a text of that Version does
	// not write it again, and Text may then be nil.
	Version uint64

	// ID, if not 0, identifies a buffer across updates regardless of renames
	// or empty names, so a failed write can keep that buffer's previous save.
	ID uint64
}

// A File is a file in a save.
type File struct {
	Name string `json:"name,omitempty"`
	Text string `json:"text"` // the text's file, relative to the save
	Disk *Disk  `json:"disk,omitempty"`
}

// A Save is what one editor saved.
type Save struct {
	Dir   string // the save's directory
	Time  time.Time
	Files []File
}

// TextPath returns the path of f's text.
func (s *Save) TextPath(f File) string {
	return filepath.Join(s.Dir, filepath.FromSlash(f.Text))
}

type header struct {
	Time time.Time `json:"time"`
	Pid  int       `json:"pid"`
}

// Write saves bufs in a new save under base, naming it after when and pid, and
// returns its directory.  It saves what it can: a file that cannot be written
// is left out and reported in err, and if the save cannot be completed it is
// left under its hidden name, where Claim finds it later.
func Write(base string, when time.Time, pid int, bufs []Buffer) (dir string, err error) {
	saved := filepath.Join(base, "saved")
	if err := os.MkdirAll(saved, 0700); err != nil {
		return "", err
	}
	baseName := when.Format("20060102-150405") + "-" + strconv.Itoa(pid)
	var name, part string
	for n := 1; n <= 1000; n++ {
		cand := baseName
		if n > 1 {
			cand = fmt.Sprintf("%s-%d", baseName, n)
		}
		if _, err := os.Lstat(filepath.Join(saved, cand)); err == nil {
			continue
		}
		p := filepath.Join(saved, "."+cand+".part")
		err := os.Mkdir(p, 0700)
		if err == nil {
			name, part = cand, p
			break
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return "", err
	}
	if part == "" {
		return "", fmt.Errorf("too many saves named %s", baseName)
	}
	index, err := os.OpenFile(filepath.Join(part, "index"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return part, err
	}
	defer index.Close()
	if err := writeLine(index, header{Time: when, Pid: pid}); err != nil {
		return part, err
	}

	var errs []error
	used := make(map[string]bool)
	nameless := 0
	for i, b := range bufs {
		if b.Name == "" {
			nameless++
		}
		rel, err := writeBuffer(part, "", b, i, nameless, used)
		if err == nil {
			err = writeLine(index, File{Name: b.Name, Text: rel, Disk: b.Disk})
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", displayName(b.Name), err))
		}
	}
	if err := index.Close(); err != nil {
		return part, errors.Join(append(errs, err)...)
	}
	syncDir(part)
	dir, rerr := renameUnique(part, saved, name)
	if rerr != nil {
		return part, errors.Join(append(errs, rerr)...)
	}
	syncDir(saved)
	return dir, errors.Join(errs...)
}

func displayName(name string) string {
	if name == "" {
		return "nameless file"
	}
	return name
}

// writeLine appends v to the index as a line of JSON and makes sure that it is
// on the disk.
func writeLine(index *os.File, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := index.Write(append(data, '\n')); err != nil {
		return err
	}
	return index.Sync()
}

// writeBuffer writes the text of b, the i'th buffer of a save and the
// nameless'th of those with no name, in dir under prefix: in files/ under its
// name, or in nameless/ under its number, or if that cannot be done, in other/
// under i+1.  It returns the path it chose, relative to dir, and marks it used.
func writeBuffer(dir, prefix string, b Buffer, i, nameless int, used map[string]bool) (string, error) {
	var rel string
	if b.Name != "" {
		rel = path.Join(prefix, "files", archiveRelPath(b.Name))
	} else {
		rel = path.Join(prefix, "nameless", strconv.Itoa(nameless))
	}
	err := errors.New("used")
	ok := !used[rel] && local(rel)
	if b.Name != "" {
		ok = ok && strings.HasPrefix(rel, path.Join(prefix, "files")+"/")
	}
	if ok {
		err = writeText(dir, rel, b.Text)
	}
	if err != nil {
		// Two files of the same name, a name that is also the directory of
		// another, or a name that cannot be stored directly under files/.
		rel = path.Join(prefix, "other", strconv.Itoa(i+1))
		err = writeText(dir, rel, b.Text)
	}
	if err != nil {
		return "", err
	}
	used[rel] = true
	return rel, nil
}

// archiveRelPath turns an absolute file name into a slash-separated path
// suitable for storing under a save's files/ directory on every OS.  Windows
// drive letters ("C:/foo") become "C/foo" (since ':' is not allowed in NTFS
// file names), and UNC paths ("//server/share/foo") become
// "unc/server/share/foo".
func archiveRelPath(name string) string {
	s := filepath.ToSlash(name)
	if strings.HasPrefix(s, "//") {
		return path.Join("unc", strings.TrimLeft(s, "/"))
	}
	if len(s) >= 2 && isDriveLetter(s[0]) && s[1] == ':' {
		return path.Join(s[:1], s[2:])
	}
	return s
}

func isDriveLetter(b byte) bool {
	return 'A' <= b && b <= 'Z' || 'a' <= b && b <= 'z'
}

// lockPathFor returns the lock file path for save directory dir under running/.
// On Unix the lock sits inside dir ("<dir>/lock"); on Windows it sits beside
// dir ("<running>/<stem>.lock") so dir can be renamed or deleted while locked.
func lockPathFor(dir string) string {
	if lockInsideDir {
		return filepath.Join(dir, lockName)
	}
	stem := filepath.Base(dir)
	if strings.HasPrefix(stem, ".") {
		stem = strings.TrimPrefix(stem, ".")
		stem = strings.TrimSuffix(stem, ".part")
		stem = strings.TrimSuffix(stem, ".gone")
	}
	return filepath.Join(filepath.Dir(dir), stem+".lock")
}

func writeText(dir, rel string, text []byte) error {
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

// Read reads the save in dir.  Of a save that was cut off, it returns the files
// that were written completely.
func Read(dir string) (*Save, error) {
	data, err := os.ReadFile(filepath.Join(dir, "index"))
	if err != nil {
		return nil, err
	}
	s := &Save{Dir: dir}
	for i, line := range bytes.Split(data, []byte("\n")) {
		if i == 0 {
			var h header
			if err := json.Unmarshal(line, &h); err != nil {
				return nil, fmt.Errorf("%s: %v", filepath.Join(dir, "index"), err)
			}
			s.Time = h.Time
			continue
		}
		var f File
		if json.Unmarshal(line, &f) != nil {
			break // the end, or where writing stopped
		}
		if !local(f.Text) {
			continue
		}
		s.Files = append(s.Files, f)
	}
	return s, nil
}

// local reports whether rel names something inside a save.
func local(rel string) bool {
	p := filepath.FromSlash(rel)
	return rel != "" && filepath.IsLocal(p) && filepath.Clean(p) != "."
}

// Claim moves every save under base to where saves that have been restored are
// kept, and returns their new directories, oldest first.  It takes the saves of
// editors that have stopped, in saved, and those that editors that were killed
// kept as they ran, in running (see Keeper).  A save that another editor claims
// first is left to it.
func Claim(base string) ([]string, error) {
	c := claim{restored: filepath.Join(base, "restored")}
	c.saved(filepath.Join(base, "saved"))
	c.running(filepath.Join(base, "running"))
	sortSaveDirs(c.dirs)
	return c.dirs, errors.Join(c.errs...)
}

// Pending returns the directories of unclaimed saves under base (in saved and
// abandoned saves in running) that hold at least one file, oldest first,
// without claiming or modifying them.  Live saves whose locks are still held
// are skipped.
func Pending(base string) []string {
	var dirs []string
	saved := filepath.Join(base, "saved")
	if entries, err := os.ReadDir(saved); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			name := e.Name()
			path := filepath.Join(saved, name)
			if strings.HasPrefix(name, ".") {
				if !strings.HasSuffix(name, ".part") || !left(path) {
					continue
				}
			}
			if s, err := Read(path); err == nil && len(s.Files) > 0 {
				dirs = append(dirs, path)
			}
		}
	}
	running := filepath.Join(base, "running")
	if entries, err := os.ReadDir(running); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			path := filepath.Join(running, name)
			if !probeUnlocked(path) {
				continue
			}
			if s, err := Read(path); err == nil && len(s.Files) > 0 {
				dirs = append(dirs, path)
			}
		}
	}
	sortSaveDirs(dirs)
	return dirs
}

func readSaveTime(dir string) (time.Time, bool) {
	f, err := os.Open(filepath.Join(dir, "index"))
	if err != nil {
		return time.Time{}, false
	}
	defer f.Close()
	var buf [512]byte
	n, _ := f.Read(buf[:])
	line, _, _ := bytes.Cut(buf[:n], []byte("\n"))
	var h header
	if err := json.Unmarshal(line, &h); err != nil || h.Time.IsZero() {
		return time.Time{}, false
	}
	return h.Time, true
}

func sortSaveDirs(dirs []string) {
	type timedDir struct {
		dir  string
		when time.Time
		ok   bool
		key  string
	}
	items := make([]timedDir, len(dirs))
	for i, d := range dirs {
		when, ok := readSaveTime(d)
		items[i] = timedDir{
			dir:  d,
			when: when,
			ok:   ok,
			key:  pendingSortKey(d),
		}
	}
	slices.SortFunc(items, func(a, b timedDir) int {
		if a.ok != b.ok {
			if a.ok {
				return -1
			}
			return 1
		}
		if a.ok {
			if c := a.when.Compare(b.when); c != 0 {
				return c
			}
		}
		return strings.Compare(a.key, b.key)
	})
	for i, it := range items {
		dirs[i] = it.dir
	}
}

func pendingSortKey(dir string) string {
	name := filepath.Base(dir)
	if strings.HasPrefix(name, ".") {
		name = strings.TrimSuffix(name[1:], ".part")
	}
	return name
}

func probeUnlocked(dir string) bool {
	f, err := os.Open(lockPathFor(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return left(dir)
	}
	if err != nil {
		return false
	}
	defer f.Close()
	return probeLock(f) == nil
}

type claim struct {
	restored string
	dirs     []string
	errs     []error
}

// saved claims the saves in dir, which holds those of editors that have
// stopped.
func (c *claim) saved(dir string) {
	for _, name := range c.list(dir) {
		to := name
		if strings.HasPrefix(name, ".") {
			if !strings.HasSuffix(name, ".part") || !left(filepath.Join(dir, name)) {
				continue
			}
			to = strings.TrimSuffix(name[1:], ".part")
		}
		c.take(filepath.Join(dir, name), to)
	}
}

// running claims the saves in dir of the editors that no longer hold their
// locks.  Those that were being made or deleted then hold nothing to keep, and
// are deleted.
func (c *claim) running(dir string) {
	for _, name := range c.list(dir) {
		path := filepath.Join(dir, name)
		lock, ok := takeLock(path)
		if !ok {
			continue // its editor is running
		}
		if strings.HasPrefix(name, ".") {
			os.RemoveAll(path)
		} else {
			c.take(path, name)
		}
		if lock != nil {
			lock.Close()
		}
	}
	if !lockInsideDir {
		pruneOrphanLocks(dir)
	}
}

// pruneOrphanLocks removes unlocked sibling .lock files left in running/ after
// a crash whose save directory is already gone.
func pruneOrphanLocks(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	dirs := make(map[string]bool)
	for _, e := range entries {
		if e.IsDir() {
			stem := e.Name()
			if strings.HasPrefix(stem, ".") {
				stem = strings.TrimPrefix(stem, ".")
				stem = strings.TrimSuffix(stem, ".part")
				stem = strings.TrimSuffix(stem, ".gone")
			}
			dirs[stem] = true
		}
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".lock") {
			continue
		}
		stem := strings.TrimSuffix(e.Name(), ".lock")
		if dirs[stem] {
			continue
		}
		lp := filepath.Join(dir, e.Name())
		f, err := os.OpenFile(lp, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		locked := lockFile(f) == nil
		f.Close()
		if locked {
			os.Remove(lp)
		}
	}
}

// list returns the names of the directories in dir.
func (c *claim) list(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			c.errs = append(c.errs, err)
		}
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}

// take moves the save in dir to restored, under name (disambiguated if a save
// with that name already exists).
func (c *claim) take(dir, name string) {
	if err := os.MkdirAll(c.restored, 0700); err != nil {
		c.errs = append(c.errs, err)
		return
	}
	to, err := renameUnique(dir, c.restored, name)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			c.errs = append(c.errs, err)
		}
		return
	}
	// Count the time kept from now.
	now := time.Now()
	os.Chtimes(to, now, now)
	c.dirs = append(c.dirs, to)
}

// renameUnique renames from into dir under name, appending -2, -3, ... when
// that destination already exists.
func renameUnique(from, dir, name string) (string, error) {
	for n := 1; n <= 1000; n++ {
		cand := name
		if n > 1 {
			cand = fmt.Sprintf("%s-%d", name, n)
		}
		to := filepath.Join(dir, cand)
		if _, err := os.Lstat(to); err == nil {
			continue
		}
		err := os.Rename(from, to)
		if err == nil {
			return to, nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if _, serr := os.Lstat(to); serr == nil {
			continue
		}
		return "", err
	}
	return "", fmt.Errorf("too many saves named %s", name)
}

// takeLock takes the lock of the save in dir, a directory of running, and
// reports whether it could: whether the editor that kept the save has gone.
// The lock is held until the file returned is closed; the file is nil if there
// was no lock to take, in a directory left long enough before its lock was made
// that its editor must have gone.
func takeLock(dir string) (*os.File, bool) {
	f, err := os.OpenFile(lockPathFor(dir), os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, left(dir)
	} else if err != nil {
		return nil, false
	}
	if lockFile(f) != nil {
		f.Close()
		return nil, false
	}
	return f, true
}

// left reports whether the save being written in dir has been left alone for
// long enough to have been abandoned.
func left(dir string) bool {
	fi, err := os.Stat(filepath.Join(dir, "index"))
	if err != nil {
		fi, err = os.Stat(dir)
	}
	return err == nil && time.Since(fi.ModTime()) >= abandoned
}

// Prune deletes the saves that were restored longer ago than age.
func Prune(base string, age time.Duration) error {
	restored := filepath.Join(base, "restored")
	entries, err := os.ReadDir(restored)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil || !e.IsDir() || time.Since(fi.ModTime()) < age {
			continue
		}
		if err := os.RemoveAll(filepath.Join(restored, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
