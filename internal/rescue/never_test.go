package rescue

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckPattern(t *testing.T) {
	for _, p := range []string{"/dev/shm", "~", "~/Private", "~/Private/**", "**/secret", "/media/*/vault", "/a/{b,c}"} {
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
}
