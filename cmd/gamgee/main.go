// Gamgee is a variant of the sam text editor.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime/debug"

	"github.com/ixtenu/gamgee/internal/config"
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
	flags := flag.NewFlagSet("gamgee", flag.ContinueOnError)
	flags.SetOutput(stderr)
	cfg.RegisterFlags(flags)
	configPath := flags.String("config", "", "read the configuration from `file` instead of the default location")
	proto := flags.Bool("R", false, "speak the terminal protocol on standard input and output")
	version := flags.Bool("version", false, "print the version and exit")
	flags.Usage = func() {
		fmt.Fprintf(stderr, "usage: gamgee [options] [file ...]\n")
		flags.VisitAll(func(f *flag.Flag) {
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
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	cfg.Files = flags.Args()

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
	if err := loadConfig(*configPath, &cfg, stderr); err != nil {
		fmt.Fprintf(stderr, "gamgee: %v\n", err)
		return 2
	}

	if status := core.Run(cfg, stdin, stdout, stderr); status != "0" && status != "" {
		return 1
	}
	return 0
}

// loadConfig applies the configuration file to cfg. With no path it reads
// the default file, which need not exist; a default file that cannot be
// used is reported on stderr but does not stop the editor from starting.
func loadConfig(path string, cfg *core.Config, stderr io.Writer) error {
	explicit := path != ""
	if !explicit {
		var err error
		if path, err = config.Path(); err != nil {
			return nil // no home directory, so no configuration
		}
	}
	file, warnings, err := config.Load(path)
	if err != nil {
		if explicit {
			return err
		}
		if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, "gamgee: %v\n", err)
		}
		return nil
	}
	for _, w := range warnings {
		fmt.Fprintf(stderr, "gamgee: %s\n", w)
	}
	cfg.Options = file.Options
	cfg.Shell = file.Shell
	return nil
}

func buildVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
