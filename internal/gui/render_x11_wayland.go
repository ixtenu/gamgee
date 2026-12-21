//go:build !nogui && ((linux && !android) || freebsd) && !nox11 && !noopengl && !nowayland

package gui

/*
#cgo linux pkg-config: wayland-client
#cgo freebsd CFLAGS: -I/usr/local/include
#cgo freebsd LDFLAGS: -L/usr/local/lib -lwayland-client

#include <wayland-client.h>

static int gamgeeWaylandAvailable(void) {
	struct wl_display *dpy = wl_display_connect(NULL);
	if (dpy == NULL) {
		return 0;
	}
	wl_display_disconnect(dpy);
	return 1;
}
*/
import "C"

import "os"

func waylandAvailable() bool {
	// Do not consume an inherited WAYLAND_SOCKET file descriptor; if one is
	// set, Gio's Wayland driver will try it first.
	if os.Getenv("WAYLAND_SOCKET") != "" {
		return true
	}
	return C.gamgeeWaylandAvailable() != 0
}
