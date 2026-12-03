# To do

What is known to be wrong, missing or unproven in Gamgee, so that it is not
forgotten. Roughly in order of how much each matters within its section.
[doc/compat.md](doc/compat.md) lists the differences from sam that are meant.

## Losing work

- **Nothing is saved when the process is killed outright**: SIGKILL, the
  out-of-memory killer, a power cut. Saving happens only as the editor ends;
  there is no saving as one goes.
- **A host that is busy, other than with a shell command, is waited for
  thirty seconds** when the window closes or a signal arrives (`stopTimeout`
  in `internal/gui/gui.go`), and then nothing is saved. A long `x` loop or
  search is enough. A shell command is killed, along with the pipes to
  anything it started, so it does not hold the host up.
- **In line-editor mode (`-d`) a signal still ends gamgee without saving.**
  Only the window handles signals.
- **On X11, losing the display probably saves nothing.** Xlib's default
  handler exits the process when the connection to the X server breaks, and
  Gio installs no other. Untested. On Wayland Gio sends a `DestroyEvent` and
  the host saves.
- **Closing the window is a crash.** The close button should do what `q`
  does: refuse, with a message, while files have unsaved changes. Gio sends
  a `ClosingEvent` before the window goes; whether closing can be refused
  from there has not been tried.
- **Text typed but not yet sent to the host is not in a crash save.** The
  terminal passes typing on at each newline, after a hundred characters, and
  before any other message, so that much is at stake.
- **Files that are not valid UTF-8 are changed by writing them.** As in sam,
  NUL bytes and incomplete characters are dropped when a file is read, with a
  warning, and so are missing when it is written.

## Editing

- **File names with spaces.** `B`, `b`, `e`, `f` and the rest split names at
  spaces and have no quoting, so such files cannot be opened from the command
  line of the editor, by `open`, or by `gamgee -B`. deadpixi's sam accepts a
  backslash before a space.
- **`{ cmd = "..." }` bindings show their command.** They behave as `send`.
  Running a command without typing it into the command window needs a new
  message to the host.
- **EditorConfig is only partly honoured.** `insert_final_newline` and
  `charset` are ignored, as is `end_of_line = cr`, and `indent_size` and
  `tab_width` are folded into the one `tab` option.
- **Undoing `e` keeps the line endings of the file `e` read.** The `crlf`
  that reading sets is not part of the undo log, so after `e other` and `u`
  the first file would be written with `other`'s line endings. (`w` warns
  first that the file on disk has changed, since the disk version is not
  undone either.)
- **Text pasted from the system clipboard keeps its CRs**, so text copied
  from a program that puts CR LF on the clipboard shows them. Only reading
  files converts line endings; the terminal could do the same on paste.
- **Lines that end in CR alone**, as on old Macs, are not recognised: the
  file reads as one line with CRs in it.
- **Keys that type cannot be bound in the configuration file.** Return,
  Control-J and Control-Tab insert a character through built-in bindings;
  there is no syntax for adding more.
- **`gamgee -B` cannot be `$EDITOR`.** It returns at once, and programs such
  as git wait for the editor to finish. It needs a form that waits until the
  file's window is closed.
- **Up and Down count characters, not columns**, so the cursor drifts across
  lines that hold tabs.
- **Scrolling up through text that has not been loaded counts lines of the
  file**, not rows of the window, so wrapped lines scroll faster there than
  elsewhere. The scroll bar's button 1 always does.

## The window

- **What `open` cannot open is reported only on standard error**, which
  nobody sees when the editor was started from a desktop. It belongs in the
  command window.
- **A menu that had to be shifted to fit the screen** still highlights the
  item last used, though it is no longer under the pointer, and releasing the
  button without moving chooses it. sam moves the pointer there; a Wayland
  client cannot. Decide whether such a menu should start with nothing chosen.
- **The speed of the wheel on Wayland is a guess.** Gio reports a distance,
  not notches, and the distance for a notch differs between compositors. The
  editor takes the smallest round distance it has seen to be one notch. That
  is worked out from Gio's source for the two cases known, 100 and 150; it
  has not been confirmed on a compositor.
- **Text is drawn one character at a time.** No ligatures (meant), but also
  combining marks beside rather than on their letters, no joining in Arabic
  or Indic scripts, and no right-to-left text.
- **A font named in the configuration file that is not installed** draws no
  complaint; some other font is used. What exactly happens has not been
  looked at.
- **Fractional display scales** are rounded for borders and margins, and a
  change of scale while running (moving to another monitor) is untested.
- **Drawing speed has not been measured.** Every frame repaints everything.
- **The primary selection** (select to copy, middle button to paste between
  programs) is not supported; Gio offers only the clipboard.
- **Insert, F13 and above, the Super key and keys outside ASCII** cannot be
  bound; Gio does not report them usefully.
- **Input methods and dead keys** have not been tried.

## Platforms

- **Windows and macOS do not build.** The host's file handling is written
  for Unix (`internal/core/io_unix.go`), and the window code has only been
  run on Linux, under Wayland and X11.
- **A text-mode front end.** `internal/cells` already draws the display in
  characters for the tests; a terminal front end would need input handling
  and wide characters.

## Tests

- **The real program is not tested automatically.** It was run by hand under
  a headless Wayland compositor (`weston --backend=headless`), driving it
  through the `-B` socket; that found two bugs. Saving on SIGHUP, SIGINT and
  SIGTERM, and opening the saves again, were checked the same way. Make it a
  script in the repository. Nothing automatic runs under X11, and closing the
  window from the window system has not been tried since saves moved out of
  `sam.save`.
- **The protocol additions have no cases of their own in `internal/core`.**
  `Hoptions`, `Tcheckdisk` and the snarf messages are exercised only through
  the terminal's scenarios.
- **The terminal has not been compared with another samterm.** Its scenarios
  were written for it. plan9port's Go port has about 180 scripted cases for
  its samterm, with pictures as the expected results, that could be adapted.

## The code

- **The host is C written in Go**: one struct for all state, panics for
  errors, names from the C. The plan was to restructure it step by step under
  the tests (the regular expression engine first); only what new features
  touched has been.
- **Text is one slice of runes per file.** Editing a very large file copies
  much of it for each change.
- **deadpixi's additions to the command language** are absent: `P`, fuzzy
  matching in `b`.

## Housekeeping

- `LICENSE` has no copyright line for Gamgee's own author.
- The module path `github.com/ixtenu/gamgee` and the name itself are
  provisional.
