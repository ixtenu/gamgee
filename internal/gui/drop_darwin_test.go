//go:build !nogui && darwin

package gui

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit

#import <AppKit/AppKit.h>
#include <stdlib.h>

@interface GamgeeTestDropView : NSView
@end

@implementation GamgeeTestDropView
@end

@interface GamgeeTestDragInfo : NSObject
@property (nonatomic, strong) NSPasteboard *pb;
@property (nonatomic, assign) NSDragOperation mask;
@end

@implementation GamgeeTestDragInfo
- (NSPasteboard *)draggingPasteboard {
	return self.pb;
}
- (NSDragOperation)draggingSourceOperationMask {
	return self.mask;
}
@end

static CFTypeRef gamgeeNewTestDropView(void) {
	@autoreleasepool {
		GamgeeTestDropView *v = [[GamgeeTestDropView alloc] initWithFrame:NSMakeRect(0, 0, 100, 100)];
		return CFBridgingRetain(v);
	}
}

static void gamgeeReleaseCF(CFTypeRef ref) {
	if (ref != NULL) {
		CFRelease(ref);
	}
}

static NSUInteger gamgeeTestDragTextOnly(CFTypeRef viewRef) {
	@autoreleasepool {
		NSView *v = (__bridge NSView *)viewRef;
		NSPasteboard *pb = [NSPasteboard pasteboardWithUniqueName];
		[pb clearContents];
		[pb setString:@"hello" forType:NSPasteboardTypeString];
		GamgeeTestDragInfo *info = [[GamgeeTestDragInfo alloc] init];
		info.pb = pb;
		info.mask = NSDragOperationCopy;
		id<NSDraggingDestination> dest = (id<NSDraggingDestination>)v;
		NSDragOperation op = [dest draggingEntered:(id<NSDraggingInfo>)info];
		[pb releaseGlobally];
		return (NSUInteger)op;
	}
}

static int gamgeeTestDragFiles(CFTypeRef viewRef, const char *p1, const char *p2) {
	@autoreleasepool {
		NSView *v = (__bridge NSView *)viewRef;
		NSPasteboard *pb = [NSPasteboard pasteboardWithUniqueName];
		[pb clearContents];
		NSURL *u1 = [NSURL fileURLWithPath:[NSString stringWithUTF8String:p1]];
		NSURL *u2 = [NSURL fileURLWithPath:[NSString stringWithUTF8String:p2]];
		[pb writeObjects:@[u1, u2]];
		GamgeeTestDragInfo *info = [[GamgeeTestDragInfo alloc] init];
		info.pb = pb;
		info.mask = NSDragOperationCopy | NSDragOperationMove;
		id<NSDraggingDestination> dest = (id<NSDraggingDestination>)v;
		NSDragOperation op = [dest draggingEntered:(id<NSDraggingInfo>)info];
		BOOL prep = [dest prepareForDragOperation:(id<NSDraggingInfo>)info];
		BOOL perf = [dest performDragOperation:(id<NSDraggingInfo>)info];
		[pb releaseGlobally];
		if (op != NSDragOperationCopy || !prep || !perf) {
			return 0;
		}
		return 1;
	}
}
*/
import "C"

import (
	"slices"
	"testing"
	"unsafe"

	"gioui.org/app"
)

func TestDarwinDropView(t *testing.T) {
	viewRef := C.gamgeeNewTestDropView()
	defer C.gamgeeReleaseCF(viewRef)

	var got []dropItem
	d := newFileDropper(func(items []dropItem) {
		got = append(got, items...)
	})
	defer d.close()

	if !d.viewEvent(nil, app.AppKitViewEvent{View: uintptr(viewRef)}) {
		t.Fatal("viewEvent(AppKitViewEvent) = false, want true")
	}

	if op := C.gamgeeTestDragTextOnly(viewRef); op != 0 {
		t.Fatalf("draggingEntered for plain text = %d, want 0 (NSDragOperationNone)", op)
	}

	p1 := "/tmp/gamgee alpha.txt"
	p2 := "/tmp/café.txt"
	c1 := C.CString(p1)
	defer C.free(unsafe.Pointer(c1))
	c2 := C.CString(p2)
	defer C.free(unsafe.Pointer(c2))
	if ok := C.gamgeeTestDragFiles(viewRef, c1, c2); ok == 0 {
		t.Fatal("file drag failed draggingEntered/prepareForDragOperation/performDragOperation")
	}

	want := []dropItem{{path: p1}, {path: p2}}
	if !slices.Equal(got, want) {
		t.Fatalf("dropped items = %#v, want %#v", got, want)
	}

	d.viewEvent(nil, app.AppKitViewEvent{})
	darwinDropMu.Lock()
	_, stillPresent := darwinDropMap[uintptr(viewRef)]
	darwinDropMu.Unlock()
	if stillPresent {
		t.Error("view remained in darwinDropMap after invalid AppKitViewEvent")
	}
}
