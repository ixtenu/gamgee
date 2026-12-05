package desktop

import (
	"bufio"
	"bytes"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestIcons checks that each PNG is square and of the size its name says,
// which is the directory `make install` puts it in, and that Icons returns
// them in order.
func TestIcons(t *testing.T) {
	names, err := filepath.Glob(ID + "-*.png")
	if err != nil {
		t.Fatal(err)
	}
	if len(names) == 0 {
		t.Fatal("no PNGs of the icon")
	}
	sizes := map[int]bool{}
	for _, name := range names {
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, ID+"-"), ".png"))
		if err != nil {
			t.Errorf("%s: name gives no size", name)
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(b))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if cfg.Width != n || cfg.Height != n {
			t.Errorf("%s is %dx%d, want %dx%d", name, cfg.Width, cfg.Height, n, n)
		}
		sizes[n] = true
	}
	// What the desktop entry specification asks for at least.
	if !sizes[48] {
		t.Errorf("no 48x48 PNG")
	}
	if _, err := os.Stat(ID + ".svg"); err != nil {
		t.Error(err)
	}

	ms := Icons(128)
	prev := 0
	for _, m := range ms {
		n := m.Bounds().Dx()
		if n <= prev || n > 128 || !sizes[n] {
			t.Errorf("Icons(128) gives sizes out of order or not asked for: %d after %d", n, prev)
		}
		prev = n
	}
	want := 0
	for n := range sizes {
		if n <= 128 {
			want++
		}
	}
	if len(ms) != want {
		t.Errorf("Icons(128) gives %d images, want %d", len(ms), want)
	}
}

// TestEntry checks that the desktop entry names the icon and the window as
// the window names itself, and starts the program in the way the Makefile
// expects when it puts in the program's full path.
func TestEntry(t *testing.T) {
	name := ID + ".desktop"
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	keys := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			keys[k] = v
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"Icon":           ID,
		"StartupWMClass": ID,
		"Exec":           "gamgee %F",
		"TryExec":        "gamgee",
	} {
		if got := keys[k]; got != want {
			t.Errorf("%s: %s=%s, want %s", name, k, got, want)
		}
	}

	// The specification's own checker, if it is here.
	if _, err := exec.LookPath("desktop-file-validate"); err != nil {
		t.Logf("not validated: %v", err)
		return
	}
	out, err := exec.Command("desktop-file-validate", name).CombinedOutput()
	if err != nil || len(out) > 0 {
		t.Errorf("desktop-file-validate %s: %v\n%s", name, err, out)
	}
}
