//go:build !nogui

package gui

import (
	"image"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gioui.org/font/gofont"
	"gioui.org/io/key"
	"gioui.org/unit"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/frontend"
)

func TestGUIInterruptBusyCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh commands")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	u := &ui{
		o:           Options{Core: core.Config{}},
		shaper:      NewShaper(false, gofont.Collection()),
		fontCatalog: func() *fontCatalog { return collectionFontCatalog(gofont.Collection()) },
		bridge:      frontend.New(nil),
		size:        image.Pt(900, 800),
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
	ready := filepath.Join(dir, "ready")
	u.term.Command("!sh -c 'touch ready; sleep 30'")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		u.serve()
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(ready); err != nil {
		t.Fatalf("shell command did not start: %v", err)
	}

	u.key(key.Event{Name: "C", Modifiers: key.ModCtrl, State: key.Press})
	settle()
	if !strings.Contains(cmdText(), "?interrupt") {
		t.Fatalf("GUI command window missing ?interrupt:\n%s", cmdText())
	}

	u.term.Command("!echo GUI_AFTER_INTR")
	settle()
	if !strings.Contains(cmdText(), "GUI_AFTER_INTR") {
		t.Fatalf("GUI command window missing post-interrupt output:\n%s", cmdText())
	}
}
