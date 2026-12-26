# How to do common tasks in Gamgee

Gamgee keeps its core small ([doc/scope.md](scope.md)).  Many operations that
other text editors build in—rewrapping paragraphs, changing case, sorting lines,
spell checking, code formatting, or symbol refactoring—are done in Gamgee using
either the sam command language or external Unix programs connected with `<`,
`>`, `|`, `!`, and `W`.

A few conventions apply throughout these recipes:

- **Default address.**  Commands without an address act on the current selection
  (*dot*); prefix with `,` to act on the whole file (`0,$`).
- **Single-step undo.**  Every change made by a sam command or a `|` filter—even
  across many lines or multiple files—is a single undo step (`Control-Z` or
  `u`).
- **Switching windows.**  Press `Control-K` to jump between the current file
  window and the command window (`~~sam~~`).
- **Literal tabs in sam commands.**  Unlike `sed` or Perl, sam regular
  expressions and `a`/`c`/`i` treat only `\n` as a character escape; `\t`
  matches a literal `t` or inserts a literal `\t`, not a tab.  In the command
  window, insert a literal tab with `Control-Tab` (written `<Tab>` in the
  interactive commands below).  Inside a double-quoted string in `config.toml`,
  TOML itself expands `\t` to a literal tab character, while `\\n` passes `\n`
  through to sam.
- **Binding recipes to keys or chords.**  Any command can be bound in
  `~/.config/gamgee/config.toml` using `{ cmd = "..." }` (runs silently without
  echoing in the command window) or `{ send = "..." }` (echoes in the command
  window).  Run `C` in the command window to reload `config.toml` immediately.

## Formatting and editing text

### Rewrap paragraphs (and emulate Emacs `M-q`)

Select a paragraph and pipe it through a line-wrapping filter such as `fmt`,
[par](http://www.nicemice.net/par/), or [fp](https://github.com/ixtenu/fp):

```
|fmt -w 80
|par 80
|fp -w 80
```

Plain `fmt` is installed on most Unix systems and handles ordinary prose well.
`par` and `fp` are better choices for source-code comments, Markdown lists, and
quoted email replies because they understand leading prefixes.

To emulate Emacs's `M-q` (`fill-paragraph`)—rewrapping the paragraph around the
cursor without selecting it manually—bind `A-q` in `config.toml`:

```toml
[keys]
"A-q" = { cmd = "0,.-+ y/^[ \t]*\\n/ {}\ng/./ .-#0/([ \t]*[^ \t\\n].*\\n?)+/ |fmt -w 80" }
```

Replace `fmt -w 80` with `par 80`, `fp -w 80`, or whichever formatter and width
you prefer.  The two lines work together as follows:

1. `0,.-+ y/^[ <Tab>]*\n/ {}` takes everything from the start of the file
   through the end of the current line (`.-+` always selects the full line
   containing the start of dot), splits it on blank lines, and leaves dot on the
   final piece: from the start of the current paragraph through the current
   line, or empty if the cursor is on a blank line.
2. `g/./` does nothing on a blank line; otherwise
   `.-#0/([ <Tab>]*[^ <Tab>\n].*\n?)+/` matches one or more consecutive
   non-blank lines starting at the beginning of that paragraph (handling the
   first paragraph, the last paragraph, and files without a final newline) and
   pipes the result through `fmt -w 80`.

### Indent and unindent lines

With sam commands, select the lines to adjust and run (using `Control-Tab` to
type `<Tab>`):

```
x/^./i/<Tab>/       indent non-empty lines by one tab
x/^./i/    /        indent non-empty lines by four spaces
x/^<Tab>/d          remove one leading tab from each line
x/^    /d           remove four leading spaces from each line
```

Because `x` leaves dot at the last match, repeating an indent requires
reselecting the block.  If you indent and unindent frequently, two tiny POSIX
shell scripts placed on your `PATH` (for example, `~/.local/bin/i` and
`~/.local/bin/ui`) are shorter to type, avoid literal tabs, and—because `|` sets
dot to the entire replaced text—keep the whole block selected so you can repeat
the command immediately:

```sh
#!/usr/bin/env sh
# i [N]: indent non-empty lines by one tab, or by N spaces.
if [ $# -eq 0 ]; then
    prefix=$(printf '\t')
else
    prefix=$(printf '%*s' "$1" '')
fi
sed "s/^./${prefix}&/"
```

```sh
#!/usr/bin/env sh
# ui [N]: remove one leading tab, or up to N leading spaces, from each line.
if [ $# -eq 0 ]; then
    tab=$(printf '\t')
    sed "s/^${tab}//"
else
    sed -E "s/^ {1,$1}//"
fi
```

Then select a block and run `|i`, `|ui`, `|i 4`, or `|ui 4`.  You can also bind
them to keys in `config.toml`, expanding an empty cursor or partial selection to
full lines first so pressing the key repeatedly shifts the same line or block:

```toml
[keys]
"A-]" = { cmd = "v/(.|\\n)/ .-+\n.-0,.+0 |i" }
"A-[" = { cmd = "v/(.|\\n)/ .-+\n.-0,.+0 |ui" }
```

### Comment and uncomment blocks

Any punctuation character can serve as the delimiter in sam commands, which
avoids escaping slashes in `//` comments.  On selected lines:

```
x@^.@i@// @         comment non-empty lines with // at column 0
x@^// ?@d           uncomment // at column 0
x/^./i/# /          comment non-empty lines with # at column 0
x/^# ?/d            uncomment # at column 0
```

To insert or remove comment markers after each line's leading indentation (using
`Control-Tab` for `<Tab>`):

```
x/^[ <Tab>]*[^ <Tab>\n]/ s@^[ <Tab>]*@&// @
x/^[ <Tab>]*\/\/ ?/ s@\/\/ ?@@
```

### Change case

Pipe the selection (or `,|` for the whole file) through `tr`:

```
|tr a-z A-Z                         uppercase ASCII
|tr A-Z a-z                         lowercase ASCII
```

For full Unicode case conversion beyond ASCII, use Python or Perl:

```
|python3 -c 'import sys; sys.stdout.write(sys.stdin.read().upper())'
|python3 -c 'import sys; sys.stdout.write(sys.stdin.read().lower())'
|python3 -c 'import sys; sys.stdout.write(sys.stdin.read().title())'
```

### Sort lines and remove duplicates

Pipe selected lines (or `,|` for the whole file) through `sort` and `uniq`:

```
|sort               sort alphabetically
|sort -u            sort and remove duplicate lines
|sort -n            sort numerically
|sort -r            sort in reverse order
|sort -f            sort case-insensitively
|uniq               collapse adjacent duplicate lines
|uniq -c            count adjacent duplicate lines
```

### Join lines, clean up whitespace, and align columns

A few handy structural-regex and filter one-liners (use `Control-Tab` for
`<Tab>`):

```
x/\n[ <Tab>]*[^ <Tab>\n]/ s/\n[ <Tab>]*/ /   join selected lines, keeping final newline
,x/^[ <Tab>]*\n/d                            delete blank and whitespace-only lines
,s/\n\n+/\n\n/g                              collapse runs of blank lines into one
,x/[ <Tab>]+$/d                              strip trailing whitespace immediately
|column -t                                   align whitespace-separated columns
|column -t -s,                               align comma-separated columns
```

(To strip trailing whitespace automatically whenever you write a file, enable
`o trim` or set `trim = true` under `[options]` in `config.toml`.)

### Insert command output

Use `<` to replace the selection (or insert at the cursor) with the standard
output of any shell command:

```
<date -I            insert today's ISO date
<uuidgen            insert a UUID
<ls -1              insert a file listing
```

## Measuring and inspecting text

### Print line length and find long lines

Because `.-+` selects the entire line containing the start of dot (even when dot
is empty at column 0), piping it to `awk` prints the line's length without the
trailing newline:

```
.-+ > awk '{print length}'                 character count of current line
.-+ > expand | awk '{print length}'        column width with 8-column tabs
.-+ > expand -t 4 | awk '{print length}'   column width with 4-column tabs
```

Bind that to a key in `config.toml` for one-keystroke checks:

```toml
[keys]
"A-l" = { cmd = ".-+ > expand | awk '{print length}'" }
```

To list every line in the current file that exceeds 80 columns in `file:line:`
format—so button 2 `open` jumps directly to each overlong line—run:

```
,> expand | awk 'length > 80 { printf "%s:%d: %d\n", ENVIRON["samfile"], NR, length }'
```

### Count lines, words, and characters; inspect addresses

```
>wc                 lines, words, and bytes in the selection
,>wc                lines, words, and bytes in the whole file
>wc -m              Unicode character count in the selection
=                   line number and #start,#end character address of dot
=#                  character address of dot only
```

## Searching and replacing

### Search and replace within a file

Replace every occurrence of a pattern in the current file:

```
,s/old/new/g
```

**Whole-word replacement.**  Sam regular expressions do not have a `\b` word
boundary operator, and `^`/`$` match line boundaries rather than the boundaries
of dot.  Instead, iterate over identifiers with `x`, keep those containing the
word with `g`, and reject any that have an adjacent character before or after it
with `v`:

```
,x/[A-Za-z0-9_]+/ g/foo/ v/(.foo|foo.)/ c/bar/
```

**Conditional replacement.**  Combine `x/.*\n/` (iterate line by line) with `g`
(lines matching) or `v` (lines not matching):

```
,x/.*\n/ g/TODO/ s/old/new/g               replace only on lines containing TODO
,x/.*\n/ v/^[ <Tab>]*#/ s/old/new/g        replace only outside # comment lines
```

**Case-insensitive search.**  Sam regular expressions have no `/i` flag.  For a
short word, use character classes (`/[Ff][Oo][Oo]/`); for longer patterns or
whole-file lists, use `rg` or `grep` and jump to results with button 2 `open`:

```
!rg -i --vimgrep pattern "$samfile"
!grep -in pattern "$samfile"
```

### Search and replace across multiple files

Use `X` to run a command in every open file whose menu entry matches a regular
expression (or every open file when the pattern is omitted):

```
X/\.go$/ ,g/pattern/ P
```

That prints the menu line of every open `.go` file containing `pattern`.  To
list each matching file along with its matching lines:

```
X/\.go$/ ,g/pattern/ {
P
,x/.*\n/ g/pattern/ p
}
```

To perform a whole-word rename across every open Go file and then write every
modified file (remember `u` undoes the entire `X` edit across all files in one
step):

```
X/\.go$/ ,x/[A-Za-z0-9_]+/ g/oldName/ v/(.oldName|oldName.)/ c/newName/
X/^'/ w
```

To search across a whole project on disk—including files not yet open—run
`!rg --vimgrep pattern` or `!grep -rn pattern .`, click any `file:line:` entry
and choose button 2 `open` to jump straight there, and press `Alt-Left` (`j`) to
return.  To open every matching file into Gamgee at once, use `B <command`:

```
B <rg -l pattern
B <grep -rl pattern .
```

See [Integrating external tools](../README.md#integrating-external-tools) in
`README.md` for binding a key to search for the word under the cursor
(`$samword`).

## Code navigation, formatting, and spell checking

### Code navigation with ctags

Gamgee integrates with [universal-ctags](https://ctags.io/) using `$samword`,
`gamgee -B -q` (to jump quietly when there is a single match), and button 2
`open` (when multiple definitions match), with `Alt-Left` (`j`) jumping back.
See [Integrating external tools](../README.md#integrating-external-tools) in
`README.md` for a ready-to-use `gamgee-tag` script and key and mouse-chord
bindings.

### Language Server Protocol (LSP)

Gamgee works with language servers such as `gopls` and `clangd` through
[acme-lsp](https://github.com/9fans/acme-lsp) in `-headless` mode, connecting
`$samdot` to definitions, type definitions, references, hover documentation,
formatting, and cross-file renames with automatic buffer reloading.  See
[doc/acme-lsp.md](acme-lsp.md) for the complete setup guide and walkthrough.

### Auto-formatting code

There are two convenient ways to run an external code formatter:

1. **Pipe the buffer through the formatter** (works on unsaved buffers and
   undoes cleanly with `Control-Z`):

   ```
   ,|gofmt
   ,|clang-format
   ,|ruff format -
   ,|prettier --stdin-filepath "$samfile"
   ```

2. **Format the saved file on disk.**  Write the file with `Control-S` (or `w`),
   then run the formatter in place (`!gofmt -w "$samfile"` or
   `!clang-format -i "$samfile"`).  Because `reload` is enabled by default,
   Gamgee automatically reloads the clean buffer as a single undoable step.

You can bind `"A-f"` in `config.toml` either to a single formatter
(`{ cmd = ',|gofmt' }`) or to a small shell script that inspects `$samfile`'s
extension and dispatches to the right formatter.

### Spell checking with `aspell`

To list unique misspelled words in the selection or the whole buffer (even
before saving):

```
>aspell list | sort -u
,>aspell list | sort -u
```

Pass `--mode=` to skip markup or code syntax (`aspell dump modes` lists all
installed modes—for example, `markdown`, `html`, `tex`, `nroff`, `email`, and
`ccpp` for C/C++ comments and string literals):

```
,>aspell --mode=markdown list | sort -u
,>aspell --mode=ccpp list | sort -u
```

Double-click any reported word in the command window and use `look` or `/word/`
to jump to it in the file.

To get clickable `file:line:` diagnostics with spelling suggestions directly in
the command window, save the following helper as `~/.local/bin/gamgee-spell`
(and `chmod +x` it):

```sh
#!/usr/bin/env sh
# gamgee-spell [aspell-args...]: check stdin with aspell and print file:line
# diagnostics with up to five suggestions for button 2 "open".
sed 's/^/^/' | aspell -a "$@" | awk -v f="${samfile:-stdin}" '
NR == 1 { next }
/^$/ { line++; next }
/^& / {
    word = $2
    sub(/^[^:]*: /, "")
    n = split($0, a, ", ")
    sugs = a[1]
    for (i = 2; i <= n && i <= 5; i++) sugs = sugs ", " a[i]
    printf "%s:%d: %s (%s)\n", f, line + 1, word, sugs
}
/^# / {
    printf "%s:%d: %s\n", f, line + 1, $2
}
'
```

(`sed 's/^/^/'` enables `aspell -a`'s terse/literal prefix on every line so
lines beginning with `#`, `*`, `-`, or other punctuation are not interpreted as
`aspell` control commands.)  Run `,> gamgee-spell` or
`,> gamgee-spell --mode=markdown` in the command window, or bind it in
`config.toml`:

```toml
[keys]
"A-s" = { cmd = ",> gamgee-spell" }
```

Each reported line looks like `notes.md:14: mispeled (misspelled, ...)` and
opens at that line with button 2 `open`.

For full-screen interactive checking (`aspell -c`), note that Gamgee's `W` shell
window is a dumb terminal and cannot run curses programs.  Instead, save the
file in Gamgee, run `aspell -c file` in an external terminal, and return to
Gamgee—automatic reloading will update the buffer cleanly as a single undo step.

## Version control, diffing, and multi-file workflows

### Diff unsaved edits against the file on disk

Before saving—or when deciding whether to revert a modified buffer with `e`—pipe
the buffer into `diff -u` against `$samfile`:

```
,> diff -u "$samfile" -
```

### Git integration

Use `$samfile` and `$samline` to inspect history without leaving the editor:

```
!git status -s
!git diff "$samfile"
!git blame -L "$samline,+1" "$samfile"
!git log -L "$samline,$samline:$samfile" -n 1
```

Open every file modified in the Git working tree at once:

```
B <git diff --name-only
```

For longer Git sessions (interactive logs, staging hunks, running tests), open a
dumb-terminal shell window with `W`.  To make `git commit`, `git rebase -i`,
`crontab -e`, and `sudoedit` open files in your running Gamgee and wait until
you close them, set:

```sh
export EDITOR='gamgee -E'
```

### Managing many open files and sessions

```
X/^'/ w                     write all modified files
Y/^'/ D                     close all unmodified files
X/_test\.go$/ D             close all open Go test files
b typing                    fuzzy-switch to an open file (e.g., internal/term/typing.go)
b typing:42                 fuzzy-switch and jump to line 42
B <find src -name '*.go'    open all matching files
S ~/work.toml               save open files, window layout, and interactive W shells
L ~/work.toml               restore a saved session (or start with: gamgee -l ~/work.toml)
```

### Acme-style command scratch buffers

Open a nameless buffer (`B` or button 3 `new`), resize it into a narrow strip,
and keep frequently used commands in it—for example, `!go test ./...`,
`!go vet ./...`, `X/^'/ w`, `|fmt -w 80`, or `!git status -s`.

Bind the bare `send` command to a mouse chord with `target = "mouse"` (such as
`Alt` + button 2) in `config.toml`:

```toml
[[chord]]
modifiers = "A"
from = ""
to = "2"
command = "send"
target = "mouse"
```

Now holding `Alt` and clicking button 2 on a selection (or single-word command)
in the scratch buffer runs it in `~~sam~~` against whichever file you are
editing, without shifting focus or changing the current file.  You can also bind
`"A-Return" = "send"` to execute the selected command from the keyboard.

## Encodings, line endings, builds, and documentation

### Convert character encodings and line endings

Because Gamgee preserves raw non-UTF-8 and NUL bytes verbatim when piping text
to shell commands, legacy encodings can be converted to UTF-8 in place:

```
,| iconv -f latin1 -t utf-8
```

To convert standalone classic Mac `CR` line endings to `LF`:

```
,| tr '\r' '\n'
```

To convert between Unix (`LF`) and Windows (`CR LF`) line endings, toggle the
file's `crlf` option and write the file:

```
o nocrlf
w
```

(Or `o crlf` followed by `w` to write `CR LF` endings.)

### Build, test, and read documentation inside Gamgee

Run one-off builds and tests from the command window with `!make` or
`!go test ./...`, or open a persistent shell window with `W` for longer
build-and-test sessions, REPLs, or running `gamgee -B file` from the shell
(`GAMGEE_SOCKET` is exported automatically).  Compiler, linter, and test errors
printed in `file:line` or `file:line:col` format can be jumped to directly with
button 2 `open`, with `Alt-Left` (`j`) returning afterward.

To read man pages inside Gamgee on Unix, open one in a shell window or pipe it
to the command window:

```
W man gamgee
!man "$samword" | col -bx
```

Binding `"A-m" = { cmd = '!man "$samword" | col -bx' }` looks up the manual page
for the word under the cursor with a single keystroke.

### Scripted edits from the command line

For batch text processing in shell pipelines—outside the graphical or text-mode
interface—use stream-editor mode (`gamgee -S`), which edits standard input or
files in memory without temporary files:

```sh
gamgee -S 's/\n\n+/\n\n/g' < notes.md
gamgee -n ',10p' file.txt
gamgee -e 's/foo$/bar/' -e 'o nocrlf' dos.txt
```

For multi-file scripted edits that write files in place, pipe commands into
line-editor mode (`gamgee -d`):

```sh
printf ',s/old/new/g\nw\nq\n' | gamgee -d file.txt
```
