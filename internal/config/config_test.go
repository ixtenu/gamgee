package config

import (
	"errors"
	"image/color"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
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
	shell := "/bin/sh"
	if runtime.GOOS == "windows" {
		shell = filepath.ToSlash(core.DefaultShell)
	}
	cfg, warnings, err := Load(write(t, `
shell = "`+shell+`"
norescue = ["~/Private", "/dev/shm"]
rescue_max_size = "25MiB"

[options]
tab = 4
expand = true
trim = true
reload = false
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %q, want none", warnings)
	}
	if !slices.Equal(cfg.NoRescue, []string{"~/Private", "/dev/shm"}) {
		t.Errorf("NoRescue = %q, want ~/Private and /dev/shm", cfg.NoRescue)
	}
	if cfg.RescueMaxSize == nil || *cfg.RescueMaxSize != 25<<20 {
		t.Errorf("RescueMaxSize = %v, want %d", cfg.RescueMaxSize, 25<<20)
	}
	if runtime.GOOS == "windows" {
		if !filepath.IsAbs(cfg.Shell) || !strings.EqualFold(filepath.Base(cfg.Shell), filepath.Base(shell)) {
			t.Errorf("Shell = %q, want absolute path to %s", cfg.Shell, shell)
		}
	} else if cfg.Shell != shell {
		t.Errorf("Shell = %q, want %s", cfg.Shell, shell)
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
	if o.Trim == nil || !*o.Trim {
		t.Errorf("Options.Trim = %v, want true", o.Trim)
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
	if cfg.Shell != "" || cfg.Win.Shell != "" || cfg.Win.Scrollback != nil || cfg.Options.Tab != nil || cfg.RescueMaxSize != nil || cfg.DoubleClick != 0 || cfg.FocusFollowsMouse ||
		cfg.Colors.Foreground != nil || len(cfg.Colors.Background) != 0 || cfg.Colors.Border != nil ||
		cfg.Colors.Command != (ColorSet{}) || cfg.Colors.Menu != (ColorSet{}) || cfg.Colors.Shell != (ColorSet{}) {
		t.Errorf("empty file set something: %+v", cfg)
	}
}

func TestLoadRescueMaxSize(t *testing.T) {
	cases := []struct {
		text string
		want int64
	}{
		{`rescue_max_size = 0`, 0},
		{`rescue_max_size = 4096`, 4096},
		{`rescue_max_size = 10_485_760`, 10 << 20},
		{`rescue_max_size = "0"`, 0},
		{`rescue_max_size = "0M"`, 0},
		{`rescue_max_size = "0.0MiB"`, 0},
		{`rescue_max_size = "100"`, 100},
		{`rescue_max_size = "100B"`, 100},
		{`rescue_max_size = "500K"`, 500 << 10},
		{`rescue_max_size = "500kib"`, 500 << 10},
		{`rescue_max_size = "500 Ki"`, 500 << 10},
		{`rescue_max_size = "500KB"`, 500_000},
		{`rescue_max_size = "10M"`, 10 << 20},
		{`rescue_max_size = "10 MiB"`, 10 << 20},
		{`rescue_max_size = "10MB"`, 10_000_000},
		{`rescue_max_size = "1.5M"`, 1536 << 10},
		{`rescue_max_size = "0.5K"`, 512},
		{`rescue_max_size = "1G"`, 1 << 30},
		{`rescue_max_size = "2GB"`, 2_000_000_000},
		{`rescue_max_size = "1TiB"`, 1 << 40},
		{`rescue_max_size = "1TB"`, 1_000_000_000_000},
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			cfg, warnings, err := Load(write(t, tc.text+"\n"))
			if err != nil {
				t.Fatalf("Load(%s): %v", tc.text, err)
			}
			if len(warnings) != 0 {
				t.Errorf("warnings = %q, want none", warnings)
			}
			if cfg.RescueMaxSize == nil || *cfg.RescueMaxSize != tc.want {
				t.Errorf("RescueMaxSize = %v, want %d", cfg.RescueMaxSize, tc.want)
			}
		})
	}
}

func TestLoadShellFromPath(t *testing.T) {
	name, wantBase := "sh", "sh"
	if runtime.GOOS == "windows" {
		name, wantBase = "cmd", "cmd.exe"
	}
	cfg, _, err := Load(write(t, `shell = "`+name+`"`))
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(cfg.Shell) || !strings.EqualFold(filepath.Base(cfg.Shell), wantBase) {
		t.Errorf("Shell = %q, want the absolute path of %s", cfg.Shell, wantBase)
	}
}

func TestLoadUnknownKeys(t *testing.T) {
	cfg, warnings, err := Load(write(t, `
colour = "blue"

[options]
tab = 2
tabs = 4

[font]
weight = "bold"

[colors.command]
highlight = "yellow"

[colors.menu]
shade = "green"
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Options.Tab == nil || *cfg.Options.Tab != 2 {
		t.Errorf("known key next to unknown ones was not applied: %+v", cfg.Options)
	}
	for _, key := range []string{`"colour"`, `"options.tabs"`, `"font.weight"`, `"colors.command.highlight"`, `"colors.menu.shade"`} {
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
		{"no such win shell", "[win]\nshell = \"/no/such/shell\"\n", "win.shell:"},
		{"win scrollback negative", "[win]\nscrollback = -1\n", "win.scrollback:"},
		{"win scrollback bad", "[win]\nscrollback = \"bogus\"\n", "win.scrollback:"},
		{"shell colour name", "[colors.shell]\nforeground = \"octarine\"\n", `colors.shell: foreground: unknown colour "octarine"`},
		{"shell colour bg hex", "[colors.shell]\nbackground = \"#12\"\n", `colors.shell: background: bad colour "#12"`},
		{"norescue relative", `norescue = ["Private"]`, `norescue: "Private" does not start with`},
		{"norescue type", `norescue = "~/Private"`, "config.toml:"},
		{"rescue_max_size negative", `rescue_max_size = -1`, "rescue_max_size: size -1 cannot be negative"},
		{"rescue_max_size empty", `rescue_max_size = ""`, `rescue_max_size: bad size ""`},
		{"rescue_max_size negative string", `rescue_max_size = "-10M"`, `rescue_max_size: bad size "-10M"`},
		{"rescue_max_size unit", `rescue_max_size = "10PB"`, `rescue_max_size: bad size "10PB"`},
		{"rescue_max_size frac bytes", `rescue_max_size = "1.5B"`, `rescue_max_size: bad size "1.5B"`},
		{"rescue_max_size frac plain", `rescue_max_size = "1.5"`, `rescue_max_size: bad size "1.5"`},
		{"rescue_max_size trailing dot", `rescue_max_size = "10.M"`, `rescue_max_size: bad size "10.M"`},
		{"rescue_max_size leading dot", `rescue_max_size = ".5M"`, `rescue_max_size: bad size ".5M"`},
		{"rescue_max_size sub-byte", `rescue_max_size = "0.0001K"`, `rescue_max_size: size "0.0001K" is less than 1 byte`},
		{"rescue_max_size overflow", `rescue_max_size = "99999999T"`, `rescue_max_size: size "99999999T" overflows`},
		{"rescue_max_size type bool", `rescue_max_size = false`, "rescue_max_size: false is not a size"},
		{"rescue_max_size type float", `rescue_max_size = 1.5`, "rescue_max_size: 1.5 is not a size"},
		{"rescue_max_size type table", `rescue_max_size = { size = 10 }`, "rescue_max_size:"},
		{"font size", "[font]\nsize = 1\n", "size 1 is not between"},
		{"font size nan", "[font]\nsize = nan\n", "is not between"},
		{"font size inf", "[font]\nsize = inf\n", "is not between"},
		{"wheel", "[mouse]\nwheel = 0\n", "wheel = 0 is not between"},
		{"double_click too small", "[mouse]\ndouble_click = 10\n", "double_click = 10 is not between"},
		{"double_click too big", "[mouse]\ndouble_click = 9999\n", "double_click = 9999 is not between"},
		{"double_click type", "[mouse]\ndouble_click = \"fast\"\n", "config.toml:"},
		{"focus_follows_mouse type", "[mouse]\nfocus_follows_mouse = \"yes\"\n", "config.toml:"},
		{"colour name", `colors = { foreground = "octarine" }`, `unknown colour "octarine"`},
		{"colour empty fg", `colors = { foreground = "" }`, `unknown colour ""`},
		{"colour empty border", `colors = { border = "" }`, `unknown colour ""`},
		{"colour hex", `colors = { border = "#12345" }`, `bad colour "#12345"`},
		{"colour type", `colors = { background = 7 }`, "want a colour or a list"},
		{"colour list", `colors = { background = ["white", 7] }`, "7 is not a colour"},
		{"command colour name", "[colors.command]\nforeground = \"octarine\"\n", `colors.command: foreground: unknown colour "octarine"`},
		{"command colour bg hex", "[colors.command]\nbackground = \"#12\"\n", `colors.command: background: bad colour "#12"`},
		{"command colour border empty", "[colors.command]\nborder = \"\"\n", `colors.command: border: unknown colour ""`},
		{"command colour bg list", "[colors.command]\nbackground = [\"blue\", \"navy\"]\n", "config.toml:"},
		{"menu colour name", "[colors.menu]\nforeground = \"octarine\"\n", `colors.menu: foreground: unknown colour "octarine"`},
		{"menu colour bg hex", "[colors.menu]\nbackground = \"#gggggg\"\n", `colors.menu: background: bad colour "#gggggg"`},
		{"menu colour border", "[colors.menu]\nborder = \"octarine\"\n", `colors.menu: border: unknown colour "octarine"`},
		{"menu colour bg list", "[colors.menu]\nbackground = [\"green\"]\n", "config.toml:"},
		{"key name", `keys = { "C-bogus" = "bol" }`, `unknown key name "bogus"`},
		{"key modifier", `keys = { "X-a" = "bol" }`, `unknown modifier "X"`},
		{"key command", `keys = { "C-a" = "fly" }`, `keys: C-a: unknown command "fly"`},
		{"key cmd needs text", `keys = { "C-a" = "cmd" }`, `unknown command "cmd"`},
		{"key sendtext rejected", `keys = { "C-a" = "sendtext" }`, `unknown command "sendtext"`},
		{"key table", `keys = { "C-a" = { type = "x" } }`, "want { send"},
		{"key value", `keys = { "C-a" = 3 }`, "3 is not a command"},
		{"chord modifiers", "[[chord]]\nmodifiers = \"X\"\nfrom = \"4\"\nto = \"\"\ncommand = \"zoomin\"\n", `unknown modifier "X"`},
		{"chord buttons", "[[chord]]\nfrom = \"9\"\nto = \"1\"\ncommand = \"cut\"\n", "buttons are numbered 1 to 5"},
		{"chord no to", "[[chord]]\nfrom = \"1\"\ncommand = \"cut\"\n", `chord 1: no "to"`},
		{"chord same", "[[chord]]\nfrom = \"1\"\nto = \"1\"\ncommand = \"cut\"\n", "are the same"},
		{"chord no command", "[[chord]]\nfrom = \"1\"\nto = \"12\"\n", "chord 1: no command"},
		{"chord target", "[[chord]]\nfrom = \"1\"\nto = \"12\"\ncommand = \"cut\"\ntarget = \"moon\"\n", `unknown target "moon"`},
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
			if errors.Is(err, fs.ErrNotExist) {
				t.Errorf("error %q wraps fs.ErrNotExist, which callers treat as a missing config file", err)
			}
		})
	}
}

func TestLoadDisplay(t *testing.T) {
	cfg, warnings, err := Load(write(t, `
[font]
family = "Cascadia Mono, monospace"
size = 11.5

[colors]
foreground = "white"
background = ["black", "#102030", "#abc"]
border = "Light Gray"

[colors.command]
foreground = "#fed"
background = "#1a2430"
border = "Steel Blue"

[colors.menu]
foreground = "ivory"
background = "#1a2a20"
border = "#4a8a5a"

[mouse]
wheel = 5
double_click = 1000
focus_follows_mouse = true

[keys]
"C-a" = "eol"
"C-Left" = "wordleft"
"C-Right" = "wordright"
"C-Delete" = "delwordfwd"
"C-S-s" = { send = "X w" }
"A-Return" = "send"
"A-x" = { cmd = "u" }
"C-e" = "unbound"
"F5" = "none"
"F6" = "redraw"
"A-z" = "suspend"

[[chord]]
from = "1"
to = "12"
command = "snarf"

[[chord]]
from = "3"
to = ""
command = { send = "w" }
target = "mouse"

[[chord]]
modifiers = "C-S"
from = "4"
to = ""
command = "scrollup"
target = "mouse"

[[chord]]
modifiers = "A"
from = ""
to = "2"
command = "send"
target = "mouse"

[[chord]]
modifiers = "C"
from = "5"
to = ""
command = "unbound"
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %q, want none", warnings)
	}
	if cfg.Font.Family != "Cascadia Mono, monospace" || cfg.Font.Size != 11.5 {
		t.Errorf("Font = %+v", cfg.Font)
	}
	if cfg.WheelLines != 5 {
		t.Errorf("WheelLines = %d, want 5", cfg.WheelLines)
	}
	if cfg.DoubleClick != 1000 {
		t.Errorf("DoubleClick = %d, want 1000", cfg.DoubleClick)
	}
	if !cfg.FocusFollowsMouse {
		t.Errorf("FocusFollowsMouse = false, want true")
	}
	white := color.NRGBA{0xFF, 0xFF, 0xFF, 0xFF}
	if cfg.Colors.Foreground == nil || *cfg.Colors.Foreground != white {
		t.Errorf("Foreground = %v, want %v", cfg.Colors.Foreground, white)
	}
	wantBG := []color.NRGBA{{0, 0, 0, 0xFF}, {0x10, 0x20, 0x30, 0xFF}, {0xAA, 0xBB, 0xCC, 0xFF}}
	if !slices.Equal(cfg.Colors.Background, wantBG) {
		t.Errorf("Background = %v, want %v", cfg.Colors.Background, wantBG)
	}
	if want := (color.NRGBA{0xD3, 0xD3, 0xD3, 0xFF}); cfg.Colors.Border == nil || *cfg.Colors.Border != want {
		t.Errorf("Border = %v, want %v", cfg.Colors.Border, want)
	}
	checkColor := func(name string, got *color.NRGBA, want color.NRGBA) {
		t.Helper()
		if got == nil || *got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	checkColor("Command.Foreground", cfg.Colors.Command.Foreground, color.NRGBA{0xFF, 0xEE, 0xDD, 0xFF})
	checkColor("Command.Background", cfg.Colors.Command.Background, color.NRGBA{0x1A, 0x24, 0x30, 0xFF})
	checkColor("Command.Border", cfg.Colors.Command.Border, color.NRGBA{0x46, 0x82, 0xB4, 0xFF})
	checkColor("Menu.Foreground", cfg.Colors.Menu.Foreground, color.NRGBA{0xFF, 0xFF, 0xF0, 0xFF})
	checkColor("Menu.Background", cfg.Colors.Menu.Background, color.NRGBA{0x1A, 0x2A, 0x20, 0xFF})
	checkColor("Menu.Border", cfg.Colors.Menu.Border, color.NRGBA{0x4A, 0x8A, 0x5A, 0xFF})

	binding := func(name string) (keys.Action, bool) {
		k, err := keys.ParseKey(name)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Keys.Lookup(k)
	}
	for name, want := range map[string]keys.Action{
		"C-a":      {Command: keys.Eol},
		"C-Left":   {Command: keys.WordLeft},
		"C-Right":  {Command: keys.WordRight},
		"C-Delete": {Command: keys.DelWordFwd},
		"C-S-s":    {Command: keys.SendText, Arg: "X w"},
		"A-Return": {Command: keys.Send},
		"A-x":      {Command: keys.Cmd, Arg: "u"},
		"F5":       {Command: keys.None},
		"F6":       {Command: keys.Redraw},
		"A-z":      {Command: keys.Suspend},
		"C-u":      {Command: keys.DelBol}, // a default the file leaves alone
	} {
		if got, ok := binding(name); !ok || got != want {
			t.Errorf("%s is bound to %+v, %v; want %+v", name, got, ok, want)
		}
	}
	if got, ok := binding("C-e"); ok {
		t.Errorf("C-e is bound to %+v, want it unbound", got)
	}

	if c, ok := cfg.Keys.Chord(0, keys.B1, keys.B1|keys.B2); !ok || c.Action.Command != keys.Snarf || c.Target != keys.Current {
		t.Errorf("chord 1 -> 12 = %+v, %v; want snarf in the current window", c, ok)
	}
	if c, ok := cfg.Keys.Chord(0, keys.B3, 0); !ok || c.Action != (keys.Action{Command: keys.SendText, Arg: "w"}) || c.Target != keys.Mouse {
		t.Errorf("chord 3 -> none = %+v, %v; want send w under the pointer", c, ok)
	}
	if c, ok := cfg.Keys.Chord(keys.Alt, 0, keys.B2); !ok || c.Action != (keys.Action{Command: keys.Send}) || c.Target != keys.Mouse {
		t.Errorf("chord A + none -> 2 = %+v, %v; want bare send under the pointer", c, ok)
	}
	if c, ok := cfg.Keys.Chord(0, keys.B1, keys.B1|keys.B3); !ok || c.Action.Command != keys.Paste {
		t.Errorf("default chord 1 -> 13 = %+v, %v; want paste", c, ok)
	}
	if c, ok := cfg.Keys.Chord(keys.Ctrl|keys.Shift, keys.B4, 0); !ok || c.Action.Command != keys.ScrollUp || c.Target != keys.Mouse {
		t.Errorf("chord C-S + 4 -> none = %+v, %v; want scrollup under the pointer", c, ok)
	}
	if c, ok := cfg.Keys.Chord(keys.Ctrl, keys.B4, 0); !ok || c.Action.Command != keys.ZoomIn {
		t.Errorf("default chord C + 4 -> none = %+v, %v; want zoomin", c, ok)
	}
	// Unbinding C + 5 -> none lets it fall back to the unmodified scroll chord.
	if c, ok := cfg.Keys.Chord(keys.Ctrl, keys.B5, 0); !ok || c.Action.Command != keys.ScrollDownLine {
		t.Errorf("unbound chord C + 5 -> none = %+v, %v; want fallback scrolldownline", c, ok)
	}
}

func TestLoadOneBackground(t *testing.T) {
	cfg, _, err := Load(write(t, `colors = { background = "seashell" }`))
	if err != nil {
		t.Fatal(err)
	}
	if want := []color.NRGBA{{0xFF, 0xF5, 0xEE, 0xFF}}; !slices.Equal(cfg.Colors.Background, want) {
		t.Errorf("Background = %v, want %v", cfg.Colors.Background, want)
	}
}

func TestLoadPartialColorSubtables(t *testing.T) {
	cfg, warnings, err := Load(write(t, `
[colors.command]
background = "#102030"

[colors.menu]
border = "seagreen"
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %q, want none", warnings)
	}
	if cfg.Colors.Foreground != nil || len(cfg.Colors.Background) != 0 || cfg.Colors.Border != nil {
		t.Errorf("base colors set unexpectedly: %+v", cfg.Colors)
	}
	if cfg.Colors.Command.Foreground != nil || cfg.Colors.Command.Border != nil {
		t.Errorf("unexpected command colors set: %+v", cfg.Colors.Command)
	}
	if want := (color.NRGBA{0x10, 0x20, 0x30, 0xFF}); cfg.Colors.Command.Background == nil || *cfg.Colors.Command.Background != want {
		t.Errorf("Command.Background = %v, want %v", cfg.Colors.Command.Background, want)
	}
	if cfg.Colors.Menu.Foreground != nil || cfg.Colors.Menu.Background != nil {
		t.Errorf("unexpected menu colors set: %+v", cfg.Colors.Menu)
	}
	if want := (color.NRGBA{0x2E, 0x8B, 0x57, 0xFF}); cfg.Colors.Menu.Border == nil || *cfg.Colors.Menu.Border != want {
		t.Errorf("Menu.Border = %v, want %v", cfg.Colors.Menu.Border, want)
	}
}

func TestLoadMissing(t *testing.T) {
	_, _, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v, want one that is fs.ErrNotExist", err)
	}
}

// TestRescue checks what is read of a file that cannot be used about saving
// unwritten changes.
func TestRescue(t *testing.T) {
	off := false
	size50M := int64(50 << 20)
	for _, c := range []struct {
		name, text string
		patterns   []string
		option     *bool
		maxSize    *int64
		known      bool
	}{
		{"mistake elsewhere", "norescue = [\"~/Private\"]\nrescue_max_size = \"50M\"\n[options]\ntab = 99\nrescue = false\n[colors]\nforeground = \"octarine\"\n",
			[]string{"~/Private"}, &off, &size50M, true},
		{"wrong type elsewhere", "norescue = [\"~/Private\"]\n[options]\ntab = \"wide\"\n", []string{"~/Private"}, nil, nil, true},
		{"invalid rescue_max_size", "norescue = [\"~/Private\"]\nrescue_max_size = \"bogus\"\n", []string{"~/Private"}, nil, nil, true},
		{"only invalid rescue_max_size", "rescue_max_size = -1\n", nil, nil, nil, true},
		{"nothing about rescue", "[options]\ntab = 99\n", nil, nil, nil, true},
		{"syntax, no rescue", "[options\ntab = 4\n", nil, nil, nil, true},
		{"syntax, rescue", "[options]\nrescue = false\n[colors\n", nil, nil, nil, false},
		{"syntax, norescue", "norescue = [\"~/Private\"\n", nil, nil, nil, false},
		{"syntax, rescue in a comment", "# norescue is for later\n[options\n", nil, nil, nil, false},
		{"norescue type", "norescue = \"~/Private\"\n", nil, nil, nil, false},
		{"rescue type", "[options]\nrescue = \"no\"\n", nil, nil, nil, false},
		{"bad pattern", "norescue = [\"~/Private\", \"Secret\"]\n", nil, nil, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			patterns, option, maxSize, known := Rescue(write(t, c.text))
			if !slices.Equal(patterns, c.patterns) ||
				(option == nil) != (c.option == nil) || option != nil && *option != *c.option ||
				(maxSize == nil) != (c.maxSize == nil) || maxSize != nil && *maxSize != *c.maxSize ||
				known != c.known {
				t.Errorf("Rescue = %q, %v, %v, %v; want %q, %v, %v, %v",
					patterns, option, maxSize, known, c.patterns, c.option, c.maxSize, c.known)
			}
		})
	}

	// A file that cannot be read may say anything.
	path := write(t, "[options]\ntab = 4\n")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("the file can be read without permission; running as root?")
	}
	if _, _, _, known := Rescue(path); known {
		t.Errorf("Rescue of a file that cannot be read: known")
	}
}

func TestPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", `C:\Users\u\AppData\Roaming`)
		t.Setenv("XDG_CONFIG_HOME", `C:\somewhere`)
		path, err := Path()
		if err != nil {
			t.Fatal(err)
		}
		if want := `C:\somewhere\gamgee\config.toml`; path != want {
			t.Errorf("Path = %q, want %q", path, want)
		}
		for _, v := range []string{"relative", ""} {
			t.Setenv("XDG_CONFIG_HOME", v)
			path, err = Path()
			if err != nil {
				t.Fatal(err)
			}
			if want := `C:\Users\u\AppData\Roaming\gamgee\config.toml`; path != want {
				t.Errorf("Path with XDG_CONFIG_HOME=%q = %q, want %q", v, path, want)
			}
		}
		return
	}
	t.Setenv("HOME", "/home/u")
	t.Setenv("XDG_CONFIG_HOME", "/somewhere")
	path, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	if want := "/somewhere/gamgee/config.toml"; path != want {
		t.Errorf("Path = %q, want %q", path, want)
	}
	// A relative or unset $XDG_CONFIG_HOME falls back to ~/.config.
	for _, v := range []string{"relative", ""} {
		t.Setenv("XDG_CONFIG_HOME", v)
		path, err = Path()
		if err != nil {
			t.Fatal(err)
		}
		if want := "/home/u/.config/gamgee/config.toml"; path != want {
			t.Errorf("Path with XDG_CONFIG_HOME=%q = %q, want %q", v, path, want)
		}
	}
}

// The example file must stay loadable, set nothing unknown, and show the
// built-in defaults.
func TestExampleFile(t *testing.T) {
	examplePath := "../../doc/config.example.toml"
	if runtime.GOOS == "windows" {
		data, err := os.ReadFile(examplePath)
		if err != nil {
			t.Fatal(err)
		}
		adjusted := strings.Replace(string(data), `shell = "/bin/sh"`, `shell = "cmd.exe"`, 1)
		examplePath = write(t, adjusted)
	}
	cfg, warnings, err := Load(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %q, want none", warnings)
	}
	o := cfg.Options
	shellOK := cfg.Shell == "/bin/sh"
	if runtime.GOOS == "windows" {
		shellOK = filepath.IsAbs(cfg.Shell) && strings.EqualFold(filepath.Base(cfg.Shell), "cmd.exe")
	}
	if !shellOK || o.Tab == nil || *o.Tab != 8 ||
		o.Expand == nil || *o.Expand || o.Indent == nil || *o.Indent ||
		o.Trim == nil || *o.Trim || o.Reload == nil || !*o.Reload ||
		o.CRLF == nil || *o.CRLF || o.Rescue == nil || !*o.Rescue || len(cfg.NoRescue) != 0 ||
		cfg.RescueMaxSize == nil || *cfg.RescueMaxSize != core.DefaultRescueMaxSize ||
		cfg.Win.Shell != "" || cfg.Win.Scrollback == nil || *cfg.Win.Scrollback != core.DefaultWinScrollback ||
		cfg.WheelLines != 3 || cfg.DoubleClick != 500 || cfg.FocusFollowsMouse {
		t.Errorf("example file does not show the defaults: %+v", cfg)
	}

	// The keys and chords it lists are the built-in ones, so loading it
	// must leave every one of them as it was.
	var raw struct {
		Keys  map[string]any
		Chord []struct{ Modifiers, From, To string }
	}
	if _, err := toml.DecodeFile("../../doc/config.example.toml", &raw); err != nil {
		t.Fatal(err)
	}
	def := keys.Default()
	if len(raw.Keys) < 20 || len(raw.Chord) != 6 {
		t.Fatalf("example lists %d keys and %d chords; has it lost some?", len(raw.Keys), len(raw.Chord))
	}
	listed := make(map[keys.Key]bool)
	for name := range raw.Keys {
		k, err := keys.ParseKey(name)
		if err != nil {
			t.Fatal(err)
		}
		listed[k] = true
		want, isDefault := def.Lookup(k)
		if got, _ := cfg.Keys.Lookup(k); !isDefault || got != want {
			t.Errorf("example binds %s to %+v; the default is %+v (bound: %v)", name, got, want, isDefault)
		}
	}
	// And it lists every default but those that type a character, which the
	// file has no way to write.
	for k := range def.Keys() {
		if a, _ := def.Lookup(k); a.Raw == 0 && !listed[k] {
			t.Errorf("example does not list the default binding of %s, %v", k, a.Command)
		}
	}
	type chordKey struct {
		mods     keys.Mod
		from, to int
	}
	listedChords := make(map[chordKey]bool)
	for _, c := range raw.Chord {
		mods, err := keys.ParseMods(c.Modifiers)
		if err != nil {
			t.Fatal(err)
		}
		from, _ := keys.ParseButtons(c.From)
		to, _ := keys.ParseButtons(c.To)
		listedChords[chordKey{mods, from, to}] = true
		want, isDefault := def.Chord(mods, from, to)
		if got, _ := cfg.Keys.Chord(mods, from, to); !isDefault || got != want || want.Mods != mods {
			t.Errorf("example's chord %q %q -> %q is %+v; the default is %+v (bound: %v)", c.Modifiers, c.From, c.To, got, want, isDefault)
		}
	}
	for c := range def.Chords() {
		if !listedChords[chordKey{c.Mods, c.From, c.To}] {
			t.Errorf("example does not list the default chord %+v", c)
		}
	}
	if cfg.Font.Family != "Go Mono" || cfg.Font.Size != 12 {
		t.Errorf("example's font is %+v, want the default", cfg.Font)
	}
}

func TestDuplicateKeySpellingsError(t *testing.T) {
	for _, src := range []string{
		"[keys]\n\"C-a\" = \"bol\"\n\"C-A\" = \"eol\"\n",
		"[keys]\n\"C-S-z\" = \"bol\"\n\"S-C-z\" = \"eol\"\n",
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.toml")
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		_, _, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), "duplicate binding") {
			t.Fatalf("Load(%q): err = %v, want duplicate binding error", src, err)
		}
	}
}
