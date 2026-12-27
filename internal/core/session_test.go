package core

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ixtenu/gamgee/internal/proto"
	"github.com/ixtenu/gamgee/internal/rescue"
	"github.com/ixtenu/gamgee/internal/session"
)

func runLine(t *testing.T, cfg Config, input string) (stdout, stderr, status string) {
	t.Helper()
	cfg.Line = true
	var out, errb bytes.Buffer
	status = Run(cfg, strings.NewReader(input), &out, &errb)
	return out.String(), errb.String(), status
}

func TestSessionLineSaveLoad(t *testing.T) {
	dir, _ := saveDir(t)
	sub := filepath.Join(dir, "work")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sub, "a.txt"), "alpha\nbeta\ngamma\n")
	writeFile(t, filepath.Join(sub, "b.txt"), "one\ntwo\n")
	writeFile(t, filepath.Join(sub, "unread.txt"), "not yet read\n")

	// Open files, edit a.txt, set explicit options, create a nameless
	// buffer, move dot/mark, set a search pattern, and save to default path.
	cmds := strings.Join([]string{
		"cd work",
		"B a.txt unread.txt b.txt",
		"b a.txt",
		"2",
		"k",
		"2a/ edited/",
		"o tab=4 expand norescue",
		"/beta/",
		"b ",
		"a/scratch text\\n/",
		"b a.txt",
		"S",
		"q",
		"q",
	}, "\n") + "\n"

	_, stderr, status := runLine(t, Config{}, cmds)
	if status != "0" {
		t.Fatalf("save status = %q, stderr = %q", status, stderr)
	}
	wantSessPath := "~/.local/state/gamgee/session.toml\n"
	if runtime.GOOS == "windows" {
		wantSessPath = "~/gamgee/session.toml\n"
	}
	if !strings.Contains(stderr, wantSessPath) {
		t.Errorf("stderr did not report saved session path: %q", stderr)
	}
	defPath, err := session.Path()
	if err != nil {
		t.Fatal(err)
	}
	sess, warnings, err := session.Read(defPath)
	if err != nil {
		t.Fatalf("Read(%q): %v", defPath, err)
	}
	if len(warnings) != 0 {
		t.Errorf("unexpected warnings: %v", warnings)
	}
	if sess.Cwd != cleanname(sub) {
		t.Errorf("Cwd = %q, want %q", sess.Cwd, cleanname(sub))
	}
	if sess.LastPattern != "beta" {
		t.Errorf("LastPattern = %q, want %q", sess.LastPattern, "beta")
	}
	if len(sess.Files) != 4 {
		t.Fatalf("len(Files) = %d, want 4: %+v", len(sess.Files), sess.Files)
	}
	if !sess.Files[3].Unread {
		t.Errorf("unread.txt Unread = false, want true: %+v", sess.Files[3])
	}

	// Start in a different directory with no files and run L with no args.
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	pwdCmd := "!pwd"
	if runtime.GOOS == "windows" {
		pwdCmd = "!cd"
	}
	loadCmds := strings.Join([]string{
		"L",
		pwdCmd,
		"n",
		"P",
		"o",
		",p",
		"=",
		"'=",
		"u",
		",p",
		"b ",
		",p",
		"q",
		"q",
	}, "\n") + "\n"

	stdout, stderr, status := runLine(t, Config{}, loadCmds)
	if status != "0" {
		t.Fatalf("load status = %q, stderr = %q", status, stderr)
	}
	if !strings.Contains(stdout, sub+"\n") {
		t.Errorf("pwd after L = %q, want %q", stdout, sub)
	}
	// First ,p prints the dirty saved text; u reverts to disk text; second
	// ,p prints original disk text; b <space> switches to nameless buffer.
	wantOut := strings.Join([]string{
		sub,
		"alpha",
		"beta",
		" editedgamma",
		"alpha",
		"beta",
		"gamma",
		"scratch text",
	}, "\n") + "\n"
	if stdout != wantOut {
		t.Errorf("stdout =\n%q\nwant:\n%q", stdout, wantOut)
	}
	// Check menu order, dirty flags, explicit options, and unread state.
	if !strings.Contains(stderr, "'-. a.txt\n") {
		t.Errorf("expected modified current a.txt in stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, " -  unread.txt\n") {
		t.Errorf("expected unread.txt in stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "tab=4 expand noindent notrim nofinalnl reload nocrlf norescue\n") {
		t.Errorf("expected explicit options restored in stderr:\n%s", stderr)
	}
}

func TestSessionDirtyDiskWarningOnWrite(t *testing.T) {
	dir, _ := saveDir(t)
	writeFile(t, "a.txt", "before\n")
	sessPath := filepath.Join(dir, "my session.toml")

	// Modify a.txt and save session to a path containing a space.
	_, stderr, status := runLine(t, Config{Files: []string{"a.txt"}}, "1c/edited\\n/\nS my\\ session.toml\nq\nq\n")
	if status != "0" {
		t.Fatalf("save failed: %q, stderr=%q", status, stderr)
	}

	// Change a.txt on disk behind the editor's back with a newer mtime.
	writeFile(t, "a.txt", "changed on disk\n")
	future := time.Now().Add(5 * time.Second)
	if err := os.Chtimes("a.txt", future, future); err != nil {
		t.Fatal(err)
	}

	// Load via -l and try w: first w must warn, second w writes it.
	_, stderr, status = runLine(t, Config{Load: sessPath}, "w\nq\nq\n")
	if status != "0" {
		t.Fatalf("load failed: %q, stderr=%q", status, stderr)
	}
	if !strings.Contains(stderr, "write might change good version") {
		t.Errorf("expected write-date warning, got stderr:\n%s", stderr)
	}
	if got := readFile(t, "a.txt"); got != "changed on disk\n" {
		t.Errorf("a.txt was overwritten despite warning: %q", got)
	}
}

func TestSessionRawAndCRLF(t *testing.T) {
	dir, _ := saveDir(t)
	writeFile(t, "raw.bin", "caf\xe9\x00\n")
	writeFile(t, "dos.txt", "one\r\ntwo\r\n")
	sessPath := filepath.Join(dir, "s.toml")

	_, stderr, status := runLine(t, Config{Files: []string{"raw.bin", "dos.txt"}},
		"b raw.bin\n$a/more/\nb dos.txt\n$a/three\\n/\nS s.toml\nq\nq\n")
	if status != "0" {
		t.Fatalf("save failed: %q, stderr=%q", status, stderr)
	}

	// Delete dos.txt on disk to check that FoundCRLF is also preserved when
	// disk backing is gone.
	if err := os.Remove("dos.txt"); err != nil {
		t.Fatal(err)
	}

	_, stderr, status = runLine(t, Config{Load: sessPath}, "b raw.bin\nw\nb dos.txt\nw\nq\n")
	if status != "0" {
		t.Fatalf("load failed: %q, stderr=%q", status, stderr)
	}
	if got := readFile(t, "raw.bin"); got != "caf\xe9\x00\nmore" {
		t.Errorf("raw.bin = %q, want %q", got, "caf\xe9\x00\nmore")
	}
	if got := readFile(t, "dos.txt"); got != "one\r\ntwo\r\nthree\r\n" {
		t.Errorf("dos.txt = %q, want CRLF preserved", got)
	}
}

func TestSessionLoadDirtyConfirmation(t *testing.T) {
	_, _ = saveDir(t)
	writeFile(t, "a.txt", "hello\n")
	writeFile(t, "b.txt", "world\n")

	// Create two clean sessions.
	runLine(t, Config{Files: []string{"a.txt"}}, "S s1.toml\nq\n")
	runLine(t, Config{Files: []string{"b.txt"}}, "S s2.toml\nq\n")

	// Dirty current file: first L s1 warns ?changed files; inspecting with
	// n and repeating L s1 succeeds.
	stdout, stderr, _ := runLine(t, Config{Files: []string{"b.txt"}},
		"1a/dirty/\nL s1.toml\nn\nL s1.toml\n,p\nq\n")
	if !strings.Contains(stderr, "?changed files\n") {
		t.Errorf("expected ?changed files, got stderr:\n%s", stderr)
	}
	if stdout != "hello\n" {
		t.Errorf("stdout = %q, want %q", stdout, "hello\n")
	}

	// Switching target path (L s1 -> L s2) warns again for s2; editing in
	// between also resets confirmation.
	stdout, stderr, _ = runLine(t, Config{Files: []string{"b.txt"}},
		"1a/dirty/\nL s1.toml\nL s2.toml\n1a/more/\nL s2.toml\nL s2.toml\n,p\nq\n")
	if got := strings.Count(stderr, "?changed files\n"); got != 3 {
		t.Errorf("?changed files count = %d, want 3; stderr:\n%s", got, stderr)
	}
	if stdout != "world\n" {
		t.Errorf("stdout = %q, want %q", stdout, "world\n")
	}
}

func TestSessionLoadErrorsKeepState(t *testing.T) {
	_, _ = saveDir(t)
	writeFile(t, "a.txt", "keep me\n")
	writeFile(t, "bad.toml", "version = 99\n")

	stdout, stderr, status := runLine(t, Config{Files: []string{"a.txt"}},
		"L missing.toml\nL bad.toml\n,p\nq\n")
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, stderr)
	}
	if !strings.Contains(stderr, "?can't open") || !strings.Contains(stderr, "unsupported session version 99") {
		t.Errorf("stderr = %q", stderr)
	}
	if stdout != "keep me\n" {
		t.Errorf("stdout = %q, want existing buffer untouched", stdout)
	}
}

func TestSessionMissingCwdAndMissingFileWarn(t *testing.T) {
	dir, _ := saveDir(t)
	sub := filepath.Join(dir, "gone")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sub, "vanish.txt"), "bye\n")
	writeFile(t, filepath.Join(dir, "stay.txt"), "still here\n")
	sessPath := filepath.Join(dir, "s.toml")

	runLine(t, Config{}, "cd gone\nB vanish.txt ../stay.txt\nb vanish.txt\nS ../s.toml\nq\n")
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, status := runLine(t, Config{Load: sessPath}, "b stay.txt\n,p\nq\n")
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, stderr)
	}
	if !strings.Contains(stderr, "?warning: chdir") {
		t.Errorf("expected chdir warning, got stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "?warning: can't open") {
		t.Errorf("expected missing-file warning, got stderr:\n%s", stderr)
	}
	if stdout != "still here\n" {
		t.Errorf("stdout = %q, want %q", stdout, "still here\n")
	}
}

func TestSessionStreamModeRejected(t *testing.T) {
	_, _ = saveDir(t)
	for _, cmd := range []string{"S", "L"} {
		var out, errb bytes.Buffer
		status := Run(Config{
			Stream:  true,
			Scripts: []ScriptSource{{Value: cmd}},
		}, strings.NewReader("hi\n"), &out, &errb)
		if status == "0" || !strings.Contains(errb.String(), "not allowed in stream mode") {
			t.Errorf("stream %s = status %q, stderr %q", cmd, status, errb.String())
		}
	}
}

func TestSessionLoadNestedRejected(t *testing.T) {
	dir, _ := saveDir(t)
	writeFile(t, "a.txt", "abcdef\n")
	sessPath := filepath.Join(dir, "s.toml")
	runLine(t, Config{Files: []string{"a.txt"}}, "S "+sessPath+"\nq\n")

	cases := []struct {
		name string
		cmds string
	}{
		{
			name: "brace group",
			cmds: ",{\nL " + sessPath + "\n0a/x/\na/y/\n}\nq\n",
		},
		{
			name: "x loop",
			cmds: ",x/./ L " + sessPath + "\nq\n",
		},
		{
			name: "X loop",
			cmds: "X L " + sessPath + "\nq\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, stderr, status := runLine(t, Config{Files: []string{"a.txt"}}, tc.cmds)
			if status != "0" {
				t.Fatalf("status = %q, stderr = %q", status, stderr)
			}
			if strings.Contains(stderr, "panic:") {
				t.Fatalf("unexpected panic: %q", stderr)
			}
			if !strings.Contains(stderr, "not allowed") {
				t.Errorf("expected error for nested L, got stderr %q", stderr)
			}
		})
	}
}

// protoSession drives a downloaded-mode host over in-memory pipes inside a
// synctest bubble, collecting the text inserted into the command window and
// tracking menu operations.
type protoSession struct {
	t       *testing.T
	inW     *io.PipeWriter
	outR    *io.PipeReader
	frames  chan *proto.Hframe
	done    chan string
	stderr  bytes.Buffer
	cmdtag  int
	cmdbuf  []rune
	names   map[int]string
	moved   map[int]bool
	newTags []int
}

func startProtoSession(t *testing.T, cfg Config) *protoSession {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ps := &protoSession{
		t:      t,
		inW:    inW,
		outR:   outR,
		frames: make(chan *proto.Hframe, 256),
		done:   make(chan string, 1),
		cmdtag: -1,
		names:  make(map[int]string),
		moved:  make(map[int]bool),
	}
	go func() {
		for {
			m, err := proto.ReadHframe(outR)
			if err != nil {
				close(ps.frames)
				return
			}
			ps.frames <- m
		}
	}()
	go func() {
		status := Run(cfg, inR, outW, &ps.stderr)
		outW.Close()
		inR.Close()
		ps.done <- status
	}()
	return ps
}

func (ps *protoSession) send(typ proto.Tmesg, args ...any) {
	b := make([]byte, 3)
	b[0] = byte(typ)
	for _, x := range args {
		switch x := x.(type) {
		case uint16:
			b = binary.LittleEndian.AppendUint16(b, x)
		case uint32:
			b = binary.LittleEndian.AppendUint32(b, x)
		case uint64:
			b = binary.LittleEndian.AppendUint64(b, x)
		case string:
			b = append(b, x...)
			b = append(b, 0)
		case []byte:
			b = append(b, x...)
		default:
			ps.t.Fatalf("unsupported arg type %T", x)
		}
	}
	binary.LittleEndian.PutUint16(b[1:], uint16(len(b)-3))
	_, _ = ps.inW.Write(b)
}

func (ps *protoSession) typeCmd(text string) {
	p0 := len(ps.cmdbuf)
	ps.cmdbuf = append(ps.cmdbuf, []rune(text)...)
	ps.send(proto.Ttype, uint16(ps.cmdtag), uint32(p0), text)
}

func (ps *protoSession) readUntilUnlock() {
	ps.t.Helper()
	for m := range ps.frames {
		switch m.Typ {
		case proto.Hack:
			ps.send(proto.Tack)
		case proto.Hnewname:
			tag := short(m.Data, 0)
			ps.names[tag] = ""
			ps.newTags = append(ps.newTags, tag)
		case proto.Hdelname:
			tag := short(m.Data, 0)
			delete(ps.names, tag)
			delete(ps.moved, tag)
		case proto.Hmovname:
			tag := short(m.Data, 0)
			ps.names[tag] = string(m.Data[2:])
			ps.moved[tag] = true
		case proto.Hbindname:
			if vlong(m.Data, 2) == CmdFile {
				ps.cmdtag = short(m.Data, 0)
			}
		case proto.Hgrowdata:
			tag := short(m.Data, 0)
			if tag == ps.cmdtag {
				p := long(m.Data, 2)
				r := []rune(string(m.Data[10:]))
				ps.cmdbuf = append(ps.cmdbuf[:p], append(r, ps.cmdbuf[p:]...)...)
			}
		case proto.Hgrow:
			tag := short(m.Data, 0)
			if tag == ps.cmdtag {
				p := long(m.Data, 2)
				n := long(m.Data, 6)
				holes := make([]rune, n)
				ps.cmdbuf = append(ps.cmdbuf[:p], append(holes, ps.cmdbuf[p:]...)...)
				// Request the grown command-window text.
				for off := 0; off < n; off += TBLOCKSIZE {
					cnt := min(n-off, TBLOCKSIZE)
					ps.send(proto.Trequest, uint16(tag), uint32(p+off), uint16(cnt))
				}
			}
		case proto.Hdata:
			tag := short(m.Data, 0)
			if tag == ps.cmdtag {
				p := long(m.Data, 2)
				r := []rune(string(m.Data[6:]))
				copy(ps.cmdbuf[p:], r)
			}
		case proto.Hunlock:
			return
		}
	}
	ps.t.Fatalf("host exited before Hunlock (stderr=%q)", ps.stderr.String())
}

func (ps *protoSession) finish() string {
	ps.send(proto.Texit)
	for range ps.frames {
	}
	ps.outR.Close()
	ps.inW.Close()
	return <-ps.done
}

func (ps *protoSession) findNamelessTag() int {
	ps.t.Helper()
	for tag, name := range ps.names {
		if tag != ps.cmdtag && name == "" {
			return tag
		}
	}
	ps.t.Fatalf("no nameless file found in %v", ps.names)
	return -1
}

// TestSessionLoadWarningsThenCloseDirtyNameless checks that L in terminal mode
// neither drops session-file warnings in s.merge nor corrupts s.cmdpt so that
// a subsequent Tclose on a dirty nameless window panics in bufinsert.
func TestSessionLoadWarningsThenCloseDirtyNameless(t *testing.T) {
	dir, _ := saveDir(t)
	sessPath := filepath.Join(dir, "warn.toml")
	writeFile(t, sessPath, strings.Join([]string{
		"version = 1",
		"future_key = true",
		"",
		"[[file]]",
		"dirty = true",
		`text = "scratch\n"`,
	}, "\n")+"\n")

	synctest.Test(t, func(t *testing.T) {
		ps := startProtoSession(t, Config{})
		ps.send(proto.Tversion, uint16(2))
		ps.send(proto.Tfeatures, uint32(proto.FeatureLayout))
		ps.send(proto.Tstartcmdfile, uint64(CmdFile))
		ps.readUntilUnlock()

		ps.typeCmd("L " + sessPath + "\n")
		ps.readUntilUnlock()

		tag := ps.findNamelessTag()
		if !ps.moved[tag] {
			t.Errorf("nameless file tag %d did not receive Hmovname", tag)
		}

		// Attempting to close the dirty nameless window emits ?changes
		// to "nameless file" at s.cmdpt; this panicked in bufinsert
		// when s.merge was cleared after logging warnings.
		ps.send(proto.Tclose, uint16(tag))
		ps.readUntilUnlock()

		if status := ps.finish(); status != "0" {
			t.Fatalf("host status = %q (stderr=%q), want 0", status, ps.stderr.String())
		}
		got := string(ps.cmdbuf)
		if !strings.Contains(got, `unknown key "future_key"`) {
			t.Errorf("command window lost session warning:\n%q", got)
		}
		if !strings.Contains(got, `?changes to "nameless file"`) {
			t.Errorf("command window missing dirty-close error:\n%q", got)
		}
	})
}

// TestSessionLoadWarningsAcrossDirtyThenClose checks that warnings emitted both
// before and after a dirty file during loadSession (which advances s.seq) are
// preserved in s.cmd and leave s.cmdpt valid.
func TestSessionLoadWarningsAcrossDirtyThenClose(t *testing.T) {
	dir, _ := saveDir(t)
	sessPath := filepath.Join(dir, "multiwarn.toml")
	gone1 := cleanname(filepath.Join(dir, "gone1.txt"))
	gone2 := cleanname(filepath.Join(dir, "gone2.txt"))
	writeFile(t, sessPath, strings.Join([]string{
		"version = 1",
		"",
		"[[file]]",
		`name = "` + gone1 + `"`,
		"",
		"[[file]]",
		"dirty = true",
		`text = "unsaved\n"`,
		"",
		"[[file]]",
		`name = "` + gone2 + `"`,
	}, "\n")+"\n")

	synctest.Test(t, func(t *testing.T) {
		ps := startProtoSession(t, Config{})
		ps.send(proto.Tversion, uint16(2))
		ps.send(proto.Tfeatures, uint32(proto.FeatureLayout))
		ps.send(proto.Tstartcmdfile, uint64(CmdFile))
		ps.readUntilUnlock()

		ps.typeCmd("L " + cleanname(sessPath) + "\n")
		ps.readUntilUnlock()

		tag := ps.findNamelessTag()
		ps.send(proto.Tclose, uint16(tag))
		ps.readUntilUnlock()

		if status := ps.finish(); status != "0" {
			t.Fatalf("host status = %q (stderr=%q), want 0", status, ps.stderr.String())
		}
		got := string(ps.cmdbuf)
		if !strings.Contains(got, "gone1.txt") || !strings.Contains(got, "gone2.txt") {
			t.Errorf("command window dropped a warning:\n%q", got)
		}
		if !strings.Contains(got, `?changes to "nameless file"`) {
			t.Errorf("command window missing dirty-close error:\n%q", got)
		}
	})
}

// TestSessionStartupWithRescueSave checks that starting with -l when an
// unclaimed rescue save exists preserves both the restore header and file lines
// in s.cmd (despite restorefile advancing s.seq while s.cmd already exists) and
// leaves s.cmdpt valid for a subsequent Tclose.
func TestSessionStartupWithRescueSave(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "a.txt", "clean\n")
	sessPath := filepath.Join(dir, "clean.toml")
	writeFile(t, sessPath, strings.Join([]string{
		"version = 1",
		"",
		"[[file]]",
		`name = "` + cleanname(filepath.Join(dir, "a.txt")) + `"`,
	}, "\n")+"\n")

	if _, err := rescue.Write(base, rescueTime(), rescuePid(), []rescue.Buffer{
		{Text: []byte("rescued scratch\n")},
	}); err != nil {
		t.Fatal(err)
	}

	synctest.Test(t, func(t *testing.T) {
		ps := startProtoSession(t, Config{
			Load:    sessPath,
			SaveDir: base,
			Restore: true,
		})
		ps.send(proto.Tversion, uint16(2))
		ps.send(proto.Tfeatures, uint32(proto.FeatureLayout))
		ps.send(proto.Tstartcmdfile, uint64(CmdFile))
		ps.readUntilUnlock()

		tag := ps.findNamelessTag()
		if !ps.moved[tag] {
			t.Errorf("rescued nameless file tag %d did not receive Hmovname", tag)
		}

		ps.send(proto.Tclose, uint16(tag))
		ps.readUntilUnlock()

		if status := ps.finish(); status != "0" {
			t.Fatalf("host status = %q (stderr=%q), want 0", status, ps.stderr.String())
		}
		got := string(ps.cmdbuf)
		if !strings.Contains(got, "changes not written when gamgee stopped") {
			t.Errorf("command window dropped restore header:\n%q", got)
		}
		if !strings.Contains(got, `?changes to "nameless file"`) {
			t.Errorf("command window missing dirty-close error:\n%q", got)
		}
	})
}

// TestEditLineRangeErrorPreservesCmdpt checks that `e file:line` when line is
// out of range (which advances s.seq before gotoline errors) does not discard
// the filename line from s.cmd.epsilon or corrupt s.cmdpt.
func TestEditLineRangeErrorPreservesCmdpt(t *testing.T) {
	_, _ = saveDir(t)
	writeFile(t, "a.txt", "only one line\n")

	synctest.Test(t, func(t *testing.T) {
		ps := startProtoSession(t, Config{Files: []string{"a.txt"}})
		ps.send(proto.Tversion, uint16(2))
		ps.send(proto.Tstartcmdfile, uint64(CmdFile))
		ps.readUntilUnlock()

		ps.typeCmd("e a.txt:999\n")
		ps.readUntilUnlock()

		// Make a.txt dirty via Ttype (without calling termcommand),
		// then try to close it with Tclose so hiccough logs at s.cmdpt.
		aTag := -1
		for tag, name := range ps.names {
			if name == "a.txt" {
				aTag = tag
			}
		}
		if aTag < 0 {
			t.Fatalf("a.txt not found in %v", ps.names)
		}
		ps.send(proto.Ttype, uint16(aTag), uint32(0), "x")
		ps.send(proto.Tclose, uint16(aTag))
		ps.readUntilUnlock()

		if status := ps.finish(); status != "0" {
			t.Fatalf("host status = %q (stderr=%q), want 0", status, ps.stderr.String())
		}
		got := string(ps.cmdbuf)
		if !strings.Contains(got, "a.txt\n") {
			t.Errorf("command window dropped filename line:\n%q", got)
		}
		if !strings.Contains(got, "?address range\n") {
			t.Errorf("command window missing ?address range:\n%q", got)
		}
		if !strings.Contains(got, `?changes to "a.txt"`) {
			t.Errorf("command window missing dirty-close error:\n%q", got)
		}
	})
}

// TestLoadSessionExtraFileLine verifies that `gamgee -l session file:line`
// jumps to line even when file is already in the session (loaded or unread),
// without changing the session's current file or rolling back restored dirty
// text if line is out of range.
func TestLoadSessionExtraFileLine(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeFile(t, "a.txt", "a1\na2\na3\na4\n")
	writeFile(t, "b.txt", "b1\nb2\nb3\nb4\n")
	writeFile(t, "c.txt", "c1\nc2\nc3\nc4\n")

	// Save a session with a.txt (current, loaded), b.txt (loaded dirty),
	// and c.txt (unread in menu).
	var out, errb bytes.Buffer
	status := Run(Config{Line: true, Files: []string{"a.txt", "b.txt", "c.txt"}},
		strings.NewReader("b b.txt\n1c/B1\\n/\nb a.txt\nS s.sess\nq\nq\n"), &out, &errb)
	if status != "0" {
		t.Fatalf("save session status=%q stderr=%q", status, errb.String())
	}

	// Reopen with -l s.sess and line jumps on already-present files (loaded
	// current, loaded dirty non-current, unread) plus an out-of-range jump.
	out.Reset()
	errb.Reset()
	script := "P\n=\np\nb b.txt\n=\np\nb c.txt\n=\np\nq\nq\n"
	status = Run(Config{
		Line:  true,
		Load:  "s.sess",
		Files: []string{"b.txt:3", "c.txt:4", "a.txt:2"},
	}, strings.NewReader(script), &out, &errb)
	if status != "0" {
		t.Fatalf("load session status=%q stderr=%q", status, errb.String())
	}
	// Focus must remain on a.txt (the session's current file), and each
	// file must have jumped to its requested line.
	if !strings.HasPrefix(errb.String(), " -. a.txt\n2; #3,#6\n") {
		t.Errorf("expected focus on a.txt at line 2; stderr:\n%s", errb.String())
	}
	if out.String() != "a2\nb3\nc4\n" {
		t.Errorf("stdout = %q, want %q (stderr:\n%s)", out.String(), "a2\nb3\nc4\n", errb.String())
	}

	// Out-of-range line jump on a session file must report ?address range
	// without discarding restored dirty text in b.txt.
	out.Reset()
	errb.Reset()
	status = Run(Config{
		Line:  true,
		Load:  "s.sess",
		Files: []string{"a.txt:999", "b.txt:1"},
	}, strings.NewReader("b b.txt\np\nq\nq\n"), &out, &errb)
	if status != "0" {
		t.Fatalf("out-of-range load status=%q stderr=%q", status, errb.String())
	}
	if !strings.Contains(errb.String(), "?address range") {
		t.Errorf("expected ?address range warning, stderr:\n%s", errb.String())
	}
	if out.String() != "B1\n" {
		t.Errorf("dirty text in b.txt lost after out-of-range jump: got %q, want %q", out.String(), "B1\n")
	}
}

// TestTidyGroupErrorSessionAndRescue verifies that a whole-file write with trim
// inside a failed brace group leaves the buffer dirty for session saving and
// rescue saving.
func TestTidyGroupErrorSessionAndRescue(t *testing.T) {
	dir, base := saveDir(t)
	writeFile(t, "f", "old  \n")

	var out, errb bytes.Buffer
	sessPath := filepath.Join(dir, "after.toml")
	status := Run(Config{Line: true, Files: []string{"f"}},
		strings.NewReader("o trim\n{\nw\n999p\n}\nS "+sessPath+"\nL "+sessPath+"\nL "+sessPath+"\n,p\nq\nq\n"),
		&out, &errb)
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, errb.String())
	}
	if out.String() != "old  \n" {
		t.Errorf("reloaded buffer = %q, want %q", out.String(), "old  \n")
	}
	if !strings.Contains(errb.String(), "?changed files") {
		t.Errorf("expected ?changed files on first L, stderr:\n%s", errb.String())
	}

	// Verify rescue eligibility as well: aborting after the failed group
	// must write a rescue save containing the pre-tidy buffer.
	writeFile(t, "f", "old  \n")
	stop := make(chan struct{})
	pr, pw := io.Pipe()
	er, ew := io.Pipe()
	done := make(chan string, 1)
	go func() {
		defer ew.Close()
		done <- Run(Config{
			Line:    true,
			Files:   []string{"f"},
			SaveDir: base,
			Stop:    stop,
		}, pr, io.Discard, ew)
	}()
	go func() {
		_, _ = io.WriteString(pw, "o trim\n{\nw\n999p\n}\nP\n")
	}()
	var seen bytes.Buffer
	buf := make([]byte, 256)
	for !strings.Contains(seen.String(), "'-. f\n") {
		n, err := er.Read(buf)
		if n > 0 {
			seen.Write(buf[:n])
		}
		if err != nil {
			t.Fatalf("stderr ended before dirty P line: %q (%v)", seen.String(), err)
		}
	}
	close(stop)
	pw.Close()
	_, _ = io.Copy(io.Discard, er)
	<-done

	saves := rescue.Pending(base)
	if len(saves) != 1 {
		t.Fatalf("rescue.Pending = %d saves, want 1", len(saves))
	}
	sv, err := rescue.Read(saves[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(sv.Files) != 1 {
		t.Fatalf("rescued files = %+v, want 1", sv.Files)
	}
	got, err := os.ReadFile(filepath.Join(saves[0], sv.Files[0].Text))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old  \n" {
		t.Fatalf("rescued text = %q, want %q", got, "old  \n")
	}
}

// TestLoadSessionClearsLastPattern verifies that loading a session saved
// without a search pattern clears any previous lastpat in the host.
func TestLoadSessionClearsLastPattern(t *testing.T) {
	dir, _ := saveDir(t)
	writeFile(t, "f", "old\n")
	initPath := filepath.Join(dir, "init.toml")
	secondPath := filepath.Join(dir, "second.toml")

	stdout, stderr, status := runLine(t, Config{Files: []string{"f"}},
		"S "+initPath+"\n/old/p\nL "+initPath+"\nS "+secondPath+"\n//p\nq\n")
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, stderr)
	}
	if stdout != "old" {
		t.Errorf("stdout = %q, want %q (//p should have failed)", stdout, "old")
	}
	if !strings.Contains(stderr, "?pattern") {
		t.Errorf("expected ?pattern after L, stderr:\n%s", stderr)
	}
	sess, _, err := session.Read(secondPath)
	if err != nil {
		t.Fatal(err)
	}
	if sess.LastPattern != "" {
		t.Errorf("second session LastPattern = %q, want empty", sess.LastPattern)
	}
}

// TestSessionUnreadInitLine verifies that saving and restoring a session
// preserves pending :line references on unread files.
func TestSessionUnreadInitLine(t *testing.T) {
	dir, _ := saveDir(t)
	writeFile(t, "f", "orig\n")
	writeFile(t, "g", "one\ntwo\n")
	writeFile(t, "h", "first\nsecond\n")
	snapPath := filepath.Join(dir, "snap.toml")

	stdout, stderr, status := runLine(t, Config{Files: []string{"f"}},
		"B g:2 h:0 f\nS "+snapPath+"\nL "+snapPath+"\nb g\n=\np\nb h\n=\nq\n")
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, stderr)
	}
	if stdout != "two\n" {
		t.Errorf("stdout = %q, want %q", stdout, "two\n")
	}
	if !strings.Contains(stderr, "2; #4,#8\n") {
		t.Errorf("missing line 2 selection for g in stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "1; #0\n") {
		t.Errorf("missing line 0 selection for h in stderr:\n%s", stderr)
	}
}

func TestSessionTrailingWhitespaceUsesDefaultPath(t *testing.T) {
	dir, stateDir := saveDir(t)
	t.Setenv("XDG_STATE_HOME", filepath.Dir(stateDir))
	writeFile(t, filepath.Join(dir, "f"), "hello\n")

	_, stderr, status := runLine(t, Config{Files: []string{"f"}}, "S   \t\nL   \n,p\nq\n")
	if status != "0" {
		t.Fatalf("status = %q, stderr = %q", status, stderr)
	}
	if strings.Contains(stderr, "?") {
		t.Errorf("S/L with trailing whitespace produced error:\n%s", stderr)
	}
}
