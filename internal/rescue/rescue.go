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
// The texts can be copied back by hand. The first line of index gives the
// time of the save and each further line one file: its name, where its text
// is, and which version on disk the text was a change of. A save is written
// under a hidden name and renamed when complete.
//
// An editor that starts takes the saves with Claim, which moves them to
// Dir()/restored, and Prune deletes them from there once they are old.
package rescue

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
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

// Dir returns the directory that holds the saves: $XDG_STATE_HOME/gamgee,
// or ~/.local/state/gamgee.
func Dir() (string, error) {
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "gamgee"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "gamgee"), nil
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
	Text []rune
	Disk *Disk // the version on disk that Text changes; nil if none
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

// Write saves bufs in a new save under base, naming it after when and pid,
// and returns its directory. It saves what it can: a file that cannot be
// written is left out and reported in err, and if the save cannot be
// completed it is left under its hidden name, where Claim finds it later.
func Write(base string, when time.Time, pid int, bufs []Buffer) (dir string, err error) {
	saved := filepath.Join(base, "saved")
	if err := os.MkdirAll(saved, 0700); err != nil {
		return "", err
	}
	name := when.Format("20060102-150405") + "-" + strconv.Itoa(pid)
	part := filepath.Join(saved, "."+name+".part")
	if err := os.Mkdir(part, 0700); err != nil {
		return "", err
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
		var rel string
		if b.Name != "" {
			rel = filepath.ToSlash(filepath.Join("files", b.Name))
		} else {
			nameless++
			rel = "nameless/" + strconv.Itoa(nameless)
		}
		err := errors.New("used")
		if !used[rel] {
			err = writeText(part, rel, b.Text)
		}
		if err != nil {
			// Two files of the same name, or a name that is also the
			// directory of another.
			rel = "other/" + strconv.Itoa(i+1)
			err = writeText(part, rel, b.Text)
		}
		if err == nil {
			err = writeLine(index, File{Name: b.Name, Text: rel, Disk: b.Disk})
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", displayName(b.Name), err))
			continue
		}
		used[rel] = true
	}
	if err := index.Close(); err != nil {
		return part, errors.Join(append(errs, err)...)
	}
	syncDir(part)
	dir = filepath.Join(saved, name)
	if err := os.Rename(part, dir); err != nil {
		return part, errors.Join(append(errs, err)...)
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

// writeLine appends v to the index as a line of JSON and makes sure that it
// is on the disk.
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

func writeText(dir, rel string, text []rune) error {
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, r := range text {
		w.WriteRune(r)
	}
	err = w.Flush()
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

// Read reads the save in dir. Of a save that was cut off, it returns the
// files that were written completely.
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
		if json.Unmarshal(line, &f) != nil || !local(f.Text) {
			break // the end, or where writing stopped
		}
		s.Files = append(s.Files, f)
	}
	return s, nil
}

// local reports whether rel names something inside a save.
func local(rel string) bool {
	return rel != "" && filepath.IsLocal(filepath.FromSlash(rel))
}

// Claim moves every save under base to where saves that have been restored
// are kept, and returns their new directories, oldest first. A save that
// another editor claims first is left to it.
func Claim(base string) ([]string, error) {
	saved := filepath.Join(base, "saved")
	entries, err := os.ReadDir(saved)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	restored := filepath.Join(base, "restored")
	var dirs []string
	var errs []error
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			if !strings.HasSuffix(name, ".part") || !left(filepath.Join(saved, name)) {
				continue
			}
			name = strings.TrimSuffix(name[1:], ".part")
		}
		if err := os.MkdirAll(restored, 0700); err != nil {
			return dirs, err
		}
		to := filepath.Join(restored, name)
		if err := os.Rename(filepath.Join(saved, e.Name()), to); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		// Count the time kept from now.
		now := time.Now()
		os.Chtimes(to, now, now)
		dirs = append(dirs, to)
	}
	slices.SortFunc(dirs, func(a, b string) int {
		return strings.Compare(filepath.Base(a), filepath.Base(b))
	})
	return dirs, errors.Join(errs...)
}

// left reports whether the save being written in dir has been left alone
// for long enough to have been abandoned.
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
