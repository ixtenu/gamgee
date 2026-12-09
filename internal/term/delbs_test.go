package term

import "testing"

func TestDelBS(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		hole   int // if > 0, replace [0, hole) with an unloaded hole
		a      int
		tab    int
		expand bool
		want   int
	}{
		{name: "noexpand", text: "    foo", a: 4, tab: 4, expand: false, want: 3},
		{name: "tab1", text: "    foo", a: 4, tab: 1, expand: true, want: 3},
		{name: "start_of_file", text: "", a: 0, tab: 4, expand: true, want: 0},
		{name: "after_newline", text: "    \n    foo", a: 5, tab: 4, expand: true, want: 4},
		{name: "aligned_4", text: "    foo", a: 4, tab: 4, expand: true, want: 0},
		{name: "aligned_8", text: "        foo", a: 8, tab: 4, expand: true, want: 4},
		{name: "aligned_mid", text: "        foo", a: 4, tab: 4, expand: true, want: 0},
		{name: "misaligned_1", text: "   foo", a: 1, tab: 4, expand: true, want: 0},
		{name: "misaligned_2", text: "   foo", a: 2, tab: 4, expand: true, want: 0},
		{name: "misaligned_3", text: "   foo", a: 3, tab: 4, expand: true, want: 0},
		{name: "misaligned_5", text: "       foo", a: 5, tab: 4, expand: true, want: 4},
		{name: "misaligned_6", text: "       foo", a: 6, tab: 4, expand: true, want: 4},
		{name: "misaligned_7", text: "       foo", a: 7, tab: 4, expand: true, want: 4},
		{name: "misaligned_mid_5", text: "        foo", a: 5, tab: 4, expand: true, want: 4},
		{name: "misaligned_mid_6", text: "        foo", a: 6, tab: 4, expand: true, want: 4},
		{name: "accidental_col0", text: "     foo", a: 1, tab: 4, expand: true, want: 0},
		{name: "second_line_aligned", text: "abc\n        foo", a: 12, tab: 4, expand: true, want: 8},
		{name: "second_line_misaligned", text: "abc\n      foo", a: 10, tab: 4, expand: true, want: 8},
		{name: "tab3_aligned", text: "      foo", a: 6, tab: 3, expand: true, want: 3},
		{name: "tab3_misaligned", text: "     foo", a: 5, tab: 3, expand: true, want: 3},
		{name: "tab_then_4spaces", text: "\t    foo", a: 5, tab: 4, expand: true, want: 1},
		{name: "tab_then_2spaces", text: "\t  foo", a: 3, tab: 4, expand: true, want: 1},
		{name: "tab_then_5spaces", text: "\t     foo", a: 6, tab: 4, expand: true, want: 5},
		{name: "spaces_tab_4spaces", text: "  \t    foo", a: 7, tab: 4, expand: true, want: 3},
		{name: "spaces_tab_2spaces", text: "  \t  foo", a: 5, tab: 4, expand: true, want: 3},
		{name: "after_tab", text: "\tfoo", a: 1, tab: 4, expand: true, want: 0},
		{name: "after_spaces_and_tab", text: "    \tfoo", a: 5, tab: 4, expand: true, want: 4},
		{name: "after_text_at_stop", text: "ab  foo", a: 4, tab: 4, expand: true, want: 3},
		{name: "after_indented_text", text: "    a   foo", a: 8, tab: 4, expand: true, want: 7},
		{name: "prose_double_space", text: "hi.  there", a: 5, tab: 5, expand: true, want: 4},
		{name: "non_ascii_follows", text: "    é", a: 4, tab: 4, expand: true, want: 0},
		{name: "combining_mark_follows", text: "    \u0301", a: 4, tab: 4, expand: true, want: 3},
		{name: "blank_spaces_line", text: "        ", a: 8, tab: 4, expand: true, want: 4},
		{name: "hole_before_indent", text: "xxxx    foo", hole: 4, a: 8, tab: 4, expand: true, want: 7},
		{name: "hole_before_newline", text: "xxx\n    foo", hole: 3, a: 8, tab: 4, expand: true, want: 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tm := &Term{}
			tx := &Text{tab: tc.tab, expand: tc.expand}
			tx.rasp.init()
			runes := []rune(tc.text)
			if len(runes) > 0 {
				tx.rasp.resize(0, 0, len(runes))
				if tc.hole > 0 {
					tx.rasp.data(tc.hole, len(runes), runes[tc.hole:])
				} else {
					tx.rasp.data(0, len(runes), runes)
				}
			}
			if got := tm.delbs(tx, tc.a); got != tc.want {
				t.Errorf("delbs(%q, a=%d, tab=%d, expand=%v, hole=%d) = %d, want %d",
					tc.text, tc.a, tc.tab, tc.expand, tc.hole, got, tc.want)
			}
		})
	}
}
