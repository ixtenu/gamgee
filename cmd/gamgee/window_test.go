//go:build linux && !nogui

package main

// The tests in this file run the program itself, window and all, under a
// headless Wayland compositor, weston, and for X11 under an X server on that
// compositor, Xwayland.  They drive the editor through the socket that -B sends
// to, send it signals, stand in for the window manager on X11 to press the
// close button, and proxy the Wayland socket to inject xdg_toplevel.close
// events or withhold wl_surface.frame callbacks (simulating a hidden window).
//
// They need weston, and Xwayland for X11, which shell.nix provides.  Without
// them, or with -short, they are skipped.

import (
	"bufio"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/desktop"
	"github.com/ixtenu/gamgee/internal/remote"
	"github.com/ixtenu/gamgee/internal/rescue"
	"github.com/ixtenu/gamgee/internal/session"
)

func init() {
	stopSharedCompositor = func() {
		if shared.c != nil {
			shared.c.stop()
		}
	}
}

// How long to wait for what should happen at once, and for an editor to end,
// which may take the host's thirty seconds to give up on saving.
const (
	waitShort = 20 * time.Second
	waitEnd   = 45 * time.Second
)

// A compositor is a headless weston.
type compositor struct {
	cmd    *exec.Cmd
	exited chan struct{}
	log    lockedBuffer
	dir    string // its XDG_RUNTIME_DIR
	socket string // the path of its socket, for WAYLAND_DISPLAY
}

// The compositor that most tests share, which the first to need it starts and
// TestMain stops.  It never lets its output sleep.
var shared struct {
	once sync.Once
	c    *compositor
	err  error
}

// waylandSocket returns the path of the shared compositor's socket, starting
// the compositor if need be.
func waylandSocket(t *testing.T) string {
	t.Helper()
	path := westonPath(t)
	shared.once.Do(func() { shared.c, shared.err = startCompositor(path) })
	if shared.err != nil {
		t.Fatal(shared.err)
	}
	return shared.c.socket
}

// westonPath returns where weston is installed.  It skips the test if it is
// not, or if only short tests are to be run.
func westonPath(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("runs the program under a compositor")
	}
	path, err := exec.LookPath("weston")
	if err != nil {
		t.Skip("weston is not installed; shell.nix has it")
	}
	return path
}

// startCompositor starts the headless weston at path with idle sleep disabled.
func startCompositor(path string) (*compositor, error) {
	dir, err := shortTempDir()
	if err != nil {
		return nil, err
	}
	c := &compositor{dir: dir, socket: filepath.Join(dir, "wl"), exited: make(chan struct{})}
	c.cmd = exec.Command(path, "--backend=headless", "--socket=wl", "--no-config", "--idle-time=0")
	c.cmd.Env = environ(map[string]string{"XDG_RUNTIME_DIR": dir, "HOME": dir})
	c.cmd.Stdout, c.cmd.Stderr = &c.log, &c.log
	c.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := c.cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	go func() {
		c.cmd.Wait()
		close(c.exited)
	}()
	deadline := time.Now().Add(waitShort)
	for {
		if conn, err := net.Dial("unix", c.socket); err == nil {
			conn.Close()
			return c, nil
		}
		select {
		case <-c.exited:
			os.RemoveAll(dir)
			return nil, fmt.Errorf("weston ended at once:\n%s", c.log.String())
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			c.stop()
			return nil, fmt.Errorf("weston did not start:\n%s", c.log.String())
		}
	}
}

func (c *compositor) stop() {
	stop(c.cmd, c.exited)
	os.RemoveAll(c.dir)
}

// stop ends a process that the tests started, and waits for it to exit.
func stop(cmd *exec.Cmd, exited <-chan struct{}) {
	cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		cmd.Process.Kill()
		<-exited
	}
}

// An xserver is an Xwayland.
type xserver struct {
	display int
	cmd     *exec.Cmd
	exited  chan struct{}
}

// startXwayland starts an X server on the compositor for the length of the
// test.
func startXwayland(t *testing.T, wayland string, extraArgs ...string) *xserver {
	t.Helper()
	path, err := exec.LookPath("Xwayland")
	if err != nil {
		t.Skip("Xwayland is not installed; shell.nix has it")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var log lockedBuffer
	args := append([]string{"-displayfd", "3", "-noreset"}, extraArgs...)
	cmd := exec.Command(path, args...)
	cmd.ExtraFiles = []*os.File{w}
	cmd.Env = environ(map[string]string{"WAYLAND_DISPLAY": wayland, "XDG_RUNTIME_DIR": testTempDir(t)})
	cmd.Stdout, cmd.Stderr = &log, &log
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	err = cmd.Start()
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	x := &xserver{cmd: cmd, exited: make(chan struct{})}
	go func() {
		cmd.Wait()
		close(x.exited)
	}()
	t.Cleanup(func() { stop(cmd, x.exited) })

	// It writes the number of its display once it takes connections.
	number := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(r).ReadString('\n')
		number <- strings.TrimSpace(line)
	}()
	select {
	case s := <-number:
		if n, err := strconv.Atoi(s); err == nil {
			x.display = n
			return x
		}
		t.Fatalf("Xwayland did not start:\n%s", log.String())
	case <-time.After(waitShort):
		t.Fatalf("Xwayland did not start in time:\n%s", log.String())
	}
	return nil
}

// The environment variables that the tests set for what they start; the test's
// own are left out.
var testVars = []string{
	"HOME", "PWD", "USER", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
	"WAYLAND_DISPLAY", "DISPLAY", remote.EnvSocket, remote.EnvShellToken, runMain,
}

// environ returns the test's environment without testVars, with vars added.
func environ(vars map[string]string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(testVars, name) {
			env = append(env, kv)
		}
	}
	for name, value := range vars {
		env = append(env, name+"="+value)
	}
	return env
}

// shortTempDir makes a directory in /tmp, whose name is short enough for a Unix
// socket's path, unlike the temporary directories of tests.
func shortTempDir() (string, error) {
	return os.MkdirTemp("/tmp", "gg")
}

// testTempDir is shortTempDir for the length of a test.
func testTempDir(t *testing.T) string {
	t.Helper()
	dir, err := shortTempDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// A lockedBuffer collects what a process writes, for reading at any time.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// onWayland and onX11 give the environment that puts a window on the compositor
// or on an X server.
func onWayland(socket string) map[string]string {
	return map[string]string{"WAYLAND_DISPLAY": socket}
}

func onX11(display int) map[string]string {
	return map[string]string{"DISPLAY": ":" + strconv.Itoa(display)}
}

// An editor is gamgee running with a window.
type editor struct {
	t       *testing.T
	home    string            // its home directory, and its working directory
	run     string            // its XDG_RUNTIME_DIR, which holds the socket -B sends to
	display map[string]string // what puts its window on the screen
	cmd     *exec.Cmd
	output  lockedBuffer  // its standard output and error
	exited  chan struct{} // closed when it has exited
	code    int           // its exit status, once it has exited
	syncs   int           // calls of sync so far
}

// startEditor runs gamgee with the given arguments in home, with a window that
// display puts on a screen.  The state directory, where unwritten changes are
// saved, is home/state/gamgee.
func startEditor(t *testing.T, home string, display map[string]string, args ...string) *editor {
	t.Helper()
	e := &editor{t: t, home: home, run: testTempDir(t), display: display, exited: make(chan struct{})}
	e.cmd = e.command(args...)
	e.cmd.Stdout, e.cmd.Stderr = &e.output, &e.output
	e.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := e.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		e.cmd.Wait()
		e.code = e.cmd.ProcessState.ExitCode()
		close(e.exited)
	}()
	t.Cleanup(func() {
		select {
		case <-e.exited:
		default:
			e.cmd.Process.Kill()
			<-e.exited
		}
		if t.Failed() {
			t.Logf("what gamgee %s wrote:\n%s", strings.Join(args, " "), e.output.String())
		}
	})
	return e
}

// command returns a command that runs gamgee with the given arguments, in the
// editor's environment.
func (e *editor) command(args ...string) *exec.Cmd {
	vars := map[string]string{
		"HOME":            e.home,
		"PWD":             e.home,
		"USER":            filepath.Base(e.run),
		"XDG_CONFIG_HOME": filepath.Join(e.home, "config"),
		"XDG_STATE_HOME":  filepath.Join(e.home, "state"),
		"XDG_RUNTIME_DIR": e.run,
		runMain:           "1",
	}
	maps.Copy(vars, e.display)
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = e.home
	cmd.Env = environ(vars)
	return cmd
}

// exitedNow reports whether the editor has exited.
func (e *editor) exitedNow() bool {
	select {
	case <-e.exited:
		return true
	default:
		return false
	}
}

// waitFor waits until cond holds, failing the test if it does not in time or if
// the editor exits first.
func (e *editor) waitFor(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(waitShort)
	for !cond() {
		if e.exitedNow() {
			e.t.Fatalf("gamgee exited with status %d while waiting for %s", e.code, what)
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("gave up waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// socket returns the path of the editor's socket, once it has one.
func (e *editor) socket() string {
	e.t.Helper()
	var path string
	e.waitFor("the editor's socket", func() bool {
		paths, _ := filepath.Glob(filepath.Join(e.run, "gamgee", "*.sock"))
		if len(paths) == 1 {
			path = paths[0]
		}
		return path != ""
	})
	return path
}

// send has the editor run sam commands, as if typed in its command window.
func (e *editor) send(cmds ...string) {
	e.t.Helper()
	sendSock(e.t, e.socket(), cmds...)
}

// sendSock sends sam commands to the editor listening on sock.
func sendSock(t *testing.T, sock string, cmds ...string) {
	t.Helper()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(waitShort))
	for _, c := range cmds {
		fmt.Fprintf(conn, "%s\n", c)
	}
	conn.(*net.UnixConn).CloseWrite()
	reply, err := io.ReadAll(conn)
	if want := fmt.Sprintf("ok %d\n", len(cmds)); err != nil || string(reply) != want {
		t.Fatalf("sending %q: %q, %v; want %q", cmds, reply, err, want)
	}
}

// waitIdle sends cmds (if any) and waits until the editor has finished running
// them and every prior command, processed the resulting host replies (such as
// auto-opening the current file), and unlocked the host.
func (e *editor) waitIdle(cmds ...string) {
	e.t.Helper()
	e.syncs++
	sentinel := filepath.Join(e.run, fmt.Sprintf("idle%d", e.syncs))
	conn, err := net.Dial("unix", e.socket())
	if err != nil {
		e.t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(waitShort))
	for _, c := range cmds {
		fmt.Fprintf(conn, "%s\n", c)
	}
	fmt.Fprintf(conn, "@wait %s\n", sentinel)
	conn.(*net.UnixConn).CloseWrite()
	r := bufio.NewReader(conn)
	line, err := r.ReadString('\n')
	if err != nil || line != "waiting\n" {
		if e.exitedNow() {
			e.t.Fatalf("gamgee exited with status %d while waiting for idle", e.code)
		}
		e.t.Fatalf("sync wait handshake: %q, %v; want %q", line, err, "waiting\n")
	}
	line, err = r.ReadString('\n')
	if err != nil {
		if e.exitedNow() {
			e.t.Fatalf("gamgee exited with status %d while waiting for idle", e.code)
		}
		e.t.Fatalf("waiting for editor to go idle: %v", err)
	}
	if !strings.Contains(line, "the editor did not open it") {
		e.t.Fatalf("unexpected idle reply: %q", line)
	}
}

// sync waits until the editor has run the commands sent before and the host
// has unlocked.  The first call also waits for the host to start, which it
// does on the first frame.
func (e *editor) sync() {
	e.t.Helper()
	e.syncs++
	mark := filepath.Join(e.run, fmt.Sprintf("sync%d", e.syncs))
	e.waitIdle("!touch " + mark)
	if _, err := os.Stat(mark); err != nil {
		e.t.Fatalf("sync marker %s not created: %v", mark, err)
	}
}

// waitOpen waits until the editor has the file name open, as when another
// gamgee has had it opened.
func (e *editor) waitOpen(name string) {
	e.t.Helper()
	e.syncs++
	mark := filepath.Join(e.run, fmt.Sprintf("open%d", e.syncs))
	e.waitFor(name+" to be open", func() bool {
		e.send(fmt.Sprintf("X/ %s$/ !touch %s", regexp.QuoteMeta(name), mark))
		e.sync()
		_, err := os.Stat(mark)
		return err == nil
	})
}

// wait waits for the editor to exit and returns its exit status.
func (e *editor) wait() int {
	e.t.Helper()
	select {
	case <-e.exited:
		return e.code
	case <-time.After(waitEnd):
		e.t.Fatalf("gamgee did not exit")
		return 0
	}
}

// x11Window waits for the editor's window on X11 and returns it, and a
// connection to the server for the caller to close.
func (e *editor) x11Window(display int) (*x11, uint32) {
	e.t.Helper()
	x, err := dialX11(display)
	if err != nil {
		e.t.Fatal(err)
	}
	var ws []uint32
	e.waitFor("the editor's window", func() bool {
		ws, err = x.closable()
		return err != nil || len(ws) > 0
	})
	if err != nil {
		x.Close()
		e.t.Fatal(err)
	}
	if len(ws) != 1 {
		x.Close()
		e.t.Fatalf("%d windows on display :%d, want 1", len(ws), display)
	}
	return x, ws[0]
}

// closeWindow does what a window manager does when the user presses the close
// button of the editor's window on X11.
func (e *editor) closeWindow(display int) {
	e.t.Helper()
	x, w := e.x11Window(display)
	defer x.Close()
	if err := x.deleteWindow(w); err != nil {
		e.t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// saves returns the saves of unwritten changes in home's state directory that
// have yet to be opened again, and those that have been.
func saves(t *testing.T, home string) (saved, restored []string) {
	t.Helper()
	base := filepath.Join(home, "state", "gamgee")
	saved, _ = filepath.Glob(filepath.Join(base, "saved", "*"))
	restored, _ = filepath.Glob(filepath.Join(base, "restored", "*"))
	return saved, restored
}

// running returns the saves that editors keep as they run, and that those that
// were killed left.
func running(t *testing.T, home string) []string {
	t.Helper()
	dirs, _ := filepath.Glob(filepath.Join(home, "state", "gamgee", "running", "*"))
	return dirs
}

// checkSave checks that the editor in home saved one file, name, and that what
// it saved was text.
func checkSave(t *testing.T, home, name, text string) {
	t.Helper()
	saved, _ := saves(t, home)
	if len(saved) != 1 {
		t.Fatalf("%d saves, want 1: %q", len(saved), saved)
	}
	s, err := rescue.Read(saved[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Files) != 1 || s.Files[0].Name != name {
		t.Fatalf("saved %+v, want only %s", s.Files, name)
	}
	if got := readFile(t, s.TextPath(s.Files[0])); got != text {
		t.Errorf("saved %q for %s, want %q", got, name, text)
	}
}

func checkNoSave(t *testing.T, e *editor) {
	t.Helper()
	if saved, restored := saves(t, e.home); len(saved)+len(restored)+len(running(t, e.home)) != 0 {
		t.Errorf("unexpected saves: %q", append(append(saved, restored...), running(t, e.home)...))
	}
	if strings.Contains(e.output.String(), "unwritten changes") {
		t.Errorf("gamgee spoke of unwritten changes:\n%s", e.output.String())
	}
}

// TestWindowRemote checks that gamgee -B opens a file at a line in the editor
// that is running, one with a space in its name, while another file has the
// window that commands apply to, and that q ends that editor.
func TestWindowRemote(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	home := t.TempDir()
	a := filepath.Join(home, "a.txt")
	writeFile(t, a, "one\ntwo\n")
	b := filepath.Join(home, "b file.txt")
	writeFile(t, b, "x\ny\nz\n")
	e := startEditor(t, home, onWayland(wl), "a.txt")
	e.send("B a.txt") // which opens a window on it
	e.sync()

	if out, err := e.command("-B", "b file.txt:2").CombinedOutput(); err != nil {
		t.Fatalf("gamgee -B 'b file.txt:2': %v\n%s", err, out)
	}
	e.send(`c/TWO\n/`, "w")
	e.waitFor("b file.txt to be written", func() bool { return readFile(t, b) == "x\nTWO\nz\n" })
	if got := readFile(t, a); got != "one\ntwo\n" {
		t.Errorf("a.txt holds %q, want %q", got, "one\ntwo\n")
	}

	// B with a :line suffix in the command window does the same.
	e.send(`B b\ file.txt:3`, `c/THREE\n/`, "w")
	e.waitFor("b file.txt line 3 to be written", func() bool { return readFile(t, b) == "x\nTWO\nTHREE\n" })

	// -B -q opens/selects the line without echoing the open commands into
	// the command window, and j jumps back to the previous file and dot.
	e.send("B a.txt", "2")
	e.sync()
	if out, err := e.command("-B", "-q", "b file.txt:1").CombinedOutput(); err != nil {
		t.Fatalf("gamgee -B -q 'b file.txt:1': %v\n%s", err, out)
	}
	e.send(`c/ONE\n/`, "w")
	e.waitFor("b file.txt line 1 to be written", func() bool { return readFile(t, b) == "ONE\nTWO\nTHREE\n" })

	e.send("j", `c/BACK\n/`, "w")
	e.waitFor("j to return to a.txt line 2", func() bool { return readFile(t, a) == "one\nBACK\n" })

	e.send("q")
	if code := e.wait(); code != 0 {
		t.Errorf("gamgee exited with status %d after q, want 0", code)
	}
	checkNoSave(t, e)
}

// A client is a gamgee that sends to an editor, run as another program runs its
// editor.
type client struct {
	t      *testing.T
	args   []string
	cmd    *exec.Cmd
	output lockedBuffer
	exited chan struct{}
	code   int
}

// start runs gamgee with the given arguments, in the editor's environment, for
// the length of the test.
func (e *editor) start(args ...string) *client {
	e.t.Helper()
	c := &client{t: e.t, args: args, exited: make(chan struct{})}
	c.cmd = e.command(args...)
	c.cmd.Stdout, c.cmd.Stderr = &c.output, &c.output
	c.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := c.cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	go func() {
		c.cmd.Wait()
		c.code = c.cmd.ProcessState.ExitCode()
		close(c.exited)
	}()
	e.t.Cleanup(func() {
		c.cmd.Process.Kill()
		<-c.exited
	})
	return c
}

// running fails the test if the client has exited.
func (c *client) running() {
	c.t.Helper()
	select {
	case <-c.exited:
		c.t.Fatalf("gamgee %q exited with status %d too soon:\n%s", c.args, c.code, c.output.String())
	default:
	}
}

// wait waits for the client to exit and returns its exit status and what it
// wrote.
func (c *client) wait() (int, string) {
	c.t.Helper()
	select {
	case <-c.exited:
		return c.code, c.output.String()
	case <-time.After(waitShort):
		c.t.Fatalf("gamgee %q did not exit", c.args)
		return 0, ""
	}
}

// TestWindowEdit checks gamgee -E, as a program that waits for its editor runs
// it: it opens the file in the editor that is running and returns only once the
// file has been closed there, though it was renamed in between; with two files,
// once both have been; and when the editor ends, at once, with 0 if it was told
// to quit and 1 if it was killed.
func TestWindowEdit(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "a.txt"), "one\n")
	msg := filepath.Join(home, "msg.txt")
	writeFile(t, msg, "# comment\n")
	for _, name := range []string{"b.txt", "c.txt", "d.txt"} {
		writeFile(t, filepath.Join(home, name), name+"\n")
	}
	e := startEditor(t, home, onWayland(wl), "a.txt")
	e.sync()

	c := e.start("-E", "msg.txt")
	e.waitOpen("msg.txt")
	e.send("B msg.txt", `0a/subject\n/`, "w")
	e.waitFor("msg.txt to be written", func() bool { return readFile(t, msg) == "subject\n# comment\n" })
	e.send("f renamed.txt", "w")
	e.sync()
	c.running()
	e.send("D renamed.txt")
	if code, out := c.wait(); code != 0 || out != "" {
		t.Errorf("gamgee -E exited with %d, %q once the file was closed; want 0 and nothing", code, out)
	}

	c = e.start("-E", "b.txt", "c.txt")
	e.waitOpen("c.txt") // opened after b.txt
	e.send("D b.txt")
	e.sync()
	c.running()
	e.send("D c.txt")
	if code, out := c.wait(); code != 0 || out != "" {
		t.Errorf("gamgee -E with two files exited with %d, %q once both were closed; want 0 and nothing", code, out)
	}

	c = e.start("-E", "d.txt")
	e.waitOpen("d.txt")
	c.running()
	e.send("q")
	if code, out := c.wait(); code != 0 || out != "" {
		t.Errorf("gamgee -E exited with %d, %q when the editor quit; want 0 and nothing", code, out)
	}
	if code := e.wait(); code != 0 {
		t.Errorf("gamgee exited with status %d after q, want 0", code)
	}
	checkNoSave(t, e)

	e = startEditor(t, home, onWayland(wl))
	e.sync()
	c = e.start("-E", "d.txt")
	e.waitOpen("d.txt")
	c.running()
	e.cmd.Process.Kill()
	if code, out := c.wait(); code != 1 || !strings.Contains(out, "ended before") {
		t.Errorf("gamgee -E exited with %d, %q when the editor was killed; want 1 and why", code, out)
	}
}

// TestWindowEditAlone checks that gamgee -E with no editor running is the
// editor, and opens the file at the line given.
func TestWindowEditAlone(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	home := t.TempDir()
	a := filepath.Join(home, "a.txt")
	writeFile(t, a, "x\ny\nz\n")
	e := startEditor(t, home, onWayland(wl), "-E", "a.txt:2")
	e.send(`c/TWO\n/`, "w")
	e.waitFor("a.txt to be written", func() bool { return readFile(t, a) == "x\nTWO\nz\n" })
	e.send("q")
	if code := e.wait(); code != 0 {
		t.Errorf("gamgee -E exited with status %d after q, want 0", code)
	}
	checkNoSave(t, e)
}

// TestWindowEditFromShell checks that gamgee -E invoked from one of the
// editor's own shell commands (as !git commit runs $EDITOR) starts a new
// editor window instead of deadlocking, including across nested shells and <
// commands, while -B still targets the running editor and a background process
// that outlives its shell command still opens in it.
func TestWindowEditFromShell(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	home := t.TempDir()
	a := filepath.Join(home, "a.txt")
	msg := filepath.Join(home, "msg.txt")
	b := filepath.Join(home, "b.txt")
	c := filepath.Join(home, "c.txt")
	d := filepath.Join(home, "d.txt")
	ins := filepath.Join(home, "ins.txt")
	bg := filepath.Join(home, "bg.txt")
	writeFile(t, a, "one\n")
	writeFile(t, msg, "x\ny\nz\n")
	writeFile(t, b, "b\n")
	writeFile(t, c, "c\n")
	writeFile(t, d, "d\n")
	writeFile(t, ins, "old\n")
	writeFile(t, bg, "bg\n")

	// A wrapper that runs this test binary as gamgee.
	gg := filepath.Join(home, "gg")
	exe := strings.ReplaceAll(os.Args[0], "'", `'\''`)
	writeFile(t, gg, "#!/bin/sh\nexec env "+runMain+"=1 '"+exe+"' \"$@\"\n")
	if err := os.Chmod(gg, 0o755); err != nil {
		t.Fatal(err)
	}

	e := startEditor(t, home, onWayland(wl), "a.txt")
	e.sync()
	sock1 := e.socket()

	waitNewSock := func(known ...string) string {
		t.Helper()
		var found string
		e.waitFor("a new editor socket", func() bool {
			paths, _ := filepath.Glob(filepath.Join(e.run, "gamgee", "*.sock"))
			for _, p := range paths {
				if !slices.Contains(known, p) {
					found = p
					return true
				}
			}
			return false
		})
		return found
	}
	waitGone := func(sock string) {
		t.Helper()
		e.waitFor("the child editor to exit", func() bool {
			_, err := os.Stat(sock)
			return os.IsNotExist(err)
		})
	}
	waitFile := func(path string) {
		t.Helper()
		e.waitFor(filepath.Base(path), func() bool {
			_, err := os.Stat(path)
			return err == nil
		})
	}

	// 1. ! running gamgee -E opens a second window and unblocks once that
	// window quits.
	done1 := filepath.Join(home, "done1")
	sendSock(t, sock1, "!./gg -E msg.txt:2 && touch "+done1)
	sock2 := waitNewSock(sock1)
	sendSock(t, sock2, `c/TWO\n/`, "w", "q")
	waitGone(sock2)
	waitFile(done1)
	if got := readFile(t, msg); got != "x\nTWO\nz\n" {
		t.Errorf("msg.txt holds %q, want %q", got, "x\nTWO\nz\n")
	}
	// The parent editor is free again and did not open msg.txt itself.
	bad := filepath.Join(home, "bad")
	sendSock(t, sock1, `X/msg\.txt/ !touch `+bad)
	e.sync()
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Errorf("the parent editor opened msg.txt")
	}

	// 2. Nested shells preserve ancestor tokens: a child editor's shell
	// command targeting the grandparent editor still detects the cycle.
	done2 := filepath.Join(home, "done2")
	done3 := filepath.Join(home, "done3")
	sendSock(t, sock1, "!./gg -E b.txt && touch "+done2)
	sock2 = waitNewSock(sock1)
	sendSock(t, sock2, fmt.Sprintf("!%s=%s ./gg -E c.txt && touch %s", remote.EnvSocket, sock1, done3))
	sock3 := waitNewSock(sock1, sock2)
	sendSock(t, sock3, `,c/C\n/`, "w", "q")
	waitGone(sock3)
	waitFile(done3)
	if got := readFile(t, c); got != "C\n" {
		t.Errorf("c.txt holds %q, want %q", got, "C\n")
	}
	sendSock(t, sock2, `,c/B\n/`, "w", "q")
	waitGone(sock2)
	waitFile(done2)
	if got := readFile(t, b); got != "B\n" {
		t.Errorf("b.txt holds %q, want %q", got, "B\n")
	}
	e.sync()

	// 3. < invoking gamgee -E feeds the edited text back to the parent
	// editor.
	sendSock(t, sock1, "B a.txt", "$<./gg -E ins.txt && cat ins.txt")
	sock2 = waitNewSock(sock1)
	sendSock(t, sock2, `,c/from-editor\n/`, "w", "q")
	waitGone(sock2)
	sendSock(t, sock1, "w")
	e.waitFor("a.txt to be written", func() bool { return readFile(t, a) == "one\nfrom-editor\n" })

	// 4. -B from a shell command still opens in the parent editor.
	doneB := filepath.Join(home, "doneB")
	sendSock(t, sock1, "!./gg -B d.txt && touch "+doneB)
	waitFile(doneB)
	e.waitOpen("d.txt")
	sendSock(t, sock1, "D d.txt")
	e.sync()

	// 5. A background process that outlives its shell command still holds
	// the old token, which no longer blocks opening in the parent editor.
	goFile := filepath.Join(home, "go")
	doneBG := filepath.Join(home, "doneBG")
	sendSock(t, sock1, fmt.Sprintf(`!sh -c '(while [ ! -f %s ] && [ -d %s ]; do sleep 0.05; done; ./gg -E bg.txt && touch %s) </dev/null >/dev/null 2>&1 &'`, goFile, home, doneBG))
	e.sync()
	writeFile(t, goFile, "")
	e.waitOpen("bg.txt")
	if paths, _ := filepath.Glob(filepath.Join(e.run, "gamgee", "*.sock")); !slices.Equal(paths, []string{sock1}) {
		t.Errorf("background -E sockets = %q, want only %q", paths, sock1)
	}
	if _, err := os.Stat(doneBG); !os.IsNotExist(err) {
		t.Errorf("background -E exited before bg.txt was closed")
	}
	sendSock(t, sock1, "D bg.txt")
	waitFile(doneBG)

	sendSock(t, sock1, "q")
	if code := e.wait(); code != 0 {
		t.Errorf("gamgee exited with status %d after q, want 0", code)
	}
	checkNoSave(t, e)
}

// TestWindowHidden checks that an editor whose window is hidden still does what
// other programs ask.  A hidden window gets no frames: Gio wakes the window's
// loop with other events, and the editor must serve the host and the socket
// from there.  Here the Wayland proxy stops forwarding wl_surface.frame
// requests, so the compositor sends no further frame callbacks.
func TestWindowHidden(t *testing.T) {
	t.Parallel()
	proxy := startWaylandProxy(t, waylandSocket(t))
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "a.txt"), "one\n")
	b := filepath.Join(home, "b.txt")
	writeFile(t, b, "x\ny\nz\n")
	e := startEditor(t, home, onWayland(proxy.socket), "a.txt")
	e.sync()
	proxy.pauseFrames()

	// Each of these wakes the loop on its own.  Gio may draw one frame for
	// the first, but the proxy withholds its wl_surface.frame callback so
	// Gio receives no further frames.
	if out, err := e.command("-B", "b.txt:2").CombinedOutput(); err != nil {
		t.Fatalf("gamgee -B b.txt:2: %v\n%s", err, out)
	}
	e.waitFor("a withheld frame callback", func() bool {
		return proxy.heldFrames() > 0
	})
	e.send(`c/TWO\n/`)
	e.send("w")
	e.waitFor("b.txt to be written", func() bool { return readFile(t, b) == "x\nTWO\nz\n" })

	e.send("q")
	if code := e.wait(); code != 0 {
		t.Errorf("gamgee exited with status %d after q, want 0", code)
	}
	checkNoSave(t, e)
}

// TestWindowSignals checks that the signals that end the editor from outside
// save the files with unwritten changes, and that the next editor started opens
// them again, changed, so that w puts the changes back.
func TestWindowSignals(t *testing.T) {
	wl := waylandSocket(t)
	signals := []struct {
		name string
		sig  syscall.Signal
	}{{"SIGHUP", syscall.SIGHUP}, {"SIGINT", syscall.SIGINT}, {"SIGTERM", syscall.SIGTERM}}
	for _, s := range signals {
		sig := s.sig
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			a := filepath.Join(home, "a.txt")
			writeFile(t, a, "one\n")
			e := startEditor(t, home, onWayland(wl), "a.txt")
			e.send(",x/one/c/ONE/")
			e.sync()
			e.cmd.Process.Signal(sig)
			if code := e.wait(); code != 1 {
				t.Errorf("gamgee exited with status %d on %v, want 1", code, sig)
			}
			out := e.output.String()
			if !strings.Contains(out, "gamgee: "+sig.String()+"\n") || !strings.Contains(out, "unwritten changes saved in") {
				t.Errorf("gamgee wrote %q; want the signal and where it saved the changes", out)
			}
			if got := readFile(t, a); got != "one\n" {
				t.Errorf("a.txt holds %q, want it untouched", got)
			}
			checkSave(t, home, a, "ONE\n")

			e = startEditor(t, home, onWayland(wl))
			e.send("B "+a, "w")
			e.waitFor("a.txt to be written", func() bool { return readFile(t, a) == "ONE\n" })
			e.send("q")
			if code := e.wait(); code != 0 {
				t.Errorf("gamgee exited with status %d after w and q, want 0", code)
			}
			if saved, restored := saves(t, home); len(saved) != 0 || len(restored) != 1 {
				t.Errorf("saves %q and opened %q, want none and one", saved, restored)
			}
		})
	}
}

// TestWindowBusyShutdown checks that forced shutdown—via SIGTERM or pressing
// the close button twice while the host is busy with a long non-shell
// operation (a slow regex search or a large multi-edit commit)—stops promptly
// instead of waiting out stopTimeout, performs a clean shutdown save of
// pre-command unwritten changes, and does not spuriously save clean files.
func TestWindowBusyShutdown(t *testing.T) {
	wl := waylandSocket(t)
	bigText := strings.Repeat(strings.Repeat("a", 60)+"\n", 25000) // ~1.5 MB, < 10 MiB rescue limit
	pat := strings.Repeat("(a|b)*", 14) + "z"

	t.Run("sigterm_during_search", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		big := filepath.Join(home, "big.txt")
		clean := filepath.Join(home, "clean.txt")
		writeFile(t, big, bigText)
		writeFile(t, clean, "untouched\n")

		e := startEditor(t, home, onWayland(wl), "big.txt", "clean.txt")
		e.send("$a/MARK\\n/")
		e.sync()

		started := filepath.Join(home, "started")
		finished := filepath.Join(home, "finished")
		e.send("{", "!touch "+started, "/"+pat+"/", "}", "!touch "+finished)
		e.waitFor("busy search to start", func() bool {
			_, err := os.Stat(started)
			return err == nil
		})
		time.Sleep(100 * time.Millisecond)

		start := time.Now()
		e.cmd.Process.Signal(syscall.SIGTERM)
		if code := e.wait(); code != 1 {
			t.Errorf("gamgee exited with status %d on SIGTERM, want 1", code)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("SIGTERM during slow search waited too long: %v", d)
		}
		if _, err := os.Stat(finished); err == nil {
			t.Errorf("search finished before SIGTERM arrived")
		}
		out := e.output.String()
		if strings.Contains(out, "gave up waiting") {
			t.Errorf("gamgee gave up waiting: %q", out)
		}
		if !strings.Contains(out, "unwritten changes saved in") {
			t.Errorf("gamgee output %q; want shutdown save message", out)
		}
		checkSave(t, home, big, bigText+"MARK\n")
	})

	t.Run("double_close_during_busy_edit", func(t *testing.T) {
		t.Parallel()
		p := startWaylandProxy(t, wl)
		home := t.TempDir()
		big := filepath.Join(home, "big.txt")
		clean := filepath.Join(home, "clean.txt")
		writeFile(t, big, bigText)
		writeFile(t, clean, "untouched\n")

		e := startEditor(t, home, onWayland(p.socket), "big.txt", "clean.txt")
		e.send("$a/MARK\\n/")
		e.sync()

		started := filepath.Join(home, "started")
		e.send("{", "!touch "+started, ",x/^/i/X/", "}")
		e.waitFor("busy edit to start", func() bool {
			_, err := os.Stat(started)
			return err == nil
		})
		time.Sleep(100 * time.Millisecond)

		start := time.Now()
		p.closeWindow(e)
		p.syncClient(e)
		p.closeWindow(e)
		if code := e.wait(); code != 1 {
			t.Errorf("gamgee exited with status %d on double close while busy, want 1", code)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("double close while busy waited too long: %v", d)
		}
		out := e.output.String()
		if strings.Contains(out, "gave up waiting") {
			t.Errorf("gamgee gave up waiting: %q", out)
		}
		if !strings.Contains(out, "unwritten changes saved in") {
			t.Errorf("gamgee output %q; want shutdown save message", out)
		}
		checkSave(t, home, big, bigText+"MARK\n")
	})
}

// TestWindowKill checks that an editor killed outright, with no chance to save,
// has saved the files with unwritten changes as it went, without the file that
// a norescue pattern names, and that the next editor started opens them again;
// and that an editor that is running keeps its save.
func TestWindowKill(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "config", "gamgee", "config.toml"), "norescue = [\"~/Private\"]\n")
	a := filepath.Join(home, "a.txt")
	writeFile(t, a, "one\n")
	secret := filepath.Join(home, "Private", "secret.txt")
	writeFile(t, secret, "one\n")
	e := startEditor(t, home, onWayland(wl), "a.txt", "Private/secret.txt")
	e.send("X/./,x/one/c/ONE/")
	e.sync()

	// The save as it goes, once the editor has been left alone long enough.
	var dir string
	e.waitFor("the changes to be saved", func() bool {
		dirs := running(t, home)
		if len(dirs) != 1 {
			return false
		}
		s, err := rescue.Read(dirs[0])
		if err != nil || len(s.Files) != 1 {
			return false
		}
		text, _ := os.ReadFile(s.TextPath(s.Files[0]))
		dir = dirs[0]
		return s.Files[0].Name == a && string(text) == "ONE\n"
	})
	other := startEditor(t, home, onWayland(wl))
	other.sync()
	if dirs := running(t, home); !slices.Equal(dirs, []string{dir}) {
		t.Errorf("with a second editor started, running holds %q, want %q", dirs, dir)
	}
	other.send("q")
	if code := other.wait(); code != 0 {
		t.Errorf("the second gamgee exited with status %d after q, want 0", code)
	}

	e.cmd.Process.Kill()
	e.wait()
	if got := readFile(t, a); got != "one\n" {
		t.Errorf("a.txt holds %q, want it untouched", got)
	}
	filepath.WalkDir(filepath.Join(home, "state"), func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.Contains(path, "secret") {
			t.Errorf("the secret was saved: %s", path)
		}
		return nil
	})

	e = startEditor(t, home, onWayland(wl))
	e.send("B "+a, "w")
	e.waitFor("a.txt to be written", func() bool { return readFile(t, a) == "ONE\n" })
	e.send("q")
	if code := e.wait(); code != 0 {
		t.Errorf("gamgee exited with status %d after w and q, want 0", code)
	}
	saved, restored := saves(t, home)
	if len(saved)+len(running(t, home)) != 0 || len(restored) != 1 || filepath.Base(restored[0]) != filepath.Base(dir) {
		t.Errorf("saves %q, running %q and opened %q, want only %s opened", saved, running(t, home), restored, filepath.Base(dir))
	}
}

// TestWindowNoRescue checks an editor started as gpgedit might start it, to
// edit a secret: with -o norescue a signal ends it without saving the file, and
// it leaves alone what another editor saved.
func TestWindowNoRescue(t *testing.T) {
	wl := waylandSocket(t)
	home := t.TempDir()
	other := filepath.Join(home, "other.txt")
	if _, err := rescue.Write(filepath.Join(home, "state", "gamgee"), time.Now(), 1, []rescue.Buffer{
		{Name: other, Text: []byte("other\n")},
	}); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(home, "secret.txt")
	writeFile(t, secret, "one\n")

	e := startEditor(t, home, onWayland(wl), "-o", "norescue", "secret.txt")
	e.send(",x/one/c/ONE/")
	e.sync()
	e.cmd.Process.Signal(syscall.SIGTERM)
	if code := e.wait(); code != 1 {
		t.Errorf("gamgee exited with status %d on SIGTERM, want 1", code)
	}
	out := e.output.String()
	if !strings.Contains(out, "gamgee: unwritten changes to 1 file not saved (norescue)\n") ||
		strings.Contains(out, "saved in") || strings.Contains(out, "secret") {
		t.Errorf("gamgee wrote %q; want that one file was not saved, unnamed", out)
	}
	if got := readFile(t, secret); got != "one\n" {
		t.Errorf("secret.txt holds %q, want it untouched", got)
	}
	saved, restored := saves(t, home)
	if len(saved) != 1 || len(restored) != 0 {
		t.Fatalf("saves %q and opened %q, want only the other editor's, not opened", saved, restored)
	}
	if s, err := rescue.Read(saved[0]); err != nil || len(s.Files) != 1 || s.Files[0].Name != other {
		t.Errorf("the save holds %+v (%v), want only other.txt", s, err)
	}
}

// TestWindowNoRescuePattern checks that a file that a norescue pattern in the
// configuration file names is not saved when a signal ends the editor, though
// the other files are, whether it was named at the start or opened later; that
// this holds when there is a mistake elsewhere in the file; and that nothing is
// saved when the patterns cannot be read.
func TestWindowNoRescuePattern(t *testing.T) {
	wl := waylandSocket(t)
	for _, c := range []struct {
		name, config string
		saved        bool // whether a.txt is saved
		unsaved      string
	}{
		{"good", "norescue = [\"~/Private\"]\n", true, "2 files"},
		{"mistake elsewhere", "norescue = [\"~/Private\"]\n[colors]\nforeground = \"octarine\"\n", true, "2 files"},
		{"cannot be parsed", "norescue = [\"~/Private\"\n", false, "3 files"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeFile(t, filepath.Join(home, "config", "gamgee", "config.toml"), c.config)
			for _, name := range []string{"a.txt", "Private/b.txt", "Private/c.txt"} {
				writeFile(t, filepath.Join(home, name), "one\n")
			}

			e := startEditor(t, home, onWayland(wl), "a.txt", "Private/b.txt")
			e.send("B Private/c.txt", "X/./,x/one/c/ONE/")
			e.sync()
			e.cmd.Process.Signal(syscall.SIGTERM)
			if code := e.wait(); code != 1 {
				t.Errorf("gamgee exited with status %d on SIGTERM, want 1", code)
			}
			out := e.output.String()
			if strings.Contains(out, "unwritten changes saved in") != c.saved ||
				!strings.Contains(out, "gamgee: unwritten changes to "+c.unsaved+" not saved (norescue)\n") {
				t.Errorf("gamgee wrote %q; want a save %v, and %s not saved", out, c.saved, c.unsaved)
			}
			if c.saved {
				checkSave(t, home, filepath.Join(home, "a.txt"), "ONE\n")
			} else if saved, restored := saves(t, home); len(saved)+len(restored) != 0 {
				t.Errorf("saves %q and opened %q, want none", saved, restored)
			}
		})
	}
}

// TestWindowCloseX11 checks the close button on X11: with nothing changed it
// ends the editor; with a file changed the first press only warns, as q does,
// and a second saves the changes and ends it.
func TestWindowCloseX11(t *testing.T) {
	wl := waylandSocket(t)
	testWindowClose(t, func(t *testing.T) (map[string]string, func(*editor), func(*editor)) {
		display := startXwayland(t, wl).display
		return onX11(display), func(e *editor) { e.closeWindow(display) }, nil
	})
}

// TestWindowCloseWayland checks compositor close requests (xdg_toplevel.close)
// on Wayland via the Wayland proxy: with nothing changed it ends the editor;
// with a file changed the first request only warns, as q does, and a second
// saves the changes and ends it.
func TestWindowCloseWayland(t *testing.T) {
	wl := waylandSocket(t)
	testWindowClose(t, func(t *testing.T) (map[string]string, func(*editor), func(*editor)) {
		p := startWaylandProxy(t, wl)
		return onWayland(p.socket), p.closeWindow, p.syncClient
	})
}

func testWindowClose(t *testing.T, newTarget func(t *testing.T) (display map[string]string, closeWin, syncWin func(*editor))) {
	t.Run("unchanged", func(t *testing.T) {
		t.Parallel()
		display, closeWin, _ := newTarget(t)
		home := t.TempDir()
		writeFile(t, filepath.Join(home, "a.txt"), "one\n")
		e := startEditor(t, home, display, "a.txt")
		e.sync()
		closeWin(e)
		if code := e.wait(); code != 0 {
			t.Errorf("gamgee exited with status %d, want 0", code)
		}
		checkNoSave(t, e)
	})

	t.Run("changed", func(t *testing.T) {
		t.Parallel()
		display, closeWin, syncWin := newTarget(t)
		home := t.TempDir()
		a := filepath.Join(home, "a.txt")
		writeFile(t, a, "one\n")
		e := startEditor(t, home, display, "a.txt")
		e.send(",x/one/c/ONE/")
		e.sync()
		closeWin(e)
		if syncWin != nil {
			syncWin(e)
		}
		// The request to close almost always reaches the host before
		// this, but either order is right: a command that changes no
		// file does not undo the warning, as with q.
		e.sync()
		if e.exitedNow() {
			t.Fatalf("gamgee exited with status %d on the first close", e.code)
		}
		closeWin(e)
		if code := e.wait(); code != 1 {
			t.Errorf("gamgee exited with status %d on the second close, want 1", code)
		}
		if got := readFile(t, a); got != "one\n" {
			t.Errorf("a.txt holds %q, want it untouched", got)
		}
		checkSave(t, home, a, "ONE\n")
	})

	t.Run("edit", func(t *testing.T) {
		t.Parallel()
		display, closeWin, syncWin := newTarget(t)
		home := t.TempDir()
		msg := filepath.Join(home, "msg.txt")
		writeFile(t, msg, "draft\n")
		e := startEditor(t, home, display)
		e.sync()
		c := e.start("-E", "msg.txt")
		e.waitOpen("msg.txt")
		e.send(",x/draft/c/final/", "w")
		e.sync()
		c.running()
		closeWin(e)
		if code, out := c.wait(); code != 0 || out != "" {
			t.Errorf("gamgee -E exited with %d, %q when the window closed cleanly; want 0 and nothing", code, out)
		}
		if code := e.wait(); code != 0 {
			t.Errorf("gamgee exited with status %d, want 0", code)
		}
		checkNoSave(t, e)

		// Closing twice with unwritten changes ends with status 1 and
		// must fail gamgee -E rather than claiming the file was closed.
		e2 := startEditor(t, home, display)
		e2.sync()
		c2 := e2.start("-E", "msg.txt")
		e2.waitOpen("msg.txt")
		e2.send(",x/final/c/unsaved/")
		e2.sync()
		closeWin(e2)
		if syncWin != nil {
			syncWin(e2)
		}
		e2.sync()
		closeWin(e2)
		if code, out := c2.wait(); code != 1 || !strings.Contains(out, "ended before") {
			t.Errorf("gamgee -E exited with %d, %q on dirty double-close; want 1 and why", code, out)
		}
		if code := e2.wait(); code != 1 {
			t.Errorf("gamgee exited with status %d on dirty double-close, want 1", code)
		}
	})
}

// TestWindowIconX11 checks that on X11 the window names itself as the desktop
// entry does, in WM_CLASS, whatever the program was run as, and carries the
// icon, in _NET_WM_ICON: each size of it up to 128, as its width, its height,
// and its pixels in ARGB.
func TestWindowIconX11(t *testing.T) {
	wl := waylandSocket(t)
	display := startXwayland(t, wl).display
	e := startEditor(t, t.TempDir(), onX11(display))
	x, w := e.x11Window(display)
	defer x.Close()

	class, err := x.atom("WM_CLASS")
	if err != nil {
		t.Fatal(err)
	}
	_, val, err := x.property(w, class, x11String, 64)
	if err != nil {
		t.Fatal(err)
	}
	if want := desktop.ID + "\x00" + desktop.ID + "\x00"; string(val) != want {
		t.Errorf("WM_CLASS is %q, want %q", val, want)
	}

	var want []uint32
	for _, m := range desktop.Icons(128) {
		r := m.Bounds()
		want = append(want, uint32(r.Dx()), uint32(r.Dy()))
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				c := color.NRGBAModel.Convert(m.At(x, y)).(color.NRGBA)
				want = append(want, uint32(c.A)<<24|uint32(c.R)<<16|uint32(c.G)<<8|uint32(c.B))
			}
		}
	}
	icon, err := x.atom("_NET_WM_ICON")
	if err != nil {
		t.Fatal(err)
	}
	// The window is there before the editor's loop has seen it.  The
	// connection gives up first if the icon never comes.
	var got []uint32
	e.waitFor("_NET_WM_ICON", func() bool {
		got, err = x.cardinals(w, icon, x11Cardinal, uint32(len(want)+1))
		return err != nil || got != nil
	})
	if err != nil {
		t.Fatalf("waiting for _NET_WM_ICON: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("_NET_WM_ICON has %d values, starting %x; want %d, starting %x",
			len(got), got[:min(len(got), 4)], len(want), want[:4])
	}

	e.send("q")
	if code := e.wait(); code != 0 {
		t.Errorf("gamgee exited with status %d, want 0", code)
	}
}

// TestWindowLostDisplay checks that the editor saves the files with unwritten
// changes when the Wayland compositor goes away under it.
func TestWindowLostDisplay(t *testing.T) {
	t.Parallel()
	c, err := startCompositor(westonPath(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.stop)
	home := t.TempDir()
	a := filepath.Join(home, "a.txt")
	writeFile(t, a, "one\n")
	e := startEditor(t, home, onWayland(c.socket), "a.txt")
	e.send(",x/one/c/ONE/")
	e.sync()
	c.cmd.Process.Kill()
	if code := e.wait(); code != 1 {
		t.Errorf("gamgee exited with status %d when the compositor went, want 1", code)
	}
	if got := readFile(t, a); got != "one\n" {
		t.Errorf("a.txt holds %q, want it untouched", got)
	}
	checkSave(t, home, a, "ONE\n")
}

// TestWindowLostDisplayX11 checks that the editor saves the files with
// unwritten changes when the X server goes away under it.
func TestWindowLostDisplayX11(t *testing.T) {
	t.Parallel()
	x := startXwayland(t, waylandSocket(t))
	home := t.TempDir()
	a := filepath.Join(home, "a.txt")
	writeFile(t, a, "one\n")
	e := startEditor(t, home, onX11(x.display), "a.txt")
	e.send(",x/one/c/ONE/")
	e.sync()
	x.cmd.Process.Kill()
	if code := e.wait(); code != 1 {
		t.Errorf("gamgee exited with status %d when the X server went, want 1", code)
	}
	out := e.output.String()
	wantMsg := fmt.Sprintf("gamgee: X connection to :%d broken\n", x.display)
	if !strings.Contains(out, wantMsg) || !strings.Contains(out, "unwritten changes saved in") {
		t.Errorf("gamgee wrote %q; want %q and where it saved the changes", out, wantMsg)
	}
	if got := readFile(t, a); got != "one\n" {
		t.Errorf("a.txt holds %q, want it untouched", got)
	}
	checkSave(t, home, a, "ONE\n")
}

// TestWindowSelectScroll checks that button 1 held above a window's text
// scrolls the window with the pointer still, so that a selection can take in
// more than the window shows: the window's loop must call the terminal's Tick
// with no event to wake it.  The pointer is moved through XTEST, on X11; the
// compositor offers no way to move it.
func TestWindowSelectScroll(t *testing.T) {
	t.Parallel()
	display := startXwayland(t, waylandSocket(t)).display
	home := t.TempDir()
	var text strings.Builder
	for i := 1; i <= 120; i++ {
		fmt.Fprintf(&text, "line %03d\n", i)
	}
	writeFile(t, filepath.Join(home, "a.txt"), text.String())
	e := startEditor(t, home, onX11(display), "a.txt")
	e.sync()
	x, w := e.x11Window(display)
	defer x.Close()
	r, err := x.geometry(w)
	if err != nil {
		t.Fatal(err)
	}
	p, err := x.pointer()
	if err != nil {
		t.Skip(err)
	}
	do := func(steps ...func() error) {
		t.Helper()
		for _, step := range steps {
			if err := step(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	at := func(x, y int) func() error { return func() error { return p.move(r.Min.Add(image.Pt(x, y))) } }
	press := func(b byte) func() error { return func() error { return p.press(b) } }
	release := func(b byte) func() error { return func() error { return p.release(b) } }

	// The command window takes the top fifth of the window.  Open the file
	// in the rest, as the user does: button 3 brings up the menu with the
	// command window's item under the pointer, and the file's next below, a
	// line of text and a little further down; then a click of button 3
	// takes the default place for the window.
	mid, top := r.Dx()/2, r.Dy()/5
	do(at(mid, r.Dy()/2), press(3), at(mid, r.Dy()/2+24), release(3))
	do(press(3), release(3))
	e.send("120")
	e.sync()
	// Press on the first line of the file's window, to the right of the
	// text, go up into the command window, and wait there.
	do(at(mid, top+10), press(1), at(mid, 10))
	// Long enough to reach the start of the file at a line a tick, and it
	// goes faster than that.
	time.Sleep(3 * time.Second)
	do(release(1))
	sel := filepath.Join(home, "sel.txt")
	e.send(">cat >" + sel)
	e.sync()
	// From the start of the file to the end of a line near its end.
	got := readFile(t, sel)
	if !strings.HasPrefix(text.String(), got+"\n") || strings.Count(got, "\n") < 100 {
		t.Errorf("selected %d bytes, %.20q...%q; want the file from its start to the end of a line past the 100th", len(got), got, got[max(len(got)-20, 0):])
	}
}

// TestWindowMissingFont checks that configuring a font that is not installed
// warns in the command window and falls back to Go Mono, while a fallback list
// containing an installed font starts without a warning.
func TestWindowMissingFont(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	for _, tc := range []struct {
		name    string
		family  string
		wantCmd string
	}{
		{"missing", "GamgeeNoSuchFontXYZ", `?warning: font "GamgeeNoSuchFontXYZ" is not installed; using Go Mono`},
		{"fallback", "GamgeeNoSuchFontXYZ, Go Mono", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			display := startXwayland(t, wl).display
			home := t.TempDir()
			writeFile(t, filepath.Join(home, "config", "gamgee", "config.toml"), fmt.Sprintf("[font]\nfamily = %q\n", tc.family))
			out := filepath.Join(home, "out.txt")
			writeFile(t, out, "")
			e := startEditor(t, home, onX11(display), "out.txt")
			e.send("B out.txt")
			e.sync()

			x, w := e.x11Window(display)
			defer x.Close()
			r, err := x.geometry(w)
			if err != nil {
				t.Fatal(err)
			}
			p, err := x.pointer()
			if err != nil {
				t.Skip(err)
			}
			do := func(steps ...func() error) {
				t.Helper()
				for _, step := range steps {
					if err := step(); err != nil {
						t.Fatal(err)
					}
					time.Sleep(50 * time.Millisecond)
				}
			}
			at := func(x, y int) func() error { return func() error { return p.move(r.Min.Add(image.Pt(x, y))) } }
			press := func(b byte) func() error { return func() error { return p.press(b) } }
			release := func(b byte) func() error { return func() error { return p.release(b) } }

			// Focus the command window, select its text, cut it into
			// the snarf buffer with chord 1-2, then focus out.txt
			// below the command window and paste it with chord 1-3
			// so we can read it back.
			top := r.Dy() / 5
			do(at(20, 10), press(1), release(1))
			do(at(20, 10), press(1), at(r.Dx()-20, top-10), press(2), release(2), release(1))
			do(at(r.Dx()/2, top+30), press(1), release(1))
			do(press(1), press(3), release(3), release(1))

			e.send("w")
			e.sync()
			got := readFile(t, out)
			if !strings.Contains(got, "B out.txt") {
				t.Fatalf("did not capture command window text; out.txt held %q", got)
			}
			if tc.wantCmd != "" {
				if !strings.Contains(got, tc.wantCmd) {
					t.Errorf("command window held %q; want %q", got, tc.wantCmd)
				}
			} else if strings.Contains(got, "?warning:") {
				t.Errorf("command window held unexpected warning: %q", got)
			}
			if errOut := e.output.String(); strings.Contains(errOut, "GamgeeNoSuchFontXYZ") || strings.Contains(errOut, "fontscan") {
				t.Errorf("gamgee wrote font warning to stderr: %q", errOut)
			}
			e.send("q")
			if code := e.wait(); code != 0 {
				t.Errorf("gamgee exited with status %d after q, want 0", code)
			}
			checkNoSave(t, e)
		})
	}
}

// TestWindowFocusFollowsMouse checks [mouse] focus_follows_mouse = true on X11:
// moving the pointer over a window (including the command window) makes it
// current without clicking, while moving into blank space leaves the current
// window unchanged.
func TestWindowFocusFollowsMouse(t *testing.T) {
	t.Parallel()
	display := startXwayland(t, waylandSocket(t)).display
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "config", "gamgee", "config.toml"), "[mouse]\nfocus_follows_mouse = true\n")
	a := filepath.Join(home, "a.txt")
	b := filepath.Join(home, "b.txt")
	z := filepath.Join(home, "0.txt")
	writeFile(t, a, "alpha\n")
	writeFile(t, b, "beta\n")
	writeFile(t, z, "scratch\n")
	// 0.txt sorts first so the initial sync opens it rather than opening
	// a.txt in a full-width window; once a.txt and b.txt are swept side by
	// side, we close 0.txt to leave blank space below both.
	e := startEditor(t, home, onX11(display), "0.txt", "a.txt", "b.txt")
	e.sync()

	x, w := e.x11Window(display)
	defer x.Close()
	r, err := x.geometry(w)
	if err != nil {
		t.Fatal(err)
	}
	p, err := x.pointer()
	if err != nil {
		t.Skip(err)
	}
	do := func(steps ...func() error) {
		t.Helper()
		for _, step := range steps {
			if err := step(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	at := func(x, y int) func() error { return func() error { return p.move(r.Min.Add(image.Pt(x, y))) } }
	press := func(b byte) func() error { return func() error { return p.press(b) } }
	release := func(b byte) func() error { return func() error { return p.release(b) } }

	// Keep all coordinates inside headless weston's 640x480 output so XTEST
	// does not clamp them.  Sweep a.txt on the left and b.txt on the right,
	// then close 0.txt so blank space remains below both.  The first button
	// 3 menu opens with ~~sam~~ under the pointer, 0.txt one item below,
	// and a.txt two items below; the second opens with a.txt under the
	// pointer and b.txt one item below.
	top := r.Dy() / 5
	do(at(300, 260), press(3), at(300, 308), release(3))
	do(at(10, top+10), press(3), at(290, 360), release(3))
	e.waitIdle()
	do(at(300, 260), press(3), at(300, 284), release(3))
	do(at(310, top+10), press(3), at(600, 360), release(3))
	e.send("D 0.txt")
	e.sync()

	// Hover into a.txt without clicking: commands now apply to a.txt.
	do(at(150, top+60))
	e.send(",x/alpha/c/ALPHA/", "w")
	e.sync()
	if got := readFile(t, a); got != "ALPHA\n" {
		t.Fatalf("after hovering a.txt: a.txt = %q, want %q", got, "ALPHA\n")
	}
	if got := readFile(t, b); got != "beta\n" {
		t.Fatalf("after hovering a.txt: b.txt = %q, want untouched", got)
	}

	// Move into blank space below both windows: a.txt stays current.
	do(at(300, 420))
	e.send(`$a/BLANK\n/`, "w")
	e.sync()
	if got := readFile(t, a); got != "ALPHA\nBLANK\n" {
		t.Fatalf("after hovering blank space: a.txt = %q, want %q", got, "ALPHA\nBLANK\n")
	}

	// Hover into b.txt and cut its first line on the first drag (no prior
	// focus click), then hover into a.txt and paste on the first click.
	// Each window's scrollbar ends 16 px inside its left edge (margin 4 +
	// scroll 12), so start the drag in the gap just before column 0.
	do(at(328, top+20), press(1), at(580, top+20), press(2), release(2), release(1))
	do(at(28, top+20), press(1), press(3), release(3), release(1))
	e.send("X w")
	e.sync()
	if got := readFile(t, b); got != "\n" {
		t.Errorf("after hover-cut in b.txt: b.txt = %q, want %q", got, "\n")
	}
	if got := readFile(t, a); got != "betaALPHA\nBLANK\n" {
		t.Errorf("after hover-paste in a.txt: a.txt = %q, want %q", got, "betaALPHA\nBLANK\n")
	}

	// Hover into the command window and cut its text on the first drag (no
	// prior focus click), then hover into b.txt and paste to verify it came
	// from the command window.
	do(at(20, 10), press(1), at(600, top-10), press(2), release(2), release(1))
	do(at(328, top+20), press(1), press(3), release(3), release(1))
	e.send("w")
	e.sync()
	if got := readFile(t, b); !strings.Contains(got, "!touch") {
		t.Errorf("hover-cut in command window did not capture command text; b.txt = %q", got)
	}
	if got := readFile(t, a); got != "betaALPHA\nBLANK\n" {
		t.Errorf("a.txt unexpectedly changed to %q", got)
	}

	e.send("q")
	if code := e.wait(); code != 0 {
		t.Errorf("gamgee exited with status %d after q, want 0", code)
	}
	checkNoSave(t, e)
}

// TestWindowBadName checks that starting the graphical editor with a non-UTF-8
// file name skips it while opening valid files, and that -B refuses a non-UTF-8
// file name without opening a mangled buffer.
func TestWindowBadName(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	home := t.TempDir()
	bad := "caf\xe9.txt"
	mangled := filepath.Join(home, "caf\ufffd.txt")
	good := filepath.Join(home, "good.txt")
	writeFile(t, filepath.Join(home, bad), "bad\n")
	writeFile(t, good, "one\n")

	e := startEditor(t, home, onWayland(wl), bad, "good.txt")
	e.sync()

	// The valid file opened normally; no mangled buffer was added.
	foundBad := filepath.Join(home, "foundbad")
	e.send("X/caf/ !touch "+foundBad, "B good.txt", "$a/two\\n/", "w")
	e.waitFor("good.txt to be written", func() bool { return readFile(t, good) == "one\ntwo\n" })
	if _, err := os.Stat(foundBad); !os.IsNotExist(err) {
		t.Errorf("a mangled buffer matching caf was opened")
	}
	if _, err := os.Stat(mangled); !os.IsNotExist(err) {
		t.Errorf("mangled file %q was created", mangled)
	}

	// -B rejects the non-UTF-8 name before sending anything to the editor.
	out, err := e.command("-B", bad).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "not valid UTF-8") {
		t.Errorf("gamgee -B %q = %v, %q; want failure mentioning UTF-8", bad, err, out)
	}

	e.send("q")
	if code := e.wait(); code != 0 {
		t.Errorf("gamgee exited with status %d after q, want 0", code)
	}
	checkNoSave(t, e)
}

// TestWindowReloadConfig checks the C command in the full graphical editor:
// reloading config.toml updates the shell, focus-follows-mouse, colors, font,
// and norescue patterns on the fly, re-reads .editorconfig, keeps the current
// configuration when the file contains an error, and resets to defaults when
// the default configuration file is removed.
func TestWindowReloadConfig(t *testing.T) {
	t.Parallel()
	display := startXwayland(t, waylandSocket(t)).display
	home := t.TempDir()
	cfgPath := filepath.Join(home, "config", "gamgee", "config.toml")
	writeFile(t, cfgPath, "[mouse]\nfocus_follows_mouse = false\n[options]\ntab = 8\n")
	shell := filepath.Join(home, "myshell")
	shellOut := filepath.Join(home, "shell.out")
	writeFile(t, shell, "#!/bin/sh\nif [ \"$2\" = check ]; then printf ok >'"+shellOut+"'; else exec /bin/sh -c \"$2\"; fi\n")
	if err := os.Chmod(shell, 0o755); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(home, "a.txt")
	b := filepath.Join(home, "b.txt")
	z := filepath.Join(home, "0.txt")
	secret := filepath.Join(home, "Private", "secret.txt")
	writeFile(t, a, "alpha\n")
	writeFile(t, b, "beta\n")
	writeFile(t, z, "scratch\n")
	writeFile(t, secret, "secret\n")
	writeFile(t, filepath.Join(home, ".editorconfig"), "root = true\n[*.txt]\ntrim_trailing_whitespace = false\n")

	e := startEditor(t, home, onX11(display), "0.txt", "a.txt", "b.txt", "Private/secret.txt")
	e.sync()

	x, w := e.x11Window(display)
	defer x.Close()
	r, err := x.geometry(w)
	if err != nil {
		t.Fatal(err)
	}
	p, err := x.pointer()
	if err != nil {
		t.Skip(err)
	}
	do := func(steps ...func() error) {
		t.Helper()
		for _, step := range steps {
			if err := step(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	at := func(x, y int) func() error { return func() error { return p.move(r.Min.Add(image.Pt(x, y))) } }
	press := func(b byte) func() error { return func() error { return p.press(b) } }
	release := func(b byte) func() error { return func() error { return p.release(b) } }

	// Sweep a.txt on the left and b.txt on the right, then close 0.txt.
	// Menu order: ~~sam~~, 0.txt, Private/secret.txt, a.txt, b.txt.
	top := r.Dy() / 5
	do(at(300, 260), press(3), at(300, 332), release(3))
	do(at(10, top+10), press(3), at(290, 360), release(3))
	e.waitIdle()
	do(at(300, 260), press(3), at(300, 284), release(3))
	do(at(310, top+10), press(3), at(600, 360), release(3))
	e.send("D 0.txt")
	e.sync()

	// Edit config.toml and .editorconfig, then reload with C.
	goodCfg := fmt.Sprintf(`
shell = %q
norescue = ["~/Private"]

[options]
tab = 4

[font]
family = "Go"
size = 14

[colors]
foreground = "white"
background = "black"

[colors.command]
background = "#102030"

[mouse]
focus_follows_mouse = true
`, shell)
	writeFile(t, cfgPath, goodCfg)
	writeFile(t, filepath.Join(home, ".editorconfig"), "root = true\n[*.txt]\ntrim_trailing_whitespace = true\n")
	e.send("C", "!check")
	e.sync()

	if got := readFile(t, shellOut); got != "ok" {
		t.Errorf("reloaded shell wrote %q, want %q", got, "ok")
	}

	waitPixel := func(what string, px, py int, want color.NRGBA) {
		t.Helper()
		var got color.NRGBA
		var perr error
		e.waitFor(what, func() bool {
			got, perr = x.pixel(w, px, py)
			if perr != nil {
				return true
			}
			dr := int(got.R) - int(want.R)
			dg := int(got.G) - int(want.G)
			db := int(got.B) - int(want.B)
			return dr >= -2 && dr <= 2 && dg >= -2 && dg <= 2 && db >= -2 && db <= 2
		})
		if perr != nil {
			t.Fatalf("%s: GetImage: %v", what, perr)
		}
	}
	waitPixel("reloaded command window color", 500, top/2, color.NRGBA{R: 0x10, G: 0x20, B: 0x30, A: 0xFF})
	waitPixel("reloaded buffer window color", 250, 320, color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0xFF})

	// Hover into a.txt without clicking (focus_follows_mouse is now on) and
	// write trailing spaces to verify reloaded .editorconfig trim = true.
	do(at(150, top+60))
	e.send(",x/alpha/c/ALPHA   /", "w")
	e.sync()
	if got := readFile(t, a); got != "ALPHA\n" {
		t.Fatalf("after hover + C (.editorconfig trim): a.txt = %q, want %q", got, "ALPHA\n")
	}

	// Break config.toml and reload: the previous settings (including
	// focus_follows_mouse) must remain active.
	writeFile(t, cfgPath, "[colors\n")
	e.send("C")
	e.sync()
	do(at(450, top+60))
	e.send(",x/beta/c/BETA/", "w")
	e.sync()
	if got := readFile(t, b); got != "BETA\n" {
		t.Fatalf("after broken C, focus_follows_mouse stopped working: b.txt = %q, want %q", got, "BETA\n")
	}

	// Delete the default config.toml and reload: focus_follows_mouse resets
	// to false, so hovering back into a.txt leaves b.txt current, and
	// colors reset to the built-in defaults.
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	e.send("C")
	e.sync()
	waitPixel("reset command window color", 500, top/2, color.NRGBA{R: 0xEA, G: 0xFF, B: 0xFF, A: 0xFF})
	waitPixel("reset buffer window color", 250, 320, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xEA, A: 0xFF})
	do(at(150, top+60))
	e.send("$a/STILLB\\n/", "w")
	e.sync()
	if got := readFile(t, b); got != "BETA\nSTILLB\n" {
		t.Fatalf("after deleting default config + C, hover switched away from b.txt: b.txt = %q", got)
	}
	if got := readFile(t, a); got != "ALPHA\n" {
		t.Fatalf("after deleting default config + C, a.txt changed unexpectedly: %q", got)
	}

	// Restore config.toml with norescue = ["~/Private"], reload, modify
	// a.txt and Private/secret.txt, then terminate with SIGTERM: reloaded
	// norescue must protect Private/secret.txt while saving a.txt.
	writeFile(t, cfgPath, goodCfg)
	e.send("C", "B a.txt", ",x/ALPHA/c/MOD/", "B Private/secret.txt", ",x/secret/c/SECRET/")
	e.sync()
	e.cmd.Process.Signal(syscall.SIGTERM)
	if code := e.wait(); code != 1 {
		t.Errorf("gamgee exited with status %d on SIGTERM, want 1", code)
	}
	out := e.output.String()
	if !strings.Contains(out, "gamgee: unwritten changes to 1 file not saved (norescue)\n") {
		t.Errorf("gamgee wrote %q; want 1 file not saved (norescue)", out)
	}
	checkSave(t, home, a, "MOD\n")
}

// TestWindowSession checks saving a session with S (including modified files,
// norescue files, explicit options, working directory, and GUI window layout)
// and restoring it in a fresh editor via -l.
func TestWindowSession(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "config", "gamgee", "config.toml"), "norescue = [\"~/Private\"]\n")
	sub := filepath.Join(home, "work")
	a := filepath.Join(sub, "a.txt")
	secret := filepath.Join(home, "Private", "secret.txt")
	writeFile(t, a, "alpha\n")
	writeFile(t, secret, "top secret\n")

	e1 := startEditor(t, home, onWayland(wl))
	e1.send(
		"cd work",
		"B a.txt ~/Private/secret.txt",
		"b a.txt",
		"1c/edited alpha\\n/",
		"o tab=4",
		"b ~/Private/secret.txt",
		"1c/edited secret\\n/",
		"S",
	)
	e1.sync()
	e1.send("q", "q")
	if code := e1.wait(); code != 0 {
		t.Fatalf("first editor exited %d; output:\n%s", code, e1.output.String())
	}

	sessPath := filepath.Join(home, "state", "gamgee", "session.toml")
	sess, warnings, err := session.Read(sessPath)
	if err != nil {
		t.Fatalf("session.Read(%q): %v", sessPath, err)
	}
	if len(warnings) != 0 {
		t.Errorf("unexpected session warnings: %v", warnings)
	}
	if sess.Cwd != sub {
		t.Errorf("saved Cwd = %q, want %q", sess.Cwd, sub)
	}
	if sess.Screen == nil || sess.Screen.Width <= 0 || sess.Screen.Height <= 0 || sess.Screen.DpWidth <= 0 {
		t.Errorf("saved Screen = %+v", sess.Screen)
	}
	if len(sess.Files) != 2 || len(sess.Windows) < 2 {
		t.Errorf("saved %d files, %d windows; want 2 files and >=2 windows", len(sess.Files), len(sess.Windows))
	}

	// Start a fresh editor with -l and verify both files (including the
	// norescue file), their dirty text, explicit options, window layout,
	// and restored cwd.
	e2 := startEditor(t, home, onWayland(wl), "-l", sessPath)
	pwdOut := filepath.Join(home, "pwd.out")
	sess2Path := filepath.Join(home, "sess2.toml")
	e2.send("!pwd >"+pwdOut, "S "+sess2Path, "b a.txt", "w", "b ~/Private/secret.txt", "w", "q")
	if code := e2.wait(); code != 0 {
		t.Fatalf("second editor exited %d; output:\n%s", code, e2.output.String())
	}
	if got := strings.TrimSpace(readFile(t, pwdOut)); got != sub {
		t.Errorf("restored cwd = %q, want %q", got, sub)
	}
	if got := readFile(t, a); got != "edited alpha\n" {
		t.Errorf("a.txt = %q, want %q", got, "edited alpha\n")
	}
	if got := readFile(t, secret); got != "edited secret\n" {
		t.Errorf("secret.txt = %q, want %q", got, "edited secret\n")
	}
	sess2, _, err := session.Read(sess2Path)
	if err != nil {
		t.Fatalf("session.Read(%q): %v", sess2Path, err)
	}
	if len(sess2.Files) != 2 || sess2.Files[0].Options == nil || sess2.Files[0].Options.Tab == nil || *sess2.Files[0].Options.Tab != 4 {
		t.Errorf("re-saved session options = %+v, want tab=4 on a.txt", sess2.Files)
	}
	if len(sess2.Windows) != len(sess.Windows) {
		t.Errorf("re-saved %d windows, want %d", len(sess2.Windows), len(sess.Windows))
	}
}

// TestWindowWheelClickX11 checks that after turning the scroll wheel on X11,
// pressing button 1, 2, or 3 without moving the pointer registers on the first
// click.
func TestWindowWheelClickX11(t *testing.T) {
	t.Parallel()
	display := startXwayland(t, waylandSocket(t)).display
	home := t.TempDir()
	a := filepath.Join(home, "a.txt")
	b := filepath.Join(home, "b.txt")
	var content strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&content, "line %02d\n", i)
	}
	writeFile(t, a, content.String())
	writeFile(t, b, "beta\n")

	e := startEditor(t, home, onX11(display), "a.txt")
	e.sync()
	// Opening b.txt after startup sets menu 3's remembered item to b.txt;
	// switching back to a.txt leaves that remembered item intact.
	e.send("B b.txt", "B a.txt")
	e.sync()

	x, w := e.x11Window(display)
	defer x.Close()
	r, err := x.geometry(w)
	if err != nil {
		t.Fatal(err)
	}
	p, err := x.pointer()
	if err != nil {
		t.Skip(err)
	}
	do := func(steps ...func() error) {
		t.Helper()
		for _, step := range steps {
			if err := step(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	at := func(x, y int) func() error { return func() error { return p.move(r.Min.Add(image.Pt(x, y))) } }
	press := func(b byte) func() error { return func() error { return p.press(b) } }
	release := func(b byte) func() error { return func() error { return p.release(b) } }

	// Focus a.txt at a point near the middle of the window so neither
	// button-2 nor button-3 menus need to shift away from the pointer.
	do(at(200, 260), press(1), release(1))

	// Wheel down, then click button 1 without moving: dot must move from
	// line 1 to the line under the pointer.
	e.send("1")
	e.sync()
	do(press(5), release(5), press(1), release(1))
	e.send("a/CLICK1/", "w")
	e.sync()
	gotA := readFile(t, a)
	if !strings.HasPrefix(gotA, "line 01\n") || !strings.Contains(gotA, "CLICK1") {
		t.Fatalf("after wheel down + stationary B1: a.txt prefix=%q hasCLICK1=%v", gotA[:min(len(gotA), 24)], strings.Contains(gotA, "CLICK1"))
	}

	// Wheel up, then click button 2 without moving: menu 2 opens on "cut"
	// (its initial item) and cuts line 1 on release.
	e.send("1")
	e.sync()
	do(press(4), release(4), press(2), release(2))
	e.send("w")
	e.sync()
	if got := readFile(t, a); !strings.HasPrefix(got, "line 02\n") {
		t.Fatalf("after wheel up + stationary B2: a.txt starts with %q, want %q", got[:min(len(got), 16)], "line 02\n")
	}

	// Wheel down, then click button 3 without moving: menu 3 opens on b.txt
	// (its remembered item) and switches the work file to it.
	do(press(5), release(5), press(3), release(3))
	e.send(`$a/CLICK3\n/`, "w")
	e.sync()
	if got := readFile(t, b); got != "beta\nCLICK3\n" {
		t.Fatalf("after wheel down + stationary B3: b.txt = %q, want %q", got, "beta\nCLICK3\n")
	}

	e.send("q")
	if code := e.wait(); code != 0 {
		t.Errorf("gamgee exited with status %d after q, want 0", code)
	}
	checkNoSave(t, e)
}

// TestWindowRescueMaxSize checks that rescue_max_size in config.toml skips
// oversized files during rescue saves while still saving smaller files and
// oversized files where the user ran o rescue.
func TestWindowRescueMaxSize(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "config", "gamgee", "config.toml"), "rescue_max_size = \"10B\"\n")
	small := filepath.Join(home, "small.txt")
	big := filepath.Join(home, "big.txt")
	forced := filepath.Join(home, "forced.txt")
	writeFile(t, small, "tiny\n")
	writeFile(t, big, "0123456789abcdef\n")
	writeFile(t, forced, "0123456789abcdef\n")

	e := startEditor(t, home, onWayland(wl), "small.txt", "big.txt", "forced.txt")
	e.send(
		"b small.txt", "$a/more\\n/",
		"b big.txt", "$a/edit\\n/",
		"b forced.txt", "o rescue", "$a/keep\\n/",
	)
	e.sync()
	e.cmd.Process.Signal(syscall.SIGTERM)
	if code := e.wait(); code != 1 {
		t.Errorf("gamgee exited with status %d on SIGTERM, want 1", code)
	}
	out := e.output.String()
	if !strings.Contains(out, "gamgee: unwritten changes to 1 file not saved (norescue)\n") {
		t.Errorf("gamgee wrote %q; want 1 file not saved (norescue)", out)
	}
	saved, _ := saves(t, home)
	if len(saved) != 1 {
		t.Fatalf("%d saves, want 1: %q", len(saved), saved)
	}
	s, err := rescue.Read(saved[0])
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]string, len(s.Files))
	for _, f := range s.Files {
		got[f.Name] = readFile(t, s.TextPath(f))
	}
	want := map[string]string{
		small:  "tiny\nmore\n",
		forced: "0123456789abcdef\nkeep\n",
	}
	if !maps.Equal(got, want) {
		t.Errorf("saved files = %q, want %q", got, want)
	}
}

// TestWindowResizeNoMITSHMX11 checks that growing the window vertically past
// its initial height still paints the expanded area on X11 when MIT-SHM is
// disabled and Mesa uses software rendering (working around the stale
// dri2_surf->base.Height clamp in Mesa's swrastPutImage2).
func TestWindowResizeNoMITSHMX11(t *testing.T) {
	t.Parallel()
	display := startXwayland(t, waylandSocket(t), "-extension", "MIT-SHM").display
	home := t.TempDir()
	// Give the screen a distinctive non-black, non-white color so painted
	// pixels cannot be mistaken for an untouched X11 background.
	writeFile(t, filepath.Join(home, "config", "gamgee", "config.toml"),
		"[colors]\nforeground = \"#204060\"\nbackground = [\"#204060\"]\n")
	sessPath := filepath.Join(home, "sess.toml")
	writeFile(t, sessPath, "version = 1\n[screen]\nwidth = 400\nheight = 300\ndp_width = 400\ndp_height = 300\n")

	env := onX11(display)
	env["LIBGL_ALWAYS_SOFTWARE"] = "1"
	e := startEditor(t, home, env, "-l", sessPath)
	e.sync()

	x, w := e.x11Window(display)
	defer x.Close()

	hasSHM, err := x.hasExtension("MIT-SHM")
	if err != nil {
		t.Fatal(err)
	}
	if hasSHM {
		t.Fatal("Xwayland still advertises MIT-SHM despite -extension MIT-SHM")
	}

	// Verify the window icon is still set when the custom X11 EGL renderer
	// handles X11ViewEvent.
	icon, err := x.atom("_NET_WM_ICON")
	if err != nil {
		t.Fatal(err)
	}
	var iconVals []uint32
	e.waitFor("_NET_WM_ICON", func() bool {
		iconVals, err = x.cardinals(w, icon, x11Cardinal, 16)
		return err != nil || len(iconVals) > 0
	})
	if err != nil {
		t.Fatalf("waiting for _NET_WM_ICON: %v", err)
	}

	r, err := x.geometry(w)
	if err != nil {
		t.Fatal(err)
	}
	if r.Dx() != 400 || r.Dy() != 300 {
		t.Fatalf("initial window size = %dx%d, want 400x300", r.Dx(), r.Dy())
	}

	if err := x.resizeWindow(w, 550, 500); err != nil {
		t.Fatal(err)
	}

	want := color.NRGBA{R: 0x20, G: 0x40, B: 0x60, A: 0xFF}
	var got color.NRGBA
	// Sample inside both the horizontally and vertically expanded region
	// (x=500 > 400, y=450 > 300).
	e.waitFor("expanded area to be painted", func() bool {
		got, err = x.pixel(w, 500, 450)
		if err != nil {
			return true
		}
		dr := int(got.R) - int(want.R)
		dg := int(got.G) - int(want.G)
		db := int(got.B) - int(want.B)
		return dr >= -2 && dr <= 2 && dg >= -2 && dg <= 2 && db >= -2 && db <= 2
	})
	if err != nil {
		t.Fatalf("GetImage after resize: %v", err)
	}

	if err := x.deleteWindow(w); err != nil {
		t.Fatal(err)
	}
	if code := e.wait(); code != 0 {
		t.Fatalf("gamgee exited with status %d, want 0; output:\n%s", code, e.output.String())
	}
}

// TestWindowShell checks that shell windows (W) run inside the full graphical
// program, save interactive shells in sessions, and exit cleanly on quit
// without treating shell windows as unwritten files.
func TestWindowShell(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "config", "gamgee", "config.toml"),
		"[win]\nshell = \"/bin/sh\"\n")
	sessPath := filepath.Join(home, "sess.toml")
	marker := filepath.Join(home, "ran.txt")

	e := startEditor(t, home, onWayland(wl))
	e.send(
		"W",
		"W sh -c 'echo SHELL_OK > "+marker+"'",
		"S "+sessPath,
	)
	e.waitFor("shell command output file", func() bool {
		b, err := os.ReadFile(marker)
		return err == nil && strings.Contains(string(b), "SHELL_OK")
	})
	e.sync()

	sess, warnings, err := session.Read(sessPath)
	if err != nil {
		t.Fatalf("session.Read: %v", err)
	}
	if len(warnings) > 0 {
		t.Errorf("unexpected session warnings: %v", warnings)
	}
	if len(sess.Shells) != 1 {
		t.Fatalf("len(sess.Shells) = %d, want 1", len(sess.Shells))
	}

	// Quitting with a live shell window must succeed immediately (status 0)
	// and create no rescue save.
	e.send("q")
	if code := e.wait(); code != 0 {
		t.Fatalf("gamgee exited with status %d, want 0; output:\n%s", code, e.output.String())
	}
	saved, _ := saves(t, home)
	if len(saved) != 0 {
		t.Errorf("expected no rescue saves for shell windows, got %q", saved)
	}
}

// TestWindowDropX11 exercises the full XDND v5 drag-and-drop protocol over X11
// via XdndProxy: verifying XdndAware and XdndProxy properties, rejecting a
// non-file text/plain drag, opening multiple files (including spaces) while
// skipping a directory and non-local URI in a normal drop, and receiving a
// file via XdndTypeList (>3 types) and INCR incremental transfer.
func TestWindowDropX11(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	display := startXwayland(t, wl).display
	home := t.TempDir()

	f1 := filepath.Join(home, "one.txt")
	f2 := filepath.Join(home, "two words.txt")
	f3 := filepath.Join(home, "three.txt")
	sub := filepath.Join(home, "adir")
	writeFile(t, f1, "first\n")
	writeFile(t, f2, "second\n")
	writeFile(t, f3, "third\n")
	if err := os.Mkdir(sub, 0o777); err != nil {
		t.Fatal(err)
	}

	e := startEditor(t, home, onX11(display))
	e.sync()

	x, w := e.x11Window(display)
	defer x.Close()

	mustAtom := func(name string) uint32 {
		t.Helper()
		a, err := x.atom(name)
		if err != nil {
			t.Fatalf("atom(%q): %v", name, err)
		}
		return a
	}
	xdndAware := mustAtom("XdndAware")
	xdndProxy := mustAtom("XdndProxy")
	xdndEnter := mustAtom("XdndEnter")
	xdndPosition := mustAtom("XdndPosition")
	xdndStatus := mustAtom("XdndStatus")
	xdndLeave := mustAtom("XdndLeave")
	xdndDrop := mustAtom("XdndDrop")
	xdndFinished := mustAtom("XdndFinished")
	xdndSelection := mustAtom("XdndSelection")
	xdndTypeList := mustAtom("XdndTypeList")
	xdndActionCopy := mustAtom("XdndActionCopy")
	uriList := mustAtom("text/uri-list")
	plainText := mustAtom("text/plain")
	incrAtom := mustAtom("INCR")

	var aware, proxyVals []uint32
	var propErr error
	e.waitFor("XdndAware and XdndProxy", func() bool {
		aware, propErr = x.cardinals(w, xdndAware, x11Atom, 4)
		if propErr != nil || len(aware) == 0 {
			return propErr != nil
		}
		proxyVals, propErr = x.cardinals(w, xdndProxy, x11Window, 4)
		return propErr != nil || len(proxyVals) > 0
	})
	if propErr != nil {
		t.Fatalf("waiting for XDND properties: %v", propErr)
	}
	if len(aware) != 1 || aware[0] != 5 {
		t.Fatalf("XdndAware on window = %v, want [5]", aware)
	}
	proxy := proxyVals[0]
	if proxy == 0 || proxy == w {
		t.Fatalf("XdndProxy = %#x, want distinct proxy window", proxy)
	}
	// Per XDND spec, the proxy window must also carry XdndAware and XdndProxy=proxy.
	pAware, err := x.cardinals(proxy, xdndAware, x11Atom, 4)
	if err != nil || len(pAware) != 1 || pAware[0] != 5 {
		t.Fatalf("XdndAware on proxy = %v, %v; want [5]", pAware, err)
	}
	pProxy, err := x.cardinals(proxy, xdndProxy, x11Window, 4)
	if err != nil || len(pProxy) != 1 || pProxy[0] != proxy {
		t.Fatalf("XdndProxy on proxy = %v, %v; want [%#x]", pProxy, err, proxy)
	}

	src, err := x.createWindow()
	if err != nil {
		t.Fatal(err)
	}
	if err := x.setSelectionOwner(src, xdndSelection); err != nil {
		t.Fatal(err)
	}

	// 1. A non-file drag offering only text/plain must be rejected in XdndStatus.
	if err := x.sendClientMessage(proxy, w, xdndEnter, [5]uint32{src, 5 << 24, plainText, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if err := x.sendClientMessage(proxy, w, xdndPosition, [5]uint32{src, 0, 0, 0, xdndActionCopy}); err != nil {
		t.Fatal(err)
	}
	st, err := x.waitClientMessage(xdndStatus)
	if err != nil {
		t.Fatal(err)
	}
	if st[0] != w || st[1]&1 != 0 || st[4] != 0 {
		t.Fatalf("XdndStatus for text/plain = %#x, want target=%#x reject (flags&1==0, action==0)", st, w)
	}
	if err := x.sendClientMessage(proxy, w, xdndLeave, [5]uint32{src}); err != nil {
		t.Fatal(err)
	}

	// 2. Inline text/uri-list drop with two regular files, a directory, and a
	// non-local URI.
	payload1 := "# dragged files\r\n" +
		"file://" + f1 + "\r\n" +
		"file://" + sub + "\r\n" +
		"https://example.com/ignored\r\n" +
		"file://" + strings.ReplaceAll(f2, " ", "%20") + "\r\n"
	if err := x.sendClientMessage(proxy, w, xdndEnter, [5]uint32{src, 5 << 24, uriList, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if err := x.sendClientMessage(proxy, w, xdndPosition, [5]uint32{src, 0, 0, 0, xdndActionCopy}); err != nil {
		t.Fatal(err)
	}
	st, err = x.waitClientMessage(xdndStatus)
	if err != nil {
		t.Fatal(err)
	}
	if st[0] != w || st[1]&1 != 1 || st[4] != xdndActionCopy {
		t.Fatalf("XdndStatus for uri-list = %#x, want target=%#x accept copy (%#x)", st, w, xdndActionCopy)
	}
	if err := x.sendClientMessage(proxy, w, xdndDrop, [5]uint32{src, 0, 0}); err != nil {
		t.Fatal(err)
	}
	reqWin, target, prop, ts, err := x.waitSelectionRequest(xdndSelection)
	if err != nil {
		t.Fatal(err)
	}
	if reqWin != proxy || target != uriList || prop == 0 {
		t.Fatalf("SelectionRequest = (req=%#x target=%#x prop=%#x), want req=%#x target=%#x", reqWin, target, prop, proxy, uriList)
	}
	if err := x.changeProperty(reqWin, prop, uriList, 8, []byte(payload1)); err != nil {
		t.Fatal(err)
	}
	if err := x.sendSelectionNotify(reqWin, xdndSelection, target, prop, ts); err != nil {
		t.Fatal(err)
	}
	fin, err := x.waitClientMessage(xdndFinished)
	if err != nil {
		t.Fatal(err)
	}
	if fin[0] != w || fin[1] != 1 || fin[2] != xdndActionCopy {
		t.Fatalf("XdndFinished = %#x, want target=%#x accepted=1 action=%#x", fin, w, xdndActionCopy)
	}

	// 3. XdndTypeList (>3 MIME types) combined with an INCR chunked transfer.
	typeListBytes := make([]byte, 16)
	le.PutUint32(typeListBytes[0:], plainText)
	le.PutUint32(typeListBytes[4:], mustAtom("UTF8_STRING"))
	le.PutUint32(typeListBytes[8:], mustAtom("text/html"))
	le.PutUint32(typeListBytes[12:], uriList)
	if err := x.changeProperty(src, xdndTypeList, x11Atom, 32, typeListBytes); err != nil {
		t.Fatal(err)
	}
	if err := x.changeEventMask(proxy, x11PropertyChangeMask); err != nil {
		t.Fatal(err)
	}
	if err := x.sendClientMessage(proxy, w, xdndEnter, [5]uint32{src, (5 << 24) | 1, plainText, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if err := x.sendClientMessage(proxy, w, xdndPosition, [5]uint32{src, 0, 0, 0, xdndActionCopy}); err != nil {
		t.Fatal(err)
	}
	st, err = x.waitClientMessage(xdndStatus)
	if err != nil {
		t.Fatal(err)
	}
	if st[0] != w || st[1]&1 != 1 || st[4] != xdndActionCopy {
		t.Fatalf("XdndStatus for XdndTypeList = %#x, want target=%#x accept copy", st, w)
	}
	if err := x.sendClientMessage(proxy, w, xdndDrop, [5]uint32{src, 0, 0}); err != nil {
		t.Fatal(err)
	}
	reqWin, target, prop, ts, err = x.waitSelectionRequest(xdndSelection)
	if err != nil {
		t.Fatal(err)
	}
	payload2 := "file://" + f3 + "\r\n"
	incrSize := make([]byte, 4)
	le.PutUint32(incrSize, uint32(len(payload2)))
	if err := x.changeProperty(reqWin, prop, incrAtom, 32, incrSize); err != nil {
		t.Fatal(err)
	}
	if err := x.sendSelectionNotify(reqWin, xdndSelection, target, prop, ts); err != nil {
		t.Fatal(err)
	}
	if err := x.waitPropertyDelete(reqWin, prop); err != nil {
		t.Fatal(err)
	}
	mid := len(payload2) / 2
	if err := x.changeProperty(reqWin, prop, uriList, 8, []byte(payload2[:mid])); err != nil {
		t.Fatal(err)
	}
	if err := x.waitPropertyDelete(reqWin, prop); err != nil {
		t.Fatal(err)
	}
	if err := x.changeProperty(reqWin, prop, uriList, 8, []byte(payload2[mid:])); err != nil {
		t.Fatal(err)
	}
	if err := x.waitPropertyDelete(reqWin, prop); err != nil {
		t.Fatal(err)
	}
	if err := x.changeProperty(reqWin, prop, uriList, 8, nil); err != nil {
		t.Fatal(err)
	}
	fin, err = x.waitClientMessage(xdndFinished)
	if err != nil {
		t.Fatal(err)
	}
	if fin[0] != w || fin[1] != 1 || fin[2] != xdndActionCopy {
		t.Fatalf("XdndFinished (INCR) = %#x, want target=%#x accepted=1 action=%#x", fin, w, xdndActionCopy)
	}

	// Verify all three dropped files opened and the directory did not.
	e.waitOpen("one.txt")
	e.waitOpen("two words.txt")
	e.waitOpen("three.txt")

	dirMark := filepath.Join(home, "dir-opened")
	e.send(fmt.Sprintf("X/ adir$/ !touch %s", dirMark))
	e.sync()
	if _, err := os.Stat(dirMark); err == nil {
		t.Errorf("dropped directory adir should not have been opened as a buffer")
	}

	e.send("q")
	if code := e.wait(); code != 0 {
		t.Fatalf("gamgee exited with status %d, want 0; output:\n%s", code, e.output.String())
	}
}

// TestWindowStartOpen checks that starting gamgee (or gamgee -E with no
// running editor) with multiple files immediately opens and focuses the first
// file at its requested :line while leaving subsequent files unread in the
// file menu.
func TestWindowStartOpen(t *testing.T) {
	t.Parallel()
	wl := waylandSocket(t)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"plain", []string{"z.txt:2", "a.txt"}},
		{"edit_alone", []string{"-E", "z.txt:2", "a.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			z := filepath.Join(home, "z.txt")
			a := filepath.Join(home, "a.txt")
			sessPath := filepath.Join(home, "sess.toml")
			writeFile(t, z, "one\ntwo\nthree\n")
			writeFile(t, a, "alpha\n")

			e := startEditor(t, home, onWayland(wl), tc.args...)
			// Inspect startup state via S before sending any edit:
			// z.txt must be open and focused, and a.txt unread with
			// no window.
			e.send("S " + sessPath)
			e.sync()
			sess, warnings, err := session.Read(sessPath)
			if err != nil {
				t.Fatalf("session.Read: %v", err)
			}
			if len(warnings) != 0 {
				t.Errorf("unexpected session warnings: %v", warnings)
			}
			zIdx, aIdx := -1, -1
			for i, sf := range sess.Files {
				switch filepath.Base(sf.Name) {
				case "z.txt":
					zIdx = i
					if sf.Unread {
						t.Errorf("z.txt should be loaded at startup")
					}
				case "a.txt":
					aIdx = i
					if !sf.Unread {
						t.Errorf("a.txt should remain unread at startup")
					}
				}
			}
			if zIdx < 0 || aIdx < 0 {
				t.Fatalf("missing files in session: %+v", sess.Files)
			}
			var sawZFocused, sawAWin bool
			for _, w := range sess.Windows {
				if w.File == nil {
					continue
				}
				if *w.File == zIdx && w.Current {
					sawZFocused = true
				}
				if *w.File == aIdx {
					sawAWin = true
				}
			}
			if !sawZFocused {
				t.Errorf("z.txt was not open and focused at startup; windows = %+v", sess.Windows)
			}
			if sawAWin {
				t.Errorf("a.txt unexpectedly had a window at startup; windows = %+v", sess.Windows)
			}

			// Line 2 of z.txt is already selected without running B.
			e.send(`c/TWO\n/`, "w")
			e.waitFor("z.txt to be written", func() bool { return readFile(t, z) == "one\nTWO\nthree\n" })
			e.send("q")
			if code := e.wait(); code != 0 {
				t.Fatalf("gamgee exited with status %d after q, want 0", code)
			}
			checkNoSave(t, e)
		})
	}
}
