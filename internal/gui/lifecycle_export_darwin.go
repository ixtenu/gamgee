//go:build !nogui && darwin

package gui

import "C"

//export gamgeeOnAppTerminate
func gamgeeOnAppTerminate() {
	termMu.Lock()
	fn := termFunc
	termFunc = nil
	termMu.Unlock()
	if fn != nil {
		fn()
	}
}

//export gamgeeOnWindowClose
func gamgeeOnWindowClose() {
	closeOnce.Do(func() {
		if windowClosedCh != nil {
			close(windowClosedCh)
		}
	})
}

//export gamgeeOnScrollEvent
func gamgeeOnScrollEvent(ts C.double, discrete C.int) {
	recordScrollEvent(float64(ts), discrete != 0)
}
