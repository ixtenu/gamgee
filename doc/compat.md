# Compatibility with other sams

Gamgee's command language is designed to match plan9port's sam, and its terminal
to match plan9port's samterm with the conveniences of deadpixi's sam.  This file
records what has been tested and where Gamgee differs.

## How it is checked

`internal/core/testdata/d` (123 cases, line-editor mode) and
`internal/core/testdata/r` (84 cases, terminal protocol) were recorded from
plan9port's C sam by the authors of its Go port.  Every case runs in-process
under `go test ./...`, except five that test behaviors Gamgee intentionally
changes (`replacedCases` in `internal/core/script_test.go`), which run only
against another sam.  Cases for Gamgee's own features live in
`internal/core/testdata/g` and are not run against other sams.

Any case can also be run against another sam binary and held to the same
expected output:

    go test ./internal/core -run TestStream -oracle "$(9 sh -c 'command -v sam')"
    go test ./internal/core -run TestStream -oracle ~/.local/bin/sam

Pass the path to the binary directly.  `-oracle '9 sam'` does not work: the
harness sets `PLAN9=/plan9` so that crash-save scripts have stable contents, and
the `9` wrapper then looks for sam in `/plan9/bin`.

## plan9port sam (nixpkgs plan9port 0-unstable-2025-11-10)

Line-editor mode: all 123 cases agree.

Terminal protocol (`-run TestProto2`): 81 of 84 agree.  The other three differ
only because the corpus was recorded from a lightly patched C sam:

| Case | Stock plan9port | Corpus |
|---|---|---|
| `panicrescue`, `setsnarfbig` | `sam: panic: inmesg: Success` | `sam: panic: inmesg` |
| `shelltrunc` | error file named after the login name | error file named after `$USER` |

## japanoise's sam (fork of deadpixi's)

Line-editor mode: 99 of 123 cases agree.  Standard output is identical in every
case; all 24 differences are in what is printed to standard error.  The fork
uses a different protocol version, so the protocol cases do not apply.

| Difference | Cases |
|---|---|
| `=` prints the file's absolute path before the address (`/dir/input:1; #0,#3001`) | `bigcopyundo` `bigdelundo` `bigpipe` `bigread` `loopedges` `printrange` `regex-addr` `searchwrapb` `searchwrapf` |
| The operating system's error text is missing: a literal `%r` after "can't open", nothing after "can't create" | `editfail` `nofilearg` `writenew` `menu2` `wcreate` |
| Warning wording: `files might be aliased` without the colon; `exit status` without `not 0` | `dupinode` `shellerr` |
| `cd` runs `/bin/pwd`, which does not exist on NixOS, and reports its failure | `cddot` `cderr` |
| No ` -. ` menu line is printed for a nameless file at startup | `namelessdirty` `nonamefile` |
| `b` and `B` with missing or malformed names print extra blank lines or a different error | `bcmd` `readcmd2` `menu2` `menucmds` `menuerr2` |

## Deliberate differences from plan9port's C sam

- Command-line options follow GNU `getopt_long` conventions (via `spf13/pflag`):
  every option has both a short form and a `--long` form, short options may be
  combined (such as `-Bq` or `-Eqta`), options may be interspersed with file
  arguments (with `--` terminating option parsing), and `-h`/`--help` and
  `-V`/`--version` print usage and version information to standard output.
- The `o` command, which sam does not have, prints or sets a file's options.
- The `C` command, which sam does not have, reloads the configuration file
  (`config.toml` or the path passed to `-c`/`--config`) and re-reads
  `.editorconfig` files for open buffers, taking no address or arguments and
  requiring no current file.  Errors leave the active configuration unchanged; a
  missing default configuration file resets to built-in defaults.  No recorded
  case uses `C`.
- The `S [file]` and `L [file]` commands (and the `-l file` startup flag), which
  sam does not have, save and restore editing sessions as TOML files (defaulting
  to `$XDG_STATE_HOME/gamgee/session.toml` or
  `~/.local/state/gamgee/session.toml`).  Neither accepts an address, neither
  requires a current file, and neither is allowed in stream-editor mode (`-S`).
  A session records the working directory, open files (including unread files,
  explicit `o` options, dots, marks, and last search pattern), embedded contents
  for modified and nameless buffers (base64-encoded when non-UTF-8 or NUL bytes
  are present), running interactive `W` shell windows (by working directory,
  respawned fresh on load; `W cmd` and exited shell windows are omitted), and,
  when attached to a terminal supporting `FeatureLayout`, the display dimensions
  and all open windows (including resized or zeroxed command windows, shell
  windows, and file clones) with proportional scaling on restore.  `L` replaces
  the current session, warning `?changed files` once if any open file is
  modified (repeating `L` for the same path with no intervening edits discards
  them).  Files with `norescue` are included because saving a session is
  explicit.  No recorded case uses `S` or `L`.
- The `W [cmd...]` command, which sam does not have, opens an interactive
  dumb-terminal shell window backed by a Unix PTY (similar to acme's `win`).
  Bare `W` launches an interactive shell (`-i`) using `[win].shell`, falling
  back to `$SHELL`, then top-level `shell`, then `/bin/sh`; `W cmd...` runs
  `cmd...` via top-level `shell -c` with `$samfile`, `$%`, `$samline`,
  `$samcol`, `$samdot`, `$samword`, and `$sammod` set like `!cmd`.  Both start
  in Gamgee's current working directory (`cd`) and export `TERM=dumb`,
  `CLICOLOR=0`, `NO_COLOR=1`, `PAGER=cat`, `GIT_PAGER=cat`, `MANPAGER=cat`, and
  `GAMGEE_SOCKET`.  `W` takes no address, requires no current file, and is
  disallowed in `-d`, `-S`, and `-R` (or any terminal not advertising
  `FeatureShell`).  Shell windows appear in menu 3 right after `~~sam~~` in
  creation order (`$ ~/dir` or `!cmd  ~/dir`, plus `[exit]` / `[exit N]` once
  terminated), track live PWD via OS process inspection (Linux, macOS, FreeBSD,
  OpenBSD, NetBSD, DragonFly BSD, and illumos) plus OSC 7 and plan9port `awd`
  escapes for menu labels, `open`, and `C-f` completion, suppress password echo
  when PTY echo is disabled, cap scrollback at `[win].scrollback` (default
  `1MiB`), stay open on exit until closed, send `SIGHUP` to their process group
  when closed or when Gamgee exits, and are excluded from `X`/`Y`, `j`/`j-`,
  `u`, dirty state, rescue saving, disk reload, and `.editorconfig`.  No
  recorded case uses `W`.
- The `j[n]` command, which sam does not have, steps backward (`j`, `j2`) or
  forward (`j-`, `j-2`) through the session's jump history, mirroring `u`'s
  signed-count syntax.  It takes no address, does not require a current file
  (so you can jump back after closing a file with `D`), is not allowed in
  stream-editor mode (`-S`), and is not recorded for undo.  File switches (`B`,
  `b`, `Tworkfile`, `Tstartfile`, `Tstartnewfile`), explicit address jumps, and
  `Tlook`/`Tsearch` record the previous `(file, dot)` pair along with the front
  window's scroll origin when the terminal supports `FeatureJumpOrigin`
  (skipping nested `X`/`Y`/`x`/`y` loops and coalescing a file switch
  immediately followed by a line address on that file into one step); edits
  shift saved positions and origins, and deleting a file or loading a session
  prunes or clears them.  In graphical mode, `j` restores the saved scroll
  origin via `Hjumpto` rather than re-centering, falling back to centering only
  if the target no longer fits in view.  In the default key table, `A-Left` and
  `A-Right` are bound to `{ cmd = "j" }` and `{ cmd = "j-" }`.  No recorded case
  uses `j`.
- The `P` command, taken from deadpixi's sam, prints the current file's menu
  line (using its displayed name).  Unlike `f`, it takes no arguments; like `f`,
  it takes no address and requires a current file.  No recorded case uses `P`.
- When no menu file matches a name given to `b` exactly, Gamgee falls back to
  fuzzy matching against each menu file's displayed name (skipping the command
  window and nameless files): regular files are searched first (matching against
  the displayed basename, then as a substring), falling back to `W` shell
  windows only when no regular file matches, as documented in deadpixi sam's
  `sam(1)` (fixing deadpixi's reversed `basename` check and empty-name match).
  A trailing `:line` reference is also recognized on fuzzy matches of regular
  files, with literal matches taking precedence.  `b <command` and an empty `b `
  (which selects a nameless file) do not perform fuzzy matching, and `B`, `D`,
  and `"pat"` file addresses ignore shell windows and remain exact.  No recorded
  case is affected.
- With the `trim` option set, writing a whole file removes trailing spaces and
  tabs from every line.  Writing a copy to another file name (`w other`) tidies
  the written bytes without modifying or dirtying the open buffer.
- With the `finalnl` option set, writing a whole file whose last line lacks a
  newline appends one, avoiding the `last char not newline` warning.  As with
  `trim`, writing a copy to another file name leaves the open buffer untouched.
- Reading a file (at startup, via `B`, `e`, or `r`, or on reload) converts each
  CR LF into LF; sam keeps the CRs in the buffer.  If most of a file's lines
  ended in CR LF, its `crlf` option is enabled, and writing it converts each LF
  back to CR LF.  Two new warnings report when writing will alter the line
  endings that were read: `lines that end in LF will be written with CR LF` and
  `lines that end in CR LF will be written with LF`.  No recorded case contains
  a CR.
- Non-UTF-8 bytes and NULs are preserved.  sam replaces each byte that is not
  part of a valid UTF-8 character with U+FFFD, drops any incomplete trailing
  sequence at the end of a read, and strips NULs with the warning
  `null characters elided`.  Gamgee instead decodes each such byte (including
  NULs) as a raw rune: `U+DC00` plus the byte value—a surrogate code point that
  valid UTF-8 cannot encode.  Whenever text is written back out as bytes—writing
  a file, saving unwritten changes, piping text to a shell command, or running
  `p` in line-editor mode—each raw rune is converted back to its original byte.
  Text sent to the terminal uses U+FFFD instead.  Files and shell command output
  are decoded the same way, and reading either emits the warning
  `N bytes that are not UTF-8 text are shown as �`.  A file containing NULs is
  no longer marked modified upon reading.  In a regular expression, U+FFFD
  matches preserved raw bytes as well as literal U+FFFD characters, while `look`
  on a selection containing a raw byte still matches only that exact byte.  NULs
  in command input are still dropped with sam's original warning.  Because the
  recorded cases `nulfile`, `mbread`, and `readpartial` assert sam's behavior,
  they run only against another sam; matching cases in `testdata/g` test
  Gamgee's behavior.
- File names must be valid UTF-8.  sam converts invalid UTF-8 bytes in a file
  name to U+FFFD, leaving a buffer under a mangled name that `w` writes as a new
  file.  Gamgee instead warns and skips non-UTF-8 names in startup arguments and
  in `B`, `b`, and `D` (including `<command` output), rejects them with an error
  in `e`, `r`, `w`, `f`, `cd`, `S`, `L`, `-B`, `-E`, and `open`, and omits them
  from file-name completion.  File names containing a literal U+FFFD are valid
  UTF-8 and still work.  If the working directory itself is not valid UTF-8,
  Gamgee warns once, disables rescue saving for buffers with relative names
  (whose full paths cannot be represented in UTF-8), and refuses `cd` and `S`
  while any such buffer is open.
- Directories cannot be opened as buffers, and read errors report the operating
  system's error.  In sam, `B` or a startup argument naming a directory adds an
  empty buffer to the menu and fails with `?internal read error in buffer load`,
  while `e` and `r` ignore read errors and silently read zero bytes.  Gamgee
  instead warns and skips directories in startup arguments and mixed `B` file
  lists, rejects them with `?can't open "...": is a directory` without adding a
  menu entry when `B` is given only directories or in `e`, `r`, `L`, `-B`, and
  `-E`, and reports other read errors via `read: ?I/O error: "..."` (rolling
  back any partial changes).  No recorded case opens a directory or triggers a
  read error.
- Files modified on disk by a shell command are reloaded automatically if they
  have no unsaved edits.  One imported case, `datechange`, asserts the classic
  behavior (a touched file causes `w` to warn) and therefore runs with
  `-o noreload`.  All other imported cases pass with `reload` enabled.
- In a file name given to `B`, `b`, `D`, `e`, `r`, `w`, `f`, `cd`, `S`, or `L`,
  a backslash escapes a following space, tab, or backslash so it is treated as
  part of the name (e.g., `B my\ notes` opens `my notes`).  On Windows, a leading
  `\\` followed by a character that is neither whitespace nor another backslash
  is kept as a UNC prefix (`\\server\share`), while `QuoteName`'s `\\\\` still
  unescapes to `\\`.  In sam, a file name ends at the first whitespace character
  and backslashes are always literal; in Gamgee, a backslash before any other
  character remains literal.  (By comparison, deadpixi's sam treats a backslash
  as an escape before any character, and its `e`, `r`, `w`, and `f` commands
  take the rest of the line.)  File names are printed as they are, without escape
  backslashes; `-B` and `open` add escapes to the commands they generate.  File
  names containing newlines still cannot be specified.  No recorded case
  contains a backslash in a file name.
- In a file name given to `B`, `b`, `D`, `e`, `r`, `w`, `f`, `cd`, `S`, or `L`,
  a leading `~` (alone or followed by `/`) expands to the home directory
  (`$HOME`), as in a shell; `~user` is not expanded.  sam treats `~` literally.  File names
  passed on the command line are used as given, since the shell has already
  expanded them.  A file under the home directory is displayed with a leading
  `~` unless it lies inside the current directory (which sam already shows as a
  relative path).  This applies to the file menu (`Hmovname`), the output of
  `b`, `B`, `e`, `f`, `n`, `P`, and `w`, and diagnostic messages.  `X`, `Y`, and
  fuzzy `b` match displayed names, and files are sorted by their displayed names
  so `n` lists them in menu order.  A relative path whose first directory is
  literally named `~` is displayed with a leading `./` (as produced by
  `QuoteName`).  The file's underlying path is unchanged, and `$samfile` still
  holds it.  Because the recorded cases run with the current directory set as
  `$HOME`, none of their displayed names change.
- In `B`, `b`, `e`, and command-line file arguments, a trailing `:line`,
  `:line:`, `:line:col`, or `:line:col:` suffix selects that line (ignoring any
  column number) and, in terminal mode, scrolls the file's window to it.  For a
  file added unread (such as additional files at startup or before the last name
  in `B`), the line is selected when the file is first loaded.  A file or open
  buffer with
  the literal name always takes precedence; if neither the literal name nor the
  base file exists (in the menu or on disk), the name is kept literally.  For a
  two-number suffix such as `name:12:3`, if no file named `name` exists, Gamgee
  also checks `name:12` at line `3`.  An out-of-range line leaves the file open
  and reports `?address range`.  `D`, `r`, `w`, `f`, `cd`, `S`, and `L` treat
  their arguments literally.  sam always treats `:line` as part of the file
  name.  No recorded case is affected.
- Writing only part of a clean file to its own name (such as `1w`), or a `w`
  that fails during `write` or `close` after truncating the file, marks the
  buffer modified, because the file on disk no longer holds the full buffer.
  Gamgee also closes the written file before marking the buffer clean, so a
  deferred `close` error (such as on NFS or FUSE) cannot leave a modified buffer
  marked clean.  sam leaves `cleanseq` equal to `seq` on partial or failed
  writes of a clean file and marks the buffer clean before `close`, so `q`, `D`,
  or automatic reload can discard unwritten text.  Because the recorded case
  `writenew` asserts sam's behavior, it runs only against another sam;
  `testdata/g/writenew.txtar` and `testdata/g/writepartialclean.txtar` test
  Gamgee's behavior.
- Undoing past the last write marks the buffer modified in the menu and
  requires confirmation before `D` closes it (and resets `q`/`L` confirmation);
  redoing back to the written state marks it clean again.  sam restores the
  historical modification bit from before the write, so `P` and the menu omit
  the apostrophe and the first `D` closes the buffer without warning even though
  the buffer differs from disk.
- `w` decides whether to print `(new file)` by checking whether the target file
  being written already exists, rather than checking the buffer's current name.
  sam checks `f->name`, so writing to a new path from an existing buffer omits
  `(new file)` while writing over an existing path after `f missing` prints it.
  Because the recorded cases `defaddrw`, `quotew`, `write`, and `writebig`
  assert sam's output, they run only against another sam; matching cases in
  `testdata/g` assert Gamgee's output.
- The write-time check ("write might change good version") compares the full
  on-disk record (device, file ID, full modification timestamp in either
  direction rather than truncating to whole seconds or checking only forward
  advances, and size), so it also catches changes made within a second of the
  last read, edits that restore an older timestamp, and edits that change size
  while preserving the timestamp.
- A failed command reverts every change it made.  sam forgets to discard pending
  edits still buffered in its change-merging cache: the next edit to that same
  file inadvertently applies those leftover changes too, while an edit to
  another file first causes sam to panic (`flushmerge seq mismatch`).  With a
  terminal attached, sam first writes the error message to the command window,
  which flushes the merge cache into the rollback log before discarding it, so
  the bug appears mainly in line-editor mode.  sam also leaves behind `cleanseq`,
  `closeok`, and on-disk metadata updated by a rolled-back `e`, which can hide a
  subsequent edit from `q`, `D`, and rescue saves or defeat the write-time
  overwrite check, and discards existing redo history (`f.epsilon`) before the
  command commits.  The `errormerge`, `erroredit`, and `errorredo` cases in
  `testdata/g` exercise these scenarios.
- `u` is rejected inside brace groups (`{ ... }`) and `x`/`y` loops, or when
  any file already has uncommitted changes in the current command sequence.
  sam allows `u` in compound commands, which lowers `f.seq` while edits remain
  buffered in the change-merging cache and causes either a panic (`flushmerge
  seq mismatch`) or corrupted text.  `X/pat/ u` and `g/pat/ u` remain allowed.
- A failed command leaves the current file marked unread if it has not yet been
  loaded (such as a file restored unread by `L`, or a startup file under `-R`
  before any command needs its contents).  sam marks the current file as read on
  any error without
  actually reading it, so opening a window on it afterward shows an empty buffer
  whose contents overwrite the file on disk if written.  Gamgee marks the file
  as read only if reading that file itself fails (matching sam so it is not
  retried).  Because line-editor mode loads the current file before each
  command, this difference is visible only with a terminal; the `unreaderror`
  scenario tests it.
- `t` (copy) and `m` (move) set dot in the destination file to the length of the
  addressed source range (`s.addr`) rather than the length of the source file's
  previous dot (`f.dot`).  In sam, `copy()` computes `ndot` from `f.dot`, so a
  command such as `,t$` or `1t$` executed when dot is empty leaves dot empty at
  the destination.  Because the recorded case `bigcopyundo` asserts sam's
  output, it runs only against another sam; `testdata/g/bigcopyundo.txtar` tests
  Gamgee's output.
- Backward regular expression searches deduplicate epsilon transitions across
  the full thread list (matching forward searches) instead of only from the
  current slot onward, so patterns with nested empty closures such as
  `?((a*)*)*?` succeed rather than failing with `?reg. exp. list overflow`.
  In both forward and backward searches, an `OR` branch whose target already
  ran at the current position with a worse start offset is rescheduled in the
  pending tail rather than overwriting the already-processed slot, so leftmost
  (or rightmost, in backward search) matches are not lost (e.g.,
  `0/(a(z*|x)|b)+d/=` on `abd` matches `abd` instead of `bd`).
- Backward regular expression searches can also start zero-width matches at
  offset 0 (`p == 0`), so patterns such as `?^$?` and `?^?` find matches at
  the beginning of the file instead of skipping offset 0.
- In backward regular expression searches, `$` matches only immediately before a
  newline, matching forward searches and the manual.  sam's `bexecute` also
  matched at end of file (`p == f.b.nc()`), so `?c$?` matched a final line with
  no trailing newline and `?\n$?` matched a trailing newline itself, whereas
  `/c$/` and `/\n$/` failed.  `testdata/g/bsearcheol.txtar` tests this.
- Shell commands (`!`, `<`, `>`, and `|`) receive five additional environment
  variables alongside `samfile` and `%`, all describing dot and the modified
  state of the current file (even when `<`, `>`, or `|` addresses another range
  such as `,>`): `samline` (1-based line number of dot's start), `samcol`
  (1-based code-point column on that line), `samdot` (`#p1,#p2` character
  offsets), `samword` (a single-line UTF-8 selection up to 1024 code points, or
  when dot is empty, the surrounding word using sam's double-click word rule),
  and `sammod` (`1` if modified, `0` if clean).  All five are set to empty
  strings when no current file is loaded (such as with no files open or during
  `B <command`).  sam sets only `samfile` and `%`.  No recorded case inspects
  the shell environment.
- In graphical and text modes, unassigned shell command output is collected in a
  private per-command temporary file (`gamgee-*.err` in `os.TempDir()`, mode
  `0600`) rather than the shared `/tmp/sam.<user>.err`, so concurrent editors do
  not overwrite each other's diagnostics.  Output shown in the command window is
  capped at 200 lines and 32 KiB (respecting UTF-8 character boundaries), with
  `(sam: more in <path>)` appended when more remains (sam truncates at 25 lines
  and roughly 2 KiB, `BLOCKSIZE - 11` bytes).  Empty and non-truncated files are
  removed immediately, and the latest truncated file is kept until replaced by
  another truncated command or removed when Gamgee exits.  Because the recorded
  case `shelltrunc` asserts sam's 25-line cap and `/tmp/sam.<user>.err` path, it
  runs only against another sam; `testdata/g/shelltrunc.txtar` tests Gamgee's
  behavior.
- Remote mode (`-r` and `-s`, along with sam's `-t` remote-terminal path flag)
  has been removed.  Gamgee reuses `-t` to select its built-in text-mode (TUI)
  interface, which renders sam's overlapping windows, menus, and scrollbars into
  a terminal cell grid using `tcell/v3` (and is also chosen automatically when
  no graphical display is available or in `-tags nogui` builds).  Text mode also
  supports clearing and repainting the screen (and picking up any missed
  terminal resize) via the `redraw` command (`C-l` by default, and a no-op in
  graphical mode), and job-control suspension via the bindable `suspend` command
  (unbound by default since `C-z` is undo, and a no-op in graphical mode), which
  restores the terminal, stops the process group with `SIGTSTP`, and re-enters
  the alternate screen, reflows, and checks open files on disk upon `SIGCONT`.
- In line-editor mode (`-d`), when standard input is attached to an interactive
  terminal, `TERM` is not `dumb`, and either standard error or standard output
  is a terminal, Gamgee provides built-in readline-style line editing rather
  than relying on the kernel's canonical line discipline.  Standard emacs
  movement, word motion, deletion, kill/yank, transpose, quoted insert (`C-v`),
  clear screen (`C-l`), literal `Tab`, bracketed paste, and session-only
  in-memory history (`Up`/`Down`, `C-p`/`C-n`, `A-<`/`A->`, and `C-r`/`C-s`
  incremental search) are supported; multi-line `a`/`c`/`i` text lines remain
  editable but are not added to command history.  Editing echoes go to standard
  error when it is a terminal (so redirecting standard output captures only `p`
  output), and cooked mode is restored before each command runs and on suspend
  or termination.  While editing a line, `C-c` cancels the line without exiting
  at top level, or aborts an in-progress multi-line `a`/`c`/`i` or `{ ... }`
  command with `?interrupt`.  In any interactive `-d` session (including
  `TERM=dumb`), `SIGINT` interrupts a running command, search, or loop with
  `?interrupt` and rolls back uncommitted changes without exiting; `SIGHUP`,
  `SIGTERM`, or losing the controlling terminal cancels any running command,
  saves unwritten changes under `$XDG_STATE_HOME/gamgee`, and exits with
  status 1; a broken pipe on standard output or error is reported rather than
  terminating the editor; and startup prints a one-line notice if unclaimed
  saves exist (unless `norescue` is the default), without claiming them.  Piped
  or redirected input keeps plain byte-stream input without signal rescue,
  periodic saving, or startup notices, so all recorded `-d` cases are
  unaffected.
- Stream-editor mode (`-S`, `-e`, `-f`, and `-n`) is built into `gamgee` instead
  of shipping a separate `ssam` shell script.  Input files (or standard input)
  are concatenated directly into a single nameless in-memory buffer with no
  temporary file; `-` names standard input, and `-f -` reads the script from
  standard input when input comes from files.  `-e` and `-f` may be repeated and
  run in the order given, with newlines inserted between pieces that lack them.
  Interactive chatter (`-. ...`, `?changed files`, and `!`) and rescue saving
  are disabled.  Unlike `ssam`, which discards all standard error output, Gamgee
  treats a top-level `s` with no match as a no-op while reporting other errors
  to standard error, suppressing the default output, and exiting with status 1.
  CR LF line endings are converted to LF on input and converted back on output
  (for both `p` and the default output) when the buffer's `crlf` option is
  enabled, and non-UTF-8 and NUL bytes are preserved with a warning on standard
  error.
- When a session exits with unwritten changes, Gamgee saves the modified files
  in full under `$XDG_STATE_HOME/gamgee` (`~/.local/state/gamgee`), using one
  directory per save instead of writing `~/sam.save`.  The next session reopens
  those files as modifications against their versions on disk.  Host crashes
  (including Go runtime panics, not just sam's internal `panic`) trigger a
  rescue save as well.  Under `-R` (where the host serves a standalone sam
  terminal), it still writes `sam.save`, as expected by the recorded cases
  `rescuesave`, `rescuenameless`, `eofrescue`, and `panicrescue`.  In either
  mode, any file with `norescue` set (directly, via a `norescue` pattern in the
  configuration file, or by exceeding `rescue_max_size`, 10 MiB by default, when
  opened) is omitted, and a session whose default option is `norescue` leaves
  prior saves unopened.  Files exceeding `rescue_max_size` when opened emit a
  warning in the command window; `o rescue` can still enable saving for them,
  and setting `rescue_max_size = 0` disables the limit.
- In GUI mode, text mode (`-t`), and interactive line-editor mode (when built-in
  line editing is active), the host also saves modified files periodically while
  running—two seconds after input was last received, or twenty seconds after the
  first unsaved change—so an abrupt kill loses only the most recent edits.  This
  live save is stored under `running` in the state directory and locked while
  the editor runs; the next graphical or text-mode session restores it once the
  lock is released (and interactive `-d` notes its presence at startup).  sam
  saves only on exit.  Non-interactive `-d`, `TERM=dumb`, and `-R` do not
  perform periodic saves.
- On Microsoft Windows, Gamgee normalizes file paths internally to native drive
  letters with forward slashes (`C:/dir/file.txt`) and UNC roots
  (`//server/share/file.txt`), accepting both `\` and `/` on input and matching
  paths, open buffers, completion prefixes, and `norescue` globs
  case-insensitively while preserving on-disk casing.  Shell commands default to
  `%COMSPEC%` (falling back to `cmd.exe`), dispatch flags automatically based on
  the configured shell (`/s /c` for `cmd.exe`, `-NoProfile -Command` for
  `powershell.exe`/`pwsh.exe`, and `-c` for POSIX shells such as Git Bash),
  export `$samfile` and `$%` with native backslashes for `cmd.exe` and forward
  slashes for other shells, run in a Windows Job Object (terminated on
  interrupt or stop, without killing detached background processes on normal
  command exit) with `CREATE_NO_WINDOW`, and convert
  CR LF to LF on all shell command output (`!`, `<`, `>`, `|`, `B <`) as well as
  `-d` and `-f` command input.  Configuration, state, and runtime `AF_UNIX`
  socket directories honor `XDG_CONFIG_HOME`, `XDG_STATE_HOME`, and
  `XDG_RUNTIME_DIR` when set, falling back to `%APPDATA%\gamgee`,
  `%LOCALAPPDATA%\gamgee`, and `%LOCALAPPDATA%\gamgee\run`.  Interactive shell
  windows (`W`), built-in raw-mode line editing in `-d`, and TUI `suspend` are
  unsupported on Windows.

## Other differences from plan9port's C sam

- Shell commands (`!`, `<`, `>`, `|`) started in line-editor mode do not inherit
  sam's standard input; they read from `/dev/null`.  C sam reads its input one
  byte at a time so that a command such as `!cat` can consume the lines that
  follow it.  This is inherited from the Go port and is not covered by the
  corpus.
- Text is held in memory rather than in a temporary file.

## The terminal

The terminal is derived from the Go port of plan9port's samterm; the protocol
messages it sends to the host in response to user actions are unchanged except
as listed below.  It is tested by the scenarios in
`internal/term/testdata/scenario`, which were written specifically for Gamgee;
no other samterm has been run against them.

Intentional differences from samterm:

- Key bindings are configurable through a binding table using deadpixi sam's
  commands rather than hard-coded.  The defaults are listed in
  `doc/config.example.toml`.
- Pressing Backspace, Delete, `delword` (`Control-W`), `delwordfwd`, or
  `delbol` (`Control-U`) with text selected deletes only the selection.
  samterm's source code deletes past the selection for Backspace, Delete, `^W`,
  and `^U`.
- With a file's `expand` option set, Tab inserts spaces up to the next tab stop,
  and pressing Backspace (or Control-H) with no selection after a space in
  leading indentation (spaces or tabs only before the cursor) deletes spaces
  back to the previous tab stop, stopping at any preceding tab.  Delete still
  deletes a single grapheme cluster.
- Pressing Left or Right with text selected collapses the cursor to the
  corresponding end of the selection without moving past it.
- Shift with the arrow keys (`selectcharleft`, `selectcharright`,
  `selectlineup`, and `selectlinedown`) starts, extends, or shrinks the
  selection, keeping the anchor fixed and moving the active end (which begins at
  the end of a programmatic or forward-dragged selection, and at the start of a
  backward-dragged selection).  Shift-Up and Shift-Down preserve the horizontal
  target offset like Up and Down.  Neither plan9port's nor deadpixi's sam
  supports Shift-arrow selection.
- Three additional bindable commands (`wordleft`, `wordright`, and `delwordfwd`,
  unbound by default) move the cursor by words and delete one word forward,
  using sam's word definition (letters, digits, `_`, and non-ASCII characters)
  and respecting grapheme cluster boundaries.  `wordleft` moves backward from
  the selection's start to the start of the previous word and `wordright` moves
  forward from the selection's end to the end of the next word, both crossing
  newlines.  `delwordfwd` deletes only the selection when text is selected (as
  Backspace and Delete do); otherwise it mirrors `delword`, deleting just the
  newline when directly on one, or skipping non-word characters up to a newline
  and then deleting one word.  Neither plan9port's nor deadpixi's sam has these
  commands.
- A bindable `send` command (unbound by default, distinct from `{ send = "..." }`
  and menu 2's `send`) executes the current selection or, when nothing is
  selected, the surrounding non-whitespace token in `~~sam~~` (or in a live
  shell window's PTY, and a no-op in an exited shell window or on blank space)
  without modifying the snarf buffer or doubling a trailing newline.  When bound
  to a mouse chord with `target = "mouse"`, it resolves the pointer position in
  the hovered window (sending its selection if the pointer falls inside it, or
  expanding the token under the pointer otherwise) without changing focus or the
  active work file.  Neither plan9port's nor deadpixi's sam has this command.
- Moving the cursor with a key ends the current typing run (which Escape
  selects).  In samterm and deadpixi's sam, Left and Right do not end the run,
  so typing, moving left past where typing began, and pressing Escape produces a
  backward selection.
- Typed text is flushed to the host before any other message is sent.  samterm
  can query the host about offsets that follow unreported typing, causing the
  host's response to refer to the wrong position.
- Up and Down preserve the cursor's horizontal position, measuring each
  character with the current font and expanding each tab to the file's next tab
  stop so the cursor moves straight down across spaces, tabs, wide characters,
  and proportional fonts (deadpixi's sam counts raw characters instead).  Where
  a non-tab character spans the target position, the cursor lands on its nearer
  side (before it on a tie); where a tab spans it, the cursor stops before the
  tab.  Consecutive Up/Down presses remember the initial target position, so
  passing through a shorter line or a spanning character or tab does not
  permanently shift the cursor sideways.  Offsets are measured along the logical
  file line rather than the wrapped screen row.
- Double-clicking sends `Tdclick` on the second button-1 press rather than on
  release, highlighting the word, line, or bracketed span while button 1 is
  still held (as in acme), so `1-1-2` and `1-1-3` chords act on a visible
  selection.  Holding button 1 past the double-click interval preserves the
  selection; dragging past a small click slop abandons it and sweeps from the
  click point instead (discarding any late `Hsetdot` from the canceled
  `Tdclick`).  The default double-click interval is 500 ms (as in acme, rather
  than samterm's 1000 ms), configurable via `double_click` under `[mouse]` in
  the configuration file, and switching windows clears any pending first click.
- While holding button 1, pressing button 2 cuts and pressing button 3 pastes,
  as in deadpixi's sam.  As in acme, a paste chord immediately following a cut
  chord in the same window (before all buttons are released) undoes the cut
  instead, and a cut chord following a paste chord undoes the paste.  Thus,
  1-2-3 copies the selection and 1-3-2 undoes a paste, leaving the file marked
  modified only if it already was beforehand.  (In deadpixi's sam, 1-2-3 pastes
  the text back as a new edit, and 1-3-2 pastes and then cuts what was pasted.)
  With nothing selected, 1-2-3 does nothing; with nothing to paste, 1-3-2 does
  nothing.  Repeating the same cut or paste chord in a row before releasing all
  buttons does nothing (as in acme), so 1-3-3-2 also undoes the paste.  In the
  command window, where the host keeps no undo history, the chords simply cut
  and paste as usual.
- Control-F completes the file name before the cursor in any window, as in acme;
  neither plan9port's nor deadpixi's sam supports this.  The host computes the
  completion (since it knows the open files and current directory), and the
  terminal inserts the result.  When multiple entries match and share no further
  prefix, a transient multi-column popup opens beside the cursor (instead of
  acme's `+Errors` window); clicking a candidate with button 1 inserts its
  remaining suffix, while any keystroke or click outside dismisses it and acts
  normally.  Unlike acme, Gamgee does not append a space after completing a full
  file name, shows nothing on zero matches, and omits dotfiles unless the typed
  prefix begins with a dot.
- Control-+ (and Control-=), Control--, and Control-0 (`zoomin`, `zoomout`, and
  `zoomreset`), as well as Control with the scroll wheel (one step per notch,
  configured via modifier-qualified `[[chord]]` entries), adjust the font size
  at runtime by 15% per step (clamped to 4–200 points) or reset it to the
  configured size without editing `config.toml`, preserving existing window
  rectangles.  Reloading the configuration with `C` also resets any runtime zoom
  to the reloaded font size.  Neither plan9port's nor deadpixi's sam has runtime
  font-size commands or modifier-qualified mouse chords.
- The scroll wheel scrolls by the same number of lines up and down.  (deadpixi's
  sam scrolls two lines up for every one line down, because it asks the host for
  an origin two lines above the character preceding the top of the window.)
  Lines are counted as displayed rows, so a wrapped line counts once per
  row—except when scrolling up into text the terminal has not yet received,
  where the host counts logical lines and a wrapped line counts as one.
  Clicking immediately after scrolling—or after any chord that ends with all
  buttons released—registers without needing to move the pointer first
  (deadpixi's sam leaves chording active until the next event with no buttons
  held, swallowing the first stationary click).
- An optional focus-follows-mouse mode (`focus_follows_mouse = true` under
  `[mouse]` in the configuration file, off by default) activates any window
  (including the command window) when the pointer moves into it, without
  clicking or raising it.  Moving the pointer into blank space or outside the
  editor leaves the current window unchanged, and pointer motion during a drag,
  chord, menu, sweep, pick, scrollbar drag, or stationary wheel scroll does not
  change focus.  Clicking button 1 in a partially covered window still raises
  it.
- Page Up and Page Down scroll by one window height minus one line, using the
  same line-counting rules.
- Holding button 1 with the pointer above or below a window's text area scrolls
  the window in that direction, as in acme, allowing selections larger than the
  visible window.  (Neither sam does this; plan9port's libframe supports it for
  acme, but samterm does not use it.)  The window scrolls one step as soon as
  the pointer leaves the text area and another step every tenth of a second
  while the button remains held, advancing by one line plus one additional line
  for each line height the pointer is outside the text (capped at one window
  height).  Each step waits until the host has sent the text brought into view
  by the previous step, and downward scrolling stops once the end of the file is
  visible, as in acme.  To receive that text during the drag, Gamgee's terminal
  reads host messages while a selection is in progress; samterm defers reading
  until the button is released (as Gamgee still does for other pointer
  gestures).
- When the host moves the view to a position in a file window (`Hmoveto`, as
  for `:line` opens, line addresses, regular expression searches, and `look`),
  Gamgee centers the target line near the middle of the window (clamping at the
  start of the file, and adjusting by visual rows if long wrapped lines above
  the target would push it below the middle or off-screen), rather than placing
  it on the second row as samterm does.  If the target is already comfortably
  visible—inside the window and away from a small top or bottom margin when more
  text lies beyond that edge—the scroll position is left unchanged.  Jump
  history steps (`j`, `j-`) instead use `Hjumpto` to restore the saved scroll
  origin without re-centering, falling back to centering only if edits,
  resizing, or font zooming pushed the target out of view.  The command window
  still scrolls as in samterm.
- When Gamgee starts in graphical or text mode with one or more files on the
  command line (without `-l`, and when the terminal advertises bit 8 of
  `Tfeatures`), the host makes the first valid command-line file current before
  the initial unlock, and the terminal immediately opens a window for it below
  the command window (or covering the whole screen if there is too little room
  there) with keyboard focus, printing its menu line in `~~sam~~` and leaving
  any additional files unread in the button 3 menu.  (Bare startup with
  unclaimed rescue saves still opens only `~~sam~~`, and `-E` falling back to a
  new editor starts with the files directly in the same way.)  When a later
  command (such as `B` or `b`) makes current a file that has no window, the
  terminal likewise opens one automatically below the command window.  samterm
  instead leaves startup files closed and requires the user to sweep a window
  whenever the host makes a windowless file current.  In either case, the new
  window becomes the target for subsequent commands, so the line address that
  `gamgee -B name:line` and `open` send after `B` applies to that file.
  (Previously, the terminal opened no window, causing the line address to run
  against whichever file was already current.)  Typing `B` in the command window
  leaves keyboard focus in the command window, as in samterm.  Choosing a
  windowless file from the button 3 menu still prompts you to sweep a window.
- The button 2 menu has `open` instead of `plumb`, and omits `<rio>`.
  Synchronization with the system clipboard—which `<rio>` performed
  manually—happens automatically (see "The clipboard" in `README.md`).  The
  `exchange` command remains available for key bindings.
- Text imported from the system clipboard (on paste or `exchange`) converts each
  CR LF into LF, preserving any CR not followed by LF, to match file reads.
- Typing over a selection saves the replaced text in sam's snarf buffer, as in
  sam, without overwriting the system clipboard.
- A scrollbar does not warp the pointer into itself.  Instead, the pointer may
  stray up to three scrollbar widths to either side while a button is held;
  beyond that distance, releasing the button cancels the scroll.
- Opening a menu does not warp the pointer onto the last-chosen item.  If
  shifting the menu to fit within the screen moves that item away from the
  pointer, no item starts highlighted, so releasing the button without moving
  cancels the menu; moving the pointer highlights the item under it as usual.
- Text is segmented into Unicode extended grapheme clusters (UAX #29), and each
  cluster is laid out, shaped, and drawn as one unit.  There are no
  cross-cluster ligatures or kerning, while combining marks and multi-codepoint
  emoji sequences (including flags, keycaps, skin-tone modifiers, tag sequences,
  and ZWJ sequences) compose properly.  Emoji-presentation clusters
  automatically prefer the system's emoji font before falling back to the
  configured text font, and text-presentation clusters fall back to the emoji
  font if the text font lacks a glyph.  Left, Right, Shift-Left, Shift-Right,
  Backspace, Delete, Up/Down horizontal alignment, and pointer selection operate
  on whole clusters, while sam's command language and protocol continue to count
  individual runes.
- Menus, window picking (`zerox`, `resize`, `close`, `write`), and window
  sweeping (`new`, `zerox`, `resize`, or opening a windowless file from menu 3)
  can be operated from the keyboard as well as the mouse, benefiting both the
  graphical and text-mode interfaces.  `F2` (`menu2`) and `F3` (`menu3`) open
  menus 2 and 3 by default; arrows, `C-p`/`C-n`, `Tab`/`S-Tab`, `PageUp`,
  `PageDown`, `Home`, and `End` move the highlight, `Return`/`C-j`/`Space`
  selects an item, and `Escape` cancels.  During window picking, `Tab`/`S-Tab`,
  arrows, or `C-n`/`C-p` cycle candidate windows with a dashed outline before
  `Return`/`Space` confirms.  During window sweeping, arrow keys move the
  bottom-right corner (`Ctrl` for 5-unit steps), `Shift`+arrows move the entire
  rectangle, `Alt`+arrows adjust the top-left corner, and single-key presets
  snap to full (`f`), main area below the command window (`m`), or half-screen
  regions (`l`, `r`, `t`, `b`) before `Return`/`Space` confirms (or a button 3
  drag takes over).  Two additional bindable commands (`nextwin` and `prevwin`,
  unbound by default) cycle focus across open windows, and `C-k` (`jump`) from
  the command window falls back to the active file window if no file window has
  been focused yet.  Bracketed paste in text mode inserts pasted text verbatim
  without triggering key bindings or `autoindent`.
- In graphical mode on Windows, macOS, and X11, dragging one or more local files
  from a file manager onto the window opens each valid file with an echoed `B`
  command (matching `gamgee -B`, including binary files) and raises the window.
  Directories, non-local URIs, non-regular files, and paths with invalid UTF-8
  or newlines are skipped with a `?drop:` message in the command window without
  preventing valid files in the same drop from opening.  samterm does not
  support drag-and-drop.
- Clicking the window's close button asks the host to exit like `q` and warns
  about unwritten changes in the same way.  Whereas a second `q` discards
  unwritten changes, a second close saves them in Gamgee's state directory (just
  as losing the terminal does).  If the host is busy, the close request waits
  for it; a second close request while waiting closes the window immediately,
  and the host saves what it can.  By contrast, closing samterm's window
  immediately ends the session as a lost terminal and saves to `sam.save`.
- In graphical and text modes, `SIGHUP`, `SIGINT`, and `SIGTERM` end the session
  the same way, canceling any running command (including shell commands,
  searches, and loops) so the host can save unwritten changes.  While the host
  is busy in graphical or text mode, pressing `C-c` (or a key/chord bound to
  `interrupt`) aborts the running command out of band with `?interrupt`, kills
  any running shell command's process group, rolls back uncommitted edits, and
  discards queued user typeahead; on Unix, shell commands in graphical, text,
  and interactive `-d` modes also run in their own session (`setsid`) with no
  controlling terminal so programs cannot hang on `/dev/tty`.  In interactive
  `-d` mode, `SIGHUP` and `SIGTERM` (as well as terminal hangup) save and exit
  the same way, while `SIGINT` interrupts the current command without exiting.
  sam saves on `SIGHUP` and ignores `SIGINT` in terminal mode.  A broken pipe on
  standard error is ignored.

Not yet implemented:

- External file changes are checked when the window regains focus and after
  shell commands, rather than immediately when a file changes on disk.

## The protocol

The protocol between host and terminal is plan9port's version 2 protocol with
the additions below.  The host sends the new `H` messages only when a terminal
opts in, so the 84 recorded protocol cases are unaffected.

| Message | Meaning |
|---|---|
| `Texportsnarf` | Send the whole snarf buffer.  Answered by `Hsnarf`. |
| `Hsnarf` n[4], then n bytes | The snarf buffer. |
| `Timportsnarf` n[4], then n bytes | Replace the snarf buffer.  Answered by `Hsnarflen`. |
| `Tfeatures` bits[4] | Which additions the terminal understands.  Bit 0: send `Hoptions`.  Bit 1: send `Hconfig`.  Bit 2: handle `Hgetlayout` and `Hsetlayout`.  Bit 3: handle `Hjumpto` and send `Tview`.  Bit 4: send `Hcandidates` on ambiguous `Tcomplete`.  Bit 5: support shell windows (`W`, `Hshell`, `Tshelltype`, `Tshellcut`, `Tshellsig`, `Twinsize`, and `Tsend` targeting a shell tag).  Bit 6: lock the terminal around `Tstartnewfile` and unlock it with `Hunlock` once the command window has updated.  Bit 7: support host line-boundary queries (`Tline` and `Hline`).  Bit 8: open and focus the first command-line file on startup (`Hcurrent` sent before the initial `Hunlock`). |
| `Hoptions` tag[2] tab[2] flags[2] | A file's tab width, and whether it expands tabs (bit 0) and indents (bit 1). |
| `Hconfig` | The configuration file has been reloaded via `C`; the front end should apply the updated display settings once no pointer gesture is in progress. |
| `Tcheckdisk` | Check for files that have changed on disk.  The host unlocks the terminal after sending any updates from reloading them. |
| `Tquit` | Exit like `q`, except that instead of discarding unwritten changes on a second attempt, it saves them as on losing the terminal. |
| `Tmessage` text[] | Display a line in the command window (alongside the host's own messages), such as why `open` failed.  The host unlocks the terminal once it has been printed. |
| `Tcomplete` tag[2] p[4] | Complete the file name ending at `p`.  Answered by `Hcomplete` (and `Hcandidates` when bit 4 of `Tfeatures` is set and ambiguity prevents further completion), after which the host unlocks the terminal. |
| `Hcomplete` tag[2] p[4] text[] | Text to insert at `p` to complete the file name there; empty if nothing can be added. |
| `Hcandidates` tag[2] p[4] total[4] flags[2] prefix[2] names[] | Ambiguous completion candidates (`\n`-separated basenames, with `/` on directories, capped to fit in one message) for the name ending at `p`, with the total match count `total`, `flags` (bit 0: apply command-window backslash quoting when inserting), and the typed prefix length `prefix` in bytes. |
| `Tundo` tag[2] bits[2] | Undo the file's last `Tpaste` (bit 0) and then its last `Tcut` (bit 1), each only if nothing else has modified the file since: restore the previous text, select it, and mark the file modified only if it was before.  The host then sends the updated selection and unlocks the file with `Hunlockfile`.  Because pasting over a selection performs a `Tcut` followed by a `Tpaste`, undoing it requires both bits. |
| `Tcmd` n[4], then n bytes | Run the bytes as sam commands without inserting them into the command window, suppressing the `!` marker printed by shell commands and `cd`.  Any other output or errors still appear in the command window, and the host unlocks the terminal once the commands finish. |
| `Hgetlayout` | Ask the terminal for its current display dimensions and open windows (z-order, rectangles, scroll origins, selections, color indices, and focus/work/jump targets).  Answered by `Tlayout`. |
| `Tlayout` n[4], then n bytes | JSON-encoded window layout sent in response to `Hgetlayout`. |
| `Hsetlayout` n[4], then n bytes | JSON-encoded window layout and bound file lengths/options; the terminal replaces its open windows, scales rectangles proportionally to its current screen, and requests visible text for each window. |
| `Tview` tag[2] origin[4] | Report the current scroll origin of the file's front window so the host can record it in the jump history. |
| `Hjumpto` tag[2] p0[4] origin[4] | Jump to `p0` while restoring `origin` as the front window's scroll position; if `p0` no longer fits in view once loaded, fall back to centering `p0`. |
| `Hshell` tag[2] flags[2] pwd[] | Mark `tag` as a shell window, reporting whether its process is alive (bit 0), whether opening it should take keyboard focus (bit 1), and its current working directory `pwd`. |
| `Tshelltype` tag[2] p0[4] flags[2] text[] | Host-routed typing in a shell window (no optimistic local rasp edit), with flags for inserting at the live end of the buffer (bit 0) and bracketed paste that must not auto-execute newlines (bit 1).  In password mode, text is written directly to the PTY without echoing to the buffer; otherwise the host updates the buffer, moves dot, unlocks the file with `Hunlockfile`, and submits complete lines after the output point. |
| `Tshellcut` tag[2] p0[4] p1[4] flags[2] | Host-routed deletion or cut in a shell window, with flags for Backspace in password mode (bit 0, sending the PTY's `VERASE` byte instead of cutting) and saving the cut text to the snarf buffer (bit 1).  The host updates the buffer, moves dot, and unlocks the file with `Hunlockfile`. |
| `Tshellsig` tag[2] sig[2] | Deliver a terminal signal to a live shell window's PTY: `SIGINT` (0, also discarding uncommitted input after the output point) or `EOF` (1, flushing pending input and sending `VEOF`). |
| `Twinsize` tag[2] cols[2] rows[2] | Update the PTY window size (`TIOCSWINSZ`) of a live shell window to `cols` by `rows`. |
| `Tline` tag[2] p[4] kind[2] | Find a line boundary relative to `p` when the terminal's rasp hits unloaded text: start of line (0), end of line (1), start of previous line (2), or start of next line (3).  Answered by `Hline`. |
| `Hline` tag[2] p[4] flags[2] | Line boundary position `p` for `Tline`, with `flags` reporting whether a target line exists (bit 0) and whether the queried offset lay at the start of a line (bit 1). |

In addition, when bit 5 (`FeatureShell`) is enabled, `Tsend` uses its tag field
to target a shell window (copying the selected text or snarf buffer to the end
of the shell window and submitting it to the PTY), and `Hsetlayout` includes
shell metadata (`shell`, `shell_alive`, `shell_pwd`) for restored shell windows.

`Tstartsnarf` and `Tsetsnarf`, which transfer at most 32000 bytes, still work,
but Gamgee's terminal does not use them.
