// Package config reads Gamgee's configuration file.
package config

import (
	"errors"
	"fmt"
	"image/color"
	"io/fs"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"golang.org/x/image/colornames"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/rescue"
)

// A Config is the contents of a configuration file.
type Config struct {
	// Shell is the program that runs shell commands, as an absolute path.
	// It is empty if the file does not set one.
	Shell string

	// Win holds settings for interactive shell windows opened by W.
	Win WinConfig

	// Options are the default editing options for every file.
	Options core.OptionSet

	// NoRescue are patterns naming files that are never saved if gamgee
	// ends with them changed, as rescue.Excluded matches them.
	NoRescue []string

	// RescueMaxSize is the maximum size, in bytes, of a file that defaults
	// to rescue when opened; 0 disables the limit, and nil means the
	// built-in default (core.DefaultRescueMaxSize).
	RescueMaxSize *int64

	// Font is the font for text.  An empty family or a zero size means the
	// built-in default.
	Font Font

	// Colors are the colors the file sets; those it does not are nil.
	Colors Colors

	// Keys are the key bindings and mouse chords: the built-in ones as
	// changed by the file.
	Keys *keys.Table

	// WheelLines is how many lines one notch of the mouse wheel scrolls, or
	// zero if the file does not say.
	WheelLines int

	// DoubleClick is the maximum interval in milliseconds between the two
	// clicks of a double click, or zero if the file does not say.
	DoubleClick int

	// FocusFollowsMouse makes moving the pointer into a window make it
	// current without clicking.
	FocusFollowsMouse bool
}

// WinConfig holds settings for shell windows opened by the W command.
type WinConfig struct {
	// Shell is the interactive shell program, as an absolute path.  Empty
	// means $SHELL, falling back to Config.Shell or /bin/sh.
	Shell string

	// Scrollback is the maximum buffer size in bytes for a shell window;
	// nil uses core.DefaultWinScrollback (1 MiB), and 0 disables the limit.
	Scrollback *int64
}

// A Font names a font.
type Font struct {
	Family string  `toml:"family"` // typefaces in order of preference, separated by commas
	Size   float64 `toml:"size"`   // in points
}

// Colors are the colors of the display.  Unset fields are nil.
type Colors struct {
	Foreground *color.NRGBA  // text
	Background []color.NRGBA // buffer windows, taken in turn
	Border     *color.NRGBA
	Command    ColorSet // command window; unset fields inherit from above
	Menu       ColorSet // menus; unset fields inherit from above
	Shell      ColorSet // shell windows; unset fields inherit from above
}

// A ColorSet holds the optional colors for one element of the display, such as
// the command window or menus.  Unset fields are nil.
type ColorSet struct {
	Foreground *color.NRGBA
	Background *color.NRGBA
	Border     *color.NRGBA
}

// colorSetFile is a ColorSet as written in the configuration file.
type colorSetFile struct {
	Foreground *string `toml:"foreground"`
	Background *string `toml:"background"`
	Border     *string `toml:"border"`
}

// file is the configuration file as written.
type file struct {
	Shell string `toml:"shell"`
	Win   struct {
		Shell      string `toml:"shell"`
		Scrollback any    `toml:"scrollback"`
	} `toml:"win"`
	NoRescue      []string       `toml:"norescue"`
	RescueMaxSize any            `toml:"rescue_max_size"` // byte count or size string
	Options       core.OptionSet `toml:"options"`
	Font          Font           `toml:"font"`
	Colors        struct {
		Foreground *string      `toml:"foreground"`
		Background any          `toml:"background"` // a color or a list of them
		Border     *string      `toml:"border"`
		Command    colorSetFile `toml:"command"`
		Menu       colorSetFile `toml:"menu"`
		Shell      colorSetFile `toml:"shell"`
	} `toml:"colors"`
	Mouse struct {
		Wheel             int  `toml:"wheel"`
		DoubleClick       int  `toml:"double_click"`
		FocusFollowsMouse bool `toml:"focus_follows_mouse"`
	} `toml:"mouse"`
	Keys  map[string]any `toml:"keys"`
	Chord []struct {
		Modifiers string  `toml:"modifiers"`
		From      string  `toml:"from"`
		To        *string `toml:"to"`
		Command   any     `toml:"command"`
		Target    string  `toml:"target"`
	} `toml:"chord"`
}

// Path returns the default location of the configuration file:
// $XDG_CONFIG_HOME/gamgee/config.toml, or on Windows
// %APPDATA%\gamgee\config.toml, or ~/.config/gamgee/config.toml.
func Path() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "gamgee", "config.toml"), nil
	}
	if runtime.GOOS == "windows" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "gamgee", "config.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "gamgee", "config.toml"), nil
}

// Rescue reads what the configuration file at path says about saving unwritten
// changes, for when the file cannot be used as a whole: its norescue patterns,
// its rescue option (nil if not set), and its rescue_max_size limit (nil if not
// set or invalid).  A mistake elsewhere in the file does not matter.  known is
// false if what the file says about which files must never be saved cannot be
// read: if the file cannot be read, if it cannot be parsed and has "rescue" in
// it anywhere, or if norescue or options.rescue is wrong.
func Rescue(path string) (patterns []string, option *bool, maxSize *int64, known bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, nil, false
	}
	var f struct {
		NoRescue      []string `toml:"norescue"`
		RescueMaxSize any      `toml:"rescue_max_size"`
		Options       struct {
			Rescue *bool `toml:"rescue"`
		} `toml:"options"`
	}
	if _, err := toml.Decode(string(data), &f); err != nil {
		return nil, nil, nil, !strings.Contains(string(data), "rescue")
	}
	for _, p := range f.NoRescue {
		if rescue.CheckPattern(p) != nil {
			return nil, nil, nil, false
		}
	}
	if f.RescueMaxSize != nil {
		if n, err := parseSize(f.RescueMaxSize); err == nil {
			maxSize = &n
		}
	}
	return f.NoRescue, f.Options.Rescue, maxSize, true
}

// Load reads the configuration file at path.
//
// Keys the file sets that Gamgee does not know are not an error, since a file
// may be shared with a newer version; they are returned as warnings.  A missing
// file is an error that satisfies errors.Is(err, fs.ErrNotExist).
func Load(path string) (cfg *Config, warnings []string, err error) {
	var f file
	md, err := toml.DecodeFile(path, &f)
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
		// The decoder cannot see into values whose type is left open,
		// and reports what is inside them.  Those are checked below.
		if key[0] == "keys" || len(key) > 2 && key[0] == "chord" && key[1] == "command" {
			continue
		}
		warnings = append(warnings, fmt.Sprintf("%s: unknown key %q", path, key.String()))
	}
	fail := func(what string, err error) (*Config, []string, error) {
		return nil, nil, fmt.Errorf("%s: %s: %v", path, what, err)
	}
	cfg = &Config{Shell: f.Shell, Options: f.Options, NoRescue: f.NoRescue, Font: f.Font, Keys: keys.Default()}

	if err := cfg.Options.Validate(); err != nil {
		return fail("options", err)
	}
	for _, p := range cfg.NoRescue {
		if err := rescue.CheckPattern(p); err != nil {
			return fail("norescue", err)
		}
	}
	if f.RescueMaxSize != nil {
		n, err := parseSize(f.RescueMaxSize)
		if err != nil {
			return fail("rescue_max_size", err)
		}
		cfg.RescueMaxSize = &n
	}
	if md.IsDefined("shell") {
		shell, err := exec.LookPath(cfg.Shell)
		if err != nil {
			return fail("shell", err)
		}
		if cfg.Shell, err = filepath.Abs(shell); err != nil {
			return fail("shell", err)
		}
	}
	if md.IsDefined("win", "shell") {
		shell, err := exec.LookPath(f.Win.Shell)
		if err != nil {
			return fail("win.shell", err)
		}
		if cfg.Win.Shell, err = filepath.Abs(shell); err != nil {
			return fail("win.shell", err)
		}
	}
	if f.Win.Scrollback != nil {
		n, err := parseSize(f.Win.Scrollback)
		if err != nil {
			return fail("win.scrollback", err)
		}
		cfg.Win.Scrollback = &n
	}
	if md.IsDefined("font", "size") && !(cfg.Font.Size >= 4 && cfg.Font.Size <= 200) {
		return fail("font", fmt.Errorf("size %v is not between 4 and 200", cfg.Font.Size))
	}
	if md.IsDefined("mouse", "wheel") {
		if f.Mouse.Wheel < 1 || f.Mouse.Wheel > 100 {
			return fail("mouse", fmt.Errorf("wheel = %d is not between 1 and 100", f.Mouse.Wheel))
		}
		cfg.WheelLines = f.Mouse.Wheel
	}
	if md.IsDefined("mouse", "double_click") {
		if f.Mouse.DoubleClick < 50 || f.Mouse.DoubleClick > 5000 {
			return fail("mouse", fmt.Errorf("double_click = %d is not between 50 and 5000", f.Mouse.DoubleClick))
		}
		cfg.DoubleClick = f.Mouse.DoubleClick
	}
	cfg.FocusFollowsMouse = f.Mouse.FocusFollowsMouse

	if f.Colors.Foreground != nil {
		c, err := parseColor(*f.Colors.Foreground)
		if err != nil {
			return fail("colors: foreground", err)
		}
		cfg.Colors.Foreground = &c
	}
	if f.Colors.Border != nil {
		c, err := parseColor(*f.Colors.Border)
		if err != nil {
			return fail("colors: border", err)
		}
		cfg.Colors.Border = &c
	}
	switch bg := f.Colors.Background.(type) {
	case nil:
	case string:
		c, err := parseColor(bg)
		if err != nil {
			return fail("colors: background", err)
		}
		cfg.Colors.Background = []color.NRGBA{c}
	case []any:
		for _, v := range bg {
			name, ok := v.(string)
			if !ok {
				return fail("colors: background", fmt.Errorf("%v is not a colour", v))
			}
			c, err := parseColor(name)
			if err != nil {
				return fail("colors: background", err)
			}
			cfg.Colors.Background = append(cfg.Colors.Background, c)
		}
	default:
		return fail("colors: background", errors.New("want a colour or a list of colours"))
	}
	cs, what, err := parseColorSet(f.Colors.Command, "colors.command")
	if err != nil {
		return fail(what, err)
	}
	cfg.Colors.Command = cs
	cs, what, err = parseColorSet(f.Colors.Menu, "colors.menu")
	if err != nil {
		return fail(what, err)
	}
	cfg.Colors.Menu = cs
	cs, what, err = parseColorSet(f.Colors.Shell, "colors.shell")
	if err != nil {
		return fail(what, err)
	}
	cfg.Colors.Shell = cs

	// In a fixed order, so that the same file always gives the same error.
	seenKeys := make(map[keys.Key]string, len(f.Keys))
	for _, name := range slices.Sorted(maps.Keys(f.Keys)) {
		k, err := keys.ParseKey(name)
		if err != nil {
			return fail("keys", err)
		}
		if prev, dup := seenKeys[k]; dup {
			return fail("keys", fmt.Errorf("duplicate binding for %s (%q and %q)", k, prev, name))
		}
		seenKeys[k] = name
		if f.Keys[name] == "unbound" {
			cfg.Keys.Unbind(k)
			continue
		}
		a, err := parseAction(f.Keys[name])
		if err != nil {
			return fail("keys: "+name, err)
		}
		cfg.Keys.Bind(k, a)
	}
	for i, c := range f.Chord {
		what := fmt.Sprintf("chord %d", i+1)
		var ch keys.Chord
		if ch.Mods, err = keys.ParseMods(c.Modifiers); err != nil {
			return fail(what, err)
		}
		if ch.From, err = keys.ParseButtons(c.From); err != nil {
			return fail(what, err)
		}
		if c.To == nil {
			return fail(what, errors.New("no \"to\""))
		}
		if ch.To, err = keys.ParseButtons(*c.To); err != nil {
			return fail(what, err)
		}
		if ch.From == ch.To {
			return fail(what, errors.New("\"from\" and \"to\" are the same"))
		}
		switch c.Target {
		case "", "current":
			ch.Target = keys.Current
		case "mouse":
			ch.Target = keys.Mouse
		default:
			return fail(what, fmt.Errorf("unknown target %q", c.Target))
		}
		if c.Command == "unbound" {
			cfg.Keys.UnbindChord(ch.Mods, ch.From, ch.To)
			continue
		}
		if ch.Action, err = parseAction(c.Command); err != nil {
			return fail(what, err)
		}
		cfg.Keys.BindChord(ch)
	}
	return cfg, warnings, nil
}

// parseAction interprets what a key or chord is bound to: the name of a
// command, or a table holding the text for the send or cmd command.
func parseAction(v any) (keys.Action, error) {
	switch v := v.(type) {
	case nil:
		return keys.Action{}, errors.New("no command")
	case string:
		c, ok := keys.ParseCommand(v)
		if !ok {
			return keys.Action{}, fmt.Errorf("unknown command %q", v)
		}
		return keys.Action{Command: c}, nil
	case map[string]any:
		if len(v) == 1 {
			for name, arg := range v {
				text, ok := arg.(string)
				if !ok {
					break
				}
				switch name {
				case "send":
					return keys.Action{Command: keys.SendText, Arg: text}, nil
				case "cmd":
					return keys.Action{Command: keys.Cmd, Arg: text}, nil
				}
			}
		}
		return keys.Action{}, errors.New(`want { send = "text" } or { cmd = "text" }`)
	}
	return keys.Action{}, fmt.Errorf("%v is not a command", v)
}

// parseColorSet parses a [colors.command] or [colors.menu] sub-table.
func parseColorSet(f colorSetFile, section string) (ColorSet, string, error) {
	var cs ColorSet
	if f.Foreground != nil {
		c, err := parseColor(*f.Foreground)
		if err != nil {
			return ColorSet{}, section + ": foreground", err
		}
		cs.Foreground = &c
	}
	if f.Background != nil {
		c, err := parseColor(*f.Background)
		if err != nil {
			return ColorSet{}, section + ": background", err
		}
		cs.Background = &c
	}
	if f.Border != nil {
		c, err := parseColor(*f.Border)
		if err != nil {
			return ColorSet{}, section + ": border", err
		}
		cs.Border = &c
	}
	return cs, "", nil
}

// parseColor interprets a color written as "#rrggbb", "#rgb", or an SVG color
// name such as "seashell".
func parseColor(s string) (color.NRGBA, error) {
	if hex, ok := strings.CutPrefix(s, "#"); ok {
		if len(hex) == 3 {
			hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
		}
		n, err := strconv.ParseUint(hex, 16, 32)
		if err != nil || len(hex) != 6 {
			return color.NRGBA{}, fmt.Errorf("bad colour %q", s)
		}
		return color.NRGBA{R: uint8(n >> 16), G: uint8(n >> 8), B: uint8(n), A: 0xFF}, nil
	}
	name := strings.ToLower(strings.ReplaceAll(s, " ", ""))
	if c, ok := colornames.Map[name]; ok {
		return color.NRGBA{R: c.R, G: c.G, B: c.B, A: 0xFF}, nil
	}
	return color.NRGBA{}, fmt.Errorf("unknown colour %q", s)
}

// parseSize interprets a byte size given as a non-negative integer (bytes) or a
// string such as "10M", "10MiB", "10MB", "500K", or "0".  Single-letter units
// (K, M, G, T) and IEC units (KiB, MiB, GiB, TiB, or Ki, Mi, Gi, Ti) use powers
// of 1024; SI units (KB, MB, GB, TB) use powers of 1000.  Units are
// case-insensitive, and optional space may separate the number and unit.
func parseSize(v any) (int64, error) {
	switch v := v.(type) {
	case int64:
		if v < 0 {
			return 0, fmt.Errorf("size %d cannot be negative", v)
		}
		return v, nil
	case string:
		return parseSizeString(v)
	default:
		return 0, fmt.Errorf("%v is not a size (want a byte count or a string such as \"10MiB\")", v)
	}
}

func parseSizeString(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("bad size %q", raw)
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("bad size %q", raw)
	}
	intPart := s[:i]
	fracPart := ""
	if i < len(s) && s[i] == '.' {
		i++
		fstart := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == fstart {
			return 0, fmt.Errorf("bad size %q", raw)
		}
		fracPart = s[fstart:i]
	}
	unit := strings.ToLower(strings.TrimSpace(s[i:]))
	var mult uint64
	switch unit {
	case "", "b":
		mult = 1
	case "k", "ki", "kib":
		mult = 1 << 10
	case "m", "mi", "mib":
		mult = 1 << 20
	case "g", "gi", "gib":
		mult = 1 << 30
	case "t", "ti", "tib":
		mult = 1 << 40
	case "kb":
		mult = 1_000
	case "mb":
		mult = 1_000_000
	case "gb":
		mult = 1_000_000_000
	case "tb":
		mult = 1_000_000_000_000
	default:
		return 0, fmt.Errorf("bad size %q", raw)
	}
	if fracPart != "" && mult == 1 {
		return 0, fmt.Errorf("bad size %q", raw)
	}
	whole, err := strconv.ParseUint(intPart, 10, 64)
	if err != nil || whole > uint64(math.MaxInt64)/mult {
		return 0, fmt.Errorf("size %q overflows", raw)
	}
	total := whole * mult
	if fracPart != "" {
		f, err := strconv.ParseFloat("0."+fracPart, 64)
		if err != nil {
			return 0, fmt.Errorf("bad size %q", raw)
		}
		extra := uint64(math.Round(f * float64(mult)))
		if total > uint64(math.MaxInt64)-extra {
			return 0, fmt.Errorf("size %q overflows", raw)
		}
		total += extra
		if total == 0 && strings.ContainsAny(fracPart, "123456789") {
			return 0, fmt.Errorf("size %q is less than 1 byte", raw)
		}
	}
	return int64(total), nil
}
