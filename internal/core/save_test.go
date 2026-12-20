package core

// Saving unwritten changes in a save directory, and opening them again.  These
// are Go tests rather than cases in testdata/g because a save records absolute
// names and the identity of files on disk, which differ from run to run.

import (
	"bytes"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ixtenu/gamgee/internal/rescue"
	"github.com/ixtenu/gamgee/internal/testar"
)

// saveDir makes a directory to work in, the home directory too, and returns it
// with the save directory that rescue.Dir gives there.
func saveDir(t *testing.T) (dir, base string) {
	t.Helper()
	dir = t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", "")
	base, err := rescue.Dir()
	if err != nil {
		t.Fatal(err)
	}
	return dir, base
}

func writeFile(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// replay runs a recorded terminal session, such as "r/rescuesave" from
// testdata, against a host configured by cfg, and returns what the host wrote
// to standard error and the status it ended with.  Only the terminal's side of
// the recording is sent; what the host answers is not checked.
func replay(t *testing.T, name string, cfg Config) (stderr, status string) {
	t.Helper()
	ar := testar.Open(t, filepath.Join(testdataDir(t), name+".txtar"))
	_, proto := ar.Find("proto")
	for _, f := range ar.Files {
		if f.Name != "proto" && f.Name != "stderr" && !strings.HasSuffix(f.Name, ".out") {
			writeFile(t, f.Name, string(f.Data))
			cfg.Files = append(cfg.Files, f.Name)
		}
	}
	var errb bytes.Buffer
	synctest.Test(t, func(t *testing.T) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		term := NewTerm(outR, inW)
		done := make(chan bool)
		go func() {
			runProto(t, term, &testar.File{Data: bytes.Clone(proto.Data)}, true)
			outR.Close()
			inW.Close()
			done <- true
		}()
		status = Run(cfg, inR, outW, &errb)
		outW.Close()
		inR.Close()
		<-done
	})
	return errb.String(), status
}

var wd, _ = os.Getwd()

func testdataDir(t *testing.T) string {
	return filepath.Join(wd, "testdata")
}

// checkSave reads the one save under base and checks that it holds the named
// files with the given texts, in that order.
func checkSave(t *testing.T, base string, names, texts []string) *rescue.Save {
	t.Helper()
	dir := filepath.Join(base, "saved", "20261202-143005-4711")
	s, err := rescue.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Files) != len(names) {
		t.Fatalf("saved %+v, want %q", s.Files, names)
	}
	for i, f := range s.Files {
		if f.Name != names[i] {
			t.Errorf("file %d is named %q, want %q", i, f.Name, names[i])
		}
		if got := readFile(t, s.TextPath(f)); got != texts[i] {
			t.Errorf("text of %q = %q, want %q", f.Name, got, texts[i])
		}
	}
	return s
}

// TestSaveOnEOF replays the recorded case in which the terminal goes away with
// a file changed, as when the window is closed, with a save directory.
func TestSaveOnEOF(t *testing.T) {
	dir, base := saveDir(t)
	stderr, _ := replay(t, "r/rescuesave", Config{SaveDir: base})

	if want := "gamgee: unwritten changes saved in ~/.local/state/gamgee/saved/20261202-143005-4711\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	// The text exactly, where sam.save adds a newline.
	s := checkSave(t, base, []string{filepath.Join(dir, "input")}, []string{"beta\ngamma\n"})
	di, _ := statfile("input")
	if d := s.Files[0].Disk; d == nil || d.Dev != uint64(di.dev) || d.Ino != di.qid || d.Size != di.size || !d.Mtime.Equal(di.mtime) {
		t.Errorf("disk = %+v, want %+v", d, di)
	}
	if _, err := os.Stat("sam.save"); !os.IsNotExist(err) {
		t.Errorf("sam.save was written")
	}
}

func TestSaveNameless(t *testing.T) {
	_, base := saveDir(t)
	replay(t, "r/rescuenameless", Config{SaveDir: base})
	s := checkSave(t, base, []string{""}, []string{"hello\n"})
	if s.Files[0].Text != "nameless/1" || s.Files[0].Disk != nil {
		t.Errorf("file = %+v", s.Files[0])
	}
}

// TestSavePanic replays the recorded case in which a malformed message makes
// the host panic.
func TestSavePanic(t *testing.T) {
	dir, base := saveDir(t)
	stderr, _ := replay(t, "r/panicrescue", Config{SaveDir: base})
	if !strings.Contains(stderr, "sam: panic: inmesg\n") || !strings.Contains(stderr, "gamgee: unwritten changes saved in") {
		t.Errorf("stderr = %q", stderr)
	}
	checkSave(t, base, []string{filepath.Join(dir, "input")}, []string{"beta\ngamma\n"})
}

// TestQuit checks how the host ends when the window's close button asks it to:
// with status 0 and nothing saved when no file is changed, and with the changed
// files saved and a status that is not 0 when the request is repeated after a
// warning.
func TestQuit(t *testing.T) {
	t.Run("clean", func(t *testing.T) {
		_, base := saveDir(t)
		stderr, status := replay(t, "g/quit", Config{SaveDir: base})
		if status != "0" || stderr != "" {
			t.Errorf("status %q, stderr %q; want 0 and nothing", status, stderr)
		}
		if _, err := os.Stat(base); !os.IsNotExist(err) {
			t.Errorf("something was saved: %v", err)
		}
	})
	t.Run("dirty", func(t *testing.T) {
		dir, base := saveDir(t)
		stderr, status := replay(t, "g/quitdirty", Config{SaveDir: base})
		if status == "0" || !strings.Contains(stderr, "gamgee: unwritten changes saved in") {
			t.Errorf("status %q, stderr %q", status, stderr)
		}
		checkSave(t, base, []string{filepath.Join(dir, "input")}, []string{"xbeta\ngamma\n"})
	})
}

// TestSaveAfterCd checks that a file is saved under its full name after cd has
// made the name it is shown by relative to another directory, and that text
// without a newline at the end is saved as it is.
func TestSaveAfterCd(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "input", "alpha\n---input")
	s := newSam(strings.NewReader("$a/\\nomega/\ncd ..\n"), io.Discard, io.Discard)
	s.run(Config{Line: true, Files: []string{"input"}, SaveDir: base})
	if got, want := string(s.file[0].name), filepath.Base(dir)+"/input"; got != want {
		t.Fatalf("name after cd = %q, want %q", got, want)
	}
	s.rescue()
	checkSave(t, base, []string{filepath.Join(dir, "input")}, []string{"alpha\n---input\nomega"})
}

// TestSaveRaw checks that bytes that are not text are saved as they were read,
// and that w writes them back so once the save is opened again.
func TestSaveRaw(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "input", "caf\xe9\x00\n")
	s := newSam(strings.NewReader("$a/more\\n/\n"), io.Discard, io.Discard)
	s.run(Config{Line: true, Files: []string{"input"}, SaveDir: base})
	s.rescue()
	want := "caf\xe9\x00\nmore\n"
	checkSave(t, base, []string{filepath.Join(dir, "input")}, []string{want})

	if _, stderr := restoreRun(t, base, "w\n", "input"); !strings.HasSuffix(stderr, "input: #11\n") {
		t.Errorf("stderr = %q", stderr)
	}
	if got := readFile(t, "input"); got != want {
		t.Errorf("input = %q, want %q", got, want)
	}
}

// TestSaveNoRescue checks that a file whose rescue option is off is not saved,
// whether o or the session's default turned it off, and that what is said about
// it names no file.
func TestSaveNoRescue(t *testing.T) {
	off := false
	saved := "gamgee: unwritten changes saved in ~/.local/state/gamgee/saved/20261202-143005-4711\n"
	for _, c := range []struct {
		name     string
		defaults OptionSet
		cmds     string
		saved    []string // the files saved
		stderr   string   // how what rescue says ends
	}{
		{"o", OptionSet{}, "b secret\no norescue\n", []string{"public"},
			saved + "gamgee: unwritten changes to 1 file not saved (norescue)\n"},
		{"default", OptionSet{Rescue: &off}, "", nil,
			"gamgee: unwritten changes to 2 files not saved (norescue)\n"},
		{"o over default", OptionSet{Rescue: &off}, "b public\no rescue\n", []string{"public"},
			saved + "gamgee: unwritten changes to 1 file not saved (norescue)\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, base := saveDir(t)
			writeFile(t, "public", "one\n")
			writeFile(t, "secret", "two\n")
			var stderr bytes.Buffer
			cmds := "b public\n$a/more\\n/\nb secret\n$a/more\\n/\n" + c.cmds
			s := newSam(strings.NewReader(cmds), io.Discard, &stderr)
			s.run(Config{Line: true, Files: []string{"public", "secret"}, SaveDir: base, Options: c.defaults})
			stderr.Reset()
			s.rescue()
			if got := stderr.String(); got != c.stderr {
				t.Errorf("stderr = %q, want %q", got, c.stderr)
			}
			if c.saved == nil {
				if _, err := os.Stat(base); !os.IsNotExist(err) {
					t.Errorf("something was saved: %v", err)
				}
				return
			}
			checkSave(t, base, []string{filepath.Join(dir, "public")}, []string{"one\nmore\n"})
		})
	}
}

// TestSaveNoRescuePattern checks that a file that the configuration file's
// norescue patterns name is not saved, that o shows it with norescue, and that
// o rescue does not change that but warns.
func TestSaveNoRescuePattern(t *testing.T) {
	dir, base := saveDir(t)
	if err := os.Mkdir("Private", 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, "public", "one\n")
	writeFile(t, "Private/secret", "two\n")
	var stderr bytes.Buffer
	cmds := "b public\n$a/more\\n/\no\nb Private/secret\n$a/more\\n/\no\no rescue\no\n"
	s := newSam(strings.NewReader(cmds), io.Discard, &stderr)
	s.run(Config{Line: true, Files: []string{"public", "Private/secret"}, SaveDir: base, NoRescue: []string{"~/Private"}})
	want := " -. public\n" +
		"tab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n" +
		" -. Private/secret\n" +
		"tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n" +
		"?warning: norescue in the configuration file covers this file\n" +
		"tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n" +
		"?changed files\n"
	if got := stderr.String(); !strings.HasSuffix(got, want) {
		t.Errorf("stderr = %q, want it to end %q", got, want)
	}
	stderr.Reset()
	s.rescue()
	if got, want := stderr.String(), "gamgee: unwritten changes saved in ~/.local/state/gamgee/saved/20261202-143005-4711\n"+
		"gamgee: unwritten changes to 1 file not saved (norescue)\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	checkSave(t, base, []string{filepath.Join(dir, "public")}, []string{"one\nmore\n"})
}

// TestSamSaveNoRescue checks that sam.save, written when there is no save
// directory, leaves out a file with norescue too.
func TestSamSaveNoRescue(t *testing.T) {
	saveDir(t)
	off := false
	replay(t, "r/rescuesave", Config{Options: OptionSet{Rescue: &off}})
	if _, err := os.Stat("sam.save"); !os.IsNotExist(err) {
		t.Errorf("sam.save was written: %v", err)
	}
}

// TestRestoreNoRescue checks that a session whose files are not saved by
// default leaves the saves of other sessions where they are, for the next
// session that saves to open.
func TestRestoreNoRescue(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "a", "one\n")
	if _, err := rescue.Write(base, rescueTime(), rescuePid(), []rescue.Buffer{
		{Name: filepath.Join(dir, "a"), Text: []byte("ONE\n"), Disk: stat(t, "a")},
	}); err != nil {
		t.Fatal(err)
	}
	off := false
	var out, errb bytes.Buffer
	Run(Config{Line: true, SaveDir: base, Restore: true, Options: OptionSet{Rescue: &off}}, strings.NewReader("X/a/,p\n"), &out, &errb)
	if out.String() != "" || errb.String() != " -. \n" {
		t.Errorf("with norescue: stdout, stderr = %q, %q; want only the nameless file", out.String(), errb.String())
	}
	if entries, _ := os.ReadDir(filepath.Join(base, "saved")); len(entries) != 1 {
		t.Errorf("saved holds %v, want the save", entries)
	}
	if stdout, _ := restoreRun(t, base, "X/a/,p\n"); stdout != "ONE\n" {
		t.Errorf("next session: stdout = %q, want the save opened", stdout)
	}
}

// panicReader gives text, then panics as a fault in the host would.
type panicReader struct{ text string }

func (r *panicReader) Read(p []byte) (int, error) {
	if r.text == "" {
		panic("fault")
	}
	n := copy(p, r.text)
	r.text = r.text[n:]
	return n, nil
}

// TestSaveFault checks that a fault in the host saves the files before the
// panic goes on.
func TestSaveFault(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "input", "alpha\n")
	var stderr bytes.Buffer
	func() {
		defer func() {
			if r := recover(); r != "fault" {
				t.Errorf("recovered %v, want the fault", r)
			}
		}()
		Run(Config{Line: true, Files: []string{"input"}, SaveDir: base}, &panicReader{"$a/beta\\n/\n"}, io.Discard, &stderr)
	}()
	checkSave(t, base, []string{filepath.Join(dir, "input")}, []string{"alpha\nbeta\n"})
	if !strings.Contains(stderr.String(), "gamgee: unwritten changes saved in") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

// TestKillOnStop checks that a shell command running when the terminal goes
// away is not waited for, even when a process it started holds on to the pipes
// the host reads and writes.
//
// The window sends a command's standard output and error to files, as the line
// editor does to its own when they are files, so they are files here too.  The
// line editor collects the error output of < and | through a pipe, which the
// window does not; the commands send it elsewhere.
func TestKillOnStop(t *testing.T) {
	for _, cmd := range []string{
		"!sleep 20; echo x",
		",<{ sleep 20; echo x; } 2>/dev/null",
		",|{ sleep 20; cat; } 2>/dev/null",
		",>sleep 20; cat",
	} {
		t.Run(strings.TrimPrefix(cmd, ",")[:1], func(t *testing.T) {
			dir, _ := saveDir(t)
			writeFile(t, "input", "alpha\n")
			out, err := os.Create(filepath.Join(dir, "out"))
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			stop := make(chan struct{})
			time.AfterFunc(200*time.Millisecond, func() { close(stop) })
			start := time.Now()
			Run(Config{Line: true, Files: []string{"input"}, Stop: stop}, strings.NewReader(cmd+"\n"), out, out)
			if d := time.Since(start); d > 10*time.Second {
				t.Errorf("the command was waited for: %v", d)
			}
		})
	}
}

// restoreRun runs a session that opens again what was saved under base, with
// the given files and commands, and returns its output.
func restoreRun(t *testing.T, base, commands string, files ...string) (stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	Run(Config{Line: true, Files: files, SaveDir: base, Restore: true}, strings.NewReader(commands), &out, &errb)
	return out.String(), errb.String()
}

// stat returns how a save records the file on disk.
func stat(t *testing.T, name string) *rescue.Disk {
	t.Helper()
	di, ok := statfile(name)
	if !ok {
		t.Fatalf("cannot stat %s", name)
	}
	return &rescue.Disk{Dev: uint64(di.dev), Ino: di.qid, Mtime: di.mtime, Size: di.size}
}

// TestRestore checks that the files saved are opened again: a file named on the
// command line takes its saved text, the others get buffers of their own, all
// marked changed, and the save is not opened a second time.
func TestRestore(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "a", "one\ntwo\nthree\n")
	writeFile(t, "b", "bee\n")
	_, err := rescue.Write(base, rescueTime(), rescuePid(), []rescue.Buffer{
		{Name: filepath.Join(dir, "a"), Text: []byte("one\nTWO\nthree\n"), Disk: stat(t, "a")},
		{Name: filepath.Join(dir, "b"), Text: []byte("bee\nmore\n"), Disk: stat(t, "b")},
		{Name: filepath.Join(dir, "new"), Text: []byte("new\n")},
		{Text: []byte("scratch\n")},
	})
	if err != nil {
		t.Fatal(err)
	}

	stdout, stderr := restoreRun(t, base, "=\n,p\nX/./=\nX/ (a|b|new)$/w\nq\n", "a")
	// Dot is on what changed.  q refuses while the nameless file is
	// changed.
	wantErr := "changes not written when gamgee stopped on Wed Dec  2 14:30:\n" +
		"'-. a\n" +
		"'-  b\n" +
		"'-  new\n" +
		"'-  \n" +
		"2; #4,#7\n" +
		"1; #0,#8\n" +
		"1,3; #0,#14\n" +
		"2; #4,#9\n" +
		"1; #0,#4\n" +
		"a: #14\n" +
		"b: #9\n" +
		"new: (new file) #4\n" +
		"?changed files\n"
	if stderr != wantErr {
		t.Errorf("stderr = %q, want %q", stderr, wantErr)
	}
	if want := "one\nTWO\nthree\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	for name, want := range map[string]string{"a": "one\nTWO\nthree\n", "b": "bee\nmore\n", "new": "new\n"} {
		if got := readFile(t, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	// Taken once.
	if entries, _ := os.ReadDir(filepath.Join(base, "saved")); len(entries) != 0 {
		t.Errorf("left in saved: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(base, "restored", "20261202-143005-4711", "index")); err != nil {
		t.Error(err)
	}
	if _, stderr := restoreRun(t, base, "", "a"); stderr != " -. a\n" {
		t.Errorf("second session's stderr = %q", stderr)
	}
}

// TestRestoreUndo checks that undoing the restored change goes back to what is
// on disk, and that the file is then unchanged.
func TestRestoreUndo(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "a", "one\ntwo\n")
	if _, err := rescue.Write(base, rescueTime(), rescuePid(), []rescue.Buffer{
		{Name: filepath.Join(dir, "a"), Text: []byte("one\nTWO\n"), Disk: stat(t, "a")},
	}); err != nil {
		t.Fatal(err)
	}
	stdout, stderr := restoreRun(t, base, "b a\nu\n,p\nf\n")
	if stdout != "one\ntwo\n" || !strings.HasSuffix(stderr, " -. a\n") {
		t.Errorf("stdout, stderr = %q, %q", stdout, stderr)
	}
}

// TestRestoreChangedOnDisk checks that a restored file whose version on disk
// has changed since it was saved is not written over without warning.
func TestRestoreChangedOnDisk(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "a", "one\n")
	disk := stat(t, "a")
	if _, err := rescue.Write(base, rescueTime(), rescuePid(), []rescue.Buffer{
		{Name: filepath.Join(dir, "a"), Text: []byte("saved\n"), Disk: disk},
	}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, "a", "changed since\n")
	later := disk.Mtime.Add(time.Minute)
	os.Chtimes("a", later, later)

	_, stderr := restoreRun(t, base, "w\n", "a")
	if !strings.Contains(stderr, "?warning: write might change good version of `a'\n") {
		t.Errorf("stderr = %q", stderr)
	}
	if got := readFile(t, "a"); got != "changed since\n" {
		t.Errorf("a = %q; it was written", got)
	}
	_, stderr = restoreRun(t, base, "w\nw\n", "a") // nothing left to restore
	if got := readFile(t, "a"); got != "changed since\n" {
		t.Errorf("a = %q; the save was restored twice", got)
	}
}

// TestRestoreTwice checks that two saves of one file are both opened.
func TestRestoreTwice(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "a", "one\n")
	for pid, text := range []string{"first\n", "second\n"} {
		if _, err := rescue.Write(base, rescueTime(), pid, []rescue.Buffer{
			{Name: filepath.Join(dir, "a"), Text: []byte(text), Disk: stat(t, "a")},
		}); err != nil {
			t.Fatal(err)
		}
	}
	stdout, stderr := restoreRun(t, base, "X/a/,p\n", "a")
	if stdout != "first\nsecond\n" || !strings.Contains(stderr, "?warning: duplicate file name `a'") {
		t.Errorf("stdout, stderr = %q, %q", stdout, stderr)
	}
}

func TestFormatSize(t *testing.T) {
	for _, tc := range []struct {
		n    int64
		want string
	}{
		{1, "1 byte"},
		{42, "42 bytes"},
		{1000, "1 KB"},
		{1024, "1 KiB"},
		{1025, "1025 bytes"},
		{1500, "1.5 KB"},
		{1536, "1.5 KiB"},
		{512 << 10, "512 KiB"},
		{1_000_000, "1 MB"},
		{1 << 20, "1 MiB"},
		{1_500_000, "1.5 MB"},
		{1_600_000, "1.6 MB"},
		{1536 << 10, "1.5 MiB"},
		{10 << 20, "10 MiB"},
		{10_000_000, "10 MB"},
		{1 << 30, "1 GiB"},
		{1_000_000_000, "1 GB"},
		{1 << 40, "1 TiB"},
		{1_000_000_000_000, "1 TB"},
		{math.MaxInt64, "9223372036854775807 bytes"},
	} {
		if got := formatSize(tc.n); got != tc.want {
			t.Errorf("formatSize(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
}

// TestSaveRescueMaxSize checks that files larger than RescueMaxSize when opened
// default to norescue with a warning, that o rescue overrides it, that edits
// growing or shrinking a file do not flip its rescue state, that e/u updates
// and restores the open-time size, and that 0 disables the limit.
func TestSaveRescueMaxSize(t *testing.T) {
	t.Run("threshold and override", func(t *testing.T) {
		dir, base := saveDir(t)
		limit := int64(10)
		writeFile(t, "exact", "123456789\n")      // 10 bytes: at limit
		writeFile(t, "big", "1234567890\n")       // 11 bytes: over limit
		writeFile(t, "override", "12345678901\n") // 12 bytes: over limit, then o rescue

		var stderr bytes.Buffer
		cmds := strings.Join([]string{
			"b exact",
			"o",
			"$a/extra text beyond limit\\n/", // grows well past 10 bytes; stays rescue
			"o",
			"b big",
			"o",
			",c/x\\n/", // shrinks below 10 bytes; stays norescue
			"o",
			"b override",
			"o",
			"o rescue",
			"o",
			"$a/edit\\n/",
			"",
		}, "\n")
		s := newSam(strings.NewReader(cmds), io.Discard, &stderr)
		s.run(Config{
			Line:          true,
			Files:         []string{"exact", "big", "override"},
			SaveDir:       base,
			RescueMaxSize: &limit,
		})
		want := " -. big\n" +
			"?warning: `big' exceeds the 10 bytes rescue size limit; rescue disabled (use `o rescue' to enable)\n" +
			" -. exact\n" +
			"tab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n" +
			"tab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n" +
			" -. big\n" +
			"tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n" +
			"tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n" +
			" -. override\n" +
			"?warning: `override' exceeds the 10 bytes rescue size limit; rescue disabled (use `o rescue' to enable)\n" +
			"tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n" +
			"tab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n" +
			"?changed files\n"
		if got := stderr.String(); got != want {
			t.Errorf("stderr =\n%q\nwant:\n%q", got, want)
		}
		stderr.Reset()
		s.rescue()
		wantSave := "gamgee: unwritten changes saved in ~/.local/state/gamgee/saved/20261202-143005-4711\n" +
			"gamgee: unwritten changes to 1 file not saved (norescue)\n"
		if got := stderr.String(); got != wantSave {
			t.Errorf("rescue stderr = %q, want %q", got, wantSave)
		}
		checkSave(t, base,
			[]string{filepath.Join(dir, "exact"), filepath.Join(dir, "override")},
			[]string{"123456789\nextra text beyond limit\n", "12345678901\nedit\n"},
		)
	})

	t.Run("zero disables limit", func(t *testing.T) {
		dir, base := saveDir(t)
		zero := int64(0)
		writeFile(t, "big", strings.Repeat("a", 100)+"\n")
		var stderr bytes.Buffer
		s := newSam(strings.NewReader("o\n$a/b/\n"), io.Discard, &stderr)
		s.run(Config{Line: true, Files: []string{"big"}, SaveDir: base, RescueMaxSize: &zero})
		if strings.Contains(stderr.String(), "rescue size limit") {
			t.Errorf("unexpected size warning: %q", stderr.String())
		}
		if !strings.Contains(stderr.String(), " rescue\n") {
			t.Errorf("stderr = %q, want rescue enabled", stderr.String())
		}
		s.rescue()
		checkSave(t, base, []string{filepath.Join(dir, "big")}, []string{strings.Repeat("a", 100) + "\nb"})
	})

	t.Run("e and undo restore open size", func(t *testing.T) {
		_, base := saveDir(t)
		limit := int64(10)
		writeFile(t, "small", "hi\n")
		writeFile(t, "big", "0123456789abcdef\n")
		var stderr bytes.Buffer
		cmds := "o\ne big\no\nu\no\n"
		s := newSam(strings.NewReader(cmds), io.Discard, &stderr)
		s.run(Config{Line: true, Files: []string{"small"}, SaveDir: base, RescueMaxSize: &limit})
		want := " -. small\n" +
			"tab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n" +
			"?warning: `big' exceeds the 10 bytes rescue size limit; rescue disabled (use `o rescue' to enable)\n" +
			" -. big\n" +
			"tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n" +
			"tab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n" +
			"?changed files\n"
		if got := stderr.String(); got != want {
			t.Errorf("stderr =\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("silent when rescue already off", func(t *testing.T) {
		_, base := saveDir(t)
		limit := int64(10)
		off := false
		if err := os.Mkdir("Private", 0700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, "Private/big", "0123456789abcdef\n")
		writeFile(t, "pub", "0123456789abcdef\n")

		// Covered by norescue pattern: no size warning, and o rescue warns about pattern.
		var stderr bytes.Buffer
		s := newSam(strings.NewReader("o\no rescue\n"), io.Discard, &stderr)
		s.run(Config{Line: true, Files: []string{"Private/big"}, SaveDir: base, NoRescue: []string{"~/Private"}, RescueMaxSize: &limit})
		if strings.Contains(stderr.String(), "rescue size limit") {
			t.Errorf("pattern-excluded file emitted size warning: %q", stderr.String())
		}
		if !strings.Contains(stderr.String(), "norescue in the configuration file covers this file") {
			t.Errorf("stderr = %q, want pattern warning on o rescue", stderr.String())
		}

		// Session default norescue: no size warning.
		stderr.Reset()
		s = newSam(strings.NewReader("o\n"), io.Discard, &stderr)
		s.run(Config{Line: true, Files: []string{"pub"}, SaveDir: base, Options: OptionSet{Rescue: &off}, RescueMaxSize: &limit})
		if strings.Contains(stderr.String(), "rescue size limit") {
			t.Errorf("default-norescue session emitted size warning: %q", stderr.String())
		}

		// Stream mode: no size warning.
		stderr.Reset()
		var stdout bytes.Buffer
		Run(Config{Stream: true, Scripts: []ScriptSource{{Value: ""}}, Files: []string{"pub"}, RescueMaxSize: &limit}, strings.NewReader(""), &stdout, &stderr)
		if stderr.Len() != 0 {
			t.Errorf("stream mode stderr = %q, want empty", stderr.String())
		}
	})

	t.Run("checkdisk reload preserves norescue", func(t *testing.T) {
		_, base := saveDir(t)
		limit := int64(10)
		writeFile(t, "big", "0123456789abcdef\n")
		var stderr bytes.Buffer
		cmds := "o\n!printf 'short\\n' >big\no\n"
		s := newSam(strings.NewReader(cmds), io.Discard, &stderr)
		s.run(Config{Line: true, Files: []string{"big"}, SaveDir: base, RescueMaxSize: &limit})
		if count := strings.Count(stderr.String(), "rescue size limit"); count != 1 {
			t.Errorf("size warning count = %d, want 1; stderr:\n%s", count, stderr.String())
		}
		if !strings.HasSuffix(stderr.String(), "tab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n") {
			t.Errorf("after reload, expected norescue to persist; stderr:\n%s", stderr.String())
		}
	})

	t.Run("session save and restore", func(t *testing.T) {
		dir, base := saveDir(t)
		limit := int64(10)
		writeFile(t, "big", "0123456789abcdef\n")
		writeFile(t, "forced", "0123456789abcdef\n")
		sessPath := filepath.Join(dir, "sess.toml")

		var stderr bytes.Buffer
		cmds := "b big\nb forced\no rescue\nS sess.toml\nq\n"
		Run(Config{Line: true, Files: []string{"big", "forced"}, SaveDir: base, RescueMaxSize: &limit}, strings.NewReader(cmds), io.Discard, &stderr)

		stderr.Reset()
		cmds2 := "b big\no\nb forced\no\nq\n"
		Run(Config{Line: true, Load: sessPath, SaveDir: base, RescueMaxSize: &limit}, strings.NewReader(cmds2), io.Discard, &stderr)
		got := stderr.String()
		if !strings.Contains(got, "`big' exceeds the 10 bytes rescue size limit") {
			t.Errorf("restored big did not warn: %q", got)
		}
		if strings.Contains(got, "`forced' exceeds") {
			t.Errorf("restored forced with o rescue unexpectedly warned: %q", got)
		}
		if !strings.Contains(got, " -. big\ntab=8 noexpand noindent notrim nofinalnl reload nocrlf norescue\n") {
			t.Errorf("restored big should have norescue: %q", got)
		}
		if !strings.Contains(got, " -. forced\ntab=8 noexpand noindent notrim nofinalnl reload nocrlf rescue\n") {
			t.Errorf("restored forced should have rescue: %q", got)
		}
	})
}

func TestNotifySaves(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "a", "one\n")

	// Empty state dir: no notice.
	var errb bytes.Buffer
	Run(Config{Line: true, Files: []string{"a"}, SaveDir: base, NotifySaves: true}, strings.NewReader("q\n"), io.Discard, &errb)
	if errb.String() != " -. a\n" {
		t.Fatalf("empty savedir stderr = %q, want only file line", errb.String())
	}

	// Live locked running/ save must not be reported.
	live := rescue.NewKeeper(base, 99)
	if err := live.Update(rescueTime(), []rescue.Buffer{{Name: filepath.Join(dir, "a"), Text: []byte("live\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	defer live.Discard()
	errb.Reset()
	Run(Config{Line: true, Files: []string{"a"}, SaveDir: base, NotifySaves: true}, strings.NewReader("q\n"), io.Discard, &errb)
	if errb.String() != " -. a\n" {
		t.Fatalf("live lock stderr = %q, want no notice", errb.String())
	}

	// One completed save: reports its exact path and leaves it unclaimed.
	if _, err := rescue.Write(base, rescueTime(), 1, []rescue.Buffer{{Name: filepath.Join(dir, "a"), Text: []byte("ONE\n")}}); err != nil {
		t.Fatal(err)
	}
	errb.Reset()
	Run(Config{Line: true, Files: []string{"a"}, SaveDir: base, NotifySaves: true}, strings.NewReader("q\n"), io.Discard, &errb)
	wantOne := "gamgee: unwritten changes from an earlier session in ~/.local/state/gamgee/saved/20261202-143005-1\n -. a\n"
	if errb.String() != wantOne {
		t.Errorf("one save stderr = %q, want %q", errb.String(), wantOne)
	}
	if len(rescue.Pending(base)) != 1 {
		t.Errorf("NotifySaves claimed the save")
	}

	// With default norescue, no notice is printed.
	off := false
	errb.Reset()
	Run(Config{Line: true, Files: []string{"a"}, SaveDir: base, NotifySaves: true, Options: OptionSet{Rescue: &off}}, strings.NewReader("q\n"), io.Discard, &errb)
	if errb.String() != " -. a\n" {
		t.Errorf("norescue stderr = %q, want no notice", errb.String())
	}

	// Second unclaimed save (abandoned running/): reports count + SaveDir.
	dead := rescue.NewKeeper(base, 2)
	if err := dead.Update(rescueTime().Add(time.Minute), []rescue.Buffer{{Name: filepath.Join(dir, "a"), Text: []byte("TWO\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	dead.Close()
	errb.Reset()
	Run(Config{Line: true, Files: []string{"a"}, SaveDir: base, NotifySaves: true}, strings.NewReader("q\n"), io.Discard, &errb)
	wantTwo := "gamgee: unwritten changes from 2 earlier sessions in ~/.local/state/gamgee\n -. a\n"
	if errb.String() != wantTwo {
		t.Errorf("two saves stderr = %q, want %q", errb.String(), wantTwo)
	}

	// With Restore: true, saves are restored rather than merely notified.
	errb.Reset()
	Run(Config{Line: true, Files: []string{"a"}, SaveDir: base, Restore: true, NotifySaves: true}, strings.NewReader("q\nq\n"), io.Discard, &errb)
	if strings.Contains(errb.String(), "earlier session") || !strings.Contains(errb.String(), "changes not written when gamgee stopped") {
		t.Errorf("Restore+NotifySaves stderr = %q", errb.String())
	}
}

func TestStopLineMode(t *testing.T) {
	t.Run("mid_multiline_append", func(t *testing.T) {
		dir, base := saveDir(t)
		writeFile(t, "a", "one\n")
		lr := &stubLineReader{
			lines: []stubLine{
				{text: "$a/two\\n/"},
				{text: "a"},
				{text: "unfinished"},
				{err: ErrStopped},
			},
		}
		var errb bytes.Buffer
		status := Run(Config{Line: true, LineReader: lr, Files: []string{"a"}, SaveDir: base}, strings.NewReader(""), io.Discard, &errb)
		if status != "stop" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
		// Only the committed edit is rescued; the unfinished append is
		// not applied.
		checkSave(t, base, []string{filepath.Join(dir, "a")}, []string{"one\ntwo\n"})
	})

	t.Run("during_pipe_shell", func(t *testing.T) {
		dir, base := saveDir(t)
		writeFile(t, "a", "orig\n")
		stop := make(chan struct{})
		time.AfterFunc(200*time.Millisecond, func() { close(stop) })
		var errb bytes.Buffer
		start := time.Now()
		status := Run(Config{Line: true, Files: []string{"a"}, SaveDir: base, Stop: stop},
			strings.NewReader("$a/edit\\n/\n,|sh -c 'echo partial; sleep 20'\n"), io.Discard, &errb)
		if d := time.Since(start); d > 10*time.Second {
			t.Fatalf("pipe command waited too long: %v", d)
		}
		if status != "stop" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
		// Pre-pipe buffer is rescued without partial stdout.
		checkSave(t, base, []string{filepath.Join(dir, "a")}, []string{"orig\nedit\n"})
	})
}

type intrOnceReader struct {
	parts []string
	intr  int // return ErrInterrupt before this part index
	idx   int
	sent  bool
}

func (r *intrOnceReader) Read(p []byte) (int, error) {
	if r.idx == r.intr && !r.sent {
		r.sent = true
		return 0, ErrInterrupt
	}
	if r.idx >= len(r.parts) {
		return 0, io.EOF
	}
	n := copy(p, r.parts[r.idx])
	r.parts[r.idx] = r.parts[r.idx][n:]
	if len(r.parts[r.idx]) == 0 {
		r.idx++
	}
	return n, nil
}

func TestInterruptLineMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		cmd  string
	}{
		{"bang", "!sleep 20"},
		{"gt", ",>sleep 20"},
		{"lt", ",<sh -c 'echo partial; sleep 20'"},
		{"pipe", ",|sh -c 'echo partial; sleep 20'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveDir(t)
			writeFile(t, "input", "alpha\n")
			intr := make(chan struct{}, 1)
			time.AfterFunc(200*time.Millisecond, func() {
				intr <- struct{}{}
			})
			var out, errb bytes.Buffer
			start := time.Now()
			status := Run(Config{Line: true, Files: []string{"input"}, Interrupt: intr},
				strings.NewReader(tc.cmd+"\n,p\nq\n"), &out, &errb)
			if d := time.Since(start); d > 10*time.Second {
				t.Fatalf("command waited too long: %v", d)
			}
			if status != "0" {
				t.Fatalf("status = %q, stderr = %q", status, errb.String())
			}
			if !strings.Contains(errb.String(), "?interrupt\n") {
				t.Errorf("stderr = %q, want ?interrupt", errb.String())
			}
			if out.String() != "alpha\n" {
				t.Errorf("stdout = %q, want original buffer \"alpha\\n\"", out.String())
			}
		})
	}

	t.Run("brace_group_rolls_back", func(t *testing.T) {
		saveDir(t)
		writeFile(t, "input", "alpha\nbeta\n")
		intr := make(chan struct{}, 1)
		time.AfterFunc(200*time.Millisecond, func() {
			intr <- struct{}{}
		})
		var out, errb bytes.Buffer
		status := Run(Config{Line: true, Files: []string{"input"}, Interrupt: intr},
			strings.NewReader("{\n1d\n!sleep 20\n!echo never\n}\n,p\nq\n"), &out, &errb)
		if status != "0" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
		if !strings.Contains(errb.String(), "?interrupt\n") {
			t.Errorf("stderr = %q, want ?interrupt", errb.String())
		}
		if out.String() != "alpha\nbeta\n" {
			t.Errorf("stdout = %q, want rolled-back \"alpha\\nbeta\\n\"", out.String())
		}
	})

	t.Run("reader_interrupt_continues", func(t *testing.T) {
		saveDir(t)
		writeFile(t, "input", "alpha\n")
		r := &intrOnceReader{
			parts: []string{"a\naborted\n", ",p\nq\n"},
			intr:  1,
		}
		var out, errb bytes.Buffer
		status := Run(Config{Line: true, Files: []string{"input"}}, r, &out, &errb)
		if status != "0" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
		if !strings.Contains(errb.String(), "?interrupt\n") {
			t.Errorf("stderr = %q, want ?interrupt", errb.String())
		}
		if out.String() != "alpha\n" {
			t.Errorf("stdout = %q, want \"alpha\\n\"", out.String())
		}
	})
}
