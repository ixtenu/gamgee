package rescue

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var when = time.Date(2026, 12, 2, 14, 30, 5, 0, time.UTC)

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func perm(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// TestWriteRead checks that what is written is read back as it was, and that
// the texts are where the description of the format says, byte for byte and
// readable by no one else.
func TestWriteRead(t *testing.T) {
	base := filepath.Join(t.TempDir(), "gamgee")
	disk := &Disk{Dev: 2049, Ino: 1234, Mtime: when.Add(-time.Hour), Size: 6}
	bufs := []Buffer{
		// No newline at the end, and a line that ended sam.save's
		// here-documents.
		{Name: "/home/u/notes.txt", Text: []byte("---/home/u/notes.txt\nlast"), Disk: disk},
		{Text: []byte("scratch\n")},
		{Text: []byte("more scratch\n")},
		{Name: "/home/u/αβγ", Text: []byte("ünïcode\n")},
		{Name: "C:/Users/u/win.txt", Text: []byte("windows\n")},
		{Name: "//srv/share/unc.txt", Text: []byte("unc\n")},
	}
	dir, err := Write(base, when, 4711, bufs)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(base, "saved", "20261202-143005-4711"); dir != want {
		t.Fatalf("dir = %q, want %q", dir, want)
	}
	for path, want := range map[string]string{
		"files/home/u/notes.txt":      "---/home/u/notes.txt\nlast",
		"nameless/1":                  "scratch\n",
		"nameless/2":                  "more scratch\n",
		"files/home/u/αβγ":            "ünïcode\n",
		"files/C/Users/u/win.txt":     "windows\n",
		"files/unc/srv/share/unc.txt": "unc\n",
	} {
		if got := readFile(t, filepath.Join(dir, path)); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
		if runtime.GOOS != "windows" {
			if p := perm(t, filepath.Join(dir, path)); p != 0600 {
				t.Errorf("%s has mode %v, want 0600", path, p)
			}
		}
	}
	if runtime.GOOS != "windows" {
		for _, d := range []string{base, filepath.Join(base, "saved"), dir} {
			if p := perm(t, d); p != 0700 {
				t.Errorf("%s has mode %v, want 0700", d, p)
			}
		}
	}

	s, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Time.Equal(when) || s.Dir != dir || len(s.Files) != len(bufs) {
		t.Fatalf("Read = %+v", s)
	}
	for i, f := range s.Files {
		b := bufs[i]
		if f.Name != b.Name || (f.Disk == nil) != (b.Disk == nil) {
			t.Errorf("file %d = %+v, want %+v", i, f, b)
		}
		if got := readFile(t, s.TextPath(f)); got != string(b.Text) {
			t.Errorf("file %d's text = %q, want %q", i, got, string(b.Text))
		}
	}
	if d := s.Files[0].Disk; d.Dev != disk.Dev || d.Ino != disk.Ino || d.Size != disk.Size || !d.Mtime.Equal(disk.Mtime) {
		t.Errorf("disk = %+v, want %+v", d, disk)
	}
}

// TestWriteClash checks that two files whose texts cannot both go where their
// names say are still both saved.
func TestWriteClash(t *testing.T) {
	bufs := []Buffer{
		{Name: "/a/b", Text: []byte("first\n")},
		{Name: "/a/b", Text: []byte("second\n")},  // the same name
		{Name: "/a/b/c", Text: []byte("third\n")}, // a name below a file
	}
	dir, err := Write(t.TempDir(), when, 1, bufs)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, f := range s.Files {
		texts = append(texts, f.Text+": "+readFile(t, s.TextPath(f)))
	}
	want := []string{"files/a/b: first\n", "other/2: second\n", "other/3: third\n"}
	if !slices.Equal(texts, want) {
		t.Errorf("texts = %q, want %q", texts, want)
	}
}

// TestReadCutOff checks that of a save whose index ends partway through a line,
// the files before that line are read.
func TestReadCutOff(t *testing.T) {
	dir, err := Write(t.TempDir(), when, 1, []Buffer{{Text: []byte("one\n")}, {Text: []byte("two\n")}})
	if err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(dir, "index")
	data := readFile(t, index)
	if err := os.WriteFile(index, []byte(data[:len(data)-5]), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Files) != 1 || s.Files[0].Text != "nameless/1" {
		t.Errorf("files = %+v, want only nameless/1", s.Files)
	}
}

// TestClaim checks that Claim takes every complete save, and one that was cut
// off once it has been left long enough, and that a save is taken once.
func TestClaim(t *testing.T) {
	base := t.TempDir()
	saved := filepath.Join(base, "saved")
	if _, err := Write(base, when.Add(time.Minute), 2, []Buffer{{Text: []byte("later\n")}}); err != nil {
		t.Fatal(err)
	}
	earlier, err := Write(base, when, 1, []Buffer{{Text: []byte("earlier\n")}})
	if err != nil {
		t.Fatal(err)
	}
	// A save cut off long ago, and one that may still be being written.
	old := time.Now().Add(-time.Hour)
	for _, name := range []string{".20261202-142000-3.part", ".20261202-143010-4.part"} {
		if err := os.Rename(earlier, filepath.Join(saved, name)); err != nil {
			t.Fatal(err)
		}
		if _, err := Write(base, when, 1, []Buffer{{Text: []byte("earlier\n")}}); err != nil {
			t.Fatal(err)
		}
		if name == ".20261202-142000-3.part" {
			os.Chtimes(filepath.Join(saved, name, "index"), old, old)
		}
	}

	dirs, err := Claim(base)
	if err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(base, "restored")
	want := []string{
		filepath.Join(restored, "20261202-142000-3"),
		filepath.Join(restored, "20261202-143005-1"),
		filepath.Join(restored, "20261202-143105-2"),
	}
	if !slices.Equal(dirs, want) {
		t.Errorf("Claim = %q, want %q", dirs, want)
	}
	left, _ := os.ReadDir(saved)
	if len(left) != 1 || left[0].Name() != ".20261202-143010-4.part" {
		t.Errorf("left in saved: %v", left)
	}
	if s, err := Read(dirs[2]); err != nil || len(s.Files) != 1 {
		t.Errorf("Read(%s) = %+v, %v", dirs[2], s, err)
	}

	if dirs, err := Claim(base); err != nil || len(dirs) != 0 {
		t.Errorf("second Claim = %q, %v; want nothing", dirs, err)
	}
	if dirs, err := Claim(t.TempDir()); err != nil || len(dirs) != 0 {
		t.Errorf("Claim with no saves = %q, %v; want nothing", dirs, err)
	}
}

// TestPrune checks that saves restored long ago are deleted, and that the time
// counts from when they were restored, not from when they were made.
func TestPrune(t *testing.T) {
	base := t.TempDir()
	for _, pid := range []int{1, 2} {
		if _, err := Write(base, when.Add(-30*24*time.Hour), pid, []Buffer{{Text: []byte("x\n")}}); err != nil {
			t.Fatal(err)
		}
	}
	dirs, err := Claim(base)
	if err != nil || len(dirs) != 2 {
		t.Fatalf("Claim = %q, %v", dirs, err)
	}
	old := time.Now().Add(-Keep - time.Hour)
	os.Chtimes(dirs[0], old, old)
	if err := Prune(base, Keep); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dirs[0]); !os.IsNotExist(err) {
		t.Errorf("%s was not pruned", dirs[0])
	}
	if _, err := os.Stat(dirs[1]); err != nil {
		t.Errorf("%s was pruned: %v", dirs[1], err)
	}
}

func TestDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Setenv("LOCALAPPDATA", `C:\Users\u\AppData\Local`)
		t.Setenv("XDG_STATE_HOME", `C:\state`)
		if dir, _ := Dir(); dir != `C:\state\gamgee` {
			t.Errorf("Dir = %q, want %q", dir, `C:\state\gamgee`)
		}
		t.Setenv("XDG_STATE_HOME", "state")
		if dir, _ := Dir(); dir != `C:\Users\u\AppData\Local\gamgee` {
			t.Errorf("Dir = %q, want %q", dir, `C:\Users\u\AppData\Local\gamgee`)
		}
		return
	}
	t.Setenv("HOME", "/home/u")
	t.Setenv("XDG_STATE_HOME", "/state")
	if dir, _ := Dir(); dir != "/state/gamgee" {
		t.Errorf("Dir = %q, want /state/gamgee", dir)
	}
	// A relative $XDG_STATE_HOME is to be ignored.
	t.Setenv("XDG_STATE_HOME", "state")
	if dir, _ := Dir(); dir != "/home/u/.local/state/gamgee" {
		t.Errorf("Dir = %q, want /home/u/.local/state/gamgee", dir)
	}
}

func TestPending(t *testing.T) {
	base := t.TempDir()
	if got := Pending(base); len(got) != 0 {
		t.Fatalf("empty dir: Pending = %q, want empty", got)
	}

	// Completed save in saved/.
	s1, err := Write(base, when.Add(time.Minute), 2, []Buffer{{Text: []byte("saved\n")}})
	if err != nil {
		t.Fatal(err)
	}
	// Abandoned .part save and fresh .part save in saved/.
	sOld, err := Write(base, when.Add(-time.Minute), 1, []Buffer{{Text: []byte("old part\n")}})
	if err != nil {
		t.Fatal(err)
	}
	sOldPart := filepath.Join(base, "saved", ".20261202-142905-1.part")
	if err := os.Rename(sOld, sOldPart); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(sOldPart, "index"), old, old)

	sFresh, err := Write(base, when.Add(2*time.Minute), 3, []Buffer{{Text: []byte("fresh part\n")}})
	if err != nil {
		t.Fatal(err)
	}
	sFreshPart := filepath.Join(base, "saved", ".20261202-143205-3.part")
	if err := os.Rename(sFresh, sFreshPart); err != nil {
		t.Fatal(err)
	}

	// Live locked save in running/ (must be skipped).
	live := NewKeeper(base, 4)
	if err := live.Update(when.Add(3*time.Minute), []Buffer{{Text: []byte("live\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	defer live.Discard()

	// Abandoned unlocked save in running/ (must be reported).
	dead := NewKeeper(base, 5)
	if err := dead.Update(when, []Buffer{{Text: []byte("dead\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	deadDir := filepath.Join(base, "running", "20261202-143005-5")
	dead.Close()

	// Hidden running/ directory (must be skipped).
	if err := os.MkdirAll(filepath.Join(base, "running", ".20261202-142800-6.gone"), 0700); err != nil {
		t.Fatal(err)
	}

	got := Pending(base)
	want := []string{sOldPart, deadDir, s1}
	if !slices.Equal(got, want) {
		t.Fatalf("Pending = %q, want %q", got, want)
	}

	// Pending must be read-only: calling it again returns the same list and
	// nothing was moved to restored/.
	if got2 := Pending(base); !slices.Equal(got2, want) {
		t.Errorf("second Pending = %q, want %q", got2, want)
	}
	if entries, err := os.ReadDir(filepath.Join(base, "restored")); err == nil && len(entries) != 0 {
		t.Errorf("Pending unexpectedly moved saves to restored/: %v", entries)
	}
}

// TestWriteNonLocalNames verifies that names which filepath.IsLocal rejects
// (such as names with colons or DOS device names on Windows, or degenerate
// traversal paths) fall back to other/ rather than creating unreadable entries,
// and that Read skips a non-local entry without hiding later files in the
// index.
func TestWriteNonLocalNames(t *testing.T) {
	prefix := "/home/u"
	if runtime.GOOS == "windows" {
		prefix = "C:/Users/u"
	}
	bufs := []Buffer{
		{Name: prefix + "/src/new.txt:10", Text: []byte("colon\n"), Version: 1},
		{Name: prefix + "/src/prn", Text: []byte("prn\n"), Version: 2},
		{Name: prefix + "/src/nul", Text: []byte("nul\n"), Version: 3},
		{Name: "/", Text: []byte("root\n"), Version: 4},
		{Name: "/../../escape", Text: []byte("escape\n"), Version: 5},
		{Name: prefix + "/src/b.c", Text: []byte("normal\n"), Version: 6},
	}

	// Test Write + Read.
	dir, err := Write(t.TempDir(), when, 1, bufs)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	s, err := Read(dir)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(s.Files) != len(bufs) {
		t.Fatalf("Write/Read returned %d files, want %d", len(s.Files), len(bufs))
	}
	for i, f := range s.Files {
		if got := readFile(t, s.TextPath(f)); got != string(bufs[i].Text) {
			t.Errorf("Write/Read file %d (%q, text %q) = %q, want %q", i, f.Name, f.Text, got, bufs[i].Text)
		}
		if runtime.GOOS == "windows" && i < 3 && !strings.HasPrefix(f.Text, "other/") {
			t.Errorf("Windows file %d (%q) stored at %q, want other/", i, f.Name, f.Text)
		}
	}

	// Test Keeper.Update + Read.
	kbase := t.TempDir()
	k := NewKeeper(kbase, 2)
	if err := k.Update(when, bufs); err != nil {
		t.Fatalf("Keeper.Update: %v", err)
	}
	k.Close()
	dirs, err := Claim(kbase)
	if err != nil || len(dirs) != 1 {
		t.Fatalf("Claim = %q, %v", dirs, err)
	}
	ks, err := Read(dirs[0])
	if err != nil {
		t.Fatalf("Keeper Read: %v", err)
	}
	if len(ks.Files) != len(bufs) {
		t.Fatalf("Keeper Read returned %d files, want %d", len(ks.Files), len(bufs))
	}
	for i, f := range ks.Files {
		if got := readFile(t, ks.TextPath(f)); got != string(bufs[i].Text) {
			t.Errorf("Keeper file %d (%q) = %q, want %q", i, f.Name, got, bufs[i].Text)
		}
	}

	// Test Read skipping non-local entries while preserving later entries.
	badDir := t.TempDir()
	index := `{"time":"2026-12-02T14:30:05Z","pid":1}
{"name":"/bad1","text":"../escape"}
{"name":"/bad2","text":"."}
{"name":"/bad3","text":""}
{"name":"/good","text":"files/good"}
`
	if err := os.WriteFile(filepath.Join(badDir, "index"), []byte(index), 0600); err != nil {
		t.Fatal(err)
	}
	bs, err := Read(badDir)
	if err != nil {
		t.Fatalf("Read with bad entries: %v", err)
	}
	if len(bs.Files) != 1 || bs.Files[0].Name != "/good" || bs.Files[0].Text != "files/good" {
		t.Errorf("Read = %+v, want only /good", bs.Files)
	}
}

func TestSaveNameCollisions(t *testing.T) {
	base := t.TempDir()
	// Two Write calls with the same timestamp and pid must both succeed.
	d1, err := Write(base, when, 42, []Buffer{{Name: "/a", Text: []byte("one\n")}})
	if err != nil {
		t.Fatalf("first Write: %v", err)
	}
	d2, err := Write(base, when, 42, []Buffer{{Name: "/b", Text: []byte("two\n")}})
	if err != nil {
		t.Fatalf("second Write: %v", err)
	}
	if d1 == d2 {
		t.Fatalf("colliding Writes returned the same dir %q", d1)
	}
	dirs, err := Claim(base)
	if err != nil || len(dirs) != 2 {
		t.Fatalf("first Claim = %q, %v; want 2 dirs", dirs, err)
	}
	// Another save with the same timestamp and pid after restored/ already
	// holds that name must still be claimed without error.
	if _, err := Write(base, when, 42, []Buffer{{Name: "/c", Text: []byte("three\n")}}); err != nil {
		t.Fatalf("third Write: %v", err)
	}
	dirs2, err := Claim(base)
	if err != nil || len(dirs2) != 1 {
		t.Fatalf("second Claim = %q, %v; want 1 dir", dirs2, err)
	}
}

func TestClaimRunningGoneSharesLockStem(t *testing.T) {
	base := t.TempDir()
	k := NewKeeper(base, 7)
	if err := k.Update(when, []Buffer{{Name: "/x", Text: []byte("keep\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	name := k.name
	k.Close()
	// Simulate a leftover .NAME.gone directory sharing the same lock stem.
	gone := filepath.Join(base, "running", "."+name+".gone")
	if err := os.MkdirAll(gone, 0700); err != nil {
		t.Fatal(err)
	}
	if lockInsideDir {
		if err := os.WriteFile(filepath.Join(gone, lockName), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	dirs, err := Claim(base)
	if err != nil || len(dirs) != 1 {
		t.Fatalf("Claim = %q, %v; want 1 claimed save", dirs, err)
	}
	if got := entries(t, filepath.Join(base, "running")); len(got) != 0 {
		t.Errorf("running still holds %q", got)
	}
}

func TestSortSavesByHeaderTime(t *testing.T) {
	base := t.TempDir()
	// Create a Keeper at T=0, write a saved/ crash at T+10s, then update the
	// Keeper at T+20s and abandon it.  Its directory name is still from T=0,
	// so sorting by header.Time must place the updated Keeper save *after*
	// the T+10s save in both Pending and Claim.
	k := NewKeeper(base, 11)
	if err := k.Update(when, []Buffer{{Name: "/a", Text: []byte("v1\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	midDir, err := Write(base, when.Add(10*time.Second), 22, []Buffer{{Name: "/b", Text: []byte("mid\n")}})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Update(when.Add(20*time.Second), []Buffer{{Name: "/a", Text: []byte("v2\n"), Version: 2}}); err != nil {
		t.Fatal(err)
	}
	k.Close()

	// Also simulate a DST fall-back where a chronologically newer instant has
	// an earlier local wall-clock directory basename (01:30 -08:00 is after
	// 01:45 -07:00).
	dstBefore := time.Date(2027, 11, 7, 1, 45, 0, 0, time.FixedZone("PDT", -7*3600))
	dstAfter := time.Date(2027, 11, 7, 1, 30, 0, 0, time.FixedZone("PST", -8*3600))
	if !dstAfter.After(dstBefore) {
		t.Fatal("test setup: dstAfter must be chronologically after dstBefore")
	}
	if _, err := Write(base, dstBefore, 33, []Buffer{{Name: "/dst1", Text: []byte("1\n")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(base, dstAfter, 44, []Buffer{{Name: "/dst2", Text: []byte("2\n")}}); err != nil {
		t.Fatal(err)
	}

	checkOrder := func(label string, dirs []string) {
		t.Helper()
		if len(dirs) != 4 {
			t.Fatalf("%s returned %d dirs (%v), want 4", label, len(dirs), dirs)
		}
		var names []string
		for _, d := range dirs {
			s, err := Read(d)
			if err != nil {
				t.Fatalf("%s Read(%q): %v", label, d, err)
			}
			names = append(names, s.Files[0].Name)
		}
		want := []string{"/b", "/a", "/dst1", "/dst2"}
		if !slices.Equal(names, want) {
			t.Errorf("%s order = %v (midDir=%s), want %v", label, names, filepath.Base(midDir), want)
		}
	}

	checkOrder("Pending", Pending(base))
	claimed, err := Claim(base)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	checkOrder("Claim", claimed)
}
