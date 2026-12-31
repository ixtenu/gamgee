package remote

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// runtimeDir points the package at a private directory with a path short enough
// for a socket.
func runtimeDir(t *testing.T) string {
	t.Helper()
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "gg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv(EnvSocket, "")
	t.Setenv(EnvShellToken, "")
	return dir
}

// testAbs returns an OS-absolute path for synthetic Unix-style paths in tests.
func testAbs(p string) string {
	if runtime.GOOS == "windows" {
		return "C:" + filepath.FromSlash(p)
	}
	return p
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
	if want := []string{"B /tmp/a file", "12"}; !ok || !slices.Equal(req.Commands, want) || len(req.Wait) != 0 || req.Quiet {
		t.Fatalf("Next = %+v, %v; want the commands %q (not quiet)", req, ok, want)
	}
	req.Done(nil) // does nothing for a client that does not wait
	if req, ok := srv.Next(); ok {
		t.Errorf("Next = %+v after the last request", req)
	}
	if err := SendQuiet([]string{"B /tmp/q", "7"}); err != nil {
		t.Fatal(err)
	}
	req = next(t, srv, woken)
	if want := []string{"B /tmp/q", "7"}; !slices.Equal(req.Commands, want) || !req.Quiet || len(req.Wait) != 0 {
		t.Fatalf("SendQuiet Next = %+v; want quiet commands %q", req, want)
	}
	if err := Send([]string{"two\nlines"}); err == nil {
		t.Error("Send accepted a command that spans lines")
	}
	if err := Send([]string{"B /tmp/caf\xe9"}); err == nil {
		t.Error("Send accepted a command that is not valid UTF-8")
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
	if err := SendWait([]string{"B " + testAbs("/x")}, []string{testAbs("/x")}); !errors.Is(err, ErrNoEditor) {
		t.Fatalf("SendWait with no editor = %v, want ErrNoEditor", err)
	}
	for _, wait := range [][]string{nil, {"x"}, {testAbs("/a\nb")}, {testAbs("/caf\xe9")}} {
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
	done := sendWait([]string{"B /tmp/a file", "3"}, []string{testAbs("/tmp/a file"), testAbs("/tmp/b/../c")})
	req := next(t, srv, woken)
	if want := []string{"B /tmp/a file", "3"}; !slices.Equal(req.Commands, want) {
		t.Errorf("commands %q, want %q", req.Commands, want)
	}
	if want := []string{testAbs("/tmp/a file"), testAbs("/tmp/c")}; !slices.Equal(req.Wait, want) {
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

	// Quiet wait.
	doneQ := make(chan error, 1)
	go func() { doneQ <- SendWaitQuiet([]string{"B /tmp/qw"}, []string{testAbs("/tmp/qw")}) }()
	req = next(t, srv, woken)
	if !req.Quiet || !slices.Equal(req.Commands, []string{"B /tmp/qw"}) || !slices.Equal(req.Wait, []string{testAbs("/tmp/qw")}) {
		t.Errorf("SendWaitQuiet req = %+v, want quiet wait for %s", req, testAbs("/tmp/qw"))
	}
	req.Done(nil)
	if err := result(t, doneQ); err != nil {
		t.Errorf("SendWaitQuiet = %v", err)
	}

	// Not opened.
	done = sendWait([]string{"B /d"}, []string{testAbs("/d")})
	next(t, srv, woken).Done(errors.New("/d:\nnot opened"))
	if err := result(t, done); err == nil || err.Error() != "/d: not opened" {
		t.Errorf("SendWait = %v, want the editor's reason on one line", err)
	}

	// The editor goes.
	done = sendWait([]string{"B /e"}, []string{testAbs("/e")})
	next(t, srv, woken)
	srv.Close()
	if err := result(t, done); !errors.Is(err, ErrEnded) {
		t.Errorf("SendWait = %v when the editor went, want ErrEnded", err)
	}
}

// TestRequests checks what the server makes of lines that start with @.
func TestRequests(t *testing.T) {
	a := testAbs("/a")
	ab := testAbs("/a/b")
	c := testAbs("/c")
	for _, tc := range []struct {
		in, wantErr string
		wait        []string
		shells      []string
		quiet       bool
	}{
		{in: "B " + a + "\n@wait " + a + "\n", wait: []string{a}},
		{in: "B " + a + "\n@quiet\n", quiet: true},
		{in: "@wait " + testAbs("/a/./b/") + "\n@wait " + c + "\n", wait: []string{ab, c}},
		{in: "@wait " + a + "\n@shell tok1\n@shell tok2\n@quiet\n", wait: []string{a}, shells: []string{"tok1", "tok2"}, quiet: true},
		{in: "@quiet yes\n", wantErr: "@quiet takes no arguments"},
		{in: "@quiet \n", wantErr: "@quiet takes no arguments"},
		{in: "@wait a\n", wantErr: `@wait "a": not an absolute file name`},
		{in: "@wait\n", wantErr: `@wait "": not an absolute file name`},
		{in: "@shell\n", wantErr: `@shell "": bad token`},
		{in: "@shell a b\n", wantErr: `@shell "a b": bad token`},
		{in: "@shell a,b\n", wantErr: `@shell "a,b": bad token`},
		{in: "@frob /a\n", wantErr: `unknown request "@frob /a"`},
		{in: "B /caf\xe9\n", wantErr: `"B /caf\xe9": request is not valid UTF-8`},
		{in: "@wait /caf\xe9\n", wantErr: `"@wait /caf\xe9": request is not valid UTF-8`},
	} {
		req, err := readRequest(strings.NewReader(tc.in))
		if tc.wantErr != "" {
			if err == nil || err.Error() != tc.wantErr {
				t.Errorf("%q: error %v, want %q", tc.in, err, tc.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error %v", tc.in, err)
			continue
		}
		if !slices.Equal(req.Wait, tc.wait) || !slices.Equal(req.shells, tc.shells) || req.Quiet != tc.quiet {
			t.Errorf("%q: waits=%q shells=%q quiet=%v, want %q %q %v", tc.in, req.Wait, req.shells, req.Quiet, tc.wait, tc.shells, tc.quiet)
		}
	}
}

// TestShellWait checks that SendWait from a shell command the editor is
// waiting on fails with ErrDeadlock without queuing commands, while Send still
// works, unrelated clients still wait, and finished tokens no longer match.
func TestShellWait(t *testing.T) {
	runtimeDir(t)
	woken := make(chan struct{}, 16)
	srv, err := Listen(func() { woken <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	env, done := srv.ShellWait()
	if len(env) != 1 || !strings.HasPrefix(env[0], EnvShellToken+"=") {
		t.Fatalf("ShellWait env = %q, want %s=<token>", env, EnvShellToken)
	}
	tok := strings.TrimPrefix(env[0], EnvShellToken+"=")
	if !validToken(tok) {
		t.Fatalf("ShellWait token %q is invalid", tok)
	}

	// SendWait from that shell command returns ErrDeadlock and queues
	// nothing, both when finding the socket automatically and via
	// GAMGEE_SOCKET.
	t.Setenv(EnvShellToken, tok)
	if err := SendWait([]string{"B /a"}, []string{testAbs("/a")}); !errors.Is(err, ErrDeadlock) {
		t.Fatalf("SendWait during ShellWait = %v, want ErrDeadlock", err)
	}
	t.Setenv(EnvSocket, srv.Path)
	if err := SendWait([]string{"B /a"}, []string{testAbs("/a")}); !errors.Is(err, ErrDeadlock) {
		t.Fatalf("SendWait via %s during ShellWait = %v, want ErrDeadlock", EnvSocket, err)
	}
	t.Setenv(EnvSocket, "")
	if req, ok := srv.Next(); ok {
		t.Fatalf("deadlocking SendWait queued %+v", req)
	}
	select {
	case <-woken:
		t.Fatal("deadlocking SendWait woke the server")
	default:
	}

	// A nested shell inherits the outer token and appends its own.
	env2, done2 := srv.ShellWait()
	toks := strings.TrimPrefix(env2[0], EnvShellToken+"=")
	parts := strings.Split(toks, ",")
	if len(parts) != 2 || parts[0] != tok || !validToken(parts[1]) || parts[1] == tok {
		t.Fatalf("nested ShellWait env = %q, want %s,<new>", env2, tok)
	}
	t.Setenv(EnvShellToken, "outer,"+tok+",bad token,"+tok)
	if err := SendWait([]string{"B /a"}, []string{testAbs("/a")}); !errors.Is(err, ErrDeadlock) {
		t.Fatalf("SendWait with token list = %v, want ErrDeadlock", err)
	}
	done2()

	// Send (-B) does not wait and still succeeds while the shell runs.
	if err := Send([]string{"B /b"}); err != nil {
		t.Fatalf("Send during ShellWait = %v", err)
	}
	req := next(t, srv, woken)
	if want := []string{"B /b"}; !slices.Equal(req.Commands, want) {
		t.Fatalf("Send during ShellWait queued %q, want %q", req.Commands, want)
	}

	// An unrelated client (no matching token) still waits normally.
	t.Setenv(EnvShellToken, "unrelated")
	waitDone := sendWait([]string{"B /c"}, []string{testAbs("/c")})
	next(t, srv, woken).Done(nil)
	if err := result(t, waitDone); err != nil {
		t.Fatalf("unrelated SendWait during ShellWait = %v", err)
	}

	// Once the shell finishes, a leftover process with its token no longer
	// deadlocks.
	done()
	done() // idempotent
	t.Setenv(EnvShellToken, tok)
	waitDone = sendWait([]string{"B /d"}, []string{testAbs("/d")})
	next(t, srv, woken).Done(nil)
	if err := result(t, waitDone); err != nil {
		t.Fatalf("SendWait after ShellWait done = %v", err)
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
	if err := SendWait([]string{"B /a"}, []string{testAbs("/a")}); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Errorf("SendWait to an old editor = %v, want it found too old", err)
	}
}

// TestSendWaitClosedBeforeWaiting checks that SendWait returns ErrEnded if the
// editor closes the connection before sending its initial "waiting" reply.
func TestSendWaitClosedBeforeWaiting(t *testing.T) {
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
		conn.Close()
	}()
	if err := SendWait([]string{"B /a"}, []string{testAbs("/a")}); !errors.Is(err, ErrEnded) {
		t.Errorf("SendWait when editor closes before waiting = %v, want ErrEnded", err)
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
	err = Send([]string{"x"})
	if err == nil {
		t.Fatal("Send to a socket that is not there succeeded")
	}
	if !errors.Is(err, ErrNoEditor) {
		t.Errorf("Send to dead %s = %v, want errors.Is(_, ErrNoEditor)", EnvSocket, err)
	}
}

func TestListenRefusesSharedDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not use Unix directory mode bits")
	}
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

func TestDirIgnoresRelative(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "relative/path")
	if got := Dir(); !filepath.IsAbs(got) {
		t.Errorf("Dir() = %q with relative XDG_RUNTIME_DIR, want absolute", got)
	}
	if runtime.GOOS == "windows" {
		t.Setenv("XDG_RUNTIME_DIR", "")
		t.Setenv("LOCALAPPDATA", `relative\path`)
		if got := Dir(); !filepath.IsAbs(got) {
			t.Errorf("Dir() = %q with relative LOCALAPPDATA, want absolute", got)
		}
	}
}

func TestSocketsWithGlobMetachars(t *testing.T) {
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "gg[1]")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv(EnvSocket, "")
	t.Setenv(EnvShellToken, "")

	srv, err := Listen(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if err := Send([]string{"hello"}); err != nil {
		t.Fatalf("Send in dir %q = %v", dir, err)
	}
	if req, ok := srv.Next(); !ok || !slices.Equal(req.Commands, []string{"hello"}) {
		t.Errorf("Next = %+v, %v; want hello", req, ok)
	}
}

func TestSendSkipsSharedDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not use Unix directory mode bits")
	}
	runtimeDir(t)
	srv, err := Listen(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if fi, err := os.Lstat(srv.Path); err != nil {
		t.Fatal(err)
	} else if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("socket mode = %#o, want 0600", perm)
	}
	sockDir := filepath.Dir(srv.Path)
	if err := os.Chmod(sockDir, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(sockDir, 0o700) })
	if err := Send([]string{"hello"}); !errors.Is(err, ErrNoEditor) {
		t.Errorf("Send into shared dir = %v, want ErrNoEditor", err)
	}
}

func TestCloseWithFullQueue(t *testing.T) {
	runtimeDir(t)
	srv, err := Listen(nil)
	if err != nil {
		t.Fatal(err)
	}
	// Fill srv.c so the next serve() blocks on sending into s.c.
	for range cap(srv.c) {
		srv.c <- &Request{}
	}
	done := make(chan error, 1)
	go func() {
		done <- Send([]string{"blocked"})
	}()
	// Give the client time to connect and block on s.c <- req.
	time.Sleep(50 * time.Millisecond)
	srv.Close()
	srv.Close() // idempotent
	select {
	case err := <-done:
		if err == nil {
			t.Error("Send succeeded after Close on full queue")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Send hung after Server.Close with full queue")
	}
}

func TestIsDeadSocketPreservesTransientErrors(t *testing.T) {
	if isDeadSocket(os.ErrDeadlineExceeded) {
		t.Error("isDeadSocket(ErrDeadlineExceeded) = true, want false")
	}
	if isDeadSocket(os.ErrPermission) {
		t.Error("isDeadSocket(ErrPermission) = true, want false")
	}
}

func TestListenAtomicPublish(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows AF_UNIX sockets cannot be renamed while listening")
	}
	runtimeDir(t)
	sockDir := Dir()
	for range 30 {
		srv, err := Listen(nil)
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		entries, err := os.ReadDir(sockDir)
		if err != nil {
			srv.Close()
			t.Fatalf("ReadDir: %v", err)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".t") {
				srv.Close()
				t.Fatalf("leftover temporary socket %q in %s", e.Name(), sockDir)
			}
		}
		if fi, err := os.Lstat(srv.Path); err != nil {
			srv.Close()
			t.Fatalf("Lstat(%s): %v", srv.Path, err)
		} else if perm := fi.Mode().Perm(); perm != 0o600 {
			srv.Close()
			t.Fatalf("socket mode = %#o, want 0600", perm)
		}
		if err := Send([]string{"ping"}); err != nil {
			srv.Close()
			t.Fatalf("Send immediately after Listen: %v", err)
		}
		srv.Close()
	}
}
