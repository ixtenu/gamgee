package rescue

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheckPattern(t *testing.T) {
	valid := []string{
		"/dev/shm", "~", "~/Private", "~/Private/**", "**/secret",
		"/media/*/vault", "/a/{b,c}", "~/x[", "~/f{1..2000000000}",
	}
	if runtime.GOOS == "windows" {
		valid = append(valid, "C:/Private", `C:\Private\**`, "d:/vault")
	}
	for _, p := range valid {
		if err := CheckPattern(p); err != nil {
			t.Errorf("CheckPattern(%q) = %v, want nil", p, err)
		}
	}
	for _, p := range []string{"", "Private", "Private/**", "*.key", "~user/x", "./x"} {
		if err := CheckPattern(p); err == nil {
			t.Errorf("CheckPattern(%q) = nil, want an error", p)
		}
	}
}

func TestExcluded(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{"Private/sub", "Public", "real/vault", "mnt"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// A link into the vault, and a home reached through a link.
	if err := os.Symlink(filepath.Join(home, "real", "vault"), filepath.Join(home, "vault")); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(home, linked); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		patterns []string
		home     string
		path     string
		want     bool
	}{
		{[]string{"~/Private"}, home, home + "/Private/a.txt", true},
		{[]string{"~/Private"}, home, home + "/Private/sub/new.txt", true}, // need not exist
		{[]string{"~/Private"}, home, home + "/Private", true},
		{[]string{"~/Private"}, home, home + "/Privateer/a.txt", false},
		{[]string{"~/Private"}, home, home + "/Public/a.txt", false},
		{[]string{"~/Private/**"}, home, home + "/Private/sub/a.txt", true},
		{[]string{"~/P*e"}, home, home + "/Private/a.txt", true},
		{[]string{"~/{Public,Private}"}, home, home + "/Public/a.txt", true},
		{[]string{"**/sub"}, home, home + "/Private/sub/a.txt", true},
		{[]string{"/nowhere", "~/Public"}, home, home + "/Public/a.txt", true},
		{[]string{"~"}, home, home + "/a.txt", true},
		{nil, home, home + "/a.txt", false},

		// The file named through a link, the pattern naming the target.
		{[]string{"~/real/vault"}, home, home + "/vault/a.txt", true},
		// The pattern naming the link, the file named by its target.
		{[]string{"~/vault"}, home, home + "/real/vault/a.txt", true},
		{[]string{"~/vault/**"}, home, home + "/real/vault/a.txt", true},
		// Home given through a link, the file by its real name, and
		// back.
		{[]string{"~/Private"}, linked, home + "/Private/a.txt", true},
		{[]string{"~/Private"}, home, linked + "/Private/a.txt", true},
		{[]string{"~/Public"}, linked, home + "/Private/a.txt", false},
	} {
		if got := Excluded(c.patterns, c.home, c.path); got != c.want {
			t.Errorf("Excluded(%q, %s, %s) = %v, want %v", c.patterns, c.home, c.path, got, c.want)
		}
	}
	if runtime.GOOS == "windows" {
		drive := filepath.ToSlash(home)
		winCases := []struct {
			patterns []string
			path     string
			want     bool
		}{
			{[]string{strings.ToLower(drive) + "/private"}, drive + "/Private/a.txt", true},
			{[]string{filepath.FromSlash(drive + "/Private/**")}, drive + "/PRIVATE/sub/a.txt", true},
			{[]string{"~/PRIVATE"}, drive + "/private/a.txt", true},
			{[]string{"~/Private"}, drive + "/Public/a.txt", false},
		}
		for _, c := range winCases {
			if got := Excluded(c.patterns, home, c.path); got != c.want {
				t.Errorf("Windows Excluded(%q, %s, %s) = %v, want %v", c.patterns, home, c.path, got, c.want)
			}
		}
	}
}

func TestExcludedTrailingSlashDanglingAndGlobHome(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	for _, d := range []string{"media/usb/vault", "Private", "Public", "realdir"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0700); err != nil {
			t.Fatal(err)
		}
	}

	// Trailing slashes on wildcard and literal patterns.
	for _, c := range []struct {
		pattern string
		path    string
		want    bool
	}{
		{"~/media/*/vault/", filepath.Join(home, "media/usb/vault/s"), true},
		{"~/media/*/vault///", filepath.Join(home, "media/usb/vault/s"), true},
		{"**/vault/", filepath.Join(home, "media/usb/vault/s"), true},
		{"~/Private/**/", filepath.Join(home, "Private/sub/s"), true},
		{"~/", filepath.Join(home, "Public/a"), true},
		{"~/media/*/vault/", filepath.Join(home, "Public/a"), false},
	} {
		if got := Excluded([]string{c.pattern}, home, c.path); got != c.want {
			t.Errorf("Excluded(%q, %s, %s) = %v, want %v", c.pattern, home, c.path, got, c.want)
		}
	}

	if runtime.GOOS == "windows" {
		drive := filepath.ToSlash(home)
		if !Excluded([]string{drive + `/media/*/vault\`}, home, drive+"/media/usb/vault/s") {
			t.Errorf("Windows trailing backslash wildcard pattern failed to match")
		}
		vol := filepath.VolumeName(home)
		if !Excluded([]string{vol}, home, drive+"/Public/a") {
			t.Errorf("Windows bare drive pattern %q failed to match", vol)
		}
	}

	// Dangling symlinks pointing into excluded directories, and symlink loops.
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(home, "Private", "new.txt"), filepath.Join(home, "dangling_abs")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("Private", "new.txt"), filepath.Join(home, "dangling_rel")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(home, "Private", "newsub"), filepath.Join(home, "dangling_dir")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(home, "realdir"), filepath.Join(home, "dirlink")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..", "Private", "new.txt"), filepath.Join(home, "realdir", "rel_parent")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(home, "loop2"), filepath.Join(home, "loop1")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(home, "loop1"), filepath.Join(home, "loop2")); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			pattern string
			path    string
			want    bool
		}{
			{"~/Private", filepath.Join(home, "dangling_abs"), true},
			{"~/Private", filepath.Join(home, "dangling_rel"), true},
			{"~/Private", filepath.Join(home, "dangling_dir", "secret.txt"), true},
			{"~/Private", filepath.Join(home, "dirlink", "rel_parent"), true},
			{"~/dangling_dir", filepath.Join(home, "Private", "newsub", "secret.txt"), true},
			{"~/Private", filepath.Join(home, "loop1"), false},
		} {
			if got := Excluded([]string{c.pattern}, home, c.path); got != c.want {
				t.Errorf("dangling Excluded(%q, %s) = %v, want %v", c.pattern, c.path, got, c.want)
			}
		}
	}

	// Home directories (and symlink targets) containing glob metacharacters
	// must be matched literally.
	for _, metaDir := range []string{"user[1]", "user{a,b}"} {
		mhome := filepath.Join(base, metaDir)
		if err := os.MkdirAll(filepath.Join(mhome, "Private"), 0700); err != nil {
			t.Fatal(err)
		}
		if !Excluded([]string{"~/Private"}, mhome, filepath.Join(mhome, "Private", "a.txt")) {
			t.Errorf("literal match failed for home %q", mhome)
		}
		if !Excluded([]string{"~/P*e/"}, mhome, filepath.Join(mhome, "Private", "a.txt")) {
			t.Errorf("wildcard suffix match failed for home %q", mhome)
		}
		if Excluded([]string{"~/Private"}, mhome, filepath.Join(base, "user1", "Private", "a.txt")) {
			t.Errorf("glob home %q matched wrong directory user1", mhome)
		}
		if Excluded([]string{"~/P*e"}, mhome, filepath.Join(base, "usera", "Private", "a.txt")) {
			t.Errorf("glob home %q matched wrong directory usera", mhome)
		}
	}
	if runtime.GOOS != "windows" {
		uhome := filepath.Join(base, "user[")
		if err := os.MkdirAll(filepath.Join(uhome, "Private"), 0700); err != nil {
			t.Fatal(err)
		}
		if !Excluded([]string{"~/P*e"}, uhome, filepath.Join(uhome, "Private", "a.txt")) {
			t.Errorf("home with unclosed '[' failed to match")
		}
	}

	// Patterns ending in '[' and huge numeric ranges must not panic or
	// stall.
	if !Excluded([]string{"~/x["}, home, filepath.Join(home, "x[", "secret.txt")) {
		t.Errorf("pattern ending in '[' failed to match literal directory")
	}
	if Excluded([]string{"~/x["}, home, filepath.Join(home, "x", "secret.txt")) {
		t.Errorf("pattern ending in '[' matched unrelated path")
	}
	if !Excluded([]string{"~/f{1..2000000000}"}, home, filepath.Join(home, "f1234567890", "secret.txt")) {
		t.Errorf("huge numeric range pattern failed to match")
	}
	// "**/..." inside brace alternation after a literal prefix must match
	// zero intermediate directories.
	for _, p := range []string{
		filepath.Join(home, "secret", "key.txt"),
		filepath.Join(home, "sub", "secret", "key.txt"),
		filepath.Join(home, "vault", "pw.txt"),
	} {
		if !Excluded([]string{"~/{**/secret,**/vault}"}, home, p) {
			t.Errorf("brace **/ pattern failed to exclude %q", p)
		}
	}
	if runtime.GOOS == "windows" {
		for _, tc := range []struct {
			pat  string
			path string
			want bool
		}{
			{`//server/share`, `\\server\share\secret.txt`, true},
			{`\\server\share`, `\\server\share\sub\secret.txt`, true},
			{`//server/share/`, `\\server\share\secret.txt`, true},
			{`//server/share`, `\\server\share`, true},
			{`//server/share`, `\\server\share2\secret.txt`, false},
			{`//server/share/*.txt`, `\\server\share\a.txt`, true},
			{`//server/share/*.txt`, `\\server\share2\a.txt`, false},
		} {
			if got := Excluded([]string{tc.pat}, home, tc.path); got != tc.want {
				t.Errorf("UNC Excluded(%q, %q) = %v, want %v", tc.pat, tc.path, got, tc.want)
			}
		}
	}

	// Case-insensitive matching (used on Windows) must fold during glob
	// evaluation so mixed-ASCII ranges such as [A-_] and [0-Z] stay valid.
	lit1, glob1, ok := splitPattern("**/[A-_]secret.txt", home)
	if !ok {
		t.Fatal("splitPattern **/[A-_]secret.txt failed")
	}
	m1 := matcher{prefix: lit1, glob: glob1}
	for _, p := range []string{"/dir/Asecret.txt", "/dir/asecret.txt", "/dir/_SECRET.TXT"} {
		if !m1.matchesOrInFold(p, true) {
			t.Errorf("**/[A-_]secret.txt failed to match %q with fold=true", p)
		}
	}
	if m1.matchesOrInFold("/dir/~secret.txt", true) {
		t.Error("**/[A-_]secret.txt unexpectedly matched /dir/~secret.txt")
	}
	lit2, glob2, ok := splitPattern("/Vault/[0-Z]key", home)
	if !ok {
		t.Fatal("splitPattern /Vault/[0-Z]key failed")
	}
	m2 := matcher{prefix: lit2, glob: glob2}
	if !m2.matchesOrInFold("/vault/mKEY", true) || !m2.matchesOrInFold("/VAULT/5key", true) {
		t.Error("/Vault/[0-Z]key failed case-folded match")
	}
}
