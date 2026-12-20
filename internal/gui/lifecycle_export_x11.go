//go:build !nogui && ((linux && !android) || freebsd || openbsd) && !nox11

package gui

import "C"

//export gamgeeOnXIOError
func gamgeeOnXIOError(display *C.char) {
	var name string
	if display != nil {
		name = C.GoString(display)
	}
	handleXIOError(name)
}
