package core

// Saving as one goes.  The host runs over a link, as in the window, so that it
// can stop waiting for the terminal, with a scripted terminal in a synctest
// bubble, whose clock moves only when everything waits.

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/rescue"
)

// termEnd is the terminal's end of a link as a stream, for a ScriptTerm.
type termEnd struct {
	l    *link.Link
	wake chan struct{}
	buf  []byte
}

func (e *termEnd) Read(p []byte) (int, error) {
	for len(e.buf) == 0 {
		finished := e.l.Finished()
		e.buf = e.l.Recv()
		if len(e.buf) == 0 {
			if finished {
				return 0, io.EOF
			}
			<-e.wake
		}
	}
	n := copy(p, e.buf)
	e.buf = e.buf[n:]
	return n, nil
}

func (e *termEnd) Write(p []byte) (int, error) {
	e.l.Send(p)
	return len(p), nil
}

func (e *termEnd) Close() error {
	e.l.Close()
	return nil
}

// A keepSession is a host that saves as it goes, with a terminal.  It must be
// made inside a synctest bubble.
type keepSession struct {
	t      *testing.T
	term   *ScriptTerm
	base   string
	stderr bytes.Buffer
	status string
	done   chan struct{}
}

// The time a save is named after (rescueTime in sam_test.go), and so the
// directory that the session saves in as it goes.
const keepName = "20261202-143005-4711"

// startKeep starts a session on files that have been written in the working
// directory, and waits until it has started.
func startKeep(t *testing.T, base string, files ...string) *keepSession {
	t.Helper()
	return startKeepConfig(t, Config{Files: files, SaveDir: base, SaveIdle: 2 * time.Second})
}

func startKeepConfig(t *testing.T, cfg Config) *keepSession {
	t.Helper()
	k := &keepSession{t: t, base: cfg.SaveDir, done: make(chan struct{})}
	wake := make(chan struct{}, 1)
	l := link.New(func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	go func() {
		defer close(k.done)
		k.status = Run(cfg, l.Host(), l.Host(), &k.stderr)
		l.Done()
	}()
	k.term = NewTerm(&termEnd{l: l, wake: wake}, &termEnd{l: l, wake: wake})
	k.settle()
	k.term.Send(Tversion, uint16(2))
	k.term.Send(Tstartcmdfile, uint64(CmdFile))
	k.settle()
	return k
}

// settle waits until the host has nothing left to do, acknowledging what it
// asks to be acknowledged and agreeing to end when it asks to, as a terminal
// does.
func (k *keepSession) settle() {
	for {
		got := k.term.Wait()
		switch {
		case slices.Contains(got, "Hexit"):
			k.term.Send(Texit)
		case len(got) != 0 && got[len(got)-1] == "Hack":
			k.term.Send(Tack)
		default:
			return
		}
	}
}

// cmd runs a command typed in the command window.
func (k *keepSession) cmd(c string) {
	k.term.Cmd(c + "\n")
	k.settle()
}

// sleep lets d pass, and the host do what it does meanwhile.
func (k *keepSession) sleep(d time.Duration) {
	time.Sleep(d)
	k.settle()
}

// end ends the session as when the terminal goes away.
func (k *keepSession) end() {
	k.term.Shutdown()
	<-k.done
}

// running returns the texts of the save that the session keeps as it goes, by
// name, or nil if there is none.
func (k *keepSession) running() map[string]string {
	k.t.Helper()
	dir := filepath.Join(k.base, "running", keepName)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	s, err := rescue.Read(dir)
	if err != nil {
		k.t.Fatal(err)
	}
	m := make(map[string]string)
	for _, f := range s.Files {
		m[f.Name] = readFile(k.t, s.TextPath(f)) + " in " + strings.Split(f.Text, "/")[0]
	}
	return m
}

func sameTexts(a, b map[string]string) bool {
	if len(a) != len(b) || (a == nil) != (b == nil) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func (k *keepSession) want(when string, want map[string]string) {
	k.t.Helper()
	if got := k.running(); !sameTexts(got, want) {
		k.t.Errorf("%s: saved %q, want %q", when, got, want)
	}
}

// TestKeep checks that the host saves the files with unwritten changes once the
// terminal has been quiet for long enough, that it writes again only the texts
// that have changed, that a file written or set norescue leaves the save, and
// that at the end the save is moved to where the saves of sessions that have
// ended are.
func TestKeep(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "a", "alpha\nbeta\n")
	writeFile(t, "b", "one\n")
	writeFile(t, "c", "secret\n")
	a, b, c := filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "c")
	synctest.Test(t, func(t *testing.T) {
		k := startKeep(t, base, "a", "b", "c")

		k.sleep(time.Minute)
		k.want("with nothing changed", nil)

		k.cmd("b a")
		k.cmd("1d")
		k.sleep(time.Second)
		k.want("before the terminal has been quiet for long enough", nil)
		k.sleep(time.Second)
		k.want("once it has", map[string]string{a: "beta\n in 1"})

		k.cmd("b b")
		k.cmd("$a/two\\n/")
		k.sleep(2 * time.Second)
		k.want("with b changed", map[string]string{a: "beta\n in 1", b: "one\ntwo\n in 2"})

		k.cmd("b c")
		k.cmd(",d")
		k.cmd("a/sesame\\n/")
		k.sleep(2 * time.Second)
		k.want("with c changed", map[string]string{a: "beta\n in 1", b: "one\ntwo\n in 2", c: "sesame\n in 3"})
		k.cmd("o norescue")
		k.sleep(2 * time.Second)
		k.want("with c set norescue", map[string]string{a: "beta\n in 1", b: "one\ntwo\n in 2"})
		var leftover []string
		filepath.WalkDir(filepath.Join(base, "running"), func(path string, _ os.DirEntry, _ error) error {
			if strings.Contains(path, "sesame") || strings.HasSuffix(path, filepath.Join("files", c)) {
				leftover = append(leftover, path)
			}
			return nil
		})
		if leftover != nil {
			t.Errorf("c's text is still saved: %q", leftover)
		}

		k.cmd("b b")
		k.cmd("w")
		k.sleep(2 * time.Second)
		k.want("with b written", map[string]string{a: "beta\n in 1"})

		k.end()
		if want := "gamgee: unwritten changes saved in ~/.local/state/gamgee/saved/" + keepName + "\n" +
			"gamgee: unwritten changes to 1 file not saved (norescue)\n"; k.stderr.String() != want {
			t.Errorf("stderr = %q, want %q", k.stderr.String(), want)
		}
		k.want("at the end", nil)
	})
	checkSave(t, base, []string{a}, []string{"beta\n"})
}

// TestKeepUndo checks that undoing every change leaves nothing saved, and that
// a session that ends with no changes saves nothing.
func TestKeepUndo(t *testing.T) {
	_, base := saveDir(t)
	writeFile(t, "a", "alpha\nbeta\n")
	synctest.Test(t, func(t *testing.T) {
		k := startKeep(t, base, "a")
		k.cmd("b a")
		k.cmd("1d")
		k.sleep(2 * time.Second)
		if k.running() == nil {
			t.Errorf("nothing saved")
		}
		k.cmd("u")
		k.sleep(2 * time.Second)
		k.want("after undoing", nil)
		k.end()
		if k.stderr.Len() != 0 {
			t.Errorf("stderr = %q", k.stderr.String())
		}
	})
	if saved, err := os.ReadDir(filepath.Join(base, "saved")); err == nil && len(saved) != 0 {
		t.Errorf("saved holds %v", saved)
	}
}

// TestKeepQuit checks that what was saved as the session went is deleted when
// the user quits: with every file written, or with q twice, which throws the
// changes away.
func TestKeepQuit(t *testing.T) {
	for _, quit := range []string{"w", "q"} {
		t.Run(quit, func(t *testing.T) {
			_, base := saveDir(t)
			writeFile(t, "a", "alpha\nbeta\n")
			synctest.Test(t, func(t *testing.T) {
				k := startKeep(t, base, "a")
				k.cmd("b a")
				k.cmd("1d")
				k.sleep(2 * time.Second)
				if k.running() == nil {
					t.Errorf("nothing saved")
				}
				k.cmd(quit)
				k.cmd("q")
				<-k.done
				if k.status != "0" {
					t.Errorf("status = %q", k.status)
				}
				k.term.Shutdown()
			})
			for _, d := range []string{"running", "saved", "restored"} {
				if left, err := os.ReadDir(filepath.Join(base, d)); err == nil && len(left) != 0 {
					t.Errorf("%s holds %v", d, left)
				}
			}
		})
	}
}

// TestKeepBusy checks that a terminal that is never quiet for long enough still
// has the files saved, ten times the time later.
func TestKeepBusy(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "a", "alpha\nbeta\n")
	synctest.Test(t, func(t *testing.T) {
		k := startKeep(t, base, "a")
		k.cmd("b a")
		k.cmd("1d")
		start := time.Now()
		for k.running() == nil && time.Since(start) < time.Minute {
			k.term.Send(Tcheckdisk)
			k.sleep(time.Second)
		}
		if d := time.Since(start); d != 20*time.Second {
			t.Errorf("saved after %v, want 20s", d)
		}
		k.want("while busy", map[string]string{filepath.Join(dir, "a"): "beta\n in 1"})
		k.end()
	})
}

// TestKeepRestored checks that the files a session opens again from a save are
// saved as it goes, as other changes are.
func TestKeepRestored(t *testing.T) {
	dir, base := saveDir(t)
	a := filepath.Join(dir, "a")
	writeFile(t, "a", "alpha\nbeta\n")
	if _, err := rescue.Write(base, rescueTime().Add(-time.Hour), 1, []rescue.Buffer{{Name: a, Text: []byte("ALPHA\n")}}); err != nil {
		t.Fatal(err)
	}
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
			Run(Config{SaveDir: base, SaveIdle: 2 * time.Second, Restore: true}, l.Host(), l.Host(), &k.stderr)
			l.Done()
		}()
		k.term = NewTerm(&termEnd{l: l, wake: wake}, &termEnd{l: l, wake: wake})
		k.settle()
		k.term.Send(Tversion, uint16(2))
		k.term.Send(Tstartcmdfile, uint64(CmdFile))
		k.settle()
		k.sleep(2 * time.Second)
		k.want("after opening the save", map[string]string{a: "ALPHA\n in 1"})
		k.end()
	})
	restored, _ := os.ReadDir(filepath.Join(base, "restored"))
	if len(restored) != 1 {
		t.Errorf("restored holds %v, want the save opened", restored)
	}
	if got := slices.Collect(func(yield func(string) bool) {
		entries, _ := os.ReadDir(filepath.Join(base, "saved"))
		for _, e := range entries {
			yield(e.Name())
		}
	}); !slices.Equal(got, []string{keepName}) {
		t.Errorf("saved holds %q, want the session's save", got)
	}
}

// TestKeepRescueMaxSize checks that periodic saves skip files exceeding
// RescueMaxSize when opened, include them once o rescue is run, and drop
// previously-saved files if C lowers RescueMaxSize below their open size.
func TestKeepRescueMaxSize(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "small", "tiny\n")
	writeFile(t, "big", "0123456789abcdef\n")
	small, big := filepath.Join(dir, "small"), filepath.Join(dir, "big")

	limit := int64(10)
	reloadLimit := int64(2)
	synctest.Test(t, func(t *testing.T) {
		k := startKeepConfig(t, Config{
			Files:         []string{"small", "big"},
			SaveDir:       base,
			SaveIdle:      2 * time.Second,
			RescueMaxSize: &limit,
			ReloadConfig: func() (HostConfig, error) {
				v := reloadLimit
				return HostConfig{RescueMaxSize: &v}, nil
			},
		})

		k.cmd("b small")
		k.cmd("$a/more\\n/")
		k.cmd("b big")
		k.cmd("$a/edit\\n/")
		k.sleep(2 * time.Second)
		k.want("big skipped by RescueMaxSize", map[string]string{small: "tiny\nmore\n in 1"})

		// Explicit o rescue enables periodic saving for big.
		k.cmd("o rescue")
		k.sleep(2 * time.Second)
		k.want("big included after o rescue", map[string]string{
			small: "tiny\nmore\n in 1",
			big:   "0123456789abcdef\nedit\n in 2",
		})

		// Lowering RescueMaxSize via C drops small (opened at 5 bytes > 2)
		// while preserving big (explicit o rescue).
		k.cmd("C")
		k.sleep(2 * time.Second)
		k.want("small dropped after C lowered limit", map[string]string{
			big: "0123456789abcdef\nedit\n in 2",
		})

		k.end()
		if want := "gamgee: unwritten changes saved in ~/.local/state/gamgee/saved/" + keepName + "\n" +
			"gamgee: unwritten changes to 1 file not saved (norescue)\n"; k.stderr.String() != want {
			t.Errorf("stderr = %q, want %q", k.stderr.String(), want)
		}
	})
	checkSave(t, base, []string{big}, []string{"0123456789abcdef\nedit\n"})
}

type idleLineEvent struct {
	key  bool // simulated keystroke activity without submitting a line
	line string
	err  error
}

// syncIdleLineReader simulates an interactive IdleLineReader inside a synctest
// bubble, letting tests interleave keystrokes, commands, and clock advances.
type syncIdleLineReader struct {
	events   chan idleLineEvent
	waiting  chan struct{}
	idle     func(bool) time.Duration
	inRead   bool
	onReturn func()
}

func (r *syncIdleLineReader) SetIdle(fn func(bool) time.Duration) {
	r.idle = fn
}

func (r *syncIdleLineReader) ReadLine(history bool) (string, error) {
	r.inRead = true
	defer func() {
		r.inRead = false
		if r.onReturn != nil {
			r.onReturn()
		}
	}()
	timedOut := false
	for {
		var d time.Duration = -1
		if r.idle != nil {
			d = r.idle(timedOut)
		}
		timedOut = false
		select {
		case r.waiting <- struct{}{}:
		default:
		}
		if d < 0 {
			ev := <-r.events
			if ev.key {
				continue
			}
			return ev.line, ev.err
		}
		timer := time.NewTimer(d)
		select {
		case ev := <-r.events:
			timer.Stop()
			if ev.key {
				continue
			}
			return ev.line, ev.err
		case <-timer.C:
			timedOut = true
		}
	}
}

func runningTexts(t *testing.T, base string) map[string]string {
	t.Helper()
	dir := filepath.Join(base, "running", keepName)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	s, err := rescue.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := make(map[string]string)
	for _, f := range s.Files {
		m[f.Name] = readFile(t, s.TextPath(f))
	}
	return m
}

// TestKeepLineReader checks periodic saving in interactive line-editor mode:
// idle saves fire after SaveIdle, continuous keystrokes still save at
// keepMax*SaveIdle, clean quit discards the running save, ErrStopped finishes
// it into saved/, and save failures defer their warning until ReadLine returns.
func TestKeepLineReader(t *testing.T) {
	t.Run("idle_busy_and_stop", func(t *testing.T) {
		dir, base := saveDir(t)
		writeFile(t, "a", "alpha\nbeta\n")
		a := filepath.Join(dir, "a")
		synctest.Test(t, func(t *testing.T) {
			lr := &syncIdleLineReader{
				events:  make(chan idleLineEvent, 1),
				waiting: make(chan struct{}, 1),
			}
			var stderr bytes.Buffer
			done := make(chan string, 1)
			go func() {
				done <- Run(Config{
					Line:       true,
					LineReader: lr,
					Files:      []string{"a"},
					SaveDir:    base,
					SaveIdle:   2 * time.Second,
				}, strings.NewReader(""), io.Discard, &stderr)
			}()
			synctest.Wait()

			// Edit a: do not save at 1s, then save at 2s.
			lr.events <- idleLineEvent{line: "1d"}
			synctest.Wait()
			time.Sleep(time.Second)
			synctest.Wait()
			if got := runningTexts(t, base); got != nil {
				t.Fatalf("saved too early: %q", got)
			}
			time.Sleep(time.Second)
			synctest.Wait()
			if got := runningTexts(t, base); !sameTexts(got, map[string]string{a: "beta\n"}) {
				t.Fatalf("after 2s idle: %q", got)
			}

			// Edit again and keep pressing keys every second;
			// must still save at 20s.
			lr.events <- idleLineEvent{line: "$a/gamma\\n/"}
			synctest.Wait()
			start := time.Now()
			for time.Since(start) < 19*time.Second {
				time.Sleep(time.Second)
				synctest.Wait()
				lr.events <- idleLineEvent{key: true}
				synctest.Wait()
			}
			if got := runningTexts(t, base); !sameTexts(got, map[string]string{a: "beta\n"}) {
				t.Fatalf("before 20s busy cap: %q", got)
			}
			time.Sleep(time.Second)
			synctest.Wait()
			if got := runningTexts(t, base); !sameTexts(got, map[string]string{a: "beta\ngamma\n"}) {
				t.Fatalf("at 20s busy cap: %q", got)
			}

			// Stopping moves the running save into saved/.
			lr.events <- idleLineEvent{err: ErrStopped}
			status := <-done
			if status != "stop" {
				t.Errorf("status = %q, want \"stop\"", status)
			}
			if got := runningTexts(t, base); got != nil {
				t.Errorf("running save left behind: %q", got)
			}
		})
		checkSave(t, base, []string{a}, []string{"beta\ngamma\n"})
	})

	t.Run("clean_quit_discards", func(t *testing.T) {
		_, base := saveDir(t)
		writeFile(t, "a", "alpha\n")
		synctest.Test(t, func(t *testing.T) {
			lr := &syncIdleLineReader{
				events:  make(chan idleLineEvent, 1),
				waiting: make(chan struct{}, 1),
			}
			done := make(chan string, 1)
			go func() {
				done <- Run(Config{
					Line:       true,
					LineReader: lr,
					Files:      []string{"a"},
					SaveDir:    base,
					SaveIdle:   2 * time.Second,
				}, strings.NewReader(""), io.Discard, io.Discard)
			}()
			synctest.Wait()
			lr.events <- idleLineEvent{line: "$a/x\\n/"}
			synctest.Wait()
			time.Sleep(2 * time.Second)
			synctest.Wait()
			if runningTexts(t, base) == nil {
				t.Fatal("expected running save before quit")
			}
			lr.events <- idleLineEvent{line: "q"}
			synctest.Wait()
			lr.events <- idleLineEvent{line: "q"}
			if status := <-done; status != "0" {
				t.Errorf("status = %q, want \"0\"", status)
			}
		})
		for _, d := range []string{"running", "saved"} {
			if left, err := os.ReadDir(filepath.Join(base, d)); err == nil && len(left) != 0 {
				t.Errorf("%s holds %v", d, left)
			}
		}
	})

	t.Run("deferred_warning_on_failure", func(t *testing.T) {
		dir, _ := saveDir(t)
		writeFile(t, "a", "alpha\n")
		// Block running/ creation by placing a regular file at SaveDir.
		badBase := filepath.Join(dir, "not-a-dir")
		writeFile(t, badBase, "blocker")
		synctest.Test(t, func(t *testing.T) {
			lr := &syncIdleLineReader{
				events:  make(chan idleLineEvent, 1),
				waiting: make(chan struct{}, 1),
			}
			var stderr bytes.Buffer
			done := make(chan string, 1)
			go func() {
				done <- Run(Config{
					Line:       true,
					LineReader: lr,
					Files:      []string{"a"},
					SaveDir:    badBase,
					SaveIdle:   2 * time.Second,
				}, strings.NewReader(""), io.Discard, &stderr)
			}()
			synctest.Wait()
			lr.events <- idleLineEvent{line: "$a/x\\n/"}
			synctest.Wait()
			time.Sleep(2 * time.Second)
			synctest.Wait()
			// While ReadLine is active, no warning is written.
			if strings.Contains(stderr.String(), "saving unwritten changes") {
				t.Fatalf("warning printed while ReadLine was active: %q", stderr.String())
			}
			// Submitting a command returns from ReadLine and
			// flushes the deferred warning.
			lr.events <- idleLineEvent{line: "q"}
			synctest.Wait()
			if !strings.Contains(stderr.String(), "?warning: saving unwritten changes:") {
				t.Errorf("stderr = %q, want deferred warning after ReadLine", stderr.String())
			}
			lr.events <- idleLineEvent{line: "q"}
			<-done
		})
	})
}
