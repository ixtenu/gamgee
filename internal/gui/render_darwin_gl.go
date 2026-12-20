//go:build !nogui && darwin && nometal

package gui

/*
#cgo CFLAGS: -DGL_SILENCE_DEPRECATION -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework OpenGL

#import <AppKit/AppKit.h>
#import <OpenGL/OpenGL.h>

static int darwinHasHardwareRenderer(void) {
	@autoreleasepool {
		NSOpenGLPixelFormatAttribute attr[] = {
			NSOpenGLPFAOpenGLProfile, NSOpenGLProfileVersion3_2Core,
			NSOpenGLPFAColorSize,     24,
			NSOpenGLPFAAccelerated,
			kCGLPFASupportsAutomaticGraphicsSwitching,
			NSOpenGLPFAAllowOfflineRenderers,
			0
		};
		NSOpenGLPixelFormat *pf = [[NSOpenGLPixelFormat alloc] initWithAttributes:attr];
		return pf != nil ? 1 : 0;
	}
}
*/
import "C"

func darwinNeedsSoftwareRenderer() bool {
	return C.darwinHasHardwareRenderer() == 0
}
