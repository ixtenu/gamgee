# AGENTS.md

This file provides guidance to AI/LLM coding agents when working with code in
this repository.

Gamgee is a variant of the sam text editor, written in Go as one executable.
`README.md` describes it for a user, `doc/compat.md` records every known
difference from plan9port's sam, and `TODO.md` lists what is known to be wrong
or missing.

## Commands

The graphical interface is drawn with Gio, which needs cgo and system libraries
that `shell.nix` provides.  If `go build ./...` fails in `pkg-config`, the shell
is not the nix shell: either run the command through `nix-shell --run '...'`, or
pass `-tags nogui`, which leaves out `internal/gui` and needs nothing but Go.

    nix-shell --run 'go build ./cmd/gamgee'            # with the interface
    nix-shell --run 'go vet ./... && go test ./...'
    go build -tags nogui ./cmd/gamgee                  # line editor only
    go vet -tags nogui ./... && go test -tags nogui ./...
    gofmt -l .                                         # should print nothing
    make install PREFIX=DIR                            # with the desktop entry and icon

Run the tests both ways before calling a change done: each build compiles files
the other leaves out.

Most tests are golden files, one subtest per file, named after it:

    go test -tags nogui ./internal/core -run 'TestStream/NAME$'     # testdata/d, line-editor mode
    go test -tags nogui ./internal/core -run 'TestProto2/NAME$'     # testdata/r, recorded protocol
    go test -tags nogui ./internal/core -run 'TestGamgee/NAME$'     # testdata/g, Gamgee's own features
    go test -tags nogui ./internal/term -run 'TestScenario/NAME$'   # testdata/scenario
    go test -tags nogui ./internal/term -run 'TestRandomInput/17$'  # one seed of the random test
    nix-shell --run 'go test ./cmd/gamgee -run TestWindow'          # the program itself, under weston

    go test -tags nogui ./internal/term -run TestRandomInput -random-seeds 1500 -random-events 2000
    nix-shell --run 'go test ./internal/gui -run TestPaint -png DIR'   # save what the drawing test draws

`doc/compat.md` says how to run the recorded cases against another sam
(`-oracle`).

### Golden files

- `internal/core/testdata/d` and `testdata/r` were recorded from plan9port's C
  sam.  They say what sam does; do not regenerate them to suit a change.
  `-update` rewrites whatever cases run, so always give it with
  `-run 'TestGamgee/NAME$'`.  When Gamgee changes a default that a recorded case
  asserts, add the case to `classicOptions` in `script_test.go` and record the
  difference in `doc/compat.md`.  When no option restores what the case asserts,
  list it in `replacedCases` instead, which runs it only against an oracle, and
  give `testdata/g` a case of the same name that asserts what Gamgee does.
- New host behavior gets a case in `testdata/g`.  The comment at the top of
  `internal/core/script_test.go` gives the format.  Write the input sections,
  run with `-update`, then read what was recorded.
- New terminal behavior gets a scenario.  The comment above `TestScenario` in
  `internal/term/scenario_test.go` lists the script commands.
  `-update-scenarios` rewrites the expected screens with whatever the code drew,
  so read the diff.
- After changing how either side handles messages, run `TestRandomInput` with
  the larger numbers above.  It fails if either side panics or the two never
  stop exchanging messages.  It does not check that results are right.

### Running the program

`./gamgee -d` is the line editor on standard input and output, so it can be
scripted: `printf 'a\nhello\n.\n,p\n' | ./gamgee -d`.

Without `-d` the program opens a window on the session's display and runs until
it is quit, so it is not a way to check a change.  Instead:

- For how things are painted, run `TestPaint` with `-png DIR` and look at the
  pictures.
- For the real program (start-up, the event loop, `-B`, signals, the close
  button, saving, and opening saves), use the tests in
  `cmd/gamgee/window_test.go`.  They run the test binary as gamgee under a
  headless Wayland compositor, weston, and on X11 under Xwayland on that
  compositor; the nix shell has both, and without them, or with `-short`, the
  tests are skipped.  An `editor` there takes any sam commands through the
  socket `-B` uses (`send`), waits until they have run (`sync`), and on X11 has
  its close button pressed as a window manager presses it (`closeWindow`, with
  the little X11 client in `x11_test.go`, which also reads the window's
  properties and, through XTEST, moves the pointer and presses its buttons; the
  compositor offers no way to do that on Wayland).  It can run another gamgee
  beside it, as `-B` or `-E` is run (`start`), and wait until that one has had a
  file opened (`waitOpen`).  A change to how the program starts, ends, or saves
  gets a test there.

      nix-shell --run 'go test ./cmd/gamgee -run TestWindow -v'

  The compositor asks for frames while its output is awake.  Started with
  `--idle-time=N` it puts the output to sleep after N seconds and logs
  `entering sleep mode`; from then on it asks for no frames, as for a hidden
  window (`TestWindowHidden`).

  To try something by hand, the same set-up as a script, in the nix shell:

      export XDG_RUNTIME_DIR=$(mktemp -d /tmp/ggXXXXXX)   # a socket's path must be short
      unset DISPLAY GAMGEE_SOCKET
      weston --backend=headless --socket=wl-gg --idle-time=0 --no-config >/dev/null 2>&1 &
      sleep 2
      WAYLAND_DISPLAY=wl-gg ./gamgee a.txt 2>gamgee.err &
      sleep 2
      ./gamgee -B b.txt:2        # exits 0 if the running editor took it
      kill %2 %1; rm -rf "$XDG_RUNTIME_DIR"

  For X11, start `WAYLAND_DISPLAY=wl-gg Xwayland :77 &` and run the editor with
  `DISPLAY=:77` and `WAYLAND_DISPLAY` unset.

## Architecture

sam is two programs, a host that edits and a terminal that displays, which
exchange messages.  Gamgee keeps both halves and the messages but runs them in
one process:

    core (host)   <-- T messages --   term (terminal)   <-- input --   gui (Gio), or a test
    own goroutine --- H messages -->  state machine     --- Scene -->  gui, or cells in tests

- `internal/core` is the host: the command language, files, undo, shell
  commands.  In `-d` mode it runs alone.  It comes from `src/cmd/sam` on the
  `goport` branch of plan9port and is still C written in Go: all state is in one
  `Sam` struct, errors are panics that the command loop recovers, and the names
  are the C's.  Keep to that style inside it; the recorded cases are what make
  changes to it safe.
- `internal/proto` defines the messages, and `internal/link` carries them
  between the halves.  The link knows when the host is idle, which is how tests
  wait without sleeping.
- `internal/term` is the terminal: windows, menus, selection, typing, and the
  rasp, its partial copy of each file's text.  It draws nothing and never
  blocks.  Its methods (`Mouse`, `Key`, `HostData`, `Resize`, and so on) are
  called from one goroutine and return at once.  Where samterm had a loop
  waiting on the mouse there is a mode object (`selectMode`, `menuMode`,
  `sweepMode`), and where it waited on the host there is state that the answer
  completes later (`scrollby` and `scrolled` are an example).  `Scene()` returns
  what should be on the screen.
- `internal/frame` lays out one window's text.  It measures through the
  `Measurer` interface, which the interface's font implements in pixels and
  `internal/cells` implements in character cells.
- `internal/gui` is the only package that imports Gio.  It turns Gio's events
  into calls on the terminal and paints the scene.  Every file in it starts with
  `//go:build !nogui`, as does `cmd/gamgee/gui.go`.
- `internal/cells` paints a scene as a grid of characters.  The scenario tests
  compare those grids, so the terminal is tested against the real host with no
  display.
- `internal/desktop` holds the desktop entry and the icon, which the `Makefile`
  installs.  The window takes its app_id and WM_CLASS from `desktop.ID`, which
  the entry's name must match, and on X11 sets its own icon from the PNGs
  (`internal/gui/icon_x11.go`); on Wayland the compositor finds it through the
  entry.

What follows from that:

- **A fault in the display is usually in `term`, not `gui`.**  Reproduce it as a
  scenario first; `trace on` in a script prints the messages exchanged.
- **Additions to the protocol are opt-in.**  The terminal says what it
  understands with `Tfeatures`, and the host sends a new H message only if
  asked, so the recorded protocol cases stay valid byte for byte.  List new
  messages in the table at the end of `doc/compat.md`.
- **The window's host saves as it goes** (`internal/core/keep.go`,
  `rescue.Keeper`).  With `Config.SaveIdle` set, which only the window sets, the
  host waits for the terminal with a read deadline (the link's
  `SetReadDeadline`) and, when it passes, saves the changed files under
  `running/` in the state directory, so it can be at work while the link has
  reported it idle.  Tests of it run in a synctest bubble (`keep_test.go`) or
  watch the files (`TestWindowKill`).
- **Options belong to the host.**  A file's options come from, weakest first:
  built-in defaults, the configuration file, `-o`, `.editorconfig`, the `o`
  command.  The terminal learns the ones it needs (tab width, expand, indent)
  from `Hoptions`.
- **Gio's event loop has traps** that `gui.go` works around; keep the
  workarounds.  `Window.Invalidate` does nothing unless the loop is waiting, so
  `wake` and `kicker` repeat it until `serve` has run.  A hidden window gets no
  frame events, so `serve` runs on every event, not only frames
  (`TestWindowHidden`).  Text is shaped one character at a time.  The wheel
  reports different units on X11 and Wayland (`wheelLines`).

### Adding an option

- `internal/core/options.go`: `Options`, `OptionSet` (its `toml` tag is what
  puts it in the configuration file) and the methods beside them,
  `ParseOptions`, `String`, and `editorconfigOptions` if EditorConfig has a
  property for it.
- The help text of `-o` in `internal/core/run.go`.
- `doc/config.example.toml`, which `TestExampleFile` holds to the built-in
  defaults, and the table in `README.md`.
- Every golden that prints `o`'s output changes: cases in `testdata/g`, and
  strings in `cmd/gamgee/main_test.go`.
- If the terminal needs it: a flag in `Hoptions` (`internal/proto`),
  `telloptions` in core, and `Text` in `internal/term`.

### Adding a command for keys and chords

A constant and a name in `internal/keys/keys.go` (and `Default()` if it is bound
by default), its effect in `command` in `internal/term/typing.go`, then
`doc/config.example.toml` and the key table in `README.md`.  Gio cannot deliver
some keys; `TODO.md` lists them.

## Documents to keep in step

- `README.md`: anything a user can see.
- `doc/compat.md`: every difference in behavior from plan9port's sam, and the
  protocol additions.
- `doc/config.example.toml`: every setting, with its default.
- `TODO.md`: known problems.  Add what you find and do not fix; delete what you
  fix.

## Prose and comments

Follow these conventions in documentation, code comments, configuration and
build file comments, and test archive headers:

- Use American spellings (e.g., `color`, `behavior`, `canceled`).
- Use the serial (Oxford) comma.
- Put two spaces between sentences.
- Wrap lines greedily at 80 columns, counting a tab stop every 8 columns.
  Exceptions: you may wrap early to keep an inline command intact on one line,
  and you do not need to wrap end-of-line comments that follow code, compiler
  directives, or formatted tables and code blocks.

## Commit messages

- Prefix commits specific to a component with its subsystem name, as in Linux:
  e.g., `core:`, `term:`, `doc:`, or combined as `core,term:`.  This prefix is
  optional and can be omitted for commits that touch many components.
- Follow the 50/72 rule: keep the title line within a 50-column soft limit,
  separate it from the body with a blank line, and wrap the body at 72 columns.
  The 72-column limit applies only to prose; code and program output may use
  longer lines.
- Coding agents should add a `Co-Authored-By:` trailer to commit messages they
  author, using the model's own name and email address (e.g.,
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`).
