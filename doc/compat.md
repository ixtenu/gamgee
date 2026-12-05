# Compatibility with other sams

Gamgee's command language is meant to behave like plan9port's sam, and its
terminal like plan9port's samterm with the conveniences of deadpixi's.  This
file records where that has been checked and where it differs.

## How it is checked

`internal/core/testdata/d` (123 cases, line-editor mode) and
`internal/core/testdata/r` (84 cases, terminal protocol) were recorded from
plan9port's C sam by the authors of its Go port.  Every case runs in-process
under `go test ./...`, except three that assert what Gamgee changes on
purpose (`replacedCases` in `internal/core/script_test.go`), which run only
against another sam.  Cases for Gamgee's own features are in
`internal/core/testdata/g` and are not run against other sams.

Any case can also be run against another sam binary and held to the same
expected output:

    go test ./internal/core -run TestStream -oracle "$(9 sh -c 'command -v sam')"
    go test ./internal/core -run TestStream -oracle ~/.local/bin/sam

Pass the path of the binary.  `-oracle '9 sam'` does not work: the harness sets
`PLAN9=/plan9` so that crash-save scripts have stable contents, and the `9`
wrapper then looks for sam in `/plan9/bin`.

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
case; all 24 differences are in what is printed to standard error.  The fork's
protocol is a different version, so the protocol cases do not apply.

| Difference | Cases |
|---|---|
| `=` prints the file's absolute path before the address (`/dir/input:1; #0,#3001`) | `bigcopyundo` `bigdelundo` `bigpipe` `bigread` `loopedges` `printrange` `regex-addr` `searchwrapb` `searchwrapf` |
| The operating system's error text is missing: a literal `%r` after "can't open", nothing after "can't create" | `editfail` `nofilearg` `writenew` `menu2` `wcreate` |
| Warning wording: `files might be aliased` without the colon; `exit status` without `not 0` | `dupinode` `shellerr` |
| `cd` runs `/bin/pwd`, which does not exist on NixOS, and reports its failure | `cddot` `cderr` |
| No ` -. ` menu line is printed for a nameless file at startup | `namelessdirty` `nonamefile` |
| `b` and `B` with missing or malformed names print extra blank lines or a different error | `bcmd` `readcmd2` `menu2` `menucmds` `menuerr2` |

## Deliberate differences from plan9port's C sam

- The `o` command, which sam does not have, prints or sets a file's options.
- With the `trim` option set, writing a whole file removes the spaces and
  tabs that end its lines.
- With the `finalnl` option set, writing a whole file whose last line has no
  newline adds one, and so does not warn `last char not newline`.
- Reading a file (at start-up, `B`, `e`, `r`, or a reload) turns each CR LF
  into LF; sam keeps the CRs in the text.  A file most of whose lines ended in
  CR LF gets the `crlf` option, and writing it turns each LF into CR LF.  Two
  new warnings say when writing will change line endings that were read:
  `lines that end in LF will be written with CR LF` and `lines that end in CR
  LF will be written with LF`. No recorded case has a CR in it.
- Bytes that are not text are kept.  sam makes each byte that is not part of
  a UTF-8 character U+FFFD, drops one that cuts a character short at the end
  of what is read, and drops NULs with the warning `null characters elided`.
  Gamgee reads each such byte, NULs included, as a raw rune: U+DC00 plus the
  byte, a surrogate, which UTF-8 cannot encode.  Wherever text leaves as bytes
  the raw rune is the byte again: writing a file, saving unwritten changes,
  text sent to a shell command, and `p` in line-editor mode.  The terminal is
  sent U+FFFD instead.  Files and the output of shell commands are read alike,
  and reading either warns `N bytes that are not UTF-8 text are shown as �`.
  A file read with NULs is no longer marked changed.  NULs in commands are
  still dropped, with sam's warning.  The recorded cases `nulfile`, `mbread`,
  and `readpartial` assert sam's behavior, so they run only against another
  sam; cases of the same names in `testdata/g` assert Gamgee's.
- Files changed on disk by a shell command are reloaded if they have no
  unsaved edits.  One imported case, `datechange`, asserts the classic
  behavior (a touched file makes `w` warn) and so runs with `-o noreload`.
  The others that run against Gamgee pass with reload on.
- In a file name given to `B`, `b`, `D`, `e`, `r`, `w`, `f`, or `cd`, a
  backslash before a space, a tab, or another backslash makes that character
  part of the name, so `B my\ notes` opens `my notes`.  In sam a name ends at
  the first blank and a backslash is always part of it; before any other
  character it still is.  deadpixi's sam takes a backslash before any
  character, and its `e`, `r`, `w`, and `f` take the rest of the line.  Names
  are printed as they are, without backslashes.  `-B` and `open` add the
  backslashes to the commands they give.  A name with a newline in it still
  cannot be given.  No recorded case has a backslash in a name.
- In a file name given to `B`, `b`, `D`, `e`, `r`, `w`, `f`, or `cd`, a `~`
  that begins it, alone or before a `/`, stands for the home directory
  (`$HOME`), as in a shell; `~user` does not.  sam takes the `~` as part of
  the name.  Names on the command line are taken as they are, since the shell
  has seen them.  A file in the home directory is shown with `~` in its place
  unless it is in the current directory, where sam already names it relative
  to that: in the menu (the name in `Hmovname`), in the lines that `b`, `B`,
  `e`, `f`, and `n` print, in what `w` prints, and in messages.  `X` and `Y`
  match the name as it is shown, and the files are in the order of their
  names as shown, so `n` lists them in the menu's order.  A relative name
  whose first directory is called `~` is shown, as `QuoteName` gives it,
  with `./` before it.  The file's own name is still the path, which is what
  `$samfile` holds.  The recorded cases run with the current directory as
  the home directory, so none of them shows a name differently.
- The write-time check ("write might change good version") compares
  modification times exactly rather than to the second, so it also catches a
  change made within a second of the last read.
- A command that fails takes back every change it made.  sam misses the last
  few it made to a file, which it is still merging into one: the next change
  to that file makes them as well, and a change to another file first makes
  sam panic (`flushmerge seq mismatch`).  With a terminal, sam writes the
  error message into the command window first, which logs them with the
  rest, so the fault shows mainly in line-editor mode.  The case `errormerge`
  in `testdata/g` shows both.
- A command that fails leaves the current file unread if it has not been
  read yet, as the file named at start-up has not before the first command
  that needs it.  sam marks it read whatever the failure, without reading
  it, so a window opened on it afterwards showed it empty, and what was
  typed there, once written, replaced the file.  Only a failure to read the
  file itself marks it read, as in sam, so that it is not read again.  Line-
  editor mode reads the current file before each command, so only a
  terminal sees the difference: the scenario `unreaderror` shows it.
- Remote mode (`-r`, `-s`, `-t`) is gone.
- When the session ends with changes unwritten, the files are saved whole
  under `$XDG_STATE_HOME/gamgee` (`~/.local/state/gamgee`), one directory to
  a save, instead of in `~/sam.save`, and the next session opens them again,
  as changes to what is on disk.  A fault in the host (a Go runtime error, not
  only sam's own `panic`) saves them too.  With `-R`, where the host serves a
  sam terminal, it still writes `sam.save`, which is what the recorded cases
  `rescuesave`, `rescuenameless`, `eofrescue`, and `panicrescue` assert.
  Either way a file with the `norescue` option, or that a `norescue` pattern
  in the configuration file names, is left out, and a session whose default
  is `norescue` opens no saves.
- With a window, the host also saves those files as it goes, once two
  seconds have passed since the terminal last sent anything, or twenty
  since the first change not yet saved, so that a process killed outright
  loses only what changed since.  The save is kept under `running` in the
  same directory, locked while the editor runs, and the next session opens
  it once the lock has gone.  sam saves only as it ends.  Line-editor mode and
  `-R` do not save as they go.

## Other differences from plan9port's C sam

- Shell commands (`!`, `<`, `>`, `|`) started in line-editor mode do not inherit
  sam's standard input; they read from `/dev/null`.  The C sam reads its input
  one byte at a time so that a command such as `!cat` can consume the lines that
  follow it.  This is inherited from the Go port and is not covered by the corpus.
- Text is held in memory rather than in a temporary file.

## The terminal

The terminal is derived from the Go port of plan9port's samterm, and what the
host is told when the user does something is unchanged except as listed
here.  It is checked by the scenarios in `internal/term/testdata/scenario`,
which were written for Gamgee; no other samterm has been run against them.

Differences from samterm that are meant:

- Keys are bound through a table, with the commands of deadpixi's sam, rather
  than fixed.  The defaults are listed in `doc/config.example.toml`.
- Backspace or Delete with text selected deletes the selection and no more.
  samterm's code reads as if it goes on to delete one more character; that
  was not checked by running it.
- Left and Right with text selected put the cursor at that end of the
  selection without moving further.
- Moving the cursor with a key ends the run of typing that Escape selects.
  In samterm and in deadpixi's sam the left and right keys do not, so typing,
  moving left past where the typing began, and pressing Escape gives a
  selection that runs backwards.
- Text that has been typed is reported to the host before anything else is
  said to it.  samterm can ask the host about positions that lie after typing
  it has not reported yet, and the answer is then for the wrong place.
- Up and Down keep the cursor's column, with a tab reaching the file's next
  tab stop, so the cursor goes straight down from a line indented with spaces
  to one indented with tabs.  deadpixi's sam counts characters.  Pressed one
  after another they aim for the column the first started from, so a line
  too short to reach it, or a tab that spans it (the cursor stops before the
  tab), does not move the cursor to the left for good.  The column is counted
  along the line of the file, not the row of the window, and is the place
  across the screen only in a monospaced font.
- With button 1 held, button 2 cuts and button 3 pastes, as in deadpixi's
  sam.  As in acme, a paste chord that follows a cut chord in the same
  window, before every button is let go, undoes the cut instead, and a cut
  chord after a paste chord undoes the paste.  So 1-2-3 copies the selection
  and 1-3-2 takes back a paste, and either way the file is marked changed
  only if it was before.  In deadpixi's sam 1-2-3 pastes the text back as a
  change of its own, and 1-3-2 pastes and then cuts what was pasted.  With
  nothing selected 1-2-3 does nothing, and with nothing to paste so does
  1-3-2.  A second cut or paste chord in a row, before every button is let
  go, does nothing, as in acme, so 1-3-3-2 also takes back the paste.  In
  the command window, which the host keeps no undo for, the chords cut and
  paste as usual.
- Control-F completes the file name before the cursor, in any window, as
  in acme; neither sam can.  The host works it out, since it has the files
  and the current directory, and the terminal types the answer.  Unlike
  acme, it adds nothing after the whole name of a file, where acme adds a
  space, lists nothing when the names agree on no more, and leaves out
  names that begin with a dot unless what was typed does.
- The wheel scrolls, by the same number of lines up as down.  deadpixi's sam
  scrolls two lines up for one down: it asks the host for the origin two
  lines above the character before the top of the window.  Lines are counted
  as the window shows them, so a line that wraps counts once for each row,
  except when scrolling up into text the terminal has not been sent, where
  the host counts and a wrapped line counts once.
- Page Up and Page Down scroll by a window less one line, in the same way.
- Button 1 held with the pointer above or below a window's text scrolls the
  window toward it, as in acme, so that a selection can take in more than
  the window shows.  Neither sam does; plan9port's libframe can, for acme,
  but samterm does not ask it to.  The window scrolls a step when the
  pointer leaves the text and another every tenth of a second after, while
  the button is held: a line for each line's height that the pointer is
  beyond the text, and one more, but no more than the window holds.  A step
  waits until the host has sent the text that the last one brought into
  view.  Scrolling down stops once the end of the file is in view, as in
  acme.  So that the text can arrive, the terminal reads what the host sends
  while a selection is being made; samterm reads it once the button is let
  go, as it still does for the other gestures.
- When the host makes current a file that has no window, as `B` and `b` do,
  the terminal opens one at once where a click would put it during a sweep:
  below the command window, or over the whole screen if there is too little
  room there.  samterm has the user sweep it.  Either way the new window is
  the one that commands apply to from then on, so the line that `gamgee -B
  name:line` and `open` send after `B` is found in that file. Before, the
  terminal opened no window, and the line was looked for in the file whose
  window was current.  Typed in the command window, `B` leaves the keyboard
  there, as in samterm.  Since the first command after start-up reads the
  first file named, that file gets a window then, unless the command makes
  another file current.  Choosing a file without a window from the button 3
  menu still asks for a sweep.
- The button 2 menu has `open` in place of `plumb`, and no `<rio>`.  The
  exchange with the window system's snarf buffer that `<rio>` did by hand
  happens by itself: see "The clipboard" in the README.  The `exchange`
  command is still there for a key.
- Typing over a selection saves the text in sam's snarf buffer, as in sam,
  but does not put it on the system clipboard.
- A scroll bar does not pull the pointer into itself.  Instead the pointer may
  stray up to three bar widths to either side while a button is held;
  further away, releasing the button does nothing.
- A menu does not move the pointer onto the item last chosen.  If the menu had
  to be shifted to fit on the screen, that item is still the one highlighted,
  and releasing the button without moving chooses it.
- Each character is shaped and drawn on its own.  There are no ligatures, and a
  combining mark is given a place of its own rather than sitting on the letter
  before it.
- The window's close button asks the host to end as `q` does, and it warns
  in the same way.  Where a second `q` throws unwritten changes away, a second
  close saves them in Gamgee's state directory, as a lost terminal does.  If
  the host is busy, the request waits for it; a second request while it
  waits closes the window at once, and the host saves what it can.  Closing
  samterm's window ends the session as a lost terminal, which saves to
  `sam.save`.
- SIGHUP, SIGINT, and SIGTERM end the session in the same way, and a shell
  command still running is killed so that the host can save.  sam saves on
  SIGHUP and ignores SIGINT.  A broken pipe on standard error is ignored.

Not done yet:

- The `cmd` binding, which in deadpixi's sam runs a command without showing
  it, behaves as `send`.
- Reloading is checked when the window regains the focus and after shell
  commands, not as soon as a file changes.

## The protocol

The messages between host and terminal are plan9port's, version 2, with these
additions.  The host sends the new H messages only when a terminal has asked
for them, so the 84 recorded protocol cases are unaffected.

| Message | Meaning |
|---|---|
| `Texportsnarf` | Send the whole snarf buffer.  Answered by `Hsnarf`. |
| `Hsnarf` n[4], then n bytes | The snarf buffer. |
| `Timportsnarf` n[4], then n bytes | Replace the snarf buffer.  Answered by `Hsnarflen`. |
| `Tfeatures` bits[4] | Which additions the terminal understands.  Bit 0: send `Hoptions`. |
| `Hoptions` tag[2] tab[2] flags[2] | A file's tab width, and whether it expands tabs (bit 0) and indents (bit 1). |
| `Tcheckdisk` | Look for files that have changed on disk.  The host unlocks the terminal once it has sent what reading them again changed. |
| `Tquit` | End as `q` would, but save files with unwritten changes, as on losing the terminal, rather than throw them away. |
| `Tmessage` text[] | Show a line in the command window, where the host's own complaints go, such as why `open` could not open something.  The host unlocks the terminal once it has. |
| `Tcomplete` tag[2] p[4] | Complete the file name that ends at p.  Answered by `Hcomplete`, after which the host unlocks the terminal. |
| `Hcomplete` tag[2] p[4] text[] | What to type at p to complete the name there; nothing if there is nothing to add. |
| `Tundo` tag[2] bits[2] | Undo the file's last `Tpaste` (bit 0), then its last `Tcut` (bit 1), each only if nothing else has changed the file since: put the text back, selected, and mark the file changed only if it was before.  Then tell the terminal the selection and unlock the file with `Hunlockfile`.  A paste over a selection is a `Tcut` and a `Tpaste`, so undoing it takes both bits. |

`Tstartsnarf` and `Tsetsnarf`, which exchange at most 32000 bytes, still work
but Gamgee's terminal does not use them.
