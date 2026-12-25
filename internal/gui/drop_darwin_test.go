//go:build !nogui && darwin

package gui

import (
	"os"
	"path/filepath"
	"testing"

	"gioui.org/app"
	"golang.org/x/text/unicode/norm"
)

func TestDarwinDropView(t *testing.T) {
	view := newTestDropView()
	defer releaseTestDropView(view)

	var got []dropItem
	d := newFileDropper(func(items []dropItem) {
		got = append(got, items...)
	})
	defer d.close()

	if !d.viewEvent(nil, app.AppKitViewEvent{View: view}) {
		t.Fatal("viewEvent(AppKitViewEvent) = false, want true")
	}

	if op := testDragTextOnly(view); op != 0 {
		t.Fatalf("draggingEntered for plain text = %d, want 0 (NSDragOperationNone)", op)
	}

	dir := t.TempDir()
	p1 := filepath.Join(dir, "gamgee alpha.txt")
	p2 := filepath.Join(dir, "café.txt")
	if err := os.WriteFile(p1, []byte("one\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, []byte("two\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if !testDragFiles(view, p1, p2) {
		t.Fatal("file drag failed draggingEntered/prepareForDragOperation/performDragOperation")
	}

	want := []string{p1, p2}
	if len(got) != len(want) {
		t.Fatalf("dropped items = %#v, want %d items", got, len(want))
	}
	for i, w := range want {
		if got[i].err != "" {
			t.Fatalf("dropped[%d] unexpected err %q", i, got[i].err)
		}
		if norm.NFC.String(got[i].path) != norm.NFC.String(w) {
			t.Errorf("dropped[%d].path = %q, want %q (modulo NFC)", i, got[i].path, w)
		}
		fiGot, err := os.Stat(got[i].path)
		if err != nil {
			t.Fatalf("os.Stat(dropped[%d] %q): %v", i, got[i].path, err)
		}
		fiWant, err := os.Stat(w)
		if err != nil {
			t.Fatalf("os.Stat(want[%d] %q): %v", i, w, err)
		}
		if !os.SameFile(fiGot, fiWant) {
			t.Errorf("dropped[%d] %q is not the same file as %q", i, got[i].path, w)
		}
	}

	d.viewEvent(nil, app.AppKitViewEvent{})
	darwinDropMu.Lock()
	_, stillPresent := darwinDropMap[view]
	darwinDropMu.Unlock()
	if stillPresent {
		t.Error("view remained in darwinDropMap after invalid AppKitViewEvent")
	}
}
