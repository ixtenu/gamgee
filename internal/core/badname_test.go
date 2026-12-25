package core

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// TestBadNameStartup checks that startup file arguments whose names are not
// valid UTF-8 are warned about and skipped rather than opened under a mangled
// name, while valid arguments (including a literal U+FFFD) still open.
func TestBadNameStartup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows filenames are UTF-16 and cannot hold arbitrary non-UTF-8 bytes")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	bad := "caf\xe9.txt"
	mangled := "caf\ufffd.txt"
	// On UTF-8-enforcing filesystems (such as macOS APFS) creating bad on
	// disk fails with EILSEQ; the rest of the test still checks that
	// Gamgee rejects the startup argument cleanly.
	if err := os.WriteFile(bad, []byte("latin1 name\n"), 0o644); err != nil && !errors.Is(err, syscall.EILSEQ) {
		t.Fatal(err)
	}
	writeFile(t, "good.txt", "ok\n")
	writeFile(t, "lit\ufffd.txt", "replacement\n")

	// Only a non-UTF-8 argument: no file is opened and w does not create a
	// mangled file.
	var out, errb bytes.Buffer
	Run(Config{Line: true, Files: []string{bad}}, strings.NewReader("n\nw\n"), &out, &errb)
	want := "?warning: skipping file whose name is not valid UTF-8: \"caf\\xe9.txt\"\n?no current file\n"
	if errb.String() != want {
		t.Errorf("bad only: stderr = %q, want %q", errb.String(), want)
	}
	if _, err := os.Stat(mangled); !os.IsNotExist(err) {
		t.Errorf("mangled file %q was created", mangled)
	}

	// Mixed with valid files, including a literal U+FFFD name: the bad one
	// is skipped and the valid ones open normally.
	out.Reset()
	errb.Reset()
	Run(Config{Line: true, Files: []string{bad, "good.txt", "lit\ufffd.txt"}},
		strings.NewReader("n\n,p\nb lit\ufffd.txt\n,p\n"), &out, &errb)
	if !strings.Contains(errb.String(), "?warning: skipping file whose name is not valid UTF-8: \"caf\\xe9.txt\"\n") {
		t.Errorf("mixed: stderr = %q, want warning", errb.String())
	}
	if strings.Contains(errb.String(), mangled) {
		t.Errorf("mixed: stderr mentions mangled name: %q", errb.String())
	}
	if wantOut := "ok\nreplacement\n"; out.String() != wantOut {
		t.Errorf("mixed: stdout = %q, want %q", out.String(), wantOut)
	}
}

// TestBadNameReadflist checks that B <cmd, b <cmd, and D <cmd warn and skip
// non-UTF-8 (and NUL-containing) names without leaving mangled buffers behind.
func TestBadNameReadflist(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell and raw byte filenames")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	writeFile(t, "a_good.txt", "alpha\n")
	writeFile(t, "z_good.txt", "zeta\n")

	// B <ls opens valid files before and after a non-UTF-8 file, warns
	// about the bad one, and does not emit the buffer-text raw-byte
	// warning.
	var out, errb bytes.Buffer
	if err := os.WriteFile("b_bad\xe9.txt", []byte("bad\n"), 0o644); err == nil {
		Run(Config{Line: true}, strings.NewReader("B <ls\nn\n"), &out, &errb)
		stderr := errb.String()
		if !strings.Contains(stderr, "?warning: skipping file whose name is not valid UTF-8: \"b_bad\\xe9.txt\"\n") {
			t.Errorf("B <ls: stderr = %q, want bad-name warning", stderr)
		}
		if strings.Contains(stderr, "not UTF-8 text") {
			t.Errorf("B <ls: unexpected raw-text warning in stderr = %q", stderr)
		}
		if strings.Contains(stderr, "b_bad\ufffd.txt") {
			t.Errorf("B <ls: opened mangled name in stderr = %q", stderr)
		}
		if !strings.Contains(stderr, "a_good.txt") || !strings.Contains(stderr, "z_good.txt") {
			t.Errorf("B <ls: did not open valid files; stderr = %q", stderr)
		}
	} else if !errors.Is(err, syscall.EILSEQ) {
		t.Fatal(err)
	}

	// B <cmd whose only output is non-UTF-8 leaves the current file intact
	// and does not report a bogus ?blank expected error.
	out.Reset()
	errb.Reset()
	Run(Config{Line: true, Files: []string{"a_good.txt"}},
		strings.NewReader("B <printf 'caf\\351.txt\\n'\n,p\n"), &out, &errb)
	if out.String() != "alpha\n" {
		t.Errorf("B <bad: stdout = %q, want %q", out.String(), "alpha\n")
	}
	if strings.Contains(errb.String(), "?blank") || !strings.Contains(errb.String(), "\"caf\\xe9.txt\"") {
		t.Errorf("B <bad: stderr = %q", errb.String())
	}

	// A NUL byte in shell file-list output is also skipped cleanly.
	out.Reset()
	errb.Reset()
	Run(Config{Line: true, Files: []string{"a_good.txt"}},
		strings.NewReader("B <printf 'a\\000b\\n'\nn\n"), &out, &errb)
	if !strings.Contains(errb.String(), "contains a NUL byte: \"a\\x00b\"") {
		t.Errorf("B <nul: stderr = %q", errb.String())
	}

	// b <cmd with only a non-UTF-8 name warns and aborts an enclosing block
	// rather than running later commands on the previous file.
	out.Reset()
	errb.Reset()
	Run(Config{Line: true, Files: []string{"a_good.txt"}},
		strings.NewReader("{\nb <printf 'caf\\351.txt\\n'\n,d\n}\n,p\n"), &out, &errb)
	if out.String() != "alpha\n" {
		t.Errorf("b <bad in block: stdout = %q, want alpha intact", out.String())
	}
	if strings.Contains(errb.String(), "not in menu") || !strings.Contains(errb.String(), "\"caf\\xe9.txt\"") {
		t.Errorf("b <bad in block: stderr = %q", errb.String())
	}

	// b <cmd and D <cmd skip a bad entry and still act on valid ones.
	out.Reset()
	errb.Reset()
	Run(Config{Line: true, Files: []string{"a_good.txt", "z_good.txt"}},
		strings.NewReader("b <printf 'caf\\351\\nz_good.txt\\n'\n,p\nD <printf 'caf\\351\\nz_good.txt\\n'\nn\n"), &out, &errb)
	if out.String() != "zeta\n" {
		t.Errorf("b/D <mixed: stdout = %q, want %q", out.String(), "zeta\n")
	}
	if strings.Contains(errb.String(), " -  z_good.txt") || strings.Contains(errb.String(), " -. z_good.txt\n -. a_good.txt") {
		t.Errorf("D <mixed did not close z_good.txt; stderr = %q", errb.String())
	}
}

// TestBadNameStdin checks that raw non-UTF-8 bytes in line-editor command input
// are rejected by file-name commands without creating mangled files or renaming
// buffers, while literal U+FFFD file names still work and text/pattern commands
// keep their replacement-character behavior.
func TestBadNameStdin(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	writeFile(t, "good.txt", "hello\n")
	writeFile(t, "caf\ufffd.txt", "real fffd\n")

	// Single-name commands (e, r, w, f, cd) all reject raw invalid UTF-8
	// bytes and leave the buffer and disk untouched.
	for _, cmd := range []string{"e", "r", "w", "f", "cd"} {
		t.Run(cmd, func(t *testing.T) {
			var out, errb bytes.Buffer
			in := cmd + " bad\xe9.txt\nf\n,p\n"
			Run(Config{Line: true, Files: []string{"good.txt"}}, strings.NewReader(in), &out, &errb)
			if !strings.Contains(errb.String(), "?file name is not valid UTF-8: \"bad\\xe9.txt\"\n") {
				t.Errorf("%s: stderr = %q, want bad-name error", cmd, errb.String())
			}
			if !strings.HasSuffix(errb.String(), " -. good.txt\n") {
				t.Errorf("%s: file was renamed; stderr = %q", cmd, errb.String())
			}
			if out.String() != "hello\n" {
				t.Errorf("%s: stdout = %q, want %q", cmd, out.String(), "hello\n")
			}
			if _, err := os.Stat("bad\ufffd.txt"); !os.IsNotExist(err) {
				t.Errorf("%s: created mangled file on disk", cmd)
			}
		})
	}

	// B, b, and D on stdin warn and skip, and b does not fuzzy-match a
	// buffer whose real name contains U+FFFD.
	var out, errb bytes.Buffer
	in := "B bad\xe9.txt\nb caf\xe9.txt\nb caf\xe9.txt missing.txt\nD bad\xe9.txt\nn\n"
	Run(Config{Line: true, Files: []string{"good.txt", "caf\ufffd.txt"}}, strings.NewReader(in), &out, &errb)
	stderr := errb.String()
	if strings.Contains(stderr, "bad\ufffd.txt") {
		t.Errorf("B/D stdin opened mangled buffer: %q", stderr)
	}
	if !strings.Contains(stderr, "?not in menu: \"missing.txt\"\n") {
		t.Errorf("b mixed stdin: stderr = %q, want missing.txt error", stderr)
	}

	// Literal U+FFFD in a file name on stdin still works across commands.
	out.Reset()
	errb.Reset()
	in = "b caf\ufffd.txt\n,p\nw caf\ufffd.txt\n"
	Run(Config{Line: true, Files: []string{"good.txt", "caf\ufffd.txt"}}, strings.NewReader(in), &out, &errb)
	if out.String() != "real fffd\n" || strings.Contains(errb.String(), "not valid UTF-8") {
		t.Errorf("literal U+FFFD: stdout=%q stderr=%q", out.String(), errb.String())
	}

	// Invalid UTF-8 bytes in a/s/regexp still become U+FFFD, and incomplete
	// multi-byte sequences followed by ASCII do not swallow the ASCII.
	out.Reset()
	errb.Reset()
	in = "a\n\xe2\x80x\xc3y\n.\n,s/\ufffd/R/g\n,p\n"
	Run(Config{Line: true}, strings.NewReader(in), &out, &errb)
	if want := "RRxRy\n"; out.String() != want {
		t.Errorf("a/s invalid UTF-8: stdout = %q, want %q (stderr=%q)", out.String(), want, errb.String())
	}
}

// TestBadNameTcmd checks that Tcmd rejects non-UTF-8 file names without opening
// or creating a mangled file.
func TestBadNameTcmd(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	writeFile(t, "good.txt", "hi\n")

	synctest.Test(t, func(t *testing.T) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		var errb bytes.Buffer
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(Config{Files: []string{"good.txt"}}, inR, outW, &errb)
			outW.Close()
		}()
		term := NewTerm(outR, inW)
		settle := func() {
			for {
				got := term.Wait()
				if len(got) != 0 && got[len(got)-1] == "Hack" {
					term.Send(Tack)
					continue
				}
				return
			}
		}
		settle()
		term.Send(Tversion, uint16(2))
		term.Send(Tstartcmdfile, uint64(CmdFile))
		settle()
		sendTcmd := func(cmd string) {
			term.Send(Tcmd, uint32(len(cmd)))
			if _, err := inW.Write([]byte(cmd)); err != nil {
				t.Fatal(err)
			}
			settle()
		}
		sendTcmd("B caf\xe9.txt\n")
		sendTcmd("w caf\xe9.txt\n")
		term.Shutdown()
		<-done
	})

	if _, err := os.Stat("caf\ufffd.txt"); !os.IsNotExist(err) {
		t.Errorf("Tcmd created mangled file")
	}
}

// TestBadNameHome checks that ~ expansion against a non-UTF-8 HOME is rejected.
func TestBadNameHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows environment variables are UTF-16")
	}
	dir := t.TempDir()
	badHome := filepath.Join(dir, "home\xe9")
	if err := os.Mkdir(badHome, 0o777); err != nil && !errors.Is(err, syscall.EILSEQ) {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("HOME", badHome)
	writeFile(t, "good.txt", "ok\n")

	var out, errb bytes.Buffer
	Run(Config{Line: true, Files: []string{"good.txt"}},
		strings.NewReader("B ~/x\ne ~/x\ncd\n,p\n"), &out, &errb)
	stderr := errb.String()
	if strings.Count(stderr, "not valid UTF-8") != 3 {
		t.Errorf("non-UTF-8 HOME: stderr = %q, want 3 UTF-8 errors/warnings", stderr)
	}
	if out.String() != "ok\n" {
		t.Errorf("non-UTF-8 HOME: stdout = %q, want %q", out.String(), "ok\n")
	}
}

// TestBadCWD checks behavior when the working directory is not valid UTF-8:
// startup warns once, relative files open and write normally but have rescue
// disabled (while absolute and nameless files are still rescued), and cd is
// refused while relative files are open and allowed once they are closed.
func TestBadCWD(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows paths are UTF-16")
	}
	outer := t.TempDir()
	if real, err := filepath.EvalSymlinks(outer); err == nil {
		outer = real
	}
	badDir := filepath.Join(outer, "caf\xe9")
	if err := os.Mkdir(badDir, 0o777); err != nil {
		if errors.Is(err, syscall.EILSEQ) {
			t.Skip("filesystem rejects non-UTF-8 names")
		}
		t.Fatal(err)
	}
	base := filepath.Join(outer, "state")
	absFile := filepath.Join(outer, "abs.txt")
	writeFile(t, absFile, "absolute\n")
	writeFile(t, filepath.Join(badDir, "rel.txt"), "relative\n")

	t.Chdir(badDir)
	t.Setenv("HOME", outer)
	t.Setenv("XDG_STATE_HOME", "")

	// Open a relative file, an absolute file, and a nameless buffer; edit
	// all three; check options, o rescue warning, cd refusal, and rescue.
	var out, errb bytes.Buffer
	cmds := strings.Join([]string{
		"b rel.txt",
		"o",
		"o rescue",
		"o",
		"$a/edited\\n/",
		"cd " + outer,
		"b " + absFile,
		"o",
		"$a/edited\\n/",
		"B ",
		"a/scratch\\n/",
		"o",
		"",
	}, "\n")
	s := newSam(strings.NewReader(cmds), &out, &errb)
	s.run(&Config{Line: true, Files: []string{"rel.txt", absFile}, SaveDir: base})
	stderr := errb.String()

	if n := strings.Count(stderr, "working directory "); n != 2 {
		// Once at startup and once from `o rescue`.
		t.Errorf("expected 2 working-directory warnings (startup + o rescue), got %d:\n%s", n, stderr)
	}
	if !strings.Contains(stderr, "unwritten changes to relative files will not be saved\n") {
		t.Errorf("missing startup CWD warning:\n%s", stderr)
	}
	if !strings.Contains(stderr, "?warning: working directory is not valid UTF-8; this file cannot be rescued\n") {
		t.Errorf("missing o rescue warning:\n%s", stderr)
	}
	if !strings.Contains(stderr, "?can't cd while relative files are open in a non-UTF-8 directory\n") {
		t.Errorf("cd with open relative file was not refused:\n%s", stderr)
	}
	if got, _ := os.Getwd(); got != badDir {
		t.Errorf("cwd changed to %q, want %q", got, badDir)
	}

	// Writing the relative file directly still works.
	errb.Reset()
	s.rescue()
	if !strings.Contains(errb.String(), "gamgee: unwritten changes to 1 file not saved (norescue)\n") {
		t.Errorf("rescue stderr = %q, want 1 unsaved (norescue)", errb.String())
	}
	checkSave(t, base, []string{"", absFile}, []string{"scratch\n", "absolute\nedited\n"})

	// Writing a relative file in a non-UTF-8 CWD works, and closing it lets
	// cd succeed and clear the non-UTF-8 CWD state.
	out.Reset()
	errb.Reset()
	cmds = "b rel.txt\n$a/written\\n/\nw\nD rel.txt\ncd " + outer + "\nB abs.txt\no\n"
	Run(Config{Line: true, Files: []string{"rel.txt"}}, strings.NewReader(cmds), &out, &errb)
	if got := readFile(t, filepath.Join(badDir, "rel.txt")); got != "relative\nwritten\n" {
		t.Errorf("rel.txt = %q, want %q", got, "relative\nwritten\n")
	}
	if !strings.HasSuffix(errb.String(), "tab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n") {
		t.Errorf("after cd out of bad CWD, stderr = %q", errb.String())
	}

	// Periodic keep in a non-UTF-8 CWD skips the relative file and still
	// saves the absolute file.
	t.Chdir(badDir)
	baseKeep := filepath.Join(outer, "keepstate")
	synctest.Test(t, func(t *testing.T) {
		k := startKeep(t, baseKeep, "rel.txt", absFile)
		k.cmd("b rel.txt")
		k.cmd("$a/rel\\n/")
		k.cmd("b " + absFile)
		k.cmd("$a/abs\\n/")
		k.sleep(2 * time.Second)
		k.want("in bad CWD", map[string]string{absFile: "absolute\nabs\n in 1"})
		k.end()
	})
}

// TestCdIntoBadCWD checks that cd through a UTF-8 symlink into a non-UTF-8
// directory preserves open files as absolute UTF-8 paths and marks newly
// opened relative files as unrescuable.
func TestCdIntoBadCWD(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows paths are UTF-16")
	}
	outer := t.TempDir()
	goodDir := filepath.Join(outer, "good")
	badDir := filepath.Join(outer, "caf\xe9")
	if err := os.Mkdir(goodDir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(badDir, 0o777); err != nil {
		if errors.Is(err, syscall.EILSEQ) {
			t.Skip("filesystem rejects non-UTF-8 names")
		}
		t.Fatal(err)
	}
	link := filepath.Join(goodDir, "link")
	if err := os.Symlink(badDir, link); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(goodDir, "old.txt"), "old\n")
	writeFile(t, filepath.Join(badDir, "local.txt"), "local\n")

	t.Chdir(goodDir)
	t.Setenv("HOME", outer)
	var out, errb bytes.Buffer
	cmds := "cd link\nb " + filepath.Join(goodDir, "old.txt") + "\no\nB local.txt\no\n"
	Run(Config{Line: true, Files: []string{"old.txt"}}, strings.NewReader(cmds), &out, &errb)
	stderr := errb.String()
	if !strings.Contains(stderr, "unwritten changes to relative files will not be saved\n") {
		t.Errorf("cd into bad CWD via symlink did not warn:\n%s", stderr)
	}
	if !strings.Contains(stderr, "tab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n") {
		t.Errorf("old.txt lost rescue after cd:\n%s", stderr)
	}
	if !strings.HasSuffix(stderr, "tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n") {
		t.Errorf("local.txt should be norescue:\n%s", stderr)
	}
}
