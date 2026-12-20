//go:build !nogui && darwin && !nometal

package gui

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Metal

#import <Metal/Metal.h>

static int darwinHasHardwareRenderer(void) {
	@autoreleasepool {
		id<MTLDevice> dev = MTLCreateSystemDefaultDevice();
		return dev != nil ? 1 : 0;
	}
}
*/
import "C"

func darwinNeedsSoftwareRenderer() bool {
	return C.darwinHasHardwareRenderer() == 0
}
