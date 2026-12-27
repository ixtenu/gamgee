package rescue

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

// files returns the files under dir, relative to it, with their texts.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	m := make(map[string]string)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		m[filepath.ToSlash(rel)] = readFile(t, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// texts returns the names and texts of the files in the save in dir.
func texts(t *testing.T, dir string) []string {
	t.Helper()
	s, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	var list []string
	for _, f := range s.Files {
		list = append(list, f.Name+"="+readFile(t, s.TextPath(f)))
	}
	return list
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

// TestKeeperUpdate checks that each update leaves the save holding what it was
// given and nothing more, that a text already held is not written again, and
// that the files are readable by no one else.
func TestKeeperUpdate(t *testing.T) {
	base := t.TempDir()
	k := NewKeeper(base, 4711)
	defer k.Close()
	if entries(t, base) != nil {
		t.Fatalf("NewKeeper made %q", entries(t, base))
	}
	disk := &Disk{Dev: 2049, Ino: 1234, Mtime: when.Add(-time.Hour), Size: 6}
	if err := k.Update(when, []Buffer{
		{Name: "/home/u/a", Text: []byte("a1\n"), Disk: disk, Version: 1},
		{Text: []byte("scratch\n"), Version: 2},
	}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "running", "20261202-143005-4711")
	want := map[string]string{"index": files(t, dir)["index"], "1/files/home/u/a": "a1\n", "1/nameless/1": "scratch\n"}
	if lockInsideDir {
		want["lock"] = ""
	}
	if got := files(t, dir); !maps(got, want) {
		t.Errorf("after the first update: %q, want %q", got, want)
	}
	if _, err := os.Stat(lockPathFor(dir)); err != nil {
		t.Errorf("lock file missing at %s: %v", lockPathFor(dir), err)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{filepath.Join(base, "running"), dir} {
			if perm(t, p) != 0700 {
				t.Errorf("%s has mode %v, want 0700", p, perm(t, p))
			}
		}
		for _, p := range []string{"index", "lock", "1/files/home/u/a"} {
			if perm(t, filepath.Join(dir, p)) != 0600 {
				t.Errorf("%s has mode %v, want 0600", p, perm(t, filepath.Join(dir, p)))
			}
		}
	}
	if !k.Has(1) || !k.Has(2) || k.Has(3) || k.Has(0) {
		t.Errorf("Has(1, 2, 3, 0) = %v, %v, %v, %v; want true, true, false, false", k.Has(1), k.Has(2), k.Has(3), k.Has(0))
	}

	// a has not changed, so it has no text; the nameless file has; b is
	// new.
	later := when.Add(time.Minute)
	if err := k.Update(later, []Buffer{
		{Name: "/home/u/a", Disk: disk, Version: 1},
		{Name: "/home/u/b", Text: []byte("b1\n"), Version: 4},
		{Text: []byte("scratch 2\n"), Version: 3},
	}); err != nil {
		t.Fatal(err)
	}
	got := files(t, dir)
	delete(got, "index")
	want = map[string]string{"1/files/home/u/a": "a1\n", "2/files/home/u/b": "b1\n", "2/nameless/1": "scratch 2\n"}
	if lockInsideDir {
		want["lock"] = ""
	}
	if !maps(got, want) {
		t.Errorf("after the second update: %q, want %q", got, want)
	}
	s, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Time.Equal(later) || len(s.Files) != 3 || s.Files[0].Disk == nil || s.Files[0].Disk.Ino != 1234 {
		t.Errorf("Read = %+v", s)
	}
	if got, want := texts(t, dir), []string{"/home/u/a=a1\n", "/home/u/b=b1\n", "=scratch 2\n"}; !slices.Equal(got, want) {
		t.Errorf("texts = %q, want %q", got, want)
	}

	// Without a, whose directory goes with it.
	if err := k.Update(later, []Buffer{{Name: "/home/u/b", Version: 4}}); err != nil {
		t.Fatal(err)
	}
	wantEntries := []string{"2", "index"}
	if lockInsideDir {
		wantEntries = append(wantEntries, "lock")
	}
	if got := entries(t, dir); !slices.Equal(got, wantEntries) {
		t.Errorf("after the third update: %q, want %q", got, wantEntries)
	}
	if got := texts(t, dir); !slices.Equal(got, []string{"/home/u/b=b1\n"}) {
		t.Errorf("texts = %q", got)
	}

	// With nothing, there is no save; the next update makes one again.
	if err := k.Update(later, nil); err != nil {
		t.Fatal(err)
	}
	if got := entries(t, filepath.Join(base, "running")); len(got) != 0 {
		t.Errorf("running holds %q, want nothing", got)
	}
	if k.Has(4) {
		t.Errorf("Has(4) after the save was deleted")
	}
	if err := k.Update(later, []Buffer{{Name: "/home/u/b", Text: []byte("b2\n"), Version: 5}}); err != nil {
		t.Fatal(err)
	}
	if got := texts(t, filepath.Join(base, "running", "20261202-143105-4711")); !slices.Equal(got, []string{"/home/u/b=b2\n"}) {
		t.Errorf("texts = %q", got)
	}
}

func maps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// TestKeeperClash checks that files whose texts cannot all go where their names
// say are kept as Write keeps them.
func TestKeeperClash(t *testing.T) {
	base := t.TempDir()
	k := NewKeeper(base, 1)
	defer k.Close()
	if err := k.Update(when, []Buffer{
		{Name: "/a/b", Text: []byte("first\n"), Version: 1},
		{Name: "/a/b", Text: []byte("second\n"), Version: 2},
		{Name: "/a/b/c", Text: []byte("third\n"), Version: 3},
	}); err != nil {
		t.Fatal(err)
	}
	s, err := Read(filepath.Join(base, "running", "20261202-143005-1"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range s.Files {
		got = append(got, f.Text+": "+readFile(t, s.TextPath(f)))
	}
	if want := []string{"1/files/a/b: first\n", "1/other/2: second\n", "1/other/3: third\n"}; !slices.Equal(got, want) {
		t.Errorf("texts = %q, want %q", got, want)
	}
}

// TestKeeperFailure checks that when a text cannot be written, the file keeps
// the text the save held, and that when the index cannot be written, the save
// stays as it was.
func TestKeeperFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.Chmod does not make directories read-only on Windows")
	}
	if os.Getuid() == 0 {
		t.Skip("root writes where the test forbids it")
	}
	base := t.TempDir()
	k := NewKeeper(base, 1)
	defer k.Close()
	if err := k.Update(when, []Buffer{{Name: "/a", Text: []byte("a1\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "running", "20261202-143005-1")
	// Where the next update would write its texts, nothing can be.
	if err := os.Mkdir(filepath.Join(dir, "2"), 0500); err != nil {
		t.Fatal(err)
	}
	err := k.Update(when, []Buffer{
		{Name: "/a", Text: []byte("a2\n"), Version: 2},
		{Name: "/b", Text: []byte("b1\n"), Version: 3},
	})
	if err == nil {
		t.Errorf("Update did not fail")
	}
	if got := texts(t, dir); !slices.Equal(got, []string{"/a=a1\n"}) {
		t.Errorf("texts = %q, want a as it was", got)
	}
	if k.Has(2) || !k.Has(1) {
		t.Errorf("Has(1), Has(2) = %v, %v; want true, false", k.Has(1), k.Has(2))
	}

	os.Chmod(dir, 0500)
	defer os.Chmod(dir, 0700)
	if err := k.Update(when, []Buffer{{Name: "/a", Text: []byte("a3\n"), Version: 4}}); err == nil {
		t.Errorf("Update did not fail")
	}
	if got := texts(t, dir); !slices.Equal(got, []string{"/a=a1\n"}) {
		t.Errorf("texts = %q, want a as it was", got)
	}
}

// TestKeeperClaim checks that the save of an editor that is running is not
// claimed, and that once it has gone its save is.
func TestKeeperClaim(t *testing.T) {
	base := t.TempDir()
	k := NewKeeper(base, 1)
	if err := k.Update(when, []Buffer{{Name: "/a", Text: []byte("a\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	if dirs, err := Claim(base); err != nil || len(dirs) != 0 {
		t.Fatalf("Claim = %q, %v; want nothing while the editor runs", dirs, err)
	}
	k.Close() // as if it were killed
	dirs, err := Claim(base)
	if want := []string{filepath.Join(base, "restored", "20261202-143005-1")}; err != nil || !slices.Equal(dirs, want) {
		t.Fatalf("Claim = %q, %v; want %q", dirs, err, want)
	}
	if got := texts(t, dirs[0]); !slices.Equal(got, []string{"/a=a\n"}) {
		t.Errorf("texts = %q", got)
	}
	if got := entries(t, filepath.Join(base, "running")); len(got) != 0 {
		t.Errorf("running holds %q", got)
	}
	if err := k.Update(when, []Buffer{{Name: "/a", Text: []byte("a\n"), Version: 2}}); err == nil {
		t.Errorf("Update after Close did not fail")
	}
}

// TestClaimLeftovers checks what Claim does with directories in running that an
// editor killed while making or deleting its save left: those with no text to
// keep are deleted once they are not being worked on.
func TestClaimLeftovers(t *testing.T) {
	base := t.TempDir()
	running := filepath.Join(base, "running")
	old := time.Now().Add(-time.Hour)
	for _, d := range []struct {
		name string
		lock bool
		old  bool
	}{
		{".20261202-140000-1.part", true, false}, // its lock is free
		{".20261202-140000-2.gone", false, true}, // no lock, left long ago
		{".20261202-140000-3.part", false, false},
	} {
		dir := filepath.Join(running, d.name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if d.lock {
			writeFile(t, lockPathFor(dir), "")
		}
		if d.old {
			os.Chtimes(dir, old, old)
		}
	}
	if dirs, err := Claim(base); err != nil || len(dirs) != 0 {
		t.Errorf("Claim = %q, %v; want nothing", dirs, err)
	}
	if got := entries(t, running); !slices.Equal(got, []string{".20261202-140000-3.part"}) {
		t.Errorf("running holds %q, want only the one being made", got)
	}
}

// TestKeeperFinish checks that Finish leaves the save in saved, where Claim
// takes it as any other, and Discard deletes it.
func TestKeeperFinish(t *testing.T) {
	base := t.TempDir()
	k := NewKeeper(base, 1)
	if err := k.Update(when, []Buffer{{Name: "/a", Text: []byte("a1\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	later := when.Add(time.Minute)
	dir, err := k.Finish(later, []Buffer{{Name: "/a", Version: 1}, {Name: "/b", Text: []byte("b\n"), Version: 2}})
	if want := filepath.Join(base, "saved", "20261202-143005-1"); err != nil || dir != want {
		t.Fatalf("Finish = %q, %v; want %q", dir, err, want)
	}
	if got := texts(t, dir); !slices.Equal(got, []string{"/a=a1\n", "/b=b\n"}) {
		t.Errorf("texts = %q", got)
	}
	if s, _ := Read(dir); !s.Time.Equal(later) {
		t.Errorf("time = %v, want %v", s.Time, later)
	}
	if got := entries(t, filepath.Join(base, "running")); len(got) != 0 {
		t.Errorf("running holds %q", got)
	}
	if dirs, err := Claim(base); err != nil || len(dirs) != 1 {
		t.Errorf("Claim = %q, %v; want the save", dirs, err)
	}

	// Finishing with nothing to save, with or without a save made.
	for _, update := range []bool{false, true} {
		base := t.TempDir()
		k := NewKeeper(base, 1)
		if update {
			if err := k.Update(when, []Buffer{{Name: "/a", Text: []byte("a1\n"), Version: 1}}); err != nil {
				t.Fatal(err)
			}
		}
		if dir, err := k.Finish(later, nil); err != nil || dir != "" {
			t.Errorf("Finish with nothing = %q, %v", dir, err)
		}
		if got := entries(t, filepath.Join(base, "running")); len(got) != 0 {
			t.Errorf("running holds %q", got)
		}
		if got := entries(t, filepath.Join(base, "saved")); len(got) != 0 {
			t.Errorf("saved holds %q", got)
		}
	}

	base = t.TempDir()
	k = NewKeeper(base, 1)
	if err := k.Update(when, []Buffer{{Name: "/a", Text: []byte("a1\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := k.Discard(); err != nil {
		t.Fatal(err)
	}
	if got := entries(t, filepath.Join(base, "running")); len(got) != 0 {
		t.Errorf("running holds %q after Discard", got)
	}
	if dir, err := k.Finish(later, []Buffer{{Name: "/a", Text: []byte("a1\n"), Version: 1}}); err == nil || dir != "" {
		t.Errorf("Finish after Discard = %q, %v; want an error", dir, err)
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

// TestKeeperNormalizedPaths verifies that tidy does not delete freshly saved
// texts when the filesystem folds or normalizes directory or file names (such
// as case-insensitive or NFD-normalizing filesystems, or trailing dots on
// Windows), while still removing stale files on later updates.
func TestKeeperNormalizedPaths(t *testing.T) {
	p := "/home/u"
	if runtime.GOOS == "windows" {
		p = "C:/Users/u"
	}
	for _, names := range [][]string{
		{p + "/Src/a.c", p + "/src/b.c"},
		{p + "/caf\u00e9/a.c", p + "/cafe\u0301/b.c"},
		{p + "/src./a.c", p + "/src/b.c"},
		{p + "/src/a.", p + "/src/a"},
	} {
		base := t.TempDir()
		k := NewKeeper(base, 1)
		bufs := []Buffer{
			{Name: names[0], Text: []byte("first\n"), Version: 1},
			{Name: names[1], Text: []byte("second\n"), Version: 2},
		}
		if err := k.Update(when, bufs); err != nil {
			t.Fatalf("%q: Update: %v", names, err)
		}
		dir := k.dir()
		s, err := Read(dir)
		if err != nil {
			t.Fatalf("%q: Read: %v", names, err)
		}
		if len(s.Files) != 2 {
			t.Fatalf("%q: got %d files, want 2", names, len(s.Files))
		}
		for i, f := range s.Files {
			data, err := os.ReadFile(s.TextPath(f))
			if err != nil {
				t.Errorf("%q: ReadFile(%s): %v", names, f.Text, err)
			} else if string(data) != string(bufs[i].Text) {
				t.Errorf("%q: file %d = %q, want %q", names, i, data, bufs[i].Text)
			}
		}
		// Dropping the second buffer must still clean up its saved text.
		if err := k.Update(when, bufs[:1]); err != nil {
			t.Fatalf("%q: second Update: %v", names, err)
		}
		if got := texts(t, dir); !slices.Equal(got, []string{names[0] + "=first\n"}) {
			t.Errorf("%q: after dropping second: texts = %q", names, got)
		}
		k.Discard()
	}

	// Exercise the os.SameFile fallback on case-sensitive Unix filesystems
	// via a directory alias symlink inside the save directory.
	if runtime.GOOS != "windows" {
		base := t.TempDir()
		k := NewKeeper(base, 1)
		if err := k.Update(when, []Buffer{{Name: "/real/a.c", Text: []byte("keep\n"), Version: 1}}); err != nil {
			t.Fatal(err)
		}
		defer k.Discard()
		dir := k.dir()
		realFile := filepath.Join(dir, "1", "files", "real", "a.c")
		staleFile := filepath.Join(dir, "1", "files", "real", "stale.c")
		if err := os.WriteFile(staleFile, []byte("stale\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("real", filepath.Join(dir, "1", "files", "alias")); err != nil {
			t.Fatal(err)
		}
		k.index[0].Text = "1/files/alias/a.c"
		k.tidy()
		if _, err := os.Stat(realFile); err != nil {
			t.Errorf("aliased file was deleted: %v", err)
		}
		if _, err := os.Stat(staleFile); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stale file was not deleted: err=%v", err)
		}
	}
}

// TestKeeperFailureNameless verifies that a nameless buffer (with or without
// ID), a renamed buffer with ID, and an edited buffer ordered before an
// unchanged buffer of the same name all preserve their previous saved text when
// a new write fails, without resurrecting closed buffers.
func TestKeeperFailureNameless(t *testing.T) {
	// 1. Nameless buffer without ID (ID == 0) keeps its prior save on write
	// failure (simulated by nil Text with an unknown Version, which works on
	// every OS including Windows).
	base := t.TempDir()
	k := NewKeeper(base, 1)
	defer k.Discard()
	if err := k.Update(when, []Buffer{
		{Name: "", Text: []byte("anon1\n"), Version: 1},
		{Name: "/n", Text: []byte("named1\n"), Version: 2},
	}); err != nil {
		t.Fatal(err)
	}
	dir := k.dir()
	if err := k.Update(when, []Buffer{
		{Name: "", Text: nil, Version: 3},
		{Name: "/n", Text: nil, Version: 4},
	}); err == nil {
		t.Fatal("Update with missing texts succeeded, want error")
	}
	if got := texts(t, dir); !slices.Equal(got, []string{"=anon1\n", "/n=named1\n"}) {
		t.Errorf("ID=0 failure: texts = %q, want both previous texts", got)
	}

	// 2. Two nameless buffers with distinct IDs: removing ID 1 and failing
	// ID 2 must delete ID 1's save and keep ID 2's save.
	base2 := t.TempDir()
	k2 := NewKeeper(base2, 2)
	defer k2.Discard()
	if err := k2.Update(when, []Buffer{
		{Name: "", Text: []byte("first\n"), Version: 1, ID: 10},
		{Name: "", Text: []byte("second\n"), Version: 2, ID: 20},
	}); err != nil {
		t.Fatal(err)
	}
	dir2 := k2.dir()
	if err := k2.Update(when, []Buffer{
		{Name: "", Text: nil, Version: 3, ID: 20},
	}); err == nil {
		t.Fatal("Update2 succeeded, want error")
	}
	if got := texts(t, dir2); !slices.Equal(got, []string{"=second\n"}) {
		t.Errorf("two nameless IDs: texts = %q, want only second", got)
	}

	// 3. Edited/failing buffer ordered before an unchanged buffer with the
	// same empty name must not steal the unchanged buffer's text.
	base3 := t.TempDir()
	k3 := NewKeeper(base3, 3)
	defer k3.Discard()
	if err := k3.Update(when, []Buffer{
		{Name: "", Text: []byte("bufA\n"), Version: 1},
		{Name: "", Text: []byte("bufB\n"), Version: 2},
	}); err != nil {
		t.Fatal(err)
	}
	dir3 := k3.dir()
	if err := k3.Update(when, []Buffer{
		{Name: "", Text: nil, Version: 3},
		{Name: "", Version: 2},
	}); err == nil {
		t.Fatal("Update3 succeeded, want error")
	}
	if got := texts(t, dir3); !slices.Equal(got, []string{"=bufA\n", "=bufB\n"}) {
		t.Errorf("ordering test: texts = %q, want both bufA and bufB", got)
	}

	// 4. Renamed buffer with ID preserves its old save when the new write
	// fails.
	base4 := t.TempDir()
	k4 := NewKeeper(base4, 4)
	defer k4.Discard()
	if err := k4.Update(when, []Buffer{
		{Name: "", Text: []byte("draft\n"), Version: 1, ID: 99},
	}); err != nil {
		t.Fatal(err)
	}
	dir4 := k4.dir()
	if err := k4.Update(when, []Buffer{
		{Name: "/renamed", Text: nil, Version: 2, ID: 99},
	}); err == nil {
		t.Fatal("Update4 succeeded, want error")
	}
	if got := texts(t, dir4); !slices.Equal(got, []string{"=draft\n"}) {
		t.Errorf("renamed ID test: texts = %q, want draft", got)
	}
}

func TestKeeperFinishWithoutIndexRemovesDir(t *testing.T) {
	base := t.TempDir()
	k := NewKeeper(base, 11)
	if err := k.create(when); err != nil {
		t.Fatal(err)
	}
	// Block writeIndex from renaming index.new onto index by putting a
	// non-empty directory at index.
	block := filepath.Join(k.dir(), "index", "block")
	if err := os.MkdirAll(filepath.Dir(block), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, block, "x")
	dir, err := k.Finish(when, []Buffer{{Name: "/a", Text: []byte("hi\n"), Version: 1}})
	if err == nil || dir != "" {
		t.Fatalf("Finish without index = %q, %v; want empty dir and error", dir, err)
	}
	if got := entries(t, filepath.Join(base, "saved")); len(got) != 0 {
		t.Errorf("saved unexpectedly holds %q", got)
	}
	if got := entries(t, filepath.Join(base, "running")); len(got) != 0 {
		t.Errorf("running still holds %q", got)
	}
}

func TestKeeperCollisions(t *testing.T) {
	base := t.TempDir()
	k1 := NewKeeper(base, 12)
	if err := k1.Update(when, []Buffer{{Name: "/a", Text: []byte("a\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	k2 := NewKeeper(base, 12)
	if err := k2.Update(when, []Buffer{{Name: "/b", Text: []byte("b\n"), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	if k1.name == k2.name {
		t.Fatalf("two Keepers collided on name %q", k1.name)
	}
	// Pre-populate saved/ with k1.name so Finish must disambiguate.
	if _, err := Write(base, when, 12, []Buffer{{Name: "/pre", Text: []byte("pre\n")}}); err != nil {
		t.Fatal(err)
	}
	d1, err := k1.Finish(when, []Buffer{{Name: "/a", Version: 1}})
	if err != nil {
		t.Fatalf("k1.Finish: %v", err)
	}
	d2, err := k2.Finish(when, []Buffer{{Name: "/b", Version: 1}})
	if err != nil {
		t.Fatalf("k2.Finish: %v", err)
	}
	if d1 == d2 {
		t.Fatalf("Finish dirs collided: %q", d1)
	}
	dirs, err := Claim(base)
	if err != nil || len(dirs) != 3 {
		t.Fatalf("Claim = %q, %v; want 3 saves", dirs, err)
	}
}
