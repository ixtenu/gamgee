// Package session reads and writes Gamgee session files.
//
// A session file is a TOML document recording the editor's working directory,
// open files (including embedded text for modified or nameless buffers),
// explicit per-file options, cursor positions, and the terminal's window
// layout.  By default it lives at $XDG_STATE_HOME/gamgee/session.toml
// (~/.local/state/gamgee/session.toml).
package session

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/ixtenu/gamgee/internal/rescue"
)

// Version is the current session file format version.
const Version = 1

// MaxTab is the widest tab stop allowed in a session file, matching core.MaxTab.
const MaxTab = 32

// DefaultName is the base name of the default session file inside the state
// directory.
const DefaultName = "session.toml"

// Path returns the default session file location:
// $XDG_STATE_HOME/gamgee/session.toml, or ~/.local/state/gamgee/session.toml.
func Path() (string, error) {
	dir, err := rescue.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, DefaultName), nil
}

// Session is the saved state of an editing session.
type Session struct {
	Version     int      `toml:"version"`
	Cwd         string   `toml:"cwd,omitempty"`
	CurrentFile *int     `toml:"current_file,omitempty"`
	LastPattern string   `toml:"last_pattern,omitempty"`
	Screen      *Screen  `toml:"screen,omitempty"`
	Files       []File   `toml:"file,omitempty"`
	Shells      []Shell  `toml:"shell,omitempty"`
	Windows     []Window `toml:"window,omitempty"`
}

// Shell is one running interactive shell window (opened by W) in a saved
// session.
type Shell struct {
	Dir string `toml:"dir,omitempty"`
}

// Screen is the terminal canvas size when the session was saved.
type Screen struct {
	Width    int     `toml:"width"`
	Height   int     `toml:"height"`
	DpWidth  float64 `toml:"dp_width,omitempty"`
	DpHeight float64 `toml:"dp_height,omitempty"`
}

// File is one open buffer in a saved session.
type File struct {
	Name       string   `toml:"name,omitempty"`
	Unread     bool     `toml:"unread,omitempty"`
	InitLine   *int     `toml:"init_line,omitempty"`
	Dirty      bool     `toml:"dirty,omitempty"`
	Dot        []int    `toml:"dot,omitempty"`
	Mark       []int    `toml:"mark,omitempty"`
	Text       *string  `toml:"text,omitempty"`
	TextBase64 string   `toml:"text_base64,omitempty"`
	FoundCRLF  *bool    `toml:"found_crlf,omitempty"`
	Disk       *Disk    `toml:"disk,omitempty"`
	Options    *Options `toml:"options,omitempty"`
}

// HasText reports whether f carries embedded buffer contents.
func (f File) HasText() bool {
	return f.Text != nil || f.TextBase64 != ""
}

// Disk identifies the on-disk version of a modified file when the session was
// saved.  Fields are signed 64-bit integers to stay within TOML 1.0's integer
// range while preserving all bits of Unix inode numbers.
type Disk struct {
	Dev   int64     `toml:"dev"`
	Ino   int64     `toml:"ino"`
	Mtime time.Time `toml:"mtime"`
	Size  int64     `toml:"size"`
}

// Options holds the per-file editing options set explicitly via the o command.
type Options struct {
	Tab     *int  `toml:"tab,omitempty"`
	Expand  *bool `toml:"expand,omitempty"`
	Indent  *bool `toml:"indent,omitempty"`
	Trim    *bool `toml:"trim,omitempty"`
	FinalNL *bool `toml:"finalnl,omitempty"`
	Reload  *bool `toml:"reload,omitempty"`
	CRLF    *bool `toml:"crlf,omitempty"`
	Rescue  *bool `toml:"rescue,omitempty"`
}

// Empty reports whether o sets no options.
func (o Options) Empty() bool {
	return o.Tab == nil && o.Expand == nil && o.Indent == nil && o.Trim == nil &&
		o.FinalNL == nil && o.Reload == nil && o.CRLF == nil && o.Rescue == nil
}

// Window is one open window in a saved session, ordered back to front.
type Window struct {
	Command bool  `toml:"command,omitempty"`
	File    *int  `toml:"file,omitempty"`
	Shell   *int  `toml:"shell,omitempty"`
	Rect    []int `toml:"rect"`
	Origin  int   `toml:"origin,omitempty"`
	Dot     []int `toml:"dot,omitempty"`
	SelBack bool  `toml:"selback,omitempty"`
	Color   int   `toml:"color,omitempty"`
	Current bool  `toml:"current,omitempty"`
	Work    bool  `toml:"work,omitempty"`
	Jump    bool  `toml:"jump,omitempty"`
	Front   bool  `toml:"front,omitempty"`
}

// Read reads, parses, and validates the session file at path.  Unknown TOML
// keys are returned as warnings rather than errors for forward compatibility.
func Read(path string) (*Session, []string, error) {
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		return nil, nil, &os.PathError{Op: "read", Path: path, Err: syscall.EISDIR}
	}
	var s Session
	md, err := toml.DecodeFile(path, &s)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, err
		}
		var perr toml.ParseError
		if errors.As(err, &perr) {
			return nil, nil, fmt.Errorf("%s:%d: %s", path, perr.Position.Line, perr.Message)
		}
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	var warnings []string
	for _, key := range md.Undecoded() {
		warnings = append(warnings, fmt.Sprintf("%s: unknown key %q", path, key.String()))
	}
	if err := validate(&s); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	return &s, warnings, nil
}

// Write encodes s as TOML and writes it atomically to path.  When createDir is
// true, missing parent directories are created with mode 0700 (used for the
// default state-directory path).  Existing file permissions are preserved; new
// files are created with mode 0600 because sessions may contain embedded buffer
// contents.
func Write(path string, s *Session, createDir bool) error {
	if s.Version == 0 {
		cp := *s
		cp.Version = Version
		s = &cp
	}
	if err := validate(s); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(s); err != nil {
		return err
	}

	var err error
	path, err = resolveWriteTarget(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if createDir {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}

	mode := fs.FileMode(0600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}

	tmp, err := os.CreateTemp(dir, ".gamgee-session-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// resolveWriteTarget resolves symbolic links at path so atomic temp-file
// replacement updates the link's target rather than replacing the link itself.
// Dangling symlinks are followed to their intended target path; symlink loops
// return syscall.ELOOP.
func resolveWriteTarget(path string) (string, error) {
	cur := path
	for range 40 {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return real, nil
		}
		fi, err := os.Lstat(cur)
		if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			return cur, nil
		}
		target, err := os.Readlink(cur)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			dir := filepath.Dir(cur)
			if realDir, err := filepath.EvalSymlinks(dir); err == nil {
				dir = realDir
			}
			if runtime.GOOS == "windows" && len(target) > 0 && os.IsPathSeparator(target[0]) {
				target = filepath.VolumeName(dir) + target
			} else {
				target = filepath.Join(dir, target)
			}
		}
		cur = target
	}
	return "", &os.PathError{Op: "open", Path: path, Err: syscall.ELOOP}
}

func validate(s *Session) error {
	if s.Version != Version {
		if s.Version == 0 {
			return errors.New("missing session version")
		}
		return fmt.Errorf("unsupported session version %d", s.Version)
	}
	if err := checkPath("cwd", s.Cwd); err != nil {
		return err
	}
	if s.CurrentFile != nil && (*s.CurrentFile < 0 || *s.CurrentFile >= len(s.Files)) {
		return fmt.Errorf("current_file %d out of range", *s.CurrentFile)
	}
	if s.Screen != nil {
		if s.Screen.Width <= 0 || s.Screen.Height <= 0 {
			return fmt.Errorf("screen size %dx%d must be positive", s.Screen.Width, s.Screen.Height)
		}
		if !(s.Screen.DpWidth >= 0) || math.IsInf(s.Screen.DpWidth, 0) ||
			!(s.Screen.DpHeight >= 0) || math.IsInf(s.Screen.DpHeight, 0) {
			return fmt.Errorf("screen invalid dp size %vx%v", s.Screen.DpWidth, s.Screen.DpHeight)
		}
	}
	for i, f := range s.Files {
		what := fmt.Sprintf("file %d", i+1)
		if err := checkPath(what+" name", f.Name); err != nil {
			return err
		}
		if f.Text != nil && f.TextBase64 != "" {
			return fmt.Errorf("%s: cannot set both text and text_base64", what)
		}
		if f.TextBase64 != "" {
			if _, err := base64.StdEncoding.DecodeString(f.TextBase64); err != nil {
				return fmt.Errorf("%s: invalid text_base64: %w", what, err)
			}
		}
		if err := checkRange(what+" dot", f.Dot); err != nil {
			return err
		}
		if err := checkRange(what+" mark", f.Mark); err != nil {
			return err
		}
		if f.InitLine != nil && *f.InitLine < 0 {
			return fmt.Errorf("%s: negative init_line %d", what, *f.InitLine)
		}
		if f.Options != nil && f.Options.Tab != nil && (*f.Options.Tab < 1 || *f.Options.Tab > MaxTab) {
			return fmt.Errorf("%s: tab=%d must be between 1 and %d", what, *f.Options.Tab, MaxTab)
		}
	}
	for i, sh := range s.Shells {
		what := fmt.Sprintf("shell %d", i+1)
		if err := checkPath(what+" dir", sh.Dir); err != nil {
			return err
		}
	}
	for i, w := range s.Windows {
		what := fmt.Sprintf("window %d", i+1)
		kinds := 0
		if w.Command {
			kinds++
		}
		if w.File != nil {
			kinds++
		}
		if w.Shell != nil {
			kinds++
		}
		switch {
		case w.Command && w.File != nil:
			return fmt.Errorf("%s: command window cannot reference a file", what)
		case w.Command && w.Shell != nil:
			return fmt.Errorf("%s: command window cannot reference a shell", what)
		case kinds > 1:
			return fmt.Errorf("%s: cannot reference both a file and a shell", what)
		case kinds == 0:
			return fmt.Errorf("%s: missing file index", what)
		case w.File != nil && (*w.File < 0 || *w.File >= len(s.Files)):
			return fmt.Errorf("%s: file index %d out of range", what, *w.File)
		case w.Shell != nil && (*w.Shell < 0 || *w.Shell >= len(s.Shells)):
			return fmt.Errorf("%s: shell index %d out of range", what, *w.Shell)
		}
		if len(w.Rect) != 4 || w.Rect[0] > w.Rect[2] || w.Rect[1] > w.Rect[3] {
			return fmt.Errorf("%s: invalid rect %v", what, w.Rect)
		}
		if w.Origin < 0 {
			return fmt.Errorf("%s: negative origin %d", what, w.Origin)
		}
		if w.Color < 0 {
			return fmt.Errorf("%s: negative color %d", what, w.Color)
		}
		if err := checkRange(what+" dot", w.Dot); err != nil {
			return err
		}
	}
	return nil
}

func checkPath(what, p string) error {
	if p == "" {
		return nil
	}
	if !utf8.ValidString(p) {
		return fmt.Errorf("%s is not valid UTF-8", what)
	}
	if strings.ContainsAny(p, "\x00\n") {
		return fmt.Errorf("%s contains a NUL or newline", what)
	}
	return nil
}

func checkRange(what string, r []int) error {
	if len(r) == 0 {
		return nil
	}
	if len(r) != 2 || r[0] < 0 || r[1] < r[0] {
		return fmt.Errorf("%s: invalid range %v", what, r)
	}
	return nil
}
