//go:build !nogui && windows

package gui

import (
	"runtime"
	"sync"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/event"
	"golang.org/x/sys/windows"

	"github.com/ixtenu/gamgee/internal/desktop"
)

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	procCreateIconFromResEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon         = user32.NewProc("DestroyIcon")
	procSendMessageW        = user32.NewProc("SendMessageW")
	winIconMu               sync.Mutex
	winIconSmall            uintptr
	winIconBig              uintptr
)

const (
	wmSetIcon      = 0x0080
	iconSmall      = 0
	iconBig        = 1
	iconResVersion = 0x00030000
	lrDefaultColor = 0x00000000
)

// setIcon assigns the window's titlebar and taskbar icons on Windows when Gio
// reports a Win32ViewEvent, and destroys the icon handles when the view goes
// away.
//
// Gio delivers Win32ViewEvent synchronously from the OS thread that owns the
// HWND before its message loop starts; calling SendMessageW directly from this
// goroutine would deadlock waiting for that thread to pump messages.  Running
// SendMessageW via w.Run executes it on the HWND's own thread, where
// SendMessageW invokes WindowProc directly without waiting on the message
// queue.
func setIcon(w *app.Window, e event.Event) bool {
	v, ok := e.(app.Win32ViewEvent)
	if !ok {
		return false
	}
	winIconMu.Lock()
	defer winIconMu.Unlock()
	if !v.Valid() {
		if winIconSmall != 0 {
			procDestroyIcon.Call(winIconSmall)
			winIconSmall = 0
		}
		if winIconBig != 0 {
			procDestroyIcon.Call(winIconBig)
			winIconBig = 0
		}
		return true
	}
	small := createIconFromPNG(desktop.IconPNG(32))
	big := createIconFromPNG(desktop.IconPNG(64))
	apply := func() {
		if small != 0 {
			procSendMessageW.Call(v.HWND, wmSetIcon, iconSmall, small)
		}
		if big != 0 {
			procSendMessageW.Call(v.HWND, wmSetIcon, iconBig, big)
		}
	}
	if w != nil {
		w.Run(apply)
	} else {
		apply()
	}
	if small != 0 {
		if winIconSmall != 0 {
			procDestroyIcon.Call(winIconSmall)
		}
		winIconSmall = small
	}
	if big != 0 {
		if winIconBig != 0 {
			procDestroyIcon.Call(winIconBig)
		}
		winIconBig = big
	}
	return true
}

func createIconFromPNG(data []byte) uintptr {
	if len(data) == 0 {
		return 0
	}
	h, _, _ := procCreateIconFromResEx.Call(
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		1, // fIcon = TRUE
		iconResVersion,
		0, 0, // use the PNG's intrinsic dimensions
		lrDefaultColor,
	)
	runtime.KeepAlive(data)
	return h
}
