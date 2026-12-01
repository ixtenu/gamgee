package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(text), 0666); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad(t *testing.T) {
	cfg, warnings, err := Load(write(t, `
shell = "/bin/sh"

[options]
tab = 4
expand = true
reload = false
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %q, want none", warnings)
	}
	if cfg.Shell != "/bin/sh" {
		t.Errorf("Shell = %q, want /bin/sh", cfg.Shell)
	}
	o := cfg.Options
	if o.Tab == nil || *o.Tab != 4 {
		t.Errorf("Options.Tab = %v, want 4", o.Tab)
	}
	if o.Expand == nil || !*o.Expand {
		t.Errorf("Options.Expand = %v, want true", o.Expand)
	}
	if o.Reload == nil || *o.Reload {
		t.Errorf("Options.Reload = %v, want false", o.Reload)
	}
	if o.Indent != nil {
		t.Errorf("Options.Indent = %v, want unset", *o.Indent)
	}
}

func TestLoadEmpty(t *testing.T) {
	cfg, warnings, err := Load(write(t, "# nothing set\n"))
	if err != nil || len(warnings) != 0 {
		t.Fatalf("Load = %v, %q; want no error or warnings", err, warnings)
	}
	if cfg.Shell != "" || cfg.Options.Tab != nil {
		t.Errorf("empty file set something: %+v", cfg)
	}
}

func TestLoadShellFromPath(t *testing.T) {
	cfg, _, err := Load(write(t, `shell = "sh"`))
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(cfg.Shell) || filepath.Base(cfg.Shell) != "sh" {
		t.Errorf("Shell = %q, want the absolute path of sh", cfg.Shell)
	}
}

func TestLoadUnknownKeys(t *testing.T) {
	cfg, warnings, err := Load(write(t, `
colour = "blue"

[options]
tab = 2
tabs = 4

[keys]
"C-s" = "write"
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Options.Tab == nil || *cfg.Options.Tab != 2 {
		t.Errorf("known key next to unknown ones was not applied: %+v", cfg.Options)
	}
	for _, key := range []string{`"colour"`, `"options.tabs"`, `"keys.C-s"`} {
		found := false
		for _, w := range warnings {
			if strings.Contains(w, "unknown key "+key) {
				found = true
			}
		}
		if !found {
			t.Errorf("no warning for %s in %q", key, warnings)
		}
	}
}

func TestLoadErrors(t *testing.T) {
	cases := []struct {
		name, text, want string
	}{
		{"syntax", "[options\ntab = 4\n", "to end table name"},
		{"type", "[options]\ntab = \"wide\"\n", "config.toml:"},
		{"tab too small", "[options]\ntab = 0\n", "tab width must be between 1 and 32"},
		{"tab too big", "[options]\ntab = 99\n", "tab width must be between 1 and 32"},
		{"no such shell", `shell = "/no/such/shell"`, "shell:"},
		{"empty shell", `shell = ""`, "shell:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := Load(write(t, tc.text))
			if err == nil {
				t.Fatal("Load succeeded, want error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestLoadMissing(t *testing.T) {
	_, _, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v, want one that is fs.ErrNotExist", err)
	}
}

func TestPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/somewhere")
	path, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	if want := "/somewhere/gamgee/config.toml"; path != want {
		t.Errorf("Path = %q, want %q", path, want)
	}
}

// The example file must stay loadable, set nothing unknown, and show the
// built-in defaults.
func TestExampleFile(t *testing.T) {
	cfg, warnings, err := Load("../../doc/config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %q, want none", warnings)
	}
	o := cfg.Options
	if cfg.Shell != "/bin/sh" || o.Tab == nil || *o.Tab != 8 ||
		o.Expand == nil || *o.Expand || o.Indent == nil || *o.Indent || o.Reload == nil || !*o.Reload {
		t.Errorf("example file does not show the defaults: %+v", cfg)
	}
}
