# Gamgee

Gamgee is a variant of the [sam](https://en.wikipedia.org/wiki/Sam_(text_editor))
text editor, written in Go as a single executable with no dependency on
Plan 9 from User Space.

The name is provisional.

## Status

Only line-editor mode exists so far: `gamgee -d` edits with sam's command
language, as `sam -d` does. The graphical interface is not built yet.

## Building and running

    go build ./cmd/gamgee
    ./gamgee -d [file ...]

Go 1.26 or later is required. `shell.nix` provides it, along with plan9port's
sam for cross-checking.

## What differs from sam

The command language is plan9port sam's, with these additions.

**Options.** Each file has editing options:

| Option | Meaning | Default |
|---|---|---|
| `tab=N` | width of a tab stop, in columns | 8 |
| `expand` / `noexpand` | typing a tab inserts spaces | `noexpand` |
| `indent` / `noindent` | new lines keep the previous line's indentation | `noindent` |
| `reload` / `noreload` | reload the file when it changes on disk | `reload` |

The `o` command prints the current file's options, or sets the ones it is
given:

    o                           print this file's options
    o tab=4 expand              4-column soft tabs in this file
    X/\.go$/ o tab=8 noexpand   hard tabs in every Go file

A file's options are, from weakest to strongest: the built-in defaults, the
`[options]` table of the configuration file, the `-o` and `-a` flags, the
`.editorconfig` files that apply to the file (`indent_style`, `indent_size`,
`tab_width`), and what `o` has set. `tab`, `expand` and `indent` have no
visible effect until the graphical interface exists.

**Reloading.** After a shell command (`!`, `<`, `>`, `|`), any file that has
changed on disk and has no unsaved edits is reloaded, with a notice. The
reload is one undo step. A file with unsaved edits is never reloaded; the
change is reported once, and `w` still warns before overwriting it.

**Configuration.** See [doc/config.example.toml](doc/config.example.toml).

**Flags.**

    -d            line-editor mode
    -o options    default options, in the o command's syntax; may be repeated
    -a            the same as -o indent
    -config file  read this configuration file instead of the default
    -version      print the version

Remote editing (`-r`) is gone.

## Testing

    go test ./...

See [doc/compat.md](doc/compat.md) for how behaviour is compared with other
implementations of sam and where they differ.

## Origin

The core is derived from the Go port of sam on the `goport` branch of
[plan9port](https://github.com/9fans/plan9port). See [LICENSE](LICENSE).
