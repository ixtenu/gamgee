# To do

Known bugs, missing features, and untested areas in Gamgee, listed from most to
least pressing.  [doc/compat.md](doc/compat.md) lists intentional differences
from sam.

Gamgee exists because one sam loses work and the other lacks modern
conveniences, so items are prioritized as follows: first, anything that can lose
or unexpectedly modify a file (along with tests to prove it does not); next,
issues that keep Gamgee from serving as an everyday Linux editor; then polish
and untested areas; and finally, other platforms, non-Latin scripts, and large
rewrites.  Each item ends with a rough effort estimate: small (under a day),
medium (a day or two), or large.  Add new items to the appropriate section with
a brief explanation of why they belong there.

## When convenient

- **Running `gamgee -E` from one of the editor's own shell commands deadlocks**,
  such as when `!git commit` invokes `$EDITOR`: the host waits for the shell
  command to finish before running the `B` command sent by `-E`, while the shell
  command waits for `-E` to exit.  Closing the window twice terminates the
  session and saves unwritten changes for the next session.  Instead, `-E` could
  launch its own editor window (just as it does when no Gamgee is running) if it
  could detect that the target editor is waiting on it: for example, the host
  could pass a unique token in each shell command's environment and tell the
  window which token it is waiting on, and `-E` could send that token with its
  request.  Small to medium.
- **On X11, losing the display skips the shutdown save.**  Xlib's default I/O
  error handler terminates the process immediately when the X server connection
  breaks, and Gio does not override it: killing Xwayland under an editor in the
  window tests terminates it with `"X connection to :2 broken"`.  The next
  session still restores the periodic `running` save, so only the last two
  seconds or so of edits are lost (just as when the process is killed).  On
  Wayland, Gio delivers a `DestroyEvent` and the host saves
  (`TestWindowLostDisplay`).  Installing an Xlib I/O error handler via cgo could
  let the host save before exiting; the fix should add an X11 test alongside the
  Wayland one.  Medium.
- **Forced shutdown waits thirty seconds when the host is busy with a non-shell
  operation** (such as a long `x` loop or search).  If the close button is
  pressed a second time before the host responds to the first, or a termination
  signal arrives, Gamgee waits up to `stopTimeout` (in `internal/gui/gui.go`)
  and then exits without performing a shutdown save.  The next session restores
  the last periodic `running` save, which reflects the state before the host
  became busy (since periodic saves happen only while waiting for input from the
  terminal).  Shell commands do not cause this delay because Gamgee kills them
  along with the pipes to any child processes.  Long-running loops and searches
  could periodically check a cancellation flag and stop early.  Medium.
- **In line-editor mode (`-d`), signals terminate Gamgee without saving**, and
  periodic saving is disabled.  Only the graphical front end handles termination
  signals, and only its host uses a read deadline to wake up and save while
  idle.  Line-editor mode is mostly used in repeatable scripts, so this is lower
  priority.  Small for signal handling.
- **Protocol additions lack dedicated tests in `internal/core`.**  `Hoptions`
  and the snarf messages are currently exercised only through the terminal
  scenario tests.  Small.
- **A menu shifted to fit on screen still highlights the last-used item** even
  though it is no longer under the pointer, so releasing the button without
  moving selects it anyway.  sam warps the pointer onto that item, which Wayland
  clients cannot do.  We need to decide whether a shifted menu should start with
  no item selected instead; it probably should, since a quick click can
  currently trigger `close` or `write` from the button 3 menu when neither item
  is under the pointer.  Small once decided.
- **Text pasted from the system clipboard retains CR characters**, so text
  copied from applications that place CR LF on the clipboard displays stray CRs.
  Currently only file reads convert line endings; the terminal could normalize
  them on paste as well.  Small.
- **Non-UTF-8 raw bytes cannot be searched for.**  They are displayed as �, but
  searching for � matches only literal U+FFFD characters.  Making � in a pattern
  also match preserved raw bytes would solve this.  Small.
- **Non-UTF-8 file names cannot be opened.**  Invalid bytes in a file name are
  converted to U+FFFD, so the original file is not found and `w` creates a new
  file under the mangled name.  Raw runes could represent file names just as
  they represent buffer text, but file names are converted to Go strings in many
  places.  Medium.
- **Rendering performance has not been measured.**  Every frame repaints the
  entire window.  Optimization is needed only if profiling shows it is slow.
  Small to measure.
- **Configuring a font that is not installed produces no warning**; Gamgee
  silently falls back to another font.  The exact fallback behavior has not been
  investigated yet.  Once detected, the warning should be reported in the
  command window.  Small.
- **Input methods (IMEs) and dead keys have not been tested.**  These are
  essential for users who type characters not directly on their keyboard layout.
  Small to test.
- **`{ cmd = "..." }` key bindings echo their command in the command window**
  because they currently behave like `send`.  Executing a command without
  inserting it into the command window requires a new protocol message to the
  host.  The issue is purely visual.  Medium.
- **The terminal has not been cross-checked against another samterm.**  Its
  existing scenarios were written specifically for Gamgee.  plan9port's Go port
  includes roughly 180 scripted samterm test cases with image-based expected
  outputs that could be adapted.  These would catch incorrect display results,
  which `TestRandomInput` does not check (it catches only panics and infinite
  protocol loops), though adapting them is the largest task in this section.
  Large.

## Later

- **Wayland close requests are tested only manually.**  Under KDE Plasma,
  closing the window behaves like `q`.  Headless weston provides no way to
  trigger a close request; the Wayland close event reaches the same handler as
  the X11 close button, which `TestWindowCloseX11` exercises.  Running sway
  headless (`WLR_BACKENDS=headless`) and sending `swaymsg kill` might enable an
  automated Wayland test.
- **On Wayland, the window has an icon only when the desktop entry is
  installed.**  The compositor looks up the icon via the desktop entry matching
  the window's `app_id`.  The staging `xdg-toplevel-icon-v1` protocol allows a
  client to supply its own icon (as on X11); KWin supports it, while GNOME does
  not.  Gio does not implement this protocol, but it exposes the `xdg_toplevel`
  handle via `app.WaylandViewEvent`, so supporting it would require generated
  Wayland protocol bindings, a dedicated event queue on Gio's connection, and
  passing the icon in a shared-memory buffer.  Medium.
- **The application icon is a placeholder**: `"gg"` generated by
  `internal/desktop/mkicon.go`.  Replacing it requires supplying a real
  `gamgee.svg` and sized `gamgee-N.png` files, then removing `mkicon.go` and its
  `go:generate` directive.  Small once artwork is available.
- **Buffered typing not yet sent to the host is excluded from rescue saves**,
  both periodic and at shutdown.  The terminal flushes typed text at every
  newline, after 100 characters, and before any other protocol message, so at
  most part of a single line can be lost.
- **Scrolling up through unloaded text counts logical file lines rather than
  wrapped display rows**, so wrapped lines scroll faster there than in loaded
  text.  (Scrollbar button 1 always counts logical lines too.)  Only the scroll
  distance is affected.
- **Standalone CR line endings** (from classic Mac OS) are not recognized: the
  entire file is read as a single line containing literal CR characters.  Such
  files are rare today.  Small.
- **Up and Down count every non-tab character as one column**, so in
  proportional fonts—or with double-width CJK characters in a monospaced
  font—the cursor drifts horizontally instead of moving straight down.
  Measuring column offsets using font metrics (as `internal/frame` does) would
  fix both cases, though wrapped lines restart their tab stops on each visual
  row.  Small to medium.
- **Bindings that insert literal characters cannot be configured in
  `config.toml`.**  Return, Control-J, and Control-Tab insert characters via
  built-in bindings, and there is no configuration syntax to define additional
  character-inserting bindings.  Those three cover the common cases.
- **Scroll-wheel speed on Wayland relies on a heuristic.**  Gio reports scroll
  distances rather than discrete notches, and the distance per notch varies by
  compositor.  Gamgee treats the smallest round distance it observes as one
  notch, derived from Gio's source code for the two known values (100 and 150)
  rather than verified across compositors.  The wheel has worked without issue
  on Wayland so far; revisit this if a compositor breaks the heuristic.
- **Insert, F13 and above, the Super key, and non-ASCII keys cannot be bound**
  because Gio does not report them usefully.  Fixing this would require changes
  to Gio.
- **The X11/Wayland primary selection** (select to copy, middle-click to paste
  between applications) is not supported because Gio exposes only the clipboard.
  Supporting it would require modifying Gio or shelling out to `wl-paste` and
  `xclip`.
- **Text is shaped and drawn one character at a time.**  While disabling
  ligatures is intentional, this also places combining marks beside rather than
  over their base letters, prevents cursive joining in Arabic and Indic scripts,
  and omits right-to-left layout.  Because `internal/frame` also measures one
  character at a time, fixing this is a major change; supporting combining marks
  would be the easiest part.  Large.
- **Each file's buffer is stored as a single slice of runes**, so editing a very
  large file copies much of the slice on every edit.  Benchmark this alongside
  rendering speed before replacing it (e.g., open a 100 MB file and type in it).
  Periodic saving also writes each modified file in full synchronously on the
  host's goroutine: under 50 ms for 100 MB on an SSD, but a slow disk could
  stall the host whenever the user pauses.  Large.
- **The host is essentially C written in Go**: all state lives in one struct,
  errors are handled via panics, and identifiers retain their C names.  The
  original plan was to refactor it incrementally under test coverage (starting
  with the regular-expression engine), though so far only areas touched by new
  features have been restructured.  This is not a standalone task; continue
  refactoring incrementally as new features touch the code.
- **deadpixi sam's command-language additions are not implemented**,
  specifically `P` and fuzzy matching in `b`.  Reprioritize them if they are
  missed in daily use.
- **Windows and macOS are not supported.**  The host's file I/O targets Unix
  (`internal/core/io_unix.go`), and the GUI code has only been run on Linux
  under Wayland and X11.  Large.
- **A text-mode front end.**  `internal/cells` already renders the display to a
  character grid for tests; a text-mode front end would also need input handling
  and wide-character support.  Large.

## Before publishing

- `LICENSE` has no copyright line for Gamgee's own author.  Small, but only the
  author can write it.
