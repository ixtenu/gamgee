package term

import "testing"

func makeTestRasp(text string, holeStart, holeEnd int) *Rasp {
	var r Rasp
	r.init()
	runes := []rune(text)
	if len(runes) == 0 {
		return &r
	}
	r.resize(0, 0, len(runes))
	if holeStart < holeEnd {
		if holeStart > 0 {
			r.data(0, holeStart, runes[:holeStart])
		}
		if holeEnd < len(runes) {
			r.data(holeEnd, len(runes), runes[holeEnd:])
		}
	} else {
		r.data(0, len(runes), runes)
	}
	return &r
}

func TestWordLeft(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		holeStart int
		holeEnd   int
		p         int
		want      int
		wantHole  bool
	}{
		{name: "empty", text: "", p: 0, want: 0},
		{name: "bof", text: "hello world", p: 0, want: 0},
		{name: "end_of_word", text: "hello world", p: 11, want: 6},
		{name: "mid_word", text: "hello world", p: 8, want: 6},
		{name: "start_of_second_word", text: "hello world", p: 6, want: 0},
		{name: "leading_spaces_only", text: "   hello", p: 3, want: 0},
		{name: "punctuation_and_underscore", text: "foo_bar(baz-1)", p: 14, want: 12},
		{name: "across_dash", text: "foo_bar(baz-1)", p: 12, want: 8},
		{name: "across_paren", text: "foo_bar(baz-1)", p: 8, want: 0},
		{name: "crosses_newline", text: "foo\nbar", p: 4, want: 0},
		{name: "crosses_blank_lines", text: "foo\n\n  bar", p: 7, want: 0},
		{name: "decomposed_accent", text: "cafe\u0301 bar", p: 6, want: 0},
		{name: "space_with_combining_mark", text: "foo \u0301bar", p: 5, want: 0},
		{name: "mid_combining_cluster_word", text: "e\u0301x", p: 1, want: 0},
		{name: "mid_combining_cluster_space", text: "foo \u0301bar", p: 4, want: 0},
		{name: "emoji_word", text: "a👨‍👩‍👧‍👦b c", p: 10, want: 0},
		{name: "hole_at_cursor", text: "foo\nbar", holeStart: 0, holeEnd: 4, p: 4, want: 4, wantHole: true},
		{name: "hole_after_spaces_only", text: "foo\n   bar", holeStart: 0, holeEnd: 4, p: 7, want: 4, wantHole: true},
		{name: "hole_at_word_start", text: "foo\nbar", holeStart: 0, holeEnd: 4, p: 7, want: 4, wantHole: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tm := &Term{}
			r := makeTestRasp(tc.text, tc.holeStart, tc.holeEnd)
			got, hitHole := tm.wordleft(r, tc.p)
			if got != tc.want || hitHole != tc.wantHole {
				t.Errorf("wordleft(%q, p=%d, hole=[%d,%d)) = (%d, %v), want (%d, %v)",
					tc.text, tc.p, tc.holeStart, tc.holeEnd, got, hitHole, tc.want, tc.wantHole)
			}
		})
	}
}

func TestWordRight(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		holeStart int
		holeEnd   int
		p         int
		want      int
	}{
		{name: "empty", text: "", p: 0, want: 0},
		{name: "eof", text: "hello world", p: 11, want: 11},
		{name: "start_of_word", text: "hello world", p: 0, want: 5},
		{name: "mid_word", text: "hello world", p: 2, want: 5},
		{name: "before_space_and_word", text: "hello world", p: 5, want: 11},
		{name: "trailing_spaces_only", text: "hello   ", p: 5, want: 8},
		{name: "punctuation_and_underscore", text: "foo_bar(baz-1)", p: 0, want: 7},
		{name: "across_paren", text: "foo_bar(baz-1)", p: 7, want: 11},
		{name: "across_dash", text: "foo_bar(baz-1)", p: 11, want: 13},
		{name: "trailing_paren", text: "foo_bar(baz-1)", p: 13, want: 14},
		{name: "crosses_newline", text: "foo\nbar", p: 3, want: 7},
		{name: "crosses_blank_lines", text: "foo\n\n  bar", p: 3, want: 10},
		{name: "decomposed_accent", text: "cafe\u0301 bar", p: 0, want: 5},
		{name: "space_with_combining_mark", text: "foo \u0301bar", p: 3, want: 8},
		{name: "mid_combining_cluster_space", text: "foo \u0301bar", p: 4, want: 8},
		{name: "mid_combining_cluster_word", text: "e\u0301x y", p: 1, want: 3},
		{name: "emoji_word", text: "a👨‍👩‍👧‍👦b c", p: 0, want: 9},
		{name: "hole_at_cursor", text: "foo bar", holeStart: 4, holeEnd: 7, p: 4, want: 4},
		{name: "hole_mid_word", text: "foo bar", holeStart: 5, holeEnd: 7, p: 3, want: 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tm := &Term{}
			r := makeTestRasp(tc.text, tc.holeStart, tc.holeEnd)
			if got := tm.wordright(r, tc.p); got != tc.want {
				t.Errorf("wordright(%q, p=%d, hole=[%d,%d)) = %d, want %d",
					tc.text, tc.p, tc.holeStart, tc.holeEnd, got, tc.want)
			}
		})
	}
}

func TestDelWordFwd(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		holeStart int
		holeEnd   int
		p         int
		want      int
	}{
		{name: "empty", text: "", p: 0, want: 0},
		{name: "eof", text: "hello", p: 5, want: 5},
		{name: "start_of_word", text: "foo bar\n", p: 0, want: 3},
		{name: "mid_word", text: "foo_bar baz\n", p: 1, want: 7},
		{name: "space_then_word", text: "foo bar\n", p: 3, want: 7},
		{name: "punct_then_word", text: "foo(bar) baz\n", p: 3, want: 7},
		{name: "directly_on_newline", text: "foo\nbar\n", p: 3, want: 4},
		{name: "blank_line_newline", text: "\n\nfoo", p: 1, want: 2},
		{name: "spaces_before_newline", text: "foo   \nbar\n", p: 3, want: 6},
		{name: "punct_before_newline", text: "foo   ...   \nbar\n", p: 3, want: 12},
		{name: "punct_at_eof", text: "foo()", p: 3, want: 5},
		{name: "decomposed_accent", text: "cafe\u0301 bar", p: 0, want: 5},
		{name: "space_combining_then_word", text: "foo \u0301bar", p: 3, want: 8},
		{name: "space_combining_before_newline", text: "foo \u0301\nbar", p: 3, want: 5},
		{name: "mid_combining_space_then_word", text: "foo \u0301bar", p: 4, want: 8},
		{name: "emoji_word", text: "a👨‍👩‍👧‍👦b c", p: 0, want: 9},
		{name: "hole_at_cursor", text: "foo bar", holeStart: 4, holeEnd: 7, p: 4, want: 4},
		{name: "hole_mid_word", text: "foo bar", holeStart: 5, holeEnd: 7, p: 3, want: 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tm := &Term{}
			r := makeTestRasp(tc.text, tc.holeStart, tc.holeEnd)
			if got := tm.delwordfwd(r, tc.p); got != tc.want {
				t.Errorf("delwordfwd(%q, p=%d, hole=[%d,%d)) = %d, want %d",
					tc.text, tc.p, tc.holeStart, tc.holeEnd, got, tc.want)
			}
		})
	}
}
