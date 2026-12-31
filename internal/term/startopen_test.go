package term_test

import (
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/rescue"
	"github.com/ixtenu/gamgee/internal/term"
)

func winText(w term.Window) string {
	var b strings.Builder
	for _, ln := range w.Lines {
		b.WriteString(string(ln.Runes))
	}
	return b.String()
}

func sceneWindows(sc *term.Scene) (cmdWin *term.Window, fileWins []term.Window) {
	for i := range sc.Windows {
		w := sc.Windows[i]
		if w.Command {
			cp := w
			cmdWin = &cp
		} else {
			fileWins = append(fileWins, w)
		}
	}
	return cmdWin, fileWins
}

// TestStartOpen checks automatic opening and focusing of the first command-line
// file across multi-file order, nonexistent files, out-of-range line numbers,
// session restores with extra files, rescue saves, and tiny screens.
func TestStartOpen(t *testing.T) {
	t.Run("non_alphabetical_order", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.WriteFile("z.txt", []byte("zeta\n"), 0o666); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("a.txt", []byte("alpha\n"), 0o666); err != nil {
			t.Fatal(err)
		}

		h := startSessionTerm(t, image.Pt(50, 18), 1, core.Config{Files: []string{"z.txt", "a.txt"}})
		defer h.stop()

		cmdWin, fileWins := sceneWindows(h.term.Scene())
		if cmdWin == nil || cmdWin.Current {
			t.Fatalf("command window should exist and not be current; got %+v", cmdWin)
		}
		if len(fileWins) != 1 || !fileWins[0].Current {
			t.Fatalf("expected 1 focused file window, got %d (wins=%+v)", len(fileWins), fileWins)
		}
		if got := winText(fileWins[0]); !strings.Contains(got, "zeta") {
			t.Fatalf("opened file window text = %q, want z.txt (\"zeta\")", got)
		}
		if got := winText(*cmdWin); !strings.Contains(got, " +. z.txt") {
			t.Fatalf("command window text = %q, want \" +. z.txt\"", got)
		}

		// Verify a.txt remained unread in menu 3.
		h.term.Mouse(image.Pt(25, 10), keys.B3, 0, 10)
		h.settle()
		sc := h.term.Scene()
		if sc.Menu == nil {
			t.Fatal("expected button 3 menu")
		}
		var sawZ, sawA bool
		for _, it := range sc.Menu.Items {
			if it.Text == " +. z.txt" {
				sawZ = true
			}
			if it.Text == " -  a.txt" {
				sawA = true
			}
		}
		if !sawZ || !sawA {
			t.Errorf("menu items did not show open z.txt and unread a.txt: %+v", sc.Menu.Items)
		}
		h.term.Mouse(image.Pt(0, 0), keys.B3, 0, 20)
		h.term.Mouse(image.Pt(0, 0), 0, 0, 30)
		h.settle()

		// Typing goes directly into z.txt; C-k jumps to ~~sam~~ and back.
		h.term.Type("X")
		h.settle()
		_, fileWins = sceneWindows(h.term.Scene())
		if got := winText(fileWins[0]); !strings.Contains(got, "Xzeta") {
			t.Errorf("after typing X: file window = %q, want Xzeta", got)
		}
		ck, _ := keys.ParseKey("C-k")
		h.term.Key(ck)
		h.settle()
		cmdWin, fileWins = sceneWindows(h.term.Scene())
		if !cmdWin.Current || fileWins[0].Current {
			t.Errorf("after first C-k: cmd.Current=%v file.Current=%v, want true/false", cmdWin.Current, fileWins[0].Current)
		}
		h.term.Key(ck)
		h.settle()
		cmdWin, fileWins = sceneWindows(h.term.Scene())
		if cmdWin.Current || !fileWins[0].Current {
			t.Errorf("after second C-k: cmd.Current=%v file.Current=%v, want false/true", cmdWin.Current, fileWins[0].Current)
		}
		if msg := h.term.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
	})

	t.Run("nonexistent_first_file", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)

		h := startSessionTerm(t, image.Pt(70, 30), 1, core.Config{Files: []string{"newfile.txt"}})
		defer h.stop()

		cmdWin, fileWins := sceneWindows(h.term.Scene())
		if len(fileWins) != 1 || !fileWins[0].Current {
			t.Fatalf("expected 1 focused window for nonexistent file, got %d", len(fileWins))
		}
		if got := winText(*cmdWin); !strings.Contains(got, " +. newfile.txt") || !strings.Contains(got, "?can't open") {
			t.Errorf("command window = %q, want file line and ?can't open", got)
		}

		// Typing and C-s creates newfile.txt on disk immediately.
		h.term.Type("created\n")
		cs, _ := keys.ParseKey("C-s")
		h.term.Key(cs)
		h.settle()
		data, err := os.ReadFile("newfile.txt")
		if err != nil || string(data) != "created\n" {
			t.Errorf("newfile.txt = (%q, %v), want (%q, nil)", string(data), err, "created\n")
		}
		if msg := h.term.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
	})

	t.Run("out_of_range_line", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.WriteFile("f.txt", []byte("one\ntwo\n"), 0o666); err != nil {
			t.Fatal(err)
		}

		h := startSessionTerm(t, image.Pt(70, 30), 1, core.Config{Files: []string{"f.txt:999"}})
		defer h.stop()

		cmdWin, fileWins := sceneWindows(h.term.Scene())
		if len(fileWins) != 1 || !fileWins[0].Current {
			t.Fatalf("expected 1 focused file window, got %d", len(fileWins))
		}
		if got := winText(fileWins[0]); !strings.Contains(got, "one") {
			t.Errorf("file window = %q, want contents of f.txt", got)
		}
		if got := winText(*cmdWin); !strings.Contains(got, "?address range") {
			t.Errorf("command window = %q, want ?address range", got)
		}
		if msg := h.term.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
	})

	t.Run("session_with_extra_files_keeps_layout", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.WriteFile("a.txt", []byte("alpha\n"), 0o666); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("extra.txt", []byte("extra\n"), 0o666); err != nil {
			t.Fatal(err)
		}

		// Save a session with only ~~sam~~ open and focused.
		sessPath := filepath.Join(dir, "sess.toml")
		h1 := startSessionTerm(t, image.Pt(50, 18), 1, core.Config{})
		h1.cmd("S " + sessPath)
		h1.stop()

		// Restore with extra.txt on the command line: layout stays
		// intact (no file window auto-opened), and extra.txt sits unread
		// in menu 3.
		h2 := startSessionTerm(t, image.Pt(50, 18), 1, core.Config{
			Load:  sessPath,
			Files: []string{"extra.txt"},
		})
		defer h2.stop()

		cmdWin, fileWins := sceneWindows(h2.term.Scene())
		if cmdWin == nil || !cmdWin.Current {
			t.Fatalf("expected ~~sam~~ focused after -l, got %+v", cmdWin)
		}
		if len(fileWins) != 0 {
			t.Fatalf("expected 0 file windows after -l with empty layout, got %d", len(fileWins))
		}
		h2.term.Mouse(image.Pt(25, 10), keys.B3, 0, 10)
		h2.settle()
		sc := h2.term.Scene()
		found := false
		for _, it := range sc.Menu.Items {
			if it.Text == " -  extra.txt" {
				found = true
			}
		}
		if !found {
			t.Errorf("extra.txt not unread in menu 3: %+v", sc.Menu.Items)
		}
		if msg := h2.term.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
	})

	t.Run("bare_startup_with_rescue_saves", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		saveDir := filepath.Join(dir, "state")
		savedPath := filepath.Join(dir, "saved.txt")
		if err := os.WriteFile(savedPath, []byte("disk\n"), 0o666); err != nil {
			t.Fatal(err)
		}
		if _, err := rescue.Write(saveDir, time.Now(), 1234, []rescue.Buffer{
			{Name: savedPath, Text: []byte("rescued\n")},
		}); err != nil {
			t.Fatal(err)
		}

		h := startSessionTerm(t, image.Pt(70, 30), 1, core.Config{
			SaveDir: saveDir,
			Restore: true,
		})
		defer h.stop()

		cmdWin, fileWins := sceneWindows(h.term.Scene())
		if cmdWin == nil || !cmdWin.Current {
			t.Fatalf("bare startup with rescue save should focus ~~sam~~, got %+v", cmdWin)
		}
		if len(fileWins) != 0 {
			t.Fatalf("bare startup with rescue save opened %d file windows, want 0", len(fileWins))
		}
		if got := winText(*cmdWin); !strings.Contains(got, "saved.txt") {
			t.Errorf("command window = %q, want rescue notice mentioning saved.txt", got)
		}
		if msg := h.term.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
	})

	t.Run("startup_file_with_own_rescue_save", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		saveDir := filepath.Join(dir, "state")
		fPath := filepath.Join(dir, "f.txt")
		if err := os.WriteFile(fPath, []byte("disk\n"), 0o666); err != nil {
			t.Fatal(err)
		}
		if _, err := rescue.Write(saveDir, time.Now(), 1234, []rescue.Buffer{
			{Name: fPath, Text: []byte("rescued text\n")},
		}); err != nil {
			t.Fatal(err)
		}

		h := startSessionTerm(t, image.Pt(70, 30), 1, core.Config{
			Files:   []string{"f.txt"},
			SaveDir: saveDir,
			Restore: true,
		})
		defer h.stop()

		cmdWin, fileWins := sceneWindows(h.term.Scene())
		if len(fileWins) != 1 || !fileWins[0].Current {
			t.Fatalf("expected 1 focused file window for rescued f.txt, got %d", len(fileWins))
		}
		if got := winText(fileWins[0]); !strings.Contains(got, "rescued text") {
			t.Errorf("file window = %q, want rescued text", got)
		}
		if got := winText(*cmdWin); !strings.Contains(got, "f.txt") {
			t.Errorf("command window = %q, want rescue notice for f.txt", got)
		}
		if msg := h.term.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
	})

	t.Run("startup_file_with_other_rescue_save", func(t *testing.T) {
		dir := t.TempDir()
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		saveDir := filepath.Join(dir, "state")
		fPath := filepath.Join(dir, "f.txt")
		gPath := filepath.Join(dir, "g.txt")
		if err := os.WriteFile(fPath, []byte("fresh file\n"), 0o666); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(gPath, []byte("disk g\n"), 0o666); err != nil {
			t.Fatal(err)
		}
		if _, err := rescue.Write(saveDir, time.Now(), 1234, []rescue.Buffer{
			{Name: gPath, Text: []byte("rescued g\n")},
		}); err != nil {
			t.Fatal(err)
		}

		h := startSessionTerm(t, image.Pt(70, 30), 1, core.Config{
			Files:   []string{"f.txt"},
			SaveDir: saveDir,
			Restore: true,
		})
		defer h.stop()

		cmdWin, fileWins := sceneWindows(h.term.Scene())
		if len(fileWins) != 1 || !fileWins[0].Current {
			t.Fatalf("expected 1 focused file window for f.txt, got %d", len(fileWins))
		}
		if got := winText(fileWins[0]); !strings.Contains(got, "fresh file") {
			t.Errorf("file window = %q, want fresh file", got)
		}
		if got := winText(*cmdWin); !strings.Contains(got, "g.txt") || !strings.Contains(got, " +. f.txt") {
			t.Errorf("command window = %q, want rescue notice for g.txt and file line for f.txt", got)
		}
		if msg := h.term.CheckInvariants(); msg != "" {
			t.Fatal(msg)
		}
	})

	t.Run("tiny_screen_no_deadlock", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.WriteFile("f.txt", []byte("hi\n"), 0o666); err != nil {
			t.Fatal(err)
		}

		// Smaller than CellMetrics.MinWidth (12) so placerect returns ok=false.
		h := startSessionTerm(t, image.Pt(8, 5), 1, core.Config{Files: []string{"f.txt"}})
		defer h.stop()

		if h.term.Busy() {
			t.Fatal("terminal stayed locked when placerect could not open startup window")
		}
		cmdWin, fileWins := sceneWindows(h.term.Scene())
		if cmdWin == nil || !cmdWin.Current || len(fileWins) != 0 {
			t.Errorf("expected only focused ~~sam~~ on tiny screen; cmd=%+v files=%d", cmdWin, len(fileWins))
		}
	})
}
