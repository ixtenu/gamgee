package core

// Saving unwritten changes in a save directory, and opening them again.  These
// are Go tests rather than cases in testdata/g because a save records absolute
// names and the identity of files on disk, which differ from run to run.

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/proto"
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
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("XDG_STATE_HOME", "")
	base, err := rescue.Dir()
	if err != nil {
		t.Fatal(err)
	}
	return dir, base
}

func stateDirTilde() string {
	if runtime.GOOS == "windows" {
		return "~/gamgee"
	}
	return "~/.local/state/gamgee"
}

func savedNotice(name string) string {
	return "gamgee: unwritten changes saved in " + stateDirTilde() + "/saved/" + name + "\n"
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
		want := names[i]
		if want != "" {
			want = cleanname(want)
		}
		if f.Name != want {
			t.Errorf("file %d is named %q, want %q", i, f.Name, want)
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

	if want := savedNotice("20261202-143005-4711"); stderr != want {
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
	s.run(&Config{Line: true, Files: []string{"input"}, SaveDir: base})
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
	s.run(&Config{Line: true, Files: []string{"input"}, SaveDir: base})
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
	saved := savedNotice("20261202-143005-4711")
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
			s.run(&Config{Line: true, Files: []string{"public", "secret"}, SaveDir: base, Options: c.defaults})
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
	s.run(&Config{Line: true, Files: []string{"public", "Private/secret"}, SaveDir: base, NoRescue: []string{"~/Private"}})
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
	if got, want := stderr.String(), savedNotice("20261202-143005-4711")+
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
		s.run(&Config{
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
		wantSave := savedNotice("20261202-143005-4711") +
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
		s.run(&Config{Line: true, Files: []string{"big"}, SaveDir: base, RescueMaxSize: &zero})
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
		s.run(&Config{Line: true, Files: []string{"small"}, SaveDir: base, RescueMaxSize: &limit})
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
		s.run(&Config{Line: true, Files: []string{"Private/big"}, SaveDir: base, NoRescue: []string{"~/Private"}, RescueMaxSize: &limit})
		if strings.Contains(stderr.String(), "rescue size limit") {
			t.Errorf("pattern-excluded file emitted size warning: %q", stderr.String())
		}
		if !strings.Contains(stderr.String(), "norescue in the configuration file covers this file") {
			t.Errorf("stderr = %q, want pattern warning on o rescue", stderr.String())
		}

		// Session default norescue: no size warning.
		stderr.Reset()
		s = newSam(strings.NewReader("o\n"), io.Discard, &stderr)
		s.run(&Config{Line: true, Files: []string{"pub"}, SaveDir: base, Options: OptionSet{Rescue: &off}, RescueMaxSize: &limit})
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
		s.run(&Config{Line: true, Files: []string{"big"}, SaveDir: base, RescueMaxSize: &limit})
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
	wantOne := "gamgee: unwritten changes from an earlier session in " + stateDirTilde() + "/saved/20261202-143005-1\n -. a\n"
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
	wantTwo := "gamgee: unwritten changes from 2 earlier sessions in " + stateDirTilde() + "\n -. a\n"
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
		pipeCmd := ",|sh -c 'echo partial; sleep 20'\n"
		if runtime.GOOS == "windows" {
			pipeCmd = ",|cmd /c \"echo partial & ping -n 20 127.0.0.1 >nul\"\n"
		}
		status := Run(Config{Line: true, Files: []string{"a"}, SaveDir: base, Stop: stop},
			strings.NewReader("$a/edit\\n/\n"+pipeCmd), io.Discard, &errb)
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
	cases := []struct {
		name string
		cmd  string
	}{
		{"bang", "!sleep 20"},
		{"bang_child", "!sh -c 'sleep 20; echo after'"},
		{"gt", ",>sleep 20"},
		{"gt_child", ",>sh -c 'sleep 20; echo after'"},
		{"lt", ",<sh -c 'echo partial; sleep 20'"},
		{"pipe", ",|sh -c 'echo partial; sleep 20'"},
	}
	if runtime.GOOS == "windows" {
		cases = []struct {
			name string
			cmd  string
		}{
			{"bang", "!ping -n 20 127.0.0.1 >nul"},
			{"bang_child", `!cmd /c "ping -n 20 127.0.0.1 >nul & echo after"`},
			{"gt", ",>ping -n 20 127.0.0.1 >nul"},
			{"gt_child", `,>cmd /c "ping -n 20 127.0.0.1 >nul & echo after"`},
			{"lt", `,<cmd /c "echo partial & ping -n 20 127.0.0.1 >nul"`},
			{"pipe", `,|cmd /c "echo partial & ping -n 20 127.0.0.1 >nul"`},
		}
	}
	for _, tc := range cases {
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
		start := time.Now()
		sleepCmd := "!sleep 20"
		if runtime.GOOS == "windows" {
			sleepCmd = "!ping -n 20 127.0.0.1 >nul"
		}
		status := Run(Config{Line: true, Files: []string{"input"}, Interrupt: intr},
			strings.NewReader("{\n1d\n"+sleepCmd+"\n!echo never\n}\n,p\nq\n"), &out, &errb)
		if d := time.Since(start); d > 10*time.Second {
			t.Fatalf("brace group waited too long: %v", d)
		}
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

// slowPattern builds a regex with many active Thompson NFA threads per
// character and no literal startchar in either forward or backward direction
// (and no '?' so it works as both /.../ and ?...?), so searching a large
// buffer of "a"s takes seconds unless canceled.
func slowPattern() string {
	half := strings.Repeat("(a|b)*", 12)
	return half + "z" + half
}

// signalAfterLineReader feeds commands from lines and calls onLine after
// returning the given index, so tests can trigger Stop or Interrupt once a
// busy command has begun without racing setup commands.
type hookLineReader struct {
	lines  []string
	idx    int
	onIdx  int
	onHook func()
}

func (r *hookLineReader) ReadLine(bool) (string, error) {
	if r.idx >= len(r.lines) {
		return "", io.EOF
	}
	line := r.lines[r.idx]
	if r.idx == r.onIdx && r.onHook != nil {
		r.onHook()
	}
	r.idx++
	return line, nil
}

func TestStopBusyNonShell(t *testing.T) {
	// Make a buffer large enough that a slow NFA search, global substitute,
	// or unmerged fileupdate takes several seconds if uncanceled.
	bigText := strings.Repeat(strings.Repeat("a", 60)+"\n", 25000) // ~1.5 MB, 25k lines
	pat := slowPattern()

	for _, tc := range []struct {
		name string
		cmd  string
	}{
		{"forward_search", "/" + pat + "/"},
		{"backward_search", "?" + pat + "?"},
		{"sparse_x_loop", ",x/" + pat + "/p"},
		{"global_substitute", ",s/" + pat + "/X/g"},
		{"short_match_substitute", ",s/a/b/g"},
		{"fileundo_commit", ",x/^/i/X/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, base := saveDir(t)
			writeFile(t, "big", bigText)
			writeFile(t, "clean", "untouched\n")

			stop := make(chan struct{})
			lr := &hookLineReader{
				lines: []string{
					"$a/MARK\\n/",
					tc.cmd,
				},
				onIdx: 1,
				onHook: func() {
					time.AfterFunc(40*time.Millisecond, func() { close(stop) })
				},
			}
			var errb bytes.Buffer
			start := time.Now()
			status := Run(Config{
				Line:       true,
				LineReader: lr,
				Files:      []string{"big", "clean"},
				SaveDir:    base,
				Stop:       stop,
			}, strings.NewReader(""), io.Discard, &errb)
			if d := time.Since(start); d > 5*time.Second {
				t.Fatalf("stop waited too long: %v", d)
			}
			if status != "stop" {
				t.Fatalf("status = %q, stderr = %q", status, errb.String())
			}
			// Only the dirty file is saved, with its exact
			// pre-command text (never half-applied).
			checkSave(t, base, []string{filepath.Join(dir, "big")}, []string{bigText + "MARK\n"})
		})
	}

	t.Run("clean_file_not_rescued_on_aborted_edit", func(t *testing.T) {
		_, base := saveDir(t)
		writeFile(t, "clean", bigText)
		stop := make(chan struct{})
		lr := &hookLineReader{
			lines: []string{",x/^/i/X/"},
			onIdx: 0,
			onHook: func() {
				time.AfterFunc(30*time.Millisecond, func() { close(stop) })
			},
		}
		var errb bytes.Buffer
		status := Run(Config{
			Line:       true,
			LineReader: lr,
			Files:      []string{"clean"},
			SaveDir:    base,
			Stop:       stop,
		}, strings.NewReader(""), io.Discard, &errb)
		if status != "stop" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
		if dirs := rescue.Pending(base); len(dirs) != 0 {
			t.Errorf("clean file was spuriously rescued in %v", dirs)
		}
	})

	t.Run("clean_file_not_rescued_on_aborted_pipe", func(t *testing.T) {
		_, base := saveDir(t)
		writeFile(t, "clean", "original\n")
		stop := make(chan struct{})
		time.AfterFunc(150*time.Millisecond, func() { close(stop) })
		var errb bytes.Buffer
		pipeCmd := ",|sh -c 'sleep 20'\n"
		if runtime.GOOS == "windows" {
			pipeCmd = ",|cmd /c \"ping -n 20 127.0.0.1 >nul\"\n"
		}
		status := Run(Config{
			Line:    true,
			Files:   []string{"clean"},
			SaveDir: base,
			Stop:    stop,
		}, strings.NewReader(pipeCmd), io.Discard, &errb)
		if status != "stop" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
		if dirs := rescue.Pending(base); len(dirs) != 0 {
			t.Errorf("clean file was spuriously rescued after aborted pipe in %v", dirs)
		}
	})
}

func TestInterruptBusyNonShell(t *testing.T) {
	bigText := strings.Repeat(strings.Repeat("a", 60)+"\n", 25000)
	pat := slowPattern()

	for _, tc := range []struct {
		name string
		cmd  string
	}{
		{"forward_search", "/" + pat + "/"},
		{"backward_search", "?" + pat + "?"},
		{"sparse_x_loop", ",x/" + pat + "/p"},
		{"short_match_substitute", ",s/a/b/g"},
		{"fileundo_commit", ",x/^/i/X/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveDir(t)
			writeFile(t, "big", bigText)

			intr := make(chan struct{}, 1)
			lr := &hookLineReader{
				lines: []string{
					"$a/MARK\\n/",
					tc.cmd,
					"$-1p",
					"u",
					"$-1p",
					"q",
				},
				onIdx: 1,
				onHook: func() {
					time.AfterFunc(40*time.Millisecond, func() {
						select {
						case intr <- struct{}{}:
						default:
						}
					})
				},
			}
			var out, errb bytes.Buffer
			start := time.Now()
			status := Run(Config{
				Line:       true,
				LineReader: lr,
				Files:      []string{"big"},
				Interrupt:  intr,
			}, strings.NewReader(""), &out, &errb)
			if d := time.Since(start); d > 5*time.Second {
				t.Fatalf("interrupt waited too long: %v", d)
			}
			if status != "0" {
				t.Fatalf("status = %q, stderr = %q", status, errb.String())
			}
			if !strings.Contains(errb.String(), "?interrupt\n") {
				t.Errorf("stderr = %q, want ?interrupt", errb.String())
			}
			// After interrupt, the committed MARK edit is still
			// intact and u cleanly reverts it to the original last
			// line.
			wantOut := "MARK\n" + strings.Repeat("a", 60) + "\n"
			if out.String() != wantOut {
				t.Errorf("stdout = %q, want %q", out.String(), wantOut)
			}
		})
	}
}

// TestStopMidFileundoOutflushEOF verifies that losing the terminal link during
// outflush() in the middle of fileundo rolls back the half-applied buffer and
// rescues the exact pre-command text.
func TestStopMidFileundoOutflushEOF(t *testing.T) {
	dir, base := saveDir(t)
	// Enough 60-char lines that ,x/^/i/X/ creates hundreds of unmerged
	// Hgrow/Hgrowdata messages and forces multiple outflush() calls.
	orig := strings.Repeat(strings.Repeat("a", 60)+"\n", 400)
	writeFile(t, "a", orig)

	l := link.New(nil)
	stop := make(chan struct{})
	var errb bytes.Buffer
	hostDone := make(chan string, 1)
	go func() {
		hostDone <- Run(Config{
			Files:   []string{"a"},
			SaveDir: base,
			Stop:    stop,
		}, l.Host(), l.Host(), &errb)
		l.Done()
	}()

	// Minimal protocol helpers on the terminal end of the link.
	sendMsg := func(typ proto.Tmesg, payload []byte) {
		var hdr [3]byte
		hdr[0] = byte(typ)
		binary.LittleEndian.PutUint16(hdr[1:], uint16(len(payload)))
		l.Send(append(hdr[:], payload...))
	}
	sendShort := func(typ proto.Tmesg, v uint16) {
		var p [2]byte
		binary.LittleEndian.PutUint16(p[:], v)
		sendMsg(typ, p[:])
	}
	var recvBuf []byte
	nextMsg := func() (proto.Hmesg, []byte) {
		for {
			for len(recvBuf) < 3 {
				if p := l.Recv(); len(p) > 0 {
					recvBuf = append(recvBuf, p...)
					continue
				}
				time.Sleep(time.Millisecond)
			}
			n := int(binary.LittleEndian.Uint16(recvBuf[1:3]))
			for len(recvBuf) < 3+n {
				if p := l.Recv(); len(p) > 0 {
					recvBuf = append(recvBuf, p...)
					continue
				}
				time.Sleep(time.Millisecond)
			}
			typ := proto.Hmesg(recvBuf[0])
			pay := append([]byte(nil), recvBuf[3:3+n]...)
			recvBuf = recvBuf[3+n:]
			return typ, pay
		}
	}

	// Startup handshake: Tversion, Tstartcmdfile, then bind file "a"
	// (tag 0) with Tstartfile so its rasp is active.
	sendShort(proto.Tversion, VERSION)
	var v0 [8]byte
	sendMsg(proto.Tstartcmdfile, v0[:])
	var fileTag uint16
	gotFileTag := false
	for {
		typ, pay := nextMsg()
		if typ == proto.Hnewname && !gotFileTag {
			fileTag = binary.LittleEndian.Uint16(pay[:2])
			gotFileTag = true
		}
		if typ == proto.Hack {
			sendMsg(proto.Tack, nil)
		}
		if typ == proto.Hunlock {
			break
		}
	}

	var sf [10]byte
	binary.LittleEndian.PutUint16(sf[0:2], fileTag)
	binary.LittleEndian.PutUint64(sf[2:10], 1)
	sendMsg(proto.Tstartfile, sf[:])
	for {
		typ, _ := nextMsg()
		if typ == proto.Hack {
			sendMsg(proto.Tack, nil)
		}
		if typ == proto.Hunlock {
			break
		}
	}

	// Make a committed edit so the file is dirty with known pre-command
	// text.
	sendCmd := func(cmd string) {
		var p [4]byte
		binary.LittleEndian.PutUint32(p[:], uint32(len(cmd)))
		sendMsg(proto.Tcmd, p[:])
		l.Send([]byte(cmd))
	}
	sendCmd("$a/MARK\\n/\n")
	for {
		typ, _ := nextMsg()
		if typ == proto.Hack {
			sendMsg(proto.Tack, nil)
		}
		if typ == proto.Hunlock {
			break
		}
	}

	// Now send the multi-edit command; close the link on the very first
	// Hack from inside fileundo (before it finishes).  Verify we actually
	// received Hgrow/Hgrowdata from mid-fileundo before Hack arrived.
	sendCmd(",x/^/i/X/\n")
	sawEdit := false
	for {
		typ, _ := nextMsg()
		if typ == proto.Hgrow || typ == proto.Hgrowdata {
			sawEdit = true
		}
		if typ == proto.Hack {
			l.Close()
			break
		}
	}
	if !sawEdit {
		t.Fatalf("did not observe Hgrow/Hgrowdata before Hack")
	}

	status := <-hostDone
	if status != "eof" {
		t.Fatalf("status = %q, stderr = %q, want eof", status, errb.String())
	}
	// The rescued text must be the clean pre-command text, with none of
	// the half-applied X prefixes.
	checkSave(t, base, []string{filepath.Join(dir, "a")}, []string{orig + "MARK\n"})
}

// TestMultiFileUpdateRollback verifies that stopping or interrupting during the
// second file's fileupdate in s.update() also rolls back the first file that
// had already finished fileupdate in the same command.
func TestMultiFileUpdateRollback(t *testing.T) {
	smallText := "alpha\nbeta\n"
	bigText := strings.Repeat(strings.Repeat("a", 60)+"\n", 25000)

	t.Run("stop", func(t *testing.T) {
		dir, base := saveDir(t)
		writeFile(t, "a_small", smallText)
		writeFile(t, "b_big", bigText)

		stop := make(chan struct{})
		lr := &hookLineReader{
			lines: []string{
				"b b_big",
				"$a/MARK\\n/",
				"X/./,x/^/i/X/",
			},
			onIdx: 2,
			onHook: func() {
				time.AfterFunc(40*time.Millisecond, func() { close(stop) })
			},
		}
		var errb bytes.Buffer
		status := Run(Config{
			Line:       true,
			LineReader: lr,
			Files:      []string{"a_small", "b_big"},
			SaveDir:    base,
			Stop:       stop,
		}, strings.NewReader(""), io.Discard, &errb)
		if status != "stop" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
		// a_small was clean before X and must not be rescued even if
		// its fileupdate finished before b_big was stopped; b_big must
		// retain its exact pre-command text.
		checkSave(t, base, []string{filepath.Join(dir, "b_big")}, []string{bigText + "MARK\n"})
	})

	t.Run("interrupt", func(t *testing.T) {
		saveDir(t)
		writeFile(t, "a_small", smallText)
		writeFile(t, "b_big", bigText)

		intr := make(chan struct{}, 1)
		lr := &hookLineReader{
			lines: []string{
				"b b_big",
				"X/./,x/^/i/X/",
				"b a_small",
				",p",
				"b b_big",
				"1p",
				"q",
			},
			onIdx: 1,
			onHook: func() {
				time.AfterFunc(40*time.Millisecond, func() {
					select {
					case intr <- struct{}{}:
					default:
					}
				})
			},
		}
		var out, errb bytes.Buffer
		status := Run(Config{
			Line:       true,
			LineReader: lr,
			Files:      []string{"a_small", "b_big"},
			Interrupt:  intr,
		}, strings.NewReader(""), &out, &errb)
		if status != "0" {
			t.Fatalf("status = %q, stderr = %q", status, errb.String())
		}
		if !strings.Contains(errb.String(), "?interrupt\n") {
			t.Errorf("stderr = %q, want ?interrupt", errb.String())
		}
		want := smallText + strings.Repeat("a", 60) + "\n"
		if out.String() != want {
			t.Errorf("stdout = %q, want %q", out.String(), want)
		}
	})
}

// TestUndoMidFileundoStopAndInterrupt verifies that stopping or interrupting
// in the middle of a large u (undo) restores the clean pre-undo buffer (for
// both the active file and any earlier file already undone in the same step)
// and, on interrupt, leaves the undo log intact so a subsequent u succeeds.
func TestUndoMidFileundoStopAndInterrupt(t *testing.T) {
	// Construct a buffer and matching undo log directly so setup takes a
	// couple of milliseconds rather than seconds, while replaying u takes
	// hundreds of milliseconds unless canceled.
	buildLargeUndo := func(s *Sam, lines int) (f *File, orig, edited string) {
		line := strings.Repeat("a", 60) + "\n"
		orig = strings.Repeat(line, lines)
		edited = strings.Repeat("X"+line, lines)
		f = s.newfile()
		f.unread = false
		s.bufinsert(&f.b, 0, []rune(edited))
		f.cleanseq = 0
		f.seq = 1
		f.mod = true
		// Undo log matching ,x/^/i/X/ at seq 1: baseline Dot/Mark at
		// seq 0, then Delete(p0, 1) records in descending p0 order.
		f.delta = make([]Undo, 0, lines+2)
		f.delta = append(f.delta,
			Undo{typ: Dot, mod: false, seq: 0, p0: 0, n: 0},
			Undo{typ: Mark, mod: false, seq: 0, p0: 0, n: 0},
		)
		for i := lines - 1; i >= 0; i-- {
			f.delta = append(f.delta, Undo{
				typ: Delete,
				mod: false,
				seq: 1,
				p0:  Posn(i * len(line)),
				n:   1,
			})
		}
		return f, orig, edited
	}

	t.Run("stop_mid_undo", func(t *testing.T) {
		dir, base := saveDir(t)
		stop := make(chan struct{})
		var errb bytes.Buffer
		s := newSam(strings.NewReader(""), io.Discard, &errb)
		s.savedir = base
		s.stop = stop
		s.seq = 2
		s.getcurwd()

		f, _, edited := buildLargeUndo(s, 20000)
		f.name = []rune("a")
		s.current(f)

		time.AfterFunc(20*time.Millisecond, func() { close(stop) })
		var status string
		start := time.Now()
		func() {
			defer func() {
				if r := recover(); r != nil {
					if e, ok := r.(samExit); ok {
						status = e.status
						return
					}
					panic(r)
				}
			}()
			s.undo(true)
		}()
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("stop mid-undo waited too long: %v", d)
		}
		if status != "stop" {
			t.Fatalf("status = %q, want stop", status)
		}
		// Must rescue the exact pre-undo buffer (never half-undone).
		checkSave(t, base, []string{filepath.Join(dir, "a")}, []string{edited})
	})

	t.Run("interrupt_mid_multi_file_undo_then_undo_succeeds", func(t *testing.T) {
		saveDir(t)
		intr := make(chan struct{}, 1)
		var errb bytes.Buffer
		s := newSam(strings.NewReader(""), io.Discard, &errb)
		s.intr = intr
		s.seq = 2

		// Small file undone first in s.undo(), followed by large file
		// interrupted mid-fileundo.  Both must be rolled back cleanly.
		fSmall := s.newfile()
		fSmall.unread = false
		s.bufinsert(&fSmall.b, 0, []rune("orig\n"))
		fSmall.cleanseq = 0
		s.seq = 1
		s.loginsert(fSmall, 0, []rune("X"))
		s.fileupdate(fSmall, false, false)
		s.seq = 2
		fSmall.name = []rune("a_small")
		s.sortname(fSmall)

		fBig, origBig, editedBig := buildLargeUndo(s, 20000)
		fBig.name = []rune("b_big")
		s.sortname(fBig)
		s.current(fBig)

		time.AfterFunc(20*time.Millisecond, func() {
			select {
			case intr <- struct{}{}:
			default:
			}
		})
		completed := s.protect(func() {
			s.undo(true)
		})
		if completed {
			t.Fatal("undo completed despite interrupt")
		}
		if !strings.Contains(errb.String(), "?interrupt\n") {
			t.Errorf("stderr = %q, want ?interrupt", errb.String())
		}
		if string(fSmall.b.c) != "Xorig\n" || !fileisdirty(fSmall) {
			t.Errorf("fSmall after interrupted undo: text=%q dirty=%v, want Xorig\\n dirty", string(fSmall.b.c), fileisdirty(fSmall))
		}
		if string(fBig.b.c) != editedBig || !fileisdirty(fBig) {
			t.Errorf("fBig after interrupted undo: len=%d dirty=%v, want pre-undo len=%d dirty", len(fBig.b.c), fileisdirty(fBig), len(editedBig))
		}

		// Now undo a smaller copy (just verify the undo log on fSmall
		// and a fresh 500-line undo actually succeeds after rollback;
		// for fBig, verify fBig.delta still has every original record).
		if got, want := len(fBig.delta), 20002; got != want {
			t.Errorf("len(fBig.delta) = %d, want %d", got, want)
		}
		if len(fBig.epsilon) != 0 {
			t.Errorf("len(fBig.epsilon) = %d, want 0", len(fBig.epsilon))
		}
		// Run u on fSmall (pointing curfile at fSmall) and verify
		// fSmall cleanly reverts too; use a quick 500-line undo to
		// verify end-to-end replay succeeds after rollback.
		fSmall2, origSmall2, editedSmall2 := buildLargeUndo(s, 500)
		fSmall2.name = []rune("c_mid")
		s.sortname(fSmall2)
		s.current(fSmall2)
		intr <- struct{}{}
		if s.protect(func() { s.undo(true) }) {
			t.Fatal("second undo completed despite interrupt")
		}
		if string(fSmall2.b.c) != editedSmall2 {
			t.Fatalf("fSmall2 changed after interrupted undo")
		}
		// Remove fBig from the menu so full undo runs quickly on fSmall
		// and fSmall2.
		s.delfile(fBig)
		if !s.undo(true) {
			t.Fatal("subsequent undo returned false")
		}
		if string(fSmall.b.c) != "orig\n" || fileisdirty(fSmall) {
			t.Errorf("fSmall after full undo: text=%q dirty=%v, want orig\\n clean", string(fSmall.b.c), fileisdirty(fSmall))
		}
		if string(fSmall2.b.c) != origSmall2 || fileisdirty(fSmall2) {
			t.Errorf("fSmall2 after full undo: match=%v dirty=%v, want orig clean", string(fSmall2.b.c) == origSmall2, fileisdirty(fSmall2))
		}
		_ = origBig
	})
}

// TestRollbackUndoBufferExhaustive verifies that rollbackUndoBuffer restores
// the exact pre-call buffer at every intermediate step of fileupdate, u, and
// u -1 across random mixes of inserts, deletes, substitutions, and multi-block
// edits.
func TestRollbackUndoBufferExhaustive(t *testing.T) {
	rng := rand.New(rand.NewPCG(42, 99))

	for trial := range 40 {
		s := newSam(strings.NewReader(""), io.Discard, io.Discard)
		s.seq = 1
		f := s.newfile()
		f.unread = false
		origLen := 50 + rng.IntN(400)
		orig := make([]rune, origLen)
		for i := range orig {
			orig[i] = rune('a' + rng.IntN(26))
		}
		s.bufinsert(&f.b, 0, orig)
		f.cleanseq = f.seq
		beforeUpdate := append([]rune(nil), f.b.c...)

		// Log a random monotonic sequence of deletes, inserts, and
		// multi-block inserts (>= RBUFSIZE).
		pos := Posn(0)
		for pos <= f.b.nc() {
			step := Posn(rng.IntN(80))
			if pos+step > f.b.nc() {
				break
			}
			pos += step
			switch rng.IntN(4) {
			case 0: // delete
				end := min(pos+Posn(1+rng.IntN(20)), f.b.nc())
				if end > pos {
					s.logdelete(f, pos, end)
					pos = end
				}
			case 1: // small insert
				ins := []rune(strings.Repeat("Z", 1+rng.IntN(15)))
				s.loginsert(f, pos, ins)
			case 2: // replace (delete + insert)
				end := min(pos+Posn(1+rng.IntN(15)), f.b.nc())
				if end > pos {
					s.logdelete(f, pos, end)
					pos = end
				}
				ins := []rune(strings.Repeat("Q", 1+rng.IntN(10)))
				s.loginsert(f, pos, ins)
			case 3: // multi-block insert bypassing s.merge
				ins := []rune(strings.Repeat("M", RBUFSIZE+rng.IntN(50)))
				s.loginsert(f, pos, ins)
				if rng.IntN(2) == 0 {
					// Second chunk at the exact same p0.
					s.loginsert(f, pos, []rune(strings.Repeat("N", RBUFSIZE)))
				}
			}
		}
		s.flushmerge()
		if len(f.epsilon) == 0 {
			continue
		}

		// Step through fileupdate (!isundo) one record at a time and
		// check rollbackUndoBuffer after every step.
		s.fileunsetdot(f, &f.delta, f.prevdot)
		s.fileunsetmark(f, &f.delta, f.prevmark)
		invStart := len(f.delta)
		for len(f.epsilon) > 0 {
			u := f.epsilon[len(f.epsilon)-1]
			switch u.typ {
			case Delete:
				s.fileundelete(f, &f.delta, u.p0, u.p0+u.n)
				s.bufdelete(&f.b, u.p0, u.p0+u.n)
			case Insert:
				s.fileuninsert(f, &f.delta, u.p0, u.n)
				s.bufinsert(&f.b, u.p0, u.buf[:u.n])
			}
			f.epsilon = f.epsilon[:len(f.epsilon)-1]
			got := rollbackUndoBuffer(f.b.c, f.delta[invStart:], false)
			if string(got) != string(beforeUpdate) {
				t.Fatalf("trial %d fileupdate rollback mismatch: got len %d, want len %d", trial, len(got), len(beforeUpdate))
			}
		}
		afterUpdate := append([]rune(nil), f.b.c...)

		// Step through u (isundo) one record at a time and check
		// rollbackUndoBuffer after every step.
		invStart = len(f.epsilon)
		for len(f.delta) > 0 {
			u := f.delta[len(f.delta)-1]
			if u.seq < f.seq {
				break
			}
			switch u.typ {
			case Delete:
				s.fileundelete(f, &f.epsilon, u.p0, u.p0+u.n)
				s.bufdelete(&f.b, u.p0, u.p0+u.n)
			case Insert:
				s.fileuninsert(f, &f.epsilon, u.p0, u.n)
				s.bufinsert(&f.b, u.p0, u.buf[:u.n])
			case Dot:
				s.fileunsetdot(f, &f.epsilon, f.dot.r)
			case Mark:
				s.fileunsetmark(f, &f.epsilon, f.mark)
			}
			f.delta = f.delta[:len(f.delta)-1]
			got := rollbackUndoBuffer(f.b.c, f.epsilon[invStart:], true)
			if string(got) != string(afterUpdate) {
				t.Fatalf("trial %d undo rollback mismatch: got len %d, want len %d", trial, len(got), len(afterUpdate))
			}
		}
		if string(f.b.c) != string(beforeUpdate) {
			t.Fatalf("trial %d full undo did not restore original", trial)
		}

		// Step through u -1 (redo, !isundo) one record at a time and
		// check rollbackUndoBuffer after every step.
		invStart = len(f.delta)
		for len(f.epsilon) > 0 {
			u := f.epsilon[len(f.epsilon)-1]
			switch u.typ {
			case Delete:
				s.fileundelete(f, &f.delta, u.p0, u.p0+u.n)
				s.bufdelete(&f.b, u.p0, u.p0+u.n)
			case Insert:
				s.fileuninsert(f, &f.delta, u.p0, u.n)
				s.bufinsert(&f.b, u.p0, u.buf[:u.n])
			case Dot:
				s.fileunsetdot(f, &f.delta, f.dot.r)
			case Mark:
				s.fileunsetmark(f, &f.delta, f.mark)
			}
			f.epsilon = f.epsilon[:len(f.epsilon)-1]
			got := rollbackUndoBuffer(f.b.c, f.delta[invStart:], false)
			if string(got) != string(beforeUpdate) {
				t.Fatalf("trial %d redo rollback mismatch: got len %d, want len %d", trial, len(got), len(beforeUpdate))
			}
		}
		if string(f.b.c) != string(afterUpdate) {
			t.Fatalf("trial %d full redo did not restore edited buffer", trial)
		}
	}
}

// TestStopAndInterruptBufload verifies that bufload and readio honor Stop and
// Interrupt without waiting for a slow/infinite reader to finish.
func TestStopAndInterruptBufload(t *testing.T) {
	t.Run("bufload_stop", func(t *testing.T) {
		stop := make(chan struct{})
		s := newSam(strings.NewReader(""), io.Discard, io.Discard)
		s.stop = stop
		reads := 0
		r := readerFunc(func(p []byte) (int, error) {
			reads++
			if reads == 3 {
				close(stop)
			}
			for i := range p {
				p[i] = 'x'
			}
			return len(p), nil
		})
		var raw int
		var status string
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					if e, ok := rec.(samExit); ok {
						status = e.status
						return
					}
					panic(rec)
				}
			}()
			s.bufload(&Buffer{}, 0, r, &raw, nil)
		}()
		if status != "stop" {
			t.Fatalf("bufload status = %q, want stop", status)
		}
		if reads != 3 {
			t.Errorf("bufload reads = %d, want 3", reads)
		}
	})

	t.Run("readio_interrupt", func(t *testing.T) {
		intr := make(chan struct{}, 1)
		var errb bytes.Buffer
		s := newSam(strings.NewReader(""), io.Discard, &errb)
		s.intr = intr
		s.seq = 1
		f := s.newfile()
		f.unread = false
		s.bufinsert(&f.b, 0, []rune("keep\n"))
		f.cleanseq = f.seq
		reads := 0
		s.ioR = readerFunc(func(p []byte) (int, error) {
			reads++
			if reads == 3 {
				intr <- struct{}{}
			}
			for i := range p {
				p[i] = 'y'
			}
			return len(p), nil
		})
		completed := s.protect(func() {
			s.readio(f, false, false, nil)
		})
		if completed {
			t.Fatalf("readio completed, want ?interrupt")
		}
		if !strings.Contains(errb.String(), "?interrupt\n") {
			t.Errorf("stderr = %q, want ?interrupt", errb.String())
		}
		if string(f.b.c) != "keep\n" {
			t.Errorf("buffer = %q, want keep\\n", string(f.b.c))
		}
		if fileisdirty(f) {
			t.Errorf("clean file marked dirty after interrupted readio")
		}
	})

	t.Run("load_interrupt_keeps_unread", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		want := "line one\nline two\n"
		writeFile(t, "target.txt", want)

		// Line-editor mode: interrupting load(f) must keep f unread and
		// preserve initline so a later load reads the real file from
		// disk instead of treating an empty buffer as read.
		intr := make(chan struct{}, 1)
		var errb bytes.Buffer
		s := newSam(strings.NewReader(""), io.Discard, &errb)
		s.intr = intr
		s.seq = 1
		f := s.newfile()
		f.name = []rune("target.txt")
		f.unread = true
		f.initline, f.hasinitline = 2, true
		s.current(f)
		intr <- struct{}{}

		if s.protect(func() { s.load(f) }) {
			t.Fatalf("load completed, want ?interrupt")
		}
		if !strings.Contains(errb.String(), "?interrupt\n") {
			t.Errorf("stderr = %q, want ?interrupt", errb.String())
		}
		if !f.unread {
			t.Fatalf("f.unread = false after interrupted load, want true")
		}
		if !f.hasinitline || f.initline != 2 {
			t.Errorf("initline = (%d, %v), want (2, true)", f.initline, f.hasinitline)
		}
		if s.curfile != nil {
			t.Errorf("curfile = %v after interrupted line-mode load, want nil", s.curfile)
		}
		if f.b.nc() != 0 {
			t.Errorf("buffer len = %d after interrupted load, want 0", f.b.nc())
		}

		// A subsequent load with no pending interrupt reads target.txt
		// cleanly and honors the preserved initline.
		if !s.protect(func() { s.load(f) }) {
			t.Fatalf("retry load failed: stderr=%q", errb.String())
		}
		if f.unread {
			t.Errorf("f.unread = true after retry load")
		}
		if got := string(f.b.c); got != want {
			t.Errorf("buffer = %q, want %q", got, want)
		}
		if got := string(f.b.c[f.dot.r.p1:f.dot.r.p2]); got != "line two\n" {
			t.Errorf("dot = %q, want %q", got, "line two\n")
		}
	})

	t.Run("downloaded_load_interrupt_closes_rasp", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		writeFile(t, "target.txt", "real contents\n")

		intr := make(chan struct{}, 1)
		var out bytes.Buffer
		s := newSam(strings.NewReader(""), &out, io.Discard)
		s.downloaded = true
		s.termlocked = 1
		s.intr = intr
		s.seq = 1
		s.cmd = s.newfile()
		s.cmd.unread = false
		f := s.newfile()
		f.name = []rune("target.txt")
		f.unread = true
		f.rasp = Rasp{p: []uint32{}, init: true}
		s.current(f)
		intr <- struct{}{}

		if s.protect(func() { s.load(f) }) {
			t.Fatalf("load completed, want ?interrupt")
		}
		if !f.unread {
			t.Errorf("f.unread = false after interrupted load, want true")
		}
		if f.rasp.init {
			t.Errorf("f.rasp.init = true after interrupted load, want false")
		}
		if !bytes.Contains(out.Bytes(), []byte{byte(Hclose)}) {
			t.Errorf("expected Hclose in host output, got %x", out.Bytes())
		}
	})
}

type readerFunc func([]byte) (int, error)

func (fn readerFunc) Read(p []byte) (int, error) { return fn(p) }

type hexitHookWriter struct {
	w      io.Writer
	onExit func()
	fired  bool
}

func (h *hexitHookWriter) Write(p []byte) (int, error) {
	n, err := h.w.Write(p)
	if !h.fired && len(p) == 3 && p[0] == byte(Hexit) && p[1] == 0 && p[2] == 0 {
		h.fired = true
		h.onExit()
	}
	return n, err
}

// TestQuitStopRace verifies that once q sends Hexit in terminal mode, a racing
// Stop or link EOF from the front end's Shutdown still exits cleanly with
// status "0" and does not rescue changes that double-q intentionally discarded.
func TestQuitStopRace(t *testing.T) {
	sendMsg := func(l *link.Link, typ proto.Tmesg, payload []byte) {
		msg := make([]byte, 3+len(payload))
		msg[0] = byte(typ)
		binary.LittleEndian.PutUint16(msg[1:3], uint16(len(payload)))
		copy(msg[3:], payload)
		l.Send(msg)
	}
	sendCmd := func(l *link.Link, cmd string) {
		var hdr [4]byte
		binary.LittleEndian.PutUint32(hdr[:], uint32(len(cmd)))
		sendMsg(l, proto.Tcmd, hdr[:])
		l.Send([]byte(cmd))
	}
	sendType := func(l *link.Link, tag uint16, p0 uint32, text string) {
		payload := make([]byte, 6+len(text)+1)
		binary.LittleEndian.PutUint16(payload[0:2], tag)
		binary.LittleEndian.PutUint32(payload[2:6], p0)
		copy(payload[6:], text)
		sendMsg(l, proto.Ttype, payload)
	}

	cases := []struct {
		name      string
		dirty     bool
		closeStop bool
		viaTcmd   bool
	}{
		{name: "clean_stop_on_hexit", dirty: false, closeStop: true},
		{name: "clean_eof_on_hexit", dirty: false, closeStop: false},
		{name: "discard_dirty_stop_on_hexit", dirty: true, closeStop: true},
		{name: "tcmd_stop_on_hexit", dirty: false, closeStop: true, viaTcmd: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, base := saveDir(t)
			writeFile(t, "f.txt", "before\n")

			l := link.New(nil)
			stop := make(chan struct{})
			var errb bytes.Buffer
			out := &hexitHookWriter{
				w: l.Host(),
				onExit: func() {
					if tc.closeStop {
						close(stop)
					}
					l.Close()
				},
			}
			done := make(chan string, 1)
			go func() {
				done <- Run(Config{
					Files:   []string{"f.txt"},
					SaveDir: base,
					Stop:    stop,
				}, l.Host(), out, &errb)
				l.Done()
			}()

			// Handshake: Tversion(2), Tstartcmdfile, Tack.  f.txt
			// is tag 0, ~~sam~~ is tag 1.
			drain := func() {
				for {
					l.WaitIdle()
					data := l.Recv()
					if len(data) == 0 {
						return
					}
					if bytes.Contains(data, []byte{byte(Hack), 0, 0}) {
						sendMsg(l, proto.Tack, nil)
					}
				}
			}
			var ver [2]byte
			binary.LittleEndian.PutUint16(ver[:], 2)
			sendMsg(l, proto.Tversion, ver[:])
			sendMsg(l, proto.Tstartcmdfile, make([]byte, 8))
			drain()

			if tc.dirty {
				sendCmd(l, "b f.txt\n")
				drain()
				sendCmd(l, ",c/discarded\\n/\n")
				drain()
				// First q warns ?changed files; second q
				// discards and sends Hexit.
				sendCmd(l, "q\n")
				drain()
				if out.fired {
					t.Fatal("first q sent Hexit despite unwritten changes")
				}
				sendCmd(l, "q\n")
			} else if tc.viaTcmd {
				sendCmd(l, "q\n")
			} else {
				sendType(l, 1, 0, "q\n")
			}

			select {
			case status := <-done:
				if status != "0" {
					t.Fatalf("Run status = %q, want \"0\" (stderr=%q)", status, errb.String())
				}
			case <-time.After(5 * time.Second):
				t.Fatal("host did not exit after Hexit")
			}
			if !out.fired {
				t.Fatal("Hexit hook never fired")
			}
			if errb.Len() != 0 {
				t.Errorf("unexpected stderr = %q", errb.String())
			}
			if saves := rescue.Pending(base); len(saves) != 0 {
				t.Errorf("rescue.Pending = %q, want empty", saves)
			}
		})
	}
}
