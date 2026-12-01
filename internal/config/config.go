// Package config reads Gamgee's configuration file.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/BurntSushi/toml"

	"github.com/ixtenu/gamgee/internal/core"
)

// A Config is the contents of a configuration file.
type Config struct {
	// Shell is the program that runs shell commands, as an absolute path.
	// It is empty if the file does not set one.
	Shell string `toml:"shell"`

	// Options are the default editing options for every file.
	Options core.OptionSet `toml:"options"`
}

// Path returns the default location of the configuration file:
// gamgee/config.toml under the user's configuration directory, which is
// $XDG_CONFIG_HOME or ~/.config on Unix.
func Path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "gamgee", "config.toml"), nil
}

// Load reads the configuration file at path.
//
// Keys the file sets that Gamgee does not know are not an error, since a
// file may be shared with a newer version; they are returned as warnings.
// A missing file is an error that satisfies errors.Is(err, fs.ErrNotExist).
func Load(path string) (cfg *Config, warnings []string, err error) {
	cfg = new(Config)
	md, err := toml.DecodeFile(path, cfg)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, err
		}
		var perr toml.ParseError
		if errors.As(err, &perr) {
			return nil, nil, fmt.Errorf("%s:%d: %s", path, perr.Position.Line, perr.Message)
		}
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, key := range md.Undecoded() {
		warnings = append(warnings, fmt.Sprintf("%s: unknown key %q", path, key.String()))
	}
	if err := cfg.Options.Validate(); err != nil {
		return nil, nil, fmt.Errorf("%s: options: %w", path, err)
	}
	if md.IsDefined("shell") {
		shell, err := exec.LookPath(cfg.Shell)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: shell: %w", path, err)
		}
		if cfg.Shell, err = filepath.Abs(shell); err != nil {
			return nil, nil, fmt.Errorf("%s: shell: %w", path, err)
		}
	}
	return cfg, warnings, nil
}
