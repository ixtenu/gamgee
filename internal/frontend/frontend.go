// Package frontend holds the display-independent runtime shared by Gamgee's
// graphical and text-mode front ends: the link to the host goroutine, the
// remote -B/-E socket server, file-close waits, external file opening, and
// clean host shutdown.
package frontend

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/opener"
	"github.com/ixtenu/gamgee/internal/remote"
	"github.com/ixtenu/gamgee/internal/term"
)

// StopTimeout is how long StopHost waits, when the editor is ending, for the
// host to save files with unwritten changes and finish.
const StopTimeout = 30 * time.Second

// An openReq is some text to open, and the file it was found in.
type openReq struct{ text, file string }

// A Bridge joins a front end's terminal to the in-process host, remote socket
// server, and system opener.
type Bridge struct {
	Link   *link.Link
	Remote *remote.Server // commands from other gamgee processes; nil if unavailable

	wake  func()
	waits []*fileWait
	opens []openReq

	// Failures of the system's opener, reported on background goroutines
	// until Serve passes them on.
	launchMu     sync.Mutex
	launchFailed []error

	// The host's life.  Both the UI goroutine and a signal handler may end it.
	hostMu      sync.Mutex
	hostStarted bool
	hostStopped bool
	stop        chan struct{}
	intr        chan struct{}
	hostDone    chan struct{}
	hostStatus  string
}

// New constructs a Bridge with a link that calls wake when host output arrives.
func New(wake func()) *Bridge {
	return &Bridge{
		Link:     link.New(wake),
		wake:     wake,
		stop:     make(chan struct{}),
		intr:     make(chan struct{}, 1),
		hostDone: make(chan struct{}),
	}
}

// ListenRemote starts the Unix socket server for -B and -E requests and exports
// GAMGEE_SOCKET in the environment.  If listening fails, a warning is written
// to errw and the editor runs without remote IPC.
func (b *Bridge) ListenRemote(errw io.Writer) {
	srv, err := remote.Listen(b.wake)
	if err != nil {
		if errw != nil {
			fmt.Fprintf(errw, "gamgee: other programs cannot open files in this window: %v\n", err)
		}
		return
	}
	b.Remote = srv
	// So that commands run from here reach this editor.
	os.Setenv(remote.EnvSocket, srv.Path)
}

// CloseRemote stops the remote socket server and removes its socket file.
func (b *Bridge) CloseRemote() {
	if b.Remote != nil {
		b.Remote.Close()
	}
}

// StartHost starts core.Run on a background goroutine wired to b.Link.  errw
// receives host diagnostics (such as rescue-save notices).  If StopHost was
// already called, StartHost does nothing.
func (b *Bridge) StartHost(cfg core.Config, errw io.Writer) {
	if errw == nil {
		errw = os.Stderr
	}
	cfg.Line = false
	cfg.Stop = b.stop
	cfg.Interrupt = b.intr
	if b.Remote != nil {
		cfg.ShellWait = b.Remote.ShellWait
	}
	b.hostMu.Lock()
	defer b.hostMu.Unlock()
	if b.hostStopped {
		return // the editor is ending
	}
	b.hostStarted = true
	go func() {
		b.hostStatus = core.Run(cfg, b.Link.Host(), b.Link.Host(), errw)
		b.Link.Done()
		close(b.hostDone)
	}()
}

// QueueCommands sends startup commands (such as from -E) to t.
func QueueCommands(t *term.Term, cmds []string, quiet bool) {
	for _, cmd := range cmds {
		if quiet {
			t.RunCommand(cmd)
		} else {
			t.Command(cmd)
		}
	}
}

// QueueOpen records a request from term.Config.Open to be resolved by
// ProcessOpens.
func (b *Bridge) QueueOpen(text, file string) {
	b.opens = append(b.opens, openReq{text: text, file: file})
}

// ProcessOpens deals with what the user asked to open: text files go to the
// editor, everything else to the system's opener.
func (b *Bridge) ProcessOpens(t *term.Term) {
	for _, req := range b.opens {
		a, err := opener.Resolve(req.text, req.file)
		if err == nil && len(a.Commands) == 0 {
			err = opener.Launch(a.External, b.launchFailure)
		}
		if err != nil {
			b.openFailed(t, err)
			continue
		}
		for _, cmd := range a.Commands {
			t.Command(cmd)
		}
	}
	b.opens = b.opens[:0]
}

func (b *Bridge) openFailed(t *term.Term, err error) {
	t.Message("?open: " + err.Error())
}

func (b *Bridge) launchFailure(err error) {
	b.launchMu.Lock()
	b.launchFailed = append(b.launchFailed, err)
	b.launchMu.Unlock()
	if b.wake != nil {
		b.wake()
	}
}

// Serve hands t any host bytes, background opener failures, and remote -B/-E
// requests that have arrived, and updates pending -E file waits.  busy reports
// whether anything was processed; raised reports whether a remote request
// arrived (so a GUI front end can raise its window).
func (b *Bridge) Serve(t *term.Term) (busy, raised bool) {
	if data := b.Link.Recv(); len(data) > 0 {
		t.HostData(data)
		busy = true
	}
	if !t.Busy() && b.Link.Idle() {
		b.drainInterrupt()
	}
	b.launchMu.Lock()
	failed := b.launchFailed
	b.launchFailed = nil
	b.launchMu.Unlock()
	for _, err := range failed {
		b.openFailed(t, err)
		busy = true
	}
	if b.Remote != nil && !t.Exiting() {
		for {
			req, ok := b.Remote.Next()
			if !ok {
				break
			}
			if len(req.Wait) > 0 {
				b.wait(t, req)
			} else {
				QueueCommands(t, req.Commands, req.Quiet)
			}
			raised = true
		}
		if raised {
			busy = true
		}
	}
	b.checkWaits(t)
	return busy, raised
}

// HostDone returns a channel that is closed once the host goroutine exits.
func (b *Bridge) HostDone() <-chan struct{} { return b.hostDone }

// Interrupt signals the host to abort its currently running command (such as a
// shell command, search, or loop) with ?interrupt and roll back uncommitted
// changes.  It does nothing when the host is already idle, does not block, and
// may be called from any goroutine.
func (b *Bridge) Interrupt() {
	if b.Link.Idle() {
		return
	}
	select {
	case b.intr <- struct{}{}:
	default:
	}
}

func (b *Bridge) drainInterrupt() {
	for {
		select {
		case <-b.intr:
		default:
			return
		}
	}
}

// StopHost ends the host, which saves files with unwritten changes, and waits
// up to StopTimeout for it to finish.  It returns the host's exit status ("" if
// the host never ran) and whether it finished in time.  It may be called from
// any goroutine, and more than once.
func (b *Bridge) StopHost(errw io.Writer) (status string, finished bool) {
	b.hostMu.Lock()
	started := b.hostStarted
	if !b.hostStopped {
		b.hostStopped = true
		close(b.stop) // kills a shell command the host may be waiting for
		b.Link.Close()
	}
	b.hostMu.Unlock()
	if !started {
		return "", true
	}
	select {
	case <-b.hostDone:
		return b.hostStatus, true
	case <-time.After(StopTimeout):
		if errw != nil {
			fmt.Fprintf(errw, "gamgee: gave up waiting for unwritten changes to be saved\n")
		}
		return "", false
	}
}

// Shutdown stops the host, completes pending -E waits on a clean exit, and
// returns the process exit code (0 on clean exit, 1 otherwise).
func (b *Bridge) Shutdown(err error, errw io.Writer) int {
	status, finished := b.StopHost(errw)
	if !finished || err != nil || status != "" && status != "0" {
		return 1
	}
	if status == "0" {
		for _, w := range b.waits {
			if w.found {
				w.req.Done(w.err)
			}
		}
		b.waits = nil
	}
	return 0
}
