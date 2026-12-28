# Known limitations

Limitations and deliberate scope boundaries in Gamgee that are not planned to be
changed—for example, limits imposed by [Gio](https://gioui.org/) or trade-offs
made to keep the editor simple.  [doc/compat.md](compat.md) lists intentional
differences from sam, and [TODO.md](../TODO.md) lists planned work.

## Limitations imposed by Gio

- **Direct dead keys and the Compose key (without a Wayland IME) do not work,
  and X11 IMEs work only with IBus (`XMODIFIERS=@im=ibus`).** Gio's
  `xkb_unix.go` feeds `xkb_compose_state_feed` on key release as well as key
  press—canceling or discarding compose sequences—and drops `Multi_key` and
  `dead_*` keysyms; on X11, Gio speaks only IBus over D-Bus, not XIM or fcitx5.
  On Wayland with an IME such as fcitx5 active, the IME handles Compose and dead
  keys over `text-input-v3` instead.  Fixing the remaining paths would require
  forking or patching Gio, which is out of scope.
- **Insert, F13 and above, the Super/Command key, and non-ASCII keys cannot be
  bound** in `config.toml` because Gio does not report them usefully, and
  patching Gio is out of scope.
- **The X11/Wayland primary selection** (select to copy, middle-click to paste
  between applications) is not supported; only the system clipboard is
  synchronized.  Gio exposes only the clipboard, middle-click (button 2) already
  opens sam's editing menu, and shelling out to external tools such as
  `wl-paste` or `xclip` for partial support is not worth the fragility.
- **Drag-and-drop file opening is not supported on Wayland.** Gio has no
  built-in OS drag-and-drop API, so Gamgee hooks each platform's native window
  handle instead: `WM_DROPFILES` on Windows, `NSDraggingDestination` on macOS,
  and `XdndProxy` on X11.  On Wayland, Gio creates its own `wl_data_device`
  without exposing it, actively destroys incoming non-clipboard `wl_data_offer`s
  on `enter`, and calls `wl_display_disconnect` during window close before
  delivering the invalid `WaylandViewEvent`; binding a second `wl_data_device`
  on the shared display is also unsupported by compositors that route
  drag-and-drop only to a client's first data device (such as Weston and KWin
  prior to Plasma 6.7.5).  Supporting Wayland drag-and-drop reliably would
  require patching Gio, which is out of scope.  Under Xwayland, Wayland-to-X11
  `XdndProxy` forwarding depends on the Wayland compositor.
- **On Wayland, the mouse cursor ignores desktop settings unless `XCURSOR_THEME`
  and `XCURSOR_SIZE` are set.** Gio does not implement the Wayland
  `cursor-shape-v1` protocol; instead, it loads cursor bitmaps through
  `libwayland-cursor` using `XCURSOR_THEME` (defaulting to the `default` theme)
  and `XCURSOR_SIZE` (defaulting to 32).  On Wayland desktops that rely on
  `cursor-shape-v1` rather than exporting those variables—such as KDE Plasma 6,
  whose default cursor size is 24—the cursor can revert to the fallback theme or
  change size when entering Gamgee's client area.  Set `XCURSOR_THEME` and
  `XCURSOR_SIZE` in the environment (for example, in `~/.config/environment.d/`)
  to match the desktop; supporting `cursor-shape-v1` would require patching Gio,
  which is out of scope.
- **On Wayland, pasting once when the clipboard is empty, holds non-text data,
  or offers only `text/plain;charset=utf-8` breaks further clipboard pastes for
  the rest of the session.**  Gio's `ReadClipboard()` allocates an internal
  cancellation channel before checking whether the clipboard has a supported
  text offer, and returns without clearing it when none is found, blocking all
  subsequent reads (so pastes time out after 500 ms and fall back to Gamgee's
  internal snarf buffer until restart).  Gio's Wayland MIME list also spells the
  UTF-8 MIME type `text/plain;charset=utf8` without the hyphen, so Wayland
  applications that offer only `text/plain;charset=utf-8` trigger the same bug.
  Fixing this requires patching Gio, which is out of scope.
- **On Windows, multi-clause CJK IME composition can prematurely commit and
  duplicate preedit text.**  When handling `WM_IME_COMPOSITION` with
  `GCS_COMPSTR` and `GCS_DELTASTART`, Gio shifts the start of its composing
  region forward by `GCS_DELTASTART`, leaving the earlier prefix outside the
  composing region so subsequent composition updates re-insert it.  Fixing this
  requires patching Gio, which is out of scope.
- **On macOS, Command-Q exits immediately rather than warning about unwritten
  changes.** Gio binds Command-Q directly to `[NSApp terminate:]` without a
  confirmation delegate; Gamgee catches the termination notification and writes
  a rescue save before exiting, just as on `SIGTERM`, while the window's close
  button warns on the first click as usual.  Adding a confirmation prompt to
  Command-Q would require patching Gio's application delegate, which is out of
  scope.

## Limitations accepted for simplicity

- **Text is shaped and drawn one grapheme cluster at a time**, and lines are
  laid out left to right.  Combining marks and multi-codepoint emoji compose
  within each cluster, and disabling cross-cluster ligatures is intentional, but
  cursive joining in Arabic and Indic scripts and right-to-left (bidirectional)
  layout are not supported.  Adding them would require replacing the editor's
  per-cluster, left-to-right frame layout, hit-testing, and selection model with
  whole-line shaping and bidirectional layout—a large redesign that is out of
  scope.
- **Each open file is held in memory as a single slice of runes** (4 bytes per
  character), so Gamgee is not suited to multi-gigabyte files, and editing near
  the start of a very large file copies much of the slice on every edit.  A flat
  slice keeps the host simple and is fast enough for typical files on modern
  hardware, so a more complex buffer representation is not planned unless real
  use proves it necessary.
- **Standalone CR line endings** (from classic Mac OS) are not recognized: the
  entire file is read as a single line containing literal CR characters.  CR LF
  and LF endings are handled normally.  Supporting bare CR endings would require
  replacing the boolean `crlf`/`nocrlf` option with a three-way setting, which
  is not worth exposing to users for an obsolete format that external tools (or
  `,| tr '\r' '\n'`) can easily convert.
- **Buffered typing not yet sent to the host is excluded from periodic and
  abrupt rescue saves.** The terminal flushes typed text at every newline, after
  100 characters, and before any other protocol message (including clicking the
  window's close button), so at most part of a single line can be omitted when a
  periodic `running` save runs or when a signal or lost display triggers a
  shutdown save.  Flushing on every keystroke or on an idle timer would split
  sam's typing undo steps and break local backspace editing, and coordinating a
  flush from the signal handler would complicate shutdown for too little gain.
- **Scrolling up through unloaded text counts logical file lines rather than
  wrapped display rows**, so wrapped lines scroll farther there than in
  already-loaded text.  (Scrollbar button 1 always counts logical lines too.)
  Because only the terminal knows line wrapping, fixing this would require an
  asynchronous backward-fetching loop in the terminal to load text above the
  window before choosing its new origin—too much state-machine complexity for a
  minor scroll-distance difference that occurs only on the first upward scroll
  through unloaded wrapped text.
- **Bindings that insert literal characters cannot be configured in
  `config.toml`.** `Return`, `Control-J`, and `Control-Tab` are built in, and
  adding syntax for arbitrary literal characters is not worth the extra
  configuration complexity.
- **Shell windows (`W`) are dumb terminals, not VT100/xterm emulators.**
  Full-screen curses/TUI programs (such as `vim`, `less`, or `top`) are not
  supported; Gamgee sets `TERM=dumb`, `CLICOLOR=0`, `NO_COLOR=1`, and
  `PAGER=cat`, strips ANSI/OSC escape sequences, and supports line-oriented
  interactive tools.

## Text-mode (`-t`) limitations

- **Text mode requires a modern UTF-8, xterm-compatible terminal emulator.**
  `tcell/v3` sends VT/xterm escape sequences directly rather than consulting
  terminfo, and treats an unset locale as UTF-8.  Legacy 8-bit consoles (such as
  DragonFly BSD's `cons25`) or `xterm` started without UTF-8 mode (for example,
  plain `xterm` with `LANG`/`LC_CTYPE` unset) display garbled output; use a
  UTF-8 terminal emulator (such as `uxterm`, `xterm -u8`, or a `*.UTF-8`
  locale).
- **Keyboard chords and modifier keys depend on the hosting terminal emulator.**
  Without a modern keyboard protocol (such as the Kitty keyboard protocol or
  xterm `modifyOtherKeys`), legacy terminal encoding cannot distinguish certain
  chords—for example, `Control-Tab` from `Tab`, `Control-I` from `Tab`,
  `Control-M` from `Return`, `Control-H` from `Backspace`, or `Control-Shift-Z`
  from `Control-Z`—and `Alt`-modified keys may arrive only as Escape prefixes
  depending on terminal settings.
- **Mouse clicks and button chording depend on the hosting terminal emulator.**
  Many terminal emulators intercept `Shift+Click` for native text selection
  instead of reporting it to the application (so `Shift+Right-Click` may not act
  as button 2; press `F2` for the editing menu instead), and mouse button
  chording (`1-2`, `1-3`) works only when the terminal reports separate press
  and release events (SGR 1006 mouse mode) without swallowing multi-button
  combinations.
- **System clipboard synchronization requires OSC 52.** If the terminal disables
  OSC 52 reads (common by default for security) or does not support OSC 52,
  paste times out after 250 ms and falls back to Gamgee's internal snarf buffer.
- **Drag-and-drop file opening is not supported directly.** Terminal emulators
  convert OS file drops into bracketed-pasted path text that Gamgee cannot
  reliably distinguish from normal pastes.
- **Font and color settings do not apply.** Font sizing (`zoomin`, `zoomout`,
  `zoomreset`) and `[font]`/`[colors]` settings are not supported in text mode.

## Platform limitations

- **On Wayland, the window has an icon only when the desktop entry is
  installed.** The compositor looks up the icon via the desktop entry matching
  the window's `app_id` (on X11, Gamgee sets `_NET_WM_ICON` directly; on macOS
  it sets the Dock icon directly; and on Windows it sets `WM_SETICON` directly).
  Because Gamgee is normally installed, implementing the staging
  `xdg-toplevel-icon-v1` protocol directly—which would need generated Wayland
  bindings, a separate event queue, and shared-memory buffers, and is not
  supported by all compositors—is not worth the complexity just for uninstalled
  runs.
- **On Windows, Unix-terminal features are not supported.** Interactive shell
  windows (`W`, which require a Unix PTY rather than ConPTY), built-in raw-mode
  line editing in `-d` (which reads directly from the console or stdin on
  Windows), and TUI `suspend` (`SIGTSTP`) are Unix-only.
- **On Windows, graphical mode uses unhinted pure-Go glyph rasterization.** To
  keep Windows builds 100% pure Go (`CGO_ENABLED=0`, with no C compiler or
  FreeType dependency), graphical mode rasterizes glyph outlines with
  `golang.org/x/image/vector` rather than FreeType, so text at small sizes lacks
  FreeType hinting and can look slightly softer than on Unix.
- **On Windows, console and GUI entry points require separate executables.**
  Because Windows executables declare a single subsystem, `gamgee.exe` (console
  subsystem) supports `-d`, `-S`, `-t`, `-B`, `-E`, and the GUI, whereas
  `gamgeew.exe` (`-ldflags="-H=windowsgui"`) avoids flashing a console window
  when launched from Explorer or a shortcut.
- **On Windows, the legacy console host (`conhost.exe`) limits text mode
  (`-t`).** Windows Terminal is recommended over `conhost.exe` for full mouse,
  Unicode, and clipboard support.
