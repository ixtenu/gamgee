# Compatibility with other sams

Gamgee's command language is meant to behave like plan9port's sam. This file
records where it has been checked and where it differs.

## How it is checked

`internal/core/testdata/d` (123 cases, line-editor mode) and
`internal/core/testdata/r` (84 cases, terminal protocol) were recorded from
plan9port's C sam by the authors of its Go port. Every case runs in-process
under `go test ./...`. Cases for Gamgee's own features are in
`internal/core/testdata/g` and are not run against other sams.

Any case can also be run against another sam binary and held to the same
expected output:

    go test ./internal/core -run TestStream -oracle "$(9 sh -c 'command -v sam')"
    go test ./internal/core -run TestStream -oracle ~/.local/bin/sam

Pass the path of the binary. `-oracle '9 sam'` does not work: the harness sets
`PLAN9=/plan9` so that crash-save scripts have stable contents, and the `9`
wrapper then looks for sam in `/plan9/bin`.

## plan9port sam (nixpkgs plan9port 0-unstable-2025-11-10)

Line-editor mode: all 123 cases agree.

Terminal protocol (`-run TestProto2`): 81 of 84 agree. The other three differ
only because the corpus was recorded from a lightly patched C sam:

| Case | Stock plan9port | Corpus |
|---|---|---|
| `panicrescue`, `setsnarfbig` | `sam: panic: inmesg: Success` | `sam: panic: inmesg` |
| `shelltrunc` | error file named after the login name | error file named after `$USER` |

## japanoise's sam (fork of deadpixi's)

Line-editor mode: 99 of 123 cases agree. Standard output is identical in every
case; all 24 differences are in what is printed to standard error. The fork's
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
- Files changed on disk by a shell command are reloaded if they have no
  unsaved edits. One imported case, `datechange`, asserts the classic
  behaviour (a touched file makes `w` warn) and so runs with `-o noreload`.
  The other 206 pass with reload on.
- The write-time check ("write might change good version") compares
  modification times exactly rather than to the second, so it also catches a
  change made within a second of the last read.
- Remote mode (`-r`, `-s`, `-t`) is gone.

## Other differences from plan9port's C sam

- Shell commands (`!`, `<`, `>`, `|`) started in line-editor mode do not inherit
  sam's standard input; they read from `/dev/null`. The C sam reads its input
  one byte at a time so that a command such as `!cat` can consume the lines that
  follow it. This is inherited from the Go port and is not covered by the corpus.
- Text is held in memory rather than in a temporary file.
