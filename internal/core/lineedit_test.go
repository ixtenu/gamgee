package core

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"
)

type stubLine struct {
	text string
	err  error
}

type stubLineReader struct {
	lines       []stubLine
	idx         int
	historyArgs []bool
}

func (r *stubLineReader) ReadLine(history bool) (string, error) {
	r.historyArgs = append(r.historyArgs, history)
	if r.idx >= len(r.lines) {
		return "", io.EOF
	}
	item := r.lines[r.idx]
	r.idx++
	return item.text, item.err
}

func TestLineReaderIntegration(t *testing.T) {
	t.Run("history_flag_and_interrupts", func(t *testing.T) {
		lr := &stubLineReader{
			lines: []stubLine{
				// Top-level interrupt is silently ignored and prompts again.
				{err: ErrInterrupt},
				// Multi-line append: text lines receive history=false.
				{text: "a"},
				{text: "hello"},
				{text: "world"},
				{text: "."},
				// Multi-line append interrupted mid-entry aborts cleanly
				// with ?interrupt and does not insert text.
				{text: "a"},
				{text: "discarded"},
				{err: ErrInterrupt},
				// Brace group interrupted mid-entry aborts cleanly with
				// ?interrupt and does not execute.
				{text: "{"},
				{text: ",d"},
				{err: ErrInterrupt},
				// Print file to verify only the first append took effect.
				{text: ",p"},
				// First EOF on dirty file warns ?changed files and keeps reading.
				{err: io.EOF},
				// Second EOF exits cleanly.
				{err: io.EOF},
			},
		}

		var out, errb bytes.Buffer
		cfg := Config{Line: true, LineReader: lr}
		status := Run(cfg, strings.NewReader(""), &out, &errb)
		if status != "0" {
			t.Fatalf("Run status = %q, stderr = %q", status, errb.String())
		}
		if want := "hello\nworld\n"; out.String() != want {
			t.Errorf("stdout = %q, want %q", out.String(), want)
		}
		wantErr := " -. \n?interrupt\n?interrupt\n?changed files\n"
		if errb.String() != wantErr {
			t.Errorf("stderr = %q, want %q", errb.String(), wantErr)
		}

		wantHist := []bool{
			true,                // top-level ErrInterrupt
			true,                // "a"
			false, false, false, // "hello", "world", "."
			true,         // "a"
			false, false, // "discarded", ErrInterrupt
			true, true, true, // "{", ",d", ErrInterrupt
			true, // ",p"
			true, // first EOF
			true, // second EOF
		}
		if !slices.Equal(lr.historyArgs, wantHist) {
			t.Errorf("history flags = %v, want %v", lr.historyArgs, wantHist)
		}
	})

	t.Run("null_warning_and_toolong", func(t *testing.T) {
		lr := &stubLineReader{
			lines: []stubLine{
				{text: "a/a\x00b/"},
				{text: strings.Repeat("x", BLOCKSIZE+10)},
				{text: ",p"},
				{text: "q"},
				{text: "q"},
			},
		}
		var out, errb bytes.Buffer
		cfg := Config{Line: true, LineReader: lr}
		status := Run(cfg, strings.NewReader(""), &out, &errb)
		if status != "0" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
		if out.String() != "ab" {
			t.Errorf("stdout = %q, want %q", out.String(), "ab")
		}
		for _, want := range []string{"?warning: null characters elided", "?string too long"} {
			if !strings.Contains(errb.String(), want) {
				t.Errorf("stderr = %q, missing %q", errb.String(), want)
			}
		}
	})
}
