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

## Testing

    go test ./...

See [doc/compat.md](doc/compat.md) for how behaviour is compared with other
implementations of sam and where they differ.

## Origin

The core is derived from the Go port of sam on the `goport` branch of
[plan9port](https://github.com/9fans/plan9port). See [LICENSE](LICENSE).
