package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/remote"
)

// runMain, set in the environment, has the test binary run as gamgee, so that a
// test can start the program as a process of its own.
const runMain = "GAMGEE_TEST_RUN_MAIN"

// stopSharedCompositor is registered by window_test.go on linux && !nogui.
var stopSharedCompositor func()

// runJobCtl is registered by tui_test.go on linux to run a session-leader
// job-control wrapper for SIGTSTP tests.
var runJobCtl func()

func TestMain(m *testing.M) {
	if runJobCtl != nil {
		runJobCtl()
	}
	if os.Getenv(runMain) != "" {
		os.Unsetenv(runMain)
		main()
	}
	code := m.Run()
	if stopSharedCompositor != nil {
		stopSharedCompositor()
	}
	os.Exit(code)
}

// gamgee runs the command in dir with the given arguments and input.  The
// user's own configuration is kept out of the way unless the test puts one in
// dir/config/gamgee.
func gamgee(t *testing.T, dir, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("APPDATA", filepath.Join(dir, "config"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", "")
	var out, errb bytes.Buffer
	code = run(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func testRuntimeDir(t *testing.T) string {
	t.Helper()
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "gg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func testOpenCmd(dir, name string) string {
	p := filepath.Join(dir, name)
	if runtime.GOOS == "windows" {
		p = filepath.ToSlash(p)
	}
	return "B " + core.QuoteName(p)
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0666); err != nil {
		t.Fatal(err)
	}
}

func TestLineMode(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "f"), "hello\nworld\n")
	code, stdout, stderr := gamgee(t, dir, ",p\n", "-d", "f")
	if code != 0 || stdout != "hello\nworld\n" || stderr != " -. f\n" {
		t.Errorf("gamgee -d f = %d, %q, %q; want 0, %q, %q", code, stdout, stderr, "hello\nworld\n", " -. f\n")
	}
	code, stdout, stderr = gamgee(t, dir, "p\n", "-d", "f:2")
	if code != 0 || stdout != "world\n" || stderr != " -. f\n" {
		t.Errorf("gamgee -d f:2 = %d, %q, %q; want 0, %q, %q", code, stdout, stderr, "world\n", " -. f\n")
	}
}

// TestStartsGUI checks that without -d the command starts the graphical
// interface, handing it the files, the options, and the configuration file's
// settings for the display.
func TestStartsGUI(t *testing.T) {
	var got uiConfig
	started := 0
	real := startGUI
	realHas := hasGUI
	hasGUI = func() bool { return true }
	startGUI = func(c uiConfig, stderr io.Writer) int {
		got = c
		started++
		return 0
	}
	defer func() {
		startGUI = real
		hasGUI = realHas
	}()

	dir := t.TempDir()
	winShell := "/bin/sh"
	if runtime.GOOS == "windows" {
		winShell = filepath.ToSlash(core.DefaultShell)
	}
	writeFile(t, filepath.Join(dir, "config", "gamgee", "config.toml"), `
rescue_max_size = "20M"

[win]
shell = "`+winShell+`"
scrollback = "2MiB"

[options]
indent = true

[font]
family = "Go"
size = 14

[colors]
background = "seashell"

[colors.shell]
border = "#336666"

[mouse]
double_click = 1000
focus_follows_mouse = true

[keys]
"C-a" = "eol"
`)
	code, _, stderr := gamgee(t, dir, "", "-o", "tab=4", "a.txt", "b.txt")
	if code != 0 || stderr != "" || started != 1 {
		t.Fatalf("gamgee = %d, %q, started %d times; want 0, no complaint, once", code, stderr, started)
	}
	if !slices.Equal(got.core.Files, []string{"a.txt", "b.txt"}) {
		t.Errorf("files = %q", got.core.Files)
	}
	if got.core.Options.Indent == nil || !*got.core.Options.Indent {
		t.Errorf("the file's options did not arrive: %+v", got.core.Options)
	}
	if got.core.RescueMaxSize == nil || *got.core.RescueMaxSize != 20<<20 {
		t.Errorf("RescueMaxSize = %v, want %d", got.core.RescueMaxSize, 20<<20)
	}
	if runtime.GOOS == "windows" {
		if !filepath.IsAbs(got.core.WinShell) || !strings.EqualFold(filepath.Base(got.core.WinShell), filepath.Base(winShell)) {
			t.Errorf("WinShell = %q, want absolute path to %s", got.core.WinShell, winShell)
		}
	} else if got.core.WinShell != winShell {
		t.Errorf("WinShell = %q, want %s", got.core.WinShell, winShell)
	}
	if got.core.WinScrollback == nil || *got.core.WinScrollback != 2<<20 {
		t.Errorf("WinScrollback = %v, want %d", got.core.WinScrollback, 2<<20)
	}
	if got.file.Colors.Shell.Border == nil {
		t.Errorf("Colors.Shell.Border = nil, want non-nil")
	}
	// Unwritten changes are saved in the state directory, as the window
	// goes as well as at the end, and the window opens again what was saved
	// there.
	wantSaveDir := filepath.Join(dir, ".local", "state", "gamgee")
	if runtime.GOOS == "windows" {
		wantSaveDir = filepath.Join(dir, "gamgee")
	}
	if got.core.SaveDir != wantSaveDir || !got.core.Restore || got.core.SaveIdle <= 0 {
		t.Errorf("SaveDir, Restore, SaveIdle = %q, %v, %v; want %q, true, more than 0", got.core.SaveDir, got.core.Restore, got.core.SaveIdle, wantSaveDir)
	}
	if got.file.Font.Family != "Go" || got.file.Font.Size != 14 {
		t.Errorf("font = %+v", got.file.Font)
	}
	if len(got.file.Colors.Background) != 1 {
		t.Errorf("background = %v", got.file.Colors.Background)
	}
	if got.file.DoubleClick != 1000 {
		t.Errorf("DoubleClick = %d, want 1000", got.file.DoubleClick)
	}
	if !got.file.FocusFollowsMouse {
		t.Errorf("FocusFollowsMouse = false, want true")
	}
	k, _ := keys.ParseKey("C-a")
	if a, _ := got.file.Keys.Lookup(k); a.Command != keys.Eol {
		t.Errorf("C-a is bound to %v, want eol", a.Command)
	}

	// With no configuration file there are still the default bindings.
	code, _, stderr = gamgee(t, t.TempDir(), "")
	if code != 0 || stderr != "" || started != 2 {
		t.Fatalf("gamgee = %d, %q, started %d times", code, stderr, started)
	}
	if got.core.RescueMaxSize != nil {
		t.Errorf("default RescueMaxSize = %v, want nil", got.core.RescueMaxSize)
	}
	if got.file.DoubleClick != 0 {
		t.Errorf("default DoubleClick = %d, want 0", got.file.DoubleClick)
	}
	if got.file.FocusFollowsMouse {
		t.Errorf("default FocusFollowsMouse = true, want false")
	}
	if a, _ := got.file.Keys.Lookup(k); a.Command != keys.Bol {
		t.Errorf("default C-a is bound to %v, want bol", a.Command)
	}
}

// TestRemoteOpen checks that -B sends a running editor the commands that open
// the named files.
func TestRemoteOpen(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	// A socket's path must be short; the test's directory may not be.
	run := testRuntimeDir(t)
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv(remote.EnvSocket, "")
	t.Setenv(remote.EnvShellToken, "")
	writeFile(t, filepath.Join(dir, "a.go"), "package a\n")
	if runtime.GOOS != "windows" {
		writeFile(t, filepath.Join(dir, "odd:7"), "named like a line reference\n")
	}

	code, _, stderr := gamgee(t, dir, "", "-B", "a.go")
	if code != 1 || !strings.Contains(stderr, "no running gamgee") {
		t.Errorf("gamgee -B with no editor = %d, %q; want 1 and an explanation", code, stderr)
	}

	srv, err := remote.Listen(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	B := func(name string) string { return testOpenCmd(dir, name) }
	args := []string{"-B", "a.go:12", "a.go:12:3:", "new.txt", "my file.txt:3"}
	want := []string{
		B("a.go"), "12",
		B("a.go"), "12",
		B("new.txt"),
		B("my file.txt"), "3",
	}
	if runtime.GOOS != "windows" {
		args = []string{"-B", "a.go:12", "a.go:12:3:", "new.txt", "odd:7", "odd:7:3", "my file.txt:3", `back\slash`}
		want = []string{
			B("a.go"), "12",
			B("a.go"), "12",
			B("new.txt"),
			B("odd:7"),
			B("odd:7"), "3",
			B("my file.txt"), "3",
			B(`back\slash`),
		}
	}
	code, _, stderr = gamgee(t, dir, "", args...)
	if code != 0 || stderr != "" {
		t.Fatalf("gamgee -B = %d, %q; want 0 and no complaint", code, stderr)
	}
	var got []string
	for {
		req, ok := srv.Next()
		if !ok {
			break
		}
		if len(req.Wait) != 0 {
			t.Errorf("-B asked to wait for %q", req.Wait)
		}
		got = append(got, req.Commands...)
	}
	if !slices.Equal(got, want) {
		t.Errorf("the editor was sent %q, want %q", got, want)
	}

	// -B -q, -Bq, and --open --quiet mark the remote request quiet.
	for _, args := range [][]string{
		{"-B", "-q", "a.go:12"},
		{"-Bq", "a.go:12"},
		{"--open", "--quiet", "a.go:12"},
	} {
		code, _, stderr = gamgee(t, dir, "", args...)
		if code != 0 || stderr != "" {
			t.Fatalf("gamgee %q = %d, %q; want 0 and no complaint", args, code, stderr)
		}
		if req, ok := srv.Next(); !ok || !req.Quiet || !slices.Equal(req.Commands, []string{B("a.go"), "12"}) {
			t.Errorf("%q queued %+v, %v; want quiet %q", args, req, ok, []string{B("a.go"), "12"})
		}
	}

	for _, args := range [][]string{
		{"-B"}, {"-B", "-d", "a.go"}, {"-B", "two\nlines"}, {"-B", "caf\xe9.txt"},
		{"-E"}, {"-E", "-d", "a.go"}, {"-E", "-R", "a.go"}, {"-E", "two\nlines"}, {"-E", "caf\xe9.txt"},
		{"-q"}, {"-q", "a.go"}, {"-q", "-d", "a.go"},
	} {
		if code, _, stderr := gamgee(t, dir, "", args...); code == 0 || stderr == "" {
			t.Errorf("gamgee %q = %d, %q; want a failure and an explanation", args, code, stderr)
		}
	}

	// Directories (and symbolic links to directories) are rejected by -B
	// and -E without queuing anything to the running editor.  A missing
	// name like sub:12 whose prefix is a directory is kept literally.
	subDir := filepath.Join(dir, "sub")
	if err := os.Mkdir(subDir, 0o777); err != nil {
		t.Fatal(err)
	}
	dirArgs := [][]string{
		{"-B", "sub"}, {"-B", "sub/"}, {"-B", "a.go", "sub/"}, {"-E", "sub/"},
	}
	if err := os.Symlink("sub", filepath.Join(dir, "sublink")); err == nil {
		dirArgs = append(dirArgs, []string{"-B", "sublink"}, []string{"-E", "sublink"})
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	for _, args := range dirArgs {
		code, _, stderr := gamgee(t, dir, "", args...)
		if code != 1 || !strings.Contains(stderr, "is a directory") {
			t.Errorf("gamgee %q = %d, %q; want 1 and directory complaint", args, code, stderr)
		}
	}
	if req, ok := srv.Next(); ok {
		t.Errorf("rejected directory arguments queued request %+v", req)
	}
	code, _, stderr = gamgee(t, dir, "", "-B", "sub:12")
	if code != 0 || stderr != "" {
		t.Fatalf("gamgee -B sub:12 = %d, %q; want 0 and no complaint", code, stderr)
	}
	if req, ok := srv.Next(); !ok || !slices.Equal(req.Commands, []string{B("sub:12")}) {
		t.Errorf("-B sub:12 queued %+v, %v; want %q", req, ok, []string{B("sub:12")})
	}

	// A non-UTF-8 working directory also makes -B and -E fail, because the
	// absolute path sent to the running editor is not valid UTF-8.
	if runtime.GOOS != "windows" {
		badDir := filepath.Join(dir, "caf\xe9")
		if err := os.MkdirAll(badDir, 0o777); err == nil {
			writeFile(t, filepath.Join(badDir, "ok.txt"), "hi\n")
			for _, flag := range []string{"-B", "-E"} {
				code, _, stderr := gamgee(t, badDir, "", flag, "ok.txt")
				if code != 1 || !strings.Contains(stderr, "not valid UTF-8") {
					t.Errorf("gamgee %s ok.txt in non-UTF-8 cwd = %d, %q; want 1 and UTF-8 complaint", flag, code, stderr)
				}
			}
		} else if !errors.Is(err, syscall.EILSEQ) {
			t.Fatal(err)
		}
	}
}

// TestWaitOpen checks that -E sends a running editor the commands that open the
// named files, as -B does, and returns only once the editor says they have been
// closed; and that with no editor running it starts one that runs those
// commands.
func TestWaitOpen(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	runDir := testRuntimeDir(t)
	t.Setenv("XDG_RUNTIME_DIR", runDir)
	t.Setenv(remote.EnvSocket, "")
	t.Setenv(remote.EnvShellToken, "")
	B := func(name string) string { return testOpenCmd(dir, name) }

	// No editor: start one.
	var got uiConfig
	real := startGUI
	realHas := hasGUI
	hasGUI = func() bool { return true }
	startGUI = func(c uiConfig, stderr io.Writer) int {
		got = c
		return 0
	}
	defer func() {
		startGUI = real
		hasGUI = realHas
	}()
	code, _, stderr := gamgee(t, dir, "", "-o", "tab=4", "-E", "-q", "msg.txt:3")
	if code != 0 || stderr != "" {
		t.Fatalf("gamgee -E -q with no editor = %d, %q; want an editor started", code, stderr)
	}
	if want := []string{B("msg.txt"), "3"}; len(got.core.Files) != 0 || !slices.Equal(got.commands, want) || !got.quietCommands {
		t.Errorf("the editor started with files %q, commands %q, quiet %v; want none, %q, true", got.core.Files, got.commands, got.quietCommands, want)
	}

	woken := make(chan struct{}, 16)
	srv, err := remote.Listen(func() { woken <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	next := func() *remote.Request {
		t.Helper()
		for {
			if req, ok := srv.Next(); ok {
				return req
			}
			select {
			case <-woken:
			case <-time.After(5 * time.Second):
				t.Fatal("the editor was sent nothing")
			}
		}
	}
	type result struct {
		code   int
		stderr string
	}
	start := func(args ...string) <-chan result {
		c := make(chan result, 1)
		go func() {
			var errb bytes.Buffer
			code := run(args, strings.NewReader(""), io.Discard, &errb)
			c <- result{code, errb.String()}
		}()
		return c
	}
	wait := func(c <-chan result) result {
		t.Helper()
		select {
		case r := <-c:
			return r
		case <-time.After(5 * time.Second):
			t.Fatal("gamgee -E did not return")
			return result{}
		}
	}
	t.Chdir(dir) // for run, which the goroutines call directly

	done := start("-E", "msg.txt:3", "b file.txt")
	req := next()
	if want := []string{B("msg.txt"), "3", B("b file.txt")}; !slices.Equal(req.Commands, want) {
		t.Errorf("the editor was sent %q, want %q", req.Commands, want)
	}
	if want := []string{filepath.Join(dir, "msg.txt"), filepath.Join(dir, "b file.txt")}; !slices.Equal(req.Wait, want) {
		t.Errorf("gamgee -E waits for %q, want %q", req.Wait, want)
	}
	select {
	case r := <-done:
		t.Fatalf("gamgee -E returned %d, %q before the files were closed", r.code, r.stderr)
	case <-time.After(50 * time.Millisecond):
	}
	req.Done(nil)
	if r := wait(done); r.code != 0 || r.stderr != "" {
		t.Errorf("gamgee -E = %d, %q once the files were closed; want 0 and no complaint", r.code, r.stderr)
	}

	done = start("-E", "-q", "msg.txt:3")
	req = next()
	if !req.Quiet || !slices.Equal(req.Commands, []string{B("msg.txt"), "3"}) {
		t.Errorf("-E -q sent %+v, want quiet %q", req, []string{B("msg.txt"), "3"})
	}
	req.Done(nil)
	if r := wait(done); r.code != 0 || r.stderr != "" {
		t.Errorf("gamgee -E -q = %d, %q; want 0 and no complaint", r.code, r.stderr)
	}

	done = start("-E", "dir")
	next().Done(errors.New(filepath.Join(dir, "dir") + ": the editor did not open it"))
	if r := wait(done); r.code != 1 || !strings.Contains(r.stderr, "did not open") {
		t.Errorf("gamgee -E = %d, %q for a file not opened; want 1 and the reason", r.code, r.stderr)
	}

	// From a shell command that the running editor is waiting on, -E starts
	// a new editor window instead of deadlocking, while -B still sends to
	// the running editor.
	shellEnv, shellDone := srv.ShellWait()
	tok := strings.TrimPrefix(shellEnv[0], remote.EnvShellToken+"=")
	t.Setenv(remote.EnvShellToken, tok)
	got = uiConfig{}
	code, _, stderr = gamgee(t, dir, "", "-E", "msg.txt:3")
	if code != 0 || stderr != "" {
		t.Fatalf("gamgee -E from shell = %d, %q; want a new editor started", code, stderr)
	}
	if want := []string{B("msg.txt"), "3"}; len(got.core.Files) != 0 || !slices.Equal(got.commands, want) {
		t.Errorf("gamgee -E from shell started with files %q and commands %q, want none and %q", got.core.Files, got.commands, want)
	}
	if req, ok := srv.Next(); ok {
		t.Errorf("gamgee -E from shell queued %+v on the waiting editor", req)
	}
	code, _, stderr = gamgee(t, dir, "", "-B", "msg.txt")
	if code != 0 || stderr != "" {
		t.Fatalf("gamgee -B from shell = %d, %q; want 0 and no complaint", code, stderr)
	}
	if req := next(); !slices.Equal(req.Commands, []string{B("msg.txt")}) {
		t.Errorf("gamgee -B from shell sent %q, want %q", req.Commands, []string{B("msg.txt")})
	}
	shellDone()
	t.Setenv(remote.EnvShellToken, "")

	done = start("-E", "msg.txt")
	next()
	srv.Close()
	if r := wait(done); r.code != 1 || !strings.Contains(r.stderr, "ended") {
		t.Errorf("gamgee -E = %d, %q when the editor went; want 1 and an explanation", r.code, r.stderr)
	}
}

func TestVersion(t *testing.T) {
	for _, flag := range []string{"-V", "--version"} {
		code, stdout, stderr := gamgee(t, t.TempDir(), "", flag)
		if code != 0 || !strings.HasPrefix(stdout, "gamgee ") || stderr != "" {
			t.Errorf("gamgee %s = %d, %q, %q", flag, code, stdout, stderr)
		}
	}
}

func TestHelp(t *testing.T) {
	wantOrder := []string{
		"-t, --tui",
		"-d, --line-editor",
		"-l, --load file",
		"-S, --stream",
		"-e, --script script",
		"-f, --script-file file",
		"-n, --no-print",
		"-B, --open",
		"-E, --wait",
		"-q, --quiet",
		"-o, --options options",
		"-a, --autoindent",
		"-c, --config file",
		"-V, --version",
		"-h, --help",
	}
	for _, flag := range []string{"-h", "--help"} {
		code, stdout, stderr := gamgee(t, t.TempDir(), "", flag)
		if code != 0 || stderr != "" {
			t.Fatalf("gamgee %s = %d, stderr=%q; want 0 and empty stderr", flag, code, stderr)
		}
		if !strings.HasPrefix(stdout, "usage: gamgee [options] [file ...]\n") {
			t.Errorf("gamgee %s missing usage header:\n%s", flag, stdout)
		}
		prev := -1
		for _, want := range wantOrder {
			idx := strings.Index(stdout, want)
			if idx < 0 {
				t.Errorf("gamgee %s missing %q:\n%s", flag, want, stdout)
				continue
			}
			if idx <= prev {
				t.Errorf("gamgee %s put %q out of order:\n%s", flag, want, stdout)
			}
			prev = idx
		}
		for _, forbidden := range []string{"--protocol", "-R", "--debug-input", "[=true|false]"} {
			if strings.Contains(stdout, forbidden) {
				t.Errorf("gamgee %s unexpectedly contains %q:\n%s", flag, forbidden, stdout)
			}
		}
	}
}

func TestBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"-z"},
		{"--bogus"},
		{"-version"},
		{"-d", "-o", "bogus"},
		{"-d", "-o", "tab=0"},
		{"-d", "--autoindent=bogus"},
		{"-d", "-R"},
		{"-S"},
		{"-n"},
		{"-S", "-d", "s/a/b/"},
		{"-S", "-R", "s/a/b/"},
		{"-S", "-B", "s/a/b/"},
		{"-S", "-E", "s/a/b/"},
		{"-e", "s/a/b/", "-d"},
		{"-e", "s/a/b/", "-B"},
		{"-f", "s.sam", "-E"},
		{"-n", "-d", "1p"},
		{"-f", "-"},
		{"-f", "-", "-"},
	} {
		code, stdout, stderr := gamgee(t, t.TempDir(), "", args...)
		if code != 2 || stdout != "" || stderr == "" {
			t.Errorf("gamgee %q = %d, %q, %q; want 2, empty stdout, and a message", args, code, stdout, stderr)
		}
	}

	// Parse errors include the --help hint and do not dump full usage.
	code, stdout, stderr := gamgee(t, t.TempDir(), "", "-z")
	if code != 2 || stdout != "" ||
		!strings.HasPrefix(stderr, "gamgee: ") ||
		!strings.Contains(stderr, "Try 'gamgee --help' for more information.") ||
		strings.Contains(stderr, "--line-editor") {
		t.Errorf("gamgee -z = %d, stdout=%q, stderr=%q", code, stdout, stderr)
	}
}

func TestFlagSyntax(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "one\ntwo\n")
	writeFile(t, filepath.Join(dir, "-dash.txt"), "dashed\n")
	writeFile(t, filepath.Join(dir, "fix.sam"), "s/one/ONE/\n")
	writeFile(t, filepath.Join(dir, "c.toml"), "[options]\ntab = 4\n")

	// Bundled short flags: -da sets line-editor mode and autoindent.
	code, _, stderr := gamgee(t, dir, "o\n", "-da")
	if code != 0 || !strings.Contains(stderr, "indent ") {
		t.Errorf("gamgee -da = %d, %q; want indent enabled", code, stderr)
	}

	// Bundled short flags with value: -Sn and -doindent / -dc.
	code, stdout, stderr := gamgee(t, dir, "", "-Sn", "1p", "a.txt")
	if code != 0 || stdout != "one\n" || stderr != "" {
		t.Errorf("gamgee -Sn = %d, %q, %q", code, stdout, stderr)
	}
	code, _, stderr = gamgee(t, dir, "o\n", "-dc", "c.toml")
	if code != 0 || !strings.Contains(stderr, "tab=4 ") {
		t.Errorf("gamgee -dc c.toml = %d, %q; want tab=4", code, stderr)
	}

	// Long options, --opt=val, and ordering of --autoindent with --options.
	code, _, stderr = gamgee(t, dir, "o\n", "--line-editor", "--config=c.toml", "--options=expand", "--autoindent")
	if code != 0 || !strings.Contains(stderr, "tab=4 expand indent ") {
		t.Errorf("long options = %d, %q; want tab=4 expand indent", code, stderr)
	}
	code, _, stderr = gamgee(t, dir, "o\n", "--line-editor", "--autoindent", "--options", "noindent")
	if code != 0 || !strings.Contains(stderr, " noindent ") {
		t.Errorf("--autoindent then --options noindent = %d, %q; want noindent", code, stderr)
	}
	code, _, stderr = gamgee(t, dir, "o\n", "--line-editor", "--options", "indent", "--autoindent=false")
	if code != 0 || !strings.Contains(stderr, " noindent ") {
		t.Errorf("--options indent then --autoindent=false = %d, %q; want noindent", code, stderr)
	}

	// Stream-mode long options.
	code, stdout, stderr = gamgee(t, dir, "", "--stream", "--no-print", "--script-file=fix.sam", "--script", "1p", "a.txt")
	if code != 0 || stdout != "ONE\n" || stderr != "" {
		t.Errorf("stream long options = %d, %q, %q", code, stdout, stderr)
	}

	// Interspersed flags and -- terminator.
	code, stdout, stderr = gamgee(t, dir, "1p\n", "a.txt", "-d")
	if code != 0 || stdout != "one\n" {
		t.Errorf("interspersed a.txt -d = %d, %q, %q", code, stdout, stderr)
	}
	code, stdout, stderr = gamgee(t, dir, "", "-S", "1p", "a.txt", "--no-print")
	if code != 0 || stdout != "one\n" || stderr != "" {
		t.Errorf("interspersed stream = %d, %q, %q", code, stdout, stderr)
	}
	code, stdout, stderr = gamgee(t, dir, ",p\n", "-d", "--", "-dash.txt")
	if code != 0 || stdout != "dashed\n" {
		t.Errorf("gamgee -d -- -dash.txt = %d, %q, %q", code, stdout, stderr)
	}

	// Bundled -Eqta with no running editor starts TUI mode with quiet commands
	// and autoindent.
	runDir := testRuntimeDir(t)
	t.Setenv("XDG_RUNTIME_DIR", runDir)
	t.Setenv(remote.EnvSocket, "")
	t.Setenv(remote.EnvShellToken, "")
	var got uiConfig
	realTUI := startTUI
	realHas := hasGUI
	hasGUI = func() bool { return true }
	startTUI = func(c uiConfig, stderr io.Writer) int {
		got = c
		return 0
	}
	defer func() {
		startTUI = realTUI
		hasGUI = realHas
	}()
	code, _, stderr = gamgee(t, dir, "", "-Eqta", "a.txt")
	if code != 0 || stderr != "" {
		t.Fatalf("gamgee -Eqta a.txt = %d, %q", code, stderr)
	}
	if !got.quietCommands || len(got.commands) != 1 {
		t.Errorf("gamgee -Eqta started with quiet=%v commands=%q", got.quietCommands, got.commands)
	}
	got = uiConfig{}
	code, _, stderr = gamgee(t, dir, "", "--wait", "--quiet", "--tui", "--autoindent", "a.txt")
	if code != 0 || stderr != "" {
		t.Fatalf("gamgee --wait --quiet --tui --autoindent a.txt = %d, %q", code, stderr)
	}
	if !got.quietCommands || len(got.commands) != 1 {
		t.Errorf("long --wait/--quiet/--tui started with quiet=%v commands=%q", got.quietCommands, got.commands)
	}
}

func TestStreamMode(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "one\ntwo\n")
	writeFile(t, filepath.Join(dir, "b.txt"), "three\n")
	writeFile(t, filepath.Join(dir, "dos.txt"), "alpha\r\nbeta\r\n")
	writeFile(t, filepath.Join(dir, "fix.sam"), "s/one/ONE/\n")

	// -S with positional script on stdin and on files.
	code, stdout, stderr := gamgee(t, dir, "hello world\n", "-S", "s/world/gamgee/")
	if code != 0 || stdout != "hello gamgee\n" || stderr != "" {
		t.Errorf("-S stdin = %d, %q, %q", code, stdout, stderr)
	}
	code, stdout, stderr = gamgee(t, dir, "", "-S", "s/e/E/g", "a.txt", "b.txt")
	if code != 0 || stdout != "onE\ntwo\nthrEE\n" || stderr != "" {
		t.Errorf("-S files = %d, %q, %q", code, stdout, stderr)
	}

	// -e, -f, and -n imply stream mode without -S, and repeatable -e/-f run
	// in command-line order.
	code, stdout, stderr = gamgee(t, dir, "", "-f", "fix.sam", "-e", "s/ONE/1/", "a.txt")
	if code != 0 || stdout != "1\ntwo\n" || stderr != "" {
		t.Errorf("-f -e = %d, %q, %q", code, stdout, stderr)
	}
	code, stdout, stderr = gamgee(t, dir, "", "-S", "-e", "s/two/2/", "a.txt")
	if code != 0 || stdout != "one\n2\n" || stderr != "" {
		t.Errorf("-S -e file = %d, %q, %q", code, stdout, stderr)
	}
	code, stdout, stderr = gamgee(t, dir, "", "-n", "1p", "a.txt")
	if code != 0 || stdout != "one\n" || stderr != "" {
		t.Errorf("-n positional = %d, %q, %q", code, stdout, stderr)
	}
	code, stdout, stderr = gamgee(t, dir, "s/three/THREE/\n", "-f", "-", "b.txt")
	if code != 0 || stdout != "THREE\n" || stderr != "" {
		t.Errorf("-f - = %d, %q, %q", code, stdout, stderr)
	}
	code, stdout, stderr = gamgee(t, dir, "mid\n", "-e", "s/e/E/g", "a.txt", "-", "b.txt")
	if code != 0 || stdout != "onE\ntwo\nmid\nthrEE\n" || stderr != "" {
		t.Errorf("files with - = %d, %q, %q", code, stdout, stderr)
	}

	// CR LF conversion and no-match substitution.
	code, stdout, stderr = gamgee(t, dir, "", "-S", "s/alpha$/ALPHA/", "dos.txt")
	if code != 0 || stdout != "ALPHA\r\nbeta\r\n" || stderr != "" {
		t.Errorf("CRLF = %d, %q, %q", code, stdout, stderr)
	}
	code, stdout, stderr = gamgee(t, dir, "unchanged\n", "-S", "s/nope/yes/g")
	if code != 0 || stdout != "unchanged\n" || stderr != "" {
		t.Errorf("no-match s = %d, %q, %q", code, stdout, stderr)
	}
	code, stdout, stderr = gamgee(t, dir, "pass through\n", "-e", "")
	if code != 0 || stdout != "pass through\n" || stderr != "" {
		t.Errorf("empty -e = %d, %q, %q", code, stdout, stderr)
	}

	// Runtime errors return exit status 1 and emit no stdout.
	for _, args := range [][]string{
		{"-S", "z", "a.txt"},
		{"-S", "s/a/b/", "missing.txt"},
		{"-f", "missing.sam", "a.txt"},
	} {
		code, stdout, stderr = gamgee(t, dir, "", args...)
		if code != 1 || stdout != "" || stderr == "" {
			t.Errorf("gamgee %q = %d, %q, %q; want 1, empty stdout, and stderr", args, code, stdout, stderr)
		}
	}

	// Config file shell setting applies in stream mode, and rescue state is
	// never created.
	shell := filepath.Join(dir, "myshell")
	if runtime.GOOS == "windows" {
		shell = filepath.Join(dir, "myshell.cmd")
		writeFile(t, shell, "@echo off\r\necho from-myshell\r\n")
	} else {
		writeFile(t, shell, "#!/bin/sh\necho from-myshell\n")
		if err := os.Chmod(shell, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "c.toml"), "shell = \""+filepath.ToSlash(shell)+"\"\n")
	code, stdout, stderr = gamgee(t, dir, "in\n", "--config", "c.toml", "-S", ",| ignored")
	if code != 0 || stdout != "from-myshell\n" || stderr != "" {
		t.Errorf("--config shell in stream = %d, %q, %q", code, stdout, stderr)
	}
	stateDir := filepath.Join(dir, ".local", "state", "gamgee")
	if runtime.GOOS == "windows" {
		stateDir = filepath.Join(dir, "gamgee")
	}
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Errorf("stream mode created rescue state directory")
	}
	if _, err := os.Stat(filepath.Join(dir, "sam.save")); !os.IsNotExist(err) {
		t.Errorf("stream mode created sam.save")
	}
}

// The layers below .editorconfig: the configuration file overrides the built-in
// defaults, and the command line overrides the configuration file.
func TestConfigLayers(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config/gamgee/config.toml"), "[options]\ntab = 4\nexpand = true\n")

	_, _, stderr := gamgee(t, dir, "o\n", "-d")
	if want := " -. \ntab=4 expand noindent notrim nofinalnl reload nocrlf rescue\n"; stderr != want {
		t.Errorf("with config file: stderr = %q, want %q", stderr, want)
	}
	_, _, stderr = gamgee(t, dir, "o\n", "-d", "-o", "tab=2", "-a")
	if want := " -. \ntab=2 expand indent notrim nofinalnl reload nocrlf rescue\n"; stderr != want {
		t.Errorf("with config file and flags: stderr = %q, want %q", stderr, want)
	}
}

func TestConfigShell(t *testing.T) {
	dir := t.TempDir()
	shell := filepath.Join(dir, "myshell")
	if runtime.GOOS == "windows" {
		shell = filepath.Join(dir, "myshell.cmd")
		writeFile(t, shell, "@echo off\r\necho ran by myshell: %~2\r\n")
	} else {
		writeFile(t, shell, "#!/bin/sh\necho ran by myshell: \"$2\"\n")
		if err := os.Chmod(shell, 0777); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "c.toml"), "shell = \""+filepath.ToSlash(shell)+"\"\n")
	_, stdout, _ := gamgee(t, dir, "!some command\n", "-d", "--config", "c.toml")
	if want := "ran by myshell: some command\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestConfigProblems(t *testing.T) {
	dir := t.TempDir()

	// A named file that is missing or broken stops the editor.
	code, _, stderr := gamgee(t, dir, "", "-d", "--config", "absent.toml")
	if code != 2 || !strings.Contains(stderr, "absent.toml") {
		t.Errorf("missing --config file: %d, %q; want 2 and the file name", code, stderr)
	}
	writeFile(t, filepath.Join(dir, "bad.toml"), "[options]\ntab = 99\n")
	code, _, stderr = gamgee(t, dir, "", "-d", "-c", "bad.toml")
	if code != 2 || !strings.Contains(stderr, "tab width") {
		t.Errorf("invalid -c file: %d, %q; want 2 and the reason", code, stderr)
	}

	// A broken default file is reported, and editing goes ahead without it.
	writeFile(t, filepath.Join(dir, "config/gamgee/config.toml"), "[options]\ntab = 99\n")
	code, _, stderr = gamgee(t, dir, "o\n", "-d")
	if code != 0 || !strings.Contains(stderr, "tab width must be between 1 and 32; the file is not used\n") ||
		!strings.Contains(stderr, "tab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n") {
		t.Errorf("invalid default file: %d, %q; want 0, the reason, and default options", code, stderr)
	}

	// But not what it says about saving unwritten changes, if that can be
	// read; and if it cannot, nothing is saved.
	for _, c := range []struct {
		name, text, warning, private, public string
	}{
		{"mistake elsewhere", "norescue = [\"~/Private\"]\n[options]\ntab = 99\n",
			"; only its rescue settings are used\n", "norescue", "rescue"},
		{"missing shell path", "shell = \"/no/such/gamgee-shell\"\nnorescue = [\"~/Private\"]\n",
			"; only its rescue settings are used\n", "norescue", "rescue"},
		{"missing win shell path", "norescue = [\"~/Private\"]\n[win]\nshell = \"/no/such/gamgee-shell\"\n",
			"; only its rescue settings are used\n", "norescue", "rescue"},
		{"cannot be parsed", "norescue = [\"~/Private\"\n",
			"; the file is not used\n?warning: as it may name files never to save, unwritten changes are not saved this session\n",
			"norescue", "norescue"},
		{"bad pattern", "norescue = [\"Private\"]\n",
			"; the file is not used\n?warning: as it may name files never to save, unwritten changes are not saved this session\n",
			"norescue", "norescue"},
	} {
		writeFile(t, filepath.Join(dir, "config/gamgee/config.toml"), c.text)
		writeFile(t, filepath.Join(dir, "Private/a"), "a\n")
		writeFile(t, filepath.Join(dir, "b"), "b\n")
		code, _, stderr = gamgee(t, dir, "b Private/a\no\nb b\no\n", "-d", "Private/a", "b")
		want := " -. Private/a\ntab=8 noexpand noindent notrim nofinalnl reload nocrlf " + c.private + "\n" +
			" -. b\ntab=8 noexpand noindent notrim nofinalnl reload nocrlf " + c.public + "\n"
		if code != 0 || !strings.Contains(stderr, c.warning) || !strings.HasSuffix(stderr, want) {
			t.Errorf("%s: %d, %q; want 0, %q, and to end %q", c.name, code, stderr, c.warning, want)
		}
	}

	// Valid rescue_max_size is preserved when another setting is broken,
	// while an invalid rescue_max_size alone falls back to defaults without
	// disabling rescue for all files.
	writeFile(t, filepath.Join(dir, "big"), "0123456789abcdef\n")
	writeFile(t, filepath.Join(dir, "config/gamgee/config.toml"), "rescue_max_size = \"10B\"\n[options]\ntab = 99\n")
	code, _, stderr = gamgee(t, dir, "o\n", "-d", "big")
	if code != 0 ||
		!strings.Contains(stderr, "; only its rescue settings are used\n") ||
		!strings.Contains(stderr, "`big' exceeds the 10 bytes rescue size limit") ||
		!strings.HasSuffix(stderr, "tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n") {
		t.Errorf("broken config with valid rescue_max_size: %d, %q", code, stderr)
	}
	writeFile(t, filepath.Join(dir, "config/gamgee/config.toml"), "rescue_max_size = \"bogus\"\n")
	code, _, stderr = gamgee(t, dir, "o\n", "-d", "big")
	if code != 0 ||
		!strings.Contains(stderr, "; the file is not used\n") ||
		!strings.HasSuffix(stderr, "tab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n") {
		t.Errorf("invalid rescue_max_size alone: %d, %q", code, stderr)
	}

	// Unknown keys are reported and the rest of the file is used.
	writeFile(t, filepath.Join(dir, "config/gamgee/config.toml"), "colour = 1\n[options]\ntab = 3\n")
	code, _, stderr = gamgee(t, dir, "o\n", "-d")
	if code != 0 || !strings.Contains(stderr, `unknown key "colour"`) || !strings.Contains(stderr, "tab=3 ") {
		t.Errorf("unknown key: %d, %q; want 0, a warning, and tab=3", code, stderr)
	}
}

func TestConfigReload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("script uses POSIX shell commands")
	}
	dir := t.TempDir()
	shell := filepath.Join(dir, "myshell")
	writeFile(t, shell, "#!/bin/sh\ncase \"$2\" in\nhi|still-myshell) echo \"from-myshell: $2\" ;;\n*) exec /bin/sh -c \"$2\" ;;\nesac\n")
	if err := os.Chmod(shell, 0o777); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "a.txt"), "hello\n")
	writeFile(t, filepath.Join(dir, "Private/secret.txt"), "secret\n")
	cfgPath := filepath.Join(dir, "config/gamgee/config.toml")

	// Start with no default config file, create it, reload, break it,
	// reload (must keep previous config), delete it, reload (must reset to
	// built-in defaults while preserving -o trim).
	script := strings.Join([]string{
		"b a.txt",
		"o",
		"!mkdir -p '" + filepath.Dir(cfgPath) + "' && printf 'colour = 1\\nshell = \"%s\"\\nnorescue = [\"~/Private\"]\\n[options]\\ntab = 4\\nexpand = true\\ntrim = false\\n' '" + shell + "' >'" + cfgPath + "'",
		"C",
		"o",
		"!hi",
		"b Private/secret.txt",
		"o",
		"b a.txt",
		"!printf '[options\\ntab = 2\\n' >'" + cfgPath + "'",
		"C",
		"o",
		"!still-myshell",
		"b Private/secret.txt",
		"o",
		"b a.txt",
		"!rm '" + cfgPath + "'",
		"C",
		"o",
		"b Private/secret.txt",
		"o",
		"!echo back-to-sh",
		"q",
		"",
	}, "\n")
	code, stdout, stderr := gamgee(t, dir, script, "-d", "-o", "trim", "a.txt", "Private/secret.txt")
	if code != 0 {
		t.Fatalf("reload default config: code = %d, stderr = %q", code, stderr)
	}
	wantStdout := "from-myshell: hi\nfrom-myshell: still-myshell\nback-to-sh\n"
	if stdout != wantStdout {
		t.Errorf("stdout = %q, want %q", stdout, wantStdout)
	}
	for _, want := range []string{
		"tab=8 noexpand noindent trim nofinalnl reload nocrlf rescue\n",
		`?warning: ` + cfgPath + `: unknown key "colour"`,
		"tab=4 expand noindent trim nofinalnl reload nocrlf rescue\n",
		"tab=4 expand noindent trim nofinalnl reload nocrlf norescue\n",
		"?" + cfgPath + ":",
		"tab=8 noexpand noindent trim nofinalnl reload nocrlf rescue\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q;\ngot:\n%s", want, stderr)
		}
	}
	// After deleting the default config, Private/secret.txt is rescued again.
	if !strings.HasSuffix(stderr, " -. Private/secret.txt\ntab=8 noexpand noindent trim nofinalnl reload nocrlf rescue\n!\n") {
		t.Errorf("after deleting default config, stderr ended:\n%s", stderr)
	}

	// Fixing a broken default config file that disabled rescue at startup
	// restores normal options and rescue on C.
	dir2 := t.TempDir()
	writeFile(t, filepath.Join(dir2, "a.txt"), "a\n")
	cfgPath2 := filepath.Join(dir2, "config/gamgee/config.toml")
	writeFile(t, cfgPath2, "norescue = [\"~/Private\"\n")
	script2 := "o\n!printf '[options]\\ntab = 4\\n' >" + cfgPath2 + "\nC\no\nq\n"
	code, _, stderr = gamgee(t, dir2, script2, "-d", "a.txt")
	if code != 0 ||
		!strings.Contains(stderr, "tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n") ||
		!strings.HasSuffix(stderr, "tab=4 noexpand noindent notrim nofinalnl reload nocrlf rescue\n") {
		t.Errorf("fixing broken startup config: code = %d, stderr = %q", code, stderr)
	}

	// An explicit relative --config path still reloads after cd, and
	// deleting it reports an error without resetting the active config.
	dir3 := t.TempDir()
	writeFile(t, filepath.Join(dir3, "a.txt"), "a\n")
	writeFile(t, filepath.Join(dir3, "sub/keep"), "")
	custom := filepath.Join(dir3, "custom.toml")
	writeFile(t, custom, "[options]\ntab = 4\n")
	script3 := strings.Join([]string{
		"o",
		"cd sub",
		"!printf '[options]\\ntab = 2\\n' >../custom.toml",
		"C",
		"o",
		"!rm ../custom.toml",
		"C",
		"o",
		"q",
		"",
	}, "\n")
	code, _, stderr = gamgee(t, dir3, script3, "-d", "--config", "custom.toml", "a.txt")
	if code != 0 ||
		!strings.Contains(stderr, "tab=4 noexpand noindent notrim nofinalnl reload nocrlf rescue\n") ||
		!strings.Contains(stderr, "tab=2 noexpand noindent notrim nofinalnl reload nocrlf rescue\n") ||
		!strings.Contains(stderr, "?"+"open "+custom+":") ||
		!strings.HasSuffix(stderr, "tab=2 noexpand noindent notrim nofinalnl reload nocrlf rescue\n") {
		t.Errorf("--config after cd and delete: code = %d, stderr = %q", code, stderr)
	}

	// Reloading rescue_max_size with C updates already-open files based on
	// their open-time size, warning once when lowering the limit disables
	// rescue, and resetting to the 10 MiB default when the default config
	// is removed.
	dir4 := t.TempDir()
	writeFile(t, filepath.Join(dir4, "note.txt"), "hello world!\n") // 13 bytes
	cfgPath4 := filepath.Join(dir4, "config/gamgee/config.toml")
	script4 := strings.Join([]string{
		"o",
		"!mkdir -p '" + filepath.Dir(cfgPath4) + "' && printf 'rescue_max_size = \"10B\"\\n' >'" + cfgPath4 + "'",
		"C",
		"o",
		"C", // reloading again at the same limit must not re-warn
		"!printf 'rescue_max_size = 0\\n' >'" + cfgPath4 + "'",
		"C",
		"o",
		"!rm '" + cfgPath4 + "'",
		"C",
		"o",
		"q",
		"",
	}, "\n")
	code, _, stderr = gamgee(t, dir4, script4, "-d", "note.txt")
	if code != 0 {
		t.Fatalf("reload rescue_max_size: code = %d, stderr = %q", code, stderr)
	}
	if count := strings.Count(stderr, "`note.txt' exceeds the 10 bytes rescue size limit"); count != 1 {
		t.Errorf("size warning count = %d, want 1;\nstderr:\n%s", count, stderr)
	}
	if !strings.Contains(stderr, "tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n") ||
		!strings.HasSuffix(stderr, "tab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n") {
		t.Errorf("reload rescue_max_size stderr:\n%s", stderr)
	}
}

func TestLoadSessionCLI(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	writeFile(t, filepath.Join(dir, "a.txt"), "hello\n")
	writeFile(t, filepath.Join(dir, "extra.txt"), "extra\n")
	sessPath := filepath.Join(dir, "work.toml")

	// Save a session in line mode, then reload it with -d -l and an extra
	// command-line file.
	code, _, stderr := gamgee(t, dir, "1a/ world/\nS work.toml\nq\nq\n", "-d", "a.txt")
	if code != 0 {
		t.Fatalf("save session: code = %d, stderr = %q", code, stderr)
	}
	code, stdout, stderr := gamgee(t, dir, ",p\nb extra.txt\n,p\nq\nq\n", "-d", "-l", sessPath, "extra.txt")
	if code != 0 || stdout != "hello\n worldextra\n" {
		t.Errorf("gamgee -d -l = code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	code, stdout, stderr = gamgee(t, dir, ",p\nq\nq\n", "--line-editor", "--load", sessPath)
	if code != 0 || stdout != "hello\n world" {
		t.Errorf("gamgee --line-editor --load = code %d, stdout %q, stderr %q", code, stdout, stderr)
	}

	// GUI startup passes the saved dp window size hint to startGUI.
	var got uiConfig
	real := startGUI
	realHas := hasGUI
	hasGUI = func() bool { return true }
	startGUI = func(c uiConfig, stderr io.Writer) int {
		got = c
		return 0
	}
	defer func() {
		startGUI = real
		hasGUI = realHas
	}()

	writeFile(t, sessPath, "version = 1\n[screen]\nwidth = 1600\nheight = 1000\ndp_width = 800\ndp_height = 500\n")
	code, _, stderr = gamgee(t, dir, "", "-l", sessPath)
	if code != 0 || stderr != "" {
		t.Fatalf("gamgee -l gui = code %d, stderr %q", code, stderr)
	}
	if got.core.Session == nil || got.windowSize != [2]float32{800, 500} {
		t.Errorf("uiConfig = Session:%v WindowSize:%v; want non-nil and [800 500]", got.core.Session != nil, got.windowSize)
	}

	// Missing, corrupt, or incompatible flag combinations fail with status 2.
	writeFile(t, filepath.Join(dir, "bad.toml"), "version = 99\n")
	for _, args := range [][]string{
		{"-l", ""},
		{"-l", filepath.Join(dir, "missing.toml")},
		{"-l", filepath.Join(dir, "bad.toml")},
		{"-l", sessPath, "-B", "a.txt"},
		{"-l", sessPath, "-E", "a.txt"},
		{"-l", sessPath, "-R"},
		{"-l", sessPath, "-S", ",p"},
		{"-l", sessPath, "-e", ",p"},
	} {
		code, _, stderr = gamgee(t, dir, "", args...)
		if code != 2 || stderr == "" {
			t.Errorf("gamgee %q = code %d, stderr %q; want 2 and error", args, code, stderr)
		}
	}
}

// TestStartsTUI checks -t, automatic fallback when no graphical display is
// available, -E -t fallback, -l with -t, and incompatible flag combinations.
func TestStartsTUI(t *testing.T) {
	var got uiConfig
	tuiStarted := 0
	guiStarted := 0
	realTUI, realGUI, realHas := startTUI, startGUI, hasGUI
	defer func() {
		startTUI, startGUI, hasGUI = realTUI, realGUI, realHas
	}()
	startTUI = func(c uiConfig, stderr io.Writer) int {
		got = c
		tuiStarted++
		return 0
	}
	startGUI = func(c uiConfig, stderr io.Writer) int {
		guiStarted++
		return 0
	}

	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	writeFile(t, filepath.Join(dir, "a.txt"), "hello\n")

	// -t forces TUI even when a graphical display is available.
	hasGUI = func() bool { return true }
	code, _, stderr := gamgee(t, dir, "", "-t", "a.txt")
	if code != 0 || stderr != "" || tuiStarted != 1 || guiStarted != 0 {
		t.Fatalf("gamgee -t = %d, %q, tui=%d gui=%d; want 0, empty, 1, 0", code, stderr, tuiStarted, guiStarted)
	}
	if !slices.Equal(got.core.Files, []string{"a.txt"}) || !got.core.Restore || got.core.SaveIdle <= 0 {
		t.Errorf("tui uiConfig = files:%q restore:%v saveIdle:%v", got.core.Files, got.core.Restore, got.core.SaveIdle)
	}

	// Without a graphical display, default invocation falls back to TUI.
	hasGUI = func() bool { return false }
	code, _, stderr = gamgee(t, dir, "", "a.txt")
	if code != 0 || stderr != "" || tuiStarted != 2 || guiStarted != 0 {
		t.Fatalf("fallback gamgee = %d, %q, tui=%d gui=%d; want 0, empty, 2, 0", code, stderr, tuiStarted, guiStarted)
	}

	// -E -t with no running editor starts TUI with open commands even when GUI exists.
	runDir := testRuntimeDir(t)
	t.Setenv("XDG_RUNTIME_DIR", runDir)
	t.Setenv(remote.EnvSocket, "")
	t.Setenv(remote.EnvShellToken, "")
	hasGUI = func() bool { return true }
	code, _, stderr = gamgee(t, dir, "", "-E", "-t", "a.txt:1")
	if code != 0 || stderr != "" || tuiStarted != 3 || guiStarted != 0 {
		t.Fatalf("gamgee -E -t = %d, %q, tui=%d gui=%d; want 0, empty, 3, 0", code, stderr, tuiStarted, guiStarted)
	}
	wantCmds := []string{testOpenCmd(dir, "a.txt"), "1"}
	if !slices.Equal(got.commands, wantCmds) {
		t.Errorf("-E -t commands = %q, want %q", got.commands, wantCmds)
	}

	// -t with -l loads the session and starts TUI.
	sessPath := filepath.Join(dir, "s.toml")
	writeFile(t, sessPath, "version = 1\n")
	code, _, stderr = gamgee(t, dir, "", "-t", "-l", sessPath)
	if code != 0 || stderr != "" || tuiStarted != 4 || got.core.Session == nil {
		t.Fatalf("gamgee -t -l = %d, %q, tui=%d session=%v", code, stderr, tuiStarted, got.core.Session != nil)
	}

	// Incompatible flag combinations fail with status 2.
	for _, args := range [][]string{
		{"-t", "-d"},
		{"-t", "-R"},
		{"-t", "-S", ",p"},
		{"-t", "-e", ",p"},
		{"-t", "-B", "a.txt"},
	} {
		code, _, stderr = gamgee(t, dir, "", args...)
		if code != 2 || stderr == "" {
			t.Errorf("gamgee %q = %d, %q; want 2 and error", args, code, stderr)
		}
	}

	// TERM=dumb rejects TUI cleanly.
	startTUI = realTUI
	t.Setenv("TERM", "dumb")
	code, _, stderr = gamgee(t, dir, "", "-t")
	if code != 1 || !strings.Contains(stderr, "TERM=dumb") {
		t.Errorf("gamgee -t on TERM=dumb = %d, %q; want 1 and TERM=dumb notice", code, stderr)
	}

	// Non-terminal stdin or stdout rejects TUI cleanly (explicit -t,
	// automatic display fallback, and -E fallback).
	t.Setenv("TERM", "xterm-256color")
	for _, tc := range []struct {
		name string
		gui  bool
		args []string
	}{
		{"explicit -t", true, []string{"-t"}},
		{"display fallback", false, []string{"a.txt"}},
		{"-E fallback", false, []string{"-E", "a.txt"}},
	} {
		hasGUI = func() bool { return tc.gui }
		code, _, stderr = gamgee(t, dir, "", tc.args...)
		if code != 1 || !strings.Contains(stderr, "requires a terminal") {
			t.Errorf("%s without terminal = %d, %q; want 1 and terminal notice", tc.name, code, stderr)
		}
	}

	// Regular *os.File streams (such as /dev/null and a file) are also
	// rejected by IsTerminal.
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	outFile, err := os.Create(filepath.Join(dir, "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer outFile.Close()
	var errb bytes.Buffer
	hasGUI = func() bool { return true }
	if code := run([]string{"-t"}, devNull, outFile, &errb); code != 1 || !strings.Contains(errb.String(), "requires a terminal") {
		t.Errorf("gamgee -t with file stdio = %d, %q; want 1 and terminal notice", code, errb.String())
	}
}

// TestOpenCommandsSymlinkCwd verifies that openCommands resolves relative paths
// against the physical working directory rather than $PWD, matching the host.
func TestOpenCommandsSymlinkCwd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX $PWD symlink handling")
	}
	base := t.TempDir()
	if real, err := filepath.EvalSymlinks(base); err == nil {
		base = real
	}
	realDir := filepath.Join(base, "real")
	linkDir := filepath.Join(base, "link")
	writeFile(t, filepath.Join(realDir, "foo.c"), "one\ntwo\n")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	t.Chdir(linkDir)
	t.Setenv("PWD", linkDir)

	cmds, path, err := openCommands("foo.c:2")
	if err != nil {
		t.Fatalf("openCommands: %v", err)
	}
	wantPath := filepath.Join(realDir, "foo.c")
	wantCmds := []string{"B " + core.QuoteName(wantPath), "2"}
	if path != wantPath || !slices.Equal(cmds, wantCmds) {
		t.Errorf("openCommands = (%q, %q), want (%q, %q)", cmds, path, wantCmds, wantPath)
	}
}
