package core

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/proto"
)

// TestReloadProtocol checks that C sends Hconfig only when ReloadConfig is set
// and the terminal opted in via Tfeatures bit 1 (FeatureConfig), sends Hoptions
// for changed files when FeatureOptions is set, and sends neither when
// ReloadConfig fails.
func TestReloadProtocol(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	writeFile(t, "a.txt", "hello\n")

	var next HostConfig
	var nextErr error
	reload := func() (HostConfig, error) {
		return next, nextErr
	}

	synctest.Test(t, func(t *testing.T) {
		wake := make(chan struct{}, 1)
		l := link.New(func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		})
		var stderr bytes.Buffer
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(Config{Files: []string{"a.txt"}, ReloadConfig: reload}, l.Host(), l.Host(), &stderr)
			l.Done()
		}()
		term := NewTerm(&termEnd{l: l, wake: wake}, &termEnd{l: l, wake: wake})
		settle := func() []string {
			var all []string
			for {
				got := term.Wait()
				all = append(all, got...)
				if len(got) != 0 && got[len(got)-1] == "Hack" {
					term.Send(Tack)
					continue
				}
				return all
			}
		}

		settle()
		term.Send(Tversion, uint16(2))
		term.Send(Tstartcmdfile, uint64(CmdFile))
		settle()
		term.Send(Tstartfile, uint16(0), uint64(0x2000))
		settle()

		// Without FeatureConfig (only FeatureOptions), C sends Hoptions
		// but not Hconfig.
		term.Send(Tfeatures, uint32(proto.FeatureOptions))
		settle()
		tab4 := 4
		on := true
		next = HostConfig{Options: OptionSet{Tab: &tab4, Expand: &on}}
		term.Cmd("C\n")
		got := settle()
		if !slices.Contains(got, "Hoptions tag=0 tab=4 flags=1") {
			t.Errorf("without FeatureConfig: got %q, want Hoptions tag=0 tab=4 flags=1", got)
		}
		if slices.Contains(got, "Hconfig") {
			t.Errorf("without FeatureConfig: unexpected Hconfig in %q", got)
		}

		// With FeatureConfig set, C sends Hoptions and Hconfig.
		term.Send(Tfeatures, uint32(proto.FeatureOptions|proto.FeatureConfig))
		settle()
		tab2 := 2
		next = HostConfig{Options: OptionSet{Tab: &tab2}, Warnings: []string{"extra key"}}
		term.Cmd("C\n")
		got = settle()
		if !slices.Contains(got, "Hoptions tag=0 tab=2 flags=0") {
			t.Errorf("with FeatureConfig: got %q, want Hoptions tag=0 tab=2 flags=0", got)
		}
		if !slices.Contains(got, "Hconfig") {
			t.Errorf("with FeatureConfig: missing Hconfig in %q", got)
		}
		if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "?warning: extra key") }) {
			t.Errorf("with FeatureConfig: missing warning in %q", got)
		}

		// A reload error reports ?error and sends neither Hoptions nor
		// Hconfig, leaving the previous tab=2 intact.
		tab7 := 7
		next = HostConfig{Options: OptionSet{Tab: &tab7}}
		nextErr = errors.New("config.toml:3: syntax error")
		term.Cmd("C\n")
		got = settle()
		if slices.Contains(got, "Hconfig") {
			t.Errorf("on error: unexpected Hconfig in %q", got)
		}
		if slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, "Hoptions ") }) {
			t.Errorf("on error: unexpected Hoptions in %q", got)
		}
		if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "?config.toml:3: syntax error") }) {
			t.Errorf("on error: missing error message in %q", got)
		}

		term.Cmd("o\n")
		got = settle()
		// o's output exceeds GROWDATASIZE, so request the grown bytes from
		// the command window (tag 1).
		term.Send(Trequest, uint16(1), uint32(67), uint32(62))
		got = append(got, settle()...)
		if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "tab=2 noexpand") }) {
			t.Errorf("after failed reload: o gave %q, want tab=2 noexpand", got)
		}

		term.Shutdown()
		<-done
	})
}

// TestKeepReloadNoRescue checks that reloading norescue patterns via C removes
// a newly excluded modified file from the periodic running save.
func TestKeepReloadNoRescue(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "a", "alpha\n")
	if err := os.MkdirAll("Private", 0o777); err != nil {
		t.Fatal(err)
	}
	writeFile(t, "Private/secret", "top secret\n")
	a := cleanname(filepath.Join(dir, "a"))
	secret := cleanname(filepath.Join(dir, "Private", "secret"))

	var next HostConfig
	synctest.Test(t, func(t *testing.T) {
		k := &keepSession{t: t, base: base, done: make(chan struct{})}
		wake := make(chan struct{}, 1)
		l := link.New(func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		})
		go func() {
			defer close(k.done)
			k.status = Run(Config{
				Files:        []string{"a", "Private/secret"},
				SaveDir:      base,
				SaveIdle:     2 * time.Second,
				ReloadConfig: func() (HostConfig, error) { return next, nil },
			}, l.Host(), l.Host(), &k.stderr)
			l.Done()
		}()
		k.term = NewTerm(&termEnd{l: l, wake: wake}, &termEnd{l: l, wake: wake})
		k.settle()
		k.term.Send(Tversion, uint16(2))
		k.term.Send(Tstartcmdfile, uint64(CmdFile))
		k.settle()

		k.cmd("b a")
		k.cmd("$a/!\\n/")
		k.cmd("b Private/secret")
		k.cmd("$a/!\\n/")
		k.sleep(2 * time.Second)
		k.want("before reload", map[string]string{
			a:      "alpha\n!\n in 1",
			secret: "top secret\n!\n in 1",
		})

		// Add ~/Private to norescue and reload; the next periodic save
		// drops Private/secret.
		next = HostConfig{NoRescue: []string{"~/Private"}}
		k.cmd("C")
		k.sleep(2 * time.Second)
		k.want("after reloading norescue", map[string]string{
			a: "alpha\n!\n in 1",
		})
		var leftover []string
		filepath.WalkDir(filepath.Join(base, "running"), func(path string, _ os.DirEntry, _ error) error {
			if strings.Contains(path, "secret") {
				leftover = append(leftover, path)
			}
			return nil
		})
		if leftover != nil {
			t.Errorf("secret is still in running save: %q", leftover)
		}

		// Removing norescue and reloading puts Private/secret back in
		// the running save.
		next = HostConfig{}
		k.cmd("C")
		k.sleep(2 * time.Second)
		if got := k.running(); len(got) != 2 || got[secret] == "" {
			t.Errorf("after clearing norescue: running = %q, want both files", got)
		}

		k.end()
	})
}

// TestCheckdiskAfterWriteUndo checks that undoing past the last write leaves
// the buffer protected from automatic reload (which would otherwise overwrite
// the undone text with what is on disk).
func TestCheckdiskAfterWriteUndo(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	writeFile(t, "a.txt", "old\n")

	// Edit to "new\n", write to disk, undo back to "old\n", then run shell
	// commands that trigger checkdisk.  The buffer differs from disk
	// (both f.mod and fileisdirty are true), so checkdisk must not silently
	// reload over "old\n", and an external disk change must warn rather
	// than overwrite the buffer.
	in := strings.Join([]string{
		",c/new\\n/",
		"w",
		"u",
		"!true",
		"!printf 'external\\n' > a.txt",
		",p",
		"q",
		"q",
		"",
	}, "\n")
	var out, errb bytes.Buffer
	status := Run(Config{Line: true, Files: []string{"a.txt"}}, strings.NewReader(in), &out, &errb)
	if status != "0" && status != "" {
		t.Fatalf("status = %q, stderr = %q", status, errb.String())
	}
	if got, want := out.String(), "old\n"; got != want {
		t.Errorf("buffer after w, u, shell = %q, want %q (stderr=%q)", got, want, errb.String())
	}
	if !strings.Contains(errb.String(), "not reloading modified file") {
		t.Errorf("expected not reloading modified file warning, got stderr %q", errb.String())
	}
}

// TestKeepSymlinkRetargetNoRescue checks that retargeting a symbolic link into
// a norescue directory invalidates the cached exclusion decision for both
// automatic reload (Tcheckdisk), the o command, and periodic/exit rescue saves.
func TestKeepSymlinkRetargetNoRescue(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links requires elevated privileges on Windows")
	}
	dir, base := saveDir(t)
	if err := os.MkdirAll("Private", 0o777); err != nil {
		t.Fatal(err)
	}
	writeFile(t, "ordinary", "public\n")
	writeFile(t, "Private/a", "hidden\n")
	if err := os.Symlink("ordinary", "link"); err != nil {
		t.Fatal(err)
	}
	linkPath := cleanname(filepath.Join(dir, "link"))
	privatePat := cleanname(filepath.Join(dir, "Private"))

	synctest.Test(t, func(t *testing.T) {
		k := startKeepConfig(t, Config{
			Files:    []string{"link"},
			SaveDir:  base,
			SaveIdle: 2 * time.Second,
			NoRescue: []string{privatePat},
		})

		// Initially link -> ordinary: rescue is on and edits are saved.
		k.cmd("b link")
		k.cmd("a/X/")
		k.sleep(2 * time.Second)
		k.want("initial ordinary target", map[string]string{
			linkPath: "Xpublic\n in 1",
		})

		// Undo back to clean, retarget link -> Private/a, and run Tcheckdisk.
		k.cmd("u")
		if err := os.Remove("link"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("Private/a", "link"); err != nil {
			t.Fatal(err)
		}
		k.term.Send(Tcheckdisk)
		k.settle()

		// Edit the reloaded Private/a text; periodic save must not copy it
		// into running/.
		k.cmd("a/Y/")
		k.sleep(2 * time.Second)
		k.want("after retargeting into Private", nil)
		filepath.WalkDir(filepath.Join(base, "running"), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err == nil && strings.Contains(string(data), "hidden") {
				t.Errorf("excluded text leaked into %s: %q", path, data)
			}
			return nil
		})

		// Retarget back to ordinary and reload so rescue is active again, then
		// edit and retarget to Private/a BEFORE the periodic save fires
		// (without Tcheckdisk): keep() must re-evaluate norescue and omit it.
		k.cmd("u")
		if err := os.Remove("link"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("ordinary", "link"); err != nil {
			t.Fatal(err)
		}
		k.term.Send(Tcheckdisk)
		k.settle()
		k.cmd("a/Z/")
		if err := os.Remove("link"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("Private/a", "link"); err != nil {
			t.Fatal(err)
		}
		k.sleep(2 * time.Second)
		k.want("retarget without Tcheckdisk before keep", nil)

		k.end()
	})

	// Also check in line-editor mode that o reflects the retargeted symlink
	// after automatic reload (not only after C).
	if err := os.Remove("link"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("ordinary", "link"); err != nil {
		t.Fatal(err)
	}
	in := strings.Join([]string{
		"o",
		"!rm -f link && ln -s Private/a link",
		"o",
		"q",
		"",
	}, "\n")
	var out, errb bytes.Buffer
	status := Run(Config{Line: true, Files: []string{"link"}, NoRescue: []string{privatePat}}, strings.NewReader(in), &out, &errb)
	if status != "0" && status != "" {
		t.Fatalf("line mode status = %q, stderr = %q", status, errb.String())
	}
	lines := strings.Split(strings.TrimSpace(errb.String()), "\n")
	var optLines []string
	for _, line := range lines {
		if strings.HasPrefix(line, "tab=") {
			optLines = append(optLines, line)
		}
	}
	if len(optLines) != 2 {
		t.Fatalf("expected 2 option lines, got %q (stderr=%q)", optLines, errb.String())
	}
	if !strings.HasSuffix(optLines[0], " rescue") {
		t.Errorf("before retarget: o = %q, want trailing rescue", optLines[0])
	}
	if !strings.HasSuffix(optLines[1], " norescue") {
		t.Errorf("after retarget: o = %q, want trailing norescue", optLines[1])
	}
}

// TestCheckdiskAfterPartialWrite verifies that an addressed partial write of a
// clean file to its own name marks the buffer dirty so a subsequent shell
// command and checkdisk (even inside racyWindow) do not silently reload the
// truncated file and destroy the remaining lines.
func TestCheckdiskAfterPartialWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell syntax for $sammod")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	writeFile(t, "a", "one\ntwo\n")

	in := strings.Join([]string{
		"1w",
		"P",
		"!echo sammod=$sammod",
		",p",
		"q",
		"q",
		"",
	}, "\n")
	var out, errb bytes.Buffer
	status := Run(Config{Line: true, Files: []string{"a"}}, strings.NewReader(in), &out, &errb)
	if status != "0" && status != "" {
		t.Fatalf("status = %q, stderr = %q", status, errb.String())
	}
	wantOut := "sammod=1\none\ntwo\n"
	if out.String() != wantOut {
		t.Errorf("stdout = %q, want %q (stderr=%q)", out.String(), wantOut, errb.String())
	}
	if !strings.Contains(errb.String(), "'-. a\n") {
		t.Errorf("expected dirty menu line in stderr, got %q", errb.String())
	}
	if !strings.Contains(errb.String(), "?changed files") {
		t.Errorf("expected ?changed files on first q, got %q", errb.String())
	}
	if strings.Contains(errb.String(), "reloaded") {
		t.Errorf("partial write triggered unexpected reload: %q", errb.String())
	}
}
