# NAME

`gamgee` — multi-file text editor with structural regular expressions

# SYNOPSIS

`gamgee` \[`-a`\] \[`-d` \| `-t`\] \[`-c` *file*\] \[`-l` *file*\]
\[`-o` *options*\] \[*file ...*\]\
`gamgee` `-S` \[`-a`\] \[`-n`\] \[`-c` *file*\] \[`-o` *options*\]
*script* \[*file ...*\]\
`gamgee` \[`-S`\] \[`-a`\] \[`-n`\] \[`-c` *file*\] \[`-o` *options*\]
\[`-e` *script*\] \[`-f` *sfile*\] \[*file ...*\]\
`gamgee` `-B` \[`-q`\] *file ...*\
`gamgee` `-E` \[`-q`\] \[`-t`\] \[`-a`\] \[`-c` *file*\] \[`-o`
*options*\] *file ...*\
`gamgee` `-V`\
`gamgee` `-h`

# DESCRIPTION

`gamgee` is a multi-file text editor with graphical and text-mode
interfaces and a command language built around structural regular
expressions. It edits in-memory copies of external files. Each copy is
called a *file* below. The open files are listed in a menu available
through mouse button 3 or the `n` command. Each file has an associated
name, usually the name of the external file from which it was read, and
a modified state that indicates whether the editor's copy differs from
the external file. An external file is not read until it first becomes
the current file—the file to which editing commands apply—whereupon its
menu entry is printed. In graphical and text modes, when one or more
files are named on the command line (without `-l`), the first file
becomes current and opens immediately; any additional files remain
unread in the file menu until opened.

Options follow GNU `getopt_long(3)` conventions: every option has both a
short form and a long form, short options may be combined (such as `-Bq`
or `-Eqta`), options may appear anywhere on the command line, and `--`
ends option parsing. The command-line options are as follows:

`-a`, `--autoindent`  
Enable automatic indentation for new lines. Equivalent to `-o` `indent`.

`-B`, `--open`  
Open the named files in an already-running graphical or text-mode
`gamgee` instance and exit immediately. If `GAMGEE_SOCKET` is set,
commands are sent to that instance; otherwise they are sent to the most
recently started instance. Cannot be combined with `-d`, `-l`, `-t`, or
stream-editor flags (`-S`, `-e`, `-f`, `-n`).

`-c` *file*, `--config` *file*  
Read configuration from *file* instead of the default location
(`~/.config/gamgee/config.toml` on Unix, or
`%APPDATA%\gamgee\config.toml` on Windows). If *file* cannot be read or
contains an error, `gamgee` exits without starting.

`-d`, `--line-editor`  
Line-editor mode (see [Line-editor mode](#line-editor-mode)). Run
without a graphical or text-mode interface, reading commands from
standard input and writing output to standard output, as in `ed(1)`.
Cannot be combined with `-B`, `-E`, `-t`, or stream-editor flags.

`-E`, `--wait`  
Open the named files in an already-running graphical or text-mode
`gamgee` instance, as with `-B`, and wait until all of them have been
closed (with `D`, by closing their last window, or by quitting). This
makes `EDITOR='gamgee -E'` suitable for programs that wait for an editor
to finish. If the editor terminates abnormally before the files are
closed, `gamgee` exits with status 1. If no instance is running, or if
the target instance is waiting on the shell command that invoked `-E`, a
new `gamgee` session is started for the files (in text mode if `-t` is
given or no graphical display is available) and exits when that session
ends. Cannot be combined with `-d`, `-l`, or stream-editor flags.

`-e` *script*, `--script` *script*  
Add *script* to the commands executed in stream-editor mode. May be
repeated; `-e` and `-f` scripts run in the order given. Implies `-S`.

`-f` *sfile*, `--script-file` *sfile*  
Read stream-editor commands from *sfile* (or standard input if *sfile*
is `-`, provided input does not also come from standard input). May be
repeated; `-e` and `-f` scripts run in the order given. Implies `-S`.

`-h`, `--help`  
Print a summary of command-line options to standard output and exit.

`-l` *file*, `--load` *file*  
Load the editing session saved in *file* (see [Sessions](#sessions)). If
*file* cannot be read or contains an error, `gamgee` exits without
starting. In graphical mode, the saved window dimensions are used as the
initial window size hint, and sub-windows scale proportionally to the
actual window size. Any *file* arguments following `-l` are resolved
against the launch directory and added to the menu after the session is
restored. Cannot be combined with `-B`, `-E`, or stream-editor flags.

`-n`, `--no-print`  
Suppress the default output in stream-editor mode, so only text printed
explicitly (for example, by `p`) is written to standard output. Implies
`-S`.

`-o` *options*, `--options` *options*  
Set default editing options for the session, using the syntax of the `o`
command (see [File options](#file-options)). May be repeated; later
flags override earlier ones.

`-q`, `--quiet`  
With `-B` or `-E`, run the open commands quietly without inserting them
into the command window (as `{ cmd = ... }` bindings do). The opened
file's menu line and any errors or warnings still appear in the command
window. Requires `-B` or `-E`.

`-S`, `--stream`  
Stream-editor mode (see [Stream-editor mode](#stream-editor-mode)). Read
the named files (or standard input if none are given) into a single
buffer with the entire input selected, run the command script on it, and
write the resulting buffer to standard output unless `-n` is given. When
neither `-e` nor `-f` is specified, the first non-flag argument is taken
as the script. Cannot be combined with `-B`, `-d`, `-E`, `-l`, or `-t`.

`-t`, `--tui`  
Text-mode interface (see [Text-mode interface](#text-mode-interface)).
Run the multi-window editor directly inside the terminal rather than
opening a graphical window. Without `-t`, `gamgee` also falls back to
text mode automatically when no graphical display is available
(`WAYLAND_DISPLAY` and `DISPLAY` unset on Linux and BSD, `SSH_TTY` or
`SSH_CONNECTION` set on macOS or Windows, or when built without the
graphical interface). Refuses to start when `TERM` is "dumb" or when
standard input or standard output is not a terminal. Cannot be combined
with `-B`, `-d`, or stream-editor flags.

`-V`, `--version`  
Print the version to standard output and exit.

## Text encoding and line endings

`gamgee` edits UTF-8 text files, and preserves non-UTF-8 bytes and NUL
bytes without data loss. When a file or shell command output contains
bytes that are not part of a valid UTF-8 character, or NUL bytes, each
such byte is displayed as the Unicode replacement character (U+FFFD) and
preserved internally, and a warning reports how many non-text bytes were
found. Writing the file, saving unwritten changes, sending text to shell
commands, or printing in line-editor or stream-editor mode restores the
original bytes verbatim, so files in other encodings can be converted in
place with a filter such as `iconv(1)`. A file containing NUL bytes is
not marked modified when read. In regular expressions, a literal U+FFFD
matches preserved raw bytes as well as literal U+FFFD characters, while
`look` on a selection containing a raw byte matches only that byte.
Copying preserved raw bytes to the system clipboard replaces them with
U+FFFD. NUL bytes in command input are discarded with a warning.

Reading a file converts each CR LF pair into a plain newline (LF), so CR
characters are not displayed and `$` matches the end of a line without a
preceding CR. If most of a file's lines ended in CR LF, its `crlf`
option is enabled automatically and writing the file converts every
newline back to CR LF. Any CR not followed by a newline is preserved
literally. If writing a file will change some of its line endings
(either because the file mixes LF and CR LF or because an option
specifies the other style), `gamgee` prints a warning when reading the
file. On Unix, text read from or sent to shell commands (`<`, `>`, `|`)
is not converted; on Windows, CR LF in shell command output (and in `-d`
and `-f` command input) is converted to LF.

In graphical mode, text is segmented into Unicode extended grapheme
clusters (UAX \#29). Combining marks and multi-codepoint emoji sequences
compose within each cluster, and cursor movement, selection, and
character deletion operate on whole clusters. Command addresses and
regular expressions count individual Unicode code points.

## File names

File names must be valid UTF-8 and may not contain newlines. Non-UTF-8
names are skipped with a warning on the command line and in `B`, `b`,
and `D`, and rejected with an error in `e`, `r`, `w`, `f`, `cd`, `S`,
`L`, `-B`, `-E`, and `open`. Directories cannot be opened as buffers:
they are skipped with a warning on the command line and in mixed `B`
file lists, and rejected with an error when `B` is given only
directories or in `e`, `r`, `L`, `-B`, and `-E`.

In commands that take file names (`B`, `b`, `D`, `e`, `r`, `w`, `f`,
`cd`, `S`, `L`), a backslash escapes a following space, tab, or
backslash so that it is treated as part of the name (for example,
`B my\ notes.txt`). A backslash before any other character is kept
literally. On Windows, a leading `\\` followed by a character other than
space, tab, or backslash is kept as a UNC prefix (for example,
`B \\server\share\file.txt`). Displayed file names omit escape
backslashes.

In file-name commands, a leading `~` (alone or followed by `/`) expands
to the user's home directory (`HOME`, or `USERPROFILE` on Windows if
`HOME` is unset). The form `~user` is not expanded. Files under the home
directory are displayed with a leading `~` in the file menu, command
output, and diagnostics, except for files inside the current working
directory, which are displayed relative to it. A relative path whose
first component is literally named `~` is displayed and specified as
`./~/name`. Files are sorted in menu order by their displayed names, and
`X`, `Y`, and fuzzy `b` match against displayed names. On Windows, file
paths are normalized internally to forward slashes with native drive
letters (`C:/dir/file.txt`) and UNC roots (`//server/share/file.txt`);
both backslashes and forward slashes are accepted on input, and path
comparisons are case-insensitive while preserving on-disk casing.

In command-line arguments (including `-B` and `-E`) and in `B`, `b`, and
`e`, a file name may end in `:`*line*, `:`*line*`:`, `:`*line*`:`*col*,
or `:`*line*`:`*col*`:`, as compilers and `grep(1)` format locations.
Any column number is ignored, and `gamgee` selects that line and scrolls
it into view in graphical mode. An existing external file or open buffer
with the literal name always takes precedence; otherwise, in startup
arguments, `B`, `b`, and `e`, the suffix is stripped only if the base
file exists in the menu or on disk. For a two-number suffix such as
`name:12:3`, if `name` does not exist, `name:12` at line 3 is also
checked. If the line number is past the end of the file, the file still
opens and `gamgee` reports `?address range`. The `D`, `r`, `w`, `f`,
`cd`, `S`, and `L` commands always treat their arguments literally.

## Regular expressions

Regular expressions match substrings of Unicode code points across
lines, using `\n` to represent newlines. A regular expression may never
contain a literal newline character. The elements of regular expressions
are:

`.`  
Match any character except newline.

`\n`  
Match newline.

`\`*x*  
For any character except `n`, match the literal character *x*.

`[abc]`  
Match any character in the brackets. `\n` may be included, and a dash
indicates a character range, as in `a-z`.

`[^abc]`  
Match any character not in the brackets, never matching a newline.
Accepts character ranges as above.

`^`  
Match the empty string at the beginning of the file or immediately after
a newline.

`$`  
Match the empty string immediately before a newline.

Any other character except newline matches itself.

If *r1* and *r2* are regular expressions:

`(`*r1*`)`  
Match what *r1* matches.

*r1*`|`*r2*  
Match what *r1* or *r2* matches.

*r1*`*`  
Match zero or more adjacent matches of *r1*.

*r1*`+`  
Match one or more adjacent matches of *r1*.

*r1*`?`  
Match zero or one match of *r1*.

The operators `*`, `+`, and `?` have highest precedence, then
concatenation, and `|` has lowest precedence. An empty regular
expression stands for the last complete regular expression encountered.
A regular expression matches the longest leftmost substring formally
matched by the expression. Searching in the reverse direction is
equivalent to searching backward with concatenation operations reversed.

## Addresses

An address identifies a substring in a file. In the following,
“character *n*” means the empty string after the *n*th character in the
file, with 1 being the first character. “Line *n*” means the *n*th
match, starting at the beginning of the file, of `.*\n?`. Every file has
a current substring, called *dot*, which is the default address.

## Simple addresses

`#`*n*  
The empty string after character *n*; `#0` is the beginning of the file.

*n*  
Line *n*.

`/`*regexp*`/`  

`?`*regexp*`?`  
The substring that matches *regexp*, searching toward the end (`/`) or
beginning (`?`) of the file, wrapping around to the other end up to the
starting point if necessary. The matched substring may straddle the
starting point. To include a literal question mark in a backward search,
place it in a character class (`[?]`).

`0`  
The empty string before the first line.

`$`  
The empty string at the end of the file.

`.`  
Dot.

`'`  
The mark in the file (see `k`).

"*regexp*"  
Preceding a simple address (default `.`), evaluates the address in the
unique file whose menu line matches *regexp*.

## Compound addresses

If *a1* and *a2* are addresses:

*a1*`+`*a2*  
The address *a2* evaluated starting at the end of *a1*.

*a1*`-`*a2*  
The address *a2* evaluated in the reverse direction starting at the
beginning of *a1*.

*a1*`,`*a2*  
The substring from the beginning of *a1* to the end of *a2*. If *a1* is
omitted, `0` is assumed. If *a2* is omitted, `$` is assumed.

*a1*`;`*a2*  
Like *a1*`,`*a2*, except that *a2* is evaluated at the end of, and dot
is set to, *a1*.

The operators `+` and `-` have higher precedence than `,` and `;`. In
both `+` and `-` forms, if *a2* is a line or character address with a
missing number, 1 is assumed; if *a1* is omitted, `.` is assumed. If
both *a1* and *a2* are present and distinguishable, `+` may be elided.
If *a2* is a regular expression delimited by `?`, the direction of `+`
or `-` is reversed. It is an error for a compound address to represent a
malformed substring (with its end before its start).

Useful address idioms:

*a1*`+-` (*a1*`-+`)  
Selects the line containing the end (or beginning) of *a1*.

`0/`*regexp*`/`  
Locates the first match of *regexp* in the file (unlike `0;//`, this
does not set dot first).

`./`*regexp*`///`  
Finds the second following occurrence of *regexp*.

`.,/`*regexp*`/`  
Extends dot through the next match of *regexp*.

## Commands

In the descriptions below, text delimited by slashes may use any
printable character except ASCII alphanumerics and backslash as the
delimiter. Any number of trailing delimiters may be elided, with
multiple elisions representing empty strings, but the first delimiter
must always be present. In delimited text, a literal newline may not
appear; `\n` represents a newline, and a backslash before the delimiter
quotes it. In `a`, `c`, and `i`, `\\` produces a single backslash, and a
backslash before any other character is kept literally.

Most commands may be prefixed with an address to specify their range of
operation. Commands that do not accept an address are marked with **\***
below. If an address is omitted, dot is used, except for `w`, which
defaults to `0,$`. In the descriptions below, “range” refers to the
effective address. Many commands set dot as a side effect, generally to
the result of the change: the empty string after a deletion, the newly
inserted text after an insertion, and so on (see `s` and `e` for
exceptions).

## Text commands

`a/`*text*`/`  
Insert *text* after the range and set dot to the inserted text. May also
be written across multiple lines, terminated by a line containing a
single period:

    a
    lines
    of
    text
    .

`c` or `i`  
Like `a`, except that `c` replaces the range and `i` inserts before the
range.

`d`  
Delete the text in the range and set dot to the resulting empty string.

`s/`*regexp*`/`*text*`/`  
Substitute *text* for the first match of *regexp* in the range and set
dot to the modified range. In *text*, `&` expands to the matched
substring, and `\`*d* (for a digit *d* from 1 to 9) expands to the
substring matched by the *d*th parenthesized subexpression. A backslash
quotes `&`, the delimiter, or another backslash. If `s` is followed
immediately by a number *n*, as in `s2/x/y/`, the *n*th match in the
range is substituted. If followed by `g`, as in `s/x/y/g`, all matches
in the range (starting from the *n*th, if *n* is given) are substituted.

`m` *a1*  

`t` *a1*  
Move (`m`) or copy (`t`) the range to after *a1* and set dot to the
moved or copied text.

## Display commands

**\*** `P`  
Print the current file's menu line. Takes no arguments.

`p`  
Print the text in the range and set dot to the range.

`=`  
Print the line address and character address of the range.

`=#`  
Print only the character address of the range.

## File commands

**\*** `b` *file-list*  
Set the current file to the first file in *file-list* that is already in
the menu. If no file matches exactly, `gamgee` compares each name
against the basename of each open file's displayed name, and then
selects the first open file whose displayed name contains the name as a
substring (skipping the command window and nameless files, and checking
regular files before falling back to `W` shell windows). Trailing
`:`*line* references are supported on both exact and fuzzy matches. An
empty argument (`b` followed by a space) selects a nameless file without
fuzzy matching. The list may instead be written `<`*shell-command*, in
which case file names are taken as whitespace-separated words from the
command's standard output and no fuzzy matching is performed.

**\*** `B` \[*file-list*\]  
Like `b`, except that file names not already in the menu are added, all
names in the list are examined, and the last named file becomes current.
No fuzzy matching is performed. With no arguments, creates a new empty
nameless file. Supports `<`*shell-command* and `:`*line*.

**\*** `n`  
Print the menu of files. Each line has three status columns, a space,
and the displayed file name:

`'` or space  
Modified or clean.

`-`, `+`, or `*`  
Unread, read (or one window open in graphical mode), or more than one
window open.

`.` or space  
Current file or not.

**\*** `D` \[*file-list*\]  
Delete the named files (or those output by `<`*shell-command*) from the
menu. If no files are named, the current file is deleted. It is an error
to delete a modified file, but a subsequent `D` deletes it anyway.

## I/O commands

**\*** `e` \[*filename*\]  
Replace the file with the contents of the external file and set dot to
the beginning of the file. Always sets the file's name. Supports
`:`*line*.

`r` \[*filename*\]  
Replace the range with the contents of the external file and set dot to
the inserted text. Sets the file's name if it has none.

`w` \[*filename*\]  
Write the range (default `0,$`) to the external file. Sets the file's
name if it has none. When writing the whole file, applies `trim` and
`finalnl` if enabled (updating the buffer as a single undoable change),
and writes CR LF line endings if `crlf` is enabled. If writing to the
file's own name and the external file has changed on disk since it was
last read or written, `gamgee` warns without writing; a second `w`
overwrites it.

**\*** `f` \[*filename*\]  
Set the file's name (if given) and print its menu line.

If *filename* is omitted from `e`, `r`, or `w`, the current file name is
used.

`<` *shell-command*  
Replace the range with the standard output of *shell-command*.

`>` *shell-command*  
Send the range to the standard input of *shell-command*.

`|` *shell-command*  
Send the range to the standard input of *shell-command* and replace the
range with its standard output.

**\*** `!` *shell-command*  
Run *shell-command*.

**\*** `cd` \[*directory*\]  
Change the working directory to *directory* (default `HOME`) and update
the displayed paths of open files accordingly.

In `<`, `>`, `|`, and `!`, if *shell-command* is omitted, the last shell
command of any type is repeated. Shell commands are run via the
configured shell: on Unix, this defaults to `/bin/sh` and runs as
`shell -c command`; on Windows, it defaults to `COMSPEC` (falling back
to `cmd.exe`), invoking `cmd.exe` with `/s /c`, PowerShell
(`powershell.exe` or `pwsh.exe`) with `-NoProfile -Command`, and POSIX
shells with `-c`. Commands receive `samfile` and `%` set to the current
file's path (using backslashes for `cmd.exe` on Windows), `samline`,
`samcol`, `samdot`, `samword`, and `sammod` describing dot and the
file's modified state (see [ENVIRONMENT](#environment)), and
`GAMGEE_SOCKET` and `GAMGEE_SHELL_TOKEN` set in graphical mode. Standard
input for `!` and `<` is the null device (`/dev/null` on Unix). On Unix,
in graphical, text, and interactive line-editor modes, shell commands
run in their own session without a controlling terminal so interactive
programs cannot hang on `/dev/tty`; in graphical and text modes, a
running shell command (or a slow search or loop) can be interrupted with
`C-c` or `interrupt`, which kills the command's process group, rolls
back uncommitted edits, and prints `?interrupt`. In graphical and text
modes, unassigned output (stdout for `!` and `>`, stderr for all four)
is written to a private temporary file (`gamgee-*.err` in the system
temporary directory) and the first 200 lines (up to 32 KiB) are
displayed in the command window, with a notice if more output remains in
that file. The file is removed immediately when all output fits in the
command window; otherwise the latest truncated file is kept until
another command produces truncated output or `gamgee` exits. In
line-editor mode, unassigned output goes directly to standard output and
standard error. After any shell command finishes, `gamgee` checks loaded
files for changes on disk (see [File options](#file-options)).

## Loops and conditionals

`x/`*regexp*`/` \[*command*\]  
For each match of *regexp* in the range, set dot to the match and run
*command*, leaving dot at the last match. If *regexp* and its delimiters
are omitted, `/.*\n/` is assumed. Empty matches may occur before every
character and at the end of the range.

`y/`*regexp*`/` \[*command*\]  
Like `x`, but run *command* for each substring that lies before,
between, or after the matches of *regexp*. A regular expression is
required.

**\*** `X/`*regexp*`/` \[*command*\]  
For each file whose menu entry matches *regexp*, make it current and run
*command*. If *regexp* and its delimiters are omitted, *command* runs in
every file.

**\*** `Y/`*regexp*`/` \[*command*\]  
Like `X`, but for files whose menu entry does not match *regexp*. A
regular expression is required.

`g/`*regexp*`/` \[*command*\]  

`v/`*regexp*`/` \[*command*\]  
If the range contains (`g`) or does not contain (`v`) a match for
*regexp*, set dot to the range and run *command*.

Loops and conditionals may be nested arbitrarily, except that at most
one `X` or `Y` may appear in a single command. An omitted command in
`x`, `y`, `g`, or `v` defaults to `p`; an omitted command in `X` or `Y`
defaults to `f`.

## Miscellany

**\*** `C`  
Reload the configuration file (`config.toml` or the file given to `-c`
or `--config`) and re-read `.editorconfig` files for open files,
applying updated fonts, colors, key bindings, mouse settings, shell,
`norescue` patterns, `rescue_max_size`, and default options immediately
while preserving `-o`, `-a`, and explicit `o` settings. If the
configuration file contains an error (or a file specified via `-c` or
`--config` is missing), the error is reported and the active
configuration is left unchanged. If the default configuration file does
not exist, settings reset to built-in defaults. Takes no arguments and
is not recorded for undo.

**\*** `j` \[*n*\]  
Jump backward *n* (default 1) entries in the session's jump history, or
forward if *n* is negative (for example, `j-` or `j-2`), mirroring `u`.
Switching files (with `B`, `b`, `open`, `-B`, or selecting another
window), jumping to an explicit address (such as a line number or
regular expression), and `look` or pattern search record the previous
file, dot, and (in graphical mode) window scroll position (coalescing a
file switch immediately followed by an address on that file into one
entry, and ignoring nested `X`, `Y`, `x`, and `y` loops). In graphical
mode, `j` restores the saved scroll position rather than re-centering
the target, falling back to centering only if edits, resizing, or
zooming pushed the target out of view. Saved positions track subsequent
edits, closing a file removes its entries, and `L` clears the history.
Does not require a current file, is not allowed in stream-editor mode,
and is not recorded for undo.

`k`  
Set the current file's mark to the range without changing dot.

**\*** `L` \[*file*\]  
Replace the current session with the session saved in *file* (default
`~/.local/state/gamgee/session.toml`; see [Sessions](#sessions)). If
*file* cannot be read or is invalid, the current session is left
unchanged. If any open file has unwritten changes, the first `L` reports
`?changed files` without closing anything; repeating `L` for the same
path with no intervening edits discards them and loads the session. Not
allowed in stream-editor mode and not recorded for undo.

**\*** `o` \[*option ...*\]  
Print the current file's editing options when given no arguments, or set
the named options for the current file immediately. Not recorded for
undo.

**\*** `q`  
Quit. It is an error to quit while any file is modified, but a second
`q` succeeds and discards unwritten changes.

**\*** `S` \[*file*\]  
Save the current session to *file* (default
`~/.local/state/gamgee/session.toml`; see [Sessions](#sessions)) and
print the path written. Not allowed in stream-editor mode and not
recorded for undo.

**\*** `u` \[*n*\]  
Undo the last *n* (default 1) top-level commands that changed the
contents or name of the current file, along with any simultaneous
changes to other files. Successive `u` commands step further back in
time. If *n* is negative (for example, `u-` or `u-2`), `u` redoes
changes, moving forward in time. Commands that do not edit files (`C`,
`cd`, `j`, `L`, `o`, `q`, `S`, `u`, `D`) are not undone; `w` itself is
not undone, though changes applied while writing by `trim` or `finalnl`
can be undone.

**\*** `W` \[*shell-command*\]  
Open an interactive dumb-terminal shell window backed by a
pseudo-terminal (see [Shell windows](#shell-windows)). With no
arguments, starts an interactive shell (`-i`) using `shell` under
`[win]` in `config.toml`, falling back to `SHELL`, top-level `shell`,
and `/bin/sh`. With *shell-command*, runs the command via
`shell -c command` using top-level `shell` with `samfile`, `%`,
`samline`, `samcol`, `samdot`, `samword`, and `sammod` set. Not allowed
in line-editor mode (`-d`) or stream-editor mode (`-S`), unsupported on
Windows, and not recorded for undo.

(empty)  
If an address is given, set dot to the range; in graphical mode, the
resulting dot is selected and scrolled into view, while in line-editor
mode it is printed. If neither address nor command is given (a bare
newline), dot is extended to line boundaries and printed; if dot is
unchanged, it is set to `.+1` and printed.

## Grouping and multiple changes

Commands may be grouped inside braces (`{ ... }`), with each command on
its own line. An opening brace accepts an optional address and sets dot
for each sub-command. Sub-commands execute sequentially, but all
addresses are computed against the original file before changes are
applied. Braces may be nested arbitrarily.

When a command makes multiple changes to a file (for example,
`x/re/c/text/`), every change is computed against the original file. If
the changes are in non-overlapping order, they are applied together;
successive insertions at the same address are concatenated in order. If
an error occurs during a command, all changes made by that command are
reverted.

## File options

Each file has a set of editing options:

`tab=`*N*  
Width of a tab stop in columns, from 1 to 32 (default 8).

`expand` / `noexpand`  
Typing Tab inserts spaces up to the next tab stop, and pressing
Backspace in leading indentation after a space deletes spaces back to
the previous tab stop, stopping at any preceding tab (default
`noexpand`).

`indent` / `noindent`  
New lines copy the leading spaces and tabs of the preceding line
(default `noindent`).

`trim` / `notrim`  
Writing the whole file removes trailing spaces and tabs from every line,
updating both the external file and the buffer as a single undoable
change (default `notrim`). Writing a copy to another file name trims
only what is written without modifying the open buffer, and writing a
partial address leaves the text untouched.

`finalnl` / `nofinalnl`  
Writing the whole file appends a newline if the last line lacks one,
updating both the external file and the buffer as a single undoable
change (combined with `trim` if both are enabled; default `nofinalnl`).
Writing a copy to another file name leaves the open buffer untouched,
and an empty file stays empty.

`reload` / `noreload`  
Automatically reload clean files that change on disk (default `reload`).
`gamgee` checks for on-disk changes after every shell command and
whenever the graphical window regains focus. Each reload is a single
undo step and prints a notice in the command window. A file with unsaved
edits is never reloaded; instead, the on-disk change is reported once
and `w` still warns before overwriting it.

`crlf` / `nocrlf`  
Write lines ending in CR LF (default detected from the file when read,
or `nocrlf`).

`rescue` / `norescue`  
Save the file's unwritten changes in the state directory for automatic
restoration by the next `gamgee` session (default `rescue`, or
`norescue` when larger than `rescue_max_size` on open; see
[Unwritten changes](#unwritten-changes)).

A file's options are resolved from lowest to highest precedence:
built-in defaults, the `[options]` table in `config.toml`, the `-o` and
`-a` flags, properties detected when reading the file (line endings and
whether its size exceeds `rescue_max_size`), applicable `.editorconfig`
files, and settings made with `o`. Above all of these, a matching
`norescue` pattern in `config.toml` (or an invalid-UTF-8 working
directory for relative files) always forces `norescue`. Option changes
take effect in open windows immediately.

From `.editorconfig` files, `gamgee` honors `indent_style`,
`indent_size`, `tab_width`, `trim_trailing_whitespace`,
`insert_final_newline`, and `end_of_line`. When both `indent_size` and
`tab_width` are specified, `indent_size` sets `tab` if
`indent_style = space`, and `tab_width` sets `tab` otherwise. Setting
`insert_final_newline = false` sets `nofinalnl` and leaves an existing
trailing newline intact. The `charset` property and `end_of_line = cr`
are ignored.

## Line-editor mode

In line-editor mode (`-d`), on Unix when standard input is a terminal,
`TERM` is not "dumb", and either standard error or standard output is a
terminal, `gamgee` enables interactive line editing with emacs-style
keybindings and session-only in-memory command history. Editing output
is written to standard error when it is a terminal (so redirecting
standard output captures only command output), and the terminal is
restored to cooked mode before each command runs and whenever `gamgee`
suspends or exits. When standard input is not a terminal, `TERM` is
"dumb", or on Windows, lines are read directly without interactive
editing.

Interactive line-editing keys (`C-` is Control and `A-` is Alt):

`Left`, `Right`, `C-b`, `C-f`  
Move the cursor by one grapheme cluster.

`Home`, `End`, `C-a`, `C-e`  
Move to the start or end of the line.

`C-Left`, `A-Left`, `A-b`  
Move backward by one word.

`C-Right`, `A-Right`, `A-f`  
Move forward by one word.

`Backspace`, `C-h`  
Delete the grapheme cluster before the cursor.

`Delete`, `C-d`  
Delete the grapheme cluster at the cursor; on an empty line, `C-d`
signals end-of-file.

`C-w`  
Kill the whitespace-delimited word before the cursor.

`A-Backspace`, `C-Backspace`  
Kill the alphanumeric word before the cursor.

`A-d`, `C-Delete`  
Kill the alphanumeric word after the cursor.

`C-u`, `C-k`  
Kill to the start or end of the line.

`C-y`  
Yank the most recently killed text (consecutive kills accumulate).

`C-t`  
Transpose the two grapheme clusters around the cursor.

`Tab`  
Insert a literal tab character.

`C-v`  
Insert the next character literally.

`C-l`  
Clear the screen and redraw the current line.

`Up`, `Down`, `C-p`, `C-n`  
Step backward or forward through command history.

`A-<`, `A->`  
Jump to the oldest history entry or back to the current line.

`C-r`, `C-s`  
Incremental reverse or forward history search (`C-g` cancels and
restores the previous line; `Escape` or a movement key accepts the match
for editing).

`C-c`  
Cancel and clear the current line without exiting, or abort an
in-progress multi-line `a`, `c`, `i`, or `{ ... }` command with
`?interrupt`.

`C-z`  
Suspend `gamgee` and redraw the current line upon resuming.

Multi-line text entered for `a`, `c`, and `i` can be edited with the
same keys, but is not recorded in command history. Bracketed paste is
supported, inserting pasted text without triggering editing bindings.

In any interactive `-d` session (when standard input is a terminal,
including `TERM=dumb`), `SIGINT` (Control-C while a command is running,
or while waiting at the prompt under `TERM=dumb`) cancels any running
command (including shell commands, searches, and loops), rolls back
uncommitted changes, prints `?interrupt`, and returns to the command
loop without exiting. Receiving `SIGHUP`, `SIGTERM`, or losing the
controlling terminal cancels any running command, restores cooked mode,
saves unwritten changes under `$XDG_STATE_HOME/gamgee/saved/`, and exits
with status 1. When interactive line editing is active, periodic live
saves are also written under `running/` while idle, just as in graphical
mode. At startup, interactive `-d` prints a one-line notice to standard
error if unclaimed saves exist in the state directory (unless `norescue`
is the session default), leaving them unclaimed for a graphical session
or manual recovery. Non-interactive piped or redirected `-d` invocations
do not intercept signals, write periodic saves, or print startup save
notices.

## Stream-editor mode

Stream-editor mode (enabled by `-S`, `-e`, `-f`, or `-n`) edits text in
a pipeline, similarly to `sed(1)`, but with `gamgee`'s full command
language and structural regular expressions. All input is loaded into a
single nameless in-memory buffer before the script runs, without
creating temporary files.

If no input files are given, input is read from standard input.
Otherwise, the named files are read and concatenated in order; an
argument of `-` reads from standard input. File names are treated
literally without stripping `:`*line* suffixes.

Commands are collected from all `-e` and `-f` flags in command-line
order; if neither flag is given, the first non-flag argument is the
script. A newline is appended to each non-empty script piece that does
not already end in one, so adjacent pieces do not run together and the
final command terminates cleanly. When the script begins, dot covers the
entire input (`0,$`) and the mark is at `0`. After the script finishes,
the entire current buffer is written to standard output unless `-n` was
specified.

Stream input undergoes the same text decoding as file reads: non-UTF-8
bytes and NUL bytes are preserved verbatim and emit a warning on
standard error, and CR LF line endings are converted to LF so that `$`
in regular expressions matches before CR LF. If most input lines ended
in CR LF, the buffer's `crlf` option is enabled automatically; if the
input mixes LF and CR LF, a warning is printed on standard error. In
stream-editor mode, both explicit `p` output and the default output
convert LF back to CR LF whenever the buffer's `crlf` option is enabled
(which may be changed during the script with `o` `crlf` or `o`
`nocrlf`). The `trim` and `finalnl` options apply only to `w`, not to
stream output.

A top-level `s` command that finds no match is a no-op rather than an
error, leaving the buffer and dot unchanged so scripts such as
`s/foo/bar/g` pass non-matching input through cleanly. Any other command
error stops execution immediately, suppresses the default output, prints
the error to standard error, and exits with status 1. Interactive
prompts (file-load lines, `?changed files`, and `!`) and rescue saving
are disabled; `q` stops executing further commands without warning about
unwritten changes and still writes the default output unless `-n` is
set.

## The graphical and text-mode interfaces

Without `-d` or stream-editor flags, `gamgee` opens an interactive
multi-window interface—either a graphical window or, with `-t` or when
no graphical display is available, a text-mode terminal interface (see
[Text-mode interface](#text-mode-interface)). Each file may have up to
five open windows; all windows on the same file update simultaneously
and maintain independent values of dot, shown as highlighted text (or an
I-beam caret when empty). The current window has a thicker border and
receives typed input and editing commands.

The command window (listed as `~~sam~~` in the file menu) opens
automatically across the top of the display. When one or more files are
named on the command line (without `-l`), the first file opens
automatically below the command window (or across the whole display if
little room remains) with keyboard focus, while any additional files
remain unread in the button 3 menu. Text typed at the end of the command
window is executed as commands when a newline is entered, and command
output and diagnostics appear there. Commands apply to the current
file—the file in the most recently active non-command window. When a
command such as `B` or `b` makes current a file that has no window,
`gamgee` automatically opens a window for it below the command window
(or across the whole display if little room remains), leaving keyboard
focus in the command window. Jumping to a line or match in a file window
(via `:`*line*, addresses, regular expression searches, or `look`)
centers the target line in the window when it is not already comfortably
in view, clamping at the start of the file and adjusting for wrapped
lines. Stepping through the jump history with `j` instead restores the
saved scroll position, centering only if the target no longer fits in
view.

By default, clicking button 1 in a non-current window makes it current
and raises it. Setting `focus_follows_mouse = true` under `[mouse]` in
`config.toml` activates any window (including the command window) when
the pointer moves into it, without clicking or raising it; moving into
blank space or outside the editor leaves the current window unchanged,
and clicking button 1 in a partially covered window still raises it.

Menus open with the last-chosen item under the pointer so a quick click
repeats it. If shifting a menu to fit within the display moves that item
away from the pointer, no item starts selected until the pointer moves.
Long menus display a scrollbar along their left edge. While the editor
is busy, unavailable menu items appear in parentheses.

Dragging one or more local files from a file manager onto the graphical
window opens each file with an echoed `B` command (opening a window for
each file, with the last on top) and raises the window. Directories,
non-local URIs, non-regular files, and paths containing invalid UTF-8 or
newlines are skipped with a `?drop:` message in the command window while
valid files in the same drop still open. Drag-and-drop file opening is
supported on Windows, macOS, and X11; it is not supported on Wayland or
in text mode (`-t`).

## Mouse controls

**Button 1**  
In a non-current window, makes it current and raises it. In the current
window, clicks and drags set dot. Dragging above or below the window's
text area scrolls the window in that direction—faster the farther the
pointer is from the text—so a selection can extend beyond the visible
text. Double-clicking selects a word, an entire line (when clicked at
the start or end of a line), or the text inside matching brackets (`()`,
`[]`, `{}`, `<>`, or guillemets) or matching quotes (`'`, `"`, or
`` ` ``). The selection is highlighted on the second press while button
1 is still held, allowing button 2 or 3 chords to act on a visible
selection; moving the pointer farther than a few pixels reverts to a
normal drag from the click point.

**Button 2** (or Shift + Button 3)  
Opens the editing menu:

`cut`  
Delete dot and copy it to the snarf buffer and the system clipboard.

`paste`  
Replace dot with the snarf buffer, importing the system clipboard first
if another program has changed it.

`snarf`  
Copy dot to the snarf buffer and the system clipboard.

`look`  
Search forward (wrapping around if necessary) for the next literal
occurrence of dot, or of the snarf buffer if dot is empty. The snarf
buffer is unaffected.

`open`  
Open the selected text, or the file name or URL around the cursor if dot
is empty. Relative paths are resolved against the current file's
directory (or the shell's current working directory in a shell window,
or the editor's working directory in the command window or a nameless
file), and a leading `~` expands to `HOME`. Trailing punctuation from
prose is trimmed, and line references such as `file:12`, `file:12:5`, or
`file:12:text` (as in `grep -n` output) are recognized. UTF-8 text files
open in `gamgee` and jump to any specified line; directories, binary
files, and URLs open in the desktop's default application via
`xdg-open(1)` (`open(1)` on macOS, or `cmd /c start` on Windows). Errors
are reported in the command window.

`/`*regexp*  
(File windows only, once a search pattern exists). Search forward for
the next match of the last regular expression.

`send`  
(Command and shell windows only). Execute dot (or the snarf buffer if
dot is empty) as if typed at the end of the command window or live shell
window, and save it in the snarf buffer.

`interrupt`  
(Shell windows only). Send `SIGINT` to the foreground process group of a
live shell window and discard any uncommitted input after the output
point.

**Button 3**  
Opens the window and file menu:

`new`  
Create a new empty file. The cursor changes to a crosshair: sweep out a
rectangle with button 3, or click button 3 to fill the space below (or
above) the command window. Pressing button 1 or 2 cancels the sweep.

`zerox`  
Pick an existing window with button 3, then sweep out a second window on
the same file.

`resize`  
Pick an existing window with button 3, then sweep out its new size and
position.

`close`  
Pick a window with button 3 to close it. On a file's last window,
equivalent to `D`. The command window cannot be closed.

`write`  
Pick a window with button 3 to write its file (equivalent to `w`).

Below these items are `~~sam~~`, any open shell windows (in creation
order, showing `$ dir` or `!cmd  dir` and any exit status), and the list
of open files with their status marks. Choosing a file with open windows
focuses its most recently active window, or cycles through its windows
if it is already current. Choosing a file with no window prompts you to
sweep a window for it.

**Scrollbar**  
Each window has a scrollbar along its left edge showing the visible
portion of the file. Button 1 scrolls backward proportionally to the
click position, button 3 scrolls forward, and button 2 jumps to the
corresponding position in the file. Moving the pointer more than three
scrollbar widths sideways before releasing cancels the scroll.

**Scroll wheel and touchpad**  
The scroll wheel scrolls 3 lines per notch up or down (configurable via
`wheel` under `[mouse]`). A touchpad scrolls proportionally to finger
movement. Holding Control while turning the scroll wheel increases or
decreases the font size by one step per notch.

**Chords**  
While holding button 1, pressing button 2 cuts and pressing button 3
pastes. If you keep holding button 1 in a file window, pressing the
other button undoes the first action: 1-2-3 copies the selection without
leaving the file newly marked modified, and 1-3-2 undoes a paste.
Repeating the same cut or paste chord in a row before releasing all
buttons does nothing. Chords can be customized in `config.toml`.

## Clipboard and snarf buffer

Explicit `cut` and `snarf` operations copy text to both the internal
snarf buffer and the system clipboard. `paste` reads from the system
clipboard if another program has changed it since the last
synchronization, converting CR LF line endings to LF while preserving
standalone CR characters. Text replaced by typing over a selection is
saved only in the internal snarf buffer, leaving the system clipboard
unchanged.

## Keyboard editing and completion

Typing inserts text at the cursor, replacing any selection. Pressing
Backspace or Delete with a selection deletes only the selection.
Pressing Left or Right with a selection collapses the cursor to the
start or end of the selection. Up and Down (and Shift-Up and Shift-Down)
preserve the cursor's horizontal display position across tabs, wide
characters, and proportional fonts.

Default key bindings (`C-` is Control, `A-` is Alt, and `S-` is Shift):

`Up`, `Down`, `Left`, `Right`  
Move the cursor by a line or grapheme cluster.

`S-Up`, `S-Down`, `S-Left`, `S-Right`  
Start, extend, or shrink the selection by a line or grapheme cluster.

`Home`, `C-a`  
Move to the start of the line.

`End`, `C-e`  
Move to the end of the line.

`PageUp`, `PageDown`  
Scroll up or down by one window minus one line.

`Backspace`, `C-h`  
Delete the grapheme cluster before the cursor, or the selection. When
`expand` is set and the cursor follows a space in leading indentation,
delete spaces back to the previous tab stop (stopping at any preceding
tab).

`Delete`  
Delete the grapheme cluster after the cursor, or the selection.

`C-w`, `C-Backspace`  
Delete the word before the cursor.

`C-u`  
Delete back to the start of the line.

`Tab`  
Insert a tab, or spaces if the file's `expand` option is set.

`C-Tab`  
Always insert a literal tab.

`Return`, `C-j`  
Insert a newline (and run the command at the end of the command window).

`C-f`  
Complete the file name before the cursor.

`Escape`  
Select the text typed since the last mouse action or cursor move.

`C-k`  
Jump between the command window and the active file window.

`A-Left`, `A-Right`  
Jump backward or forward in the jump history (`j` and `j-`).

`C-x`, `C-c`, `C-v`  
Cut, snarf, and paste.

`C-c`  
Interrupt a busy command, or send `SIGINT` in a live shell window when
nothing is selected.

`C-d`  
Send end-of-file (`VEOF`) in a live shell window.

`C-q`  
Exchange the snarf buffer with the system clipboard.

`C-s`  
Write the current file.

`C-z`  
Undo the last edit (`u`).

`C-y`, `C-S-z`  
Redo the last undone edit (`u-`).

`C-+`, `C-=`, `C--`, `C-0`  
Increase, decrease, or reset the font size in graphical mode (15% per
step, 4–200 points; reset restores the configured size).

`C-l`  
Clear and redraw the screen in text mode (no-op in graphical mode).

`F2`, `F3`  
Open the button 2 or button 3 menu from the keyboard.

Menus, window picking, and window sweeping can also be operated without
a mouse. Pressing `F2` (`menu2`) or `F3` (`menu3`) opens the editing or
window menu anchored near the cursor. Inside a menu, `Up`, `Down`,
`C-p`, `C-n`, `Tab`, `S-Tab`, `PageUp`, `PageDown`, `Home`, and `End`
move the highlight, `Return`, `C-j`, or `Space` selects the highlighted
item, and `Escape` cancels. After selecting `zerox`, `resize`, `close`,
or `write`, candidate windows are outlined with a dashed border and
cycled with `Tab`, `S-Tab`, arrow keys, `C-n`, or `C-p`; `Return` or
`Space` confirms the highlighted window and `Escape` cancels. When
sweeping a window rectangle, arrow keys adjust the bottom-right corner
(hold Control for 5-unit steps), `Shift` with arrow keys moves the
rectangle, `Alt` with arrow keys adjusts the top-left corner, and
single-key presets snap to the full screen (`f`), the main area below
the command window (`m`), or the left, right, top, or bottom half (`l`,
`r`, `t`, `b`); `Return` or `Space` confirms, `Escape` cancels, and a
button 3 drag takes over seamlessly at any time.

Pressing `C-f` (`complete`) completes the file name immediately before
the cursor to the longest prefix shared by matching entries in its
directory. When a unique match is a directory, `gamgee` appends `/` so
pressing `C-f` again continues inside it. Dotfiles are matched only when
the typed prefix starts with a period (`.`). When multiple entries match
and share no further characters, a transient multi-column popup opens
beside the cursor listing the matching names (with a trailing `/` on
directories and a count of any omitted entries). Clicking a candidate
with button 1 inserts its remaining suffix, while any keystroke or click
outside dismisses the popup and acts normally. Nothing is inserted and
no popup appears if no entry matches or if the cursor is not at the end
of a name. In the command window, names follow command-line escaping
rules and spaces, tabs, and backslashes in completed text are escaped
with backslashes. In a file window, relative names resolve against that
file's directory; in a shell window, they resolve against the shell's
current working directory. In either case, a name may immediately follow
`=` or `:`. A leading `~` expands to `HOME`.

## Shell windows

In graphical and text mode on Unix, the `W` \[*shell-command*\] command
opens an interactive dumb-terminal shell window backed by a Unix
pseudo-terminal (unsupported on Windows). The new window is placed
automatically below the command window and receives keyboard focus
immediately. Bare `W` starts an interactive shell (`-i`) using
`[win].shell` (falling back to `SHELL`, top-level `shell`, and
`/bin/sh`); `W` *shell-command* runs *shell-command* via top-level
`shell` `-c` with the same `samfile` and dot environment variables as
`!`. Both start in `gamgee`'s current working directory (as set by `cd`)
and export `TERM=dumb`, `CLICOLOR=0`, `NO_COLOR=1`, `PAGER=cat`,
`GIT_PAGER=cat`, `MANPAGER=cat`, and `GAMGEE_SOCKET`.

A shell window's contents are ordinary editable text that can be
searched, selected, edited, or addressed with commands. An internal
output point separates program output from uncommitted typing at the
prompt, so asynchronous output inserts ahead of text you are typing
without disturbing it. Pressing `Return` at or after the output point
sends every complete line from the output point through the last newline
to the pseudo-terminal; pasted text never auto-executes embedded
newlines until `Return` is pressed. When the child process disables
terminal echo (such as a password prompt), typed characters and
Backspace go directly to the pseudo-terminal without appearing in the
window buffer. Echoed command lines are canceled, CR LF is normalized to
LF, bare carriage returns overwrite the current line, backspaces erase
back to the start of the line, and ANSI/OSC escape sequences are
stripped. Output is capped at `[win].scrollback` (default "1MiB"; `0`
disables the cap), trimming oldest lines on newline boundaries when
exceeded.

The window scrolls automatically as output arrives only when the bottom
of the buffer is already visible; scrolling up holds your position. In a
live shell window, `C-c` sends `SIGINT` when the selection is empty and
snarfs when text is selected, `C-d` flushes pending input and sends
`VEOF`, and the button 2 menu adds `send` and `interrupt` (parenthesized
once the process exits). `gamgee` tracks each shell's live working
directory via the operating system (Linux, macOS, FreeBSD, OpenBSD,
NetBSD, DragonFly BSD, and illumos) and via OSC 7 and `ESC];...BEL`
directory announcements, using it for the button 3 menu label, button 2
`open`, and `C-f` file-name completion.

When a shell process exits, `gamgee` appends `[exit]` (or
`[exit status N]`) and keeps the window open until closed. Closing a
live shell window (via `close`, `D`, or quitting) closes it immediately
without warning about unwritten changes and sends `SIGHUP` to its
process group. Shell windows are excluded from `X`, `Y`, `j`, `u`,
`.editorconfig`, automatic disk reload, and rescue saving. Nameless `w`,
`C-s`, button 3 `write`, `e`, and `f` *name* are disallowed in shell
windows, while `w` *path* writes the transcript to *path*.

## Closing the window

Clicking the window's close button acts like `q`: if all files are
clean, `gamgee` exits; otherwise the window stays open and prints
`?changed files` in the command window. Clicking the close button a
second time with no intervening changes closes `gamgee` and saves
unwritten changes (unlike a second `q`, which discards them). If the
editor is busy, the close request waits until it finishes; a second
close request closes immediately, cancels the running command, and saves
unwritten changes. On macOS, Command-Q exits immediately and saves
unwritten changes (as termination signals do) rather than warning first.

## Text-mode interface

With `-t`, or automatically when no graphical display is available,
`gamgee` renders its windows, scrollbars, menus, and completion popups
onto terminal character cells using the alternate screen buffer. Mouse
clicks, drags, wheel scrolling, and SGR mouse chording work alongside
the keyboard controls described above.

Text mode ignores `[font]` and `[colors]` in `config.toml`. Instead, it
uses the terminal's default foreground and background colors with
reverse video for selections, bold double-line borders for the current
window, and subtle 8-color ANSI accents (cyan/teal on the command
window, green on shell windows and menus, and red on sweep outlines)
when the terminal supports at least 8 colors; if `NO_COLOR` is set or
fewer than 8 colors are reported, it renders cleanly in monochrome. No
permanent status bar is shown: a transient badge (`[pick]`, `[sweep]`,
`[busy]`, or `[wait]`) appears in the top-right corner only when the
editor is not in its normal arrow cursor state.

Bracketed paste inserts pasted text verbatim without triggering key
bindings or `indent`. System clipboard operations use OSC 52; if the
terminal does not support or disallows OSC 52 reads, paste falls back to
the internal snarf buffer after a short timeout. Terminal resize events
reflow all windows immediately. `C-l` (`redraw`, a no-op in graphical
mode) clears and repaints the terminal screen and applies any unreported
terminal resize, even while the editor is busy or a menu, pick, sweep,
or completion popup is open, without disturbing typing or active modes.
The bindable `suspend` command (unbound by default, since `C-z` is bound
to undo; Unix text mode only, and a no-op elsewhere) restores the
terminal and suspends the editor's process group with `SIGTSTP`,
re-entering the alternate screen, applying any terminal resize, and
checking open files for disk changes upon `SIGCONT` (it does nothing
when `SIGTSTP` is ignored or the process group is orphaned). Receiving
`SIGHUP`, `SIGINT`, or `SIGTERM` restores the terminal screen, cancels
any running command, saves unwritten changes, prints any buffered host
diagnostics to standard error, and exits with status 1. Remote open
(`-B` and `-E`), sessions (`S`, `L`, `-l`), focus-based disk reload
checks, and periodic live saves all work the same as in graphical mode.

## Unwritten changes

If `gamgee` exits while files have unwritten changes—in graphical mode
from clicking the close button twice, receiving `SIGHUP`, `SIGINT`, or
`SIGTERM`, losing the display connection, or encountering an internal
error; or in interactive line-editor mode (`-d` on a terminal) from
receiving `SIGHUP`, `SIGTERM`, losing the controlling terminal, or
encountering an internal error—it saves every modified non-empty file in
full under `$XDG_STATE_HOME/gamgee/saved/` (default
`~/.local/state/gamgee/saved/` on Unix, or
`%LOCALAPPDATA%\gamgee\saved\` on Windows) and prints the save directory
path to standard error. Each save is its own directory containing an
index and the files stored under their full paths.

To protect against abrupt termination such as `SIGKILL`, out-of-memory
kills, or power loss, graphical mode and interactive line-editor mode
(when built-in line editing is active) also write live saves of modified
files under `running/` in the same state directory: two seconds after
editing pauses, or every twenty seconds during continuous editing. Text
typed in the interface but not yet flushed to the editing core (at most
part of one line) is not included. Live saves are deleted when `gamgee`
exits cleanly or when `q` is run twice to discard unwritten changes.

The next graphical `gamgee` session automatically claims pending saves
from `saved/` and abandoned saves from `running/`, moves them to
`restored/` (where they are kept for 14 days before automatic removal),
reopens each saved file as a modification against what is currently on
disk, and lists them in the command window. From there, `w` writes a
restored file back to disk (warning first if the file on disk changed in
the meantime), `D` twice discards it, and `u` reverts to the current
on-disk contents. Interactive line-editor mode does not claim pending
saves automatically, but prints a one-line notice at startup pointing to
the save directory so they can be inspected directly or restored in
graphical mode.

Files with the `norescue` option are never copied to the state
directory; if `gamgee` exits with unsaved changes to such files, those
changes are lost and only the count of unsaved files is printed to
standard error, without their names. This protects sensitive text, such
as files on encrypted mounts or temporary decrypted copies. Set
`norescue` before editing sensitive files (via `-o` `norescue`,
`rescue = false`, or top-level `norescue` patterns in `config.toml`) so
that periodic live saves never write their text to disk. A session whose
default option is `norescue` also leaves earlier sessions' saves
untouched.

Files larger than `rescue_max_size` (default 10 MiB) when opened also
default to `norescue` and emit a warning in the command window, avoiding
large copies and save stalls when editing huge files. Whether the
threshold applies is decided when the file is opened and does not change
as subsequent edits grow or shrink the buffer; running `o` `rescue`
still enables rescue saving for that file. Setting `rescue_max_size = 0`
disables the size limit.

## Sessions

The `S` \[*file*\] command writes the current session as a TOML file to
*file*, or to `$XDG_STATE_HOME/gamgee/session.toml` (default
`~/.local/state/gamgee/session.toml` on Unix, or
`%LOCALAPPDATA%\gamgee\session.toml` on Windows) when omitted, using an
atomic write with mode 0600 for newly created files (preserving existing
permissions when overwriting). The `L` \[*file*\] command, or the `-l`
*file* flag at startup, restores a saved session.

A session file records the working directory, open files (including
unread menu entries, explicit `o` options, dots, marks, and the last
search pattern), running interactive `W` shell windows (saved by working
directory and respawned fresh on restore; `W` *command* and exited shell
windows are omitted), and, in graphical mode, the display size and every
open window's rectangle, stacking order, scroll position, selection,
zerox clones, color index, focus, active file window, and `C-k` jump
target. Command-window text, the snarf buffer, and global configuration
settings (which continue to come from `config.toml` and `.editorconfig`)
are not stored in session files.

Clean named files are stored by path and read fresh from disk when
restored; missing files or a missing working directory emit warnings and
do not abort loading. Modified files and nameless buffers have their
contents embedded in the session file (base64-encoded if they contain
non-UTF-8 or NUL bytes). When restored, a modified named file is loaded
against what is currently on disk as a single undoable change so that
`u` reverts to disk and `w` warns if the file changed on disk since the
session was saved.

In graphical mode, if the display size differs when a session is
restored, all windows scale proportionally with minimum-size clamping.
In line-editor mode (`-d`), `S`, `L`, and `-l` save and restore host
state while omitting or ignoring window geometry. Starting with `-l`
still restores any pending crash-recovery saves from the state
directory.

Because saving a session is an explicit user action, files with the
`norescue` option are included in saved sessions without special
exclusion; if a session contains sensitive files, save it in an
appropriate location such as an encrypted mount.

## Configuration

At startup, `gamgee` reads a TOML configuration file from
`$XDG_CONFIG_HOME/gamgee/config.toml` (`~/.config/gamgee/config.toml` on
Unix, or `%APPDATA%\gamgee\config.toml` on Windows if `XDG_CONFIG_HOME`
is unset), or from the path given to `-c` (`--config`). Every setting is
optional. Unknown keys emit warnings in the command window (or standard
error in `-d` or `-S` mode). If the default configuration file has an
error, `gamgee` reports it and falls back to built-in defaults while
preserving any valid rescue settings; if rescue settings cannot be
safely read from a broken file, `gamgee` disables saving and restoration
for that session. The `C` command reloads the configuration file (and
`.editorconfig` files) during a session, keeping the active
configuration unchanged if the file has an error and resetting to
built-in defaults if the default file has been removed.

`shell =` *string*  
Shell program used for `!`, `<`, `>`, and `|` commands. On Unix, invoked
as `shell -c command` (default "/bin/sh"). On Windows, defaults to
`COMSPEC` (falling back to "cmd.exe") and chooses flags automatically
for `cmd.exe`, PowerShell, and POSIX shells. A bare command name is
searched in `PATH`.

`norescue =` \[*pattern*, *...*\]  
List of path patterns for files that must never be saved in the state
directory. Patterns use `.editorconfig` glob syntax (`*`, `**`, `?`,
`[...]`, `{a,b}`) and must start with `/`, `~`, `**`, or a Windows drive
letter (such as `C:/`). Each pattern matches against a file's full path
and every ancestor directory (case-insensitively on Windows), following
symbolic links, so naming a directory covers everything inside it.
Default: `[]`.

`rescue_max_size =` *size*  
Maximum size of a file that gets `rescue` enabled by default when
opened. Files larger than this default to `norescue` with a warning when
opened, though `o` `rescue` can still enable saving for them. Accepts a
non-negative integer in bytes or a string with unit suffix `B`, `K` /
`KiB`, `M` / `MiB`, `G` / `GiB`, `T` / `TiB` (powers of 1024), or `KB`,
`MB`, `GB`, `TB` (powers of 1000), case-insensitively. Setting `0`
disables the limit. Default: "10MiB".

`[win]`  
Settings for shell windows (`W`): `shell` sets the interactive shell for
bare `W` (empty string falls back to `SHELL`, top-level `shell`, then
`/bin/sh`); `scrollback` caps each shell window's buffer size using the
same size syntax as `rescue_max_size` (default "1MiB"; `0` means
unlimited).

`[options]`  
Default file options: `tab` (integer 1–32, default 8), `expand` (false),
`indent` (false), `trim` (false), `finalnl` (false), `reload` (true),
`crlf` (false), and `rescue` (true).

`[font]`  
Graphical interface only (ignored in text mode). `family` names an
installed typeface or a comma-separated fallback list, including generic
names such as "monospace" (default "Go Mono"). The "Go Mono" and "Go"
typefaces are built in. If none of the listed families is installed,
`gamgee` warns and falls back to "Go Mono". Emoji sequences
automatically use an installed emoji font. `size` sets the font size in
points, from 4 to 200 (default 12).

`[mouse]`  
`wheel` sets the number of lines scrolled per scroll-wheel notch, from 1
to 100 (default 3). `double_click` sets the maximum interval between the
two clicks of a double click, in milliseconds, from 50 to 5000 (default
500). `focus_follows_mouse` enables focus-follows-mouse mode when `true`
(default `false`).

`[colors]`  
Graphical interface only (ignored in text mode). `foreground`,
`background`, and `border` accept SVG color names (such as "seashell")
or hex values (`#rgb` or `#rrggbb`). `background` may be a single color
or a list of colors cycled across newly created buffer windows. When
neither `foreground` nor `background` is set, `gamgee` uses pale yellow
buffer windows, a pale blue command window, white shell windows with
teal-green borders, and green menus. Setting `foreground` or
`background` switches to a custom scheme where the command window, shell
windows, and menus inherit those colors, with selection and menu
highlights derived from them.

`[colors.command]`, `[colors.shell]`, `[colors.menu]`  
Optional sub-tables that override `foreground`, `background` (a single
color), and `border` for the command window, shell windows, and menus,
respectively. Any unset key inherits from `[colors]`, or keeps the
default for that element when `[colors]` sets neither `foreground` nor
`background`. When `border` is omitted from both the sub-table and
`[colors]`, it is derived from that element's foreground and background.

`[keys]`  
Adds or overrides key bindings. Each key name consists of optional
modifiers joined by `-` (`C` for Control, `A` for Alt, `S` for Shift)
followed by a letter, digit, punctuation mark, or one of `Escape`,
`Return`, `Tab`, `Space`, `Backspace`, `Delete`, `Up`, `Down`, `Left`,
`Right`, `Home`, `End`, `PageUp`, `PageDown`, or `F1` through `F12`.

Each value is one of:

*command-name*  
One of the built-in commands listed below.

`{ send = "text" }`  
Append `text` to the command window and run it.

`{ cmd = "text" }`  
Run `text` as an editor command without echoing it in the command
window, suppressing the `!` marker printed when a shell command or `cd`
finishes. Output and errors from the command still appear in the command
window.

"none"  
Do nothing and suppress the key's character.

"unbound"  
Remove a default binding so the key types its character.

Bindable command names:

`charleft`, `charright`, `lineup`, `linedown`, `bol`, `eol`  
Move the cursor.

`wordleft`, `wordright`  
Move the cursor backward to the start of the previous word or forward to
the end of the next word, crossing newlines.

`selectcharleft`, `selectcharright`, `selectlineup`, `selectlinedown`  
Extend or shrink the selection.

`scrollup`, `scrolldown`  
Scroll by one window minus one line.

`scrollupline`, `scrolldownline`  
Scroll by one line.

`del`, `delbs`, `delword`, `delwordfwd`, `delbol`  
Delete the current selection if non-empty; otherwise delete a grapheme
cluster forward or backward, a word backward or forward, or to the start
of the line.

`cut`, `snarf`, `paste`, `exchange`  
Snarf buffer and system clipboard operations.

`escape`  
Select recently typed text.

`jump`  
Toggle focus between the command window and the active file window.

`look`, `search`  
Find the selection literally; repeat the last regular expression search.

`send`  
Append the selection (or, when nothing is selected, the surrounding
non-whitespace token) to the command window and run it, or submit it to
the PTY when invoked in a live shell window (no-op in an exited shell
window or on blank space), without modifying the snarf buffer or
doubling a trailing newline. In a `[[chord]]` with `target = "mouse"`,
`send` resolves the pointer position in the hovered window (sending its
existing selection if the pointer falls inside it, or expanding the
token under the pointer otherwise) without changing focus or the active
work file, allowing commands to be run from an unfocused scratch buffer
against the currently edited file.

`write`  
Write the current file.

`open`  
Open the selected text or the name around the cursor.

`tab`  
Insert a tab, or spaces if `expand` is enabled.

`complete`  
Complete the file name before the cursor.

`zoomin`, `zoomout`, `zoomreset`  
Increase, decrease, or reset the font size (graphical mode only).

`menu2`, `menu3`  
Open the button 2 or button 3 menu from the keyboard.

`nextwin`, `prevwin`  
Cycle focus to the next or previous open window.

`interrupt`  
Abort a busy command (printing `?interrupt` and rolling back uncommitted
changes), or send `SIGINT` to a live shell window when the host is idle
(no-op elsewhere).

`eof`  
Send end-of-file (`VEOF`) to a live shell window (no-op elsewhere).

`suspend`  
Suspend the editor with `SIGTSTP` in text mode on Unix (no-op
elsewhere).

`redraw`  
Clear and redraw the screen in text mode (no-op in graphical mode).

`[[chord]]`  
Array of tables defining mouse chords. Each entry specifies an optional
`modifiers` string of keyboard modifiers joined by `-` (`C`, `A`, `S`;
default `""`), `from` and `to` (strings of held button numbers `1` to
`5`, where `4` and `5` are scroll wheel up and down, and `""` means no
buttons held), `command` (a command name, `none`, `unbound`, or a `send`
/ `cmd` table), and an optional `target` of "current" (default) or
"mouse" (the window under the pointer). An exact modifier match takes
precedence; if none is bound for the held modifiers, lookup falls back
to an unmodified chord for the same button transition unless suppressed
with `none`. Setting `command = "unbound"` removes a default chord.
Wheel chords bound to commands other than `scrollupline` or
`scrolldownline` fire once per wheel notch regardless of `wheel`.
Default chords bind `1` to `12` (`cut`), `1` to `13` (`paste`), `4` to
`""` (`scrollupline`, target `mouse`), `5` to `""` (`scrolldownline`,
target `mouse`), and with `modifiers = "C"`, `4` to `""` (`zoomin`) and
`5` to `""` (`zoomout`).

# ENVIRONMENT

`APPDATA`  
Default base directory on Windows for `gamgee\config.toml` when
`XDG_CONFIG_HOME` is unset.

`COMSPEC`  
Default shell on Windows when `shell` is unset in `config.toml` (falls
back to `cmd.exe`).

`GAMGEE_SOCKET`  
Path of the Unix domain socket for a running graphical `gamgee`
instance. Set automatically for shell commands launched by `gamgee`, and
preferred by `-B` and `-E` over searching the runtime directory.

`GAMGEE_SHELL_TOKEN`  
Internal token list exported to shell commands so that `-E` detects when
the parent editor is waiting on the command and opens a new window
instead of deadlocking.

`HOME`  
User's home directory, used for `~` expansion, `cd` without arguments,
and default Unix configuration and state paths (falls back to
`USERPROFILE` on Windows).

`LOCALAPPDATA`  
Default base directory on Windows for `gamgee\` saved unwritten changes,
`gamgee\session.toml`, and `gamgee\run\` control sockets when
`XDG_STATE_HOME` or `XDG_RUNTIME_DIR` is unset.

`NO_COLOR`  
When set to a non-empty value, disables ANSI color accents in text mode
(`-t`).

`PATH`  
Searched when `shell` or `[win].shell` in `config.toml` is a bare
command name, and used to find `xdg-open(1)` (`open(1)` on macOS, or
`cmd.exe` on Windows).

`SHELL`  
Fallback interactive shell for bare `W` when `[win].shell` is unset.

`TERM`  
When set to "dumb", disables interactive line editing in line-editor
mode (`-d`) and prevents text mode (`-t`) from starting.

`TMPDIR`  
Temporary directory on Unix used for shell diagnostic output files
(`gamgee-*.err`) and for the fallback control-socket directory when
`XDG_RUNTIME_DIR` is unset (defaults to `/tmp`).

`XDG_CONFIG_HOME`  
Base directory for `gamgee/config.toml` (defaults to `~/.config` on
Unix, or `APPDATA` on Windows).

`XDG_RUNTIME_DIR`  
Base directory for `gamgee/`*pid*`.sock` control sockets (defaults to
`gamgee-`*uid* under `TMPDIR` or `/tmp` on Unix, or
`%LOCALAPPDATA%\gamgee\run` on Windows).

`XDG_STATE_HOME`  
Base directory for `gamgee/` saved unwritten changes and the default
`gamgee/session.toml` session file (defaults to `~/.local/state` on
Unix, or `LOCALAPPDATA` on Windows).

`samfile`, `%`  
Set in the environment of shell commands (`!`, `<`, `>`, `|`) to the
current file's path.

`samline`, `samcol`, `samdot`, `samword`, `sammod`  
Set in the environment of shell commands (`!`, `<`, `>`, `|`) to
describe dot and the modified state of the current file (always
reflecting dot even when `<`, `>`, or `|` addresses another range, such
as `,>`): `samline` is the 1-based line number of dot's start; `samcol`
is the 1-based code-point column on that line; `samdot` is dot's 0-based
character range in `#`*p1*`,#`*p2* form; `samword` is dot's text when it
is a single-line valid UTF-8 selection of at most 1024 code points, or
the surrounding word when dot is empty (using the same word rule as
double-clicking), or empty otherwise; and `sammod` is `1` if the file
has unwritten changes and `0` otherwise. All five are empty when no
loaded current file is active (for example, with no files open or during
`B <`*command*).

# FILES

`~/.config/gamgee/config.toml`  
Default configuration file on Unix (`%APPDATA%\gamgee\config.toml` on
Windows; under `XDG_CONFIG_HOME` when set).

`~/.local/state/gamgee/`  
State directory for unwritten changes on Unix (`%LOCALAPPDATA%\gamgee\`
on Windows; under `XDG_STATE_HOME` when set), containing `saved/`,
`running/`, and `restored/`.

`~/.local/state/gamgee/session.toml`  
Default session file for `S` and `L` on Unix
(`%LOCALAPPDATA%\gamgee\session.toml` on Windows; under `XDG_STATE_HOME`
when set).

`$XDG_RUNTIME_DIR/gamgee/`*pid*`.sock`  
Control socket for a running graphical or text-mode instance, used by
`-B` and `-E` (`%LOCALAPPDATA%\gamgee\run\`*pid*`.sock` on Windows when
`XDG_RUNTIME_DIR` is unset).

`$TMPDIR/gamgee-*.err`  
Private temporary file holding truncated diagnostic and unassigned
output of the latest shell command in graphical or text mode (under
`/tmp` when `TMPDIR` is unset on Unix, or in the system temporary
directory on Windows; removed when replaced by later truncated output or
on exit).

`.editorconfig`  
Per-directory editing options consulted for opened files.

# EXIT STATUS

The `gamgee` utility exits 0 on success, and \>0 if an error occurs.
Specifically:

0  
Normal exit, including `-h`, `-V`, and successful `-B` or `-E`.

1  
Runtime error, abnormal termination, a command or I/O error in
stream-editor mode, `-B` with no running instance, or `-E` when the
editor ends before the files are closed.

2  
Invalid flags, incompatible flag combinations, missing stream-editor
script, reading both script and input from standard input, or an error
in a file specified with `-c` or `-l`.

# EXAMPLES

Open a file and jump to line 42:

    gamgee main.go:42

Open files in an already-running window:

    gamgee -B notes.txt src/app.go:108

Use `gamgee` as the system editor for tools that wait until editing
finishes:

    export EDITOR='gamgee -E'
    git commit

Run a scripted edit in line-editor mode:

    printf ',s/foo/bar/g\nw\nq\n' | gamgee -d file.txt

Collapse repeated blank lines from standard input in stream-editor mode:

    gamgee -S 's/\n\n+/\n/g' < input.txt

Print the first 10 lines of a file, or convert CR LF line endings to LF
while editing:

    gamgee -n ',10p' file.txt
    gamgee -e 's/foo$/bar/' -e 'o nocrlf' dos.txt

Set 4-column soft tabs for the current file, or hard tabs for every open
Go file:

    o tab=4 expand
    X/\.go$/ o tab=8 noexpand

Convert a Latin-1 file to UTF-8 in place:

    ,| iconv -f latin1 -t utf-8

Save a session to a named file and restore it later from the command
line:

    S ~/work.toml
    gamgee -l ~/work.toml

Bind keys in `config.toml` to external tools using the shell dot
variables (jumping to a single result quietly with
`gamgee -Bq file:line`, or opening listed `file:line` output with button
2 `open`, and returning with `A-Left`):

    [keys]
    "A-." = { cmd = '!tag-jump' }
    "A-r" = { cmd = '![ -n "$samword" ] && rg --vimgrep -F -- "$samword"' }
    "A-b" = { cmd = '!git log -L "$samline,$samline:$samfile" -n 1' }
    "A-k" = { cmd = ',> my-analyzer "$samfile" "$samline" "$samcol"' }

# CAVEATS

Text is shaped one grapheme cluster at a time and laid out left to
right; cursive joining and right-to-left bidirectional layout are not
supported.

Each open file is held in memory as a contiguous array of 32-bit Unicode
code points, which makes `gamgee` unsuitable for multi-gigabyte files.

Only the system clipboard is synchronized; the X11/Wayland primary
selection is not supported.

Standalone CR line endings are not treated as line breaks; files using
them are read as a single line containing literal CR characters.

The `Insert`, `Super`, `Command`, `F13` and higher, and non-ASCII keys
cannot be bound in `config.toml`. On Wayland, dead keys and Compose
sequences require an active input method; on X11, input methods work
only via IBus.

On Wayland, drag-and-drop file opening is not supported (it works on
Windows, macOS, and X11, and text mode `-t` relies on the hosting
terminal emulator).

In line-editor mode (`-d`), non-interactive piped or redirected runs do
not intercept termination signals or write periodic live saves, and
interactive sessions with `TERM=dumb` do not write periodic live saves.

In text mode (`-t`), key disambiguation, `Shift`+click reporting, mouse
chording, and OSC 52 clipboard access depend on the hosting terminal
emulator. Without the Kitty keyboard protocol or xterm
`modifyOtherKeys`, legacy terminals cannot distinguish some chords (such
as `C-Tab` from `Tab` or `C-S-z` from `C-z`), many terminals intercept
`Shift`+right-click for native selection (use `F2` instead), and
terminals that disable OSC 52 clipboard reads fall back to `gamgee`'s
internal snarf buffer.

On Windows, interactive shell windows (`W`), built-in raw-mode line
editing in `-d`, and text-mode `suspend` are not supported, and
graphical text uses a pure-Go unhinted outline rasterizer rather than
FreeType.

# SEE ALSO

`ed(1)`, `grep(1)`, `iconv(1)`, `sed(1)`, `sh(1)`, `xdg-open(1)`

Rob Pike, The Text Editor sam, Software—Practice and Experience, Vol.
17, No. 11, 813–845, November 1987.
