package core

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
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
	// (fileisdirty is true even though undo restored f.mod=false), so
	// checkdisk must not silently reload over "old\n", and an external disk
	// change must warn rather than overwrite the buffer.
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
