package remote

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// runtimeDir points the package at a private directory with a path short
// enough for a socket.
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
	for _, want := range []string{"B /tmp/a file", "12"} {
		got, ok := srv.Next()
		if !ok || got != want {
			t.Fatalf("Next = %q, %v; want %q", got, ok, want)
		}
	}
	if got, ok := srv.Next(); ok {
		t.Errorf("Next = %q after the last command", got)
	}
	if err := Send([]string{"two\nlines"}); err == nil {
		t.Error("Send accepted a command that spans lines")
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
	if got, ok := srv.Next(); !ok || got != "hello" {
		t.Errorf("Next = %q, %v; want hello", got, ok)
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
	if got, _ := a.Next(); got != "x" {
		t.Errorf("Next = %q, want x", got)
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
