# Scope

Gamgee is an extended [sam][wiksam].  Because sam is widely admired for being
small and conceptually simple, extending it raises an obvious question: which
additions belong in Gamgee, what counts as bloat, and where are the boundaries
against feature creep?

[wiksam]: https://en.wikipedia.org/wiki/sam_(text_editor)

This document explains the principles behind what is in scope for Gamgee and why
various features—including several that are standard in other text editors—are
intentionally omitted.  For a complete list of behavioral differences from
plan9port's sam, see [doc/compat.md](compat.md); for technical limitations and
implementation trade-offs, see [doc/limitations.md](limitations.md); and for
ways to accomplish tasks that Gamgee leaves to external tools or the command
language, see [doc/howto.md](howto.md).

## What is in scope

### Precedents: deadpixi/sam and acme

Two existing editors provide the baseline for acceptable extensions:

- **[deadpixi/sam](https://github.com/deadpixi/sam).**  Anything implemented by
  deadpixi's fork of sam is generally in scope.  Gamgee adopts its configurable
  colors, key bindings, mouse chords, `P` command, and fuzzy matching in `b`,
  among other ergonomic refinements.
- **[acme](https://doc.cat-v.org/plan_9/4th_edition/papers/acme/).**  Precedent
  in Rob Pike's other editor is a point in a feature's favor.  Gamgee borrows
  acme-style mouse chording (including 1-2-3 copy and 1-3-2 paste undo),
  drag-scrolling selections, file-name completion (`Control-F`),
  focus-follows-mouse, sessions (`S` and `L`, analogous to `Dump` and `Load`),
  and interactive dumb-terminal shell windows (`W`, analogous to `win`).
  However, acme's scope is broader than Gamgee's: acme is not just a text
  editor, but a "user interface for programmers" that hosts mail readers,
  directory listings, and client programs over a 9P filesystem.  Gamgee takes
  acme's editing ergonomics without trying to become an integrated programming
  environment.

### Practical modern usability

Stock plan9port sam is too feature-poor to be comfortable for everyday work, and
even deadpixi/sam leaves noticeable gaps.  Most features in Gamgee that lack
precedent in deadpixi/sam or acme were added simply because doing without them
was a recurring inconvenience in modern workflows:

- **Automatic file reloading (`reload`).**  External tools routinely rewrite
  files on disk—code formatters such as `gofmt` and `clang-format`, version
  control commands, language server refactors, and AI/LLM coding agents.
  Reloading clean buffers automatically is essential for working smoothly
  alongside them.
- **Per-file options and `.editorconfig` support.**  Mixed indentation styles
  (hard tabs in Go and Makefiles, two or four spaces in Python, YAML, or web
  code), mixed line endings (`LF` and `CR LF`), and varying trailing-whitespace
  or final-newline rules are the norm across modern repositories.
- **Lossless non-UTF-8 and `CR LF` handling.**  Opening and saving a file with
  Windows line endings, embedded NUL bytes, or legacy-encoded text should not
  silently corrupt it.
- **Desktop and editing ergonomics.**  Automatic system clipboard
  synchronization (replacing manual `<rio>`), file names with spaces and `~`
  prefixes, `:line` suffixes on file names, button 2 `open` (replacing Plan 9's
  plumber with native desktop openers), single-instance `-B`/`-E`, jump history
  (`j`/`j-`), reloadable configuration (`C`), runtime font zooming,
  drag-and-drop file opening, built-in stream-editor mode (`-S`), interactive
  line editing in `-d`, and full keyboard access to menus and window layout.
- **Reliable saving of unwritten changes.**  Periodic live saves and shutdown
  rescue saves under `$XDG_STATE_HOME`—with `norescue` patterns and
  `rescue_max_size` to protect sensitive or huge files—replace plan9port's
  `~/sam.save` script.
- **Hooks for external tools.**  Extra shell environment variables (`$samline`,
  `$samcol`, `$samdot`, `$samword`, and `$sammod`), `GAMGEE_SOCKET`, and
  `{ cmd = "..." }` / `send` bindings exist specifically so Gamgee can cooperate
  with external tools instead of absorbing them.

The common thread is that every addition either addresses core editing mechanics
that an external program cannot cleanly supply, or makes Gamgee a better citizen
in a Unix toolkit.  None of them breaks sam's central model that every file is
just plain text.

### Platform support and the text-mode interface

Supporting additional desktop and Unix platforms is generally in scope:

- **Unix parity and Microsoft Windows.**  Plan 9 from User Space is already
  broadly portable across Unix systems, so supporting Linux, macOS, FreeBSD, and
  OpenBSD (along with `-tags nogui` on NetBSD, DragonFly BSD, and illumos) is
  simply parity.  The only genuinely new operating system target is native
  Microsoft Windows (built in pure Go with no WSL or Cygwin dependency).
  Although [WSL][wsl] provides a better experience in many ways than the native
  Windows port, the author personally uses Windows inside virtual machines where
  installing WSL is impractical for disk-space reasons—a primary motivation for
  supporting it natively.
- **The text-mode interface (`-t`).**  Gamgee's pure-Go TUI serves two purposes:
  convenience (editing over SSH or on headless machines without a graphical
  display) and platform support (running on Unix systems that Gio does not
  support, or in `-tags nogui` builds without cgo or graphical libraries).
  Rather than introducing a separate terminal-editor paradigm, it reproduces
  sam's multi-window interface in character cells.

[wsl]: https://learn.microsoft.com/en-us/windows/wsl/install

## What is out of scope

### Non-editor applications

Gamgee is only a text editor, following the Unix philosophy: "do one thing and
do it well."  It is not meant to replace other categories of software or become
an operating environment.  Consequently, it will not include:

- An email reader ([Zawinski's Law][zawlaw] notwithstanding).
- A web browser.
- An IRC or chat client.
- A file or directory manager.
- A debugger.
- A full VT100/ANSI terminal emulator (the `W` shell window is deliberately a
  dumb terminal, not a replacement for `xterm` or a terminal multiplexer).
- Games such as Tetris.

[zawlaw]: https://en.wikipedia.org/wiki/Jamie_Zawinski#Zawinski's_Law

### Tasks handled just as well by external tools

Anything that external Unix programs already do well does not belong inside
Gamgee.  Examples include case conversion (`|tr`), sorting and deduplicating
lines (`|sort`, `|uniq`), rewrapping paragraphs (`|fmt`, `|par`, `|fp`), spell
checking (`aspell`), code formatting (`gofmt`, `clang-format`), project-wide
search (`rg`, `grep`), symbol indexing (`ctags`), language server integration
(`acme-lsp`), version control (`git`), and encoding conversion (`iconv`).

Sam's `<`, `>`, `|`, `!`, and `W` commands—combined with Gamgee's shell
environment variables, automatic reloading, and configurable key and mouse
bindings—delegate these tasks cleanly without bloating the editor.  See
[doc/howto.md](howto.md) for concrete recipes and [doc/acme-lsp.md](acme-lsp.md)
for language server integration.

### Syntax highlighting

Rob Pike, the author of sam and acme, famously dislikes syntax highlighting
("[Syntax highlighting is juvenile.][pike-hl]").  Although working without it
takes some getting used to, syntax highlighting is not actually necessary to
read or write code.  Full syntax highlighting can be visually distracting,
splashing too many colors across the screen—often jarring ones that invite
endless theme tweaking.

[pike-hl]: https://groups.google.com/g/golang-nuts/c/hJHCAaiL0so/m/kG3BHV6QFfIJ?pli=1

Until the 1990s, syntax highlighting was uncommon, and programmers managed
without it.  Even today, many well-known programmers use editors that lack it
(for example, Linus Torvalds uses [uEmacs](https://github.com/torvalds/uemacs)).

While [minimal syntax highlighting](https://ctrl-c.us/posts/highlight) (such as
rendering only comments in a muted color) is unobjectionable aesthetically, it
still adds substantial engineering complexity: it requires lexers, parsers, or
regular expressions for every supported programming language, all of which must
be updated as languages evolve and new languages appear.  More fundamentally, in
Gamgee every file is just plain text.  Supporting syntax highlighting would
require introducing a notion of "filetypes"—detection rules, user overrides, and
language definitions—which is a large increase in conceptual complexity that is
not justified even for minimal highlighting.

Further reading:

- [A case against syntax highlighting](https://www.linusakesson.net/programming/syntaxhighlighting/),
  Linus Åkesson, August 26, 2007.
- [How I program without syntax highlighting](https://hakon.gylterud.net/opinion/syntax-highlighting.html),
  Håkon Robbestad Gylterud, September 30, 2018.
- [:syntax off](https://web.archive.org/web/20170319161308/https://www.kyleisom.net/blog/2012/10/17/syntax-off/),
  Kyle Isom, October 17, 2012.

### On-screen line numbers

A permanent line-number gutter wastes horizontal screen real estate and adds
constant visual clutter.  Unlike keyboard-driven modal editors such as Vim—where
visible line numbers help construct relative motions or `:line` ranges—Gamgee's
mouse interface lets you point, select, and edit directly without caring which
line number the text sits on.

When line numbers do matter, such as navigating compiler errors or `grep`
output, button 2 `open` and `:line` suffixes on `B`, `b`, `e`, and `gamgee -B`
jump straight to the referenced line without printing a gutter in every window.
Within the command language, `=` prints the current line and character address,
and typing a plain integer (such as `42`) jumps directly to that line.

### Word wrapping

Gamgee (like sam and acme) soft wraps long lines at whatever character no longer
fits in the window.  Many text editors implement word wrapping, where soft line
wrapping breaks early at whitespace to avoid mid-word wraps.  This improves the
readability of documents with long lines, e.g., a Markdown file with one line
per paragraph (as produced by Obsidian and similar tools).  Gamgee does not
implement word wrapping for a couple reasons.  First, it would add
disproportiionate complexity: fallback character wrapping for oversized words
and scripts without spaces, subtler frame layout and hit-testing, and pressure
to also add visual-line navigation, hanging indents, or per-filetype rules.
Second, word wrapping removes an important visual cue.  Because Gamgee has no
on-screen line numbers or wrap indicators, a mid-word break is what
distinguishes a soft-wrapped line from lines that end with real newlines—a
distinction that matters in an editor whose command language operates on logical
lines.

In cases where modifying the file is acceptable, long prose and comment lines
can be hard wrapped, so that each line ends before reaching the right edge of
the buffer window and is thus not subject to mid-word soft wrapping.  To hard
wrap text, pipe it through an external formatter such as `fmt`, `par`, or `fp`
(see [doc/howto.md](howto.md)).

### Localization

Gamgee is aimed primarily at computer programmers, most of whom read at least
some English.  Gamgee's user interface contains very little text—mainly short
menu labels and terse sam error messages—so the level of English required to use
it is modest, well below the typical proficiency of its audience.  By contrast,
localization would complicate the codebase, slow down new work, and create a
translation burden that is never finished.

(Editing non-English UTF-8 text is of course supported, within the per-cluster
left-to-right layout limits noted in [doc/limitations.md](limitations.md).)

### Non-UTF-8 character encodings

Other character encodings (ISO-8859-1, Windows-1252, Shift-JIS, UTF-16, and so
on) are legacy formats; convert such files to UTF-8 rather than expecting the
editor to manage multiple encodings natively.  Gamgee preserves non-UTF-8 bytes
and NUL bytes internally so opening and saving legacy or binary files does not
destroy data, and so an in-place conversion such as
`,| iconv -f latin1 -t utf-8` works without data loss, but it will not add
encoding detection, encoding selectors, or built-in transcoding tables.

### An embedded scripting or plugin language

Gamgee does not embed Lua, Lisp, Python, or a plugin API.  Configuration in
`config.toml` is deliberately declarative.  Extensibility comes from the sam
command language and external scripts written in whatever language you prefer,
connected through shell commands, dot environment variables, `gamgee -B`, and
configurable key and mouse bindings.

### Online help

Gamgee does not include an interactive help browser or built-in manual viewer.
The complete reference is the `gamgee(1)` man page (also rendered as
[doc/gamgee.1.md](gamgee.1.md)), and on Unix it can already be read inside
Gamgee with `W man gamgee`.

### Unsupported operating systems and targets

- **Anything unsupported by Go.**  Gamgee is written in Go, so operating systems
  that Go does not support are naturally out of scope.  If Go adds support for a
  suitable platform in the future, it can be considered.
- **Plan 9 from Bell Labs.**  Gio does not support Plan 9, and tcell provides
  only best-effort support.  Plan 9 already has the original sam and acme, and
  is not practical as a daily-driver operating system.
- **Mobile devices (Android, iOS).**  Gamgee's overlapping windows, three-button
  mouse controls, and command window are ill-suited to touchscreens and mobile
  form factors.
- **Web browsers.**  Gamgee is designed to be used alongside a local toolkit of
  Unix programs and the local filesystem; a browser port might be an interesting
  demo, but would not be very practical.

### Dependency forks and architectural complexity

Gamgee uses Gio and tcell as upstream dependencies rather than maintaining
custom forks to work around library quirks, and prefers simple internal designs
(flat rune slices, per-cluster left-to-right text layout) over complex machinery
unless real use proves it necessary.  See [doc/limitations.md](limitations.md)
for the specific boundaries that follow from these choices.
