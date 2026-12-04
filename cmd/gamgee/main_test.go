package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/remote"
)

// gamgee runs the command in dir with the given arguments and input.
// The user's own configuration is kept out of the way unless the test
// puts one in dir/config/gamgee.
func gamgee(t *testing.T, dir, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", "")
	var out, errb bytes.Buffer
	code = run(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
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
	writeFile(t, filepath.Join(dir, "f"), "hello\n")
	code, stdout, stderr := gamgee(t, dir, ",p\n", "-d", "f")
	if code != 0 || stdout != "hello\n" || stderr != " -. f\n" {
		t.Errorf("gamgee -d f = %d, %q, %q; want 0, %q, %q", code, stdout, stderr, "hello\n", " -. f\n")
	}
}

// TestStartsGUI checks that without -d the command starts the graphical
// interface, handing it the files, the options and the configuration file's
// settings for the display.
func TestStartsGUI(t *testing.T) {
	var got guiConfig
	started := 0
	real := startGUI
	startGUI = func(c guiConfig, stderr io.Writer) int {
		got = c
		started++
		return 0
	}
	defer func() { startGUI = real }()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config", "gamgee", "config.toml"), `
[options]
indent = true

[font]
family = "Go"
size = 14

[colors]
background = "seashell"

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
	// Unwritten changes are saved in the state directory, as the window
	// goes as well as at the end, and the window opens again what was
	// saved there.
	if want := filepath.Join(dir, ".local", "state", "gamgee"); got.core.SaveDir != want || !got.core.Restore || got.core.SaveIdle <= 0 {
		t.Errorf("SaveDir, Restore, SaveIdle = %q, %v, %v; want %q, true, more than 0", got.core.SaveDir, got.core.Restore, got.core.SaveIdle, want)
	}
	if got.file.Font.Family != "Go" || got.file.Font.Size != 14 {
		t.Errorf("font = %+v", got.file.Font)
	}
	if len(got.file.Colors.Background) != 1 {
		t.Errorf("background = %v", got.file.Colors.Background)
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
	if a, _ := got.file.Keys.Lookup(k); a.Command != keys.Bol {
		t.Errorf("default C-a is bound to %v, want bol", a.Command)
	}
}

// TestRemoteOpen checks that -B sends a running editor the commands that
// open the named files.
func TestRemoteOpen(t *testing.T) {
	dir := t.TempDir()
	// A socket's path must be short; the test's directory may not be.
	run, err := os.MkdirTemp("/tmp", "gg")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(run)
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv(remote.EnvSocket, "")
	writeFile(t, filepath.Join(dir, "a.go"), "package a\n")
	writeFile(t, filepath.Join(dir, "odd:7"), "named like a line reference\n")

	code, _, stderr := gamgee(t, dir, "", "-B", "a.go")
	if code != 1 || !strings.Contains(stderr, "no running gamgee") {
		t.Errorf("gamgee -B with no editor = %d, %q; want 1 and an explanation", code, stderr)
	}

	srv, err := remote.Listen(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	code, _, stderr = gamgee(t, dir, "", "-B", "a.go:12", "new.txt", "odd:7", "my file.txt:3", `back\slash`)
	if code != 0 || stderr != "" {
		t.Fatalf("gamgee -B = %d, %q; want 0 and no complaint", code, stderr)
	}
	// The directory's name may have spaces in it too.
	B := func(name string) string { return "B " + core.QuoteName(filepath.Join(dir, name)) }
	want := []string{
		B("a.go"), "12",
		B("new.txt"),
		B("odd:7"),
		B("my file.txt"), "3",
		B(`back\slash`),
	}
	var got []string
	for {
		cmd, ok := srv.Next()
		if !ok {
			break
		}
		got = append(got, cmd)
	}
	if !slices.Equal(got, want) {
		t.Errorf("the editor was sent %q, want %q", got, want)
	}

	for _, args := range [][]string{{"-B"}, {"-B", "-d", "a.go"}, {"-B", "two\nlines"}} {
		if code, _, stderr := gamgee(t, dir, "", args...); code == 0 || stderr == "" {
			t.Errorf("gamgee %q = %d, %q; want a failure and an explanation", args, code, stderr)
		}
	}
}

func TestVersion(t *testing.T) {
	code, stdout, _ := gamgee(t, t.TempDir(), "", "-version")
	if code != 0 || !strings.HasPrefix(stdout, "gamgee ") {
		t.Errorf("gamgee -version = %d, %q", code, stdout)
	}
}

func TestBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"-z"},
		{"-d", "-o", "bogus"},
		{"-d", "-o", "tab=0"},
		{"-d", "-R"},
	} {
		code, _, stderr := gamgee(t, t.TempDir(), "", args...)
		if code != 2 || stderr == "" {
			t.Errorf("gamgee %q = %d, %q; want 2 and a message", args, code, stderr)
		}
	}
}

// The layers below .editorconfig: the configuration file overrides the
// built-in defaults, and the command line overrides the configuration file.
func TestConfigLayers(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config/gamgee/config.toml"), "[options]\ntab = 4\nexpand = true\n")

	_, _, stderr := gamgee(t, dir, "o\n", "-d")
	if want := " -. \ntab=4 expand noindent notrim reload nocrlf rescue\n"; stderr != want {
		t.Errorf("with config file: stderr = %q, want %q", stderr, want)
	}
	_, _, stderr = gamgee(t, dir, "o\n", "-d", "-o", "tab=2", "-a")
	if want := " -. \ntab=2 expand indent notrim reload nocrlf rescue\n"; stderr != want {
		t.Errorf("with config file and flags: stderr = %q, want %q", stderr, want)
	}
}

func TestConfigShell(t *testing.T) {
	dir := t.TempDir()
	shell := filepath.Join(dir, "myshell")
	writeFile(t, shell, "#!/bin/sh\necho ran by myshell: \"$2\"\n")
	if err := os.Chmod(shell, 0777); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "c.toml"), "shell = \""+shell+"\"\n")
	_, stdout, _ := gamgee(t, dir, "!some command\n", "-d", "-config", "c.toml")
	if want := "ran by myshell: some command\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestConfigProblems(t *testing.T) {
	dir := t.TempDir()

	// A named file that is missing or broken stops the editor.
	code, _, stderr := gamgee(t, dir, "", "-d", "-config", "absent.toml")
	if code != 2 || !strings.Contains(stderr, "absent.toml") {
		t.Errorf("missing -config file: %d, %q; want 2 and the file name", code, stderr)
	}
	writeFile(t, filepath.Join(dir, "bad.toml"), "[options]\ntab = 99\n")
	code, _, stderr = gamgee(t, dir, "", "-d", "-config", "bad.toml")
	if code != 2 || !strings.Contains(stderr, "tab width") {
		t.Errorf("invalid -config file: %d, %q; want 2 and the reason", code, stderr)
	}

	// A broken default file is reported, and editing goes ahead without it.
	writeFile(t, filepath.Join(dir, "config/gamgee/config.toml"), "[options]\ntab = 99\n")
	code, _, stderr = gamgee(t, dir, "o\n", "-d")
	if code != 0 || !strings.Contains(stderr, "tab width must be between 1 and 32; the file is not used\n") ||
		!strings.Contains(stderr, "tab=8 noexpand noindent notrim reload nocrlf rescue\n") {
		t.Errorf("invalid default file: %d, %q; want 0, the reason, and default options", code, stderr)
	}

	// But not what it says about saving unwritten changes, if that can be
	// read; and if it cannot, nothing is saved.
	for _, c := range []struct {
		name, text, warning, private, public string
	}{
		{"mistake elsewhere", "norescue = [\"~/Private\"]\n[options]\ntab = 99\n",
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
		want := " -. Private/a\ntab=8 noexpand noindent notrim reload nocrlf " + c.private + "\n" +
			" -. b\ntab=8 noexpand noindent notrim reload nocrlf " + c.public + "\n"
		if code != 0 || !strings.Contains(stderr, c.warning) || !strings.HasSuffix(stderr, want) {
			t.Errorf("%s: %d, %q; want 0, %q, and to end %q", c.name, code, stderr, c.warning, want)
		}
	}

	// Unknown keys are reported and the rest of the file is used.
	writeFile(t, filepath.Join(dir, "config/gamgee/config.toml"), "colour = 1\n[options]\ntab = 3\n")
	code, _, stderr = gamgee(t, dir, "o\n", "-d")
	if code != 0 || !strings.Contains(stderr, `unknown key "colour"`) || !strings.Contains(stderr, "tab=3 ") {
		t.Errorf("unknown key: %d, %q; want 0, a warning, and tab=3", code, stderr)
	}
}
