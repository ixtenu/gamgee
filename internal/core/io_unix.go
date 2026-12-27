//go:build unix

package core

// Unix-specific file metadata and error rendering.  Split out (per io.c being
// system glue) so Windows or Plan 9 can supply their own versions later.

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

// errIsDir is the OS error reported when attempting to open a directory for
// editing or reading.
var errIsDir error = syscall.EISDIR

const (
	stripCRLFOnShell    = false
	stripCRLFOnCmdInput = false
)

func defaultShell() string {
	return "/bin/sh"
}

func samErrDir() string {
	return "/tmp"
}

func defaultUser() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	// untested: $USER is always set in the harness, so the fallbacks are
	// unused
	if u, err := user.Current(); err == nil && u.Username != "" {
		// untested
		return u.Username
	}
	// untested
	return "nobody"
}

func isCmdExe(string) bool { return false }

func isBrokenPipe(err error) bool {
	return errors.Is(err, syscall.EPIPE)
}

func homedir() string {
	h := os.Getenv("HOME")
	if h == "" {
		// untested
		h = "/"
	}
	return h
}

// Getwd returns the physical path of the current working directory, bypassing
// $PWD.  Using the physical path consistently keeps cd from mixing a logical
// initial $PWD with a physical path after os.Chdir invalidates $PWD.
func Getwd() (string, error) {
	if dir, err := syscall.Getwd(); err == nil {
		return dir, nil
	}
	return os.Getwd()
}

// Abs returns an absolute representation of p resolved against Getwd (the
// physical working directory) rather than $PWD, matching how the host names
// files.
func Abs(p string) (string, error) {
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	wd, err := Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(wd, p), nil
}

func statfile(name string) (di diskInfo, ok bool) {
	fi, err := os.Stat(name)
	if err != nil {
		return diskInfo{}, false
	}
	return statFromInfo(fi), true
}

func statfd(r io.Reader) (di diskInfo, ok bool) {
	f, isFile := r.(*os.File)
	if !isFile {
		// unreachable: s.ioR is always an *os.File (os.Open or exec
		// StdoutPipe)
		return diskInfo{}, false
	}
	fi, err := f.Stat()
	if err != nil {
		// unreachable: Stat of an already-open fd does not fail
		return diskInfo{}, false
	}
	return statFromInfo(fi), true
}

func statFromInfo(fi os.FileInfo) diskInfo {
	di := diskInfo{mtime: fi.ModTime(), size: fi.Size(), regular: fi.Mode().IsRegular()}
	if st, isStat := fi.Sys().(*syscall.Stat_t); isStat {
		di.dev = uint32(st.Dev)
		di.qid = uint64(st.Ino)
	}
	return di
}

// oserr renders err for an error message.  Go's syscall.Errno strings are
// libc's strerror with a lowercased first letter; in compat mode we restore the
// capital so the output matches the C sam (Plan 9 %r) byte-for-byte, but in
// ordinary use we keep Go's nicer lowercase form.
func (s *Sam) oserr(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		m := errno.Error()
		if s.compat && len(m) > 0 && 'a' <= m[0] && m[0] <= 'z' {
			return string(m[0]-'a'+'A') + m[1:]
		}
		return m
	}
	if pe, ok := err.(*os.PathError); ok {
		return pe.Err.Error()
	}
	return err.Error()
}

// killedBySIGINT reports whether c was terminated by SIGINT.
func killedBySIGINT(c *exec.Cmd) bool {
	if c.ProcessState == nil {
		return false
	}
	ws, ok := c.ProcessState.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == syscall.SIGINT
}

// shellProc tracks a running Unix shell command and its process group.
type shellProc struct {
	cmd *exec.Cmd
}

func newShellCmd(prog, cmdline string, needGroup bool) (*exec.Cmd, *shellProc) {
	c := &exec.Cmd{Path: prog, Args: []string{filepath.Base(prog), "-c", cmdline}}
	if needGroup {
		setShellPgid(c)
	}
	return c, &shellProc{cmd: c}
}

func (*shellProc) afterStart() {}
func (sp *shellProc) kill()    { killShell(sp.cmd) }
func (*shellProc) close()      {}

// setShellPgid puts c into its own process group so killShell can terminate the
// shell together with any child processes it forks (which some /bin/sh
// implementations, such as OpenBSD's pdksh, do even for a single command).
func setShellPgid(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killShell terminates c and, if setShellPgid placed it in its own process
// group, every process in that group so forked children cannot outlive the
// shell or hold its pipes open.
func killShell(c *exec.Cmd) {
	if c.Process == nil {
		return
	}
	if c.SysProcAttr != nil && c.SysProcAttr.Setpgid && c.Process.Pid > 0 {
		_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
	_ = c.Process.Kill()
}

func isAbsPath(p string) bool {
	return len(p) > 0 && p[0] == '/'
}

func isAbsRunes(r []rune) bool {
	return len(r) > 0 && r[0] == '/'
}

func isRootRelRunes([]rune) bool                  { return false }
func isDriveRelRunes([]rune) bool                 { return false }
func drivePrefix([]rune) []rune                   { return nil }
func (s *Sam) resolveDriveRel(name []rune) []rune { return name }

// cleanname is plan9's cleanname; path.Clean matches it for the paths sam sees.
func cleanname(p string) string {
	return path.Clean(p)
}

func pathEqual(a, b string) bool {
	return a == b
}

func runesPathEqual(a, b []rune) bool {
	return runesCompare(a, b) == 0
}

func runesPathHasPrefix(s, pre []rune) bool {
	return len(s) >= len(pre) && slices.Equal(s[:len(pre)], pre)
}

func cutPathPrefix(s, prefix string) (string, bool) {
	return strings.CutPrefix(s, prefix)
}

func pathContains(s, sub string) bool {
	return strings.Contains(s, sub)
}

func isRootPath(p string) bool {
	return p == "/"
}

func isTildeRel(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/")
}

func joinTildeHome(home, rest string) string {
	return path.Join(home, rest)
}

func invalidLineColon(s string, i int) bool {
	return s[i-1] == '/'
}

func isCompleteNameRune(rune) bool               { return false }
func extendDrivePrefix(_ []rune, s, _ Posn) Posn { return s }
func normalizeCompleteWord(w string) string      { return w }
func parentDir(p string) string                  { return path.Dir(p) }
func joinDir(base, rel string) string            { return path.Join(base, rel) }
func hasCompletePrefix(n, base string) bool      { return strings.HasPrefix(n, base) }

func commonprefix(a, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	for i > 0 && i < len(a) && !utf8.RuneStart(a[i]) {
		i--
	}
	return a[:i]
}
