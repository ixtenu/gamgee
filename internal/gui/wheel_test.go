//go:build !nogui

package gui

import (
	"testing"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/unit"
	"golang.org/x/image/math/fixed"
)

// TestWheelLines checks that a notch of the wheel scrolls the same number of
// lines on X11 and on Wayland compositors of either habit, the same up as down,
// and that a touch pad scrolls by distance.
func TestWheelLines(t *testing.T) {
	shaper := NewShaper(false, gofont.Collection())
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))
	h := float32(f.LineHeight())

	tests := []struct {
		name     string
		x11      bool
		darwin   bool
		windows  bool
		discrete bool
		lines    int       // the WheelLines option
		events   []float32 // what Gio reports
		want     []int     // lines scrolled at each
	}{
		{
			name: "X11 notches",
			x11:  true,
			// Down and up for each notch, ten units apiece.
			events: []float32{10, 10, 10, 10, -10, -10, -10, -10},
			want:   []int{1, 2, 1, 2, -1, -2, -1, -2},
		},
		{
			name:   "Wayland, 100 to the notch",
			events: []float32{100, 100, -100, 200, -300},
			want:   []int{3, 3, -3, 6, -9},
		},
		{
			name:   "Wayland, 150 to the notch",
			events: []float32{150, -150, 300, -450},
			want:   []int{3, -3, 6, -9},
		},
		{
			name: "Wayland, two notches at once seen first",
			// Taken for one notch until a single one shows
			// otherwise.
			events: []float32{200, 100, 200},
			want:   []int{3, 3, 6},
		},
		{
			name:   "one line a notch",
			lines:  1,
			events: []float32{100, -100, -100},
			want:   []int{1, -1, -1},
		},
		{
			name:   "five lines a notch on X11",
			x11:    true,
			lines:  5,
			events: []float32{10, 10, -10, -10},
			want:   []int{2, 3, -2, -3},
		},
		{
			name:     "macOS discrete wheel",
			darwin:   true,
			discrete: true,
			events:   []float32{1, 3.5, 10, -3.5, -20},
			want:     []int{3, 3, 3, -3, -3},
		},
		{
			name:     "macOS discrete wheel, five lines a notch",
			darwin:   true,
			discrete: true,
			lines:    5,
			events:   []float32{3, -10},
			want:     []int{5, -5},
		},
		{
			name:   "macOS trackpad ignores Wayland 100-unit heuristic",
			darwin: true,
			events: []float32{100},
			want:   []int{int(100 / h)},
		},
		{
			name:    "Windows 120-unit notches",
			windows: true,
			events:  []float32{120, 120, -120, 240, -360},
			want:    []int{3, 3, -3, 6, -9},
		},
		{
			name:    "Windows high-resolution fractional wheel",
			windows: true,
			lines:   3,
			events:  []float32{40, 40, 40, -60, -60},
			want:    []int{1, 1, 1, -1, -2},
		},
		{
			name: "touch pad",
			// A third of a line, twice, then the rest of it; then
			// back.
			events: []float32{h / 3, h / 3, h/3 + 0.5, -h - 0.5, 2.5 * h},
			want:   []int{0, 0, 1, -1, 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := &ui{font: f, x11: tt.x11, darwin: tt.darwin, windows: tt.windows}
			u.o.WheelLines = tt.lines
			for i, dy := range tt.events {
				got := u.wheelLines(dy, tt.discrete)
				if got != tt.want[i] {
					t.Errorf("event %d (%v): scrolled %d lines, want %d", i, dy, got, tt.want[i])
				}
			}
		})
	}
}

// TestWheelNotches checks that discrete wheel chords (such as C-scrollwheel
// zoom) emit one step per physical notch on X11, Wayland, and macOS regardless
// of WheelLines, and step smoothly on a touch pad at both 1x and 2x DPI.
func TestWheelNotches(t *testing.T) {
	tests := []struct {
		name     string
		x11      bool
		darwin   bool
		windows  bool
		discrete bool
		scale    float32
		events   []float32
		want     []int
	}{
		{
			name:   "X11 notches",
			x11:    true,
			events: []float32{-10, -10, -10, -10, 10, 10},
			want:   []int{0, -1, 0, -1, 0, 1},
		},
		{
			name:   "Wayland 100 per notch",
			events: []float32{-100, -100, 100, -200},
			want:   []int{-1, -1, 1, -2},
		},
		{
			name:   "Wayland 150 per notch",
			events: []float32{-150, 150, -300},
			want:   []int{-1, 1, -2},
		},
		{
			name:     "macOS discrete wheel",
			darwin:   true,
			discrete: true,
			events:   []float32{-3, -10, 3, 20},
			want:     []int{-1, -1, 1, 1},
		},
		{
			name:    "Windows 120 per notch",
			windows: true,
			events:  []float32{-120, 120, -240, 60, 60},
			want:    []int{-1, 1, -2, 0, 1},
		},
		{
			name:   "touch pad 1x",
			scale:  1,
			events: []float32{-20, -20, -20, 48, 48},
			want:   []int{0, 0, -1, 0, 1},
		},
		{
			name:   "touch pad 2x",
			scale:  2,
			events: []float32{-48, -48, 96},
			want:   []int{0, -1, 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := &ui{x11: tt.x11, darwin: tt.darwin, windows: tt.windows}
			u.o.WheelLines = 7 // must not affect discrete notch count
			if tt.scale > 0 {
				u.metric = unit.Metric{PxPerDp: tt.scale, PxPerSp: tt.scale}
			}
			for i, dy := range tt.events {
				got := u.wheelNotches(dy, tt.discrete)
				if got != tt.want[i] {
					t.Errorf("event %d (%v): %d notches, want %d", i, dy, got, tt.want[i])
				}
			}
		})
	}
}
