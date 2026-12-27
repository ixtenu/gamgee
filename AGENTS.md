# AGENTS.md

This file provides guidance to AI/LLM coding agents when working with code in
this repository.

Gamgee is a variant of the sam text editor, written in Go as a single
executable.  `README.md` describes it for users, `doc/gamgee.1` is its man page
(rendered for GitHub in `doc/gamgee.1.md`), `doc/howto.md` has recipes for
common editing tasks, `doc/scope.md` defines what is in and out of scope,
`doc/compat.md` records every known difference from plan9port's sam,
`doc/limitations.md` lists known limitations, and `TODO.md` lists planned work.

## Commands

The graphical interface is drawn with Gio, which requires cgo and system
libraries provided by `shell.nix`.  If `go build ./...` fails in `pkg-config`,
you are not inside the nix shell: either run the command via
`nix-shell --run '...'`, or pass `-tags nogui` (which omits `internal/gui` and
requires only Go, keeping the text-mode interface and line editor).

    nix-shell --run 'go build ./cmd/gamgee'            # GUI, TUI, and line editor
    nix-shell --run 'go vet ./... && go test ./...'
    go build -tags nogui ./cmd/gamgee                  # pure Go: TUI and line editor
    go vet -tags nogui ./... && go test -tags nogui ./...
    gofmt -l .                                         # should print nothing
    make install PREFIX=DIR                            # with the man page, desktop entry, and icon

Run the tests both ways before calling a change done: each build compiles files
that the other excludes.

Most tests use golden files, with one subtest per file named after the file:

    go test -tags nogui ./internal/core -run 'TestStream/NAME$'     # testdata/d, line-editor mode
    go test -tags nogui ./internal/core -run 'TestProto2/NAME$'     # testdata/r, recorded protocol
    go test -tags nogui ./internal/core -run 'TestGamgee/NAME$'     # testdata/g, Gamgee's own features
    go test -tags nogui ./internal/term -run 'TestScenario/NAME$'   # testdata/scenario
    go test -tags nogui ./internal/term -run 'TestRandomInput/17$'  # one seed of the random test
    nix-shell --run 'go test ./cmd/gamgee -run TestWindow'          # the program itself, under weston

    go test -tags nogui ./internal/term -run TestRandomInput -random-seeds 1500 -random-events 2000
    nix-shell --run 'go test ./internal/gui -run TestPaint -png DIR'   # save the images drawn by the paint test

`doc/compat.md` explains how to run the recorded cases against another sam
binary (`-oracle`).

### Golden files

- `internal/core/testdata/d` and `testdata/r` were recorded from plan9port's C
  sam.  They document sam's reference behavior; do not regenerate them to suit a
  change.  Because `-update` rewrites every case that runs, always pair it with
  `-run 'TestGamgee/NAME$'`.  When Gamgee changes a default that a recorded case
  asserts, add that case to `classicOptions` in `script_test.go` and document
  the difference in `doc/compat.md`.  When no option restores the behavior the
  case asserts, add it to `replacedCases` instead (so it runs only against an
  oracle) and add a same-named case to `testdata/g` asserting Gamgee's behavior.
- New host behavior gets a case in `testdata/g` (see the top comment of
  `internal/core/script_test.go` for the format).  Write the input sections, run
  with `-update`, and inspect the recorded output.
- New terminal behavior gets a scenario (see the comment above `TestScenario` in
  `internal/term/scenario_test.go` for the script commands).  Because
  `-update-scenarios` rewrites the expected screens with whatever the code
  produced, always inspect the diff.
- After changing how either side handles protocol messages, run
  `TestRandomInput` with the larger `-random-seeds` and `-random-events` values
  shown above.  It fails if either side panics or the two enter an infinite
  message exchange, though it does not verify that results are correct.

### Running the program

`./gamgee -d` runs the line editor on standard input and output, so it can be
scripted: `printf 'a\nhello\n.\n,p\n' | ./gamgee -d`.

Without `-d`, the program opens a window on the session's display and runs until
quit, so running it directly is not suitable for verifying a change.  Instead:

- To inspect rendering, run `TestPaint` with `-png DIR` and examine the
  generated PNG images.
- To test the full program (startup, the event loop, `-B`, signals, the close
  button, saving, and restoring saves), use `cmd/gamgee/window_test.go`.  These
  tests run the test binary as `gamgee` under a headless Wayland compositor
  (weston) and on X11 via Xwayland on that compositor; `nix-shell` provides
  both, and the tests are skipped if either is missing or `-short` is passed.
  The `editor` test helper can send sam commands over the `-B` socket (`send`),
  wait for them to finish (`sync`), launch another `gamgee` instance such as
  `-B` or `-E` (`start`), and wait for a file to be opened (`waitOpen`).  On
  X11, it can also trigger the close button the way a window manager does
  (`closeWindow`), using the minimal X11 client in `x11_test.go`—which can also
  read window properties and, via XTEST, move the pointer and press buttons
  (capabilities weston does not expose on Wayland).  On Wayland, `waylandProxy` in `wayland_test.go` proxies the compositor socket
  so tests can inject `xdg_toplevel.close` events (`closeWindow`) or withhold
  `wl_surface.frame` callbacks (`pauseFrames`, simulating a hidden window in
  `TestWindowHidden`).  Any change to how the program starts, exits, or saves
  should add a test there.

      nix-shell --run 'go test ./cmd/gamgee -run TestWindow -v'

  To reproduce the same setup manually inside the nix shell:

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

sam consists of two programs that exchange protocol messages: a host that edits
files and a terminal that displays them.  Gamgee keeps both halves and the
protocol, but runs them in a single process:

    core (host)   <-- T messages --   term (terminal)   <-- input --   gui (Gio), tui (tcell), or a test
    own goroutine --- H messages -->  state machine     --- Scene -->  gui, tui, or cells in tests

- `internal/core` is the host: the command language, files, undo, and shell
  commands.  In `-d` mode it runs alone.  It comes from `src/cmd/sam` on the
  `goport` branch of plan9port and is still C written in Go: all state lives in
  one `Sam` struct, errors are panics recovered by the command loop, and
  identifiers keep their C names.  Preserve that style inside `internal/core`;
  the recorded cases are what make changes to it safe.
- `internal/proto` defines the protocol messages, and `internal/link` carries
  them between the halves.  The link tracks when the host is idle, allowing
  tests to wait without sleeping.
- `internal/term` is the terminal: windows, menus, selection, typing, and the
  rasp (its partial copy of each file's text).  It draws nothing and never
  blocks.  Its methods (`Mouse`, `Key`, `HostData`, `Resize`, and so on) are
  called from a single goroutine and return immediately.  Where samterm used a
  blocking loop waiting on mouse events, Gamgee uses a mode object
  (`selectMode`, `menuMode`, `sweepMode`); where samterm blocked waiting on the
  host, Gamgee stores pending state that is completed when the response arrives
  (for example, `scrollby` and `scrolled`).  `Scene()` returns what should be on
  the screen.
- `internal/frame` lays out a single window's text.  It measures text via the
  `Measurer` interface, implemented in pixels by `internal/gui`'s font and in
  character cells by `internal/cells`.
- `internal/frontend` holds the display-independent host/terminal bridge shared
  by `internal/gui` and `internal/tui`: the protocol link, the `-B`/`-E` remote
  command server and file-close waiters, `open` dispatching, and host startup
  and shutdown.
- `internal/gui` is the only package that imports Gio.  It turns Gio events into
  calls on the terminal and paints the scene.  Every file in it starts with
  `//go:build !nogui`, as does `cmd/gamgee/gui.go`.
- `internal/tui` is the pure-Go text-mode front end built on `tcell/v3`.  It
  paints `Scene` via `internal/cells`'s wide-character grid (`WideMeasurer` and
  `RenderWith`), handles keyboard, mouse, bracketed paste, focus, resize, and
  OSC 52 clipboard events, and has no cgo dependency.
- `internal/cells` renders a scene as a grid of characters: unit-width cells
  (`Measurer`, `Render`) for scenario tests and terminal-width grapheme clusters
  (`WideMeasurer`, `RenderWith`) for `internal/tui`.
- `internal/desktop` holds the desktop entry and icon, which the `Makefile`
  installs.  The window takes its `app_id` and `WM_CLASS` from `desktop.ID`,
  which must match the desktop entry's file name.  On X11, the window sets its
  own icon from the PNGs (`internal/gui/icon_x11.go`); on Wayland, the
  compositor finds it through the desktop entry.

Key consequences:

- **A display bug is usually in `term`, not `gui`.**  Reproduce it as a scenario
  first; `trace on` in a script prints the protocol messages exchanged.
- **Protocol additions are opt-in.**  The terminal advertises supported
  extensions via `Tfeatures`, and the host sends new `H` messages only when
  asked, keeping the recorded protocol cases valid byte for byte.  Document new
  messages in the table at the end of `doc/compat.md`.
- **The GUI host saves periodically while running** (`internal/core/keep.go`,
  `rescue.Keeper`).  When `Config.SaveIdle` is set (GUI mode only), the host
  waits for terminal input with a read deadline (via the link's
  `SetReadDeadline`) and, when it expires, saves changed files under `running/`
  in the state directory.  Consequently, the host can be actively writing a save
  even after the link reports it idle.  Tests cover this in a synctest bubble
  (`keep_test.go`) or by watching the save files (`TestWindowKill`).
- **Options belong to the host.**  A file's options are layered from lowest to
  highest precedence: built-in defaults, the configuration file, `-o`,
  `.editorconfig`, and the `o` command.  The terminal learns the subset it needs
  (tab width, expand, and indent) from `Hoptions`.
- **Gio's event loop has quirks** that `gui.go` works around; preserve those
  workarounds.  `Window.Invalidate` does nothing unless the loop is waiting for
  an event, so `wake` and `kicker` repeat it until `serve` has run.  A hidden
  window receives no frame events, so `serve` runs on every event rather than
  only on frame events (`TestWindowHidden`).  Text is shaped one grapheme
  cluster at a time.  The scroll wheel reports different units on X11 and
  Wayland (`wheelLines`).

### Adding an option

- `internal/core/options.go`: update `Options`, `OptionSet` (its `toml` tag
  exposes the setting in the configuration file) and its helper methods,
  `ParseOptions`, `String`, and `editorconfigOptions` if EditorConfig defines a
  corresponding property.
- Update the `-o` help text in `internal/core/run.go`.
- Update `doc/config.example.toml` (which `TestExampleFile` checks against the
  built-in defaults), `doc/gamgee.1` (and regenerate `doc/gamgee.1.md`), and the
  options table in `README.md`.
- Update every golden test that prints `o`'s output: cases in `testdata/g` and
  expected strings in `cmd/gamgee/main_test.go`.
- If the terminal needs the option: add a flag to `Hoptions` (`internal/proto`),
  update `telloptions` in `internal/core`, and handle it in `Text` in
  `internal/term`.

### Adding a command for keys and chords

Add a constant and name in `internal/keys/keys.go` (and bind it in `Default()`
if it should be bound by default), implement its behavior in `command` in
`internal/term/typing.go`, and document it in `doc/config.example.toml`,
`doc/gamgee.1` (regenerating `doc/gamgee.1.md`), and the key table in
`README.md`.  Gio cannot deliver some keys; `doc/limitations.md` lists them.

## Documents to keep in step

- `README.md`: anything a user can see.
- `doc/gamgee.1` and `doc/gamgee.1.md`: the `gamgee(1)` man page (in `mdoc(7)`)
  and its GitHub-readable Markdown rendering.  Describe Gamgee in its own terms
  rather than as differences from sam, and verify edits with
  `man --warnings=all -l doc/gamgee.1 >/dev/null`.  Whenever `doc/gamgee.1` is
  updated, regenerate `doc/gamgee.1.md` with pandoc (3.6 or later, provided by
  `shell.nix`):

      nix-shell --run 'pandoc --from=mdoc --to=gfm-raw_html --lua-filter=doc/mdoc-gfm.lua doc/gamgee.1 -o doc/gamgee.1.md'

- `doc/compat.md`: every difference in behavior from plan9port's sam, and the
  protocol additions.
- `doc/limitations.md`: known limitations not planned to be changed.
- `doc/scope.md`: what is in and out of scope for Gamgee.
- `doc/howto.md`: recipes for common editing tasks using sam commands, external
  tools, and `config.toml` bindings.
- `doc/config.example.toml`: every setting, with its default.
- `TODO.md`: planned work, bugs, and missing features.  Add actionable items
  that we want to do; delete what you fix.

## Prose and comments

Follow these conventions in documentation, code comments, configuration and
build file comments, and test archive headers:

- Use American spellings (e.g., `color`, `behavior`, `canceled`).
- Use the serial (Oxford) comma.
- Put two spaces between sentences (except in `doc/gamgee.1.md`, which is
  generated by pandoc).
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
