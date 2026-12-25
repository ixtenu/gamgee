//go:build !nogui && darwin

package gui

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit

#import <AppKit/AppKit.h>
#import <objc/runtime.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

extern void gamgeeOnDropFiles(uintptr_t viewPtr, char *buf, size_t len);

static BOOL gamgeePasteboardHasFileURLs(NSPasteboard *pb) {
	if (pb == nil) {
		return NO;
	}
	NSDictionary *opts = @{ NSPasteboardURLReadingFileURLsOnlyKey: @YES };
	return [pb canReadObjectForClasses:@[[NSURL class]] options:opts];
}

static NSDragOperation gamgeeDraggingOperation(id self, SEL _cmd, id<NSDraggingInfo> sender) {
	(void)self;
	(void)_cmd;
	@autoreleasepool {
		if (!gamgeePasteboardHasFileURLs([sender draggingPasteboard])) {
			return NSDragOperationNone;
		}
		NSDragOperation mask = [sender draggingSourceOperationMask];
		if (mask & NSDragOperationCopy) {
			return NSDragOperationCopy;
		}
		if (mask & NSDragOperationGeneric) {
			return NSDragOperationGeneric;
		}
		return NSDragOperationCopy;
	}
}

static BOOL gamgeePrepareForDragOperation(id self, SEL _cmd, id<NSDraggingInfo> sender) {
	(void)self;
	(void)_cmd;
	@autoreleasepool {
		return gamgeePasteboardHasFileURLs([sender draggingPasteboard]);
	}
}

static BOOL gamgeePerformDragOperation(id self, SEL _cmd, id<NSDraggingInfo> sender) {
	(void)_cmd;
	@autoreleasepool {
		NSPasteboard *pb = [sender draggingPasteboard];
		if (pb == nil) {
			return NO;
		}
		NSDictionary *opts = @{ NSPasteboardURLReadingFileURLsOnlyKey: @YES };
		NSArray<NSURL *> *urls = [pb readObjectsForClasses:@[[NSURL class]] options:opts];
		if (urls == nil || urls.count == 0) {
			return NO;
		}
		NSMutableData *buf = [NSMutableData data];
		for (NSURL *url in urls) {
			if (!url.isFileURL) {
				continue;
			}
			// filePathURL resolves macOS /.file/id=... file-reference URLs
			// that Finder sometimes places on the dragging pasteboard.
			NSURL *fp = url.filePathURL;
			NSString *path = (fp != nil) ? fp.path : url.path;
			if (path == nil || path.length == 0) {
				continue;
			}
			const char *utf8 = path.UTF8String;
			if (utf8 == NULL) {
				continue;
			}
			[buf appendBytes:utf8 length:strlen(utf8) + 1];
		}
		if (buf.length == 0) {
			return NO;
		}
		gamgeeOnDropFiles((uintptr_t)(__bridge void *)self, (char *)buf.bytes, (size_t)buf.length);
		return YES;
	}
}

static void gamgeeAttachDropView(CFTypeRef viewRef) {
	@autoreleasepool {
		NSView *view = (__bridge NSView *)viewRef;
		if (view == nil) {
			return;
		}
		Class cls = object_getClass(view);
		char opTypes[32];
		char boolTypes[32];
		snprintf(opTypes, sizeof(opTypes), "%s@:@", @encode(NSDragOperation));
		snprintf(boolTypes, sizeof(boolTypes), "%s@:@", @encode(BOOL));
		class_addMethod(cls, @selector(draggingEntered:), (IMP)gamgeeDraggingOperation, opTypes);
		class_addMethod(cls, @selector(draggingUpdated:), (IMP)gamgeeDraggingOperation, opTypes);
		class_addMethod(cls, @selector(prepareForDragOperation:), (IMP)gamgeePrepareForDragOperation, boolTypes);
		class_addMethod(cls, @selector(performDragOperation:), (IMP)gamgeePerformDragOperation, boolTypes);
		[view registerForDraggedTypes:@[NSPasteboardTypeFileURL]];
	}
}
*/
import "C"

import (
	"bytes"
	"sync"

	"gioui.org/app"
	"gioui.org/io/event"
)

var (
	darwinDropMu  sync.Mutex
	darwinDropMap = map[uintptr]*fileDropper{}
)

// fileDropper registers Gio's AppKit view for NSPasteboardTypeFileURL drags and
// installs NSDraggingDestination methods on GioView so files dragged from
// Finder open in Gamgee.
type fileDropper struct {
	onDrop func([]dropItem)

	mu   sync.Mutex
	view uintptr
}

func newFileDropper(onDrop func([]dropItem)) *fileDropper {
	return &fileDropper{onDrop: onDrop}
}

func (d *fileDropper) viewEvent(w *app.Window, e event.Event) bool {
	if d == nil {
		return false
	}
	av, ok := e.(app.AppKitViewEvent)
	if !ok {
		return false
	}
	if !av.Valid() {
		d.close()
		return true
	}
	d.close()
	d.mu.Lock()
	d.view = av.View
	d.mu.Unlock()
	darwinDropMu.Lock()
	darwinDropMap[av.View] = d
	darwinDropMu.Unlock()

	apply := func() {
		C.gamgeeAttachDropView(C.CFTypeRef(av.View))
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
	view := d.view
	d.view = 0
	d.mu.Unlock()
	if view == 0 {
		return
	}
	darwinDropMu.Lock()
	if darwinDropMap[view] == d {
		delete(darwinDropMap, view)
	}
	darwinDropMu.Unlock()
}

func dispatchDarwinDrop(viewPtr uintptr, raw []byte) {
	darwinDropMu.Lock()
	d := darwinDropMap[viewPtr]
	darwinDropMu.Unlock()
	if d == nil || d.onDrop == nil {
		return
	}
	var items []dropItem
	for part := range bytes.SplitSeq(raw, []byte{0}) {
		if len(part) == 0 {
			continue
		}
		items = append(items, dropItem{path: string(part)})
	}
	if len(items) > 0 {
		d.onDrop(items)
	}
}
