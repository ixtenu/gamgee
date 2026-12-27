package core

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestShellEnvEdgeCases(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// Pre-populate stale variables in the parent environment so we verify
	// that shell commands without a file context (or via B <...) overwrite
	// them with empty strings instead of inheriting stale values.
	t.Setenv("samfile", "stale")
	t.Setenv("samline", "99")
	t.Setenv("samcol", "99")
	t.Setenv("samdot", "#9,#9")
	t.Setenv("samword", "stale")
	t.Setenv("sammod", "1")

	longWord := strings.Repeat("a", maxSamWord+5)
	if err := os.WriteFile(filepath.Join(dir, "edge.txt"),
		[]byte(longWord+"\n"+string([]byte{'o', 'k', 0xff, 'x', '\n'})), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.txt"), []byte("hi\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	script := strings.Join([]string{
		// Oversized identifier at caret and oversized single-line selection both yield empty samword.
		"#5 {",
		`!printf 'longcaret=[%s]\n' "$samword"`,
		"}",
		"#0,#1025 {",
		`!printf 'longsel=[%s]\n' "$samword"`,
		"}",
		// Selection of exactly maxSamWord runes succeeds.
		"#0,#1024 {",
		`!printf 'maxsel=%d\n' "${#samword}"`,
		"}",
		// Raw non-UTF-8 byte stops word expansion and blanks selection.
		"2-#0+#1 {",
		`!printf 'rawcaret=[%s]\n' "$samword"`,
		"}",
		"2-#0+#0,2-#0+#4 {",
		`!printf 'rawsel=[%s]\n' "$samword"`,
		"}",
		// B <command runs against temporary flist and clears stale vars.
		`B <sh -c 'printf "flist=[%s,%s,%s,%s,%s,%s]\n" "$samfile" "$samline" "$samcol" "$samdot" "$samword" "$sammod" >&2; echo other.txt'`,
		// Closing all files clears stale vars too.
		"D other.txt",
		"D edge.txt",
		`!printf 'nofile=[%s,%s,%s,%s,%s,%s]\n' "$samfile" "$samline" "$samcol" "$samdot" "$samword" "$sammod"`,
		"q",
		"",
	}, "\n")

	wantOut := strings.Join([]string{
		"longcaret=[]",
		"longsel=[]",
		"maxsel=1024",
		"rawcaret=[ok]",
		"rawsel=[]",
		"nofile=[,,,,,]",
		"",
	}, "\n")
	if runtime.GOOS == "windows" {
		script = strings.Join([]string{
			"#5 {",
			`!if defined samword (echo longcaret=[%samword%]) else (echo longcaret=[])`,
			"}",
			"#0,#1025 {",
			`!if defined samword (echo longsel=[%samword%]) else (echo longsel=[])`,
			"}",
			"#0,#1024 {",
			`!echo maxsel=%samword%`,
			"}",
			"2-#0+#1 {",
			`!if defined samword (echo rawcaret=[%samword%]) else (echo rawcaret=[])`,
			"}",
			"2-#0+#0,2-#0+#4 {",
			`!if defined samword (echo rawsel=[%samword%]) else (echo rawsel=[])`,
			"}",
			`B <powershell.exe -NoProfile -Command "[Console]::Error.WriteLine(\"flist=[$env:samfile,$env:samline,$env:samcol,$env:samdot,$env:samword,$env:sammod]\"); Write-Output 'other.txt'"`,
			"D other.txt",
			"D edge.txt",
			`!powershell.exe -NoProfile -Command "Write-Output \"nofile=[$env:samfile,$env:samline,$env:samcol,$env:samdot,$env:samword,$env:sammod]\""`,
			"q",
			"",
		}, "\n")
		wantOut = strings.Join([]string{
			"longcaret=[]",
			"longsel=[]",
			"maxsel=" + strings.Repeat("a", maxSamWord),
			"rawcaret=[ok]",
			"rawsel=[]",
			"nofile=[,,,,,]",
			"",
		}, "\n")
	}

	var out, errb bytes.Buffer
	status := Run(Config{Line: true, Files: []string{"edge.txt"}}, strings.NewReader(script), &out, &errb)
	if status != "0" {
		t.Fatalf("status = %q, stderr:\n%s", status, errb.String())
	}
	if out.String() != wantOut {
		t.Errorf("stdout:\n%s\nwant:\n%s", out.String(), wantOut)
	}
	if !strings.Contains(errb.String(), "flist=[,,,,,]\n") {
		t.Errorf("stderr did not clear stale vars in B <command:\n%s", errb.String())
	}
}

func TestCheckErrsByteCap(t *testing.T) {
	dir := t.TempDir()
	// Build a single long line whose 32 KiB boundary falls inside a 3-byte
	// UTF-8 rune ("é" is 2 bytes, "€" is 3 bytes).
	errfile := filepath.Join(dir, "sam.err")
	prefix := strings.Repeat("a", errMaxBytes-1)
	content := prefix + "€tail\n"
	if err := os.WriteFile(errfile, []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	s := newSam(strings.NewReader(""), &out, &errb)
	s.downloaded = true
	s.cmd = s.newfile()
	s.cmd.unread = false
	s.seq = 1

	s.checkerrs(errfile)
	s.fileupdate(s.cmd, false, false)

	got := string(s.cmd.b.c)
	want := prefix + "\n(sam: more in " + errfile + ")\n"
	if got != want {
		t.Errorf("checkerrs len=%d (want %d); tail=%q, want tail=%q",
			len(got), len(want), got[max(0, len(got)-80):], want[max(0, len(want)-80):])
	}
	if strings.ContainsRune(got, '\uFFFD') {
		t.Errorf("checkerrs split a UTF-8 rune at the byte cap")
	}

	// Exact byte cap (no extra bytes) must not emit "(sam: more in ...)".
	exact := strings.Repeat("b", errMaxBytes-1) + "\n"
	if err := os.WriteFile(errfile, []byte(exact), 0o666); err != nil {
		t.Fatal(err)
	}
	s2 := newSam(strings.NewReader(""), &out, &errb)
	s2.downloaded = true
	s2.cmd = s2.newfile()
	s2.cmd.unread = false
	s2.seq = 1
	s2.checkerrs(errfile)
	s2.fileupdate(s2.cmd, false, false)
	if got2 := string(s2.cmd.b.c); got2 != exact {
		t.Errorf("exact byte cap: len=%d, want %d; suffix=%q", len(got2), len(exact), got2[max(0, len(got2)-40):])
	}
}

// TestShellWriteBrokenPipe checks that piping a large file into a > command
// that exits before reading all of stdin (such as head -n 1) does not fail with
// a broken-pipe I/O error or drop the command's output in graphical mode.
func TestShellWriteBrokenPipe(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// Exceed a typical 64 KiB pipe buffer so writeio hits EPIPE once
	// head -n 1 exits.
	body := "first line\n" + strings.Repeat("0123456789abcdef0123456789abcdef\n", 8192)
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(body), 0o666); err != nil {
		t.Fatal(err)
	}

	headCmd := "head -n 1"
	if runtime.GOOS == "windows" {
		headCmd = `powershell.exe -NoProfile -Command "[Console]::In.ReadLine()"`
	}

	// Line-editor mode.
	var out, errb bytes.Buffer
	status := Run(Config{Line: true, Files: []string{"big.txt"}},
		strings.NewReader(",>"+headCmd+"\nq\n"), &out, &errb)
	if status != "0" {
		t.Fatalf("line mode status = %q, stderr = %q", status, errb.String())
	}
	if out.String() != "first line\n" {
		t.Errorf("line mode stdout = %q, want %q", out.String(), "first line\n")
	}
	if strings.Contains(errb.String(), "broken pipe") || strings.Contains(errb.String(), "I/O error") {
		t.Errorf("line mode unexpected error on stderr: %q", errb.String())
	}

	// Graphical (downloaded) mode: checkerrs must still show head's output
	// in the command window instead of unwinding through syserror.
	t.Setenv("USER", "gamgee-test-bpipe")
	var gout, gerr bytes.Buffer
	s := newSam(strings.NewReader(""), &gout, &gerr)
	t.Cleanup(func() { os.Remove(s.samerr()) })
	s.downloaded = true
	s.cmd = s.newfile()
	s.cmd.unread = false
	f := s.newfile()
	f.unread = false
	s.bufinsert(&f.b, 0, []rune(body))
	s.addr = Address{r: Range{0, f.b.nc()}, f: f}
	s.seq = 1

	completed := s.protect(func() {
		s.shell(f, '>', []rune(headCmd), 0)
	})
	if !completed {
		s.fileupdate(s.cmd, false, false)
		t.Fatalf("downloaded > unwound via hiccough; cmd=%q", string(s.cmd.b.c))
	}
	s.fileupdate(s.cmd, false, false)
	if got := string(s.cmd.b.c); got != "first line\n!\n" {
		t.Errorf("downloaded cmd output = %q, want %q", got, "first line\n!\n")
	}
	if s.bpipeok {
		t.Errorf("s.bpipeok left true after > command")
	}

	// Failed | shell start on large input and out-of-order < inside {} must
	// unwind cleanly without blocking or leaving dirty state.
	out.Reset()
	errb.Reset()
	status = Run(Config{Line: true, Shell: filepath.Join(dir, "no-such-shell"), Files: []string{"big.txt"}},
		strings.NewReader(",|cat\nq\n"), &out, &errb)
	if status != "0" || !strings.Contains(errb.String(), "can't fork") {
		t.Errorf("failed | start: status=%q stderr=%q", status, errb.String())
	}
	out.Reset()
	errb.Reset()
	status = Run(Config{Line: true, Shell: filepath.Join(dir, "no-such-shell"), Files: []string{"big.txt"}},
		strings.NewReader("!echo hi\nq\n"), &out, &errb)
	if status != "0" || !strings.Contains(errb.String(), "can't fork") || strings.Contains(errb.String(), "!\n") {
		t.Errorf("failed ! start: status=%q stderr=%q", status, errb.String())
	}
	out.Reset()
	errb.Reset()
	status = Run(Config{Line: true, Files: []string{"big.txt"}},
		strings.NewReader("{\n10d\n1<echo hi\n}\nq\n"), &out, &errb)
	if status != "0" || !strings.Contains(errb.String(), "changes not in sequence") {
		t.Errorf("out-of-order <: status=%q stderr=%q", status, errb.String())
	}
}
