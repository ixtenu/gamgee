// Note: Most tests are in testdata scripts working at either the sam -d command
// level (stream_test.go) or the sam wire protocol level (proto_test.go).  The
// tests in this file only cover details that cannot be tested by those
// end-to-end tests.

package core

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

// The test binary compares the in-process Go sam against the C sam, so it
// formats errors the C way (capitalized %r).  The real binary leaves this off.
func init() { compatMode = true }

// Saves are named after a time and a process; make the names the same each
// time.
func init() {
	rescueTime = func() time.Time { return time.Date(2026, 12, 2, 14, 30, 5, 0, time.UTC) }
	rescuePid = func() int { return 4711 }
}

// TestOSErr covers oserr in both modes and all fallback branches; these are not
// reachable from the differential cases alone.
func TestOSErr(t *testing.T) {
	compatS := &Sam{compat: true}
	plainS := &Sam{compat: false}

	// syscall.Errno: capitalized in compat mode, lowercase otherwise.
	plainWant := syscall.ENOENT.Error()
	compatWant := plainWant
	if len(compatWant) > 0 && 'a' <= compatWant[0] && compatWant[0] <= 'z' {
		compatWant = string(compatWant[0]-'a'+'A') + compatWant[1:]
	}
	if got := compatS.oserr(syscall.ENOENT); got != compatWant {
		t.Errorf("compat ENOENT = %q, want %q", got, compatWant)
	}
	if got := plainS.oserr(syscall.ENOENT); got != plainWant {
		t.Errorf("plain ENOENT = %q, want %q", got, plainWant)
	}

	// A *PathError that is not itself an Errno falls through to pe.Err.
	pe := &fs.PathError{Op: "open", Path: "x", Err: errors.New("boom")}
	if got := plainS.oserr(pe); got != "boom" {
		t.Errorf("PathError = %q", got)
	}

	// A plain error falls through to err.Error().
	if got := plainS.oserr(errors.New("plain")); got != "plain" {
		t.Errorf("plain error = %q", got)
	}
}

// catchExit runs f, which is expected to end by calling s.exits (a samExit
// panic), and returns the exit status.  It fails the test if f returns
// normally.
func catchExit(t *testing.T, f func()) (status string) {
	t.Helper()
	defer func() {
		switch r := recover().(type) {
		case nil:
			t.Fatal("expected exits, but the function returned")
		case samExit:
			status = r.status
		default:
			panic(r)
		}
	}()
	f()
	return
}

// TestRcvEOFInHeader covers rcv when the connection drops after the type byte,
// before the 2-byte count is complete: rcv returns 0.
func TestRcvEOFInHeader(t *testing.T) {
	s := newSam(bytes.NewReader([]byte{0x02}), io.Discard, io.Discard)
	if r := s.rcv(); r != 0 {
		t.Errorf("rcv after partial header = %d, want 0", r)
	}
}

// TestRcvEOFInPayload covers rcv when the connection drops mid-payload: a
// header promising 2 bytes followed by only 1, then EOF.  rcv returns 0.
func TestRcvEOFInPayload(t *testing.T) {
	s := newSam(bytes.NewReader([]byte{0x02, 2, 0, 'x'}), io.Discard, io.Discard)
	if r := s.rcv(); r != 0 {
		t.Errorf("rcv after partial payload = %d, want 0", r)
	}
}

// TestLoadflistNewline covers loadflist's inline-list collection stopping at a
// newline: everything before the newline becomes the file name.
func TestLoadflistNewline(t *testing.T) {
	s := newSam(strings.NewReader(""), io.Discard, io.Discard)
	r := s.loadflist([]rune(" foo\nbar"))
	if got := string(s.genstr); got != "foo" {
		t.Errorf("genstr = %q, want %q", got, "foo")
	}
	if r != 'f' {
		t.Errorf("loadflist returned %q, want 'f'", r)
	}
}

// TestPanic drives a fatal panic the way it is actually reachable in practice:
// a malformed protocol message in -R (downloaded) mode.  It covers the panic
// body, the downloaded ("wasd") branch that writes the message straight to
// stderr, and the recover that repanics the samExit from exits.
func TestPanic(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, errb bytes.Buffer
	// A message whose type byte is > TMAX makes inmesg call
	// s.panic("inmesg").
	status := Run(Config{}, bytes.NewReader([]byte{0xff, 0, 0}), &out, &errb)
	if status != "abort" {
		t.Errorf("status = %q, want %q", status, "abort")
	}
	// -R startup set downloaded, so panic clears it and dprints to stderr,
	// and because it was downloaded it also writes the message straight to
	// stderr (C's fprint(2,...)): two copies.
	if n := strings.Count(errb.String(), "sam: panic: inmesg"); n != 2 {
		t.Errorf("panic message appeared %d times on stderr, want 2:\n%s", n, errb.String())
	}
}

// TestPanicReentrant checks that a re-entrant panic (panicking already set)
// returns to its caller without printing or exiting, mirroring C where the if
// is false and panic falls off the end.  It is unclear whether this is correct
// behavior but it is at least consistent with C.
func TestPanicReentrant(t *testing.T) {
	var out, errb bytes.Buffer
	s := newSam(strings.NewReader(""), &out, &errb)
	s.panicking = 1
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("re-entrant panic should return, got panic %v", r)
		}
	}()
	s.panic("again")
	if errb.Len() != 0 {
		t.Errorf("re-entrant panic wrote to stderr: %q", errb.String())
	}
}

// errWriter fails every write, modeling stderr breaking mid-panic.
type errWriter struct{}

func (errWriter) Write(p []byte) (int, error) { return 0, errors.New("write failed") }

// TestPanicWriteError covers C's setjmp(mainloop) in panic: the panic message's
// dprint goes through Write, which here fails and panics (syserror -> error_s
// -> hiccough -> mainloopJump).  panic recovers that and returns instead of
// letting it resume the command loop, so the rescue/exits at the end are
// skipped.
func TestPanicWriteError(t *testing.T) {
	var out bytes.Buffer
	s := newSam(strings.NewReader(""), &out, errWriter{})
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("a failed panic dprint should be recovered, got panic %v", r)
		}
	}()
	s.panic("boom")
	if s.rescuing != 0 {
		t.Errorf("rescue ran; expected the failed dprint to divert before it")
	}
}

// errCloser fails Close, exercising sam.c Close()'s syserror path.
type errCloser struct{}

func (errCloser) Close() error { return errors.New("close failed") }

// TestCloseError covers s.Close's error branch: a failed close routes through
// syserror -> error_s -> hiccough, which unwinds with mainloopJump.
func TestCloseError(t *testing.T) {
	var out, errb bytes.Buffer
	s := newSam(strings.NewReader(""), &out, &errb)
	defer func() {
		if _, ok := recover().(mainloopJump); !ok {
			t.Fatal("a failed Close should panic mainloopJump")
		}
	}()
	s.Close(errCloser{})
	t.Fatal("Close did not panic")
}

// TestStartup exercises the startup paths that the txtar cases don't reach:
// line mode with no file argument, and a terminal session whose input hits EOF
// at once (-> rescue).
func TestStartup(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{"line", Config{Line: true}}, // no files: opens a nameless file
		{"term", Config{}},           // downloaded startup, then EOF -> rescue
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			var out, errb bytes.Buffer
			// Empty input: line mode reaches EOF immediately; a
			// terminal session rescues on EOF.
			Run(tc.cfg, strings.NewReader(""), &out, &errb)
		})
	}
}

// TestQuoteName checks that the commands that take file names take back the
// name QuoteName gives, whatever blanks, backslashes, and tildes are in it: B
// and b (readflist), w (getname), and D (readflist again).  A name that begins
// with a directory called ~ is shown with ./ before it.
func TestQuoteName(t *testing.T) {
	names := []string{
		"plain", "a b", "two  spaces", " lead", "trail ",
		"dé jà", "~", "~/x", "~/a b", "~x", "a~",
	}
	if runtime.GOOS != "windows" {
		names = append(names, "tab\tx", `back\slash`, `end\`, `\`, `\ already`, `a\\ b`)
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			shown := name
			if name == "~" || strings.HasPrefix(name, "~/") {
				shown = "./" + name
			}
			if err := os.MkdirAll(filepath.Dir(name), 0777); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, []byte("old\n"), 0644); err != nil {
				t.Fatal(err)
			}
			q := QuoteName(name)
			in := "B " + q + "\n,p\nb " + q + "\n,c\nnew\n.\nw " + q + "\nD " + q + "\nn\n"
			var out, errb bytes.Buffer
			Run(Config{Line: true}, strings.NewReader(in), &out, &errb)
			if got, err := os.ReadFile(name); err != nil || string(got) != "new\n" {
				t.Errorf("w %s wrote %q, %v; want %q", q, got, err, "new\n")
			}
			want := " -. \n" + // the nameless file at the start
				" -. " + shown + "\n" + // B
				" -. " + shown + "\n" + // b
				shown + ": #4\n" + // w
				" -  \n" // n, after D
			if out.String() != "old\n" || errb.String() != want {
				t.Errorf("for %q, %q printed\n%q on standard output and\n%q on standard error; want\n%q and\n%q",
					name, in, out.String(), errb.String(), "old\n", want)
			}
		})
	}
}

// TestTildeName checks how a file's name is shown and how a typed name is read,
// with each home directory: what is shown, expanded, names the file.
func TestTildeName(t *testing.T) {
	if runtime.GOOS == "windows" {
		for _, c := range []struct {
			home, name, shown string
		}{
			{"C:/Users/u", "C:/Users/u/a.txt", "~/a.txt"},
			{"C:/Users/u", "c:/users/u/a.txt", "~/a.txt"},
			{"C:/Users/u", "C:/Users/u", "~"},
			{"C:/Users/u/", "C:/Users/u/a.txt", "~/a.txt"},
			{"C:/Users/u", "C:/Users/user/a.txt", "C:/Users/user/a.txt"},
			{"C:/Users/u", "D:/etc/passwd", "D:/etc/passwd"},
			{"C:/Users/u", "a.txt", "a.txt"},
			{"C:/Users/u", "~", "./~"},
			{"C:/Users/u", "~/a.txt", "./~/a.txt"},
			{"C:/Users/u", "~u/a.txt", "~u/a.txt"},
			{"C:/Users/u", "", ""},
			{"C:/", "C:/Windows/win.ini", "C:/Windows/win.ini"},
			{"", "C:/Windows/win.ini", "C:/Windows/win.ini"},
			{"home", "home/a.txt", "home/a.txt"},
		} {
			if got := tildename(c.name, c.home); got != c.shown {
				t.Errorf("tildename(%q, %q) = %q; want %q", c.name, c.home, got, c.shown)
			}
			if got := expandname(c.shown, c.home); c.name != "" && !pathEqual(cleanname(got), cleanname(c.name)) {
				t.Errorf("expandname(%q, %q) = %q; want a path to %q", c.shown, c.home, got, c.name)
			}
		}
		for _, c := range []struct{ home, name, want string }{
			{"C:/Users/u", "~/", "C:/Users/u"},
			{"C:/Users/u", `~\a\..\b`, "C:/Users/u/b"},
			{"C:/", "~/a.txt", "C:/a.txt"},
			{"C:/", "~", "C:/"},
		} {
			if got := expandname(c.name, c.home); got != c.want {
				t.Errorf("expandname(%q, %q) = %q; want %q", c.name, c.home, got, c.want)
			}
		}
		return
	}
	for _, c := range []struct {
		home, name, shown string
	}{
		{"/home/u", "/home/u/a.txt", "~/a.txt"},
		{"/home/u", "/home/u", "~"},
		{"/home/u/", "/home/u/a.txt", "~/a.txt"},
		{"/home/u", "/home/user/a.txt", "/home/user/a.txt"},
		{"/home/u", "/etc/passwd", "/etc/passwd"},
		{"/home/u", "a.txt", "a.txt"},
		{"/home/u", "~", "./~"},
		{"/home/u", "~/a.txt", "./~/a.txt"},
		{"/home/u", "~u/a.txt", "~u/a.txt"},
		{"/home/u", "", ""},
		{"/", "/etc/passwd", "/etc/passwd"},
		{"", "/etc/passwd", "/etc/passwd"},
		{"home", "home/a.txt", "home/a.txt"},
	} {
		if got := tildename(c.name, c.home); got != c.shown {
			t.Errorf("tildename(%q, %q) = %q; want %q", c.name, c.home, got, c.shown)
		}
		if got := expandname(c.shown, c.home); c.name != "" && cleanname(got) != c.name {
			t.Errorf("expandname(%q, %q) = %q; want a path to %q", c.shown, c.home, got, c.name)
		}
	}
	for _, c := range []struct{ home, name, want string }{
		{"/home/u", "~/", "/home/u"},
		{"/home/u", "~/a/../b", "/home/u/b"},
		{"/", "~/a.txt", "/a.txt"},
		{"/", "~", "/"},
	} {
		if got := expandname(c.name, c.home); got != c.want {
			t.Errorf("expandname(%q, %q) = %q; want %q", c.name, c.home, got, c.want)
		}
	}
}

// TestSplitLine checks how SplitLine parses trailing line and column
// references.
func TestSplitLine(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []LineRef
	}{
		{"foo.go:12", []LineRef{{"foo.go", 12}}},
		{"foo.go:12:", []LineRef{{"foo.go", 12}}},
		{"foo.go:12:3", []LineRef{{"foo.go", 12}, {"foo.go:12", 3}}},
		{"foo.go:12:3:", []LineRef{{"foo.go", 12}, {"foo.go:12", 3}}},
		{"foo.go:0", []LineRef{{"foo.go", 0}}},
		{"a:b:12:3:", []LineRef{{"a:b", 12}, {"a:b:12", 3}}},
		{"a:b:12", []LineRef{{"a:b", 12}}},
		{"dir/foo:7", []LineRef{{"dir/foo", 7}}},
		{"foo.go:2147483647", []LineRef{{"foo.go", 2147483647}}},
		{"foo.go:2147483648", nil},
		{"foo.go:12::", nil},
		{"foo.go:", nil},
		{"foo.go:abc", nil},
		{"foo.go:-1", nil},
		{"foo.go:+1", nil},
		{":12", nil},
		{"/:12", nil},
		{"./:12", nil},
		{"dir/:12", nil},
		{"dir/:12:3", []LineRef{{"dir/:12", 3}}},
		{"plain", nil},
		{"", nil},
	} {
		if got := SplitLine(c.in); !slices.Equal(got, c.want) {
			t.Errorf("SplitLine(%q) = %v; want %v", c.in, got, c.want)
		}
	}
}

// TestCd exercises a bare cd (which targets $HOME) deterministically by making
// $HOME the current directory, so the working directory does not actually move.
func TestCd(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("input", []byte("alpha\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	Run(Config{Line: true, Files: []string{"input"}}, strings.NewReader("cd\n,p\n"), &out, &errb)
}

// TestCdThroughSymlink checks that starting inside a symlinked directory (with
// $PWD set to the symlink path) still shortens open file names consistently
// after cd.
func TestCdThroughSymlink(t *testing.T) {
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	realDir := filepath.Join(root, "real")
	subDir := filepath.Join(realDir, "sub")
	linkDir := filepath.Join(root, "link")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "top.txt"), []byte("top\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "inner.txt"), []byte("inner\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Chdir(linkDir)
	t.Setenv("HOME", root)
	var out, errb bytes.Buffer
	cmds := "cd sub\nb inner.txt\nf\ncd ..\nb top.txt\nf\n"
	Run(Config{Line: true, Files: []string{"top.txt", "sub/inner.txt"}}, strings.NewReader(cmds), &out, &errb)
	stderr := errb.String()
	if !strings.Contains(stderr, " -. inner.txt\n") || !strings.HasSuffix(stderr, " -. top.txt\n") {
		t.Errorf("cd through symlink failed to shorten names; stderr:\n%s", stderr)
	}
}

// TestShellWait checks that Config.ShellWait wraps every shell command (!, <,
// >, |, and B <), passes its environment variables to the child, and calls done
// even when starting the shell fails.
func TestShellWait(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("a.txt", []byte("hi\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var calls, active int
	hook := func() ([]string, func()) {
		calls++
		active++
		tok := "tok" + strconv.Itoa(calls)
		return []string{"GAMGEE_TEST_TOKEN=" + tok}, func() { active-- }
	}
	in := strings.Join([]string{
		`!printf 'bang=%s\n' "$GAMGEE_TEST_TOKEN"`,
		`<printf 'lt=%s\n' "$GAMGEE_TEST_TOKEN"`,
		`,|printf 'pipe=%s:%s\n' "$GAMGEE_TEST_TOKEN" "$(cat)"`,
		`,p`,
		`,>printf 'gt=%s:%s\n' "$GAMGEE_TEST_TOKEN" "$(cat)"`,
		`B <printf '%s\n' a.txt`,
		`q`,
		``,
	}, "\n")
	want := "bang=tok1\npipe=tok3:lt=tok2\ngt=tok4:pipe=tok3:lt=tok2\n"
	if runtime.GOOS == "windows" {
		in = strings.Join([]string{
			`!echo bang=%GAMGEE_TEST_TOKEN%`,
			`<echo lt=%GAMGEE_TEST_TOKEN%`,
			`,|cmd /v:on /c "set /p line=&echo pipe=%GAMGEE_TEST_TOKEN%:!line!"`,
			`,p`,
			`,>cmd /v:on /c "set /p line=&echo gt=%GAMGEE_TEST_TOKEN%:!line!"`,
			`B <echo a.txt`,
			`q`,
			``,
		}, "\n")
	}
	var out, errb bytes.Buffer
	Run(Config{Line: true, ShellWait: hook}, strings.NewReader(in), &out, &errb)
	if calls != 5 || active != 0 {
		t.Fatalf("ShellWait calls=%d active=%d, want 5 and 0", calls, active)
	}
	if out.String() != want {
		t.Errorf("stdout = %q, want %q (stderr=%q)", out.String(), want, errb.String())
	}

	// Failing to start the shell still calls done when error(Efork) unwinds.
	out.Reset()
	errb.Reset()
	Run(Config{Line: true, Shell: filepath.Join(dir, "no-such-shell"), ShellWait: hook},
		strings.NewReader(">true\n<true\n!true\n"), &out, &errb)
	if calls != 8 || active != 0 {
		t.Errorf("after failed shells: calls=%d active=%d, want 8 and 0", calls, active)
	}
}

// TestRegexpDeepNesting checks that deeply nested parenthesized regular
// expressions do not panic with operator or operand stack overflow.
func TestRegexpDeepNesting(t *testing.T) {
	t.Chdir(t.TempDir())
	// 25 nested parens overflows the original NSTACK=20 operator stack.
	deepOps := strings.Repeat("(", 25) + "abc" + strings.Repeat(")", 25)
	// 25 nested "a(..." overflows the original NSTACK=20 operand stack.
	deepAnds := strings.Repeat("a(", 25) + "b" + strings.Repeat(")", 25)
	// Exceeding NPROG must report an error, not panic.
	huge := strings.Repeat("(", 600) + "a" + strings.Repeat(")", 600)

	text := strings.Repeat("a", 25) + "b abc\n"
	in := "a\n" + text + ".\n" +
		"/" + deepOps + "/p\n" +
		"/" + deepAnds + "/p\n" +
		"/" + huge + "/\n" +
		"q\n"
	var out, errb bytes.Buffer
	status := Run(Config{Line: true}, strings.NewReader(in), &out, &errb)
	if status != "0" && status != "" {
		t.Fatalf("status = %q, stderr = %q", status, errb.String())
	}
	if strings.Contains(errb.String(), "panic:") {
		t.Fatalf("unexpected panic in stderr: %q", errb.String())
	}
	wantOut := "abc" + strings.Repeat("a", 25) + "b"
	if out.String() != wantOut {
		t.Errorf("stdout = %q, want %q (stderr=%q)", out.String(), wantOut, errb.String())
	}
	if !strings.Contains(errb.String(), "?string too long") {
		t.Errorf("expected ?string too long for huge regexp, got stderr %q", errb.String())
	}
}

// TestParseDefcmdNoPanic checks that a command with a default subcommand
// (x, y, g, v, X, Y) immediately before '}' inside a brace block reports a
// syntax error rather than panicking with "defcmd".
func TestParseDefcmdNoPanic(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, cmd := range []string{
		"{ x/a/ }\n",
		"{ y/a/ }\n",
		"{ g/a/ }\n",
		"{ v/a/ }\n",
		"{ X }\n",
		"{ Y/a/ }\n",
	} {
		var out, errb bytes.Buffer
		status := Run(Config{Line: true}, strings.NewReader("a\nabc\n.\n"+cmd+"q\n"), &out, &errb)
		if status != "0" && status != "" {
			t.Errorf("%q: status = %q, stderr = %q", cmd, status, errb.String())
		}
		if strings.Contains(errb.String(), "panic:") {
			t.Errorf("%q panicked: %q", cmd, errb.String())
		}
		if !strings.Contains(errb.String(), "?") {
			t.Errorf("%q: expected syntax error in stderr, got %q", cmd, errb.String())
		}
	}
}

// TestBraceAddressNoCurrentFile checks that a file-addressed brace group works
// when there is no current file instead of dereferencing a nil *File.
func TestBraceAddressNoCurrentFile(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("a.txt", []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("b.txt", []byte("beta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := "B a.txt b.txt\nD b.txt\n\"a.txt\"{\n,p\n}\nq\n"
	var out, errb bytes.Buffer
	status := Run(Config{Line: true}, strings.NewReader(in), &out, &errb)
	if status != "0" && status != "" {
		t.Fatalf("status = %q, stderr = %q", status, errb.String())
	}
	if got, want := out.String(), "alpha\n"; got != want {
		t.Errorf("stdout = %q, want %q (stderr=%q)", got, want, errb.String())
	}
}

// TestTidyDotSafety checks that tidy's pending dot/mark adjustments are cleared
// on error and stay in bounds when another command edits or closes the file in
// the same brace group.
func TestTidyDotSafety(t *testing.T) {
	t.Run("cleared on hiccough", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if err := os.WriteFile("a.txt", []byte("hello   \n"), 0o644); err != nil {
			t.Fatal(err)
		}
		in := strings.Join([]string{
			"B a.txt",
			"o trim",
			",",
			"{",
			"w",
			"d", // fails with ?changes not in sequence after w logged trim
			"}",
			",d",
			"=",
			"d",
			"q",
			"",
		}, "\n")
		var out, errb bytes.Buffer
		status := Run(Config{Line: true}, strings.NewReader(in), &out, &errb)
		if status != "0" && status != "" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
		if strings.Contains(errb.String(), "panic:") {
			t.Fatalf("unexpected panic in stderr: %q", errb.String())
		}
		if !strings.Contains(errb.String(), "1; #0\n") {
			t.Fatalf("dot corrupted after failed tidy: stderr = %q", errb.String())
		}
	})

	t.Run("clamped when later edit shrinks file", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if err := os.WriteFile("a.txt", []byte("hello   \nworld\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		in := strings.Join([]string{
			"B a.txt",
			"o trim",
			",",
			"{",
			"w",
			"2d", // valid sequence after line 1 trim, shrinks buffer below tidy's moved dot
			"}",
			"=",
			"d",
			"q",
			"",
		}, "\n")
		var out, errb bytes.Buffer
		status := Run(Config{Line: true}, strings.NewReader(in), &out, &errb)
		if status != "0" && status != "" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
		if strings.Contains(errb.String(), "panic:") {
			t.Fatalf("unexpected panic in stderr: %q", errb.String())
		}
	})
}

// TestJumpOverflow checks that huge negative counts to j (such as math.MinInt
// or math.MaxInt from a non-zero index) clamp to the end of the jump list
// instead of overflowing s.jumpIdx-n into a negative slice index.
func TestJumpOverflow(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("a.txt", []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := strings.Join([]string{
		"B a.txt:1",
		"B a.txt:2",
		"B a.txt:3",
		"j2",
		"j-9223372036854775808",
		"p",
		"j1",
		"j-9223372036854775807",
		"p",
		"q",
		"",
	}, "\n")
	var out, errb bytes.Buffer
	status := Run(Config{Line: true}, strings.NewReader(in), &out, &errb)
	if status != "0" && status != "" {
		t.Fatalf("status = %q, stderr = %q", status, errb.String())
	}
	if out.String() != "three\nthree\n" {
		t.Errorf("stdout = %q, want %q", out.String(), "three\nthree\n")
	}
}

// TestOpenDirEdgeCases covers directory-open edge cases that txtar scripts
// cannot express directly: directory-only startup, -l with an extra directory,
// symbolic links to directories, a menu entry that becomes a directory before
// loading, rescue restoration when a directory replaced the file on disk, and
// B . / B ~.
func TestOpenDirEdgeCases(t *testing.T) {
	t.Run("startup directory only", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.Mkdir("doc", 0o777); err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		Run(Config{Line: true, Files: []string{"doc/"}}, strings.NewReader("n\nw\n"), &out, &errb)
		want := "?warning: can't open \"doc\": Is a directory\n?no current file\n"
		if errb.String() != want {
			t.Errorf("stderr = %q, want %q", errb.String(), want)
		}
	})

	t.Run("session startup skips directory", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.Mkdir("doc", 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("a.txt", []byte("alpha\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		sess := filepath.Join(dir, "s.toml")
		var out, errb bytes.Buffer
		Run(Config{Line: true, Files: []string{"a.txt"}}, strings.NewReader("S "+sess+"\nq\n"), &out, &errb)

		out.Reset()
		errb.Reset()
		Run(Config{Line: true, Load: sess, Files: []string{"doc/"}}, strings.NewReader("n\nq\n"), &out, &errb)
		stderr := errb.String()
		if !strings.Contains(stderr, "?warning: can't open \"doc\": Is a directory\n") {
			t.Errorf("stderr = %q, want directory warning", stderr)
		}
		if strings.Contains(stderr, " doc\n") {
			t.Errorf("directory added to menu: stderr = %q", stderr)
		}
	})

	t.Run("symlink to directory and dot/tilde", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.Mkdir("doc", 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("doc", "doclink"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("a.txt", []byte("alpha\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		in := "B doclink\ne doclink\nr doclink\nB .\nB ~\nn\n,p\n"
		var out, errb bytes.Buffer
		Run(Config{Line: true, Files: []string{"a.txt"}}, strings.NewReader(in), &out, &errb)
		if out.String() != "alpha\n" {
			t.Errorf("stdout = %q, want %q", out.String(), "alpha\n")
		}
		stderr := errb.String()
		if n := strings.Count(stderr, "?can't open \"doclink\": Is a directory\n"); n != 3 {
			t.Errorf("expected 3 doclink errors, got %d; stderr = %q", n, stderr)
		}
		if n := strings.Count(stderr, "?can't open \"~\": Is a directory\n"); n != 2 {
			t.Errorf("expected 2 ~ errors (B . and B ~), got %d; stderr = %q", n, stderr)
		}
		if strings.Contains(stderr, " doclink\n") {
			t.Errorf("doclink added to menu: stderr = %q", stderr)
		}
	})

	t.Run("unread entry becomes directory before load", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.WriteFile("a.txt", []byte("alpha\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// later does not exist when added unread via B later a.txt, then
		// becomes a directory before b later tries to load it.
		in := "B later a.txt\n!mkdir later\nb later\n"
		var out, errb bytes.Buffer
		Run(Config{Line: true}, strings.NewReader(in), &out, &errb)
		stderr := errb.String()
		if !strings.Contains(stderr, "?can't open \"later\": Is a directory\n") {
			t.Errorf("stderr = %q, want directory error", stderr)
		}
		if strings.Contains(stderr, "internal read error") {
			t.Errorf("unexpected internal read error: stderr = %q", stderr)
		}
	})

	t.Run("rescue restores when path became directory", func(t *testing.T) {
		dir := t.TempDir()
		saveDir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.WriteFile("work.txt", []byte("disk\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		// Save unwritten changes via an explicit rescue.
		s := newSam(strings.NewReader(""), &out, &errb)
		s.savedir = saveDir
		s.getcurwd()
		f := s.newfile()
		s.logsetname(f, []rune("work.txt"))
		s.seq++
		s.current(f)
		s.load(f)
		s.loginsert(f, f.b.nc(), []rune("unsaved\n"))
		s.fileupdate(f, false, false)
		s.seq++
		s.rescue()

		// Replace work.txt on disk with a directory.
		if err := os.Remove("work.txt"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir("work.txt", 0o777); err != nil {
			t.Fatal(err)
		}

		// Restoring must still recover the saved text instead of aborting.
		out.Reset()
		errb.Reset()
		Run(Config{Line: true, SaveDir: saveDir, Restore: true},
			strings.NewReader("b work.txt\n,p\nq\nq\n"), &out, &errb)
		if out.String() != "disk\nunsaved\n" {
			t.Errorf("restored text = %q, want %q (stderr = %q)", out.String(), "disk\nunsaved\n", errb.String())
		}
	})
}

type failReader struct {
	chunks [][]byte
	err    error
}

func (r *failReader) Read(p []byte) (int, error) {
	if len(r.chunks) > 0 {
		n := copy(p, r.chunks[0])
		r.chunks = r.chunks[1:]
		return n, nil
	}
	return 0, r.err
}

// TestReadErrors verifies that bufload and readio report the OS read error
// instead of Ebufload or silently truncating, while closing a shell pipe
// (s.ioC == nil) breaks cleanly so shell stop/interrupt handling takes over.
func TestReadErrors(t *testing.T) {
	t.Run("bufload reports OS error", func(t *testing.T) {
		var errb bytes.Buffer
		s := newSam(strings.NewReader(""), io.Discard, &errb)
		var raw int
		completed := s.protect(func() {
			s.bufload(&Buffer{}, 0, &failReader{err: syscall.EIO}, &raw, nil)
		})
		if completed {
			t.Fatal("bufload completed, want read error")
		}
		want := fmt.Sprintf("read: ?I/O error: %q\n", s.oserr(syscall.EIO))
		if errb.String() != want {
			t.Errorf("stderr = %q, want %q", errb.String(), want)
		}
	})

	t.Run("readio reports OS error and rolls back", func(t *testing.T) {
		var errb bytes.Buffer
		s := newSam(strings.NewReader(""), io.Discard, &errb)
		f := s.newfile()
		f.unread = false
		s.bufinsert(&f.b, 0, []rune("keep\n"))
		s.seq = 1
		f.cleanseq = 0
		s.addr = Address{r: Range{0, f.b.nc()}, f: f}
		s.ioR = &failReader{chunks: [][]byte{[]byte("partial\n")}, err: syscall.EIO}
		// Non-nil ioC marks a file read rather than a shell pipe.
		s.ioC = io.NopCloser(nil)
		completed := s.protect(func() {
			s.logdelete(f, 0, f.b.nc())
			s.readio(f, false, false, nil)
		})
		if completed {
			t.Fatal("readio completed, want read error")
		}
		want := fmt.Sprintf("read: ?I/O error: %q\n", s.oserr(syscall.EIO))
		if errb.String() != want {
			t.Errorf("stderr = %q, want %q", errb.String(), want)
		}
		if got := string(f.b.c); got != "keep\n" {
			t.Errorf("buffer = %q, want %q after rollback", got, "keep\n")
		}
	})

	t.Run("closed shell pipe breaks without I/O error", func(t *testing.T) {
		var errb bytes.Buffer
		s := newSam(strings.NewReader(""), io.Discard, &errb)
		var raw int
		s.ioC = nil
		if n, _ := s.bufload(&Buffer{}, 0, &failReader{chunks: [][]byte{[]byte("hi")}, err: os.ErrClosed}, &raw, nil); n != 2 {
			t.Errorf("bufload n = %d, want 2", n)
		}
		f := s.newfile()
		f.unread = false
		s.seq = 1
		s.addr = Address{r: Range{0, 0}, f: f}
		s.ioR = &failReader{chunks: [][]byte{[]byte("hi")}, err: os.ErrClosed}
		s.ioC = nil
		if n := s.readio(f, false, false, nil); n != 2 {
			t.Errorf("readio n = %d, want 2", n)
		}
		if errb.Len() != 0 {
			t.Errorf("unexpected stderr = %q", errb.String())
		}
	})
}

// TestFailedEditRollback verifies that a failed command containing e restores
// cleanseq, disk metadata, and closeok so subsequent edits remain dirty for
// rescue and quit, external disk edits still trigger the overwrite warning, and
// even a no-op e on an empty buffer rolls back cleanly.
func TestFailedEditRollback(t *testing.T) {
	t.Run("rescue and overwrite protection after failed group", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.WriteFile("a", []byte("old\n"), 0o666); err != nil {
			t.Fatal(err)
		}

		// Step 1: edit a, fail a group containing e, edit again, and verify
		// savelist still includes the buffer.
		var out, errb bytes.Buffer
		s := newSam(strings.NewReader("a/X/\n{\ne\n999p\n}\na/Y/\n"), &out, &errb)
		s.getcurwd()
		f := s.newfile()
		s.logsetname(f, []rune("a"))
		s.seq++
		s.current(f)
		for {
			if s.protect(func() { s.cmdloop() }) {
				break
			}
		}
		if got := string(f.b.c); got != "XYold\n" {
			t.Fatalf("buffer = %q, want %q", got, "XYold\n")
		}
		if !fileisdirty(f) || !f.mod {
			t.Fatalf("dirty=%v mod=%v, want both true (seq=%d cleanseq=%d)", fileisdirty(f), f.mod, f.seq, f.cleanseq)
		}
		files, _, _ := s.savelist()
		if len(files) != 1 || files[0] != f {
			t.Fatalf("savelist() = %v, want [%v]", files, f)
		}

		// S/L must record the modified buffer and L must warn before replacing it.
		s.inbr = bufio.NewReader(strings.NewReader("S snapshot\nL snapshot\nL snapshot\n,p\n"))
		s.eof = false
		s.linep = 0
		s.line[0] = 0
		out.Reset()
		errb.Reset()
		for {
			if s.protect(func() { s.cmdloop() }) {
				break
			}
		}
		if !strings.Contains(errb.String(), "?changed files") {
			t.Errorf("expected ?changed files on first L, got stderr %q", errb.String())
		}
		if got := out.String(); got != "XYold\n" {
			t.Errorf("after L snapshot: ,p = %q, want %q", got, "XYold\n")
		}
		f = s.curfile

		// Step 2: modify a externally, run another failing group containing e,
		// then write; w must warn and preserve the external edit.
		if err := os.WriteFile("a", []byte("external\n"), 0o666); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(10 * time.Second)
		if err := os.Chtimes("a", future, future); err != nil {
			t.Fatal(err)
		}
		s.inbr = bufio.NewReader(strings.NewReader("{\ne\n999p\n}\nw\n"))
		s.eof = false
		s.linep = 0
		s.line[0] = 0
		errb.Reset()
		for {
			if s.protect(func() { s.cmdloop() }) {
				break
			}
		}
		if !strings.Contains(errb.String(), "write might change good version") {
			t.Errorf("expected overwrite warning, got stderr %q", errb.String())
		}
		gotDisk, err := os.ReadFile("a")
		if err != nil {
			t.Fatal(err)
		}
		if string(gotDisk) != "external\n" {
			t.Errorf("disk = %q, want %q preserved", string(gotDisk), "external\n")
		}
	})

	t.Run("failed e on empty buffer restores dirty state", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.WriteFile("a", []byte("old\n"), 0o666); err != nil {
			t.Fatal(err)
		}

		var out, errb bytes.Buffer
		s := newSam(strings.NewReader(",d\n"), &out, &errb)
		s.getcurwd()
		f := s.newfile()
		s.logsetname(f, []rune("a"))
		s.seq++
		s.current(f)
		for {
			if s.protect(func() { s.cmdloop() }) {
				break
			}
		}
		if err := os.WriteFile("a", nil, 0o666); err != nil {
			t.Fatal(err)
		}
		s.inbr = bufio.NewReader(strings.NewReader("{\ne\n999p\n}\nP\nD\n"))
		s.eof = false
		s.linep = 0
		s.line[0] = 0
		errb.Reset()
		for {
			if s.protect(func() { s.cmdloop() }) {
				break
			}
		}
		if !fileisdirty(f) || !f.mod {
			t.Errorf("after failed empty e: dirty=%v mod=%v, want both true", fileisdirty(f), f.mod)
		}
		if !strings.Contains(errb.String(), "'-. a\n") {
			t.Errorf("expected dirty menu line from P, got stderr %q", errb.String())
		}
		if !strings.Contains(errb.String(), `?changes to "a"`) {
			t.Errorf("expected ?changes to warning from D, got stderr %q", errb.String())
		}
	})
}

// TestWriteOverwriteOlderMtimeAndSize checks that writef compares the full disk
// record (including older timestamps and size changes with an unchanged
// timestamp) rather than only checking whether mtime advanced.
func TestWriteOverwriteOlderMtimeAndSize(t *testing.T) {
	cases := []struct {
		name      string
		overwrite func(t *testing.T, path string, origMtime time.Time)
	}{
		{
			name: "older mtime same inode",
			overwrite: func(t *testing.T, path string, _ time.Time) {
				if err := os.WriteFile(path, []byte("external-content\n"), 0o666); err != nil {
					t.Fatal(err)
				}
				older := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
				if err := os.Chtimes(path, older, older); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "same mtime different size same inode",
			overwrite: func(t *testing.T, path string, origMtime time.Time) {
				if err := os.WriteFile(path, []byte("external-content\n"), 0o666); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, origMtime, origMtime); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			t.Setenv("HOME", dir)
			if err := os.WriteFile("a", []byte("old\n"), 0o666); err != nil {
				t.Fatal(err)
			}
			fi, err := os.Stat("a")
			if err != nil {
				t.Fatal(err)
			}
			origMtime := fi.ModTime()

			var out, errb bytes.Buffer
			s := newSam(strings.NewReader("a/X/\n"), &out, &errb)
			s.getcurwd()
			f := s.newfile()
			s.logsetname(f, []rune("a"))
			s.seq++
			s.current(f)
			for {
				if s.protect(func() { s.cmdloop() }) {
					break
				}
			}

			tc.overwrite(t, "a", origMtime)

			// First write must warn and leave external-content intact.
			s.inbr = bufio.NewReader(strings.NewReader("w\n"))
			s.eof = false
			s.linep = 0
			s.line[0] = 0
			errb.Reset()
			for {
				if s.protect(func() { s.cmdloop() }) {
					break
				}
			}
			if !strings.Contains(errb.String(), "write might change good version") {
				t.Errorf("first w: expected overwrite warning, got stderr %q", errb.String())
			}
			gotDisk, err := os.ReadFile("a")
			if err != nil {
				t.Fatal(err)
			}
			if string(gotDisk) != "external-content\n" {
				t.Errorf("first w overwrote disk: got %q, want %q", string(gotDisk), "external-content\n")
			}

			// Second write confirms and overwrites with the buffer.
			s.inbr = bufio.NewReader(strings.NewReader("w\n"))
			s.eof = false
			s.linep = 0
			s.line[0] = 0
			errb.Reset()
			for {
				if s.protect(func() { s.cmdloop() }) {
					break
				}
			}
			if strings.Contains(errb.String(), "write might change good version") {
				t.Errorf("second w: unexpected warning %q", errb.String())
			}
			gotDisk, err = os.ReadFile("a")
			if err != nil {
				t.Fatal(err)
			}
			if string(gotDisk) != "Xold\n" {
				t.Errorf("second w: disk = %q, want %q", string(gotDisk), "Xold\n")
			}
		})
	}
}

// TestRegexpClassMaxRune checks that a literal U+10FFFF (utf8.MaxRune) inside a
// regular expression character class does not collide with the internal range
// sentinel and panic in classmatch, and that quoted range endpoints work.
func TestRegexpClassMaxRune(t *testing.T) {
	maxStr := string(utf8.MaxRune)
	cases := []struct {
		name   string
		script string
		input  string
		want   string
	}{
		{
			name:   "literal max rune no match",
			script: "s/[" + maxStr + "]/X/",
			input:  "a\n",
			want:   "a\n",
		},
		{
			name:   "literal max rune match",
			script: "s/[" + maxStr + "]/X/",
			input:  maxStr + "\n",
			want:   "X\n",
		},
		{
			name:   "negated max rune class",
			script: "s/[^" + maxStr + "]/X/",
			input:  "a" + maxStr + "\n",
			want:   "X" + maxStr + "\n",
		},
		{
			name:   "range ending at max rune",
			script: "s/[a-" + maxStr + "]/X/g",
			input:  "0" + maxStr + "\n",
			want:   "0X\n",
		},
		{
			name:   "backward search with max rune class",
			script: "?[" + maxStr + "]?c/X/",
			input:  "a" + maxStr + "b\n",
			want:   "aXb\n",
		},
		{
			name:   "quoted range endpoint",
			script: `s/[\--0]/X/g`,
			input:  "-./01\n",
			want:   "XXXX1\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			status := Run(Config{
				Stream:  true,
				Scripts: []ScriptSource{{Value: tc.script}},
			}, strings.NewReader(tc.input), &out, &errb)
			if status != "0" {
				t.Fatalf("status = %q, stderr = %q", status, errb.String())
			}
			if out.String() != tc.want {
				t.Errorf("got %q, want %q", out.String(), tc.want)
			}
		})
	}
}

type failingWriteCloser struct {
	f        *os.File
	writeErr error
	closeErr error
	closes   int
}

func (w *failingWriteCloser) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		if len(p) > 4 {
			p = p[:4]
		}
		n, _ := w.f.Write(p)
		return n, w.writeErr
	}
	return w.f.Write(p)
}

func (w *failingWriteCloser) Close() error {
	w.closes++
	err := w.f.Close()
	if w.closeErr != nil {
		return w.closeErr
	}
	return err
}

// TestWriteFailureMarksDirty checks that a w that fails during Write or Close
// after truncating the file marks the buffer dirty (even if it was clean or
// had o trim enabled), prevents checkdisk from reloading the truncated file,
// does not double-close, and allows a subsequent retry w without a spurious
// overwrite warning.
func TestWriteFailureMarksDirty(t *testing.T) {
	cases := []struct {
		name     string
		initial  string
		setupCmd string
		writeErr error
		closeErr error
	}{
		{
			name:     "clean buffer write error",
			initial:  "hello world\nsecond line\n",
			writeErr: errors.New("file too large"),
		},
		{
			name:     "clean buffer with trim write error",
			initial:  "hello   \nsecond line\n",
			setupCmd: "o trim\n",
			writeErr: errors.New("no space left on device"),
		},
		{
			name:     "dirty buffer close error",
			initial:  "hello world\n",
			setupCmd: "a/changed/\n",
			closeErr: errors.New("disk quota exceeded"),
		},
		{
			name:     "clean buffer close error",
			initial:  "hello world\n",
			closeErr: errors.New("disk quota exceeded"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			t.Setenv("HOME", dir)
			if err := os.WriteFile("a.txt", []byte(tc.initial), 0o666); err != nil {
				t.Fatal(err)
			}

			var out, errb bytes.Buffer
			s := newSam(strings.NewReader(tc.setupCmd), &out, &errb)
			s.getcurwd()
			f := s.newfile()
			s.logsetname(f, []rune("a.txt"))
			s.seq++
			s.current(f)
			runCmds := func(cmds string) {
				s.inbr = bufio.NewReader(strings.NewReader(cmds))
				s.eof = false
				s.linep = 0
				s.line[0] = 0
				for {
					if s.protect(func() { s.cmdloop() }) {
						break
					}
				}
			}
			// Load file and run setup commands.
			runCmds("1\n" + tc.setupCmd)
			wantText := string(f.b.c)

			var fw *failingWriteCloser
			s.openWrite = func(name string) (io.WriteCloser, error) {
				fd, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
				if err != nil {
					return nil, err
				}
				fw = &failingWriteCloser{f: fd, writeErr: tc.writeErr, closeErr: tc.closeErr}
				return fw, nil
			}

			errb.Reset()
			runCmds("w\n")
			if fw == nil {
				t.Fatal("openWrite hook was not called")
			}
			if fw.closes != 1 {
				t.Errorf("Close called %d times, want 1", fw.closes)
			}
			if !fileisdirty(f) || !f.mod {
				t.Errorf("after failed w: fileisdirty=%v f.mod=%v, want both true", fileisdirty(f), f.mod)
			}
			if f.closeok {
				t.Errorf("after failed w: f.closeok=true, want false")
			}

			// checkdisk must not reload the truncated file over the buffer.
			errb.Reset()
			s.checkdisk()
			if string(f.b.c) != wantText {
				t.Errorf("checkdisk overwrote buffer: got %q, want %q", string(f.b.c), wantText)
			}

			// First q must warn about changed files instead of exiting.
			errb.Reset()
			runCmds("q\n")
			if !strings.Contains(errb.String(), "changed files") {
				t.Errorf("q after failed w: stderr = %q, want changed files warning", errb.String())
			}

			// Retry w with real file writes must succeed without Wdate warning.
			s.openWrite = nil
			errb.Reset()
			runCmds("w\n")
			if strings.Contains(errb.String(), "write might change good version") {
				t.Errorf("retry w: unexpected overwrite warning %q", errb.String())
			}
			if fileisdirty(f) || f.mod {
				t.Errorf("after retry w: fileisdirty=%v f.mod=%v, want both false", fileisdirty(f), f.mod)
			}
		})
	}
}

// TestBackwardRegexpNestedClosure verifies that backward searches with nested
// empty closures deduplicate across the whole thread list (like forward
// searches) instead of overflowing NLIST.
func TestBackwardRegexpNestedClosure(t *testing.T) {
	for _, script := range []string{
		"$\n-/((a*)*)*/\np\n",
		"$\n?((a*)*)*?\np\n",
	} {
		var out, errb bytes.Buffer
		status := Run(Config{
			Stream:  true,
			NoPrint: true,
			Scripts: []ScriptSource{{Value: script}},
		}, strings.NewReader("ac\n"), &out, &errb)
		if status != "0" {
			t.Errorf("script %q: status = %q, stderr = %q", script, status, errb.String())
		}
		if strings.Contains(errb.String(), "overflow") {
			t.Errorf("script %q overflowed: stderr = %q", script, errb.String())
		}
	}
}

// TestUndoInCompoundCommand verifies that u is rejected inside brace groups and
// x/y loops (preventing flushmerge panics and stale-range corruption) while
// still working in X and g commands.
func TestUndoInCompoundCommand(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	var lines strings.Builder
	for i := 1; i <= 5; i++ {
		lines.WriteString(strconv.Itoa(i))
		lines.WriteByte('\n')
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(name, []byte(lines.String()), 0o666); err != nil {
			t.Fatal(err)
		}
	}

	// Brace groups with an edit followed by u (across two files and within
	// one file) and x loops with u must fail and roll back cleanly.
	cases := []struct {
		name    string
		files   []string
		script  string
		wantOut string
		wantErr string
	}{
		{
			name:    "brace two files",
			files:   []string{"a.txt", "b.txt"},
			script:  "1d\n{\n1d\nu\nb b.txt\n1d\n}\nb a.txt\n,p\nq\nq\n",
			wantOut: "2\n3\n4\n5\n",
			wantErr: "u is not allowed inside a brace group or x/y loop",
		},
		{
			name:    "brace same file",
			files:   []string{"a.txt"},
			script:  "1d\n{\n1d\nu\n3d\n}\n,p\nq\nq\n",
			wantOut: "2\n3\n4\n5\n",
			wantErr: "u is not allowed inside a brace group or x/y loop",
		},
		{
			name:    "x loop",
			files:   []string{"a.txt"},
			script:  "1d\n,x/./ u\n,p\nq\nq\n",
			wantOut: "2\n3\n4\n5\n",
			wantErr: "u is not allowed inside a brace group or x/y loop",
		},
		{
			name:    "X loop allowed",
			files:   []string{"a.txt"},
			script:  "1d\nX/a\\.txt/ u\n,p\nq\n",
			wantOut: "1\n2\n3\n4\n5\n",
		},
		{
			name:    "g command allowed",
			files:   []string{"a.txt"},
			script:  "1d\n,g/2/ u\n,p\nq\n",
			wantOut: "1\n2\n3\n4\n5\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			status := Run(Config{Line: true, Files: tc.files}, strings.NewReader(tc.script), &out, &errb)
			if status != "0" {
				t.Fatalf("status = %q, stderr = %q", status, errb.String())
			}
			if out.String() != tc.wantOut {
				t.Errorf("stdout = %q, want %q (stderr=%q)", out.String(), tc.wantOut, errb.String())
			}
			if tc.wantErr != "" && !strings.Contains(errb.String(), tc.wantErr) {
				t.Errorf("stderr = %q, want substring %q", errb.String(), tc.wantErr)
			}
			if tc.wantErr == "" && strings.Contains(errb.String(), "?") {
				t.Errorf("unexpected error in stderr: %q", errb.String())
			}
		})
	}
}

// TestWriteNewFileMessage verifies that w reports (new file) based on whether
// the target path being written exists, not the buffer's current name.
func TestWriteNewFileMessage(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("a", []byte("alpha\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("d", []byte("delta\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	status := Run(Config{Line: true, Files: []string{"a"}}, strings.NewReader("w b\nf c\nw d\nq\nq\n"), &out, &errb)
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, errb.String())
	}
	got := errb.String()
	if !strings.Contains(got, "b: (new file) #6\n") {
		t.Errorf("w b missing (new file):\n%s", got)
	}
	if strings.Contains(got, "d: (new file)") || !strings.Contains(got, "d: #6\n") {
		t.Errorf("w d wrongly reported (new file):\n%s", got)
	}
}

func TestCoreAuditRegressions(t *testing.T) {
	t.Run("strrune_nul_no_panic", func(t *testing.T) {
		if got := strrune([]rune("([{"), 0); got != -1 {
			t.Fatalf("strrune(..., 0) = %d, want -1", got)
		}
		s := newSam(strings.NewReader(""), io.Discard, io.Discard)
		f := s.newfile()
		s.bufinsert(&f.b, 0, []rune{'a', 0, 'b'})
		s.doubleclick(f, 1) // must not panic
	})

	t.Run("X_reentrant_loops", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		writeFile(t, "a.txt", "a\n")
		writeFile(t, "b.txt", "b\n")
		// X { B \n cd . \n } previously looped infinitely to OOM by
		// rewriting s.tempfile inside filelooper.
		var out, errb bytes.Buffer
		script := "X/a\\.txt/ {\nB\ncd .\n}\nX/a\\.txt/ 1a/x/\nX/a\\.txt/ u\n,p\nq\nq\n"
		status := Run(Config{Line: true, Files: []string{"a.txt", "b.txt"}}, strings.NewReader(script), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if out.String() != "a\n" {
			t.Errorf("stdout = %q, want %q", out.String(), "a\n")
		}
	})

	t.Run("fixname_at_root", func(t *testing.T) {
		s := newSam(strings.NewReader(""), io.Discard, io.Discard)
		s.curwd = []rune("/")
		if got := string(s.fixname([]rune("/"))); got != "/" {
			t.Errorf("fixname(\"/\") with curwd=\"/\" = %q, want \"/\"", got)
		}
		if got := string(s.fixname([]rune("."))); got != "/" {
			t.Errorf("fixname(\".\") with curwd=\"/\" = %q, want \"/\"", got)
		}
	})

	t.Run("lookfile_skips_cmd", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		writeFile(t, "a.txt", "a\n")
		var out, errb bytes.Buffer
		status := Run(Config{Line: true, Files: []string{"a.txt"}}, strings.NewReader("b ~~sam~~\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if !strings.Contains(errb.String(), `?not in menu: "~~sam~~"`) {
			t.Errorf("b ~~sam~~ stderr = %q, want ?not in menu", errb.String())
		}
	})

	t.Run("edit_after_group_change_and_empty_read", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		writeFile(t, "a.txt", "orig\n")
		writeFile(t, "empty.txt", "")

		// { 0a/xyz/\n e\n } must fail with ?changes not in sequence.
		var out, errb bytes.Buffer
		status := Run(Config{Line: true, Files: []string{"a.txt"}}, strings.NewReader("{\n0a/xyz/\ne\n}\n,p\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if !strings.Contains(errb.String(), "?changes not in sequence") {
			t.Errorf("stderr = %q, want ?changes not in sequence", errb.String())
		}
		if out.String() != "orig\n" {
			t.Errorf("stdout = %q, want %q", out.String(), "orig\n")
		}

		// 0r empty.txt on a clean file must keep it clean.
		out.Reset()
		errb.Reset()
		status = Run(Config{Line: true, Files: []string{"a.txt"}}, strings.NewReader("0r empty.txt\nP\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if strings.Contains(errb.String(), "'-. a.txt") || strings.Contains(errb.String(), "?changed files") {
			t.Errorf("0r empty.txt dirtied clean file:\n%s", errb.String())
		}
	})

	t.Run("regexp_or_dedup_and_bexecute_offset_zero", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		writeFile(t, "abd.txt", "abd\n")
		var out, errb bytes.Buffer
		status := Run(Config{Line: true, Files: []string{"abd.txt"}}, strings.NewReader("0/(a(z*|x)|b)+d/=\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if !strings.Contains(errb.String(), "1; #0,#3\n") {
			t.Errorf("forward OR dedup = %q, want 1; #0,#3", errb.String())
		}

		writeFile(t, "nl.txt", "\n")
		out.Reset()
		errb.Reset()
		status = Run(Config{Line: true, Files: []string{"nl.txt"}}, strings.NewReader("0?^$?=\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if !strings.Contains(errb.String(), "1; #0\n") {
			t.Errorf("0?^$?= on \"\\n\" stderr = %q, want 1; #0", errb.String())
		}

		writeFile(t, "two.txt", "a\nb\n")
		out.Reset()
		errb.Reset()
		status = Run(Config{Line: true, Files: []string{"two.txt"}}, strings.NewReader("2?^?=\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if !strings.Contains(errb.String(), "1; #0\n") {
			t.Errorf("2?^?= on \"a\\nb\\n\" stderr = %q, want 1; #0", errb.String())
		}
	})

	t.Run("cross_file_move_with_overlapping_offsets", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		writeFile(t, "a.txt", "a1\na2\na3\n")
		writeFile(t, "b.txt", "b1\nb2\nb3\n")
		var out, errb bytes.Buffer
		status := Run(Config{Line: true, Files: []string{"a.txt", "b.txt"}},
			strings.NewReader("1,3m\"b.txt\"1\nb b.txt\n,p\nq\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if strings.Contains(errb.String(), "overlap") {
			t.Errorf("cross-file move falsely reported overlap:\n%s", errb.String())
		}
		want := "b1\na1\na2\na3\nb2\nb3\n"
		if out.String() != want {
			t.Errorf("stdout = %q, want %q", out.String(), want)
		}
	})

	t.Run("getnum_overflow_clamps", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		writeFile(t, "a.txt", "one\n")
		var out, errb bytes.Buffer
		status := Run(Config{Line: true, Files: []string{"a.txt"}},
			strings.NewReader("99999999999999999999999999p\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if !strings.Contains(errb.String(), "?address range") {
			t.Errorf("huge line number stderr = %q, want ?address range", errb.String())
		}
		if out.String() != "" {
			t.Errorf("huge line number printed %q, want empty", out.String())
		}
	})

	t.Run("fileclose_clears_merge", func(t *testing.T) {
		s := newSam(strings.NewReader(""), io.Discard, io.Discard)
		f := s.newfile()
		s.merge.f = f
		s.fileclose(f)
		if s.merge.f != nil {
			t.Error("fileclose left dangling s.merge.f")
		}
	})

	t.Run("copy_sets_ndot_from_addr", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		writeFile(t, "a.txt", "first\nsecond\n")
		var out, errb bytes.Buffer
		status := Run(Config{Line: true, Files: []string{"a.txt"}},
			strings.NewReader("0\n1t$\n=\n0\n2m0\n=\nq\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		// After 1t$ with empty dot, dot must select the newly copied line 3 ("first\n").
		if !strings.Contains(errb.String(), "3; #13,#19\n") {
			t.Errorf("1t$ stderr = %q, want 3; #13,#19", errb.String())
		}
		// After 2m0 with empty dot, dot must select the moved line 1 ("second\n").
		if !strings.Contains(errb.String(), "1; #0,#7\n") {
			t.Errorf("2m0 stderr = %q, want 1; #0,#7", errb.String())
		}
	})

	t.Run("tidy_write_other_and_compound_brace", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		writeFile(t, "a.txt", "foo  \nbar\n")

		// Writing a copy to b.txt with trim/finalnl must tidy b.txt without
		// mutating or dirtying a.txt.
		var out, errb bytes.Buffer
		status := Run(Config{Line: true, Files: []string{"a.txt"}},
			strings.NewReader("o trim finalnl\nw b.txt\nP\n,p\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if out.String() != "foo  \nbar\n" {
			t.Errorf("a.txt buffer mutated on w b.txt: got %q, want %q", out.String(), "foo  \nbar\n")
		}
		if strings.Contains(errb.String(), "'-. a.txt") || strings.Contains(errb.String(), "?changed files") {
			t.Errorf("w b.txt dirtied clean a.txt:\n%s", errb.String())
		}
		gotB, err := os.ReadFile("b.txt")
		if err != nil {
			t.Fatal(err)
		}
		if string(gotB) != "foo\nbar\n" {
			t.Errorf("b.txt = %q, want %q", string(gotB), "foo\nbar\n")
		}

		// { w\n 2\n } must leave dot on line 2.
		writeFile(t, "c.txt", "foo  \nbar\n")
		out.Reset()
		errb.Reset()
		status = Run(Config{Line: true, Files: []string{"c.txt"}},
			strings.NewReader("o trim\n{\nw\n2\n}\n=\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if !strings.Contains(errb.String(), "2; #4,#8\n") {
			t.Errorf("{ w; 2 } dot stderr = %q, want 2; #4,#8", errb.String())
		}

		// { w\n 2k\n } must preserve the mark set on line 2.
		writeFile(t, "d.txt", "foo  \nbar\n")
		out.Reset()
		errb.Reset()
		status = Run(Config{Line: true, Files: []string{"d.txt"}},
			strings.NewReader("o trim\n{\nw\n2k\n}\n'p\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if out.String() != "bar\n" {
			t.Errorf("{ w; 2k } mark printed %q, want %q", out.String(), "bar\n")
		}

		// { w\n 2a/baz/\n } must preserve 2a's ndot ("baz").
		writeFile(t, "e.txt", "foo  \nbar\n")
		out.Reset()
		errb.Reset()
		status = Run(Config{Line: true, Files: []string{"e.txt"}},
			strings.NewReader("o trim\n{\nw\n2a/baz/\n}\np\nq\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if out.String() != "baz" {
			t.Errorf("{ w; 2a/baz/ } dot printed %q, want %q", out.String(), "baz")
		}

		// { w\n 2a//\n } (zero-length append) must preserve ndot at EOF (#8).
		writeFile(t, "g.txt", "foo  \nbar\n")
		out.Reset()
		errb.Reset()
		status = Run(Config{Line: true, Files: []string{"g.txt"}},
			strings.NewReader("o trim\n{\nw\n2a//\n}\n=\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status=%q stderr=%q", status, errb.String())
		}
		if !strings.Contains(errb.String(), "3; #8\n") {
			t.Errorf("{ w; 2a// } dot stderr = %q, want 3; #8", errb.String())
		}
	})

	t.Run("scanname_windows_unc", func(t *testing.T) {
		end := func(c rune) bool { return c == ' ' || c == '\t' || c == '\n' }
		cases := []struct {
			in      string
			windows bool
			want    string
		}{
			{`\\server\share\file.txt`, true, `\\server\share\file.txt`},
			{`\\server\share\my\ file.txt`, true, `\\server\share\my file.txt`},
			{QuoteName(`\\server\share\file.txt`), true, `\\server\share\file.txt`},
			{`\\ `, true, `\`},
			{`\\server\share\file.txt`, false, `\server\share\file.txt`},
		}
		for _, tc := range cases {
			got, _ := scannameOS([]rune(tc.in), 0, end, tc.windows)
			if string(got) != tc.want {
				t.Errorf("scannameOS(%q, win=%v) = %q, want %q", tc.in, tc.windows, string(got), tc.want)
			}
		}
	})
}
