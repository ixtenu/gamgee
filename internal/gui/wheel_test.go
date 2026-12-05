//go:build !nogui

package gui

import (
	"testing"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/text"
	"golang.org/x/image/math/fixed"
)

// TestWheelLines checks that a notch of the wheel scrolls the same number of
// lines on X11 and on Wayland compositors of either habit, the same up as down,
// and that a touch pad scrolls by distance.
func TestWheelLines(t *testing.T) {
	shaper := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection()))
	f := NewFont(shaper, font.Font{Typeface: "Go Mono"}, fixed.I(16))
	h := float32(f.LineHeight())

	tests := []struct {
		name   string
		x11    bool
		lines  int       // the WheelLines option
		events []float32 // what Gio reports
		want   []int     // lines scrolled at each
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
			name: "touch pad",
			// A third of a line, twice, then the rest of it; then
			// back.
			events: []float32{h / 3, h / 3, h/3 + 0.5, -h - 0.5, 2.5 * h},
			want:   []int{0, 0, 1, -1, 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := &ui{font: f, x11: tt.x11}
			u.o.WheelLines = tt.lines
			for i, dy := range tt.events {
				got := u.wheelLines(dy)
				if got != tt.want[i] {
					t.Errorf("event %d (%v): scrolled %d lines, want %d", i, dy, got, tt.want[i])
				}
			}
		})
	}
}
