//go:build unix

package core

// Unix-specific file metadata and error rendering.  Split out (per io.c being
// system glue) so Windows or Plan 9 can supply their own versions later.

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
)

// errIsDir is the OS error reported when attempting to open a directory for
// editing or reading.
var errIsDir error = syscall.EISDIR

// Getwd returns the physical path of the current working directory, bypassing
// $PWD.  Using the physical path consistently keeps cd from mixing a logical
// initial $PWD with a physical path after os.Chdir invalidates $PWD.
func Getwd() (string, error) {
	if dir, err := syscall.Getwd(); err == nil {
		return dir, nil
	}
	return os.Getwd()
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
	di := diskInfo{mtime: fi.ModTime(), size: fi.Size()}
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
