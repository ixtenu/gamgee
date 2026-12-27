package lineedit

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func runSession(t *testing.T, cols int, inputs string, recordHistory ...bool) (lines []string, errs []error, output string) {
	t.Helper()
	var out bytes.Buffer
	ed := newStreamEditor(strings.NewReader(inputs), &out, cols)
	for i := 0; ; i++ {
		rec := true
		if i < len(recordHistory) {
			rec = recordHistory[i]
		}
		line, err := ed.ReadLine(rec)
		if errors.Is(err, io.EOF) {
			break
		}
		lines = append(lines, line)
		errs = append(errs, err)
		if err != nil && !errors.Is(err, ErrInterrupt) {
			t.Fatalf("unexpected error on line %d: %v", i, err)
		}
	}
	return lines, errs, out.String()
}

func TestBasicEditingAndMovement(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"plain", "1,3p\r", "1,3p"},
		{"newline", "1,3p\n", "1,3p"},
		{"empty", "\r", ""},
		{"left_insert", "ac\x1b[Db\r", "abc"},
		{"left_right", "abd\x1b[D\x1b[D\x1b[Cc\r", "abcd"},
		{"ctrl_b_f", "ac\x02b\x06d\r", "abcd"},
		{"home_end_csi", "bc\x1b[Ha\x1b[Fd\r", "abcd"},
		{"home_end_tilde", "bc\x1b[1~a\x1b[4~d\r", "abcd"},
		{"home_end_rxvt", "bc\x1b[7~a\x1b[8~d\r", "abcd"},
		{"home_end_ss3", "bc\x1bOHa\x1bOFd\r", "abcd"},
		{"ctrl_a_e", "bc\x01a\x05d\r", "abcd"},
		{"backspace_del", "abx\x7fc\r", "abc"},
		{"ctrl_h", "abx\x08c\r", "abc"},
		{"delete_key", "axbc\x1b[H\x1b[C\x1b[3~\r", "abc"},
		{"ctrl_d_delete", "axbc\x01\x06\x04\r", "abc"},
		{"ctrl_d_at_eol_noop", "abc\x04\r", "abc"},
		{"word_left_right_ctrl", "one two three\x1b[1;5D\x1b[1;5DX\x1b[1;5CY\r", "one XtwoY three"},
		{"word_left_right_alt", "one two three\x1bb\x1bbX\x1bfY\r", "one XtwoY three"},
		{"word_left_right_alt_arrows", "foo/bar/baz\x1b[1;3DX\x1b[1;3CY\r", "foo/bar/XbazY"},
		{"word_left_right_rxvt", "alpha beta\x1bOdX\x1bOcY\r", "alpha XbetaY"},
		{"tab_literal", "a\tb\r", "a\tb"},
		{"quoted_insert_ctrl_a", "a\x16\x01b\r", "a\x01b"},
		{"quoted_insert_ignores_nul_and_lf", "a\x16\x00b\x16\nc\r", "abc"},
		{"unknown_csi_ignored", "a\x1b[5~b\x1b[2~c\x1b[1;2Ad\r", "abcd"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lines, errs, _ := runSession(t, 80, tc.input)
			if len(lines) != 1 || errs[0] != nil || lines[0] != tc.want {
				t.Errorf("got (%q, %v), want (%q, nil)", lines, errs, tc.want)
			}
		})
	}
}

func TestKillAndYank(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		// Ctrl-K kills to EOL, Ctrl-Y yanks it back at BOL.
		{"ctrl_k_yank", "hello world\x1b[1;5D\x0b\x01\x19 \r", "world hello "},
		// Ctrl-U kills to BOL, Ctrl-Y yanks it at EOL.
		{"ctrl_u_yank", "hello world\x1b[1;5D\x15\x05 \x19\r", "world hello "},
		// Ctrl-W deletes whitespace-delimited word (keeps path intact as one word).
		{"ctrl_w_unix_word", "B src/foo/bar.go\x17baz.go\r", "B baz.go"},
		// Consecutive Ctrl-W prepends to kill buffer so Ctrl-Y restores both in order.
		{"ctrl_w_consecutive_yank", "one two three\x17\x17!\x19\r", "one !two three"},
		// Alt-Backspace deletes alphanumeric word (stops at '/').
		{"alt_bs_word", "B src/foo/bar\x1b\x7fbaz\r", "B src/foo/baz"},
		// CSI u Ctrl-Backspace deletes alphanumeric word.
		{"csi_u_ctrl_bs", "foo/bar\x1b[127;5ubaz\r", "foo/baz"},
		// xterm modifyOtherKeys Ctrl-Backspace.
		{"modify_other_keys_ctrl_bs", "foo/bar\x1b[27;5;127~baz\r", "foo/baz"},
		// Alt-D and Ctrl-Delete kill word forward, appending on consecutive kills.
		{"alt_d_consecutive_yank", "one two three\x01\x1bd\x1b[3;5~\x05 \x19\r", " three one two"},
		// Empty kill at EOL does not clobber existing kill buffer.
		{"noop_kill_preserves_buf", "abc def\x17\x0b\x19\r", "abc def"},
		// Non-kill between kills replaces kill buffer rather than appending.
		{"non_kill_breaks_streak", "a b c\x17\x02\x06\x17\x19\r", "a b "},
		// Opposite-direction consecutive kills accumulate in order.
		{"ctrl_k_then_ctrl_u", "abc def\x01\x1bf\x0b\x15\x19\r", "abc def"},
		{"ctrl_u_then_ctrl_k", "abc def\x01\x1bf\x15\x0b\x19\r", "abc def"},
		{"alt_d_then_ctrl_w", "one two three\x01\x1bf\x06\x1bd\x17\x19\r", "one two three"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lines, errs, _ := runSession(t, 80, tc.input)
			if len(lines) != 1 || errs[0] != nil || lines[0] != tc.want {
				t.Errorf("got (%q, %v), want (%q, nil)", lines, errs, tc.want)
			}
		})
	}
}

func TestTranspose(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"at_eol", "ab\x14\r", "ba"},
		{"in_middle", "abcd\x01\x06\x14\r", "bacd"},
		{"in_middle_advances", "abcd\x01\x06\x14X\r", "baXcd"},
		{"at_bol_noop", "ab\x01\x14\r", "ab"},
		{"single_char_noop", "a\x14\r", "a"},
		{"empty_noop", "\x14\r", ""},
		{"combining_cluster", "ae\u0301\x14\r", "e\u0301a"},
		{"emoji_clusters", "👍👎\x14\r", "👎👍"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lines, errs, _ := runSession(t, 80, tc.input)
			if len(lines) != 1 || errs[0] != nil || lines[0] != tc.want {
				t.Errorf("got (%q, %v), want (%q, nil)", lines, errs, tc.want)
			}
		})
	}
}

func TestGraphemeClustersAndWideChars(t *testing.T) {
	// Combining acute accent (e + U+0301), CJK, flag emoji, ZWJ family emoji.
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"backspace_combining", "cafe\u0301!\x7f\x7f\r", "caf"},
		{"left_delete_combining", "ae\u0301b\x1b[D\x1b[D\x1b[3~\r", "ab"},
		{"left_insert_cjk", "日本\x1b[D語\r", "日語本"},
		{"backspace_zwj_emoji", "a👨\u200d👩\u200d👧\u200d👦b\x1b[D\x7f\r", "ab"},
		{"delete_flag_emoji", "🇺🇸x\x01\x1b[3~\r", "x"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lines, errs, _ := runSession(t, 80, tc.input)
			if len(lines) != 1 || errs[0] != nil || lines[0] != tc.want {
				t.Errorf("got (%q, %v), want (%q, nil)", lines, errs, tc.want)
			}
		})
	}
	// Verify all cluster widths directly, including text-presentation
	// pictographic symbols (such as U+1F321 thermometer) that are 1 column
	// without VS16 and 2 columns with VS16.
	for _, tc := range []struct {
		cluster []rune
		want    int
	}{
		{[]rune{'a'}, 1},
		{[]rune{'\t'}, 8},
		{[]rune{'\x01'}, 2},
		{[]rune{'中'}, 2},
		{[]rune{'\U0001F321'}, 1},                         // thermometer (text default)
		{[]rune{'\U0001F321', '\uFE0F'}, 2},               // thermometer + VS16
		{[]rune{'\U0001F44D'}, 2},                         // thumbs up (emoji default)
		{[]rune{'\u2600'}, 1},                             // sun (text default)
		{[]rune{'\u2600', '\uFE0F'}, 2},                   // sun + VS16
		{[]rune{'\u2615'}, 2},                             // hot beverage (emoji default)
		{[]rune{'\U0001F1FA', '\U0001F1F8'}, 2},           // US flag
		{[]rune{'\U0001F468', '\u200D', '\U0001F4BB'}, 2}, // ZWJ emoji
		{[]rune{'e', '\u0301'}, 1},                        // combining acute
		{[]rune{'\u0301'}, 0},                             // standalone combining mark
	} {
		if got := clusterWidth(tc.cluster, 0); got != tc.want {
			t.Errorf("clusterWidth(%q) = %d, want %d", string(tc.cluster), got, tc.want)
		}
	}
}

func TestHistoryNavigation(t *testing.T) {
	// Submit 3 commands (with a consecutive duplicate and an empty line in
	// between), plus one non-history line (recordHistory=false), then test
	// Up/Down, Ctrl-P/N, draft preservation, non-mutating edits, and Alt-</>.
	input := strings.Join([]string{
		"1p\r",
		"\r",          // empty: skipped
		"1p\r",        // consecutive duplicate: skipped
		"2,5p\r",      // recorded
		"text line\r", // recordHistory=false: skipped
		"s/a/b/\r",    // recorded
		// Draft "dr", Up to "s/a/b/", edit to "s/a/c/", Up to "2,5p",
		// Down back to temporary edit "s/a/c/", Down back to draft "dr",
		// append "aft" and submit.
		"dr\x1b[A\x7f\x7fc/\x1b[A\x1b[B\x1b[Baft\r",
		// Verify stored "s/a/b/" was NOT mutated by earlier temporary edit:
		// Up -> "draft", Up -> "s/a/b/".
		"\x10\x10\r",
		// Alt-< jumps to oldest ("1p"), Alt-> returns to draft ("zz").
		"zz\x1b<\x1b>\r",
		// Alt-< and submit oldest ("1p").
		"\x1b<\r",
	}, "")

	rec := []bool{true, true, true, true, false, true, true, true, true, true}
	lines, errs, _ := runSession(t, 80, input, rec...)
	want := []string{
		"1p", "", "1p", "2,5p", "text line", "s/a/b/",
		"draft", "s/a/b/", "zz", "1p",
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines %q, want %d lines %q", len(lines), lines, len(want), want)
	}
	for i := range want {
		if errs[i] != nil || lines[i] != want[i] {
			t.Errorf("line %d = (%q, %v), want (%q, nil)", i, lines[i], errs[i], want[i])
		}
	}

	// Verify history cap drops oldest entries once maxHistory is exceeded.
	var ed Editor
	for i := range maxHistory + 25 {
		ed.addHistory(strings.Repeat("x", 1) + string(rune('a'+i%26)) + string(rune('0'+i/26)))
	}
	if len(ed.history) != maxHistory {
		t.Errorf("history len = %d, want cap %d", len(ed.history), maxHistory)
	}
}

func TestReverseSearch(t *testing.T) {
	t.Run("backward_forward_and_recall", func(t *testing.T) {
		in := "alpha one\rbeta two\ralpha three\r" +
			"\x12alpha\r" + // matches "alpha three"
			"\x12alpha\x12\r" + // skips "alpha three" -> matches "alpha one"
			"\x12alpha\x12\x12\x13\r" + // "alpha one" -> "alpha three" -> "alpha one" -> forward to "alpha three"
			"\x12\x12\r" // empty query + Ctrl-R recalls "alpha" -> matches "alpha three"
		lines, _, _ := runSession(t, 80, in)
		want := []string{
			"alpha one", "beta two", "alpha three",
			"alpha three", "alpha one", "alpha three", "alpha three",
		}
		if len(lines) != len(want) {
			t.Fatalf("got %q, want %q", lines, want)
		}
		for i := range want {
			if lines[i] != want[i] {
				t.Errorf("line %d = %q, want %q", i, lines[i], want[i])
			}
		}
	})

	t.Run("cancel_backspace_and_edit_at_match", func(t *testing.T) {
		in := "café alpha\rbeta two\r" +
			// Cancel with Ctrl-G restores original buffer.
			"draft\x12beta\x07!\r" +
			// Backspace updates query.
			"\x12betz\x7f\r" +
			// UTF-8 rune offset: in "café alpha", "alpha" starts at rune 5,
			// so Ctrl-K kills "alpha" leaving "café ".
			"\x12alpha\x0b\r" +
			// Ctrl-E exits search and jumps to EOL.
			"\x12beta\x05!\r"
		lines, _, _ := runSession(t, 80, in)
		want := []string{
			"café alpha", "beta two",
			"draft!", "beta two", "café ", "beta two!",
		}
		if len(lines) != len(want) {
			t.Fatalf("got %q, want %q", lines, want)
		}
		for i := range want {
			if lines[i] != want[i] {
				t.Errorf("line %d = %q, want %q", i, lines[i], want[i])
			}
		}
	})

	t.Run("accept_match_preserves_draft", func(t *testing.T) {
		// Type a draft, search back two entries, accept with Ctrl-E, then
		// navigate forward twice with Ctrl-N back to the draft.
		in := "alpha one\rbeta two\rmy draft\x12alpha\x05\x0e\x0e\r"
		lines, _, _ := runSession(t, 80, in)
		want := []string{"alpha one", "beta two", "my draft"}
		if len(lines) != len(want) {
			t.Fatalf("got %q, want %q", lines, want)
		}
		for i := range want {
			if lines[i] != want[i] {
				t.Errorf("line %d = %q, want %q", i, lines[i], want[i])
			}
		}
	})

	t.Run("ctrl_c_and_ctrl_d_in_search", func(t *testing.T) {
		var out bytes.Buffer
		ed := newStreamEditor(strings.NewReader("foo\r\x12fo\x03\x12\x04"), &out, 80)
		line, err := ed.ReadLine(true)
		if err != nil || line != "foo" {
			t.Fatalf("line 1 = (%q, %v), want (foo, nil)", line, err)
		}
		_, err = ed.ReadLine(true)
		if !errors.Is(err, ErrInterrupt) {
			t.Fatalf("Ctrl-C in search: err = %v, want ErrInterrupt", err)
		}
		_, err = ed.ReadLine(true)
		if !errors.Is(err, io.EOF) {
			t.Fatalf("Ctrl-D on empty in search: err = %v, want io.EOF", err)
		}
	})
}

func TestCtrlCAndCtrlDReuse(t *testing.T) {
	var out bytes.Buffer
	// 1. Type partial line + Ctrl-C -> ErrInterrupt
	// 2. Empty line + Ctrl-D -> io.EOF (simulates ?changed files retry)
	// 3. Next ReadLine still works -> "w"
	// 4. Empty line + Ctrl-D -> io.EOF
	ed := newStreamEditor(strings.NewReader("typo\x03\x04w\r\x04"), &out, 80)

	if _, err := ed.ReadLine(true); !errors.Is(err, ErrInterrupt) {
		t.Fatalf("first ReadLine err = %v, want ErrInterrupt", err)
	}
	if !strings.Contains(out.String(), "^C\r\n") {
		t.Errorf("Ctrl-C output = %q, want ^C\\r\\n", out.String())
	}
	if _, err := ed.ReadLine(true); !errors.Is(err, io.EOF) {
		t.Fatalf("second ReadLine err = %v, want io.EOF", err)
	}
	line, err := ed.ReadLine(true)
	if err != nil || line != "w" {
		t.Fatalf("third ReadLine = (%q, %v), want (\"w\", nil)", line, err)
	}
	if _, err := ed.ReadLine(true); !errors.Is(err, io.EOF) {
		t.Fatalf("fourth ReadLine err = %v, want io.EOF", err)
	}
}

func TestBracketedPaste(t *testing.T) {
	// Multi-line bracketed paste containing tabs, CRLF, LF, and control
	// bytes that must NOT trigger editing commands, followed by normal editing.
	in := "\x1b[200~line\t1\x15\r\nline 2\nline 3\x1b[201~!\r"
	lines, errs, _ := runSession(t, 80, in)
	want := []string{"line\t1", "line 2", "line 3!"}
	if len(lines) != len(want) {
		t.Fatalf("got %q, want %q", lines, want)
	}
	for i := range want {
		if errs[i] != nil || lines[i] != want[i] {
			t.Errorf("line %d = (%q, %v), want (%q, nil)", i, lines[i], errs[i], want[i])
		}
	}

	// Split paste-end marker (with a chunk boundary and resize event between
	// ESC and "[201~"), partial mismatch "\x1b[20x", and doubled ESC before
	// the real end marker.
	t.Run("split_end_marker", func(t *testing.T) {
		var out bytes.Buffer
		r := &chunkReader{chunks: []string{"\x1b[200~abc\x1b[20x\x1b\x1b", "[201~!\r"}}
		tty := &mockTTY{
			w:      80,
			events: []error{nil, errResize, nil},
		}
		ed := &Editor{in: r, out: &out, cols: 80, tty: tty}
		line, err := ed.ReadLine(true)
		if err != nil {
			t.Fatalf("ReadLine: %v", err)
		}
		if want := "abc[20x!"; line != want {
			t.Errorf("line = %q, want %q", line, want)
		}
		if ed.pasting {
			t.Errorf("editor remained in pasting mode")
		}
	})
}

func TestCtrlLClearScreen(t *testing.T) {
	var out bytes.Buffer
	ed := newStreamEditor(strings.NewReader("hello\x0c!\r"), &out, 80)
	line, err := ed.ReadLine(true)
	if err != nil || line != "hello!" {
		t.Fatalf("got (%q, %v), want (hello!, nil)", line, err)
	}
	if !strings.Contains(out.String(), "\x1b[2J\x1b[H") {
		t.Errorf("Ctrl-L did not emit clear-screen sequence: %q", out.String())
	}
}

func TestLayoutAndWrapping(t *testing.T) {
	// Exact multiple of cols sets exactEndFill and moves end to (row+1, 0).
	lay := layoutLine("", []rune("0123456789"), 10, 10)
	if !lay.exactEndFill || lay.endRow != 1 || lay.endCol != 0 || lay.curRow != 1 || lay.curCol != 0 {
		t.Errorf("exact fill = %+v; want exactEndFill=true, end=(1,0), cur=(1,0)", lay)
	}

	// Cursor at index 10 of 11-char line sits at (1, 0).
	lay = layoutLine("", []rune("0123456789x"), 10, 10)
	if lay.exactEndFill || lay.endRow != 1 || lay.endCol != 1 || lay.curRow != 1 || lay.curCol != 0 {
		t.Errorf("wrap cursor = %+v; want end=(1,1), cur=(1,0)", lay)
	}

	// Wide character at col 9 of 10-col terminal wraps to (1, 0) and ends at (1, 2).
	lay = layoutLine("", []rune("012345678日"), 9, 10)
	if lay.endRow != 1 || lay.endCol != 2 || lay.curRow != 1 || lay.curCol != 0 {
		t.Errorf("wide wrap = %+v; want end=(1,2), cur=(1,0)", lay)
	}

	// Tab expands to next 8-column stop as spaces.
	lay = layoutLine("", []rune("a\tb"), 2, 80)
	if string(lay.rendered) != "a       b" || lay.curCol != 8 || lay.endCol != 9 {
		t.Errorf("tab layout = %q curCol=%d endCol=%d; want \"a       b\" cur=8 end=9", lay.rendered, lay.curCol, lay.endCol)
	}

	// Caret-escaped control byte at col 9 of a 10-col terminal splits across
	// rows as '^' at (0, 9) and 'A' at (1, 0), ending at (1, 1).
	lay = layoutLine("", []rune("012345678\x01"), 9, 10)
	if string(lay.rendered) != "012345678^A" || lay.curRow != 0 || lay.curCol != 9 || lay.endRow != 1 || lay.endCol != 1 {
		t.Errorf("ctrl wrap = %q cur=(%d,%d) end=(%d,%d); want \"012345678^A\" cur=(0,9) end=(1,1)",
			lay.rendered, lay.curRow, lay.curCol, lay.endRow, lay.endCol)
	}

	// Tab at col 9 of a 10-col terminal emits 7 spaces: 1 at (0, 9) and 6 on
	// row 1, ending at (1, 6).
	lay = layoutLine("", []rune("012345678\t"), 9, 10)
	if string(lay.rendered) != "012345678       " || lay.curRow != 0 || lay.curCol != 9 || lay.endRow != 1 || lay.endCol != 6 {
		t.Errorf("tab wrap = %q cur=(%d,%d) end=(%d,%d); want 7 spaces cur=(0,9) end=(1,6)",
			lay.rendered, lay.curRow, lay.curCol, lay.endRow, lay.endCol)
	}

	// Tab on a narrow 5-col terminal emits 8 spaces across 2 rows (5 + 3),
	// placing the following 'a' at (1, 3) and ending at (1, 4).
	lay = layoutLine("", []rune("\ta"), 1, 5)
	if string(lay.rendered) != "        a" || lay.curRow != 1 || lay.curCol != 3 || lay.endRow != 1 || lay.endCol != 4 {
		t.Errorf("narrow tab = %q cur=(%d,%d) end=(%d,%d); want 8 spaces + 'a' cur=(1,3) end=(1,4)",
			lay.rendered, lay.curRow, lay.curCol, lay.endRow, lay.endCol)
	}
}

func TestSingleLineRedrawPreservesPrefix(t *testing.T) {
	// While on a single line, redraw must use relative cursor motion rather
	// than '\r' so that output printed without a trailing newline is kept.
	var out bytes.Buffer
	ed := newStreamEditor(strings.NewReader("ac\x1b[Db\r"), &out, 80)
	line, err := ed.ReadLine(true)
	if err != nil || line != "abc" {
		t.Fatalf("got (%q, %v), want (abc, nil)", line, err)
	}
	// Strip the final "\r\n" from Enter; nothing before it should contain '\r'.
	body, ok := strings.CutSuffix(out.String(), "\r\n")
	if !ok {
		t.Fatalf("output %q missing trailing \\r\\n", out.String())
	}
	if strings.ContainsRune(body, '\r') {
		t.Errorf("single-line redraw emitted '\\r', which would clobber non-newline output: %q", body)
	}
}

func TestWrappedEnterMovesToLastRow(t *testing.T) {
	// Type 15 chars on a 10-col terminal (2 rows), jump to start with
	// Ctrl-A (row 0), and press Enter: finishLine must move down 1 row
	// (ESC [ 1 B) before emitting \r\n so output does not overwrite row 1.
	var out bytes.Buffer
	ed := newStreamEditor(strings.NewReader("0123456789abcde\x01\r"), &out, 10)
	line, err := ed.ReadLine(true)
	if err != nil || line != "0123456789abcde" {
		t.Fatalf("got (%q, %v)", line, err)
	}
	if !strings.HasSuffix(out.String(), "\x1b[1B\r\x1b[5C\r\n") {
		t.Errorf("wrapped Enter output ended %q, want move down 1 row before \\r\\n", out.String())
	}
}

// mockTTY lets unit tests exercise resize, Escape timeouts, and suspend.
type mockTTY struct {
	w          int
	widths     []int   // optional per-width() sequence; falls back to w
	events     []error // per poll() call; nil means data ready
	suspended  int
	suspendErr error
}

func (m *mockTTY) enterRaw() error { return nil }
func (m *mockTTY) leaveRaw()       {}
func (m *mockTTY) width() int {
	if len(m.widths) > 0 {
		w := m.widths[0]
		m.widths = m.widths[1:]
		m.w = w
	}
	return m.w
}
func (m *mockTTY) setStop(stop <-chan struct{}) {}
func (m *mockTTY) close() error                 { return nil }
func (m *mockTTY) suspend(before func()) (bool, error) {
	if before != nil {
		before()
	}
	m.suspended++
	return true, m.suspendErr
}
func (m *mockTTY) poll(timeout time.Duration) error {
	if len(m.events) > 0 {
		ev := m.events[0]
		m.events = m.events[1:]
		return ev
	}
	return nil
}

// chunkReader yields one chunk per Read so mockTTY can interleave poll events.
type chunkReader struct {
	chunks []string
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if len(c.chunks) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.chunks[0])
	c.chunks[0] = c.chunks[0][n:]
	if len(c.chunks[0]) == 0 {
		c.chunks = c.chunks[1:]
	}
	return n, nil
}

func TestResizeEscapeTimeoutAndSuspend(t *testing.T) {
	var out bytes.Buffer
	tty := &mockTTY{
		w: 80,
		events: []error{
			nil,        // read "ab"
			errResize,  // resize during edit
			nil,        // read "\x12" (enter Ctrl-R) + "a" -> Wait, split into chunks
			nil,        // read "\x1b"
			errTimeout, // bare Escape timeout exits Ctrl-R!
			nil,        // read "\x1a" (Ctrl-Z suspend)
			nil,        // read "!\r"
		},
	}
	r := &chunkReader{chunks: []string{
		"hi\r", // line 1 (seeded history)
	}}
	ed := &Editor{in: r, out: &out, tty: tty, cols: 80}
	if line, err := ed.ReadLine(true); err != nil || line != "hi" {
		t.Fatalf("seed = (%q, %v)", line, err)
	}

	// Now test resize, bare Escape exiting Ctrl-R, and Ctrl-Z suspend.
	r.chunks = []string{"ab", "\x12h", "\x1b", "\x1a", "!\r"}
	tty.events = []error{
		nil,        // "ab"
		errResize,  // SIGWINCH
		nil,        // "\x12h" (matches "hi", cursor at 0)
		nil,        // "\x1b"
		errTimeout, // bare Escape exits search, keeping "hi" with cursor at 0
		nil,        // "\x1a" (Ctrl-Z)
		nil,        // "!\r" (inserts '!' at cursor 0 -> "!hi")
	}
	tty.w = 40
	line, err := ed.ReadLine(true)
	if err != nil || line != "!hi" {
		t.Fatalf("got (%q, %v), want (\"!hi\", nil)", line, err)
	}
	if ed.cols != 40 {
		t.Errorf("cols = %d, want 40 after resize", ed.cols)
	}
	if tty.suspended != 1 {
		t.Errorf("suspended = %d, want 1", tty.suspended)
	}

	// Non-ErrStopped errors from suspend (such as a failed enterRaw after
	// leaveRaw) must be propagated rather than silently leaving cooked mode.
	wantErr := errors.New("termios failed")
	ttyErr := &mockTTY{w: 80, suspendErr: wantErr}
	edErr := &Editor{in: strings.NewReader("\x1a"), out: &out, tty: ttyErr, cols: 80}
	if _, err := edErr.ReadLine(true); !errors.Is(err, wantErr) {
		t.Errorf("ReadLine after suspend error = %v, want %v", err, wantErr)
	}
}

func TestIdleCallbackAndStopped(t *testing.T) {
	t.Run("idle_timeout_and_pending_skip", func(t *testing.T) {
		var out bytes.Buffer
		tty := &mockTTY{
			w: 80,
			events: []error{
				errTimeout, // first wait expires -> idle(true)
				nil,        // read "ab\r" as one chunk; pending bytes must not invoke idle
			},
		}
		r := &chunkReader{chunks: []string{"ab\r"}}
		ed := &Editor{in: r, out: &out, tty: tty, cols: 80}
		var calls []bool
		ed.SetIdle(func(timedOut bool) time.Duration {
			calls = append(calls, timedOut)
			if timedOut {
				return -1
			}
			return 100 * time.Millisecond
		})
		line, err := ed.ReadLine(true)
		if err != nil || line != "ab" {
			t.Fatalf("ReadLine = (%q, %v), want (\"ab\", nil)", line, err)
		}
		want := []bool{false, true}
		if !slices.Equal(calls, want) {
			t.Errorf("idle calls = %v, want %v", calls, want)
		}
	})

	t.Run("stopped_with_text_writes_crlf", func(t *testing.T) {
		var out bytes.Buffer
		tty := &mockTTY{
			w:      80,
			events: []error{nil, ErrStopped},
		}
		r := &chunkReader{chunks: []string{"hi"}}
		ed := &Editor{in: r, out: &out, tty: tty, cols: 80}
		_, err := ed.ReadLine(true)
		if !errors.Is(err, ErrStopped) {
			t.Fatalf("err = %v, want ErrStopped", err)
		}
		if !strings.HasSuffix(out.String(), "\r\n") {
			t.Errorf("output %q does not end with \\r\\n", out.String())
		}
	})
}

func TestResizeWrappedLine(t *testing.T) {
	t.Run("widen_wrapped_does_not_move_cursor_up", func(t *testing.T) {
		var out bytes.Buffer
		tty := &mockTTY{
			widths: []int{40, 80},
			events: []error{nil, errResize, nil},
		}
		text := strings.Repeat("a", 50)
		r := &chunkReader{chunks: []string{text, "\r"}}
		ed := &Editor{in: r, out: &out, tty: tty, cols: 40}
		line, err := ed.ReadLine(true)
		if err != nil || line != text {
			t.Fatalf("ReadLine = (%q, %v), want (%q, nil)", line, err, text)
		}
		raw := out.String()
		idx := strings.Index(raw, "\r\n"+text)
		if idx < 0 {
			t.Fatalf("expected fresh-line redraw after widening wrapped line; output=%q", raw)
		}
		after := raw[idx:]
		if strings.Contains(after, "A") {
			t.Errorf("unexpected cursor-up sequence after widening wrapped line: %q", after)
		}
	})

	t.Run("narrow_into_wrap_starts_fresh_line", func(t *testing.T) {
		var out bytes.Buffer
		tty := &mockTTY{
			widths: []int{80, 40},
			events: []error{nil, errResize, nil},
		}
		text := strings.Repeat("b", 50)
		r := &chunkReader{chunks: []string{text, "\r"}}
		ed := &Editor{in: r, out: &out, tty: tty, cols: 80}
		line, err := ed.ReadLine(true)
		if err != nil || line != text {
			t.Fatalf("ReadLine = (%q, %v), want (%q, nil)", line, err, text)
		}
		raw := out.String()
		if !strings.Contains(raw, "\r\n\r\x1b[J"+text) {
			t.Fatalf("expected fresh-line redraw when narrowing causes wrap; output=%q", raw)
		}
	})
}

func TestSignalDuringEscapeAndLiteral(t *testing.T) {
	t.Run("resumed_during_ctrl_v", func(t *testing.T) {
		var out bytes.Buffer
		tty := &mockTTY{
			widths: []int{80, 80},
			events: []error{nil, errResumed, nil, nil},
		}
		// Ctrl-V, then errResumed, then 'x', then Enter.
		r := &chunkReader{chunks: []string{"\x16", "x", "\r"}}
		ed := &Editor{in: r, out: &out, tty: tty, cols: 80}
		line, err := ed.ReadLine(true)
		if err != nil || line != "x" {
			t.Fatalf("ReadLine = (%q, %v), want (\"x\", nil)", line, err)
		}
	})

	t.Run("resize_mid_csi_deferred", func(t *testing.T) {
		var out bytes.Buffer
		tty := &mockTTY{
			widths: []int{80, 60},
			events: []error{nil, errResize, nil, nil, nil, nil},
		}
		// Type "ab", then ESC [ D (Left) interrupted by errResize after ESC, then 'X', Enter.
		r := &chunkReader{chunks: []string{"ab\x1b", "[", "D", "X\r"}}
		ed := &Editor{in: r, out: &out, tty: tty, cols: 80}
		line, err := ed.ReadLine(true)
		if err != nil || line != "aXb" {
			t.Fatalf("ReadLine = (%q, %v), want (\"aXb\", nil)", line, err)
		}
		if ed.cols != 60 {
			t.Errorf("deferred resize was lost: cols = %d, want 60", ed.cols)
		}
	})
}

func TestParseCSIEmptyParamAndC1Sanitization(t *testing.T) {
	// Empty leading CSI parameter defaults to 0.
	if ev := parseCSI(";5", 'C'); ev.kind != keyWordRight {
		t.Errorf("parseCSI(\";5\", 'C') = %+v, want keyWordRight", ev)
	}
	if ev := parseCSI(";3", 'D'); ev.kind != keyWordLeft {
		t.Errorf("parseCSI(\";3\", 'D') = %+v, want keyWordLeft", ev)
	}

	// Bracketed paste drops UTF-8 C1 control characters (e.g. U+009B).
	var out bytes.Buffer
	ed := newStreamEditor(strings.NewReader("\x1b[200~a\u009bb\x1b[201~\r"), &out, 80)
	line, err := ed.ReadLine(false)
	if err != nil || line != "ab" {
		t.Fatalf("paste with C1 = (%q, %v), want (\"ab\", nil)", line, err)
	}

	// Rendering C1 control runes replaces them with U+FFFD (width 1).
	lay := layoutLine("", []rune{'a', '\u009b', 'b'}, 3, 80)
	if string(lay.rendered) != "a\uFFFDb" || lay.endCol != 3 {
		t.Errorf("C1 layout = (%q, endCol=%d), want (\"a\\uFFFDb\", 3)", lay.rendered, lay.endCol)
	}

	// Cursor on a zero-width rune right at col == cols wraps to (row+1, 0).
	lay = layoutLine("", []rune{'a', 'b', 'c', 'd', '\u200b'}, 4, 4)
	if lay.curRow != 1 || lay.curCol != 0 {
		t.Errorf("cursor on ZW at col==cols: (%d, %d), want (1, 0)", lay.curRow, lay.curCol)
	}
}

func TestPasteStartExitsSearchAndRedraws(t *testing.T) {
	var out bytes.Buffer
	ed := newStreamEditor(strings.NewReader("\x12\x1b[200~\x1b[201~\r"), &out, 80)
	ed.history = []string{"prev"}
	line, err := ed.ReadLine(false)
	if err != nil || line != "" {
		t.Fatalf("ReadLine = (%q, %v), want (\"\", nil)", line, err)
	}
	// After paste start exited search with an empty paste, redraw must have
	// cleared the search prompt before Enter finished the line.
	raw := out.String()
	idx := strings.Index(raw, "(reverse-i-search)")
	if idx < 0 {
		t.Fatalf("expected search prompt in output %q", raw)
	}
	if !strings.Contains(raw[idx:], "\x1b[K") {
		t.Errorf("expected redraw clearing search prompt after paste start; output=%q", raw)
	}
}
