package core

import (
	"bytes"
	"flag"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/spf13/pflag"

	"github.com/ixtenu/gamgee/internal/testar"
)

// Script tests checking line-editor (-d) and terminal-protocol (-R) behavior.
//
// Each testdata/*/*.txtar archive describes a test case.
//
//  - The comment documents the point of the case.
//  - The args file, if present, specifies the command arguments.  If omitted,
//    the args are -d <list of inputs> or -R <list of inputs>, depending on
//    whether the proto file is present.
//  - The stdin file, if present, specifies the input to send to sam.
//  - The stdout file, if present, specifies the stdout expected from sam.  If
//    missing, no stdout is expected.
//  - The proto file, if present, contains a samterm wire protocol dump.  This
//    replaces stdin and stdout and changes the default args to use -R.  The
//    protocol sequence is replayed, sending T messages and expecting H
//    messages.
//  - The stderr file, if present, specifies the stderr expected from sam.  If
//    missing, no stderr is expected.
//  - Files named <base>.out specify the final content of the file named <base>
//    when sam finishes.
//  - Other files name input files to write before starting sam.
//
// The files are lightly encoded in the txtar format: ^@ for a NUL byte, ^M for
// a carriage return, ^x and two upper-case hexadecimal digits for a byte that
// is not part of a UTF-8 character, ^J to mark an end of a line actually ending
// in space or tab (to avoid losing them in editors), and ^D at the end of the
// last line if the output does not end in a newline.  See internal/testar for
// details.
//
// The -update flag regenerates the testdata with stdout, stderr, and output
// files matching the current behavior.
//
// The -oracle flag names another sam (for example -oracle '9 sam') to run each
// case against as well, checking it against the same expectations.  The cases
// in testdata/d and testdata/r were recorded from plan9port's C sam; the cases
// in testdata/g cover Gamgee's own features and are never run against an
// oracle.
//
// By convention, the -d tests are in testdata/d/*.txtar and the -R tests are in
// testdata/r/*.txtar.  Cases in testdata/g may be either kind.

var (
	oracle = flag.String("oracle", "", "also run each imported case against this sam `command`")
	update = flag.Bool("update", false, "regenerate golden files from the current behavior")
)

func TestStream(t *testing.T) {
	runScripts(t, "testdata/d/*.txtar", true)
}

func TestProto2(t *testing.T) {
	runScripts(t, "testdata/r/*.txtar", true)
}

// TestGamgee runs the cases for features that other sams do not have.
func TestGamgee(t *testing.T) {
	runScripts(t, "testdata/g/*.txtar", false)
}

// classicOptions lists the imported cases that assert behavior Gamgee changes
// by default, with the options that restore that behavior for them.  The
// options are given to Gamgee only, never to an oracle.
var classicOptions = map[string]string{
	// Asserts that w warns after the file is touched on disk.  With reload
	// on, the touch is noticed first and found to have changed nothing.
	"datechange": "noreload",
}

// replacedCases lists the imported cases that assert behavior Gamgee changes on
// purpose, with no option to restore it.  Each has a case of the same name in
// testdata/g that asserts what Gamgee does instead, and is run only against an
// oracle.
var replacedCases = map[string]bool{
	// sam drops NUL bytes and makes each other byte that is not part of a
	// UTF-8 character U+FFFD, or drops it if it ends the text.  Gamgee
	// keeps them, so that writing the text gives the bytes back.
	"mbread":      true,
	"nulfile":     true,
	"readpartial": true,
	// sam truncates graphical shell output at 25 lines / ~2 KiB; Gamgee
	// raises the limit to 200 lines / 32 KiB.
	"shelltrunc": true,
	// sam checks f.name rather than the target path when deciding whether
	// to print (new file) on w; Gamgee checks the target path being
	// written.
	"defaddrw": true,
	"quotew":   true,
	"write":    true,
	"writebig": true,
	// sam leaves a clean file marked clean after an addressed partial write
	// to its own name; Gamgee marks it modified so q, D, and reload do not
	// discard the unwritten lines.
	"writenew": true,
	// sam's copy() sets ndot's length from f.dot instead of s.addr, so ,t$
	// with an empty dot leaves dot empty; Gamgee sets dot to the newly
	// copied range.
	"bigcopyundo": true,
}

// unixOnlyCases lists golden cases that depend on POSIX shell utilities
// (cat, printf, touch, ln, seq, tr, rm, true, false), Unix strerror wording,
// or NTFS-illegal filenames (such as colons or tabs in filenames), and are
// therefore skipped on Windows.
var unixOnlyCases = map[string]bool{
	// testdata/d
	"bigpipe":    true,
	"cderr":      true,
	"datechange": true,
	"dupinode":   true,
	"editfail":   true,
	"menu2":      true,
	"menucmds":   true,
	"nofilearg":  true,
	"readcmd2":   true,
	"shell":      true,
	"shellerr":   true,
	"wcreate":    true,
	"writenew":   true,
	// testdata/r
	"shellwrite": true,
	// testdata/g
	"bfuzzy":         true,
	"checkdisk":      true,
	"cmdshell":       true,
	"crlfoption":     true,
	"crlfread":       true,
	"crlfreload":     true,
	"crlfreloadundo": true,
	"errorredo":      true,
	"lineref":        true,
	"opendir":        true,
	"rawcmd":         true,
	"rawreload":      true,
	"readpartial":    true,
	"reload":         true,
	"reloadbig":      true,
	"reloadconfig":   true,
	"reloaddirty":    true,
	"reloaddot":      true,
	"reloadgone":     true,
	"reloadinside":   true,
	"reloadmulti":    true,
	"reloadoff":      true,
	"reloadredo":     true,
	"reloadrename":   true,
	"reloadsame":     true,
	"reloadterm":     true,
	"reloadtouch":    true,
	"shellenv":       true,
	"shelltrunc":     true,
	"spacename":      true,
	"tilde":          true,
}

func runScripts(t *testing.T, glob string, imported bool) {
	files, err := filepath.Glob(glob)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Skipf("no %s cases", glob)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".txtar")
		run := runLocal
		if opts, ok := classicOptions[name]; ok && imported {
			run = func(t *testing.T, dir string, args []string, stdin io.Reader, stdout, stderr io.Writer) {
				args = slices.Concat(args[:1], []string{"-o", opts}, args[1:])
				runLocal(t, dir, args, stdin, stdout, stderr)
			}
		}
		t.Run(name, func(t *testing.T) {
			if runtime.GOOS == "windows" && unixOnlyCases[name] {
				t.Skip("case relies on POSIX shell commands, Unix errno text, or Unix filenames")
			}
			dir := t.TempDir()
			if real, err := filepath.EvalSymlinks(dir); err == nil {
				dir = real
			}
			if imported && replacedCases[name] {
				if _, err := os.Stat(filepath.Join("testdata/g", name+".txtar")); err != nil {
					t.Errorf("replaced case: %v", err)
				}
				if *oracle == "" {
					t.Skipf("replaced by testdata/g/%s.txtar", name)
				}
				t.Run("oracle", func(t *testing.T) {
					runScript(t, dir, file, runOld, false, nil)
				})
				return
			}
			raw := runScript(t, dir, file, run, *update, nil)
			if imported && *oracle != "" {
				t.Run("oracle", func(t *testing.T) {
					runScript(t, dir, file, runOld, false, raw)
				})
			}
			if t.Failed() {
				t.Logf("script: %s", file)
			}
		})
	}
}

func runScript(t *testing.T, dir, file string, run func(t *testing.T, dir string, args []string, stdin io.Reader, stdout, stderr io.Writer), update bool, raw []byte) []byte {
	ar := testar.Open(t, file)

	// Write and collect names of inputs.
	os.RemoveAll(dir)
	os.Mkdir(dir, 0777)
	t.Setenv("HOME", dir)       // for writing sam.save
	t.Setenv("PLAN9", "/plan9") // for writing into sam.save
	t.Setenv("USER", "tester")  // for consistent 'more in ...' file names
	args := []string{"-d"}
	for _, f := range ar.Files {
		if f.Name == "proto" {
			args[0] = "-R"
			continue
		}
		if f.Name == "args" || f.Name == "stdin" || f.Name == "stdout" || f.Name == "stderr" || strings.HasSuffix(f.Name, ".out") {
			continue
		}
		args = append(args, f.Name)
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f.Name)), 0777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f.Name), f.Data, 0666); err != nil {
			t.Fatal(err)
		}
	}

	// Override command-line if args file is present.
	if data := ar.ReadFile("args"); data != nil {
		args = strings.Fields(string(data))
	}

	if filepath.Base(file) == "shelltrunc.txtar" {
		orig := createShellErrFile
		createShellErrFile = func() (*os.File, error) {
			return os.OpenFile("gamgee-test.err", os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
		}
		defer func() { createShellErrFile = orig }()
	}

	// Run sam.
	output := make(map[string][]byte)
	switch args[0] {
	default:
		t.Fatalf("unknown mode %s (want -d or -R)", args[0])

	case "-d":
		var stdout, stderr bytes.Buffer
		run(t, dir, args, bytes.NewReader(ar.ReadFile("stdin")), &stdout, &stderr)
		if stdout.Len() > 0 {
			output["stdout"] = stdout.Bytes()
		}
		if stderr.Len() > 0 {
			output["stderr"] = stderr.Bytes()
		}

	case "-R":
		synctest.Test(t, func(t *testing.T) {
			inR, inW := io.Pipe()   // term -> host stdin
			outR, outW := io.Pipe() // host stdout -> term
			term := NewTerm(outR, inW)
			_, proto := ar.Find("proto")
			if proto == nil {
				t.Fatalf("missing proto file in txtar")
			}
			done := make(chan bool, 1)
			go func() {
				runProto(t, term, proto, update)
				outR.Close()
				inW.Close()
				done <- true
			}()
			var stderr bytes.Buffer
			run(t, dir, args, inR, outW, &stderr)
			outW.Close()
			inR.Close()
			if stderr.Len() > 0 {
				output["stderr"] = stderr.Bytes()
			}
			<-done
			if raw == nil {
				raw = term.Raw()
			}
			if !t.Failed() {
				have := term.Raw()
				if !bytes.Equal(have, raw) {
					t.Fatalf("raw protocol messages differ")
				}
			}
		})
	}

	// Read outputs: every regular file under dir that is new or changed.
	// Other sams leave lock files and sockets named .sam.* in $HOME; skip
	// those.
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(dir, path)
		name = filepath.ToSlash(name)
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".sam.") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if data == nil {
			data = []byte{}
		}
		if input := ar.ReadFile(name); input == nil || !bytes.Equal(data, input) {
			output[name+".out"] = data
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Update golden if -update is specified.
	if update {
		for _, f := range slices.Clone(ar.Files) {
			if f.Name == "stdout" || f.Name == "stderr" || strings.HasSuffix(f.Name, ".out") {
				ar.Delete(f.Name)
			}
		}
		if output["stdout"] != nil {
			ar.WriteFile("stdout", output["stdout"])
		}
		if output["stderr"] != nil {
			ar.WriteFile("stderr", output["stderr"])
			if !bytes.Equal(ar.ReadFile("stderr"), output["stderr"]) {
				panic("readwrite")
			}
		}
		for _, name := range slices.Sorted(maps.Keys(output)) {
			ar.WriteFile(name, output[name])
		}
		ar.Save(t)
	}

	// Check outputs against golden.
	for _, name := range slices.Sorted(maps.Keys(output)) {
		have := output[name]
		want := ar.ReadFile(name)
		if want == nil {
			t.Errorf("unexpected output %s; have:\n«%s»", name, testar.Encode(have))
			continue
		}
		if !bytes.Equal(have, want) {
			t.Errorf("incorrect output %s; have:\n«%s»\nwant:\n«%s»", name, testar.Encode(have), testar.Encode(want))
		}
	}
	for _, f := range ar.Files {
		if f.Name == "stdout" || f.Name == "stderr" || strings.HasSuffix(f.Name, ".out") {
			if output[f.Name] == nil {
				t.Errorf("missing output %s; want:\n«%s»", f.Name, testar.Encode(f.Data))
			}
		}
	}
	return raw
}

func runLocal(t *testing.T, dir string, args []string, stdin io.Reader, stdout, stderr io.Writer) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(wd); err != nil {
			t.Fatal(err)
		}
	}()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	Run(scriptConfig(t, args), stdin, stdout, stderr)
}

// scriptConfig turns a case's command line into a session configuration,
// accepting the flags the gamgee command does plus -R for a terminal session.
func scriptConfig(t *testing.T, args []string) Config {
	var cfg Config
	fs := pflag.NewFlagSet("gamgee", pflag.ContinueOnError)
	cfg.RegisterFlags(fs)
	proto := fs.BoolP("protocol", "R", false, "speak the terminal protocol")
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	if *proto == cfg.Line {
		t.Fatalf("args %q: want exactly one of -d and -R", args)
	}
	cfg.Files = fs.Args()
	return cfg
}

func runOld(t *testing.T, dir string, args []string, stdin io.Reader, stdout, stderr io.Writer) {
	old := runOldSam(t, dir, args)
	var wg sync.WaitGroup
	wg.Go(func() {
		io.Copy(old.stdin, stdin)
		old.stdin.Close()
	})
	wg.Go(func() {
		io.Copy(stdout, old.stdout)
		if c, ok := stdout.(io.Closer); ok {
			c.Close()
		}
	})
	wg.Wait()
	old.wait()
	io.Copy(stderr, old.stderr)
}

// An OldSam is a running instance of the oracle sam.
type OldSam struct {
	cmd    *exec.Cmd
	stdin  *os.File // pipe
	stdout *os.File // pipe
	stderr *bytes.Buffer
}

// runOldSam starts the oracle sam in the given directory with the given args.
// The caller must call old.wait and then can access old.stderr.
func runOldSam(t *testing.T, dir string, args []string) *OldSam {
	argv := append(strings.Fields(*oracle), args...)
	cmd := exec.Command(argv[0], argv[1:]...)
	// Keep the oracle's temporary files out of dir, where they would be
	// mistaken for output files.
	cmd.Env = append(os.Environ(), "TMPDIR="+t.TempDir(), "PWD="+dir)
	cmd.Dir = dir
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	stderr := new(bytes.Buffer)
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stdinR.Close()
	stdoutW.Close()
	return &OldSam{
		cmd:    cmd,
		stdin:  stdinW,
		stdout: stdoutR,
		stderr: stderr,
	}
}

func (o *OldSam) wait() error {
	o.stdin.Close()
	return o.cmd.Wait()
}

func runProto(t *testing.T, term *ScriptTerm, proto *testar.File, update bool) {
	if update {
		var out []string
		out = append(out, term.Wait()...)
		for line := range strings.Lines(string(proto.Data)) {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "H") {
				continue
			}
			runProtoLine(t, term, line)
			out = append(out, line)
			out = append(out, term.Wait()...)
		}
		proto.Data = []byte(strings.Join(out, "\n") + "\n")
		return
	}

	for line := range strings.Lines(string(proto.Data)) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "H") {
			if err := term.Expect(line); err != nil {
				t.Error(err)
				return
			}
		} else {
			runProtoLine(t, term, line)
		}
	}
	if extra := term.ExpectEOF(); len(extra) > 0 {
		t.Errorf("unexpected trailing host messages: %v", extra)
	}
}

func runProtoLine(t *testing.T, term *ScriptTerm, a string) {
	verb, rest, _ := strings.Cut(a, " ")
	f := strings.Fields(rest)
	num := func(i int) int {
		if i < len(f) {
			n, _ := strconv.Atoi(f[i])
			return n
		}
		return 0
	}
	n := -1
	short := func() uint16 {
		n++
		return uint16(num(n))
	}
	long := func() uint32 {
		n++
		return uint32(num(n))
	}

	switch verb {
	default:
		t.Fatalf("unknown proto verb %s", verb)

	case "cmd":
		term.Cmd(unescape(rest))
	case "crash":
		term.Send(0xFF) // protocol error
	case "shutdown":
		term.Shutdown()

	case "Tack":
		term.Send(Tack)
	case "Tclose":
		term.Send(Tclose, short())
	case "Tcheck":
		term.Send(Tcheck, short())
	case "Tcheckdisk":
		term.Send(Tcheckdisk)
	case "Tcut":
		term.Send(Tcut, short(), long(), long())
	case "Tdclick":
		term.Send(Tdclick, short(), long())
	case "Texit":
		term.Send(Texit)
	case "Texportsnarf":
		term.Send(Texportsnarf)
	case "Tfeatures":
		term.Send(Tfeatures, long())
	case "Timportsnarf":
		snarf := unescape(rest)
		term.Send(Timportsnarf, uint32(len(snarf)))
		if len(snarf) > 0 {
			term.WriteRaw([]byte(snarf))
		}
	case "Tlook":
		term.Send(Tlook, short(), long(), long())
	case "Tline":
		term.Send(Tline, short(), long(), short())
	case "Torigin":
		term.Send(Torigin, short(), long(), long())
	case "Tpaste":
		term.Send(Tpaste, short(), long())
	case "Tplumb":
		term.Send(Tplumb, short(), long(), long())
	case "Tmessage":
		term.Send(Tmessage, unescape(rest))
	case "Tcomplete":
		term.Send(Tcomplete, short(), long())
	case "Tcmd":
		cmd := unescape(rest)
		term.Send(Tcmd, uint32(len(cmd)))
		if len(cmd) > 0 {
			term.WriteRaw([]byte(cmd))
		}
	case "Tquit":
		term.Send(Tquit)
	case "Tundo":
		term.Send(Tundo, short(), short())
	case "Trequest":
		term.Send(Trequest, short(), long(), long())
	case "Tsearch":
		term.Send(Tsearch, uint16(0), uint32(0), uint32(0))
	case "Tsend":
		term.Send(Tsend, uint16(0), long(), long())
	case "Tsetsnarf":
		snarf := unescape(rest)
		term.Send(Tsetsnarf, uint16(len(snarf)))
		term.WriteRaw([]byte(snarf))
	case "Tsnarf":
		term.Send(Tsnarf, short(), long(), long())
	case "Tstartcmdfile":
		term.Send(Tstartcmdfile, uint64(CmdFile))
	case "Tstartfile":
		tag := short()
		term.Send(Tstartfile, tag, 0x2000+uint64(tag))
	case "Tstartnewfile":
		term.Send(Tstartnewfile, uint64(0x3000))
	case "Tstartsnarf":
		term.Send(Tstartsnarf)
	case "Ttype":
		term.Send(Ttype, short(), long(), unescape(strings.Join(f[2:], " ")))
	case "Tversion":
		term.Send(Tversion, short())
	case "Tview":
		term.Send(Tview, short(), long())
	case "Tworkfile":
		term.Send(Tworkfile, short(), long(), long())
	case "Twrite":
		term.Send(Twrite, short())
	}
}

func unescape(s string) string {
	r := strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\\`, `\`)
	return r.Replace(s)
}
