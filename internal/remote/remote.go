// Package remote lets one gamgee process hand commands to another that is
// already running, so that a file can be opened in an existing window from a
// shell or by another program.
//
// A running editor listens on a Unix socket in the user's runtime directory.
// A client writes sam commands to it, one per line, and shuts its side for
// writing; the editor runs the commands as if they had been typed in the
// command window, and answers "ok N" for the N commands it took.
//
// A line that starts with @ is a request to the editor rather than a
// command.  "@wait NAME", where NAME is an absolute file name that the
// commands open, asks the editor to answer only once that file has been
// closed: it answers "waiting" at once, then "done" when the file is closed
// or the editor ends with q, or "error: REASON" if it will not be.  No sam
// command starts with @, so an editor that does not know of requests rejects
// the line as an unknown command, and answers "ok N" as before.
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
	"sync"
	"time"
)

// EnvSocket names the environment variable that holds the socket of the
// editor a process was started from.  An editor sets it for the commands it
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
	c      chan *Request

	mu      sync.Mutex
	waiting map[*Request]bool // requests whose clients wait for an answer
	closed  bool
}

// A Request is what one client sent.
type Request struct {
	Commands []string // sam commands, to be run in order
	// Wait holds the absolute, clean names of files that the commands
	// open.  The client waits until Done is called, which should be once
	// they have all been closed.
	Wait []string

	s    *Server
	conn net.Conn // the waiting client, until it is answered
}

// Listen starts a server for this process.  notify, if not nil, is called
// from another goroutine each time a request arrives.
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
	s := &Server{Path: path, ln: ln, notify: notify, c: make(chan *Request, 64), waiting: make(map[*Request]bool)}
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
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	req, err := readRequest(conn)
	if err != nil {
		fmt.Fprintf(conn, "error: %v\n", err)
		conn.Close()
		return
	}
	req.s = s
	if len(req.Wait) == 0 {
		if len(req.Commands) > 0 {
			s.c <- req
			s.notified()
		}
		fmt.Fprintf(conn, "ok %d\n", len(req.Commands))
		conn.Close()
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		conn.Close()
		return
	}
	conn.SetDeadline(time.Time{}) // for as long as the user takes
	req.conn = conn
	s.waiting[req] = true
	// Before the request is handed on, so that "done" cannot come first.
	fmt.Fprintf(conn, "waiting\n")
	s.mu.Unlock()
	s.c <- req
	s.notified()
}

func (s *Server) notified() {
	if s.notify != nil {
		s.notify()
	}
}

// readRequest reads what a client sends, up to the end.
func readRequest(r io.Reader) (*Request, error) {
	req := new(Request)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), maxLine)
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, "@") {
			req.Commands = append(req.Commands, line)
			continue
		}
		switch verb, arg, _ := strings.Cut(line[1:], " "); verb {
		case "wait":
			if !filepath.IsAbs(arg) {
				return nil, fmt.Errorf("@wait %q: not an absolute file name", arg)
			}
			req.Wait = append(req.Wait, filepath.Clean(arg))
		default:
			return nil, fmt.Errorf("unknown request %q", line)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return req, nil
}

// Next returns a request that has arrived, if there is one.
func (s *Server) Next() (req *Request, ok bool) {
	select {
	case req = <-s.c:
		return req, true
	default:
		return nil, false
	}
}

// Done answers a client that waits: err is nil if the files it waits for
// have been closed, or else why it waits no longer.  It does nothing for a
// client that does not wait or has been answered.  It may be called from any
// goroutine.
func (r *Request) Done(err error) {
	if r.s == nil {
		return
	}
	r.s.mu.Lock()
	conn := r.conn
	r.conn = nil
	delete(r.s.waiting, r)
	r.s.mu.Unlock()
	if conn == nil {
		return
	}
	// The answer fits in the socket's buffer, so the process may end as
	// soon as this returns and the client still read it.
	conn.SetWriteDeadline(time.Now().Add(time.Second))
	if err != nil {
		msg := strings.Join(strings.Fields(err.Error()), " ")
		fmt.Fprintf(conn, "error: %s\n", msg)
	} else {
		fmt.Fprintf(conn, "done\n")
	}
	conn.Close()
}

// Close stops the server and removes its socket.  Clients still waiting are
// cut off without an answer, which tells them the editor has gone.
func (s *Server) Close() {
	s.ln.Close()
	os.Remove(s.Path)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for r := range s.waiting {
		r.conn.Close()
		r.conn = nil
	}
	clear(s.waiting)
}

// ErrNoEditor is returned by Send and SendWait when no editor is running.
var ErrNoEditor = errors.New("no running gamgee to send to")

// ErrEnded is returned by SendWait when the editor goes before it has
// closed the files, other than by q: it was killed, or it failed.
var ErrEnded = errors.New("the editor ended before the files were closed")

// Send has a running editor run the given commands: the one named by
// $GAMGEE_SOCKET if that is set, otherwise the one started most recently.
func Send(cmds []string) error {
	return send(cmds, nil)
}

// SendWait is Send for commands that open the files named in wait, which
// are absolute.  It returns once the editor has closed them all, or has
// ended with q.
func SendWait(cmds, wait []string) error {
	if len(wait) == 0 {
		return errors.New("no files to wait for")
	}
	for _, name := range wait {
		if !filepath.IsAbs(name) {
			return fmt.Errorf("%q is not an absolute file name", name)
		}
	}
	return send(cmds, wait)
}

func send(cmds, wait []string) error {
	for _, c := range slices.Concat(cmds, wait) {
		if strings.ContainsAny(c, "\n\r") {
			return fmt.Errorf("%q spans lines", c)
		}
	}
	if path := os.Getenv(EnvSocket); path != "" {
		return sendTo(path, cmds, wait)
	}
	for _, path := range sockets() {
		err := sendTo(path, cmds, wait)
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

func sendTo(path string, cmds, wait []string) error {
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return &dialError{err}
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	w := bufio.NewWriter(conn)
	for _, c := range cmds {
		fmt.Fprintf(w, "%s\n", c)
	}
	for _, name := range wait {
		fmt.Fprintf(w, "@wait %s\n", name)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		uc.CloseWrite()
	}
	r := bufio.NewReader(conn)
	if len(wait) == 0 {
		reply, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(string(reply), "ok") {
			return fmt.Errorf("editor at %s: %s", path, strings.TrimSpace(string(reply)))
		}
		return nil
	}

	reply, err := r.ReadString('\n')
	switch {
	case reply == "waiting\n":
	case strings.HasPrefix(reply, "ok"):
		return fmt.Errorf("the editor at %s is too old to wait for files; it has opened them", path)
	case err != nil && reply == "":
		return err
	default:
		return fmt.Errorf("editor at %s: %s", path, strings.TrimSpace(strings.TrimPrefix(reply, "error: ")))
	}
	conn.SetDeadline(time.Time{}) // for as long as the user takes
	reply, _ = r.ReadString('\n')
	switch {
	case reply == "done\n":
		return nil
	case strings.HasPrefix(reply, "error: "):
		return errors.New(strings.TrimSpace(strings.TrimPrefix(reply, "error: ")))
	default:
		return ErrEnded
	}
}
