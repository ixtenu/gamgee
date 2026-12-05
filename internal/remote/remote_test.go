package remote

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// runtimeDir points the package at a private directory with a path short enough
// for a socket.
func runtimeDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "gg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv(EnvSocket, "")
	return dir
}

func TestSend(t *testing.T) {
	runtimeDir(t)
	if err := Send([]string{"B x"}); !errors.Is(err, ErrNoEditor) {
		t.Fatalf("Send with no editor = %v, want ErrNoEditor", err)
	}

	woken := make(chan struct{}, 16)
	srv, err := Listen(func() { woken <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if err := Send([]string{"B /tmp/a file", "", "12"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-woken:
	case <-time.After(5 * time.Second):
		t.Fatal("notify was not called")
	}
	req, ok := srv.Next()
	if want := []string{"B /tmp/a file", "12"}; !ok || !slices.Equal(req.Commands, want) || len(req.Wait) != 0 {
		t.Fatalf("Next = %+v, %v; want the commands %q", req, ok, want)
	}
	req.Done(nil) // does nothing for a client that does not wait
	if req, ok := srv.Next(); ok {
		t.Errorf("Next = %+v after the last request", req)
	}
	if err := Send([]string{"two\nlines"}); err == nil {
		t.Error("Send accepted a command that spans lines")
	}
}

// next waits for the next request to the server.
func next(t *testing.T, srv *Server, woken <-chan struct{}) *Request {
	t.Helper()
	for {
		if req, ok := srv.Next(); ok {
			return req
		}
		select {
		case <-woken:
		case <-time.After(5 * time.Second):
			t.Fatal("no request arrived")
		}
	}
}

// sendWait runs SendWait on a goroutine of its own and returns where its result
// will arrive.
func sendWait(cmds, wait []string) <-chan error {
	c := make(chan error, 1)
	go func() { c <- SendWait(cmds, wait) }()
	return c
}

func result(t *testing.T, c <-chan error) error {
	t.Helper()
	select {
	case err := <-c:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("SendWait did not return")
		return nil
	}
}

func TestSendWait(t *testing.T) {
	runtimeDir(t)
	if err := SendWait([]string{"B /x"}, []string{"/x"}); !errors.Is(err, ErrNoEditor) {
		t.Fatalf("SendWait with no editor = %v, want ErrNoEditor", err)
	}
	for _, wait := range [][]string{nil, {"x"}, {"/a\nb"}} {
		if err := SendWait(nil, wait); err == nil || errors.Is(err, ErrNoEditor) {
			t.Errorf("SendWait(nil, %q) = %v, want a complaint", wait, err)
		}
	}

	woken := make(chan struct{}, 16)
	srv, err := Listen(func() { woken <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// Closed.
	done := sendWait([]string{"B /tmp/a file", "3"}, []string{"/tmp/a file", "/tmp/b/../c"})
	req := next(t, srv, woken)
	if want := []string{"B /tmp/a file", "3"}; !slices.Equal(req.Commands, want) {
		t.Errorf("commands %q, want %q", req.Commands, want)
	}
	if want := []string{"/tmp/a file", "/tmp/c"}; !slices.Equal(req.Wait, want) {
		t.Errorf("waits for %q, want %q", req.Wait, want)
	}
	select {
	case err := <-done:
		t.Fatalf("SendWait returned %v before the files were closed", err)
	case <-time.After(50 * time.Millisecond):
	}
	req.Done(nil)
	req.Done(errors.New("twice")) // already answered
	if err := result(t, done); err != nil {
		t.Errorf("SendWait = %v once the files were closed", err)
	}

	// Not opened.
	done = sendWait([]string{"B /d"}, []string{"/d"})
	next(t, srv, woken).Done(errors.New("/d:\nnot opened"))
	if err := result(t, done); err == nil || err.Error() != "/d: not opened" {
		t.Errorf("SendWait = %v, want the editor's reason on one line", err)
	}

	// The editor goes.
	done = sendWait([]string{"B /e"}, []string{"/e"})
	next(t, srv, woken)
	srv.Close()
	if err := result(t, done); !errors.Is(err, ErrEnded) {
		t.Errorf("SendWait = %v when the editor went, want ErrEnded", err)
	}
}

// TestRequests checks what the server makes of lines that start with @.
func TestRequests(t *testing.T) {
	for _, c := range []struct {
		in, wantErr string
		wait        []string
	}{
		{in: "B /a\n@wait /a\n", wait: []string{"/a"}},
		{in: "@wait /a/./b/\n@wait /c\n", wait: []string{"/a/b", "/c"}},
		{in: "@wait a\n", wantErr: `@wait "a": not an absolute file name`},
		{in: "@wait\n", wantErr: `@wait "": not an absolute file name`},
		{in: "@frob /a\n", wantErr: `unknown request "@frob /a"`},
	} {
		req, err := readRequest(strings.NewReader(c.in))
		if c.wantErr != "" {
			if err == nil || err.Error() != c.wantErr {
				t.Errorf("%q: error %v, want %q", c.in, err, c.wantErr)
			}
			continue
		}
		if err != nil || !slices.Equal(req.Wait, c.wait) {
			t.Errorf("%q: waits for %q (%v), want %q", c.in, req.Wait, err, c.wait)
		}
	}
}

// TestSendWaitOldEditor checks that a client that waits finds out when the
// editor is too old to know how, and answers as all requests used to.
func TestSendWaitOldEditor(t *testing.T) {
	dir := runtimeDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "gamgee"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(dir, "gamgee", "1.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		io.ReadAll(conn)
		io.WriteString(conn, "ok 2\n")
		conn.Close()
	}()
	if err := SendWait([]string{"B /a"}, []string{"/a"}); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Errorf("SendWait to an old editor = %v, want it found too old", err)
	}
}

func TestSendPrefersNewestAndSkipsDead(t *testing.T) {
	dir := runtimeDir(t)
	srv, err := Listen(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	// A socket file that nothing listens on, newer than the live one.
	dead := filepath.Join(dir, "gamgee", "1.sock")
	if err := os.WriteFile(dead, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	os.Chtimes(dead, future, future)

	if err := Send([]string{"hello"}); err != nil {
		t.Fatal(err)
	}
	if req, ok := srv.Next(); !ok || !slices.Equal(req.Commands, []string{"hello"}) {
		t.Errorf("Next = %+v, %v; want hello", req, ok)
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Errorf("the dead socket was not removed: %v", err)
	}
}

func TestSendToNamedSocket(t *testing.T) {
	runtimeDir(t)
	a, err := Listen(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	t.Setenv(EnvSocket, a.Path)
	if err := Send([]string{"x"}); err != nil {
		t.Fatal(err)
	}
	if req, _ := a.Next(); req == nil || !slices.Equal(req.Commands, []string{"x"}) {
		t.Errorf("Next = %+v, want x", req)
	}
	t.Setenv(EnvSocket, filepath.Join(filepath.Dir(a.Path), "gone.sock"))
	if err := Send([]string{"x"}); err == nil {
		t.Error("Send to a socket that is not there succeeded")
	}
}

func TestListenRefusesSharedDir(t *testing.T) {
	dir := runtimeDir(t)
	if err := os.Mkdir(filepath.Join(dir, "gamgee"), 0o777); err != nil {
		t.Fatal(err)
	}
	os.Chmod(filepath.Join(dir, "gamgee"), 0o777)
	if srv, err := Listen(nil); err == nil {
		srv.Close()
		t.Error("Listen used a directory that others can write to")
	}
}
