# To do

What is known to be wrong, missing or unproven in Gamgee, so that it is not
forgotten, most pressing first. [doc/compat.md](doc/compat.md) lists the
differences from sam that are meant.

Gamgee exists because one sam loses work and the other lacks conveniences,
so the order is: anything that can lose a file or change it unasked, with
the tests that would show it does not; then what keeps Gamgee from being an
everyday editor on Linux; then polish, and things nobody has checked yet;
last, other platforms, other scripts and large rewrites. Each item ends with
a guess at the work: small (under a day), medium (a day or two) or large.
New items go in the section that fits, with a word on why.

## Next

- **Closing the window is a crash.** The close button should do what `q`
  does: refuse, with a message, while files have unsaved changes. Gio v0.10.3
  allows it: on Wayland and X11 a `ClosingEvent` comes before the window
  goes, and the window stays if `Abort` is called while handling it. The
  terminal knows which files are changed from `Hdirty` and `Hclean`, so it
  can decide there and then. The close button is in daily use, and this is
  the cheapest fix of real value on the list. Small.
- **Files that are not valid UTF-8 are changed by writing them, without
  warning.** Each byte that is not part of a valid character, a character
  cut short at the end of the file included, becomes U+FFFD when the file is
  read and is written as that; NUL bytes are dropped. Only the NULs draw a
  warning, so a Latin-1 file that is opened, edited and written loses every
  accented letter, with nothing said beyond the replacement characters in the
  text. sam does the same. A warning when such bytes are read should come
  first. Keeping the bytes means mapping each to a code point that cannot
  otherwise occur and back again on writing, as Python's `surrogateescape`
  does. Small for the warning, medium to keep the bytes.
- **The real program is not tested automatically.** It was run by hand under
  a headless Wayland compositor (`weston --backend=headless`), driving it
  through the `-B` socket; that found two bugs. Saving on SIGHUP, SIGINT and
  SIGTERM, and opening the saves again, were checked the same way. Make it a
  script in the repository. Nothing automatic runs under X11, and closing the
  window from the window system has not been tried since saves moved out of
  `sam.save`. The code that saves work is the riskiest in the program and is
  checked only by hand, and the item below, and the others about losing
  work, each need such a test. The steps are in `AGENTS.md`. Medium.
- **Nothing is saved when the process is killed outright**: SIGKILL, the
  out-of-memory killer, a power cut. Saving happens only as the editor ends;
  there is no saving as one goes. This is the largest gap left. Writing
  changed files to the state directory, in the form the saves already take,
  whenever the host has been idle for a few seconds would close it, and would
  turn the thirty-second wait, the lost X11 display and `-d`'s signals (all
  below) from losing everything into losing the last few seconds. Medium to
  large.

## Soon

- **Undoing `e` keeps the line endings of the file `e` read.** The `crlf`
  that reading sets is not part of the undo log, so after `e other` and `u`
  the first file would be written with `other`'s line endings. (`w` warns
  first that the file on disk has changed, since the disk version is not
  undone either.) Rare, but when it happens every line ending in the file
  changes, and logging `crlf` with the rest is little work. Small.
- **On X11, losing the display probably saves nothing.** Xlib's default
  handler exits the process when the connection to the X server breaks, and
  Gio installs no other. Untested. On Wayland Gio sends a `DestroyEvent` and
  the host saves. X11 is one of the two platforms in use. Confirm it first by
  killing a nested X server (Xephyr or Xvfb) under the editor; if it is so,
  an I/O error handler installed through cgo could have the host save before
  the process ends. Medium.
- **`gamgee -B` cannot be `$EDITOR`.** It returns at once, and programs such
  as git wait for the editor to finish. It needs a form that waits until the
  file's window is closed. The largest gap for daily use: commit messages,
  `crontab -e`, `sudoedit`. Until then plain `gamgee`, which opens a window
  of its own and waits, will do. Medium.
- **File names with spaces.** `B`, `b`, `e`, `f` and the rest split names at
  spaces and have no quoting, so such files cannot be opened from the command
  line of the editor, by `open`, or by `gamgee -B`. deadpixi's sam accepts a
  backslash before a space; that would do for the command line, and `-B` and
  `open` would then add the backslashes when they build commands. Small to
  medium.
- **Up and Down count characters, not columns**, so the cursor drifts across
  lines that hold tabs. Felt all the time in code indented with tabs, Go
  among it. Small to medium.
- **What `open` cannot open is reported only on standard error**, which
  nobody sees when the editor was started from a desktop. It belongs in the
  command window. Small.

## When convenient

- **A host that is busy, other than with a shell command, is waited for
  thirty seconds** when the window closes or a signal arrives (`stopTimeout`
  in `internal/gui/gui.go`), and then nothing is saved. A long `x` loop or
  search is enough. A shell command is killed, along with the pipes to
  anything it started, so it does not hold the host up. Once there is saving
  as one goes, only the last few seconds are at stake; to end it outright,
  loops and searches could check a flag and stop. Medium.
- **In line-editor mode (`-d`) a signal still ends gamgee without saving.**
  Only the window handles signals. Line-editor mode is mostly run from
  scripts, which can be run again. Small.
- **The protocol additions have no cases of their own in `internal/core`.**
  `Hoptions`, `Tcheckdisk` and the snarf messages are exercised only through
  the terminal's scenarios. Small.
- **A menu that had to be shifted to fit the screen** still highlights the
  item last used, though it is no longer under the pointer, and releasing the
  button without moving chooses it. sam moves the pointer there; a Wayland
  client cannot. Decide whether such a menu should start with nothing chosen.
  It probably should: as it is, a click can choose `close` or `write` from
  the button-3 menu with neither under the pointer. Small once decided.
- **EditorConfig is only partly honoured.** `insert_final_newline` and
  `charset` are ignored, as is `end_of_line = cr`, and `indent_size` and
  `tab_width` are folded into the one `tab` option. `insert_final_newline` is
  set in many projects and is the part worth doing; `charset` waits on the
  UTF-8 item above, and `cr` on the one about CR alone below. Small for
  `insert_final_newline`, medium for splitting `tab`.
- **Text pasted from the system clipboard keeps its CRs**, so text copied
  from a program that puts CR LF on the clipboard shows them. Only reading
  files converts line endings; the terminal could do the same on paste.
  Small.
- **Drawing speed has not been measured.** Every frame repaints everything.
  There is work here only if it proves slow, which measuring would show.
  Small to measure.
- **A font named in the configuration file that is not installed** draws no
  complaint; some other font is used. What exactly happens has not been
  looked at. The complaint, once there is one, belongs in the command window.
  Small.
- **Input methods and dead keys** have not been tried. They matter to anyone
  who types letters their keyboard does not have. Small to try.
- **Fractional display scales** are rounded for borders and margins, and a
  change of scale while running (moving to another monitor) is untested.
  Small to try.
- **`{ cmd = "..." }` bindings show their command.** They behave as `send`.
  Running a command without typing it into the command window needs a new
  message to the host. Only how it looks is wrong. Medium.
- **The terminal has not been compared with another samterm.** Its scenarios
  were written for it. plan9port's Go port has about 180 scripted cases for
  its samterm, with pictures as the expected results, that could be adapted.
  They would catch wrong results, which the random test does not look for (it
  fails only on panics and on exchanges that never end), but this is the
  largest job in the section. Large.

## Later

- **Text typed but not yet sent to the host is not in a crash save.** The
  terminal passes typing on at each newline, after a hundred characters, and
  before any other message, so that much is at stake: part of one line at
  most.
- **Scrolling up through text that has not been loaded counts lines of the
  file**, not rows of the window, so wrapped lines scroll faster there than
  elsewhere. The scroll bar's button 1 always does. Only the speed is off.
- **Lines that end in CR alone**, as on old Macs, are not recognised: the
  file reads as one line with CRs in it. Such files are rare now. Small.
- **Keys that type cannot be bound in the configuration file.** Return,
  Control-J and Control-Tab insert a character through built-in bindings;
  there is no syntax for adding more. Those three cover the usual needs.
- **The speed of the wheel on Wayland is a guess.** Gio reports a distance,
  not notches, and the distance for a notch differs between compositors. The
  editor takes the smallest round distance it has seen to be one notch. That
  is worked out from Gio's source for the two cases known, 100 and 150; it
  has not been confirmed on a compositor. The wheel has been used on Wayland
  without trouble; look again if a compositor shows the guess wrong.
- **Insert, F13 and above, the Super key and keys outside ASCII** cannot be
  bound; Gio does not report them usefully. Only a change to Gio would help.
- **The primary selection** (select to copy, middle button to paste between
  programs) is not supported; Gio offers only the clipboard. It would take a
  change to Gio, or calling out to `wl-paste` and `xclip`.
- **Text is drawn one character at a time.** No ligatures (meant), but also
  combining marks beside rather than on their letters, no joining in Arabic
  or Indic scripts, and no right-to-left text. `internal/frame` measures one
  character at a time too, so this is a large change; combining marks would
  be the cheapest part. Large.
- **Text is one slice of runes per file.** Editing a very large file copies
  much of it for each change. Measure before changing it, along with drawing
  speed: open a file of a hundred megabytes and type in it. Large.
- **The host is C written in Go**: one struct for all state, panics for
  errors, names from the C. The plan was to restructure it step by step under
  the tests (the regular expression engine first); only what new features
  touched has been. Not a task of its own: keep restructuring what new
  features touch.
- **deadpixi's additions to the command language** are absent: `P`, fuzzy
  matching in `b`. Move them up if they are missed in use.
- **Windows and macOS do not build.** The host's file handling is written
  for Unix (`internal/core/io_unix.go`), and the window code has only been
  run on Linux, under Wayland and X11. Large.
- **A text-mode front end.** `internal/cells` already draws the display in
  characters for the tests; a terminal front end would need input handling
  and wide characters. Large.

## Before publishing

- `LICENSE` has no copyright line for Gamgee's own author. Small, but only
  the author can write it.
- The module path `github.com/ixtenu/gamgee` and the name itself are
  provisional. Better settled before anyone else uses the program: the name
  is in the configuration directory, the state directory that holds the
  saves, and the path of the `-B` socket, so changing it later means moving
  those, saves included.
