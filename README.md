# Gamgee

> [!WARNING]
> This software is pre-alpha quality.  _Caveat emptor_.

Gamgee is a fork of the [sam][wiksam] text editor, written in Go, with no
dependency on [Plan 9 from User Space][p9p], extended to support
[new features](#new-features-in-brief).  Jump to the bottom to see the
[Screenshots](#screenshots).

[wiksam]: https://en.wikipedia.org/wiki/sam_(text_editor)
[p9p]: https://github.com/9fans/plan9port

## AI/LLM disclosure

The majority of the code in this repository was written by AI/LLM coding agents,
with (at best) cursory human review.

## Documentation

The `gamgee(1)` man page is the complete reference for Gamgee.  See
[gamgee.1.md](doc/gamgee.1.md) for a Markdown version which can be read from
GitHub; or [gamgee.1](doc/gamgee.1) for the mdoc source which can be read from a
terminal with `man doc/gamgee.1` (or `man gamgee` after installation).  See
[doc/howto.md](doc/howto.md) for recipes covering common editing tasks,
[doc/scope.md](doc/scope.md) for what is in and out of scope for Gamgee,
[doc/limitations.md](doc/limitations.md) for a list of known limitations, and
[TODO.md](TODO.md) for planned work.

Gamgee is a fork of sam: it uses the same command language and its GUI is nearly
identical.  Hence, most documentation written for sam is applicable to Gamgee
also.  For those not already familiar with sam, the following is recommended
reading:

- [The Text Editor `sam`](https://research.swtch.com/sam.pdf) by Rob Pike: the
  original white paper.
- [A tutorial for the sam command language](http://doc.cat-v.org/bell_labs/sam_lang_tutorial/sam_tut.pdf)
  by Rob Pike.
- [sam reference card](https://9p.io/sources/contrib/steve/doc/sam-refcard.pdf)
  by Steve Simon.
- [sam(1)](https://9fans.github.io/plan9port/man/man1/sam.html) man page
  (plan9port version)—note that the portions relevant to Gamgee are included in
  `gamgee(1)`.

Acme, Rob Pike's other text editor, was an inspiration for several of Gamgee's
features, including mouse chording, sessions, file name completion, and shell
windows.  Mouse chording in particular may be unfamiliar to users who have never
used Acme before, so it may be useful to learn about that editor:

- [Acme: A User Interface for Programmers](https://doc.cat-v.org/plan_9/4th_edition/papers/acme/)
  by Rob Pike: the original white paper.
- [A Tour of Acme](https://research.swtch.com/acme), a video tour by Russ Cox.
- [acme(1)](https://9fans.github.io/plan9port/man/man1/acme.html) man page.

## Overview

Gamgee implements both halves of sam: the command language (`gamgee -d` is a
line editor, like `sam -d`) and a graphical interface, with sam-style windows,
menus, and mouse controls.  In addition to the graphical interface, Gamgee also
implements a pure-Go text-mode (TUI) interface, which is designed to mimic the
UX of the graphical interface while running in the terminal.

The core of Gamgee is derived from a Go port of plan9port's sam, specifically
the host portion of it; see Gamgee's [initial commit][git1st].  The graphical
and text-mode interfaces are original.

[git1st]: https://github.com/ixtenu/gamgee/commit/16c719d1aaf56dec1f0e6a5aa83e428fc66dd581

## Platform support

- Tier 1: **Linux** is the primary platform for development and testing; it is
  also the platform where this editor is most commonly used to do real work.
- Tier 2: **FreeBSD, OpenBSD, and macOS** are supported but lightly tested.
  macOS has only been tested on an amd64 virtual machine, not on Apple Silicon.
- Tier 3: **Windows** is supported but without certain Unix-specific features
  (`W` shell windows, built-in raw-mode `-d` line editing, and TUI `suspend`).
  Lightly tested.
- Tier 4: **NetBSD, DragonFly BSD, and illumos (OpenIndiana)** are supported
  with `-tags nogui` (text-mode and line-editor interfaces), since Gio (the GUI
  library used by Gamgee) does not support them.  Lightly tested.
- Anything else is completely unsupported.

## New features in brief

Gamgee has extended plan9port sam with many new features, most notably:

- **Per-file options**: several options can be independently configured for each
  open file.  [EditorConfig](https://editorconfig.org/) files are supported;
  when found, they are consulted for the default options for each opened file.
  - **Tab size** and **tab expansion**.
  - **Final newline**: if enabled, when a file is missing its final newline,
    Gamgee adds it, rather than warning about it.
  - **Trim trailing whitespace**.
  - **Line endings**: CR LF is supported in addition to LF.
- **Reloading of externally modified files**: if a file is modified externally
  and its buffer is not dirty, it is automatically reloaded.  This makes it much
  more convenient to run commands like `gofmt` or `clang-format`.
- **Mouse chording**: acme-style mouse chords for cut/copy/paste.
- **File name completion**: hit a key (Control-F by default) to complete the
  file name before the cursor.  Inspired by acme's file completion feature, but
  completion candidates are displayed differently: Gamgee uses a transient popup
  window.
- **Shell windows**: interactive dumb-terminal windows that can be used from
  within the editor (inspired by acme's `win`).
- **Sessions**: save a session and load it later to pick up where you left off
  (inspired by acme's `Dump` and `Load` commands).
- **Focus follows mouse** (opt-in feature, borrowed from acme).
- **Customizable colors** (borrowed from [deadpixi/sam][dpsam] and extended).
- **Customizable key bindings** (borrowed from deadpixi/sam and extended) with
  new default key bindings.
- **Customizable mouse bindings** with new default mouse bindings.
- **Reloadable configuration**: Gamgee can be told to reload its configuration
  file while it is running—no need to restart to apply configuration changes.
- **Adjustable text size**: increase or decrease font size at run time, without
  editing the configuration file.
- **Tilde path prefix**: this abbreviation for the home directory is used in the
  mouse-3 file menu and is supported by sam commands like `B` and `cd`.
- **Unwritten changes** are saved periodically and during abnormal termination,
  with automatic recovery.  Can be selectively disabled to protect the contents
  of sensitive files.
- **Clipboard synchronization**: Gamgee synchronizes with the system clipboard
  during cut/copy/paste, unlike sam which requires an explicit `<rio>` command
  to synchronize.
- **Jump history**: jump backward and forward through recent locations.
- **New shell command variables** make it possible to integrate with external
  tools like [ctags](https://ctags.io/) or even language servers.
- **Interactive line editor**: when run in line editor mode (`gamgee -d`),
  readline-style line editing with standard emacs keybindings is supported.
- **Text mode (TUI) interface**: run Gamgee on headless system with no graphical
  interface, or inside a remote SSH session.  The text mode interface mimics the
  graphical interface, providing a unique UX not found in any other text mode
  editor.
- **Microsoft Windows support**: runs natively, without WSL, Cygwin, etc.

[dpsam]: https://github.com/deadpixi/sam

These features (and others shared in common with plan9port sam) are described in
more detail below and in [gamgee(1)](doc/gamgee.1.md).

## Dependencies

Go 1.26 or later is required.  For builds which exclude the graphical interface
(`-tags nogui`), Go is the only dependency.  Go can be installed from
[go.dev](https://go.dev/dl/) or via a package manager.  If the packager manager
provides a version of Go older than 1.26, that may still work: Go 1.21 and later
automatically download the newer Go that Gamgee's `go.mod` requires, unless
`GOTOOLCHAIN` is set to `local` or the download is blocked.  If the package
manager provides a version of Go older than 1.21, or if the older Go cannot
download a newer one, then download and install Go directly from go.dev.

The graphical interface is drawn with [Gio](https://gioui.org) and
[FreeType](https://freetype.org), which need a C compiler, `pkg-config`, and the
development files for FreeType, Wayland, X11, xkbcommon, EGL, and Vulkan.

### Nix

If using the Nix package manager, running `nix-shell` will start an interactive
shell from [shell.nix](shell.nix) that has Go and the libraries the graphical
interface needs.

### Ubuntu 26.04 and Debian 13

Install the build dependencies with `apt`:

    sudo apt install golang-go build-essential pkg-config libfreetype-dev \
        libwayland-dev libx11-dev libx11-xcb-dev libxkbcommon-dev \
        libxkbcommon-x11-dev libxcursor-dev libxfixes-dev libegl-dev \
        libvulkan-dev

The tests that run the full program under a compositor and validate the desktop
entry also need the following packages, and are skipped without them:

    sudo apt install weston xwayland desktop-file-utils

### Arch Linux and derivatives

Install the build dependencies with `pacman` on Arch Linux and its derivatives
(e.g., EndeavourOS):

    sudo pacman -S --needed go base-devel freetype2 wayland libx11 libxcb \
        libxkbcommon libxkbcommon-x11 libxcursor libxfixes libglvnd \
        vulkan-headers vulkan-icd-loader

The window tests and desktop entry validation are skipped without the following
packages:

    sudo pacman -S --needed weston xorg-xwayland desktop-file-utils

### Fedora

Install the build dependencies with `dnf`:

    sudo dnf install golang gcc make pkgconf-pkg-config freetype-devel \
        wayland-devel libX11-devel libxcb-devel libxkbcommon-devel \
        libxkbcommon-x11-devel libXcursor-devel libXfixes-devel \
        libglvnd-devel vulkan-headers vulkan-loader

The window tests and desktop entry validation are skipped without the following
packages:

    sudo dnf install weston xorg-x11-server-Xwayland desktop-file-utils

### FreeBSD

Install the build dependencies with `pkg` (as root, or with `doas`/`sudo`).  A C
compiler (`cc`) is included in the base system.

    pkg install go pkgconf freetype2 wayland libX11 libxcb libxkbcommon \
        libXcursor libXfixes libglvnd vulkan-headers vulkan-loader

Install `gmake` as well if building or installing with the [Makefile](Makefile),
which requires GNU make (`go build ./cmd/gamgee` does not).  Desktop entry
validation is skipped without `desktop-file-utils` (the compositor window tests
are Linux-only).

    pkg install desktop-file-utils

### OpenBSD

Install the build dependencies with `pkg_add` (as root, or with `doas`).  The C
compiler (`cc`), `pkg-config`, FreeType, X11, and Mesa/EGL are provided by the
base system and Xenocara (`comp`, `xbase`, and `xshare` file sets), and Gio does
not use Wayland or Vulkan on OpenBSD.

    pkg_add go libxkbcommon

Install `gmake` as well if building or installing with the [Makefile](Makefile),
which requires GNU make (`go build ./cmd/gamgee` does not).  Desktop entry
validation is skipped without `desktop-file-utils`, and emoji tests are skipped
without a system emoji font such as `noto-emoji` (the compositor window tests
are Linux-only).

    pkg_add desktop-file-utils noto-emoji

When running under software rendering without a hardware DRM driver (such as in
a virtual machine), Mesa's EGL X11 backend fails to attach shared memory against
OpenBSD's privilege-separated Xorg (`MESA: error: Failed to attach to x11 shm`),
leaving Gamgee's window unpainted.  Adding the following to `/etc/X11/xorg.conf`
and restarting Xorg works around this:

    Section "Extensions"
        Option "MIT-SHM" "Disable"
    EndSection

### NetBSD, DragonFly BSD, and OpenIndiana

Since Gio does not support these platforms, the only way to build Gamgee for
them is with `-tags nogui`; hence, the only dependency is Go itself.

    pkgin install go    # NetBSD
    pkg install go      # DragonFly BSD
    pkg install golang  # OpenIndiana

On NetBSD, `pkgin install go` installs a versioned command (such as `go127`) in
`/usr/pkg/bin` rather than an unversioned `go`; either invoke that command
directly or add `/usr/pkg/go*/bin` to `PATH`.

### macOS

Install the Xcode Command Line Tools (`xcode-select --install`), then install
Go, `pkg-config`, and FreeType with [MacPorts](https://www.macports.org/) or
[Homebrew](https://brew.sh/).  Gio uses Apple's system frameworks directly, so
no X11 or Wayland libraries are needed.

    sudo port install go pkgconfig freetype   # MacPorts
    brew install go pkgconf freetype          # Homebrew

The compositor window tests are Linux-only, and off-screen rendering tests are
skipped when no Metal device is available (such as in a virtual machine, where
Gamgee falls back to Apple's software OpenGL renderer).

### Windows

Install Go 1.26 or later from [go.dev](https://go.dev/dl/) or via the Windows
Package Manager:

    winget install GoLang.Go

No C compiler, cgo, `pkg-config`, or FreeType installation is needed: on
Windows, Gamgee builds with `CGO_ENABLED=0`, using Gio's Direct3D 11 backend and
a built-in pure-Go glyph rasterizer.

    go build ./cmd/gamgee                                           # gamgee.exe (console + GUI/TUI/CLI)
    go build -ldflags="-H=windowsgui" -o gamgeew.exe ./cmd/gamgee   # GUI without a console window
    go build -tags nogui ./cmd/gamgee                               # TUI, line editor, and stream editor

Use `gamgee.exe` from a terminal or for `-d`, `-S`, `-t`, `-B`, and `-E`; use
`gamgeew.exe` when launching the graphical interface from Explorer or a shortcut
so Windows does not open a console window behind the editor.  For text mode
(`-t`), Windows Terminal is recommended over the legacy console host
(`conhost.exe`).  Remote open (`-B` and `-E`) uses Windows `AF_UNIX` sockets
(Windows 10 build 1803 and later).

Gamgee is designed to be used in conjunction with external Unix utility programs
(see [doc/howto.md](doc/howto.md) for some examples).  Running Gamgee on Windows
without such programs is a relatively impoverished experience; hence it is
recommended (but not required) to install a Windows version of these utility
programs and to make them available in your `%PATH%` when running Gamgee.  Some
options:

- [uutils](https://uutils.org/): cross-platform Unix utility programs.
- [MSYS2](https://www.msys2.org/): the base installation includes a Windows port
  of GNU coreutils; additional useful programs can be installed via `pacman`.
- [busybox-w32](https://frippery.org/busybox/): Windows port of BusyBox, which
  provides a lightweight all-in-one implementation of Unix utility programs.
  For convenient use with Gamgee, create an NTFS symbolic link for each of the
  individual utilities, e.g.: `busybox --install C:\BusyBox-W32-Bin`.

Alternatively, Windows users can run a Linux build of Gamgee inside [WSL][wsl],
where the Unix utility programs are already available; this also allows using
features only provided by Unix versions of Gamgee (mostly notably, `W` shell
windows).

[wsl]: https://learn.microsoft.com/en-us/windows/wsl/install

### Comparing with sam

Installing plan9port's sam (also provided by shell.nix) allows comparing its
behavior to Gamgee.  On Arch Linux, run `sudo pacman -S --needed plan9port`; on
FreeBSD, run `pkg install plan9port`; on OpenBSD, run `pkg_add plan9port`.
Ubuntu, Debian, and Fedora do not package plan9port, but it can be built from
[source](https://github.com/9fans/plan9port).

### Regenerating the Markdown man page

[Pandoc](https://pandoc.org/) 3.6 or later (also provided by
[shell.nix](shell.nix)) is an optional dependency used only to regenerate
[doc/gamgee.1.md](doc/gamgee.1.md) from [doc/gamgee.1](doc/gamgee.1) after
editing the man page (earlier versions do not include the `mdoc` reader):

    pandoc --from=mdoc --to=gfm-raw_html --lua-filter=doc/mdoc-gfm.lua doc/gamgee.1 -o doc/gamgee.1.md

## Building and running

To build, run either `make` or:

    go build ./cmd/gamgee

To build without cgo or any graphical dependencies (keeping the text-mode
interface, line editor, and stream editor):

    go build -tags nogui ./cmd/gamgee

To run:

    ./gamgee [file[:line] ...]     # graphical interface (or text mode if no display)
    ./gamgee -t [file[:line] ...]  # text-mode (TUI) interface in the terminal
    ./gamgee -l session.toml       # restore a saved session
    ./gamgee -d [file[:line] ...]  # the line editor
    ./gamgee -S script [file ...]  # the stream editor (like ssam)
    ./gamgee -B file[:line] ...    # open files in a running Gamgee
    ./gamgee -E file[:line] ...    # like -B, but wait until the files are closed

When starting Gamgee from the terminal, especially if this is done frequently,
the executable name (`gamgee`) may be found to be inconveniently long; consider
creating a shell alias with a shorter name (e.g., `gg`, `gam`, or `sam`, and
`alias ssam='gamgee -S'` for stream editing).

### Installing

    nix-shell --run make                # builds ./gamgee
    make install PREFIX=$HOME/.local    # for yourself
    sudo make install                   # or for everyone, under /usr/local
    make uninstall PREFIX=...           # use the same PREFIX used for install

This installs the program, its [man page](doc/gamgee.1), its icon, and a desktop
entry that adds Gamgee to the desktop's application menu and registers it for
text files.  The desktop entry invokes the program by its full path, so
`PREFIX/bin` need not be in the desktop's `PATH`.  Setting `DESTDIR` installs
the files into a staging directory, as when building a package.  `make install`
builds nothing if `./gamgee` is up to date, so you can run `make` inside the nix
shell and then run `make install` outside it.

On Wayland, the window's icon comes from the desktop entry, so an uninstalled
`gamgee` has no icon.  On X11, macOS, and Windows, the window sets its own icon.

## Using the graphical and text-mode interfaces

- **Button 1** (left) selects text and makes the clicked window current.  A
  double click selects a word, a line, or the text between brackets or quotes,
  highlighting the selection on the second press while button 1 is still held
  (as in acme, so 1-1-2 and 1-1-3 chords act on a visible selection); the
  500 ms double-click interval can be changed via `double_click` under `[mouse]`
  in the configuration file.  Holding button 1 with the pointer above or below
  the window's text scrolls the window in that direction (faster the farther the
  pointer is from the text), so a selection can extend beyond the visible
  window.
- **Button 2** (middle) opens the editing menu: cut, paste, snarf, look, open,
  and the last search pattern.  In the command window, `send` replaces the
  search item; in shell windows (`W`), `send` and `interrupt` appear at the
  bottom.  Shift with the right button also acts as button 2.
- **Button 3** (right) opens the window and file menu: new, zerox, resize,
  close, write, followed by `~~sam~~`, any open shell windows (in creation
  order), and the open files.  Choosing `new` or a file that has no window
  changes the cursor to a crosshair: sweep out a rectangle for the window with
  button 3, or simply click button 3 to fill the space below the command window.
- A menu opens with the last-chosen item under the pointer, so a quick click
  repeats it.  If shifting the menu to fit on screen moves that item away from
  the pointer, no item starts selected.
- **In the scrollbar**, button 1 scrolls backward, button 3 scrolls forward, and
  button 2 jumps to a position in the file.
- **The scroll wheel** scrolls three lines per notch, both up and down; the
  `[mouse]` table in the configuration file can change this amount.  A touchpad
  scrolls in proportion to finger movement.  Holding Control while turning the
  scroll wheel increases or decreases the font size.
- **Chords**: while holding button 1, pressing button 2 cuts and pressing button
  3 pastes.  As in acme, if you keep holding button 1, pressing the other button
  undoes the first action: 2 then 3 copies the selection, and 3 then 2 undoes a
  paste.  Either way, the file is left as it was and is not newly marked
  modified.
- **Focus follows mouse**: off by default.  Setting `focus_follows_mouse = true`
  under `[mouse]` in the configuration file activates any window (including the
  command window) as the pointer moves into it, without clicking or raising it;
  moving into blank space or outside the editor leaves the current window
  unchanged.
- **Drag and drop** (graphical mode on Windows, macOS, and X11): dragging one or
  more local files from a file manager onto the Gamgee window opens each file
  with `B` (echoed in the command window, opening a window for each file) and
  raises the editor window.  Directories, non-local URIs, and paths that cannot
  be opened are skipped with a `?drop:` message in the command window without
  preventing valid files in the same drop from opening.  Not supported on
  Wayland or in text mode (`-t`); see [doc/limitations.md](doc/limitations.md).
- Commands are typed in the command window at the top.  When Gamgee starts with
  one or more files on the command line (without `-l`), it automatically opens
  and focuses the first file below the command window and leaves any additional
  files unread in the button 3 menu.  Likewise, when a command (such as `B`)
  makes a file current and that file has no window, Gamgee automatically opens
  one below the command window so subsequent commands apply to it; in sam, you
  must sweep a window for it manually.  Jumping to a line or match (via `:line`,
  addresses, searches, or `look`) centers it in the file window when it is not
  already comfortably in view; `j` instead restores the scroll position where
  you left off, centering only if the target no longer fits on screen.

Default key bindings:

| Key | Action |
|---|---|
| Arrow keys | move the cursor; Up and Down preserve its horizontal position across tabs, wide characters, and proportional fonts |
| Shift-Arrow keys | start, extend, or shrink the selection by a character or a line |
| Home, End (Control-A, Control-E) | move to the start or end of the line |
| Page Up, Page Down | scroll by a window |
| Backspace (Control-H), Delete | delete a character; Backspace deletes leading spaces to a tab stop if `expand` is set |
| Control-W, Control-Backspace | delete the word before the cursor |
| Control-U | delete to the start of the line |
| Escape | select what was just typed |
| Control-K | jump between the command window and the file |
| Alt-Left, Alt-Right | jump backward or forward through recent file and line positions (`j`, `j-`) |
| Control-X, Control-C, Control-V | cut, snarf, paste |
| Control-C | interrupt a busy command, or interrupt a live shell window when nothing is selected |
| Control-D | send end-of-file (`EOF`) in a live shell window |
| Control-Q | exchange the snarf buffer with the system clipboard |
| Control-S | write the file |
| Control-Z | undo the last edit (`u`) |
| Control-Y, Control-Shift-Z | redo the last undone edit (`u-`) |
| Tab | insert a tab, or spaces if the file's `expand` option is set |
| Control-Tab | always insert a tab |
| Control-F | complete the file name before the cursor (see below) |
| Control-+, Control-=, Control--, Control-0 | increase, decrease, or reset the font size (graphical mode) |
| Control-L | clear and redraw the screen (text mode) |
| F2, F3 | open the button 2 or button 3 menu from the keyboard |

Keys and chords can be rebound in the configuration file; additional commands
without default bindings (such as `send`, `wordleft`, `wordright`, `delwordfwd`,
`nextwin`, `prevwin`, `interrupt`, and `suspend`) are listed in
[doc/config.example.toml](doc/config.example.toml).  In particular, binding
bare `"send"` to a key or a `target = "mouse"` chord (such as `Alt` + button 2)
executes the selection or surrounding non-whitespace token in the command
window (or in a live shell window's PTY) without changing the snarf buffer—and
with `target = "mouse"`, without moving focus or the active file away from what
you are editing, enabling acme-style command scratch buffers.

**Keyboard access to menus and window layout.**  Both the graphical and
text-mode interfaces allow menus, window picking, and window sweeping to be
driven from the keyboard when a mouse is unavailable.  Press `F2` (`menu2`) or
`F3` (`menu3`) to open the editing or window menu, move the highlight with the
arrow keys (`C-p`/`C-n`, `Tab`/`Shift-Tab`, `PageUp`, `PageDown`, `Home`,
`End`), press `Return` or `Space` to select, and press `Escape` to cancel.
After choosing `zerox`, `resize`, `close`, or `write`, cycle candidate windows
with `Tab`/`Shift-Tab` or arrow keys (outlined with a dashed border) and press
`Return` or `Space` to confirm.  When sweeping a window rectangle, use arrow
keys to move the bottom-right corner (`Control` for 5-cell steps),
`Shift`-arrows to move the rectangle, `Alt`-arrows to adjust the top-left
corner, or the presets `f` (full screen), `m` (main area below the command
window), and `l`/`r`/`t`/`b` (left, right, top, or bottom half), then press
`Return` or `Space` to confirm (or drag with button 3 to finish by mouse).

### Text-mode interface

Pass `-t` to run Gamgee in the terminal using its pure-Go
[tcell](https://github.com/gdamore/tcell) front end.  Without `-t`, Gamgee also
falls back to text mode automatically when no graphical display is available
(`WAYLAND_DISPLAY` and `DISPLAY` unset on Linux/BSD, `SSH_TTY` or
`SSH_CONNECTION` set on macOS or Windows, or in `-tags nogui` builds).  Text
mode requires standard input and standard output to be a terminal and does not
support `TERM=dumb`; use `-d` there.

The text-mode interface paints the same overlapping sam windows, scrollbars,
menus, and completion popups onto terminal cells, supporting both mouse input
(including SGR mouse chording and scroll wheel where supported by the terminal)
and the keyboard controls above.  It ignores `[font]` and `[colors]` in
`config.toml`, instead using the terminal's default colors with subtle 8-color
accents (teal for the command window, green for shell windows and menus, and red
for window sweep outlines) and degrading cleanly to monochrome when `NO_COLOR`
is set or fewer than 8 colors are available.  There is no permanent status bar:
a transient top-right badge (`[pick]`, `[sweep]`, `[busy]`, or `[wait]`) appears
only when the editor is not in its normal arrow cursor state.  Bracketed paste
inserts text verbatim without triggering `autoindent`, system clipboard access
uses OSC 52 (falling back to Gamgee's internal snarf buffer if clipboard reads
are unsupported or time out), Control-L (`redraw`, a no-op in graphical mode)
clears and repaints the screen (also picking up any missed terminal resize), the
bindable `suspend` command (unbound by default, since Control-Z is undo; a no-op
in graphical mode) restores the terminal and suspends the editor with `SIGTSTP`
(reflowing and checking open files on disk when resumed with `SIGCONT`), and
`-B`, `-E`, sessions (`S`/`L`/`-l`), periodic saves, and signal rescue all work
as in graphical mode.

## Features in detail

**Options.**  Each file has editing options:

| Option | Meaning | Default |
|---|---|---|
| `tab=N` | width of a tab stop, in columns | 8 |
| `expand` / `noexpand` | typing a tab inserts spaces, and Backspace deletes leading spaces to a tab stop | `noexpand` |
| `indent` / `noindent` | new lines keep the previous line's indentation | `noindent` |
| `trim` / `notrim` | writing the file removes trailing whitespace from its lines | `notrim` |
| `finalnl` / `nofinalnl` | writing the file ends its last line with a newline | `nofinalnl` |
| `reload` / `noreload` | reload the file when it changes on disk | `reload` |
| `crlf` / `nocrlf` | writing the file ends its lines in CR LF | detected from the file, or `nocrlf` |
| `rescue` / `norescue` | save the file's unwritten changes for the next Gamgee session (see below) | `rescue` (or `norescue` above `rescue_max_size`) |

The `o` command prints the current file's options when given no arguments, or
sets the specified options:

    o                           print this file's options
    o tab=4 expand              4-column soft tabs in this file
    X/\.go$/ o tab=8 noexpand   hard tabs in every Go file

A file's options are determined in order from lowest to highest precedence:
built-in defaults, the `[options]` table in the configuration file, the `-o` and
`-a` flags, what was detected when the file was read (line endings, and
`norescue` when the file exceeds `rescue_max_size`), applicable `.editorconfig`
files (`indent_style`, `indent_size`, `tab_width`, `trim_trailing_whitespace`,
`insert_final_newline`, and `end_of_line`), and settings made with the `o`
command.  Above all of these, a matching `norescue` pattern in the configuration
file always forces `norescue` (see below).  Option changes take effect in the
file's windows immediately.  In `.editorconfig`, both `indent_size` and
`tab_width` set `tab`; when both are given, `indent_size` is used if
`indent_style = space`, and `tab_width` is used otherwise.  `charset` and
`end_of_line = cr` are ignored, and `insert_final_newline = false` sets
`nofinalnl`, leaving the end of the file as it is rather than stripping an
existing newline.

**Line endings.**  Reading a file converts each CR LF into a plain newline, so
CR characters are not displayed and `$` in a pattern matches at the end of the
line rather than after a CR.  If most of the file's lines ended in CR LF, its
`crlf` option is set, and writing the file ends every line in CR LF again.  Any
CR not followed by a newline is preserved, so a file whose lines all end in CR
LF is written back byte for byte.  If writing a file will change some of its
line endings—either because it mixes LF and CR LF or because `.editorconfig`
specifies the other style—Gamgee prints a warning when reading the file.  On
Unix, text read from shell commands (`<`, `|`) and text sent to them is not
converted; on Windows, CR LF in shell command output is converted to LF.

**Bytes that are not text.**  A file need not be UTF-8 throughout.  Each byte
that is not part of a valid UTF-8 character, as well as each NUL byte, is
displayed as � and preserved internally: writing the file restores the original
byte, so Latin-1 or binary files can be edited without data loss.  Reading such
a file prints a warning reporting how many non-text bytes were found.  Shell
command output is read the same way, and text sent to shell commands restores
the original bytes, so `,| iconv -f latin1 -t utf-8` converts a Latin-1 file.  A
literal U+FFFD in the file is treated like any other character.  Searching for �
matches preserved raw bytes as well as literal U+FFFD characters (while `look`
on a raw byte matches only that byte), and copying preserved raw bytes to the
system clipboard replaces them with �.

File names themselves must be valid UTF-8: Gamgee warns and skips non-UTF-8 file
names at startup and in `B`, `b`, and `D`, and rejects them in other file
commands, `-B`, `-E`, and `open`.  If the working directory is not valid UTF-8,
Gamgee warns and disables rescue saving for relative files (whose full paths
cannot be represented in UTF-8).  Directories cannot be opened as buffers:
Gamgee warns and skips them at startup and in mixed `B` file lists, and rejects
them with an error when `B` is given only directories or in `e`, `r`, `L`, `-B`,
and `-E`.

**Trailing whitespace.**  With `trim` set, `w` (and `write` in the button 3
menu) strips trailing spaces and tabs from every line, updating both the file on
disk and the editor buffer as a single change that `u` can undo.  This applies
only when writing the whole file; `w` with an explicit address writes the
addressed range unchanged.

**Final newline.**  With `finalnl` set, writing the whole file appends a newline
if the last line does not end with one, updating both the file on disk and the
editor buffer as a single change that `u` can undo (combined with `trim`, if
both are set).  An empty file stays empty.

**File names with spaces.**  In a file name given to a command (`B`, `b`, `D`,
`e`, `r`, `w`, `f`, `cd`, `S`, or `L`), a backslash escapes a following space,
tab, or backslash so it is treated as part of the name: `B my\ notes.txt` opens
`my notes.txt`.  A backslash before any other character is kept literally as
part of the name, as in sam.  File names are displayed without escape
backslashes; `open` and `gamgee -B` add escapes automatically.

**The home directory and Windows paths.**  In a file name given to a command, a
leading `~` (alone or followed by `/`) expands to the home directory (`$HOME` on
Unix, or `%USERPROFILE%` on Windows if `HOME` is unset), as in a shell:
`B ~/notes.txt`, `cd ~/src`.  Files under the home directory are displayed the
same way in the file menu and in command output, except for files inside the
current directory, which are shown relative to it as in sam.  `X` matches file
names as displayed.  `~user` is not expanded, and a file in a directory
literally named `~` is displayed (and can be specified) as `./~/name`.  On
Windows, Gamgee normalizes paths internally to forward slashes with native drive
letters (`C:/Users/alice/notes.txt`) and UNC roots (`//server/share/file.txt`),
accepting both `\` and `/` on input and matching paths case-insensitively while
preserving on-disk casing.

**Line numbers on file names.**  In `B`, `b`, `e`, and command-line arguments
(including `-B` and `-E`), a file name may end in `:line`, `:line:`,
`:line:col`, or `:line:col:`, as compilers and `grep` print them; any column
number is ignored, and Gamgee selects that line and scrolls it into view.  An
existing file or open buffer with the literal name always takes precedence;
otherwise, in `B`, `b`, `e`, and startup arguments, the suffix is stripped only
if the base file exists (in the menu or on disk).  If the line is past the end
of the file, the file still opens and Gamgee reports `?address range`.  `D`,
`r`, `w`, `f`, `cd`, `S`, and `L` always treat their arguments literally.

**Fuzzy matching in `b`, and `P`.**  Following [deadpixi/sam][dpsam], when no
menu entry matches the name given to `b` exactly, Gamgee compares it against the
basename of each open file's displayed name and then looks for the first open
file whose displayed name contains it as a substring (with `:line` suffixes
supported here too).  `b <command` and an empty `b ` do not perform fuzzy
matching.  The `P` command prints the current file's menu line without accepting
arguments (unlike `f`, which renames the file if given one).

**Reloading.**  A file that changes on disk while it has no unsaved edits is
automatically reloaded, with a notice in the command window.  Gamgee checks for
changes after every shell command (`!`, `<`, `>`, `|`) and whenever the editor
window regains focus.  Each reload is a single undo step.  A file with unsaved
edits is never reloaded; instead, the on-disk change is reported once, and `w`
still warns before overwriting it.

**Closing the window.**  The window's close button behaves like `q`: if no file
has unwritten changes, Gamgee exits; otherwise, the window stays open and the
command window prints `?changed files`.  Pressing the close button again with no
intervening changes closes Gamgee anyway, but unlike a second `q` (which
discards unwritten changes), the close button saves them as described below.  If
Gamgee is busy, the close request waits until it finishes; pressing the close
button again before then closes the window immediately, cancels the running
command, and saves unwritten changes.  On macOS, Command-Q exits immediately and
saves unwritten changes (as a termination signal does) rather than warning
first.

**Unwritten changes.**  If Gamgee exits while files have unwritten
changes—because the close button was pressed twice, a signal terminated it (its
parent terminal closed, Control-C was pressed there, or the session ended), or
it crashed—it saves each modified file in full under `$XDG_STATE_HOME/gamgee`
(`~/.local/state/gamgee` on Unix, or `%LOCALAPPDATA%\gamgee` on Windows when
`XDG_STATE_HOME` is unset).  Each save has its own directory with files stored
under their full paths, and Gamgee prints the save location to standard error.
The next Gamgee session automatically reopens those files, marks them modified,
and lists them in the command window: `w` writes a file back to disk, `D` twice
discards it, and `u` reverts to what is currently on disk.  If a file has
changed on disk in the meantime, the first `w` warns before overwriting it.
Once restored, a save is kept for two weeks under `restored`.  By contrast, sam
writes `~/sam.save`, a shell script that requires plan9port to run.

To protect against abrupt exits where Gamgee has no chance to save at shutdown
(such as `kill -9`, the kernel running out of memory, or a power failure), it
also saves modified files while running: two seconds after you pause editing, or
every twenty seconds if you edit continuously.  This live save uses the same
format under `running`; other Gamgee instances leave it alone while the editor
is running, and if the process dies without cleaning it up, the next Gamgee
session restores it so at most the last few seconds of work are lost.  Text
typed in the terminal but not yet sent to the host (at most part of a line) is
not included.  When Gamgee exits cleanly with no unwritten changes, or when you
run `q` twice to discard them, it deletes the `running` save.

Interactive line-editor mode (`-d` attached to a terminal) also saves unwritten
changes on `SIGHUP`, `SIGTERM`, or terminal hangup, performs the same periodic
live saves while interactive line editing is active, and prints a startup notice
if unclaimed saves exist in the state directory (leaving them unclaimed for a
graphical session or manual recovery, unless `norescue` is the default).
Non-interactive piped or redirected `-d` runs skip signal rescue and periodic
saving so aborted scripts do not pollute the state directory.

A file with the `norescue` option is never saved to the state directory: if
Gamgee exits while it has unwritten changes, those changes are lost, and Gamgee
reports only how many such files there were, without printing their names.  This
is intended for sensitive text that must not be copied outside its original
location, such as files on an encrypted mount (gocryptfs, EncFS, or VeraCrypt)
or decrypted copies handed to an editor by tools like
[gpgedit](https://github.com/ixtenu/gpgedit).  Use `o norescue` for a single
file, `gamgee -o norescue` for one session, or `rescue = false` in the
configuration file for every session.  A session started with `norescue` as its
default also leaves earlier sessions' saves untouched for the next Gamgee
session to open.  Because Gamgee saves changes periodically while running, set
`norescue` before editing a sensitive file: running `o norescue` afterward
removes its saved copy, but the text will already have been written to disk.

Instead of setting `norescue` manually, you can list sensitive locations once in
the configuration file:

    norescue = ["~/Private", "/dev/shm"]

Any file matching one of these patterns always has `norescue` enabled, whether
specified on the command line or opened later, and `o rescue` only prints a
warning.  Patterns use `.editorconfig` glob syntax (`*`, `**`, `?`, `[...]`,
`{a,b}`) and must begin with `/`, `~` (for the home directory), `**`, or a
Windows drive letter (`C:/`).  Each pattern is matched against the file's full
path and every ancestor directory (case-insensitively on Windows), so naming a
directory covers everything inside it; symbolic links are followed in both the
file path and the pattern.

To avoid large copies and save stalls when editing huge files, files larger than
`rescue_max_size` (10 MiB by default) when opened also default to `norescue`,
with a warning in the command window.  Whether the limit applies is decided when
the file is opened rather than changing as edits grow or shrink it, and
`o rescue` can still enable rescue saving for that file.  Set `rescue_max_size`
in `config.toml` (accepting byte integers or strings such as `"50MiB"`, `"50M"`,
or `"100MB"`, with `0` disabling the limit).

**Sessions.**  The `S [file]` command saves the current editing session to a
TOML file—`$XDG_STATE_HOME/gamgee/session.toml`
(`~/.local/state/gamgee/session.toml`) by default—and `L [file]` (or
`gamgee -l file` at startup) restores it.  A saved session records the working
directory, open files (including unread menu entries, explicit `o` options,
dots, marks, and the last search pattern), and, in graphical mode, every open
window's position, size, stacking order, scroll position, selection, zerox
clones, focus, and `C-k` jump target, along with running interactive `W` shell
windows (saved by working directory and respawned fresh on restore; `W cmd` and
exited shell windows are omitted).  Modified and nameless buffers have their
contents embedded in the session file; on restore, modified named files are
reopened as a single undoable change against disk (so `u` reverts to disk and
`w` warns if the file changed on disk in the meantime), while clean files are
read fresh from disk.  If Gamgee's window is a different size on restore than
when the session was saved, all sub-windows scale proportionally; on startup
with `-l`, the saved window size is also requested from the window manager.
Running `L` replaces the current session, warning `?changed files` once (as `q`
does) if any open file has unwritten changes; repeating `L` for the same file
with no intervening edits discards them and loads the session.  In line-editor
mode (`-d`), `S`, `L`, and `-l` save and restore the host state without window
geometry.  Because saving a session is an explicit user action, `norescue` files
are included like any other open file (save inside an encrypted mount if you
want to keep sensitive file names or edits there).

**The clipboard.**  Cut and snarf copy text to the system clipboard, and paste
reads from the system clipboard if another program has changed it since.  Text
imported from the system clipboard converts each CR LF line ending into a plain
newline, as file reads do, while preserving any CR not followed by a newline.
Text replaced by typing over a selection goes only to sam's snarf buffer,
leaving the system clipboard intact.

**Opening things.**  Choosing `open` from the button 2 menu opens the selected
text, or the file name around the cursor if nothing is selected.  Text files
open in Gamgee (`name:12` jumps to line 12, even when line contents immediately
follow a colon with no space, as in `grep -n` or `rg --vimgrep` output), while
anything else, including URLs, opens in the desktop's default application (via
`xdg-open` on Linux/BSD, `open` on macOS, or `cmd /c start` on Windows).  This
replaces Plan 9's plumber.  If something cannot be opened, the command window
reports the error.

**Completing file names.**  In any window, Control-F completes the file name
before the cursor to the longest prefix shared by matching entries in its
directory: if a directory contains `foobar` and `foobaz`, `B fo` becomes
`B fooba`.  When a match uniquely completes a directory name, Gamgee appends `/`
so pressing Control-F again continues into it.  When multiple entries match and
share no further prefix, a transient multi-column popup opens beside the cursor
listing the matching names (with `/` on directories and a count if truncated);
clicking a candidate with button 1 inserts its remaining suffix, while any
keystroke or click outside dismisses the popup and acts normally.  Nothing is
inserted and no popup appears if no entry matches or if the cursor is not at the
end of a name.  Dotfiles (names beginning with `.`) are matched only when the
prefix starts with `.`.  In the command window, the name is parsed using command
file-name rules, and spaces, tabs, and backslashes in the completed text are
escaped with backslashes.  In a file window, relative names are resolved against
that file's directory (as with `open`), and in a shell window against the
shell's current working directory; in both, a name can immediately follow `=` or
`:`.  A leading `~` expands to the home directory.

**Jump history.**  The `j[n]` command moves backward (`j`, `j2`) or forward
(`j-`, `j-2`) through recent file and address jumps—mirroring `u`'s signed-count
syntax—and is bound by default to Alt-Left and Alt-Right.  Switching files (`B`,
`b`, `open`, `gamgee -B`, or clicking another file window), jumping to an
address (`42`, `/pattern/`), and `look`/search all record the previous position
and, in graphical mode, the window's scroll position (coalescing a file switch
immediately followed by a line address, as `open` and `-B` send, into one jump).
Jumping back or forward restores the saved scroll position rather than
re-centering, falling back to centering only if edits, resizing, or zooming
pushed the target out of view.  Saved positions track subsequent edits in their
files, and closing a file removes its entries.

**Shell command variables and output.**  Alongside `$samfile` and `$%`, shell
commands (`!`, `<`, `>`, and `|`) receive `$samline` (1-based line of dot's
start), `$samcol` (1-based code-point column on that line), `$samdot`
(`#p1,#p2`), `$samword` (a single-line UTF-8 selection, or the word around the
cursor when nothing is selected), and `$sammod` (`1` if modified, `0` if clean).
These always describe dot even when `<`, `>`, or `|` addresses another range
(such as `,>`), making it easy to bind keys and chords to external tools such as
ctags, `rg`, or `git`.  In graphical mode, the command window displays up to 200
lines (and 32 KiB) of shell command output before truncating to
`/tmp/sam.<user>.err`, compared with sam's 25-line / ~2 KiB limit.

**Shell windows.**  On Unix, in graphical and text mode, the `W` command opens
an interactive dumb-terminal shell window backed by a Unix PTY (inspired by
acme's `win`), automatically placed below `~~sam~~` and focused immediately.
(`W` is unsupported on Windows.)  Bare `W` launches an interactive shell
(`[win].shell`, falling back to `$SHELL`, then `shell`, then `/bin/sh`);
`W cmd...` runs `cmd...` via `shell -c` with `$samfile`, `$samline`, `$samcol`,
`$samdot`, `$samword`, and `$sammod` set.  Both start in Gamgee's current
working directory (`cd`) and export `TERM=dumb`, `CLICOLOR=0`, `NO_COLOR=1`,
`PAGER=cat`, `GIT_PAGER=cat`, `MANPAGER=cat`, and `GAMGEE_SOCKET`, so programs
produce clean line-oriented output and `gamgee -B` works directly from the
shell.

A shell window's buffer is ordinary editable text—search, `look`, selections,
and sam commands all work on it—with an output point tracking where PTY output
inserts so incoming output does not clobber uncommitted typing at the prompt.
Pressing Return at or after the output point sends the entered lines to the PTY;
pasting never auto-executes newlines until you press Return.  When a program
disables terminal echo (such as `sudo` or `ssh` password prompts), typed
characters go straight to the PTY without appearing in the buffer.  In a live
shell window, `Control-C` sends `SIGINT` when nothing is selected and snarfs
when text is selected, `Control-D` sends `EOF`, and the button 2 menu offers
`send` and `interrupt`.  The window auto-scrolls on output when you are at the
bottom and stays put when scrolled up.  Gamgee tracks each shell's live working
directory for menu 3 (`$ ~/dir` or `!cmd  ~/dir`), button 2 `open`, and
`Control-F` completion.  Exited windows print `[exit]` (or `[exit status N]`)
and remain open for reading or saving with `w path` until closed; closing a live
shell window (`close`, `D`, or quitting) sends `SIGHUP` to its process group
without warning about unwritten changes.  Shell windows are excluded from
`X`/`Y`, `j`/`j-`, `u`, rescue saving, and disk reload, and cap scrollback at
`[win].scrollback` (default `"1MiB"`, `0` for unlimited).  In the default
graphical theme, shell windows have a white background and a soft teal-green
border (customizable under `[colors.shell]`).

**One window for many invocations.**  `gamgee -B file` opens `file` in an
already-running Gamgee instead of starting a new one—preferring the instance
that launched it (via `GAMGEE_SOCKET` in its shell commands' environment), or
otherwise the most recently started instance.  `gamgee -B file:12` also selects
line 12.  `-B` returns immediately.  Adding `-q` (`gamgee -Bq file:12`) runs
the open commands without echoing them into the command window, which is handy
for scripts and key bindings that jump between files.  `gamgee -E file` does
the same, but waits until the file is closed in the editor (with `D`, by closing
its last window, or by quitting Gamgee), making `EDITOR='gamgee -E'` suitable
for programs like git, `crontab -e`, and `sudoedit` that wait for the editor to
finish.  It exits with status 1 if the editor is killed before the file closes.
If no Gamgee is running, or if the target Gamgee is waiting on the shell command
that invoked `-E` (such as `!git commit`), `-E` runs a new editor window itself
and exits when that editor quits.

**Line-editor mode.**  On Unix, when `gamgee -d` is run interactively on a
terminal (and `TERM` is not `dumb`), it provides readline-style line editing
with standard emacs keybindings: arrow keys and Control-B/F to move by grapheme
cluster, Home/End and Control-A/E for line ends, Control-Left/Right and Alt-B/F
for word motion, Backspace/Control-H, Delete/Control-D, Control-W (whitespace
word), Alt-Backspace/Control-Backspace, Alt-D/Control-Delete, Control-U (to
start of line), and Control-K (to end of line) for deletion, Control-Y to yank
killed text, Control-T to transpose characters, Control-V for quoted insert,
Control-L to clear the screen, and Tab to insert a literal tab.  Session-only
in-memory history is navigated with Up/Down, Control-P/N, Alt-</Alt->, and
Control-R/S incremental search (multi-line `a`/`c`/`i` text is editable but
omitted from history).  Control-C cancels the current line without exiting (or
aborts an in-progress multi-line `a`/`c`/`i` or `{ ...  }` command, or a running
command, search, or loop, with `?interrupt`, rolling back uncommitted changes),
Control-D signals end-of-file on an empty line, and bracketed paste is
supported.  The terminal is restored to cooked mode before each command runs and
whenever Gamgee suspends or exits.  In interactive `-d` sessions, `SIGHUP`,
`SIGTERM`, or losing the controlling terminal cancels any running command, saves
unwritten changes under `$XDG_STATE_HOME/gamgee`, and exits with status 1;
periodic live saves run while idle (when interactive line editing is active);
and startup prints a notice if unclaimed rescue saves exist (unless `norescue`
is the default).  Piped and redirected input works unchanged without signal
rescue or periodic saving.  On Windows, `-d` reads directly from standard input
without built-in line editing.

**Stream-editor mode.**  `gamgee -S script [file ...]` edits the named files (or
standard input, if none are given; `-` reads standard input) in memory and writes
the result to standard output, replacing plan9port's `ssam` shell script without
using temporary files.  `-e script` and `-f file` may be repeated and run in the
order given (`-f -` reads commands from standard input when input comes from
files), `-n` suppresses the default output, and any of `-e`, `-f`, or `-n`
implies `-S`.  The entire input starts selected.  A top-level `s` command with
no match is a no-op, while other errors stop execution, print to standard error,
and exit with status 1.  Input CR LF line endings are converted to LF for
editing and restored on output (including for `p`, unless overridden with
`o nocrlf` or `o crlf`); non-UTF-8 and NUL bytes are preserved with a warning on
standard error; and rescue saving is disabled.

**Configuration.**  Fonts, colors, key bindings, mouse chords, mouse settings
(scroll-wheel speed, double-click interval, and focus-follows-mouse), the shell,
shell window settings (`[win]`), and default options can all be configured.  See
[doc/config.example.toml](doc/config.example.toml),
which includes all the available settings with their default values, or see
[config.toml](https://github.com/ixtenu/dotfiles/blob/master/dot_config/gamgee/config.toml)
for the author's personal configuration file.  Configuration warnings and errors
are reported in the command window at startup.  If the default configuration
file contains an error, Gamgee falls back to the built-in defaults while
preserving any valid rescue settings (`norescue`, `rescue_max_size`, and
`rescue` in `[options]`).  If those settings cannot be read—for example, if the
file fails to parse and contains the word `rescue`—Gamgee saves nothing for that
session and leaves earlier saves unopened.  If a file specified via
`-c`/`--config` has an error, Gamgee refuses to start.

Running the `C` command reloads the configuration file and re-reads
`.editorconfig` files for open buffers, applying changes to fonts, colors, key
bindings, mouse settings, the shell, `norescue`, `rescue_max_size`, and default
options immediately while preserving `-o`/`-a` flags and explicit `o` settings.
If the file has an error (or a `-c`/`--config` file is missing), `C` reports the
error and leaves the active configuration unchanged; if the default
configuration file does not exist, `C` resets to built-in defaults.

## Compatibility

See [doc/compat.md](doc/compat.md) for technical notes on the compatibility
between Gamgee and other sams, including a list of every known difference in
behavior.

## Usage

    -t, --tui               text-mode (TUI) interface in the terminal
    -d, --line-editor       line-editor mode
    -l, --load file         load the session saved in file
    -S, --stream            stream-editor mode; edit input and print the result
    -e, --script script     add script to stream-editing commands (implies -S; repeatable)
    -f, --script-file file  read stream-editing commands from file (implies -S; repeatable)
    -n, --no-print          suppress default output in stream-editor mode (implies -S)
    -B, --open              open the files in a running Gamgee
    -E, --wait              like -B, but wait until the files are closed; for $EDITOR
    -q, --quiet             with -B or -E, do not echo the open commands in the command window
    -o, --options options   default options, in the o command's syntax; may be repeated
    -a, --autoindent        equivalent to -o indent
    -c, --config file       read this configuration file instead of the default
    -V, --version           print the version and exit
    -h, --help              print this help message and exit

Options follow GNU `getopt_long` conventions: short options may be combined
(such as `-Bq` or `-Eqta`), options may appear anywhere on the command line, and
`--` ends option parsing.  Gamgee does not support remote editing (sam's `-r`
flag).

## Integrating external tools

Because Gamgee exports `$samfile`, `$samline`, `$samcol`, `$samdot`, `$samword`,
`$sammod`, and `$GAMGEE_SOCKET` to shell commands, external tools can be bound
directly to keys or mouse chords via `{ cmd = "..." }` in `config.toml`:

```toml
[keys]
"A-r" = { cmd = '![ -n "$samword" ] && rg --vimgrep -F -- "$samword"' }
"A-b" = { cmd = '!git log -L "$samline,$samline:$samfile" -n 1' }
"A-m" = { cmd = '!man "$samword" | col -bx' }
```

Any `file:line` or `file:line:col: ...` output printed to the command window can
be jumped to with button 2 `open`, and Alt-Left (`j`) and Alt-Right (`j-`) step
backward and forward through the jump history afterward.

Gamgee can be used with [universal-ctags](https://ctags.io/) (or a similar
indexing tools) by creating a helper script which jumps directly to the result
with `gamgee -Bq` when there is a single candidate, or otherwise prints the
addresses of each candidate so they can be selected with button 2 `open`.  For
example:

```sh
#!/usr/bin/env sh
# gamgee-tag: jump to a universal-ctags definition with a tags file built via
# `ctags -R --excmd=number`.
[ -n "$samword" ] || exit 0
dir=$PWD
while [ ! -f "$dir/tags" ] && [ "$dir" != "/" ]; do
    dir=$(dirname "$dir")
done
[ -f "$dir/tags" ] || { echo "?tag: no tags file found" 1>&2; exit 1; }
hits=$(readtags -t "$dir/tags" "$samword" | awk -F'\t' -v d="$dir" '{sub(/;".*/, "", $3); print d "/" $2 ":" $3}')
case "$hits" in
"")
    echo "?tag: not found: $samword" 1>&2
    ;;
*"
"*)
    printf '%s\n' "$hits"
    ;;
*)
    gamgee -Bq "$hits"
    ;;
esac
```

(To simplify the example, the above script requires a tags file built with
`--excmd=number`; for a version which works with the default `--excmd=pattern`,
see
[gamgee-tag](https://github.com/ixtenu/dotfiles/blob/master/dot_local/bin/executable_gamgee-tag).)

Then bind that helper script to a key or mouse choord:

```toml
[keys]
"A-." = { cmd = '!gamgee-jump' }

[[chord]]
modifiers = "C"
from = "1"
to = ""
command = { cmd = "!gamgee-tag" }
```

For tools that analyze unsaved buffer contents (such as an external LSP CLI or
linter), pipe the whole buffer with `,>` while reading cursor coordinates from
the environment—`$samline`, `$samcol`, `$samdot`, and `$samword` still describe
dot even when `,>` sends the whole file on standard input:

```toml
[keys]
"A-k" = { cmd = ',> my-lsp-cli hover "$samfile" "$samline" "$samcol"' }
```

For a complete tutorial on using [acme-lsp](https://github.com/9fans/acme-lsp)
with Gamgee (with Go/`gopls` and C/`clangd` examples), see
[doc/acme-lsp.md](doc/acme-lsp.md).

## Testing

    go test ./...               # in nix-shell
    go test -tags nogui ./...   # anywhere; skips GUI drawing and window tests

- `internal/core/testdata` holds test cases for the command language, most of
  them recorded from plan9port's C sam.  `doc/compat.md` explains how to run
  them against another sam binary.
- `internal/term/testdata/scenario` holds mouse and keyboard input scripts
  paired with their expected screens rendered as character grids.  They run the
  terminal against the real host.  `go test ./internal/term -update-scenarios`
  rewrites the expected screens; inspect the diff before keeping it.
- `TestRandomInput` in `internal/term` sends randomized mouse and keyboard input
  to the terminal and host, failing if either crashes or they fall out of sync.
  The `-random-seeds` and `-random-events` flags increase coverage; 1500 seeds
  and 2000 events take a few seconds.
- `go test ./internal/gui -png DIR` saves the rendered PNG images checked by the
  drawing test.
- `internal/tui` unit tests exercise painting, input resolution, mouse/keyboard
  editing, `-B` remote opens, configuration reload, and OSC 52 clipboard
  fallback against a virtual terminal, and `TestTUIPTY...` in `cmd/gamgee` runs
  the full text-mode program in a pseudo-terminal.
- The `TestWindow...` tests in `cmd/gamgee` run the full graphical program under
  a headless Wayland compositor (weston) and an Xwayland server, both provided
  by `nix-shell`.  They send commands over the `-B` socket, deliver signals,
  click the close button and drive the mouse on X11, and verify what Gamgee
  writes and saves.  Passing `-short`, or running in an environment without
  weston, skips these tests.

## Layout

    cmd/gamgee        the gamgee executable
    internal/core     the host: command language, files, undo (from plan9port)
    internal/term     the terminal: windows, menus, typing; no drawing
    internal/frame    lays out the text of one window
    internal/frontend shared host/terminal bridge, remote server, and opener queue
    internal/gui      the graphical front end: Gio events in, painting out
    internal/tui      the text-mode front end: tcell events in, cell painting out
    internal/cells    draws the terminal's display in characters (TUI and tests)
    internal/link     joins host and terminal in one process
    internal/proto    the messages they exchange
    internal/keys     commands, key bindings, and chords
    internal/lineedit interactive line editor for -d mode
    internal/pty      pure-Go Unix PTY, live CWD lookup, and output sanitizer
    internal/config   the configuration file
    internal/remote   the socket behind -B and -E
    internal/opener   what "open" does with a piece of text

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for how to report bugs or request
features (pull requests are currently disabled).

## Credits

Rob Pike is the original author of sam.  Gamgee's host and terminal are derived
from the Go ports of `sam` and `samterm` on the `goport` branch of
[plan9port][p9p] (commit `857ab70e87`).  The `P` command, fuzzy matching in `b`,
and the key commands and chords follow [deadpixi/sam][dpsam].  Gamgee's GUI uses
[Gio](https://gioui.org/) and its text-mode interface uses
[tcell](https://github.com/gdamore/tcell).  None of the aforementioned have any
association with this project and are not responsible for any failings it might
have.

## Screenshots

Default colors and font (Go Mono):

![Gamgee with default colors and Go Mono](doc/img/gamgee-default.png)

Customized dark colors and a custom font (Cascadia Mono):

![Gamgee with dark colors and Cascadia Mono](doc/img/gamgee-dark.png)

Text mode, as shown by the [Alacritty](https://alacritty.org/) terminal
emulator, using Alacritty's configured colors (defaults) and font (Hack):

![Gamgee in text mode](doc/img/gamgee-tui.png)
