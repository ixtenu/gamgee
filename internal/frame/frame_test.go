package frame

import (
	"image"
	"strings"
	"testing"
)

// cell measures text on a character grid: every rune is one column wide and
// every line one row high.
type cell struct{}

func (cell) Advance(rune) int { return 1 }
func (cell) LineHeight() int  { return 1 }

// newFrame returns a frame of the given size on a character grid, at an
// offset so that mistakes in the origin show up.
func newFrame(cols, rows, tab int) *Frame {
	f := new(Frame)
	f.Init(image.Rect(3, 2, 3+cols, 2+rows), cell{}, tab)
	return f
}

// dump draws the frame with one text row per line, tabs shown as '>' followed
// by '.' and newlines as '$'.
func dump(f *Frame) string {
	var b strings.Builder
	for i := range f.Lines() {
		l := f.Line(i)
		col := f.R.Min.X
		for j, r := range l.Runes {
			for ; col < l.X[j]; col++ {
				b.WriteByte('?') // a gap the layout should not leave
			}
			switch r {
			case '\n':
				b.WriteByte('$')
			case '\t':
				b.WriteByte('>')
				b.WriteString(strings.Repeat(".", l.W[j]-1))
			default:
				b.WriteRune(r)
			}
			col += l.W[j]
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestLayout(t *testing.T) {
	tests := []struct {
		name            string
		cols, rows, tab int
		text            string
		want            string
		nchars, nlines  int
		full            bool
		endX, endY      int // relative to the frame's corner
	}{
		{name: "empty", cols: 10, rows: 3, tab: 8, text: "", want: "", nchars: 0, nlines: 0},
		{name: "one line", cols: 10, rows: 3, tab: 8, text: "hello", want: "hello\n", nchars: 5, nlines: 1, endX: 5},
		{name: "newline", cols: 10, rows: 3, tab: 8, text: "a\nb", want: "a$\nb\n", nchars: 3, nlines: 2, endX: 1, endY: 1},
		{name: "trailing newline", cols: 10, rows: 3, tab: 8, text: "a\n", want: "a$\n", nchars: 2, nlines: 1, endY: 1},
		{name: "wrap", cols: 4, rows: 3, tab: 8, text: "abcdefgh", want: "abcd\nefgh\n", nchars: 8, nlines: 2, endX: 4, endY: 1},
		{name: "wrap then newline", cols: 4, rows: 3, tab: 8, text: "abcd\nef", want: "abcd$\nef\n", nchars: 7, nlines: 2, endX: 2, endY: 1},
		{name: "exactly full", cols: 4, rows: 2, tab: 8, text: "abcdefgh", want: "abcd\nefgh\n", nchars: 8, nlines: 2, endX: 4, endY: 1},
		{name: "overflow", cols: 4, rows: 2, tab: 8, text: "abcdefghi", want: "abcd\nefgh\n", nchars: 8, nlines: 2, full: true, endX: 0, endY: 2},
		{name: "full by newline", cols: 4, rows: 2, tab: 8, text: "a\nb\nc", want: "a$\nb$\n", nchars: 4, nlines: 2, full: true, endY: 2},
		{name: "tab", cols: 20, rows: 2, tab: 8, text: "a\tb", want: "a>......b\n", nchars: 3, nlines: 1, endX: 9},
		{name: "tab at stop", cols: 20, rows: 2, tab: 4, text: "abcd\tb", want: "abcd>...b\n", nchars: 6, nlines: 1, endX: 9},
		{name: "tab squeezed at edge", cols: 10, rows: 2, tab: 8, text: "123456789\tb", want: "123456789>\nb\n", nchars: 11, nlines: 2, endX: 1, endY: 1},
		{name: "tab wraps when no room", cols: 4, rows: 2, tab: 8, text: "abcd\tb", want: "abcd\n>b\n", nchars: 6, nlines: 2, endX: 2, endY: 1},
		{name: "tab past edge takes a space", cols: 6, rows: 2, tab: 8, text: "ab\tc", want: "ab>c\n", nchars: 4, nlines: 1, endX: 4},
		{name: "zero rows", cols: 4, rows: 0, tab: 8, text: "abc", want: "", nchars: 0, nlines: 0, full: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFrame(tt.cols, tt.rows, tt.tab)
			f.text = []rune(tt.text) // bypass Insert's guard for the zero-row case
			f.layout()
			if got := dump(f); got != tt.want {
				t.Errorf("layout:\n%swant:\n%s", got, tt.want)
			}
			if f.NumChars != tt.nchars || f.NumLines != tt.nlines || f.LastLineFull != tt.full {
				t.Errorf("NumChars, NumLines, LastLineFull = %d, %d, %v; want %d, %d, %v",
					f.NumChars, f.NumLines, f.LastLineFull, tt.nchars, tt.nlines, tt.full)
			}
			if end := f.PointOf(f.NumChars).Sub(f.R.Min); end != image.Pt(tt.endX, tt.endY) {
				t.Errorf("end point = %v, want %v", end, image.Pt(tt.endX, tt.endY))
			}
		})
	}
}

func TestInsertDelete(t *testing.T) {
	f := newFrame(6, 3, 8)
	f.Insert([]rune("hello\nworld"), 0)
	f.Insert([]rune("XY"), 5)
	if got, want := dump(f), "helloX\nY$\nworld\n"; got != want {
		t.Fatalf("after insert:\n%swant:\n%s", got, want)
	}
	// Inserting a line pushes "world" out of the frame.
	f.Insert([]rune("\n1\n2"), 0)
	if got, want := dump(f), "$\n1$\n2hello\n"; got != want {
		t.Fatalf("after second insert:\n%swant:\n%s", got, want)
	}
	if !f.LastLineFull || f.NumChars != 9 {
		t.Fatalf("NumChars, LastLineFull = %d, %v; want 9, true", f.NumChars, f.LastLineFull)
	}
	// An insertion past the end is ignored, as is one in a full frame.
	f.Insert([]rune("zz"), 20)
	f.Insert([]rune("zz"), f.NumChars)
	if f.NumChars != 9 {
		t.Fatalf("NumChars = %d after ignored inserts, want 9", f.NumChars)
	}
	f.Delete(0, 3)
	if got, want := dump(f), "2hello\n"; got != want {
		t.Fatalf("after delete:\n%swant:\n%s", got, want)
	}
	if f.LastLineFull {
		t.Fatal("LastLineFull after delete")
	}
	f.Delete(4, 100)
	if got, want := dump(f), "2hel\n"; got != want {
		t.Fatalf("after delete to end:\n%swant:\n%s", got, want)
	}
}

func TestSelectionFollowsEdits(t *testing.T) {
	tests := []struct {
		name           string
		p0, p1         int
		edit           func(*Frame)
		wantP0, wantP1 int
	}{
		{"insert before", 3, 5, func(f *Frame) { f.Insert([]rune("xx"), 1) }, 5, 7},
		{"insert at start of selection", 3, 5, func(f *Frame) { f.Insert([]rune("xx"), 3) }, 5, 7},
		{"insert inside", 3, 5, func(f *Frame) { f.Insert([]rune("xx"), 4) }, 3, 7},
		{"insert after", 3, 5, func(f *Frame) { f.Insert([]rune("xx"), 6) }, 3, 5},
		{"delete before", 3, 5, func(f *Frame) { f.Delete(0, 2) }, 1, 3},
		{"delete across start", 3, 5, func(f *Frame) { f.Delete(2, 4) }, 2, 3},
		{"delete all of it", 3, 5, func(f *Frame) { f.Delete(2, 6) }, 2, 2},
		{"delete after", 3, 5, func(f *Frame) { f.Delete(6, 8) }, 3, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFrame(20, 3, 8)
			f.Insert([]rune("0123456789"), 0)
			f.P0, f.P1 = tt.p0, tt.p1
			tt.edit(f)
			if f.P0 != tt.wantP0 || f.P1 != tt.wantP1 {
				t.Errorf("selection = %d,%d; want %d,%d", f.P0, f.P1, tt.wantP0, tt.wantP1)
			}
		})
	}
}

func TestPointsAndChars(t *testing.T) {
	f := newFrame(6, 4, 4)
	f.Insert([]rune("ab\tc\nwrapped!\n"), 0)
	// ab>.c$
	// wrappe
	// d!$
	if got, want := dump(f), "ab>.c$\nwrappe\nd!$\n"; got != want {
		t.Fatalf("layout:\n%swant:\n%s", got, want)
	}
	// Every offset maps to a point that maps back to it.
	for p := range f.NumChars {
		pt := f.PointOf(p)
		if got := f.CharOf(pt); got != p {
			t.Errorf("CharOf(PointOf(%d) = %v) = %d", p, pt, got)
		}
	}
	at := func(col, row int) image.Point { return f.R.Min.Add(image.Pt(col, row)) }
	tests := []struct {
		name string
		pt   image.Point
		want int
	}{
		{"second column of a tab", at(3, 0), 2},
		{"right of a line", at(5, 0), 4},
		{"far right of a line", at(40, 0), 4},
		{"left of the frame", at(-2, 1), 5},
		{"right of a wrapped line", at(9, 1), 11},
		{"right of the last line", at(4, 2), 13},
		{"empty line after the text", at(0, 3), 14},
		{"below the text", at(2, 9), 14},
		{"above the frame", at(2, -1), 0},
	}
	for _, tt := range tests {
		if got := f.CharOf(tt.pt); got != tt.want {
			t.Errorf("%s: CharOf(%v) = %d, want %d", tt.name, tt.pt, got, tt.want)
		}
	}
	if got, want := f.PointOf(f.NumChars), at(0, 3); got != want {
		t.Errorf("PointOf(NumChars) = %v, want %v", got, want)
	}
	if got := f.LineStart(2); got != 11 {
		t.Errorf("LineStart(2) = %d, want 11", got)
	}
	if got := f.LineStart(7); got != f.NumChars {
		t.Errorf("LineStart(7) = %d, want %d", got, f.NumChars)
	}
}

func TestSetTab(t *testing.T) {
	f := newFrame(20, 2, 8)
	f.Insert([]rune("a\tb\tc"), 0)
	if got, want := dump(f), "a>......b>......c\n"; got != want {
		t.Fatalf("layout:\n%swant:\n%s", got, want)
	}
	f.SetTab(2)
	if got, want := dump(f), "a>b>c\n"; got != want {
		t.Fatalf("after SetTab(2):\n%swant:\n%s", got, want)
	}
}

// wide measures runes two columns wide, to exercise a rune that cannot fit.
type wide struct{}

func (wide) Advance(rune) int { return 2 }
func (wide) LineHeight() int  { return 1 }

func TestRuneWiderThanFrame(t *testing.T) {
	f := new(Frame)
	f.Init(image.Rect(0, 0, 1, 3), wide{}, 8)
	f.Insert([]rune("abcd"), 0)
	// Each rune takes a line of its own rather than looping forever.
	if f.NumChars != 3 || !f.LastLineFull {
		t.Errorf("NumChars, LastLineFull = %d, %v; want 3, true", f.NumChars, f.LastLineFull)
	}
}
