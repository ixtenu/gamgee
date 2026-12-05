// Package desktop holds what puts Gamgee on a Linux desktop: its desktop
// entry, gamgee.desktop, and its icon, as gamgee.svg and a PNG of each size
// the desktop wants.  `make install` copies them into place; the window sets
// the icon itself on X11, where the window manager may not look for it
// anywhere else.
//
// The icon is a placeholder that mkicon.go draws.
package desktop

//go:generate go run mkicon.go

import (
	"bytes"
	"embed"
	"fmt"
	"image"
	"image/png"
	"slices"
)

// ID is the name that ties the window to the desktop entry: the entry's
// file name and StartupWMClass, the icon's name, the window's app_id on
// Wayland, and its WM_CLASS on X11.
const ID = "gamgee"

//go:embed gamgee-*.png
var pngs embed.FS

// Icons returns the icon at each size it is drawn at, smallest first, up
// to largest pixels square.
func Icons(largest int) []image.Image {
	files, err := pngs.ReadDir(".")
	if err != nil {
		panic(err)
	}
	var ms []image.Image
	for _, f := range files {
		b, err := pngs.ReadFile(f.Name())
		if err != nil {
			panic(err)
		}
		m, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			panic(fmt.Sprintf("desktop: %s: %v", f.Name(), err))
		}
		if m.Bounds().Dx() <= largest {
			ms = append(ms, m)
		}
	}
	slices.SortFunc(ms, func(a, b image.Image) int { return a.Bounds().Dx() - b.Bounds().Dx() })
	return ms
}
