//go:build unix

package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestCheckdiskSkipsFIFO verifies that automatic reloading skips FIFOs and
// pipes instead of blocking on open or replacing the buffer with empty reads,
// while still reloading symlinks to regular files.
func TestCheckdiskSkipsFIFO(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	fifo := filepath.Join(dir, "pipe")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	writerDone := make(chan error, 1)
	go func() {
		f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			writerDone <- err
			return
		}
		_, err = f.WriteString("one\ntwo\n")
		cerr := f.Close()
		if err == nil {
			err = cerr
		}
		writerDone <- err
	}()

	writeFile(t, "target", "before\n")
	if err := os.Symlink("target", "link"); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	done := make(chan string, 1)
	go func() {
		in := strings.Join([]string{
			"b pipe",
			",p",
			"b link",
			",p",
			"!printf 'after\\n' > target",
			"b pipe",
			",p",
			"b link",
			",p",
			"q",
			"",
		}, "\n")
		done <- Run(Config{Line: true, Files: []string{"pipe", "link"}}, strings.NewReader(in), &out, &errb)
	}()

	select {
	case status := <-done:
		if status != "0" && status != "" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("checkdisk hung opening FIFO")
	}
	if err := <-writerDone; err != nil {
		t.Fatalf("FIFO writer failed: %v", err)
	}
	want := "one\ntwo\nbefore\none\ntwo\nafter\n"
	if out.String() != want {
		t.Errorf("stdout = %q, want %q (stderr=%q)", out.String(), want, errb.String())
	}
	if strings.Contains(errb.String(), "pipe: reloaded") {
		t.Errorf("FIFO unexpectedly reloaded: %q", errb.String())
	}
	if !strings.Contains(errb.String(), "link: reloaded") {
		t.Errorf("symlink to regular file did not reload: %q", errb.String())
	}
}
