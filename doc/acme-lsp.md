# Using `acme-lsp` with Gamgee

[acme-lsp](https://github.com/9fans/acme-lsp) is a Language Server Protocol
(LSP) proxy written for the acme text editor.  It consists of two programs:
`acme-lsp`, a long-running daemon that manages language servers such as `gopls`
and `clangd`, and `L`, a command-line client that queries the daemon for
definitions, references, hover documentation, formatting, and renames.

Although `acme-lsp` targets acme, both `acme-lsp` and `L` include a `-headless`
mode that runs without acme or Plan 9 from User Space.  In headless mode, `L`
takes the file path and cursor position from the `$acmeaddr` environment
variable using `#q0,#q1` Unicode code-point offsets—the same format Gamgee
exports in `$samdot`.  When `L` formats or renames files on disk, Gamgee's
automatic reload updates every affected open buffer as a single undoable step.

This tutorial walks through installing and configuring `acme-lsp`, writing a
small shell wrapper that adapts `L` to Gamgee, binding keys in `config.toml`,
and using the setup on Go (`gopls`, using Gamgee itself) and C (`clangd`, using
[vis](https://github.com/martanne/vis)).

## Prerequisites

Install `acme-lsp` and `L` (requires Go):

```sh
go install 9fans.net/acme-lsp/cmd/acme-lsp@latest
go install 9fans.net/acme-lsp/cmd/L@latest
```

Make sure Go's binary directory (`$(go env GOPATH)/bin`, usually `~/go/bin`) is
on your `PATH`.

Install the language servers you want to use:

- **Go:** `gopls` (`go install golang.org/x/tools/gopls@latest`, or via your
  system package manager; Gamgee's `shell.nix` also provides it).
- **C / C++:** `clangd` (usually packaged as `clangd` or `clang-tools`) and a
  tool that generates a `compile_commands.json` compilation database, such as
  [Bear](https://github.com/rizsotto/Bear) (`bear`).  CMake and Meson can emit
  `compile_commands.json` directly without `bear`.

Check that the binaries are on your `PATH`:

```sh
command -v acme-lsp L gopls clangd bear
```

## Configuring `acme-lsp`

Both `acme-lsp` and `L` read `$XDG_CONFIG_HOME/acme-lsp/config.toml`
(`~/.config/acme-lsp/config.toml` by default), or the file named by
`$ACME_LSP_CONFIG`.  Running `acme-lsp -showconfig` prints the effective
configuration.

Create `~/.config/acme-lsp/config.toml` with both `gopls` and `clangd`
configured:

```toml
# Socket shared by acme-lsp and L.  Replace 1000 with your UID from `id -u`
# (or point at any private 0700 directory).
ProxyAddress = "/run/user/1000/acme-lsp.rpc"

# Headless mode has no acme /LSP/Diagnostics window to write to.
HideDiagnostics = true

# Optional: project roots to register when acme-lsp starts.  You can also add
# and remove workspaces at runtime with `ws+` and `ws-`.
WorkspaceDirectories = [
	"/home/you/src/gamgee",
	"/home/you/src/vis",
]

[Servers]
	[Servers.gopls]
	Command = ["gopls", "serve"]
	StderrFile = "gopls.stderr.log"

		[Servers.gopls.Options]
		# Keep workspace symbol search (wss) scoped to your module.
		symbolScope = "workspace"

	[Servers.clangd]
	Command = ["clangd", "--background-index"]
	# On Nix/NixOS or with compilers outside /usr/bin, allow clangd to
	# query the compiler driver for system header search paths:
	# Command = ["clangd", "--background-index", "--query-driver=/nix/store/*/bin/*"]
	StderrFile = "clangd.stderr.log"

[[FilenameHandlers]]
Pattern = "([/\\\\]go\\.mod|[/\\\\]go\\.sum|\\.go)$"
ServerKey = "gopls"

[[FilenameHandlers]]
Pattern = "\\.[ch]$"
LanguageID = "c"
ServerKey = "clangd"
```

A few details in this configuration matter when running without acme or
plan9port:

- **`ProxyAddress`:** By default, `acme-lsp` places its Unix socket in Plan 9's
  namespace directory (`/tmp/ns.$USER.$DISPLAY/acme-lsp.rpc`).  If plan9port is
  not running, that directory does not exist and `acme-lsp` exits with
  `bind: no such file or directory`.  Setting `ProxyAddress` in `config.toml`
  ensures both `acme-lsp` and `L` agree on the socket path, even when Gamgee is
  launched from a desktop menu without shell profile variables.  (Alternatively,
  you can leave `ProxyAddress` unset and export `NAMESPACE="$XDG_RUNTIME_DIR"`
  in your session environment, or pass `-proxy.addr` to both programs.)
- **`HideDiagnostics = true`:** Even under `-headless`, `acme-lsp` otherwise
  tries to connect to acme to open `/LSP/Diagnostics` whenever a language server
  publishes diagnostics.
- **One handler per server:** `acme-lsp` starts one server instance per
  `[[FilenameHandlers]]` entry.  Combining `go.mod`, `go.sum`, and `.go` into a
  single pattern avoids starting multiple `gopls` processes when workspace-wide
  commands (`wss`, `ws+`) run, while leaving `LanguageID` empty lets `acme-lsp`
  detect `go`, `go.mod`, and `go.sum` automatically.  For C, setting
  `LanguageID = "c"` ensures `.h` header files are sent as C rather than as the
  unknown language ID `"h"`.  (If you also edit C++, match
  `\\.(c|h|cc|cpp|hh|hpp)$` and omit `LanguageID`.)
- **`StderrFile`:** Relative log paths are created under `~/.cache/acme-lsp/`,
  which is useful when troubleshooting a language server.

Start the proxy daemon in a terminal (or as a background/user service):

```sh
acme-lsp -headless
```

Language servers are started lazily on the first query for a matching file and
stay warm across subsequent `L` calls.

## Bridging `L` and Gamgee

Four small differences separate `L -headless` from Gamgee:

1. **Absolute paths in `$acmeaddr`:** Gamgee exports `$samfile` relative to the
   working directory for files inside it, while `L -headless` turns the path in
   `$acmeaddr` directly into a `file://` URI, which language servers require to
   be absolute.
2. **Location format:** `L` prints locations in acme's range syntax
   (`file.go:145.6,145.10:code`), whereas Gamgee's button 2 `open` and
   `gamgee -B` expect compiler-style `file:line` or `file:line:col`.
3. **Jumping without a plumber:** Without `-p`, `L def` and `L type` try to send
   the target to Plan 9's plumber.  Passing `-p` prints the location instead, so
   a wrapper can jump directly via `gamgee -B -q` when there is a single match
   and list all candidates in the command window otherwise.
4. **Disk edits vs. unsaved buffers:** `L -headless` reads the file on disk and
   writes formatting and rename edits straight to disk.  Checking `$sammod`
   prevents `fmt` and `rn` from colliding with unwritten edits; when the buffer
   is clean, Gamgee detects the change after the shell command finishes and
   reloads the file automatically.

Save the following wrapper script as `~/.local/bin/gamgee-lsp` (or elsewhere on
`PATH`) and make it executable with `chmod +x ~/.local/bin/gamgee-lsp`:

```sh
#!/usr/bin/env sh
# gamgee-lsp: bridge Gamgee shell commands and acme-lsp's L client.
set -eu

if [ "$#" -lt 1 ]; then
    echo "usage: gamgee-lsp <subcommand> [args...]" 1>&2
    exit 2
fi

cmd=$1
shift

# Convert acme-lsp's "file:L1.C1,L2.C2" locations to "file:L1:C1" for Gamgee's
# button 2 "open" and "gamgee -B".
fmt_locs() {
    sed -E 's/:([0-9]+)\.([0-9]+),[0-9]+\.[0-9]+/:\1:\2/'
}

# Workspace-level subcommands do not need a current file.
case "$cmd" in
ws|ws+|ws-|exec)
    exec L -headless "$cmd" "$@"
    ;;
wss)
    out=$(L -headless wss "$@") || exit $?
    [ -n "$out" ] && printf '%s\n' "$out" | fmt_locs
    exit 0
    ;;
esac

# File-level subcommands pass an absolute path and dot in $acmeaddr.
if [ -z "${samfile:-}" ]; then
    echo "?lsp: no current file" 1>&2
    exit 1
fi
case "$samfile" in
/*) file=$samfile ;;
*)  file=${PWD%/}/$samfile ;;
esac
export acmeaddr="$file:${samdot:-#0}"

# Subcommands that rewrite files on disk require a clean buffer so edits do not
# collide with unwritten changes; Gamgee reloads changed clean files afterward.
writes_disk=0
case "$cmd" in
fmt|rn) writes_disk=1 ;;
comp)
    case "${1:-}" in
    -e|-E) writes_disk=1 ;;
    esac
    ;;
esac
if [ "$writes_disk" = 1 ]; then
    if [ "${sammod:-0}" = 1 ]; then
        echo "?lsp: write $samfile before running $cmd" 1>&2
        exit 1
    fi
elif [ "${sammod:-0}" = 1 ]; then
    echo "lsp: $samfile has unwritten changes; querying disk copy" 1>&2
fi

case "$cmd" in
def|type)
    out=$(L -headless "$cmd" -p) || exit $?
    [ -n "$out" ] || exit 0
    if [ "${1:-}" = "-p" ]; then
        printf '%s\n' "$out" | fmt_locs
        exit 0
    fi
    case "$out" in
    *"
"*)
        printf '%s\n' "$out" | fmt_locs
        ;;
    *)
        loc=$(printf '%s\n' "$out" | sed -E 's/:([0-9]+)\.([0-9]+),[0-9]+\.[0-9]+:.*$/:\1:\2/')
        gamgee -B -q "$loc"
        ;;
    esac
    ;;
refs|impls|syms)
    out=$(L -headless "$cmd" "$@") || exit $?
    [ -n "$out" ] && printf '%s\n' "$out" | fmt_locs
    ;;
*)
    exec L -headless "$cmd" "$@"
    ;;
esac
```

## Binding keys in Gamgee

Add bindings to `~/.config/gamgee/config.toml`:

```toml
[keys]
"A-." = { cmd = '!gamgee-lsp def' }    # jump to definition (Alt-Left jumps back)
"A-t" = { cmd = '!gamgee-lsp type' }   # jump to type definition
"A-r" = { cmd = '!gamgee-lsp refs' }   # list references
"A-i" = { cmd = '!gamgee-lsp impls' }  # list implementations
"A-k" = { cmd = '!gamgee-lsp hov' }    # hover documentation
"A-s" = { cmd = '!gamgee-lsp sig' }    # signature help
"A-o" = { cmd = '!gamgee-lsp syms' }   # list symbols in the current file
"A-f" = { cmd = '!gamgee-lsp fmt' }    # organize imports and format
"A-/" = { cmd = '!gamgee-lsp comp' }   # list completions
```

If Gamgee is already running, type `C` in the command window to reload
`config.toml` immediately.  Subcommands that take an argument—such as rename
(`rn`), workspace symbol search (`wss`), and workspace management (`ws`, `ws+`,
`ws-`)—are run from the command window with `!gamgee-lsp ...`.  (`Control-K`
switches focus between the current file window and the command window.)

## Example 1: Go with `gopls`

The line numbers and sample outputs below were recorded against Gamgee commit
`ca57b4657079bd50a4e36007ee2197ebf5c9f936`.  Start `acme-lsp -headless` (making
sure your Gamgee checkout is either listed in `WorkspaceDirectories` or added
afterward with `!gamgee-lsp ws+`), check out that commit so the line numbers
match verbatim (you can return to your branch afterward with `git switch -`),
and open Gamgee in the repository:

```sh
cd ~/src/gamgee
git checkout ca57b4657079bd50a4e36007ee2197ebf5c9f936
gamgee cmd/gamgee/main.go
```

If you did not add `~/src/gamgee` to `WorkspaceDirectories`, run
`!gamgee-lsp ws+` in the command window to register the current directory.

### Definitions, types, hover, and signature help

In `cmd/gamgee/main.go`, jump to line 214 (type `214` in the command window):

```go
file, warnings, err := config.Load(path)
```

- **Go to definition (`A-.`):** Click inside `Load` (or double-click to select
  it) and press `A-.`.  `gamgee-lsp` runs `L -headless def -p`, converts the
  single match (`internal/config/config.go:145:6`), and calls `gamgee -B -q` to
  open `internal/config/config.go` at `func Load`.  Press `Alt-Left` (`j`) to
  jump back to `cmd/gamgee/main.go`, and `Alt-Right` (`j-`) to step forward
  again.
- **Type definition (`A-t`):** Place the cursor on `file` on line 214 and press
  `A-t`.  Gamgee jumps to `type Config struct` in
  `internal/config/config.go:26`.  Press `Alt-Left` to return.
- **Hover (`A-k`):** Place the cursor on `Load` and press `A-k`.  The command
  window prints `config.Load`'s signature and doc comment.
- **Signature help (`A-s`):** Place the cursor on `path` inside
  `config.Load(path)` and press `A-s` to print the parameter list and
  documentation for `Load`.

### References, implementations, and symbols

- **References (`A-r`):** With the cursor on `Load`, press `A-r`.  The command
  window lists every reference across the module in `file:line:col:` format:

  ```
  cmd/gamgee/main.go:214:32:	file, warnings, err := config.Load(path)
  cmd/gamgee/main.go:255:32:	file, warnings, err := config.Load(path)
  internal/config/config.go:145:6:func Load(path string) (cfg *Config, warnings []string, err error) {
  internal/config/config_test.go:28:24:	cfg, warnings, err := Load(write(t, `
  ...
  ```

  Click any path in the command window and choose `open` from the button 2 menu
  to jump straight to that line, then press `Alt-Left` to return.

- **Implementations (`A-i`):** Open `internal/frame/frame.go`
  (`B internal/frame/frame.go`), put the cursor on `Measurer`
  (`type Measurer interface`, line 23), and press `A-i`:

  ```
  internal/cells/cells.go:18:6:type Measurer struct{}
  internal/frame/frame_test.go:14:6:type cell struct{}
  ...
  internal/gui/font.go:96:6:type Font struct {
  ...
  ```

- **File outline (`A-o`) and workspace symbols (`wss`):** Open
  `internal/opener/opener.go` and press `A-o` to list every type, variable, and
  function in the file with `file:line:col` links.  To search across the whole
  workspace, run `!gamgee-lsp wss SplitLine` in the command window:

  ```
  internal/core/multi.go:226:6:func SplitLine(s string) []LineRef {
  internal/core/sam_test.go:299:6:func TestSplitLine(t *testing.T) {
  internal/opener/opener.go:105:6:func splitLinePrefix(s string) []core.LineRef {
  ```

  Button 2 `open` jumps to any entry.

### Formatting and renaming

- **Organize imports and format (`A-f`):** Introduce messy spacing or an unused
  import in a Go file, write the file with `Control-S` (or `w`), and press
  `A-f`.  If you forget to write first, `gamgee-lsp` refuses with
  `?lsp: write ... before running fmt`.  Once clean, `gopls` updates imports and
  formats the file on disk, and Gamgee prints `<file>: reloaded` and refreshes
  the buffer.  Pressing `Control-Z` (or `u`) undoes the entire format in one
  step.
- **Rename (`rn`):** Write any modified open files first (`X/^'/ w` in the
  command window writes every modified file).  In `internal/opener/opener.go`,
  place the cursor on `splitLinePrefix` (line 105) and run:

  ```
  !gamgee-lsp rn splitLineColon
  ```

  `gopls` renames the function, its call site, and its doc comment on disk, and
  Gamgee reloads `internal/opener/opener.go` automatically.  Revert with
  `Control-Z` followed by `Control-S` (or `!git checkout -- .`).

## Example 2: C with `clangd`

Unlike Go modules, C projects do not have a standard build layout, so `clangd`
relies on a `compile_commands.json` compilation database at the project root (or
in a `build/` subdirectory) to learn each file's compiler flags, preprocessor
macros, and include paths.

### Generating `compile_commands.json` for `vis`

The line numbers and sample outputs below were recorded against
[vis](https://github.com/martanne/vis) commit
`362d3ae4a57df9ec67b3f790ee015550967d3fcc`.  Clone `vis` if you have not
already, check out that commit, and wrap a clean `make` build with `bear`:

```sh
git clone https://github.com/martanne/vis.git ~/src/vis
cd ~/src/vis
git checkout 362d3ae4a57df9ec67b3f790ee015550967d3fcc
make distclean
./configure
bear -- make
```

This creates `~/src/vis/compile_commands.json` containing the compiler
invocations for `main.c`, `vis-menu.c`, and `vis-digraph.c`.  (`vis` uses a
unity build where `main.c` `#include`s `vis.c`, which in turn `#include`s
`buffer.c`, `sam.c`, `text.c`, and the other modules; `clangd` infers compile
flags for those included `.c` files from `main.c` automatically.)

> [!NOTE]
> Inside a `nix-shell` or on NixOS—or whenever your build uses a compiler
> outside `/usr/bin`—`compile_commands.json` records a compiler path such as
> `/nix/store/...-gcc-wrapper-.../bin/gcc`.  By default `clangd` refuses to
> execute unknown compiler drivers to discover system headers, which causes
> missing standard-header errors (such as `<wctype.h>` not found) and incomplete
> indexing.  Pass `--query-driver=/nix/store/*/bin/*` (or a glob matching your
> toolchain) in `[Servers.clangd]`'s `Command` in
> `~/.config/acme-lsp/config.toml` and restart `acme-lsp -headless`.

`clangd --background-index` caches its project index in `.cache/clangd/` inside
the repository root; you may want to add `.cache/` to your global Git ignore
file.

### Navigating and refactoring `vis`

Open `vis` in Gamgee (with `acme-lsp -headless` running):

```sh
cd ~/src/vis
gamgee main.c
```

`clangd` locates `compile_commands.json` by walking upward from each opened
file, so queries work as soon as you open a file in `~/src/vis`.  On the very
first query, `clangd` starts indexing `main.c` in the background; cross-file
references and renames become complete a couple of seconds later.

- **Definition, type definition, hover, and references:** Jump to line 1414 of
  `main.c`:

  ```c
  if (!vis_window_new_fd(vis, STDOUT_FILENO))
  ```

  - Put the cursor on `vis_window_new_fd` and press `A-.`: Gamgee jumps to its
    definition at `vis.c:466`.  Press `Alt-Left` to jump back.
  - Put the cursor on `vis` and press `A-t`: Gamgee jumps to
    `typedef struct Vis Vis;` at `vis.h:12`.
  - Put the cursor on `vis_window_new_fd` and press `A-k` for hover
    documentation, or put the cursor on `vis` inside the call and press `A-s`
    for signature help.
  - Press `A-r` on `vis_window_new_fd` to list its declaration, definition, and
    call site:

    ```
    main.c:1414:10:				if (!vis_window_new_fd(vis, STDOUT_FILENO))
    vis.c:466:6:bool vis_window_new_fd(Vis *vis, int fd) {
    vis.h:214:17:VIS_EXPORT bool vis_window_new_fd(Vis *vis, int fd);
    ```

- **Included unity-build files:** Open `sam.c` (`B sam.c`), go to `text_insert`
  on line 1119, and press `A-.`.  `clangd` jumps directly to `text.c:429`.

- **File outline and workspace symbols:** Open `buffer.c` and press `A-o` to
  list all buffer functions (`buffer_reserve`, `buffer_grow`, `buffer_put`, and
  so on).  Run `!gamgee-lsp wss buffer_grow` in the command window to locate
  `buffer_grow` across the workspace:

  ```
  buffer.c:25:1:buffer_grow(Buffer *b, s64 length)
  ```

- **Cross-file rename with automatic reload:** Open all three files that
  reference `buffer_grow`:

  ```
  B buffer.c buffer.h vis-registers.c
  ```

  Ensure every open file is clean (`X/^'/ w`), switch to `buffer.c`
  (`b buffer.c`), place the cursor on `buffer_grow` (line 25), and run:

  ```
  !gamgee-lsp rn buffer_ensure
  ```

  `clangd` updates the definition in `buffer.c`, the declaration in `buffer.h`,
  and the caller in `vis-registers.c`.  As soon as the command finishes, Gamgee
  reloads every open buffer that changed:

  ```
  buffer.c: reloaded
  buffer.h: reloaded
  vis-registers.c: reloaded
  ```

  Each reloaded buffer can be undone with `u` / `Control-Z`, or you can discard
  the test change on disk with `!git checkout -- .` (which Gamgee also reloads
  automatically).

- **Formatting (`A-f`):** `clangd` formats files using `.clang-format` if one
  exists in the project, or LLVM's default style otherwise (for example, `vis`
  has no `.clang-format`, so `A-f` reformats it to two-space indentation—press
  `Control-Z` to undo if you try it).  When running `A-f` against `clangd`, `L`
  also logs a harmless notice (`code action source.organizeImports is not
  compatible...`) because `L fmt` always checks whether the server supports
  organizing imports before formatting.

## Notes and limitations

- **Write before querying or refactoring:** Because `L -headless` opens the file
  on disk rather than reading Gamgee's buffer, edits made above dot shift
  character offsets until the file is written (`Control-S` or `w`).
  `gamgee-lsp` warns when querying a modified buffer and refuses `fmt` and `rn`
  until it is clean.  Before a cross-file `rn`, write every modified file
  (`X/^'/ w`); if another open buffer has unwritten edits when `rn` modifies its
  file on disk, Gamgee leaves that buffer alone and prints a warning instead of
  reloading it.
- **Read-only files:** `L -headless` opens the queried file read-write
  (`O_RDWR`) even for read-only subcommands.  Jumping *into* a read-only file
  (such as the Go standard library, Go module cache, `/usr/include`, or
  `/nix/store`) with `def` or `type` works normally—and `Alt-Left` jumps right
  back—but invoking `gamgee-lsp` *from inside* a read-only file fails with
  `permission denied`.
- **Diagnostics:** Headless mode does not display push diagnostics from language
  servers.  Run compilers, tests, or linters in Gamgee as usual
  (`!go vet ./...`, `!go test ./...`, `!make`); Gamgee's button 2 `open` jumps
  directly to their `file:line:col:` messages in the command window.
- **Completions and acme-only subcommands:** `A-/` (`!gamgee-lsp comp`) prints
  completion candidates in the command window (after the file is written).
  Acme-specific features—`L assist` and `L comp -E`—require acme windows and do
  not work in headless mode; `L comp -e` also fails with language servers such
  as recent `gopls` that return `InsertReplaceEdit`.
- **Multiple workspaces:** `L wss` queries every configured language server, so
  results from both Go and C projects may appear together when both are active.
  Use `!gamgee-lsp ws`, `!gamgee-lsp ws+ [dir ...]`, and
  `!gamgee-lsp ws- [dir ...]` to inspect or adjust the active workspace folders
  without restarting `acme-lsp`.
- **Debugging server issues:** Run `acme-lsp -headless -v` to see RPC and server
  lifecycle messages, and check `~/.cache/acme-lsp/gopls.stderr.log` or
  `~/.cache/acme-lsp/clangd.stderr.log` if a server fails to index a project.
