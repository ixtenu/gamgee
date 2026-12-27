//go:build windows

package core

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsStatIdentity(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	if err := os.WriteFile(a, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	da, ok := statfile(a)
	if !ok || !da.known() || da.dev == 0 || da.qid == 0 {
		t.Fatalf("statfile(a) = %+v, %v; want non-zero dev and qid", da, ok)
	}
	f, err := os.Open(a)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dfd, ok := statfd(f)
	if !ok || dfd.dev != da.dev || dfd.qid != da.qid || dfd.size != da.size {
		t.Errorf("statfd(a) = %+v, %v; want match with statfile %+v", dfd, ok, da)
	}

	db, ok := statfile(b)
	if !ok || (db.dev == da.dev && db.qid == da.qid) {
		t.Errorf("distinct files reported same identity: a=%+v b=%+v", da, db)
	}
}

func TestWindowsPathsAndCaseInsensitiveMenu(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "Sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Sub", "Notes.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Opening the same file via backslashes, forward slashes, and mixed
	// case must reuse the single existing buffer without duplicating it.
	absLower := strings.ToLower(filepath.Join(dir, "sub", "notes.txt"))
	in := strings.Join([]string{
		`B Sub\Notes.txt`,
		`B sub/notes.txt`,
		`B ` + absLower,
		`b NOTES.TXT`,
		`,p`,
		`n`,
		`cd Sub`,
		`n`,
		`q`,
		``,
	}, "\n")
	var out, errb bytes.Buffer
	status := Run(Config{Line: true}, strings.NewReader(in), &out, &errb)
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, errb.String())
	}
	if out.String() != "hello\n" {
		t.Errorf("stdout = %q, want %q", out.String(), "hello\n")
	}
	if strings.Contains(errb.String(), "duplicate") {
		t.Errorf("case-variant open created duplicate: %q", errb.String())
	}
	if !strings.Contains(errb.String(), " -. Sub/Notes.txt\n") {
		t.Errorf("expected slash-normalized name in stderr:\n%s", errb.String())
	}
	if !strings.HasSuffix(errb.String(), " -. Notes.txt\n") {
		t.Errorf("cd Sub did not shorten Sub/Notes.txt to Notes.txt:\n%s", errb.String())
	}
}

func TestWindowsCRLFInputAndShell(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "data.txt"), []byte("from-disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// CR LF command input (-d stdin) and CR LF cmd.exe output (!, <, >, |,
	// B <) must all normalize cleanly to LF, and %samfile% must receive
	// native backslashes under cmd.exe so type %samfile% works.
	in := "B sub/data.txt\r\n" +
		"!echo %samfile%\r\n" +
		"!type %samfile%\r\n" +
		",<echo replaced\r\n" +
		",p\r\n" +
		"B <echo sub\\data.txt\r\n" +
		"q\r\nq\r\n"
	var out, errb bytes.Buffer
	status := Run(Config{Line: true}, strings.NewReader(in), &out, &errb)
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, errb.String())
	}
	wantOut := "sub\\data.txt\nfrom-disk\nreplaced\n"
	if out.String() != wantOut {
		t.Errorf("stdout = %q, want %q (stderr=%q)", out.String(), wantOut, errb.String())
	}
	if strings.Contains(out.String(), "\r") || strings.Contains(errb.String(), "\r") {
		t.Errorf("CR leaked into output: stdout=%q stderr=%q", out.String(), errb.String())
	}
}

func TestWindowsPowerShellDispatch(t *testing.T) {
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell.exe not found in PATH")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	var out, errb bytes.Buffer
	status := Run(Config{Line: true, Shell: ps}, strings.NewReader("!Write-Output ('ps-' + (2+2))\nq\n"), &out, &errb)
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, errb.String())
	}
	if out.String() != "ps-4\n" {
		t.Errorf("stdout = %q, want %q (stderr=%q)", out.String(), "ps-4\n", errb.String())
	}
}

func TestWindowsCompletionDrivePrefix(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SampleFile.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s := newSam(strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	f := s.newfile()
	prefix := filepath.Join(dir, "samp")
	s.bufinsert(&f.b, 0, []rune("see "+prefix))
	res := s.completion(f, f.b.nc(), true)
	if res.add != "leFile.txt" {
		t.Errorf("completion(%q) = %+v, want add=%q", prefix, res, "leFile.txt")
	}
}

func TestWindowsShellWindowUnsupported(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	var out, errb bytes.Buffer
	Run(Config{Line: true}, strings.NewReader("W\nq\n"), &out, &errb)
	if !strings.Contains(errb.String(), "?") {
		t.Errorf("W on Windows stderr = %q, want an error", errb.String())
	}
}

func TestWindowsWriteCaseInsensitive(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	if err := os.WriteFile("note.txt", []byte("original\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	// Changing the case of the write target on Windows must still trigger the
	// overwrite warning when the file changed on disk, preserve the external
	// edit on the first write, and mark the buffer clean after the second.
	in := strings.Join([]string{
		"a/X/",
		"!echo external edit > note.txt",
		"w NOTE.txt",
		"P",
		"w NOTE.txt",
		"P",
		"q",
		"",
	}, "\n")
	var out, errb bytes.Buffer
	status := Run(Config{Line: true, Files: []string{"note.txt"}}, strings.NewReader(in), &out, &errb)
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, errb.String())
	}
	if !strings.Contains(errb.String(), "write might change good version") {
		t.Errorf("first w NOTE.txt missing overwrite warning; stderr = %q", errb.String())
	}
	if !strings.Contains(errb.String(), "'-. note.txt\n") {
		t.Errorf("expected buffer dirty after warned first w NOTE.txt; stderr = %q", errb.String())
	}
	if !strings.HasSuffix(errb.String(), " -. note.txt\n") {
		t.Errorf("expected buffer clean after second w NOTE.txt; stderr = %q", errb.String())
	}
	if strings.Contains(errb.String(), "?changed files") {
		t.Errorf("unexpected ?changed files after second w NOTE.txt; stderr = %q", errb.String())
	}
	got, err := os.ReadFile("note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "Xoriginal\n" {
		t.Errorf("final note.txt = %q, want %q", string(got), "Xoriginal\n")
	}

	// Verify the first w NOTE.txt leaves the external edit intact on disk.
	if err := os.WriteFile("note2.txt", []byte("original\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	in2 := strings.Join([]string{
		"a/X/",
		"!echo external edit > note2.txt",
		"w NOTE2.txt",
		"q",
		"q",
		"",
	}, "\n")
	out.Reset()
	errb.Reset()
	status = Run(Config{Line: true, Files: []string{"note2.txt"}}, strings.NewReader(in2), &out, &errb)
	if status != "0" {
		t.Fatalf("second run status = %q, stderr = %q", status, errb.String())
	}
	got2, err := os.ReadFile("note2.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got2), "external edit") {
		t.Errorf("first w NOTE2.txt overwrote external edit; got %q", string(got2))
	}
}

func TestWindowsUNCDrivePrefix(t *testing.T) {
	if got := string(drivePrefix([]rune("//server/share/sub/"))); got != "//server/share" {
		t.Errorf("drivePrefix(//server/share/sub/) = %q, want //server/share", got)
	}
}
