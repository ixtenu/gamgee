// Package remote lets one gamgee process hand commands to another that is
// already running, so that a file can be opened in an existing window from a
// shell or by another program.
//
// A running editor listens on a Unix socket in the user's runtime directory.  A
// client writes sam commands to it, one per line, and shuts its side for
// writing; the editor runs the commands as if they had been typed in the
// command window, and answers "ok N" for the N commands it took.
//
// A line that starts with @ is a request to the editor rather than a command.
// "@wait NAME", where NAME is an absolute file name that the commands open,
// asks the editor to answer only once that file has been closed: it answers
// "waiting" at once, then "done" when the file is closed or the editor ends
// with q, or "error: REASON" if it will not be.  "@shell TOKEN" says that the
// client was started by the shell command with that token; if the editor is
// waiting on that command and the request asks to wait, it answers "deadlock"
// at once instead of queuing the commands.  "@quiet" asks the editor to run
// the commands without echoing them in the command window.  No sam command
// starts with @, so an editor that does not know of requests rejects the line
// as an unknown command, and answers "ok N" as before.
package remote

import (
	"bufio"
	"crypto/rand"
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
	"unicode/utf8"
)

// EnvSocket names the environment variable that holds the socket of the editor
// a process was started from.  An editor sets it for the commands it runs, so
// that they reach that editor rather than another.
const EnvSocket = "GAMGEE_SOCKET"

// EnvShellToken names the environment variable that holds the tokens of the
// shell commands currently waiting on this process, separated by commas.  An
// editor adds a token to it for each shell command it runs, so that a waiting
// request from that command can tell the editor is waiting on it.
const EnvShellToken = "GAMGEE_SHELL_TOKEN"

// maxLine is the longest command accepted.
const maxLine = 64 << 10

// A Server receives commands for one editor.
type Server struct {
	Path string // the socket

	ln     net.Listener
	notify func()
	c      chan *Request
	done   chan struct{}

	mu      sync.Mutex
	waiting map[*Request]bool // requests whose clients wait for an answer
	shells  map[string]bool   // tokens of shell commands this editor is waiting on
	closed  bool
}

// A Request is what one client sent.
type Request struct {
	Commands []string // sam commands, to be run in order
	// Wait holds the absolute, clean names of files that the commands open.
	// The client waits until Done is called, which should be once they have
	// all been closed.
	Wait []string
	// Quiet asks the editor to run Commands without echoing them into the
	// command window (via Tcmd rather than typing them there).
	Quiet bool

	shells []string // shell command tokens the client came from
	s      *Server
	conn   net.Conn // the waiting client, until it is answered
}

// Listen starts a server for this process.  notify, if not nil, is called from
// another goroutine each time a request arrives.
func Listen(notify func()) (*Server, error) {
	dir := Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := checkDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, fmt.Sprintf("%d.sock", os.Getpid()))
	os.Remove(path) // left by an earlier process with our number
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := secureSocket(path); err != nil {
		ln.Close()
		os.Remove(path)
		return nil, err
	}
	s := &Server{
		Path:    path,
		ln:      ln,
		notify:  notify,
		c:       make(chan *Request, 64),
		done:    make(chan struct{}),
		waiting: make(map[*Request]bool),
		shells:  make(map[string]bool),
	}
	go s.accept()
	return s, nil
}

// ShellWait records that the editor is waiting for a shell command to finish.
// It returns the environment variable to pass to the command and a function to
// call once the command has finished.  While the editor waits, a SendWait
// request from that command fails with ErrDeadlock instead of waiting on it.
func (s *Server) ShellWait() (env []string, done func()) {
	tok := rand.Text()
	s.mu.Lock()
	s.shells[tok] = true
	s.mu.Unlock()
	tokens := append(shellTokens(os.Getenv(EnvShellToken)), tok)
	var once sync.Once
	return []string{EnvShellToken + "=" + strings.Join(tokens, ",")}, func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.shells, tok)
			s.mu.Unlock()
		})
	}
}

func (s *Server) waitingOn(tokens []string) bool {
	for _, tok := range tokens {
		if s.shells[tok] {
			return true
		}
	}
	return false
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
		select {
		case <-s.done:
			conn.Close()
			return
		default:
		}
		if len(req.Commands) > 0 {
			select {
			case s.c <- req:
			case <-s.done:
				conn.Close()
				return
			}
			select {
			case <-s.done:
				conn.Close()
				return
			default:
			}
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
	if s.waitingOn(req.shells) {
		s.mu.Unlock()
		fmt.Fprintf(conn, "deadlock\n")
		conn.Close()
		return
	}
	s.mu.Unlock()
	// Write "waiting" before handing the request on, so that "done" cannot
	// arrive first, and while the initial deadline is still active without
	// holding s.mu.
	if _, err := fmt.Fprintf(conn, "waiting\n"); err != nil {
		conn.Close()
		return
	}
	conn.SetDeadline(time.Time{}) // for as long as the user takes
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		conn.Close()
		return
	}
	req.conn = conn
	s.waiting[req] = true
	s.mu.Unlock()
	select {
	case s.c <- req:
	case <-s.done:
		s.mu.Lock()
		if c := req.conn; c != nil {
			req.conn = nil
			delete(s.waiting, req)
			c.Close()
		}
		s.mu.Unlock()
		return
	}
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
		if !utf8.ValidString(line) {
			return nil, fmt.Errorf("%q: request is not valid UTF-8", line)
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, "@") {
			req.Commands = append(req.Commands, line)
			continue
		}
		switch verb, arg, hasArg := strings.Cut(line[1:], " "); verb {
		case "wait":
			if !filepath.IsAbs(arg) {
				return nil, fmt.Errorf("@wait %q: not an absolute file name", arg)
			}
			req.Wait = append(req.Wait, filepath.Clean(arg))
		case "shell":
			if !validToken(arg) {
				return nil, fmt.Errorf("@shell %q: bad token", arg)
			}
			req.shells = append(req.shells, arg)
		case "quiet":
			if hasArg {
				return nil, fmt.Errorf("@quiet takes no arguments")
			}
			req.Quiet = true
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

// Done answers a client that waits: err is nil if the files it waits for have
// been closed, or else why it waits no longer.  It does nothing for a client
// that does not wait or has been answered.  It may be called from any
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

// Close stops the server and removes its socket.  Clients still waiting are cut
// off without an answer, which tells them the editor has gone.
func (s *Server) Close() {
	s.ln.Close()
	os.Remove(s.Path)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.done)
	}
	for r := range s.waiting {
		r.conn.Close()
		r.conn = nil
	}
	clear(s.waiting)
}

// ErrNoEditor is returned by Send and SendWait when no editor is running.
var ErrNoEditor = errors.New("no running gamgee to send to")

// ErrEnded is returned by SendWait when the editor goes before it has closed
// the files, other than by q: it was killed, or it failed.
var ErrEnded = errors.New("the editor ended before the files were closed")

// ErrDeadlock is returned by SendWait when the editor is waiting for a shell
// command that started this process, so waiting for the editor would deadlock.
var ErrDeadlock = errors.New("the editor is waiting for this command to finish")

// Send has a running editor run the given commands: the one named by
// $GAMGEE_SOCKET if that is set, otherwise the one started most recently.
func Send(cmds []string) error {
	return send(cmds, nil, false)
}

// SendQuiet is like Send, but asks the running editor to run the commands
// without inserting them into the command window.
func SendQuiet(cmds []string) error {
	return send(cmds, nil, true)
}

// SendWait is Send for commands that open the files named in wait, which are
// absolute.  It returns once the editor has closed them all, or has ended with
// q.
func SendWait(cmds, wait []string) error {
	return sendWaiting(cmds, wait, false)
}

// SendWaitQuiet is like SendWait, but asks the running editor to run the
// commands without inserting them into the command window.
func SendWaitQuiet(cmds, wait []string) error {
	return sendWaiting(cmds, wait, true)
}

func sendWaiting(cmds, wait []string, quiet bool) error {
	if len(wait) == 0 {
		return errors.New("no files to wait for")
	}
	for _, name := range wait {
		if !filepath.IsAbs(name) {
			return fmt.Errorf("%q is not an absolute file name", name)
		}
	}
	return send(cmds, wait, quiet)
}

func send(cmds, wait []string, quiet bool) error {
	for _, c := range slices.Concat(cmds, wait) {
		if strings.ContainsAny(c, "\n\r") {
			return fmt.Errorf("%q spans lines", c)
		}
		if !utf8.ValidString(c) {
			return fmt.Errorf("%q is not valid UTF-8", c)
		}
	}
	if path := os.Getenv(EnvSocket); path != "" {
		err := sendTo(path, cmds, wait, quiet)
		var dial *dialError
		if errors.As(err, &dial) {
			return fmt.Errorf("%w (%s): %w", ErrNoEditor, path, err)
		}
		return err
	}
	for _, path := range sockets() {
		err := sendTo(path, cmds, wait, quiet)
		if err == nil {
			return nil
		}
		var dial *dialError
		if !errors.As(err, &dial) {
			return err
		}
		if isDeadSocket(dial.err) {
			// Nothing is listening: its editor died without tidying up.
			os.Remove(path)
		}
	}
	return ErrNoEditor
}

// sockets returns the sockets in Dir, newest first.
func sockets() []string {
	dir := Dir()
	if err := checkDir(dir); err != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type entry struct {
		path  string
		mtime time.Time
	}
	var list []entry
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".sock") {
			continue
		}
		p := filepath.Join(dir, name)
		var mt time.Time
		if fi, err := os.Lstat(p); err == nil {
			mt = fi.ModTime()
		}
		list = append(list, entry{path: p, mtime: mt})
	}
	slices.SortStableFunc(list, func(a, b entry) int { return b.mtime.Compare(a.mtime) })
	paths := make([]string, len(list))
	for i, e := range list {
		paths[i] = e.path
	}
	return paths
}

// A dialError is a failure to reach a socket at all.
type dialError struct{ err error }

func (e *dialError) Error() string { return e.err.Error() }
func (e *dialError) Unwrap() error { return e.err }

func sendTo(path string, cmds, wait []string, quiet bool) error {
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
	if quiet {
		fmt.Fprintf(w, "@quiet\n")
	}
	for _, name := range wait {
		fmt.Fprintf(w, "@wait %s\n", name)
	}
	if len(wait) > 0 {
		for _, tok := range shellTokens(os.Getenv(EnvShellToken)) {
			fmt.Fprintf(w, "@shell %s\n", tok)
		}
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
	case reply == "deadlock\n":
		return ErrDeadlock
	case strings.HasPrefix(reply, "ok"):
		return fmt.Errorf("the editor at %s is too old to wait for files; it has opened them", path)
	case errors.Is(err, io.EOF) && reply == "":
		return ErrEnded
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

// shellTokens splits a comma-separated list of shell tokens from the
// environment, dropping empty, invalid, and duplicate entries.
func shellTokens(v string) []string {
	if v == "" {
		return nil
	}
	var tokens []string
	for tok := range strings.SplitSeq(v, ",") {
		if validToken(tok) && !slices.Contains(tokens, tok) {
			tokens = append(tokens, tok)
		}
	}
	return tokens
}

func validToken(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] <= ' ' || s[i] >= 0x7f || s[i] == ',' {
			return false
		}
	}
	return true
}
