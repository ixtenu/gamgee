package core

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/ixtenu/gamgee/internal/proto"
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

	fd, err := os.Open(errfile)
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	if !s.checkerrs(fd, errfile) {
		t.Errorf("checkerrs reported truncated=false, want true")
	}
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
	fd2, err := os.Open(errfile)
	if err != nil {
		t.Fatal(err)
	}
	defer fd2.Close()
	s2 := newSam(strings.NewReader(""), &out, &errb)
	s2.downloaded = true
	s2.cmd = s2.newfile()
	s2.cmd.unread = false
	s2.seq = 1
	if s2.checkerrs(fd2, errfile) {
		t.Errorf("exact byte cap: checkerrs reported truncated=true, want false")
	}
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
	var gout, gerr bytes.Buffer
	s := newSam(strings.NewReader(""), &gout, &gerr)
	t.Cleanup(s.cleanupErrFile)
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

// TestShellErrFileLifecycle checks that downloaded-mode shell commands use
// private temporary files in os.TempDir(), remove empty/non-truncated and
// interrupted files immediately, keep only the latest truncated file, and
// clean it up on exit.
func TestShellErrFileLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh/awk commands")
	}
	dir := t.TempDir()
	tmpDir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)

	listErrFiles := func() []string {
		entries, err := os.ReadDir(tmpDir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "gamgee-") && strings.HasSuffix(e.Name(), ".err") {
				names = append(names, filepath.Join(tmpDir, e.Name()))
			}
		}
		return names
	}

	var out, errb bytes.Buffer
	s := newSam(strings.NewReader(""), &out, &errb)
	t.Cleanup(s.cleanupErrFile)
	s.downloaded = true
	s.cmd = s.newfile()
	s.cmd.unread = false
	s.seq = 1

	runShell := func(cmd string) string {
		s.cmd.b.c = nil
		s.seq++
		if !s.protect(func() { s.shell(nil, '!', []rune(cmd), 0) }) {
			t.Fatalf("shell %q unwound via hiccough", cmd)
		}
		s.fileupdate(s.cmd, false, false)
		return string(s.cmd.b.c)
	}

	// Empty output leaves no temp file.
	if got := runShell("true"); got != "!\n" {
		t.Fatalf("empty output = %q, want %q", got, "!\n")
	}
	if files := listErrFiles(); len(files) != 0 {
		t.Fatalf("empty output left temp files: %v", files)
	}

	// Short (non-truncated) output displays completely and removes its file.
	if got := runShell("echo hello"); got != "hello\n!\n" {
		t.Fatalf("short output = %q, want %q", got, "hello\n!\n")
	}
	if files := listErrFiles(); len(files) != 0 {
		t.Fatalf("short output left temp files: %v", files)
	}

	// First truncated command keeps one mode-0600 file in tmpDir.
	got1 := runShell("awk 'BEGIN{for(i=0;i<210;i++)printf \"first-%d\\n\", i}'")
	files := listErrFiles()
	if len(files) != 1 {
		t.Fatalf("after first truncated command: files = %v, want 1", files)
	}
	firstFile := files[0]
	if !strings.Contains(got1, "(sam: more in "+firstFile+")\n") {
		t.Fatalf("command output missing path %q:\n%s", firstFile, got1[max(0, len(got1)-120):])
	}
	fi, err := os.Stat(firstFile)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("error file mode = %o, want 0600", perm)
	}
	data, err := os.ReadFile(firstFile)
	if err != nil || !strings.Contains(string(data), "first-209\n") {
		t.Errorf("first truncated file missing full output: err=%v", err)
	}

	// A subsequent non-truncated command removes its own file and leaves
	// the previously kept truncated file intact.
	if got := runShell("echo brief"); got != "brief\n!\n" {
		t.Fatalf("brief output = %q, want %q", got, "brief\n!\n")
	}
	if files = listErrFiles(); len(files) != 1 || files[0] != firstFile {
		t.Fatalf("after brief command: files = %v, want [%s]", files, firstFile)
	}

	// An interrupted shell command removes its own file and keeps firstFile.
	intr := make(chan struct{}, 1)
	s.intr = intr
	intr <- struct{}{}
	s.seq++
	if s.protect(func() { s.shell(nil, '!', []rune("sleep 5"), 0) }) {
		t.Fatalf("interrupted shell did not unwind")
	}
	s.intr = nil
	if files = listErrFiles(); len(files) != 1 || files[0] != firstFile {
		t.Fatalf("after interrupted command: files = %v, want [%s]", files, firstFile)
	}

	// A second truncated command replaces and removes firstFile.
	got2 := runShell("awk 'BEGIN{for(i=0;i<210;i++)printf \"second-%d\\n\", i}'")
	files = listErrFiles()
	if len(files) != 1 {
		t.Fatalf("after second truncated command: files = %v, want 1", files)
	}
	secondFile := files[0]
	if secondFile == firstFile {
		t.Fatalf("second truncated command reused %s", firstFile)
	}
	if _, err := os.Stat(firstFile); !os.IsNotExist(err) {
		t.Errorf("first truncated file %s still exists: %v", firstFile, err)
	}
	if !strings.Contains(got2, "(sam: more in "+secondFile+")\n") {
		t.Fatalf("second command output missing path %q", secondFile)
	}

	// Cleanup on exit removes the retained truncated file.
	s.cleanupErrFile()
	if files = listErrFiles(); len(files) != 0 {
		t.Fatalf("after cleanupErrFile: files = %v, want none", files)
	}
}

// TestShellErrFileConcurrent verifies that two downloaded-mode editors running
// shell commands concurrently do not clobber or cross-display each other's
// diagnostic output, and clean up their truncated files when they exit.
func TestShellErrFileConcurrent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh/awk commands")
	}
	dir := t.TempDir()
	tmpDir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)

	const editors = 2
	const iters = 6
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, editors)

	for id := range editors {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			var out, errb bytes.Buffer
			s := newSam(strings.NewReader(""), &out, &errb)
			defer s.cleanupErrFile()
			s.downloaded = true
			s.cmd = s.newfile()
			s.cmd.unread = false
			s.seq = 1

			<-start
			tag := fmt.Sprintf("ED%d", id)
			other := fmt.Sprintf("ED%d", 1-id)
			for i := range iters {
				s.cmd.b.c = nil
				s.seq++
				var cmd string
				if i%2 == 0 {
					cmd = fmt.Sprintf("printf '%s-short-%d\\n'", tag, i)
				} else {
					cmd = fmt.Sprintf("awk 'BEGIN{for(j=0;j<210;j++)printf \"%s-long-%d-%%d\\n\", j}'", tag, i)
				}
				if !s.protect(func() { s.shell(nil, '!', []rune(cmd), 0) }) {
					errs <- fmt.Errorf("editor %d iter %d: hiccough", id, i)
					return
				}
				s.fileupdate(s.cmd, false, false)
				got := string(s.cmd.b.c)
				if strings.Contains(got, other) {
					errs <- fmt.Errorf("editor %d iter %d saw other editor's output: %q", id, i, got[:min(len(got), 120)])
					return
				}
				wantSub := fmt.Sprintf("%s-short-%d\n", tag, i)
				if i%2 == 1 {
					wantSub = fmt.Sprintf("%s-long-%d-0\n", tag, i)
				}
				if !strings.Contains(got, wantSub) {
					errs <- fmt.Errorf("editor %d iter %d missing %q in %q", id, i, wantSub, got[:min(len(got), 120)])
					return
				}
				if i%2 == 1 {
					data, err := os.ReadFile(s.errfile)
					if err != nil {
						errs <- fmt.Errorf("editor %d iter %d read errfile: %v", id, i, err)
						return
					}
					if !strings.Contains(string(data), fmt.Sprintf("%s-long-%d-209\n", tag, i)) {
						errs <- fmt.Errorf("editor %d iter %d errfile corrupted", id, i)
						return
					}
				}
			}
		}(id)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	// Verify Run()'s defer also cleans up retained truncated error files.
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	term := NewTerm(outR, inW)
	var stderr bytes.Buffer
	done := make(chan string, 1)
	go func() {
		done <- Run(Config{}, inR, outW, &stderr)
		outW.Close()
		inR.Close()
	}()
	waitUnlock := func() {
		for m := range term.read {
			term.update(m)
			if m.Typ == proto.Hack {
				term.Send(proto.Tack)
			}
			if m.Typ == proto.Hunlock {
				return
			}
		}
		t.Fatal("host closed before Hunlock")
	}
	term.Send(proto.Tversion, uint16(2))
	term.Send(proto.Tstartcmdfile, uint64(CmdFile))
	waitUnlock()
	term.Cmd("!awk 'BEGIN{for(i=0;i<210;i++)print i}'\n")
	waitUnlock()
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("while running after truncated shell: %d temp files, want 1", len(entries))
	}
	term.Send(proto.Texit)
	term.ExpectEOF()
	inW.Close()
	outR.Close()
	<-done

	entries, err = os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("after Run exit: %d temp files remain, want 0", len(entries))
	}
}

// TestShellDetachesControllingTTY verifies that shell commands started in
// downloaded mode run in their own session with no controlling terminal, so
// programs that open /dev/tty fail immediately instead of hanging on
// SIGTTIN/SIGTTOU.
func TestShellDetachesControllingTTY(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /dev/tty and setsid")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	var out, errb bytes.Buffer
	s := newSam(strings.NewReader(""), &out, &errb)
	defer s.cleanupErrFile()
	s.downloaded = true
	s.cmd = s.newfile()
	s.cmd.unread = false
	s.seq = 1

	// Opening /dev/tty must fail in the detached session, and ps/shell must
	// not hang.
	if !s.protect(func() {
		s.shell(nil, '!', []rune("if (exec </dev/tty) 2>/dev/null; then echo HAS_TTY; else echo NO_TTY; fi"), 0)
	}) {
		t.Fatal("shell command failed unexpectedly")
	}
	s.fileupdate(s.cmd, false, false)
	got := string(s.cmd.b.c)
	if !strings.Contains(got, "NO_TTY\n") || strings.Contains(got, "HAS_TTY") {
		t.Errorf("shell command output = %q, want NO_TTY", got)
	}
}
