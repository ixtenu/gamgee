package term

import "testing"

func TestPixelMetrics(t *testing.T) {
	one := PixelMetrics(1)
	if one.Margin != 4 || one.Border != 1 || one.ScrollWidth != 12 || one.MenuBorder != 2 {
		t.Errorf("at 1: %+v, want samterm's sizes", one)
	}
	if got := PixelMetrics(0.75); got != one {
		t.Errorf("at 0.75: %+v, want the sizes at 1, %+v", got, one)
	}
	two := Metrics{
		Margin: 8, Border: 2, ScrollWidth: 24, Gap: 8, MinThumb: 4,
		MinWidth: 200, MinHeight: 80, Click: 10,
		MenuMargin: 8, MenuBorder: 4, MenuSpacing: 4, MenuScrollWidth: 28, MenuGap: 8,
	}
	if got := PixelMetrics(2); got != two {
		t.Errorf("at 2: %+v, want %+v", got, two)
	}
	// Each size is rounded on its own, not the scale: 12 × 1.35 is 16.2
	// and 2 × 1.35 is 2.7, where rounding the scale to 1 would give 12 and 2.
	want := Metrics{
		Margin: 5, Border: 1, ScrollWidth: 16, Gap: 5, MinThumb: 3,
		MinWidth: 135, MinHeight: 54, Click: 7,
		MenuMargin: 5, MenuBorder: 3, MenuSpacing: 3, MenuScrollWidth: 19, MenuGap: 5,
	}
	if got := PixelMetrics(1.35); got != want {
		t.Errorf("at 1.35: %+v, want %+v", got, want)
	}
}
