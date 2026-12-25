//go:build !nogui && unix

package gui

import (
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestOpenDropItemFIFO(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, msg := openDropItem(dropItem{path: fifo}, runtime.GOOS)
	if cmd != "" || !strings.Contains(msg, ": not a regular file") {
		t.Fatalf("openDropItem(fifo) = (%q, %q), want not-a-regular-file message", cmd, msg)
	}
}
