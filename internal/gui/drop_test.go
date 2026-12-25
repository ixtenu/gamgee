//go:build !nogui

package gui

import (
	"image"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/font/gofont"
	"gioui.org/unit"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/frontend"
)

func TestParseURIList(t *testing.T) {
	raw := strings.Join([]string{
		"# comment line",
		"",
		"   ",
		"file:///tmp/plain.txt\r",
		"file://localhost/tmp/with%20space%25%23%3F.txt\r",
		"file://MYHOST/tmp/caf%C3%A9.txt",
		"file://otherhost/tmp/remote.txt",
		"https://example.com/page",
		"sftp://host/path/file.txt",
		"file://",
		"not a uri",
		"file:///tmp/bad%FF.txt",
		"",
	}, "\n") + "\x00\x00"

	got := parseURIList([]byte(raw), "myhost")
	want := []dropItem{
		{path: "/tmp/plain.txt"},
		{path: "/tmp/with space%#?.txt"},
		{path: "/tmp/café.txt"},
		{err: "file://otherhost/tmp/remote.txt: not a local file"},
		{err: "https://example.com/page: not a local file"},
		{err: "sftp://host/path/file.txt: not a local file"},
		{err: "file://: invalid URI"},
		{err: "not a uri: invalid URI"},
		{path: "/tmp/bad\xff.txt"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("parseURIList mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}
}

func TestOpenDropItem(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.txt")
	spaced := filepath.Join(dir, "my file.txt")
	binFile := filepath.Join(dir, "bin.dat")
	subDir := filepath.Join(dir, "sub")
	if err := os.WriteFile(plain, []byte("hello\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spaced, []byte("world\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binFile, []byte{0, 1, 2, 0xff}, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(subDir, 0o777); err != nil {
		t.Fatal(err)
	}

	absPlain, _ := filepath.Abs(plain)
	absSpaced, _ := filepath.Abs(spaced)
	absBin, _ := filepath.Abs(binFile)
	if runtime.GOOS == "windows" {
		absPlain = filepath.ToSlash(absPlain)
		absSpaced = filepath.ToSlash(absSpaced)
		absBin = filepath.ToSlash(absBin)
	}

	cases := []struct {
		name        string
		item        dropItem
		wantCmd     string
		wantMsgPart string
	}{
		{
			name:    "regular file",
			item:    dropItem{path: plain},
			wantCmd: "B " + core.QuoteName(absPlain),
		},
		{
			name:    "file with space",
			item:    dropItem{path: spaced},
			wantCmd: "B " + core.QuoteName(absSpaced),
		},
		{
			name:    "binary file",
			item:    dropItem{path: binFile},
			wantCmd: "B " + core.QuoteName(absBin),
		},
		{
			name:        "directory",
			item:        dropItem{path: subDir},
			wantMsgPart: ": is a directory",
		},
		{
			name:        "missing file",
			item:        dropItem{path: filepath.Join(dir, "missing.txt")},
			wantMsgPart: "?drop: ",
		},
		{
			name:        "preclassified error",
			item:        dropItem{err: "https://example.com: not a local file"},
			wantMsgPart: "?drop: https://example.com: not a local file",
		},
		{
			name:        "invalid UTF-8",
			item:        dropItem{path: "/tmp/bad\xff.txt"},
			wantMsgPart: "not valid UTF-8",
		},
		{
			name:        "newline in path",
			item:        dropItem{path: "/tmp/a\nb.txt"},
			wantMsgPart: "contains a newline",
		},
		{
			name:        "NUL in path",
			item:        dropItem{path: "/tmp/a\x00b.txt"},
			wantMsgPart: "contains a NUL byte",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, msg := openDropItem(tc.item, runtime.GOOS)
			if tc.wantCmd != "" {
				if cmd != tc.wantCmd || msg != "" {
					t.Errorf("openDropItem = (%q, %q), want (%q, %q)", cmd, msg, tc.wantCmd, "")
				}
				return
			}
			if cmd != "" || !strings.Contains(msg, tc.wantMsgPart) {
				t.Errorf("openDropItem = (%q, %q), want cmd \"\" and msg containing %q", cmd, msg, tc.wantMsgPart)
			}
		})
	}

	// Symlinks to regular files open; symlinks to directories are skipped.
	linkFile := filepath.Join(dir, "link.txt")
	if err := os.Symlink(plain, linkFile); err == nil {
		cmd, msg := openDropItem(dropItem{path: linkFile}, runtime.GOOS)
		if cmd == "" || msg != "" {
			t.Errorf("symlink to file = (%q, %q), want B command", cmd, msg)
		}
	}
	linkDir := filepath.Join(dir, "linkdir")
	if err := os.Symlink(subDir, linkDir); err == nil {
		cmd, msg := openDropItem(dropItem{path: linkDir}, runtime.GOOS)
		if cmd != "" || !strings.Contains(msg, ": is a directory") {
			t.Errorf("symlink to dir = (%q, %q), want directory error", cmd, msg)
		}
	}
}

func TestDropFilesInUI(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	f1 := filepath.Join(dir, "alpha.txt")
	f2 := filepath.Join(dir, "beta two.txt")
	f3 := filepath.Join(dir, "bin.dat")
	sub := filepath.Join(dir, "subdir")
	if err := os.WriteFile(f1, []byte("first file\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("second file\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f3, []byte("hi\x00there\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sub, 0o777); err != nil {
		t.Fatal(err)
	}

	u := &ui{
		shaper:      NewShaper(false, gofont.Collection()),
		fontCatalog: func() *fontCatalog { return collectionFontCatalog(gofont.Collection()) },
		bridge:      frontend.New(nil),
		size:        image.Pt(1400, 1600),
	}
	u.paint.Theme = DefaultTheme()
	u.initFont(collectionFontCatalog(gofont.Collection()))
	u.setMetric(unit.Metric{PxPerDp: 1, PxPerSp: 1})
	u.start()
	t.Cleanup(func() {
		u.bridge.StopHost(os.Stderr)
		select {
		case <-u.bridge.HostDone():
		case <-time.After(10 * time.Second):
			t.Error("host did not exit")
		}
	})

	settle := func() {
		t.Helper()
		for {
			u.bridge.Link.WaitIdle()
			if !u.serve() {
				break
			}
		}
	}
	cmdText := func() string {
		var b strings.Builder
		for _, w := range u.term.Scene().Windows {
			if w.Command {
				for _, l := range w.Lines {
					b.WriteString(string(l.Runes))
				}
			}
		}
		return b.String()
	}

	settle()
	u.queueDrop([]dropItem{{path: f1}})
	settle()
	dropOut1 := cmdText()
	for _, want := range []string{"B ", "alpha.txt"} {
		if !strings.Contains(dropOut1, want) {
			t.Errorf("command window after single-file drop missing %q:\n%s", want, dropOut1)
		}
	}

	u.queueDrop([]dropItem{
		{path: sub},
		{err: "https://example.com: not a local file"},
		{path: f2},
		{path: f3},
	})
	settle()

	dropOut2 := cmdText()
	for _, want := range []string{
		"?drop: https://example.com: not a local file",
		"beta\\ two.txt",
		"bin.dat",
	} {
		if !strings.Contains(dropOut2, want) {
			t.Errorf("command window after mixed drop missing %q:\n%s", want, dropOut2)
		}
	}

	// Dropping a directory alone prints its ?drop: diagnostic without opening it.
	u.queueDrop([]dropItem{{path: sub}})
	settle()
	if got := cmdText(); !strings.Contains(got, ": is a directory") {
		t.Errorf("command window after directory drop missing directory error:\n%s", got)
	}

	// All three regular files should be open (subdir skipped).
	openFiles := u.term.Files()
	wantNames := map[string]bool{
		"alpha.txt":    false,
		"beta two.txt": false,
		"bin.dat":      false,
	}
	for _, f := range openFiles {
		if _, ok := wantNames[f.Name]; !ok {
			t.Errorf("unexpected open file %q", f.Name)
			continue
		}
		wantNames[f.Name] = true
	}
	for name, seen := range wantNames {
		if !seen {
			t.Errorf("dropped file %q was not opened; open=%+v", name, openFiles)
		}
	}

	// Verify n shows every dropped file has an open window ('+' prefix) and the
	// last dropped file is current ('.').
	u.term.Command("n")
	settle()
	nOut := cmdText()
	for _, want := range []string{
		" +  alpha.txt",
		" +  beta two.txt",
		" +. bin.dat",
	} {
		if !strings.Contains(nOut, want) {
			t.Errorf("n output missing %q:\n%s", want, nOut)
		}
	}
}
