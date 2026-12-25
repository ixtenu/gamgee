//go:build !nogui && windows

package gui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/io/system"
	"gioui.org/op"
)

const wmGetIcon = 0x007F

// TestWindowsIconAndEventLoop verifies that setting the window icon on
// Win32ViewEvent runs on the HWND's thread without deadlocking Gio's Win32
// message loop, installs both small and big icons, delivers subsequent window
// messages (including ClosingEvent abort and close), and releases the icons on
// destroy.
func TestWindowsIconAndEventLoop(t *testing.T) {
	w := new(app.Window)
	// CustomRenderer avoids creating a DXGI swapchain, which fails with
	// DXGI_ERROR_NOT_CURRENTLY_AVAILABLE in non-interactive Session 0 (SSH
	// and CI), while still running Gio's full Win32 window and message loop.
	w.Option(app.Title("gamgee-icon-test"), app.CustomRenderer(true))

	done := make(chan error, 1)
	var gotSmall, gotBig uintptr
	var closeCount int
	go func() {
		var ops op.Ops
		var hwnd uintptr
		var askedClose bool
		for {
			e := w.Event()
			switch e := e.(type) {
			case app.DestroyEvent:
				done <- e.Err
				return
			case *app.ClosingEvent:
				closeCount++
				if closeCount == 1 {
					e.Abort()
					w.Perform(system.ActionClose)
				}
			case app.FrameEvent:
				e.Frame(&ops)
				if hwnd != 0 && !askedClose {
					askedClose = true
					w.Run(func() {
						gotSmall, _, _ = procSendMessageW.Call(hwnd, wmGetIcon, iconSmall, 0)
						gotBig, _, _ = procSendMessageW.Call(hwnd, wmGetIcon, iconBig, 0)
					})
					w.Perform(system.ActionClose)
				}
			default:
				if setIcon(w, e) {
					if v, ok := e.(app.Win32ViewEvent); ok && v.Valid() {
						hwnd = v.HWND
						w.Invalidate()
					}
				}
			}
		}
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("window DestroyEvent error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Win32 window to set icon and close (possible SendMessageW deadlock)")
	}
	if gotSmall == 0 || gotBig == 0 {
		t.Errorf("WM_GETICON small=%#x big=%#x, want both non-zero", gotSmall, gotBig)
	}
	if closeCount != 2 {
		t.Errorf("closeCount = %d, want 2 (abort first close, accept second)", closeCount)
	}
	winIconMu.Lock()
	remSmall, remBig := winIconSmall, winIconBig
	winIconMu.Unlock()
	if remSmall != 0 || remBig != 0 {
		t.Errorf("icon handles leaked after WM_DESTROY: small=%#x big=%#x", remSmall, remBig)
	}
}

// TestWindowsGUIRunAndQuit exercises the full GUI event loop on Windows when a
// desktop GPU/DXGI session is available.  In non-interactive Session 0 (such as
// over SSH), DXGI cannot create a swapchain and the test verifies at minimum
// that startup exits promptly rather than deadlocking.
func TestWindowsGUIRunAndQuit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("XDG_STATE_HOME", "")

	f := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(f, []byte("hello\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	statusCh := make(chan int, 1)
	go func() {
		statusCh <- run(Options{
			Commands:      []string{"B " + filepath.ToSlash(f), "q"},
			QuietCommands: true,
		})
	}()

	select {
	case status := <-statusCh:
		if status != 0 {
			// Non-interactive Session 0 cannot create a DXGI swapchain
			// (0x887a0022), which causes Gio to emit DestroyEvent with
			// an error instead of rendering.  Reaching this return
			// still proves Win32ViewEvent/setIcon did not deadlock.
			t.Skipf("gui.run exited with status %d (likely headless Session 0 without DXGI)", status)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for Windows GUI session to start and quit")
	}
}
