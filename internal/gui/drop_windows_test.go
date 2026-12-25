//go:build !nogui && windows

package gui

import (
	"encoding/binary"
	"runtime"
	"slices"
	"testing"
	"time"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/system"
	"gioui.org/op"
	"golang.org/x/sys/windows"
)

var (
	kernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalAlloc   = kernel32.NewProc("GlobalAlloc")
	procGlobalLock    = kernel32.NewProc("GlobalLock")
	procGlobalUnlk    = kernel32.NewProc("GlobalUnlock")
	procGlobalFree    = kernel32.NewProc("GlobalFree")
	procRtlMoveMemory = kernel32.NewProc("RtlMoveMemory")
)

const (
	gmemMoveable = 0x0002
	gmemZeroInit = 0x0040
)

func makeHDrop(t *testing.T, paths []string) uintptr {
	t.Helper()
	var utf16 []uint16
	for _, p := range paths {
		u, err := windows.UTF16FromString(p)
		if err != nil {
			t.Fatal(err)
		}
		utf16 = append(utf16, u...)
	}
	utf16 = append(utf16, 0) // double-NUL terminator

	const hdrSize = 20 // sizeof(DROPFILES): 5 x 4-byte fields
	buf := make([]byte, hdrSize+len(utf16)*2)
	binary.LittleEndian.PutUint32(buf[0:4], hdrSize) // pFiles
	binary.LittleEndian.PutUint32(buf[16:20], 1)     // fWide = TRUE
	for i, c := range utf16 {
		binary.LittleEndian.PutUint16(buf[hdrSize+i*2:], c)
	}

	hMem, _, err := procGlobalAlloc.Call(gmemMoveable|gmemZeroInit, uintptr(len(buf)))
	if hMem == 0 {
		t.Fatalf("GlobalAlloc: %v", err)
	}
	ptr, _, err := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		t.Fatalf("GlobalLock: %v", err)
	}
	procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	runtime.KeepAlive(buf)
	procGlobalUnlk.Call(hMem)
	return hMem
}

// TestWindowsDropFiles exercises the comctl32 window subclass and WM_DROPFILES
// handling on a real Gio HWND, verifying multi-file UTF-16 decoding and cleanup
// on WM_NCDESTROY.
func TestWindowsDropFiles(t *testing.T) {
	w := new(app.Window)
	w.Option(app.Title("gamgee-drop-test"), app.CustomRenderer(true))

	want := []string{
		`C:\Users\alice\hello.txt`,
		`C:\Users\alice\dir with spaces\café.txt`,
	}
	gotCh := make(chan []dropItem, 1)
	dropper := newFileDropper(func(items []dropItem) {
		gotCh <- items
	})

	done := make(chan error, 1)
	go func() {
		var ops op.Ops
		var hwnd uintptr
		var sent bool
		for {
			e := w.Event()
			switch e := e.(type) {
			case app.DestroyEvent:
				dropper.close()
				done <- e.Err
				return
			case app.FrameEvent:
				e.Frame(&ops)
				if hwnd != 0 && !sent {
					sent = true
					hDrop := makeHDrop(t, want)
					w.Run(func() {
						procSendMessageW.Call(hwnd, wmDropFiles, hDrop, 0)
					})
					w.Perform(system.ActionClose)
				}
			default:
				if dropper.viewEvent(w, e) {
					if v, ok := e.(app.Win32ViewEvent); ok && v.Valid() {
						hwnd = v.HWND
						w.Invalidate()
					}
				}
			}
		}
	}()

	var got []dropItem
	select {
	case got = <-gotCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for WM_DROPFILES callback")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("window DestroyEvent error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Win32 window to close")
	}

	gotPaths := make([]string, len(got))
	for i, it := range got {
		gotPaths[i] = it.path
	}
	if !slices.Equal(gotPaths, want) {
		t.Fatalf("dropped paths = %q, want %q", gotPaths, want)
	}
	winDropMu.Lock()
	leaked := len(winDropMap)
	winDropMu.Unlock()
	if leaked != 0 {
		t.Errorf("winDropMap has %d leaked entries after WM_NCDESTROY", leaked)
	}
}
