// Gamgee is a variant of the sam text editor.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/ixtenu/gamgee/internal/core"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// hidden lists flags that exist for testing and debugging and are left out
// of the usage message.
var hidden = map[string]bool{"R": true}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var cfg core.Config
	fs := flag.NewFlagSet("gamgee", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfg.RegisterFlags(fs)
	proto := fs.Bool("R", false, "speak the terminal protocol on standard input and output")
	version := fs.Bool("version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: gamgee [options] [file ...]\n")
		fs.VisitAll(func(f *flag.Flag) {
			if hidden[f.Name] {
				return
			}
			name, usage := flag.UnquoteUsage(f)
			if name != "" {
				name = " " + name
			}
			fmt.Fprintf(stderr, "  -%s%s\n    \t%s\n", f.Name, name, usage)
		})
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	cfg.Files = fs.Args()

	if *version {
		fmt.Fprintf(stdout, "gamgee %s\n", buildVersion())
		return 0
	}
	if cfg.Line && *proto {
		fmt.Fprintf(stderr, "gamgee: -d and -R are mutually exclusive\n")
		return 2
	}
	if !cfg.Line && !*proto {
		fmt.Fprintf(stderr, "gamgee: the graphical interface is not built yet; use -d for line-editor mode\n")
		return 2
	}

	if status := core.Run(cfg, stdin, stdout, stderr); status != "0" && status != "" {
		return 1
	}
	return 0
}

func buildVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
