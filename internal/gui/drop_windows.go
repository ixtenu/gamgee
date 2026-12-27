//go:build !nogui && windows

package gui

import (
	"sync"
	"syscall"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/event"
	"golang.org/x/sys/windows"
)

var (
	shell32                         = windows.NewLazySystemDLL("shell32.dll")
	comctl32                        = windows.NewLazySystemDLL("comctl32.dll")
	procDragAcceptFiles             = shell32.NewProc("DragAcceptFiles")
	procDragQueryFileW              = shell32.NewProc("DragQueryFileW")
	procDragFinish                  = shell32.NewProc("DragFinish")
	procSetWindowSubclass           = comctl32.NewProc("SetWindowSubclass")
	procRemoveWindowSubclass        = comctl32.NewProc("RemoveWindowSubclass")
	procDefSubclassProc             = comctl32.NewProc("DefSubclassProc")
	procChangeWindowMessageFilterEx = user32.NewProc("ChangeWindowMessageFilterEx")

	winDropProcOnce sync.Once
	winDropProcAddr uintptr

	winDropMu  sync.Mutex
	winDropMap = map[uintptr]*fileDropper{}
)

const (
	wmDropFiles       = 0x0233
	wmCopyData        = 0x004A
	wmCopyGlobalData  = 0x0049
	wmNCDestroy       = 0x0082
	msgfltAllow       = 1
	dragQueryCount    = 0xFFFFFFFF
	winDropSubclassID = 1
)

// fileDropper hooks WM_DROPFILES on Gio's HWND via a comctl32 window subclass
// so files dragged from Explorer open in Gamgee without modifying Gio.
type fileDropper struct {
	onDrop func([]dropItem)

	mu   sync.Mutex
	hwnd uintptr
}

func newFileDropper(onDrop func([]dropItem)) *fileDropper {
	return &fileDropper{onDrop: onDrop}
}

func (d *fileDropper) viewEvent(w *app.Window, e event.Event) bool {
	if d == nil {
		return false
	}
	v, ok := e.(app.Win32ViewEvent)
	if !ok {
		return false
	}
	if !v.Valid() {
		d.close()
		return true
	}
	d.close()
	winDropProcOnce.Do(func() {
		winDropProcAddr = syscall.NewCallback(winDropSubclassProc)
	})
	d.mu.Lock()
	d.hwnd = v.HWND
	d.mu.Unlock()
	winDropMu.Lock()
	winDropMap[v.HWND] = d
	winDropMu.Unlock()

	apply := func() {
		procSetWindowSubclass.Call(v.HWND, winDropProcAddr, winDropSubclassID, 0)
		procDragAcceptFiles.Call(v.HWND, 1)
		if procChangeWindowMessageFilterEx.Find() == nil {
			procChangeWindowMessageFilterEx.Call(v.HWND, wmDropFiles, msgfltAllow, 0)
			procChangeWindowMessageFilterEx.Call(v.HWND, wmCopyData, msgfltAllow, 0)
			procChangeWindowMessageFilterEx.Call(v.HWND, wmCopyGlobalData, msgfltAllow, 0)
		}
	}
	if w != nil {
		w.Run(apply)
	} else {
		apply()
	}
	return true
}

func (d *fileDropper) close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	hwnd := d.hwnd
	d.hwnd = 0
	d.mu.Unlock()
	if hwnd == 0 {
		return
	}
	winDropMu.Lock()
	if winDropMap[hwnd] == d {
		delete(winDropMap, hwnd)
	}
	winDropMu.Unlock()
}

func winDropSubclassProc(hwnd, msg, wParam, lParam, uIdSubclass, dwRefData uintptr) uintptr {
	switch msg {
	case wmDropFiles:
		items := queryDropFiles(wParam)
		winDropMu.Lock()
		d := winDropMap[hwnd]
		winDropMu.Unlock()
		if d != nil && d.onDrop != nil && len(items) > 0 {
			d.onDrop(items)
		}
		return 0
	case wmNCDestroy:
		winDropMu.Lock()
		delete(winDropMap, hwnd)
		winDropMu.Unlock()
		procRemoveWindowSubclass.Call(hwnd, winDropProcAddr, winDropSubclassID)
	}
	ret, _, _ := procDefSubclassProc.Call(hwnd, msg, wParam, lParam)
	return ret
}

func queryDropFiles(hDrop uintptr) []dropItem {
	defer procDragFinish.Call(hDrop)
	n, _, _ := procDragQueryFileW.Call(hDrop, dragQueryCount, 0, 0)
	count := uint32(n)
	if count == 0 || count == dragQueryCount {
		return nil
	}
	items := make([]dropItem, 0, count)
	for i := range count {
		need, _, _ := procDragQueryFileW.Call(hDrop, uintptr(i), 0, 0)
		if need == 0 {
			continue
		}
		buf := make([]uint16, need+1)
		got, _, _ := procDragQueryFileW.Call(hDrop, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if got == 0 {
			continue
		}
		items = append(items, dropItem{path: windows.UTF16ToString(buf[:got])})
	}
	return items
}
