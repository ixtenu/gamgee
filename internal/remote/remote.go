// Package remote lets one gamgee process hand commands to another that is
// already running, so that a file can be opened in an existing window from a
// shell or by another program.
//
// A running editor listens on a Unix socket in the user's runtime directory.
// A client writes sam commands to it, one per line, and the editor runs them
// as if they had been typed in the command window.
package remote

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// EnvSocket names the environment variable that holds the socket of the
// editor a process was started from. An editor sets it for the commands it
// runs, so that they reach that editor rather than another.
const EnvSocket = "GAMGEE_SOCKET"

// maxLine is the longest command accepted.
const maxLine = 64 << 10

// Dir returns the directory that holds the sockets of running editors.
func Dir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "gamgee")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("gamgee-%d", os.Getuid()))
}

// A Server receives commands for one editor.
type Server struct {
	Path string // the socket

	ln     net.Listener
	notify func()
	c      chan string
}

// Listen starts a server for this process. notify, if not nil, is called
// from another goroutine each time a command arrives.
func Listen(notify func()) (*Server, error) {
	dir := Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// The directory may be in a place others can write to; make sure it is
	// ours alone before trusting what connects.
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s is not a private directory", dir)
	}
	path := filepath.Join(dir, fmt.Sprintf("%d.sock", os.Getpid()))
	os.Remove(path) // left by an earlier process with our number
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	s := &Server{Path: path, ln: ln, notify: notify, c: make(chan string, 64)}
	go s.accept()
	return s, nil
}

func (s *Server) accept() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.serve(conn)
	}
}

func (s *Server) serve(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 4096), maxLine)
	n := 0
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		s.c <- line
		n++
		if s.notify != nil {
			s.notify()
		}
	}
	if err := sc.Err(); err != nil {
		fmt.Fprintf(conn, "error: %v\n", err)
		return
	}
	fmt.Fprintf(conn, "ok %d\n", n)
}

// Next returns a command that has arrived, if there is one.
func (s *Server) Next() (cmd string, ok bool) {
	select {
	case cmd = <-s.c:
		return cmd, true
	default:
		return "", false
	}
}

// Close stops the server and removes its socket.
func (s *Server) Close() {
	s.ln.Close()
	os.Remove(s.Path)
}

// ErrNoEditor is returned by Send when no editor is running.
var ErrNoEditor = errors.New("no running gamgee to send to")

// Send has a running editor run the given commands: the one named by
// $GAMGEE_SOCKET if that is set, otherwise the one started most recently.
func Send(cmds []string) error {
	for _, c := range cmds {
		if strings.ContainsAny(c, "\n\r") {
			return fmt.Errorf("command %q spans lines", c)
		}
	}
	if path := os.Getenv(EnvSocket); path != "" {
		return sendTo(path, cmds)
	}
	for _, path := range sockets() {
		err := sendTo(path, cmds)
		if err == nil {
			return nil
		}
		var dial *dialError
		if !errors.As(err, &dial) {
			return err
		}
		// Nothing is listening: its editor died without tidying up.
		os.Remove(path)
	}
	return ErrNoEditor
}

// sockets returns the sockets in Dir, newest first.
func sockets() []string {
	paths, _ := filepath.Glob(filepath.Join(Dir(), "*.sock"))
	mtime := func(p string) time.Time {
		fi, err := os.Stat(p)
		if err != nil {
			return time.Time{}
		}
		return fi.ModTime()
	}
	slices.SortStableFunc(paths, func(a, b string) int { return mtime(b).Compare(mtime(a)) })
	return paths
}

// A dialError is a failure to reach a socket at all.
type dialError struct{ err error }

func (e *dialError) Error() string { return e.err.Error() }
func (e *dialError) Unwrap() error { return e.err }

func sendTo(path string, cmds []string) error {
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return &dialError{err}
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	for _, c := range cmds {
		if _, err := fmt.Fprintf(conn, "%s\n", c); err != nil {
			return err
		}
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		uc.CloseWrite()
	}
	reply, err := io.ReadAll(conn)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(string(reply), "ok") {
		return fmt.Errorf("editor at %s: %s", path, strings.TrimSpace(string(reply)))
	}
	return nil
}
