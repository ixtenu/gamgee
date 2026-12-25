package core

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func runStreamTest(t *testing.T, cfg Config, stdin string) (status, stdout, stderr string) {
	t.Helper()
	cfg.Stream = true
	var out, errb bytes.Buffer
	status = Run(cfg, strings.NewReader(stdin), &out, &errb)
	return status, out.String(), errb.String()
}

func TestStreamBasic(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// Whole input is selected initially, so top-level s and y operate on
	// the entire input (matching ssam(1)'s examples).
	status, out, errb := runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/UNIX/& system/g"}},
	}, "UNIX and UNIX\n")
	if status != "0" || out != "UNIX system and UNIX system\n" || errb != "" {
		t.Errorf("s/UNIX/: got %q, %q, %q", status, out, errb)
	}

	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: `y/[a-zA-Z]+/ c/\n/`}},
	}, "one, two three!\n")
	if status != "0" || out != "\none\ntwo\nthree\n" || errb != "" {
		t.Errorf("y words: got %q, %q, %q", status, out, errb)
	}

	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: `s/\n\n+/\n/g`}},
	}, "a\n\n\nb\n\nc\n")
	if status != "0" || out != "a\nb\nc\n" || errb != "" {
		t.Errorf("collapse blank lines: got %q, %q, %q", status, out, errb)
	}

	// Mark starts at 0 while dot covers the whole input.
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "',/two/d"}},
	}, "one\ntwo\nthree\n")
	if status != "0" || out != "\nthree\n" || errb != "" {
		t.Errorf("initial mark: got %q, %q, %q", status, out, errb)
	}

	// Empty input and empty script pass through cleanly without running a
	// bare newline command.
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/a/b/g"}},
	}, "")
	if status != "0" || out != "" || errb != "" {
		t.Errorf("empty input: got %q, %q, %q", status, out, errb)
	}
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: `a/hello\n/`}},
	}, "")
	if status != "0" || out != "hello\n" || errb != "" {
		t.Errorf("append to empty input: got %q, %q, %q", status, out, errb)
	}
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: ""}},
	}, "one\ntwo\n")
	if status != "0" || out != "one\ntwo\n" || errb != "" {
		t.Errorf("empty script: got %q, %q, %q", status, out, errb)
	}

	// A script that already ends in a newline does not receive an extra
	// blank line (which would invoke nl_cmd and duplicate output).
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/a/A/g\n"}},
	}, "alpha\nbeta\n")
	if status != "0" || out != "AlphA\nbetA\n" || errb != "" {
		t.Errorf("trailing newline in script: got %q, %q, %q", status, out, errb)
	}

	// Multiple -e and -f pieces run in exact order, even when -f files lack
	// trailing newlines or are empty.
	writeFile(t, "s1.sam", "s/a/b/g") // no trailing newline
	writeFile(t, "empty.sam", "")
	writeFile(t, "s2.sam", "s/c/d/g\n")
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{
			{Value: "s1.sam", IsFile: true},
			{Value: "empty.sam", IsFile: true},
			{Value: "s/b/c/g"},
			{Value: "s2.sam", IsFile: true},
		},
	}, "a\n")
	if status != "0" || out != "d\n" || errb != "" {
		t.Errorf("ordered -e/-f: got %q, %q, %q", status, out, errb)
	}

	// Multi-line a command without a trailing newline on the script string.
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "$a\nadded\n."}},
	}, "first\n")
	if status != "0" || out != "first\nadded\n" || errb != "" {
		t.Errorf("multiline a: got %q, %q, %q", status, out, errb)
	}

	// -n suppresses default output while explicit p still prints.
	status, out, errb = runStreamTest(t, Config{
		NoPrint: true,
		Scripts: []ScriptSource{{Value: ",2p"}},
	}, "one\ntwo\nthree\n")
	if status != "0" || out != "one\ntwo\n" || errb != "" {
		t.Errorf("-n ,2p: got %q, %q, %q", status, out, errb)
	}

	// Undo inside a stream script restores the initial text and dot.
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/one/ONE/\nu\ns/two/TWO/"}},
	}, "one\ntwo\n")
	if status != "0" || out != "one\nTWO\n" || errb != "" {
		t.Errorf("undo in stream: got %q, %q, %q", status, out, errb)
	}

	// q stops further commands without ?changed files and still honors
	// default output / -n.
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/a/A/\nq\ns/b/B/"}},
	}, "a b\n")
	if status != "0" || out != "A b\n" || errb != "" {
		t.Errorf("q with default print: got %q, %q, %q", status, out, errb)
	}
	status, out, errb = runStreamTest(t, Config{
		NoPrint: true,
		Scripts: []ScriptSource{{Value: "1p\nq\n2p"}},
	}, "one\ntwo\n")
	if status != "0" || out != "one\n" || errb != "" {
		t.Errorf("q with -n: got %q, %q, %q", status, out, errb)
	}

	// Closing the buffer with D does not error or panic on default print.
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "D"}},
	}, "ignored\n")
	if status != "0" || out != "" || errb != "" {
		t.Errorf("D in stream: got %q, %q, %q", status, out, errb)
	}
}

func TestStreamFiles(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	writeFile(t, "a.txt", "alpha\n")
	writeFile(t, "empty.txt", "")
	writeFile(t, "b.txt", "beta\n")
	writeFile(t, "lit:2", "literal colon\n")

	// Multiple files and "-" (stdin) concatenate in order into one buffer.
	status, out, errb := runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/a/A/g"}},
		Files:   []string{"a.txt", "empty.txt", "-", "b.txt"},
	}, "mid\n")
	if status != "0" || out != "AlphA\nmid\nbetA\n" || errb != "" {
		t.Errorf("concat files + stdin: got %q, %q, %q", status, out, errb)
	}

	// -f - reads the script from stdin while reading input from files.
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "-", IsFile: true}},
		Files:   []string{"a.txt", "b.txt"},
	}, "s/alpha/ALPHA/\n")
	if status != "0" || out != "ALPHA\nbeta\n" || errb != "" {
		t.Errorf("-f - with files: got %q, %q, %q", status, out, errb)
	}

	// File names are literal in stream mode: :line suffixes are not parsed.
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/colon/COLON/"}},
		Files:   []string{"lit:2"},
	}, "")
	if status != "0" || out != "literal COLON\n" || errb != "" {
		t.Errorf("literal colon file: got %q, %q, %q", status, out, errb)
	}
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/a/A/"}},
		Files:   []string{"a.txt:1"},
	}, "")
	if status != "1" || out != "" || !strings.Contains(errb, "a.txt:1") {
		t.Errorf("a.txt:1 should fail as missing file: got %q, %q, %q", status, out, errb)
	}

	// UTF-8 sequence and CR LF split across file boundaries decode cleanly.
	writeFile(t, "p1", "caf\xc3")
	writeFile(t, "p2", "\xa9\r")
	writeFile(t, "p3", "\nnext\r\n")
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/é$/É/"}},
		Files:   []string{"p1", "p2", "p3"},
	}, "")
	if status != "0" || out != "cafÉ\r\nnext\r\n" || errb != "" {
		t.Errorf("split across files: got %q, %q, %q", status, out, errb)
	}

	// Missing input file or directory fails cleanly with no stdout.
	if err := os.Mkdir("sub", 0o777); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"missing.txt"}, {"a.txt", "missing.txt"}, {"sub"}} {
		status, out, errb = runStreamTest(t, Config{
			Scripts: []ScriptSource{{Value: "s/a/A/"}},
			Files:   bad,
		}, "")
		if status != "1" || out != "" || !strings.HasPrefix(errb, "gamgee: ") {
			t.Errorf("bad input %q: got %q, %q, %q", bad, status, out, errb)
		}
	}

	// Missing -f file fails before touching stdin.
	var outb, errbuf bytes.Buffer
	status = Run(Config{
		Stream:  true,
		Scripts: []ScriptSource{{Value: "nope.sam", IsFile: true}},
	}, streamErrReader{errors.New("stdin should not be read")}, &outb, &errbuf)
	if status != "1" || outb.Len() != 0 || !strings.Contains(errbuf.String(), "nope.sam") {
		t.Errorf("missing -f: got %q, %q, %q", status, outb.String(), errbuf.String())
	}
}

func TestStreamNoSubAndErrors(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// Top-level s with no match is a no-op, and subsequent commands still
	// run with dot unchanged.
	status, out, errb := runStreamTest(t, Config{
		Scripts: []ScriptSource{
			{Value: "s/absent/X/g"},
			{Value: "1s/also-absent/Y/"},
			{Value: "s/world/WORLD/"},
		},
	}, "hello\nworld\n")
	if status != "0" || out != "hello\nWORLD\n" || errb != "" {
		t.Errorf("no-match s: got %q, %q, %q", status, out, errb)
	}

	// Real errors print to stderr, skip remaining commands and default
	// output, and exit non-zero.
	for _, tc := range []struct {
		name   string
		script string
		want   string
	}{
		{"unknown command", "z\ns/a/b/", "?unknown command"},
		{"bad regexp", "s/[/x/\ns/a/b/", "?malformed"},
		{"bad address", "99d\ns/a/b/", "?address range"},
		{"failed search", "/missing/d\ns/a/b/", "?search"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, out, errb := runStreamTest(t, Config{
				Scripts: []ScriptSource{{Value: tc.script}},
			}, "a\n")
			if status != "1" || out != "" || !strings.Contains(errb, tc.want) {
				t.Errorf("%s: got %q, %q, %q; want status 1, no stdout, %q", tc.name, status, out, errb, tc.want)
			}
		})
	}
}

func TestStreamCRLF(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// Pure CR LF input: $ matches before CR LF, standalone CR is kept, and
	// both default output and -n p write CR LF with no warnings.
	in := "one\r\ntwo\r\nmid\rthree\r\n"
	status, out, errb := runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/two$/TWO/"}},
	}, in)
	if want := "one\r\nTWO\r\nmid\rthree\r\n"; status != "0" || out != want || errb != "" {
		t.Errorf("CRLF edit: got %q, %q, %q; want %q", status, out, errb, want)
	}
	status, out, errb = runStreamTest(t, Config{
		NoPrint: true,
		Scripts: []ScriptSource{{Value: ",2p"}},
	}, in)
	if want := "one\r\ntwo\r\n"; status != "0" || out != want || errb != "" {
		t.Errorf("CRLF -n p: got %q, %q, %q; want %q", status, out, errb, want)
	}

	// o nocrlf and o crlf convert line endings explicitly.
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "o nocrlf"}},
	}, "one\r\ntwo\r\n")
	if want := "one\ntwo\n"; status != "0" || out != want || errb != "" {
		t.Errorf("o nocrlf: got %q, %q, %q; want %q", status, out, errb, want)
	}
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "o crlf"}},
	}, "one\ntwo\n")
	if want := "one\r\ntwo\r\n"; status != "0" || out != want || errb != "" {
		t.Errorf("o crlf: got %q, %q, %q; want %q", status, out, errb, want)
	}

	// Mixed line endings warn and normalize to the majority (tie -> LF).
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: ""}},
	}, "one\r\ntwo\nthree\r\n")
	if want := "one\r\ntwo\r\nthree\r\n"; status != "0" || out != want ||
		errb != "?warning: lines that end in LF will be written with CR LF\n" {
		t.Errorf("mixed majority CRLF: got %q, %q, %q", status, out, errb)
	}
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: ""}},
	}, "one\r\ntwo\n")
	if want := "one\ntwo\n"; status != "0" || out != want ||
		errb != "?warning: lines that end in CR LF will be written with LF\n" {
		t.Errorf("mixed tie -> LF: got %q, %q, %q", status, out, errb)
	}

	// -o crlf sets the default when input has no line endings of its own,
	// while detected LF on input overrides it.
	on := true
	status, out, errb = runStreamTest(t, Config{
		Options: OptionSet{CRLF: &on},
		Scripts: []ScriptSource{{Value: `$a/\ntwo\n/`}},
	}, "one")
	if want := "one\r\ntwo\r\n"; status != "0" || out != want || errb != "" {
		t.Errorf("default crlf on single line: got %q, %q, %q", status, out, errb)
	}
	status, out, errb = runStreamTest(t, Config{
		Options: OptionSet{CRLF: &on},
		Scripts: []ScriptSource{{Value: ""}},
	}, "one\ntwo\n")
	if want := "one\ntwo\n"; status != "0" || out != want || errb != "" {
		t.Errorf("detected LF beats default crlf: got %q, %q, %q", status, out, errb)
	}

	// trim and finalnl options apply only to w, not to stream stdout.
	status, out, errb = runStreamTest(t, Config{
		Options: OptionSet{Trim: &on, FinalNL: &on},
		Scripts: []ScriptSource{{Value: "s/a/A/"}},
	}, "a  \nb  ")
	if want := "A  \nb  "; status != "0" || out != want || errb != "" {
		t.Errorf("trim/finalnl should not alter stream output: got %q, %q, %q", status, out, errb)
	}

	// Shell filters receive LF lines and stream output restores CR LF.
	pipeCmd, pipeIn, pipeWant := ",| tr a-z A-Z", "one\r\ntwo\r\n", "ONE\r\nTWO\r\n"
	if runtime.GOOS == "windows" {
		pipeCmd, pipeIn, pipeWant = ",| sort /r", "one\r\ntwo\r\n", "two\r\none\r\n"
	}
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: pipeCmd}},
	}, pipeIn)
	if status != "0" || out != pipeWant || errb != "" {
		t.Errorf("CRLF through pipe: got %q, %q, %q", status, out, errb)
	}

	// CR LF straddling the 32 KiB read chunk boundary.
	big := strings.Repeat("x", 32*1024-1) + "\r\nend\r\n"
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/end$/END/"}},
	}, big)
	wantBig := strings.Repeat("x", 32*1024-1) + "\r\nEND\r\n"
	if status != "0" || out != wantBig || errb != "" {
		t.Errorf("CRLF across 32 KiB boundary: status=%q errb=%q match=%v", status, errb, out == wantBig)
	}
}

func TestStreamRawBytes(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// Invalid UTF-8, NUL, and truncated trailing UTF-8 are preserved
	// verbatim and emit a warning; U+FFFD matches raw bytes in regexes.
	in := "caf\xe9\na\x00b\nlit\ufffdend\n\xc3"
	status, out, errb := runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/caf/CAF/"}},
	}, in)
	want := "CAF\xe9\na\x00b\nlit\ufffdend\n\xc3"
	wantWarn := "?warning: 3 bytes that are not UTF-8 text are shown as \ufffd\n"
	if status != "0" || out != want || errb != wantWarn {
		t.Errorf("raw bytes: got %q, %q, %q; want %q, %q", status, out, errb, want, wantWarn)
	}
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/\ufffd/?/g"}},
	}, "caf\xe9\na\x00b\n")
	if status != "0" || out != "caf?\na?b\n" ||
		errb != "?warning: 2 bytes that are not UTF-8 text are shown as \ufffd\n" {
		t.Errorf("raw regex replace: got %q, %q, %q", status, out, errb)
	}

	// Raw bytes combined with CR LF preserve both.
	inCRLF := "one \xe9\r\ntwo\r\n"
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: "s/one/ONE/"}},
	}, inCRLF)
	if want := "ONE \xe9\r\ntwo\r\n"; status != "0" || out != want ||
		errb != "?warning: 1 byte that is not UTF-8 text is shown as \ufffd\n" {
		t.Errorf("raw + CRLF: got %q, %q, %q", status, out, errb)
	}

	// Literal U+FFFD draws no warning.
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: ""}},
	}, "plain \ufffd\n")
	if status != "0" || out != "plain \ufffd\n" || errb != "" {
		t.Errorf("literal U+FFFD: got %q, %q, %q", status, out, errb)
	}

	// Multibyte and invalid bytes straddling the 32 KiB read boundary.
	tail := "é\xe9€\xe2\x82\n\x00\xc3"
	big := strings.Repeat("a", 32*1024-1) + tail
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: ""}},
	}, big)
	if status != "0" || out != big ||
		errb != "?warning: 5 bytes that are not UTF-8 text are shown as \ufffd\n" {
		t.Errorf("raw across 32 KiB boundary: status=%q errb=%q match=%v", status, errb, out == big)
	}
}

func TestStreamShellAndRescue(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// Shell commands and cd do not print the interactive "!" prompt.
	chatterCmd, chatterIn, chatterWant := "cd .\n,| tr a-z A-Z", "hello\n", "HELLO\n"
	failCmd := ",| false"
	if runtime.GOOS == "windows" {
		chatterCmd, chatterIn, chatterWant = "cd .\n,| sort /r", "alpha\nbeta\n", "beta\nalpha\n"
		failCmd = ",| exit /b 1"
	}
	status, out, errb := runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: chatterCmd}},
	}, chatterIn)
	if status != "0" || out != chatterWant || errb != "" {
		t.Errorf("shell/cd chatter: got %q, %q, %q", status, out, errb)
	}

	// Failing filter command still warns on stderr.
	status, out, errb = runStreamTest(t, Config{
		Scripts: []ScriptSource{{Value: failCmd}},
	}, "hello\n")
	if status != "0" || out != "" || errb != "?warning: exit status not 0\n" {
		t.Errorf("failing shell filter: got %q, %q, %q", status, out, errb)
	}

	// Rescue is always disabled in stream mode, even if SaveDir is passed
	// or the script runs o rescue, and rescue() writes nothing.
	saveDir := filepath.Join(dir, "state")
	var outb, errbuf bytes.Buffer
	s := newSam(strings.NewReader("secret\n"), &outb, &errbuf)
	status = s.run(&Config{
		Stream:  true,
		SaveDir: saveDir,
		Scripts: []ScriptSource{{Value: "o\no rescue\no\ns/secret/SECRET/"}},
	})
	if status != "0" || outb.String() != "SECRET\n" {
		t.Errorf("rescue disabled run: status=%q out=%q err=%q", status, outb.String(), errbuf.String())
	}
	wantErr := "tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n" +
		"?warning: rescue is disabled in stream mode\n" +
		"tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n"
	if errbuf.String() != wantErr {
		t.Errorf("o rescue in stream: stderr = %q, want %q", errbuf.String(), wantErr)
	}
	s.rescue()
	if _, err := os.Stat(saveDir); !os.IsNotExist(err) {
		t.Errorf("stream mode created SaveDir %q", saveDir)
	}
	if _, err := os.Stat(filepath.Join(dir, "sam.save")); !os.IsNotExist(err) {
		t.Errorf("stream mode created sam.save")
	}

	// A non-UTF-8 working directory does not emit the rescue warning in
	// stream mode.
	badDir := filepath.Join(dir, "caf\xe9")
	if err := os.Mkdir(badDir, 0o777); err == nil {
		t.Chdir(badDir)
		status, out, errb = runStreamTest(t, Config{
			Scripts: []ScriptSource{{Value: "s/a/A/"}},
		}, "a\n")
		if status != "0" || out != "A\n" || errb != "" {
			t.Errorf("non-UTF-8 cwd in stream: got %q, %q, %q", status, out, errb)
		}
	} else if !errors.Is(err, syscall.EILSEQ) {
		t.Fatal(err)
	}
}

func TestStreamWriteError(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	var errb bytes.Buffer
	status := Run(Config{
		Stream:  true,
		Scripts: []ScriptSource{{Value: "s/a/A/"}},
	}, strings.NewReader("a\n"), streamErrWriter{errors.New("broken pipe")}, &errb)
	if status != "1" || !strings.Contains(errb.String(), "broken pipe") {
		t.Errorf("write error: status=%q stderr=%q", status, errb.String())
	}
}

type streamErrReader struct{ err error }

func (r streamErrReader) Read([]byte) (int, error) { return 0, r.err }

type streamErrWriter struct{ err error }

func (w streamErrWriter) Write([]byte) (int, error) { return 0, w.err }
