package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/session"
)

func runLine(t *testing.T, cfg Config, input string) (stdout, stderr, status string) {
	t.Helper()
	cfg.Line = true
	var out, errb bytes.Buffer
	status = Run(cfg, strings.NewReader(input), &out, &errb)
	return out.String(), errb.String(), status
}

func TestSessionLineSaveLoad(t *testing.T) {
	dir, _ := saveDir(t)
	sub := filepath.Join(dir, "work")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sub, "a.txt"), "alpha\nbeta\ngamma\n")
	writeFile(t, filepath.Join(sub, "b.txt"), "one\ntwo\n")
	writeFile(t, filepath.Join(sub, "unread.txt"), "not yet read\n")

	// Open files, edit a.txt, set explicit options, create a nameless
	// buffer, move dot/mark, set a search pattern, and save to default path.
	cmds := strings.Join([]string{
		"cd work",
		"B a.txt unread.txt b.txt",
		"b a.txt",
		"2",
		"k",
		"2a/ edited/",
		"o tab=4 expand norescue",
		"/beta/",
		"b ",
		"a/scratch text\\n/",
		"b a.txt",
		"S",
		"q",
		"q",
	}, "\n") + "\n"

	_, stderr, status := runLine(t, Config{}, cmds)
	if status != "0" {
		t.Fatalf("save status = %q, stderr = %q", status, stderr)
	}
	if !strings.Contains(stderr, "~/.local/state/gamgee/session.toml\n") {
		t.Errorf("stderr did not report saved session path: %q", stderr)
	}
	defPath, err := session.Path()
	if err != nil {
		t.Fatal(err)
	}
	sess, warnings, err := session.Read(defPath)
	if err != nil {
		t.Fatalf("Read(%q): %v", defPath, err)
	}
	if len(warnings) != 0 {
		t.Errorf("unexpected warnings: %v", warnings)
	}
	if sess.Cwd != sub {
		t.Errorf("Cwd = %q, want %q", sess.Cwd, sub)
	}
	if sess.LastPattern != "beta" {
		t.Errorf("LastPattern = %q, want %q", sess.LastPattern, "beta")
	}
	if len(sess.Files) != 4 {
		t.Fatalf("len(Files) = %d, want 4: %+v", len(sess.Files), sess.Files)
	}
	if !sess.Files[3].Unread {
		t.Errorf("unread.txt Unread = false, want true: %+v", sess.Files[3])
	}

	// Start in a different directory with no files and run L with no args.
	t.Chdir(dir)
	loadCmds := strings.Join([]string{
		"L",
		"!pwd",
		"n",
		"P",
		"o",
		",p",
		"=",
		"'=",
		"u",
		",p",
		"b ",
		",p",
		"q",
		"q",
	}, "\n") + "\n"

	stdout, stderr, status := runLine(t, Config{}, loadCmds)
	if status != "0" {
		t.Fatalf("load status = %q, stderr = %q", status, stderr)
	}
	if !strings.Contains(stdout, sub+"\n") {
		t.Errorf("pwd after L = %q, want %q", stdout, sub)
	}
	// First ,p prints the dirty saved text; u reverts to disk text; second
	// ,p prints original disk text; b <space> switches to nameless buffer.
	wantOut := strings.Join([]string{
		sub,
		"alpha",
		"beta",
		" editedgamma",
		"alpha",
		"beta",
		"gamma",
		"scratch text",
	}, "\n") + "\n"
	if stdout != wantOut {
		t.Errorf("stdout =\n%q\nwant:\n%q", stdout, wantOut)
	}
	// Check menu order, dirty flags, explicit options, and unread state.
	if !strings.Contains(stderr, "'-. a.txt\n") {
		t.Errorf("expected modified current a.txt in stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, " -  unread.txt\n") {
		t.Errorf("expected unread.txt in stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "tab=4 expand noindent notrim nofinalnl reload nocrlf norescue\n") {
		t.Errorf("expected explicit options restored in stderr:\n%s", stderr)
	}
}

func TestSessionDirtyDiskWarningOnWrite(t *testing.T) {
	dir, _ := saveDir(t)
	writeFile(t, "a.txt", "before\n")
	sessPath := filepath.Join(dir, "my session.toml")

	// Modify a.txt and save session to a path containing a space.
	_, stderr, status := runLine(t, Config{Files: []string{"a.txt"}}, "1c/edited\\n/\nS my\\ session.toml\nq\nq\n")
	if status != "0" {
		t.Fatalf("save failed: %q, stderr=%q", status, stderr)
	}

	// Change a.txt on disk behind the editor's back with a newer mtime.
	writeFile(t, "a.txt", "changed on disk\n")
	future := time.Now().Add(5 * time.Second)
	if err := os.Chtimes("a.txt", future, future); err != nil {
		t.Fatal(err)
	}

	// Load via -l and try w: first w must warn, second w writes it.
	_, stderr, status = runLine(t, Config{Load: sessPath}, "w\nq\nq\n")
	if status != "0" {
		t.Fatalf("load failed: %q, stderr=%q", status, stderr)
	}
	if !strings.Contains(stderr, "write might change good version") {
		t.Errorf("expected write-date warning, got stderr:\n%s", stderr)
	}
	if got := readFile(t, "a.txt"); got != "changed on disk\n" {
		t.Errorf("a.txt was overwritten despite warning: %q", got)
	}
}

func TestSessionRawAndCRLF(t *testing.T) {
	dir, _ := saveDir(t)
	writeFile(t, "raw.bin", "caf\xe9\x00\n")
	writeFile(t, "dos.txt", "one\r\ntwo\r\n")
	sessPath := filepath.Join(dir, "s.toml")

	_, stderr, status := runLine(t, Config{Files: []string{"raw.bin", "dos.txt"}},
		"b raw.bin\n$a/more/\nb dos.txt\n$a/three\\n/\nS s.toml\nq\nq\n")
	if status != "0" {
		t.Fatalf("save failed: %q, stderr=%q", status, stderr)
	}

	// Delete dos.txt on disk to check that FoundCRLF is also preserved when
	// disk backing is gone.
	if err := os.Remove("dos.txt"); err != nil {
		t.Fatal(err)
	}

	_, stderr, status = runLine(t, Config{Load: sessPath}, "b raw.bin\nw\nb dos.txt\nw\nq\n")
	if status != "0" {
		t.Fatalf("load failed: %q, stderr=%q", status, stderr)
	}
	if got := readFile(t, "raw.bin"); got != "caf\xe9\x00\nmore" {
		t.Errorf("raw.bin = %q, want %q", got, "caf\xe9\x00\nmore")
	}
	if got := readFile(t, "dos.txt"); got != "one\r\ntwo\r\nthree\r\n" {
		t.Errorf("dos.txt = %q, want CRLF preserved", got)
	}
}

func TestSessionLoadDirtyConfirmation(t *testing.T) {
	_, _ = saveDir(t)
	writeFile(t, "a.txt", "hello\n")
	writeFile(t, "b.txt", "world\n")

	// Create two clean sessions.
	runLine(t, Config{Files: []string{"a.txt"}}, "S s1.toml\nq\n")
	runLine(t, Config{Files: []string{"b.txt"}}, "S s2.toml\nq\n")

	// Dirty current file: first L s1 warns ?changed files; inspecting with
	// n and repeating L s1 succeeds.
	stdout, stderr, _ := runLine(t, Config{Files: []string{"b.txt"}},
		"1a/dirty/\nL s1.toml\nn\nL s1.toml\n,p\nq\n")
	if !strings.Contains(stderr, "?changed files\n") {
		t.Errorf("expected ?changed files, got stderr:\n%s", stderr)
	}
	if stdout != "hello\n" {
		t.Errorf("stdout = %q, want %q", stdout, "hello\n")
	}

	// Switching target path (L s1 -> L s2) warns again for s2; editing in
	// between also resets confirmation.
	stdout, stderr, _ = runLine(t, Config{Files: []string{"b.txt"}},
		"1a/dirty/\nL s1.toml\nL s2.toml\n1a/more/\nL s2.toml\nL s2.toml\n,p\nq\n")
	if got := strings.Count(stderr, "?changed files\n"); got != 3 {
		t.Errorf("?changed files count = %d, want 3; stderr:\n%s", got, stderr)
	}
	if stdout != "world\n" {
		t.Errorf("stdout = %q, want %q", stdout, "world\n")
	}
}

func TestSessionLoadErrorsKeepState(t *testing.T) {
	_, _ = saveDir(t)
	writeFile(t, "a.txt", "keep me\n")
	writeFile(t, "bad.toml", "version = 99\n")

	stdout, stderr, status := runLine(t, Config{Files: []string{"a.txt"}},
		"L missing.toml\nL bad.toml\n,p\nq\n")
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, stderr)
	}
	if !strings.Contains(stderr, "?can't open") || !strings.Contains(stderr, "unsupported session version 99") {
		t.Errorf("stderr = %q", stderr)
	}
	if stdout != "keep me\n" {
		t.Errorf("stdout = %q, want existing buffer untouched", stdout)
	}
}

func TestSessionMissingCwdAndMissingFileWarn(t *testing.T) {
	dir, _ := saveDir(t)
	sub := filepath.Join(dir, "gone")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sub, "vanish.txt"), "bye\n")
	writeFile(t, filepath.Join(dir, "stay.txt"), "still here\n")
	sessPath := filepath.Join(dir, "s.toml")

	runLine(t, Config{}, "cd gone\nB vanish.txt ../stay.txt\nb vanish.txt\nS ../s.toml\nq\n")
	t.Chdir(dir)
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, status := runLine(t, Config{Load: sessPath}, "b stay.txt\n,p\nq\n")
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, stderr)
	}
	if !strings.Contains(stderr, "?warning: chdir") {
		t.Errorf("expected chdir warning, got stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "?warning: can't open") {
		t.Errorf("expected missing-file warning, got stderr:\n%s", stderr)
	}
	if stdout != "still here\n" {
		t.Errorf("stdout = %q, want %q", stdout, "still here\n")
	}
}

func TestSessionStreamModeRejected(t *testing.T) {
	_, _ = saveDir(t)
	for _, cmd := range []string{"S", "L"} {
		var out, errb bytes.Buffer
		status := Run(Config{
			Stream:  true,
			Scripts: []ScriptSource{{Value: cmd}},
		}, strings.NewReader("hi\n"), &out, &errb)
		if status == "0" || !strings.Contains(errb.String(), "not allowed in stream mode") {
			t.Errorf("stream %s = status %q, stderr %q", cmd, status, errb.String())
		}
	}
}

func TestSessionLoadNestedRejected(t *testing.T) {
	dir, _ := saveDir(t)
	writeFile(t, "a.txt", "abcdef\n")
	sessPath := filepath.Join(dir, "s.toml")
	runLine(t, Config{Files: []string{"a.txt"}}, "S "+sessPath+"\nq\n")

	cases := []struct {
		name string
		cmds string
	}{
		{
			name: "brace group",
			cmds: ",{\nL " + sessPath + "\n0a/x/\na/y/\n}\nq\n",
		},
		{
			name: "x loop",
			cmds: ",x/./ L " + sessPath + "\nq\n",
		},
		{
			name: "X loop",
			cmds: "X L " + sessPath + "\nq\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, stderr, status := runLine(t, Config{Files: []string{"a.txt"}}, tc.cmds)
			if status != "0" {
				t.Fatalf("status = %q, stderr = %q", status, stderr)
			}
			if strings.Contains(stderr, "panic:") {
				t.Fatalf("unexpected panic: %q", stderr)
			}
			if !strings.Contains(stderr, "not allowed") {
				t.Errorf("expected error for nested L, got stderr %q", stderr)
			}
		})
	}
}
