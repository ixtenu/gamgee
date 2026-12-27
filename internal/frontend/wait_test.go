package frontend

import (
	"errors"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/cells"
	"github.com/ixtenu/gamgee/internal/proto"
	"github.com/ixtenu/gamgee/internal/remote"
	"github.com/ixtenu/gamgee/internal/term"
)

func TestFindFiles(t *testing.T) {
	prefix := ""
	if runtime.GOOS == "windows" {
		prefix = "C:"
	}
	absSlash := func(p string) string { return prefix + p }
	absOS := func(p string) string { return filepath.FromSlash(prefix + p) }

	t.Setenv("HOME", absSlash("/home/v"))
	files := []term.File{
		{Tag: 1, Name: ""},
		{Tag: 2, Name: "a.txt"},
		{Tag: 3, Name: "sub/b.txt"},
		{Tag: 4, Name: absSlash("/elsewhere/c.txt")},
		{Tag: 5, Name: "~/d.txt"},   // in the home directory
		{Tag: 6, Name: "./~/e.txt"}, // in a directory called ~
	}
	cases := []struct {
		names   []string
		tags    []int
		wantErr bool
	}{
		{names: []string{absOS("/home/u/a.txt")}, tags: []int{2}},
		{names: []string{absOS("/elsewhere/c.txt"), absOS("/home/u/sub/b.txt")}, tags: []int{4, 3}},
		{names: []string{absOS("/home/u")}, wantErr: true}, // not the nameless file
		{names: []string{absOS("/home/u/a.txt"), absOS("/home/u/c.txt")}, wantErr: true},
		{names: []string{absOS("/home/v/d.txt"), absOS("/home/u/~/e.txt")}, tags: []int{5, 6}},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases, struct {
			names   []string
			tags    []int
			wantErr bool
		}{names: []string{`c:\ELSEWHERE\C.TXT`, `c:\home\V\D.txt`}, tags: []int{4, 5}})
	}
	for _, c := range cases {
		tags, err := findFiles(files, absSlash("/home/u"), c.names)
		if (err != nil) != c.wantErr || !slices.Equal(tags, c.tags) {
			t.Errorf("findFiles(%q) = %v, %v; want %v, error %v", c.names, tags, err, c.tags, c.wantErr)
		}
	}
}

func TestUnfoundWaitDoesNotReportDoneOnExit(t *testing.T) {
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "ggfw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv(remote.EnvSocket, "")
	t.Setenv(remote.EnvShellToken, "")

	b := New(nil)
	b.ListenRemote(nil)
	defer b.CloseRemote()
	if b.Remote == nil {
		t.Fatal("ListenRemote did not start server")
	}

	tm := term.New(term.Config{
		Measurer: cells.Measurer{},
		Metrics:  term.CellMetrics,
		Screen:   image.Rect(0, 0, 80, 24),
		Send:     b.Link.Send,
	})

	waitFile := filepath.Join(dir, "never-opened.txt")
	waitErr := make(chan error, 1)
	go func() {
		waitErr <- remote.SendWait([]string{"B " + waitFile}, []string{waitFile})
	}()

	// Wait until the request arrives in b.Remote, then mark tm as exiting
	// via Hexit before Serve runs so the request is never opened.
	var reqArrived bool
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tm.HostData([]byte{byte(proto.Hexit), 0, 0})
		b.Serve(tm)
		if len(b.waits) != 0 {
			t.Fatalf("Serve accepted remote request after Exiting(): waits=%d", len(b.waits))
		}
		// Once SendWait is queued or closed, CloseRemote must deliver ErrEnded.
		b.CloseRemote()
		reqArrived = true
		break
	}
	if !reqArrived {
		t.Fatal("loop did not execute")
	}
	select {
	case err := <-waitErr:
		if err == nil {
			t.Fatal("SendWait succeeded even though editor exited before opening file")
		}
		if !errors.Is(err, remote.ErrEnded) && !errors.Is(err, remote.ErrNoEditor) {
			t.Errorf("SendWait = %v, want ErrEnded or ErrNoEditor", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SendWait hung after CloseRemote")
	}
}

func TestCheckWaitsSkipsUnfoundOnExit(t *testing.T) {
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "ggcw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv(remote.EnvSocket, "")
	t.Setenv(remote.EnvShellToken, "")

	b := New(nil)
	b.ListenRemote(nil)
	if b.Remote == nil {
		t.Fatal("ListenRemote did not start server")
	}

	tm := term.New(term.Config{
		Measurer: cells.Measurer{},
		Metrics:  term.CellMetrics,
		Screen:   image.Rect(0, 0, 80, 24),
		Send:     b.Link.Send,
	})

	waitFile := filepath.Join(dir, "queued.txt")
	waitErr := make(chan error, 1)
	go func() {
		waitErr <- remote.SendWait([]string{"B " + waitFile}, []string{waitFile})
	}()

	// Pull the request into b.waits while tm is still alive, so w.found is false.
	deadline := time.Now().Add(5 * time.Second)
	for len(b.waits) == 0 && time.Now().Before(deadline) {
		b.Serve(tm)
		time.Sleep(5 * time.Millisecond)
	}
	if len(b.waits) != 1 || b.waits[0].found {
		t.Fatalf("waits = %+v, want 1 unfound wait", b.waits)
	}

	// Now editor exits before the file was ever opened.
	tm.HostData([]byte{byte(proto.Hexit), 0, 0})
	b.checkWaits(tm)
	b.CloseRemote()

	select {
	case err := <-waitErr:
		if !errors.Is(err, remote.ErrEnded) {
			t.Errorf("SendWait = %v, want ErrEnded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SendWait hung")
	}
}
