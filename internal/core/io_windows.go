//go:build windows

package core

// Windows-specific file metadata, path handling, error rendering, and shell
// process management.

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// errIsDir is the OS error reported when attempting to open a directory for
// editing or reading.
var errIsDir error = syscall.EISDIR

const (
	stripCRLFOnShell    = true
	stripCRLFOnCmdInput = true
)

// defaultShell returns the default shell program on Windows (%COMSPEC%,
// falling back to cmd.exe).
func defaultShell() string {
	if s := os.Getenv("COMSPEC"); s != "" {
		return s
	}
	return "cmd.exe"
}

func samErrDir() string {
	return os.TempDir()
}

func defaultUser() string {
	if u := os.Getenv("USER"); u != "" {
		return sanitizeUserName(u)
	}
	if u := os.Getenv("USERNAME"); u != "" {
		return sanitizeUserName(u)
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		return sanitizeUserName(u.Username)
	}
	return "nobody"
}

func sanitizeUserName(u string) string {
	if i := strings.LastIndexAny(u, `\/`); i >= 0 {
		u = u[i+1:]
	}
	if u == "" {
		return "nobody"
	}
	return u
}

func isCmdExe(prog string) bool {
	base := strings.ToLower(filepath.Base(prog))
	return base == "cmd.exe" || base == "cmd"
}

func isPowerShell(prog string) bool {
	base := strings.ToLower(filepath.Base(prog))
	return base == "powershell.exe" || base == "powershell" || base == "pwsh.exe" || base == "pwsh"
}

func isBrokenPipe(err error) bool {
	return errors.Is(err, windows.ERROR_BROKEN_PIPE) ||
		errors.Is(err, windows.ERROR_NO_DATA) ||
		errors.Is(err, syscall.EPIPE)
}

// Getwd returns the current working directory in Gamgee's internal slash form
// (such as "C:/Users/alice").
func Getwd() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return cleanname(dir), nil
}

// Abs returns an absolute representation of p in native OS path form.
func Abs(p string) (string, error) {
	return filepath.Abs(p)
}

func homedir() string {
	if h := os.Getenv("HOME"); h != "" {
		return cleanname(h)
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return cleanname(h)
	}
	return ""
}

func statfile(name string) (di diskInfo, ok bool) {
	fi, err := os.Stat(name)
	if err != nil {
		return diskInfo{}, false
	}
	di = diskInfo{mtime: fi.ModTime(), size: fi.Size(), regular: fi.Mode().IsRegular()}
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return di, true
	}
	h, err := windows.CreateFile(
		p, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0,
	)
	if err != nil {
		return di, true
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err == nil {
		di.dev = info.VolumeSerialNumber
		di.qid = uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
	}
	return di, true
}

func statfd(r io.Reader) (di diskInfo, ok bool) {
	f, isFile := r.(*os.File)
	if !isFile {
		return diskInfo{}, false
	}
	fi, err := f.Stat()
	if err != nil {
		return diskInfo{}, false
	}
	di = diskInfo{mtime: fi.ModTime(), size: fi.Size(), regular: fi.Mode().IsRegular()}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err == nil {
		di.dev = info.VolumeSerialNumber
		di.qid = uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
	}
	return di, true
}

// oserr renders err for an error message.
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

// killedBySIGINT reports whether c exited with STATUS_CONTROL_C_EXIT.
func killedBySIGINT(c *exec.Cmd) bool {
	if c.ProcessState == nil {
		return false
	}
	const statusControlCExit = 0xC000013A
	return uint32(c.ProcessState.ExitCode()) == statusControlCExit
}

// shellProc tracks a running Windows shell command and an optional Job Object
// so kill terminates the shell along with every child process it spawned.
type shellProc struct {
	cmd       *exec.Cmd
	needGroup bool

	mu     sync.Mutex
	job    windows.Handle
	killed bool
}

// newShellCmd constructs an exec.Cmd for running cmdline under prog on Windows.
// cmd.exe uses /s /c with an explicit raw CmdLine (bypassing Go's C-argv
// quoting), PowerShell uses -NoProfile -Command, and POSIX shells use -c.
// CREATE_NO_WINDOW prevents GUI-subsystem builds (gamgeew.exe) from flashing a
// console window.
func newShellCmd(prog, cmdline string, needGroup bool) (*exec.Cmd, *shellProc) {
	path := filepath.FromSlash(prog)
	if !filepath.IsAbs(path) {
		if resolved, err := exec.LookPath(path); err == nil {
			path = resolved
		}
	}
	c := &exec.Cmd{Path: path}
	switch {
	case isCmdExe(path):
		c.SysProcAttr = &syscall.SysProcAttr{
			CmdLine:       quoteWinExe(path) + ` /s /c "` + cmdline + `"`,
			CreationFlags: windows.CREATE_NO_WINDOW,
		}
	case isPowerShell(path):
		c.Args = []string{filepath.Base(path), "-NoProfile", "-Command", cmdline}
		c.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: windows.CREATE_NO_WINDOW,
		}
	default:
		c.Args = []string{filepath.Base(path), "-c", cmdline}
		c.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: windows.CREATE_NO_WINDOW,
		}
	}
	return c, &shellProc{cmd: c, needGroup: needGroup}
}

func quoteWinExe(p string) string {
	if strings.ContainsAny(p, " \t\"") {
		return `"` + strings.ReplaceAll(p, `"`, `\"`) + `"`
	}
	return p
}

// afterStart attaches the newly started shell process to a Job Object so kill
// terminates its entire process tree.
func (sp *shellProc) afterStart() {
	if !sp.needGroup || sp.cmd.Process == nil {
		return
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.killed {
		_ = sp.cmd.Process.Kill()
		return
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return
	}
	proc, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(sp.cmd.Process.Pid),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return
	}
	err = windows.AssignProcessToJobObject(job, proc)
	_ = windows.CloseHandle(proc)
	if err != nil {
		_ = windows.CloseHandle(job)
		return
	}
	sp.job = job
}

// kill terminates the shell and every process in its Job Object.
func (sp *shellProc) kill() {
	sp.mu.Lock()
	sp.killed = true
	job := sp.job
	sp.mu.Unlock()
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
	}
	if sp.cmd.Process != nil {
		_ = sp.cmd.Process.Kill()
	}
}

// close releases the Job Object handle once the shell has exited.
func (sp *shellProc) close() {
	sp.mu.Lock()
	job := sp.job
	sp.job = 0
	sp.mu.Unlock()
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
}

func isASCIIAlpha(b byte) bool {
	return 'A' <= b && b <= 'Z' || 'a' <= b && b <= 'z'
}

func isASCIIAlphaRune(r rune) bool {
	return 'A' <= r && r <= 'Z' || 'a' <= r && r <= 'z'
}

// isAbsPath reports whether p is an absolute Windows path (drive-rooted such as
// "C:/foo" or "C:\foo", or UNC such as "//server/share" or "\\server\share").
func isAbsPath(p string) bool {
	if len(p) >= 2 && (p[0] == '/' && p[1] == '/' || p[0] == '\\' && p[1] == '\\') {
		return true
	}
	return len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

func isAbsRunes(r []rune) bool {
	if len(r) >= 2 && (r[0] == '/' && r[1] == '/' || r[0] == '\\' && r[1] == '\\') {
		return true
	}
	return len(r) >= 3 && isASCIIAlphaRune(r[0]) && r[1] == ':' && (r[2] == '/' || r[2] == '\\')
}

// isRootRelRunes reports whether r begins with a single '/' or '\' (relative to
// the current drive's root on Windows).
func isRootRelRunes(r []rune) bool {
	return len(r) > 0 && (r[0] == '/' || r[0] == '\\') && !isAbsRunes(r)
}

// isDriveRelRunes reports whether r is a drive-relative path like "C:foo".
func isDriveRelRunes(r []rune) bool {
	return len(r) >= 2 && isASCIIAlphaRune(r[0]) && r[1] == ':' && (len(r) == 2 || (r[2] != '/' && r[2] != '\\'))
}

func drivePrefix(curwd []rune) []rune {
	if len(curwd) >= 2 && isASCIIAlphaRune(curwd[0]) && curwd[1] == ':' {
		return curwd[:2]
	}
	return nil
}

func (s *Sam) resolveDriveRel(name []rune) []rune {
	if len(s.curwd) >= 2 && isASCIIAlphaRune(s.curwd[0]) && s.curwd[1] == ':' &&
		unicode.ToLower(s.curwd[0]) == unicode.ToLower(name[0]) {
		return s.insertString(name[2:], s.curwd, 0)
	}
	if !hasraw(name) {
		if abs, err := filepath.Abs(string(name)); err == nil && utf8.ValidString(abs) {
			return []rune(cleanname(abs))
		}
	}
	return name
}

// cleanname cleans p into Gamgee's internal forward-slash Windows form with an
// uppercase drive letter (such as "C:/Foo/Bar.txt" or "//server/share/a").
func cleanname(p string) string {
	if p == "" {
		return ""
	}
	s := filepath.ToSlash(filepath.Clean(p))
	if len(s) >= 2 && 'a' <= s[0] && s[0] <= 'z' && s[1] == ':' {
		s = string(s[0]-'a'+'A') + s[1:]
	}
	return s
}

func pathEqual(a, b string) bool {
	return strings.EqualFold(a, b)
}

func runesPathEqual(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if unicode.ToLower(a[i]) != unicode.ToLower(b[i]) {
			return false
		}
	}
	return true
}

func runesPathHasPrefix(s, pre []rune) bool {
	if len(s) < len(pre) {
		return false
	}
	for i := range pre {
		if unicode.ToLower(s[i]) != unicode.ToLower(pre[i]) {
			return false
		}
	}
	return true
}

// cutPathPrefix strips prefix from s using case-insensitive comparison on
// Windows, returning the suffix at the exact rune boundary.
func cutPathPrefix(s, prefix string) (string, bool) {
	sr := []rune(s)
	pr := []rune(prefix)
	if !runesPathHasPrefix(sr, pr) {
		return "", false
	}
	return string(sr[len(pr):]), true
}

func pathContains(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(filepath.ToSlash(sub)))
}

func isRootPath(p string) bool {
	if p == "/" {
		return true
	}
	return len(p) == 3 && isASCIIAlpha(p[0]) && p[1] == ':' && p[2] == '/'
}

func isTildeRel(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)
}

func joinTildeHome(home, rest string) string {
	if home == "" {
		return cleanname(rest)
	}
	home = filepath.ToSlash(home)
	rest = filepath.ToSlash(rest)
	if rest == "" {
		return cleanname(home)
	}
	return cleanname(strings.TrimSuffix(home, "/") + rest)
}

func invalidLineColon(s string, i int) bool {
	return s[i-1] == '/' || s[i-1] == '\\'
}

func isCompleteNameRune(c rune) bool {
	return c == '\\'
}

func extendDrivePrefix(text []rune, start, p Posn) Posn {
	if start >= 2 && text[start-1] == ':' && isASCIIAlphaRune(text[start-2]) &&
		(start == 2 || !namerune(text[start-3])) &&
		start < p && (text[start] == '/' || text[start] == '\\') {
		return start - 2
	}
	return start
}

func normalizeCompleteWord(w string) string {
	return filepath.ToSlash(w)
}

func parentDir(p string) string {
	return cleanname(filepath.Dir(p))
}

func joinDir(base, rel string) string {
	return cleanname(filepath.Join(base, rel))
}

// hasCompletePrefix reports whether n begins with base case-insensitively and
// with the exact same UTF-8 byte length as base so suffix slicing by len(base)
// always falls on a rune boundary.
func hasCompletePrefix(n, base string) bool {
	ni, bi := 0, 0
	for bi < len(base) {
		if ni >= len(n) {
			return false
		}
		rn, nsz := utf8.DecodeRuneInString(n[ni:])
		rb, bsz := utf8.DecodeRuneInString(base[bi:])
		if unicode.ToLower(rn) != unicode.ToLower(rb) {
			return false
		}
		ni += nsz
		bi += bsz
	}
	return ni == len(base)
}

func commonprefix(a, b string) string {
	ai, bi := 0, 0
	for ai < len(a) && bi < len(b) {
		ra, asz := utf8.DecodeRuneInString(a[ai:])
		rb, bsz := utf8.DecodeRuneInString(b[bi:])
		if unicode.ToLower(ra) != unicode.ToLower(rb) {
			break
		}
		ai += asz
		bi += bsz
	}
	return a[:ai]
}
