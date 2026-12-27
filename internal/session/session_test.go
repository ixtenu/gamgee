package session

import (
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func intPtr(n int) *int       { return &n }
func boolPtr(b bool) *bool    { return &b }
func strPtr(s string) *string { return &s }

func TestPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("XDG_STATE_HOME", "")
	got, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, ".local", "state", "gamgee", "session.toml")
	if runtime.GOOS == "windows" {
		want = filepath.Join(dir, "gamgee", "session.toml")
	}
	if got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}

	xdg := filepath.Join(dir, "state")
	t.Setenv("XDG_STATE_HOME", xdg)
	got, err = Path()
	if err != nil {
		t.Fatal(err)
	}
	want = filepath.Join(xdg, "gamgee", "session.toml")
	if got != want {
		t.Errorf("Path() with XDG_STATE_HOME = %q, want %q", got, want)
	}
}

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "session.toml")
	mtime := time.Date(2026, 12, 7, 19, 30, 1, 123456789, time.UTC)
	raw := []byte("caf\xe9\x00\n")

	want := &Session{
		Version:     Version,
		Cwd:         "/home/u/project",
		CurrentFile: intPtr(0),
		LastPattern: "foo.*bar",
		Screen:      &Screen{Width: 1200, Height: 800, DpWidth: 600, DpHeight: 400},
		Files: []File{
			{
				Name:    "/home/u/project/a.go",
				Dot:     []int{10, 20},
				Mark:    []int{5, 5},
				Options: &Options{Tab: intPtr(4), Expand: boolPtr(false), Indent: boolPtr(true)},
			},
			{
				Name:      "/home/u/project/dirty.txt",
				Dirty:     true,
				Dot:       []int{0, 0},
				Text:      strPtr(""), // non-nil empty text must survive round-trip
				FoundCRLF: boolPtr(true),
				Disk:      &Disk{Dev: 2049, Ino: -1, Mtime: mtime, Size: 42},
			},
			{
				Name:       "",
				Dirty:      true,
				TextBase64: base64.StdEncoding.EncodeToString(raw),
			},
			{
				Name:     "/home/u/project/unread.txt",
				Unread:   true,
				InitLine: intPtr(42),
			},
		},
		Shells: []Shell{
			{Dir: "/home/u/project/sub"},
		},
		Windows: []Window{
			{Command: true, Rect: []int{0, 0, 1200, 160}, Current: true},
			{File: intPtr(0), Rect: []int{0, 160, 600, 800}, Origin: 50, Dot: []int{60, 70}, SelBack: true, Color: 0, Work: true, Jump: true, Front: true},
			{File: intPtr(0), Rect: []int{600, 160, 1200, 800}, Origin: 200, Dot: []int{210, 210}, Color: 1},
			{Shell: intPtr(0), Rect: []int{0, 500, 1200, 800}, Front: true},
		},
	}

	if err := Write(path, want, true); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0600 {
		t.Errorf("mode = %o, want 0600", fi.Mode().Perm())
	}

	got, warnings, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("unexpected warnings: %v", warnings)
	}
	if got.Version != want.Version || got.Cwd != want.Cwd || got.LastPattern != want.LastPattern {
		t.Fatalf("header = %+v, want %+v", got, want)
	}
	if got.CurrentFile == nil || *got.CurrentFile != 0 {
		t.Fatalf("CurrentFile = %v, want 0", got.CurrentFile)
	}
	if got.Screen == nil || *got.Screen != *want.Screen {
		t.Fatalf("Screen = %+v, want %+v", got.Screen, want.Screen)
	}
	if len(got.Files) != len(want.Files) {
		t.Fatalf("len(Files) = %d, want %d", len(got.Files), len(want.Files))
	}
	if got.Files[0].Options == nil || got.Files[0].Options.Tab == nil || *got.Files[0].Options.Tab != 4 ||
		got.Files[0].Options.Expand == nil || *got.Files[0].Options.Expand != false ||
		got.Files[0].Options.Indent == nil || *got.Files[0].Options.Indent != true {
		t.Errorf("file 0 options = %+v", got.Files[0].Options)
	}
	if got.Files[1].Text == nil || *got.Files[1].Text != "" {
		t.Errorf("file 1 empty dirty text = %v, want non-nil empty string", got.Files[1].Text)
	}
	if got.Files[1].FoundCRLF == nil || !*got.Files[1].FoundCRLF {
		t.Errorf("file 1 FoundCRLF = %v, want true", got.Files[1].FoundCRLF)
	}
	if got.Files[1].Disk == nil || got.Files[1].Disk.Ino != -1 || !got.Files[1].Disk.Mtime.Equal(mtime) {
		t.Errorf("file 1 Disk = %+v, want %+v", got.Files[1].Disk, want.Files[1].Disk)
	}
	if got.Files[2].TextBase64 != want.Files[2].TextBase64 {
		t.Errorf("file 2 TextBase64 = %q, want %q", got.Files[2].TextBase64, want.Files[2].TextBase64)
	}
	if !got.Files[3].Unread || got.Files[3].HasText() || got.Files[3].InitLine == nil || *got.Files[3].InitLine != 42 {
		t.Errorf("file 3 = %+v", got.Files[3])
	}
	if len(got.Shells) != 1 || got.Shells[0].Dir != "/home/u/project/sub" {
		t.Fatalf("Shells = %+v, want [/home/u/project/sub]", got.Shells)
	}
	if len(got.Windows) != len(want.Windows) {
		t.Fatalf("len(Windows) = %d, want %d", len(got.Windows), len(want.Windows))
	}
	if got.Windows[3].Shell == nil || *got.Windows[3].Shell != 0 || got.Windows[3].File != nil || got.Windows[3].Command {
		t.Errorf("window 3 = %+v", got.Windows[3])
	}
	if !got.Windows[0].Command || got.Windows[0].File != nil || !got.Windows[0].Current {
		t.Errorf("window 0 = %+v", got.Windows[0])
	}
	if got.Windows[1].File == nil || *got.Windows[1].File != 0 || !slices.Equal(got.Windows[1].Rect, []int{0, 160, 600, 800}) ||
		!got.Windows[1].SelBack || !got.Windows[1].Work || !got.Windows[1].Jump || !got.Windows[1].Front {
		t.Errorf("window 1 = %+v", got.Windows[1])
	}
}

func TestWritePreservesModeAndNoCreateDir(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "nope", "session.toml")
	if err := Write(missing, &Session{Version: Version}, false); err == nil {
		t.Errorf("Write with createDir=false into missing dir succeeded")
	}

	path := filepath.Join(dir, "existing.toml")
	if err := os.WriteFile(path, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, &Session{Version: Version, Cwd: "/tmp"}, false); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0644 {
		t.Errorf("mode = %o, want 0644 preserved", fi.Mode().Perm())
	}
}

func TestReadErrorsAndWarnings(t *testing.T) {
	dir := t.TempDir()
	_, _, err := Read(filepath.Join(dir, "missing.toml"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file err = %v, want fs.ErrNotExist", err)
	}

	cases := []struct {
		name string
		toml string
		want string
	}{
		{"syntax", "version = [", "session.toml:1:"},
		{"noversion", `cwd = "/tmp"`, "missing session version"},
		{"badversion", "version = 99\n", "unsupported session version 99"},
		{"badcur", "version = 1\ncurrent_file = 0\n", "current_file 0 out of range"},
		{"badscreen", "version = 1\n[screen]\nwidth = 0\nheight = 100\n", "must be positive"},
		{"bothtext", "version = 1\n[[file]]\ntext = \"a\"\ntext_base64 = \"YQ==\"\n", "both text and text_base64"},
		{"badb64", "version = 1\n[[file]]\ntext_base64 = \"!!!\"\n", "invalid text_base64"},
		{"badtab", "version = 1\n[[file]]\n[file.options]\ntab = 99\n", "tab=99"},
		{"baddot", "version = 1\n[[file]]\ndot = [5, 2]\n", "invalid range"},
		{"badinitline", "version = 1\n[[file]]\nunread = true\ninit_line = -1\n", "negative init_line"},
		{"badwinfile", "version = 1\n[[window]]\nfile = 0\nrect = [0, 0, 10, 10]\n", "out of range"},
		{"badcmdfile", "version = 1\n[[file]]\nname = \"/a\"\n[[window]]\ncommand = true\nfile = 0\nrect = [0, 0, 10, 10]\n", "command window cannot reference a file"},
		{"badcmdshell", "version = 1\n[[shell]]\ndir = \"/tmp\"\n[[window]]\ncommand = true\nshell = 0\nrect = [0, 0, 10, 10]\n", "command window cannot reference a shell"},
		{"badfileshell", "version = 1\n[[file]]\nname = \"/a\"\n[[shell]]\ndir = \"/tmp\"\n[[window]]\nfile = 0\nshell = 0\nrect = [0, 0, 10, 10]\n", "both a file and a shell"},
		{"badwinshell", "version = 1\n[[window]]\nshell = 0\nrect = [0, 0, 10, 10]\n", "shell index 0 out of range"},
		{"newlineshell", "version = 1\n[[shell]]\ndir = \"/a\\nb\"\n", "NUL or newline"},
		{"badrect", "version = 1\n[[window]]\ncommand = true\nrect = [10, 0, 5, 10]\n", "invalid rect"},
		{"badcolor", "version = 1\n[[window]]\ncommand = true\nrect = [0, 0, 10, 10]\ncolor = -1\n", "negative color"},
		{"baddpnan", "version = 1\n[screen]\nwidth = 100\nheight = 100\ndp_width = nan\n", "invalid dp size"},
		{"baddpinf", "version = 1\n[screen]\nwidth = 100\nheight = 100\ndp_height = inf\n", "invalid dp size"},
		{"newlinecwd", "version = 1\ncwd = \"/a\\nb\"\n", "NUL or newline"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, "session.toml")
			if err := os.WriteFile(p, []byte(tc.toml), 0600); err != nil {
				t.Fatal(err)
			}
			_, _, err := Read(p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Read = %v, want error containing %q", err, tc.want)
			}
		})
	}

	// Unknown keys produce warnings rather than errors.
	p := filepath.Join(dir, "warn.toml")
	if err := os.WriteFile(p, []byte("version = 1\nfuture_field = 123\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, warnings, err := Read(p)
	if err != nil {
		t.Fatalf("Read with unknown key failed: %v", err)
	}
	if s.Version != 1 || len(warnings) != 1 || !strings.Contains(warnings[0], "future_field") {
		t.Errorf("Read = %+v, warnings = %v", s, warnings)
	}
}

func TestWriteFollowsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks requires privileges on Windows")
	}
	dir := t.TempDir()
	s := &Session{Version: Version, Cwd: "/tmp"}

	// Symlink to existing target in another directory preserves the symlink
	// and target permissions while updating the target's contents.
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(sub, "real.toml")
	if err := os.WriteFile(target, []byte("old\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o640); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.toml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := Write(link, s, false); err != nil {
		t.Fatalf("Write through symlink: %v", err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("link is no longer a symlink: fi=%v err=%v", fi, err)
	}
	if fi, err := os.Stat(target); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("target perms = %v (err %v), want 0640", fi.Mode().Perm(), err)
	}
	got, _, err := Read(target)
	if err != nil || got.Cwd != "/tmp" {
		t.Errorf("target Read = (%+v, %v), want cwd /tmp", got, err)
	}

	// Dangling symlink creates the target and preserves the symlink.
	danglingTarget := filepath.Join(sub, "created.toml")
	danglingLink := filepath.Join(dir, "dangling.toml")
	if err := os.Symlink(filepath.Join("sub", "created.toml"), danglingLink); err != nil {
		t.Fatal(err)
	}
	if err := Write(danglingLink, s, false); err != nil {
		t.Fatalf("Write through dangling symlink: %v", err)
	}
	if fi, err := os.Lstat(danglingLink); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("danglingLink is no longer a symlink: fi=%v err=%v", fi, err)
	}
	if got, _, err := Read(danglingTarget); err != nil || got.Cwd != "/tmp" {
		t.Errorf("dangling target Read = (%+v, %v), want cwd /tmp", got, err)
	}

	// Symlink loop fails with an error and leaves the symlink untouched.
	loop1 := filepath.Join(dir, "loop1.toml")
	loop2 := filepath.Join(dir, "loop2.toml")
	if err := os.Symlink(loop2, loop1); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(loop1, loop2); err != nil {
		t.Fatal(err)
	}
	if err := Write(loop1, s, false); err == nil {
		t.Errorf("Write through symlink loop succeeded, want error")
	}
	if fi, err := os.Lstat(loop1); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("loop1 was replaced: fi=%v err=%v", fi, err)
	}
}
