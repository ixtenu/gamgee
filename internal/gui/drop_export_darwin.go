//go:build !nogui && darwin

package gui

/*
#include <stddef.h>
#include <stdint.h>
*/
import "C"

import "unsafe"

//export gamgeeOnDropFiles
func gamgeeOnDropFiles(viewPtr C.uintptr_t, buf *C.char, n C.size_t) {
	if buf == nil || n == 0 {
		return
	}
	dispatchDarwinDrop(uintptr(viewPtr), C.GoBytes(unsafe.Pointer(buf), C.int(n)))
}
