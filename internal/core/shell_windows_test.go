//go:build windows

package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestWindowsShellBackgroundSurvivesClose verifies that a background process
// launched with !start in graphical/TUI mode (where shell commands run inside a
// Windows Job Object) survives when the shell command returns and its job
// handle is closed.
func TestWindowsShellBackgroundSurvivesClose(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("USER", "gamgee-test-winbg")

	var out, errb bytes.Buffer
	s := newSam(strings.NewReader(""), &out, &errb)
	t.Cleanup(func() { os.Remove(s.samerr()) })
	s.downloaded = true
	s.cmd = s.newfile()
	s.cmd.unread = false
	s.seq = 1

	marker := filepath.Join(dir, "bg.txt")
	cmd := `start /b /min cmd /c "ping -n 2 127.0.0.1 >nul & echo done> bg.txt"`
	if !s.protect(func() { s.shell(nil, '!', []rune(cmd), 0) }) {
		t.Fatalf("!start unwound via hiccough")
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(marker); err == nil && strings.Contains(string(data), "done") {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("background process did not write %s after !start returned", marker)
}
