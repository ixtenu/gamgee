# Gamgee

Gamgee is a variant of the
[sam](https://en.wikipedia.org/wiki/Sam_(text_editor)) text editor, written in
Go as a single executable with no dependency on Plan 9 from User Space.  See
[Screenshots](#screenshots) below.

## Status

Both halves of sam exist: the command language (`gamgee -d` is a line editor, as
`sam -d` is) and the graphical interface, with sam's windows, menus, and mouse.

The graphical interface is new.  It has had a first look by a person, under
Wayland and X11, which found typing, chords, and the wheel working; it has not
yet had daily use.  Beyond that it is tested by scripts that drive it on a grid
of characters, by random input, by drawing it off screen and checking pixels,
and by running the real program under a headless Wayland compositor.  Expect
rough edges, and see [Trying the graphical
interface](#trying-the-graphical-interface) and [TODO.md](TODO.md).

Linux is the only platform tried.

## Building and running

    nix-shell                   # Go, and the libraries the interface needs
    go build ./cmd/gamgee
    ./gamgee [file ...]         # the graphical interface
    ./gamgee -d [file ...]      # the line editor
    ./gamgee -B file[:line] ... # open files in a gamgee that is already running
    ./gamgee -E file[:line] ... # the same, and wait until they are closed

Go 1.26 or later is required.  The graphical interface is drawn with
[Gio](https://gioui.org), which needs a C compiler, `pkg-config`, and the
development files for Wayland, X11, xkbcommon, EGL, and Vulkan; `shell.nix`
provides them, along with plan9port's sam for cross-checking.

To build without any of that, leaving the line editor only:

    go build -tags nogui ./cmd/gamgee

### Installing

    nix-shell --run make                # builds ./gamgee
    make install PREFIX=$HOME/.local    # for yourself
    sudo make install                   # or for everyone, under /usr/local
    make uninstall PREFIX=...           # with the PREFIX it was installed with

This installs the program, its icon, and a desktop entry that puts Gamgee among
the desktop's programs and offers it for text files.  The entry starts the
program by its full path, so `PREFIX/bin` need not be in the desktop's `PATH`.
`DESTDIR` puts the files in a directory of their own, as a package is made.
`make install` builds nothing if `./gamgee` is up to date, so it can be run
outside the nix shell after `make` inside it.

On Wayland the window's icon comes from the desktop entry, so a gamgee that has
not been installed has none there.  On X11 the window sets its own.

## Using the graphical interface

It works as sam does; `sam(1)` and the paper *The Text Editor sam* describe it.
In brief:

- **Button 1** (left) selects text, and makes the window under it current.  A
  double click selects a word, a line, or the text between brackets or quotes.
  Held with the pointer above or below the window's text, it scrolls the window
  that way, faster the further the pointer is from the text, so a selection can
  be longer than the window.
- **Button 2** (middle) is the editing menu: cut, paste, snarf, look, open, and
  the last search.  In the command window the last item is send.  Shift with the
  right button also acts as button 2.
- **Button 3** (right) is the menu of windows and files: new, zerox, resize,
  close, write, then the files.  Choosing a file that has no window, or new,
  changes the cursor to a cross: sweep out a rectangle for the window with
  button 3, or just click to take the space below the command window.
- A menu comes up with the item last chosen under the pointer, so a click
  repeats it.
- **In the scroll bar**, button 1 scrolls back, button 3 scrolls forward, and
  button 2 jumps to a place in the file.
- **The wheel** scrolls three lines at a notch, the same up as down; the
  `[mouse]` table of the configuration file changes how many.  A touch pad
  scrolls as far as the fingers move.
- **Chords**: with button 1 held, button 2 cuts and button 3 pastes.  As in
  acme, with button 1 held throughout, the second of the two undoes the first: 2
  and then 3 copies the selection, and 3 and then 2 takes back a paste.  Either
  way the file is left as it was and not marked changed.
- Commands are typed in the command window at the top.  A file that a command
  makes current, as `B` does, gets a window below the command window if it has
  none, and later commands apply to it; sam has a window swept for it instead.

The default keys:

| Key | Does |
|---|---|
| arrows | move the cursor; Up and Down keep its column, counting tabs to the file's tab stops |
| Home, End (Control-A, Control-E) | start and end of the line |
| Page Up, Page Down | scroll by a window |
| Backspace (Control-H), Delete | delete a character |
| Control-W, Control-Backspace | delete the word before the cursor |
| Control-U | delete to the start of the line |
| Escape | select what was just typed |
| Control-K | jump between the command window and the file |
| Control-X, Control-C, Control-V | cut, snarf, paste |
| Control-Q | exchange the snarf buffer with the system clipboard |
| Control-S | write the file |
| Tab | a tab, or spaces if the file's `expand` option is set |
| Control-Tab | always a tab |
| Control-F | complete the file name before the cursor (below) |

Keys and chords can be rebound in the configuration file.

## What differs from sam

The command language is plan9port sam's, with these additions.

**Options.**  Each file has editing options:

| Option | Meaning | Default |
|---|---|---|
| `tab=N` | width of a tab stop, in columns | 8 |
| `expand` / `noexpand` | typing a tab inserts spaces | `noexpand` |
| `indent` / `noindent` | new lines keep the previous line's indentation | `noindent` |
| `trim` / `notrim` | writing the file removes white space from the ends of its lines | `notrim` |
| `finalnl` / `nofinalnl` | writing the file ends its last line with a newline | `nofinalnl` |
| `reload` / `noreload` | reload the file when it changes on disk | `reload` |
| `crlf` / `nocrlf` | writing the file ends its lines in CR LF | what the file had, else `nocrlf` |
| `rescue` / `norescue` | save the file's unwritten changes for the next gamgee (below) | `rescue` |

The `o` command prints the current file's options, or sets the ones it is given:

    o                           print this file's options
    o tab=4 expand              4-column soft tabs in this file
    X/\.go$/ o tab=8 noexpand   hard tabs in every Go file

A file's options are, from weakest to strongest: the built-in defaults, the
`[options]` table of the configuration file, the `-o` and `-a` flags, the line
endings the file had when it was read, the `.editorconfig` files that apply to
the file (`indent_style`, `indent_size`, `tab_width`,
`trim_trailing_whitespace`, `insert_final_newline`, `end_of_line`), and what `o`
has set; above them all, a `norescue` pattern of the configuration file (below).
A change shows in the file's windows at once.  `indent_size` and `tab_width`
both set `tab`; given both, it is the indent size with `indent_style = space`
and the tab width otherwise.  `charset` and `end_of_line = cr` are ignored, and
`insert_final_newline = false` leaves a file's end as it is.

**Line endings.**  Reading a file turns each CR LF into a plain newline, so the
CRs are not shown and `$` in a pattern matches before them.  If most of the
file's lines ended in CR LF, its `crlf` option is set, and writing it ends every
line in CR LF again.  A CR that is not followed by a newline is kept, so a file
whose lines all end in CR LF is written back exactly as it was.  If writing a
file will change some of its line endings, because it mixes the two kinds or
`.editorconfig` asks for the other kind, a warning says so when it is read.
Text from shell commands (`<`, `|`) is not converted, nor is text sent to them.

**Bytes that are not text.**  A file need not be UTF-8 throughout.  Each byte
that is not part of a UTF-8 character, and each NUL, is shown as � and kept:
writing the file puts the byte back as it was, so a file in Latin-1, or a binary
one, can be edited without losing what is in it.  Reading such a file warns,
with the number of these bytes.  The output of shell commands is read the same
way, and text sent to commands has the bytes back, so
`,| iconv -f latin1 -t utf-8` converts a Latin-1 file.  A U+FFFD that is in the
file is a character like any other.  The bytes cannot be searched for, and the
system clipboard gets � in their place.

**Trailing white space.**  With `trim` set, `w` (and write in the menu) takes
the spaces and tabs off the ends of lines, in the file on disk and in the text
being edited, as one change that `u` undoes.  Only writing the whole file does
this; `w` with an address writes what it is given.

**Final newline.**  With `finalnl` set, writing the whole file adds a newline at
its end if its last line has none, in the file on disk and in the text being
edited, as one change that `u` undoes (with the white space that `trim` takes
off, if both are set).  An empty file stays empty.

**File names with spaces.**  In a file name given to a command (`B`, `b`, `D`,
`e`, `r`, `w`, `f`, `cd`), a backslash before a space, a tab, or another
backslash makes it part of the name: `B my\ notes.txt` opens `my notes.txt`.
Any other backslash is part of the name, as in sam.  Names are shown without the
backslashes; `open` and `gamgee -B` add them themselves.

**The home directory.**  A file name given to a command that begins with `~`,
alone or before a `/`, is in the home directory, as in a shell: `B ~/notes.txt`,
`cd ~/src`.  Files there are shown the same way, in the menu of files and in
what commands print, unless they are in the current directory, whose files are
shown relative to it as in sam.  `X` matches the names as they are shown.
`~user` is not expanded, and a file in a directory that really is called `~` is
shown, and can be given, as `./~/name`.

**Reloading.**  A file that has changed on disk and has no unsaved edits is
reloaded, with a notice in the command window.  This is checked after every
shell command (`!`, `<`, `>`, `|`) and whenever the editor's window regains the
focus.  The reload is one undo step.  A file with unsaved edits is never
reloaded; the change is reported once, and `w` still warns before overwriting
it.

**Closing the window.**  The window's close button does what `q` does: if no
file has unwritten changes, gamgee ends; if some do, the window stays and the
command window says `?changed files`.  Pressed again with nothing changed in
between, it ends gamgee all the same, but where a second `q` throws the changes
away, the close button keeps them, as below.  If gamgee is busy, it answers once
it is done; pressing the button again before then closes the window at once and
stops any shell command that is running.

**Unwritten changes.**  If gamgee ends while files have changes that have not
been written, because the close button was pressed twice, a signal ended it (the
terminal it was started from went away, Control-C there, or the session ended),
or it failed, it saves those files whole under `$XDG_STATE_HOME/gamgee`
(`~/.local/state/gamgee`), each under its full name in a directory of its own,
and says where on standard error.  The next gamgee started opens them again,
marked changed, and lists them in the command window: `w` puts a file back, `D`
twice drops it, and `u` shows what is on disk now.  If a file has changed on
disk since, the first `w` warns.  A save is kept for two weeks after it is
opened, in `restored`.  sam writes `~/sam.save` instead, a script that needs
plan9port to run.

So that nothing is lost when gamgee has no chance to save at the end, when it is
killed outright (`kill -9`, the kernel running out of memory) or the power
fails, it also saves those files as it goes: two seconds after you stop, or
every twenty seconds if you never do.  That save is kept in `running` and is the
same kind of save; while gamgee runs it is not touched, and once it has gone,
however it went, the next gamgee started opens it again, so at most the last few
seconds are lost.  Text typed but not yet sent on to be edited (part of a line
at most) is not in it.  When gamgee ends with nothing unwritten, it deletes the
save; `q` twice, which throws changes away, does too.

A file with the `norescue` option is never saved there: if gamgee ends with it
changed, the changes are lost, and gamgee says only how many such files there
were, not their names.  This is for text that must not be copied out of where it
is kept, such as a file on an encrypted mount (gocryptfs, EncFS, VeraCrypt) or
the decrypted copy that a tool like `gpgedit` hands an editor.  `o norescue`
covers one file, `gamgee -o norescue` one session, and `rescue = false` in the
configuration file every session.  A session started with `norescue` as its
default also leaves the saves of earlier sessions alone, for the next gamgee to
open.  Since changes are saved as they are made, set `norescue` before changing
such a file: `o norescue` afterwards deletes what was saved of it, but the text
has been on disk.

Where such files are kept can be named once instead, in the configuration file:

    norescue = ["~/Private", "/dev/shm"]

A file that one of these patterns names always has `norescue`, whether it was
named at the start or opened later, and `o rescue` only warns.  A pattern is a
glob of the kind `.editorconfig` files use (`*`, `**`, `?`, `[...]`, `{a,b}`)
and starts with `/`, with `~` for the home directory, or with `**`.  It is
matched against the file's full name and every directory above it, so a
directory covers everything in it, and symbolic links are followed both in the
name and in the pattern.

**The clipboard.**  Cut and snarf put the text on the system clipboard.  Paste
takes the clipboard if another program has changed it since.  Text that is
replaced by typing over a selection goes to sam's snarf buffer only, so the
clipboard survives it.

**Opening things.**  `open` in the button 2 menu opens what the selection names,
or the file name around the cursor if nothing is selected: a text file in the
editor (`name:12` goes to line 12), anything else, including URLs, in the
program the desktop uses for it, as `xdg-open` would.  This takes the place of
Plan 9's plumber.  What cannot be opened, and why, is said in the command
window.

**Completing file names.**  Control-F, in any window, completes the file name
before the cursor as far as the names in its directory agree: with `foobar` and
`foobaz` there, `B fo` becomes `B fooba`.  A directory's whole name gets a `/`,
so that Control-F goes on into it.  Nothing is added if no name matches, if the
names agree on no more, or if the cursor is not at the end of a name, and the
names are not listed.  Names that begin with a dot are offered only for a start
that begins with one.  In the command window the name is read as commands read
one, and a space in what is added gets its backslash.  In a file, a relative
name is in the file's directory, as for `open`, and a name can follow `=` or
`:`.  A `~` at the start is the home directory.

**One window for many invocations.**  `gamgee -B file` opens the file in a
gamgee that is already running instead of starting another: the one the command
was started from (its shell commands have `GAMGEE_SOCKET` set), or else the
newest.  `gamgee -B file:12` selects line 12 of it.  It returns at once.
`gamgee -E file` does the same but returns only once the file has been closed
there, with `D` or by closing its last window, or the editor has quit; so
`EDITOR='gamgee -E'` serves git, `crontab -e`, and `sudoedit`, which wait for
their editor to finish.  It exits with 1 if the editor is killed first.  With no
gamgee running, `-E` starts one, which it then is, so it returns when that is
quit.  Do not let one of the editor's own shell commands, such as `!git commit`,
run `gamgee -E`: the editor waits for the command and the command for the
editor, until the window is closed twice.

**Configuration.**  Fonts, colors, keys, chords, the wheel, the shell, and
default options: see [doc/config.example.toml](doc/config.example.toml).
Problems with the file are reported in the command window as gamgee starts.  If
the default file has a mistake in it, gamgee starts with the built-in settings,
but keeps what the file says about saving unwritten changes (`norescue`, and
`rescue` in `[options]`); if it cannot read that, as when the file cannot be
parsed and has the word `rescue` in it, it saves nothing that session, nor opens
earlier saves.  A file named by `-config` that has a mistake in it stops gamgee
from starting.

**Flags.**

    -d            line-editor mode
    -B            open the files in a running gamgee
    -E            the same, and wait until it has closed them; for $EDITOR
    -o options    default options, in the o command's syntax; may be repeated
    -a            the same as -o indent
    -config file  read this configuration file instead of the default
    -version      print the version

Remote editing (`-r`) is gone.

[doc/compat.md](doc/compat.md) lists every known difference in behavior, and
[TODO.md](TODO.md) what is known to be wrong or missing.

## Trying the graphical interface

Things that only a person at the machine can check, roughly in order of how
likely they are to need attention:

- The wheel's speed on other compositors.  `gamgee -debug-input` prints every
  pointer and key event the window system delivers, which shows what a mouse
  really sends.
- Keys that do not arrive, or type something as well as running a command.
- Text: the font named in the configuration file, fonts that are not monospaced,
  and scripts other than Latin.  Each character is drawn on its own, so there
  are no ligatures and a combining mark gets a place of its own.
- A scale factor that is not a whole number on X11, where it comes from
  `Xft.dpi`, or from GNOME's text scaling.  Margins, borders, and the scroll bar
  should keep their proportions to the text.  KDE Plasma's Wayland session has
  been tried at 135%, with the window moved between that screen and one at 100%;
  KWin scales the window itself there.
- `EDITOR='gamgee -E'` with git, `crontab -e`, and `sudoedit`.  The tests check
  the waiting, not those programs.

## Testing

    go test ./...               # in nix-shell
    go test -tags nogui ./...   # anywhere; leaves out the drawing test and the window

- `internal/core/testdata` holds the cases for the command language, most of
  them recorded from plan9port's C sam.  `doc/compat.md` says how to run them
  against another sam.
- `internal/term/testdata/scenario` holds scripts of mouse and keyboard input
  with the screens they should produce, drawn in characters.  They run the
  terminal against the real host.  `go test ./internal/term -update-scenarios`
  rewrites the expected screens; read the diff before keeping it.
- `TestRandomInput` in `internal/term` throws random mouse and keyboard input at
  the terminal and host and fails if either breaks or they fall out of step.
  `-random-seeds` and `-random-events` make it try harder; 1500 and 2000 take a
  few seconds.
- `go test ./internal/gui -png DIR` saves the pictures that the drawing test
  checks.
- The tests in `cmd/gamgee` named `TestWindow...` run the program itself, window
  and all, under a headless Wayland compositor (weston) and an X server on it
  (Xwayland), which nix-shell provides.  They send it commands through the
  socket that `-B` uses, and signals, press its close button and drive its mouse
  on X11, and check what it writes and saves.  `-short` leaves them out, as does
  a shell without weston.

## Layout

    cmd/gamgee        the command
    internal/core     the host: command language, files, undo (from plan9port)
    internal/term     the terminal: windows, menus, typing; no drawing
    internal/frame    lays out the text of one window
    internal/gui      the window: Gio events in, painting out
    internal/cells    draws the terminal's display in characters, for tests
    internal/link     joins host and terminal in one process
    internal/proto    the messages they exchange
    internal/keys     commands, key bindings, and chords
    internal/config   the configuration file
    internal/remote   the socket behind -B and -E
    internal/opener   what "open" does with a piece of text

## Origin

The host and terminal are derived from the Go ports of sam and samterm on the
`goport` branch of [plan9port](https://github.com/9fans/plan9port).  The key
commands and chords follow [deadpixi's sam](https://github.com/deadpixi/sam).
See [LICENSE](LICENSE).

## Screenshots

Default colors and font (Go Mono):

![Gamgee with default colors and Go Mono](doc/img/gamgee-default.png)

Customized dark colors and a custom font (Cascadia Mono):

![Gamgee with dark colors and Cascadia Mono](doc/img/gamgee-dark.png)
