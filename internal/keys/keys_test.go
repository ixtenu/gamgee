package keys

import "testing"

func TestParseKey(t *testing.T) {
	tests := []struct {
		in   string
		want Key
	}{
		{"a", Key{0, "A"}},
		{"C-a", Key{Ctrl, "A"}},
		{"C-S-s", Key{Ctrl | Shift, "S"}},
		{"A-C-x", Key{Ctrl | Alt, "X"}},
		{"Escape", Key{0, "Escape"}},
		{"escape", Key{0, "Escape"}},
		{"C-pagedown", Key{Ctrl, "PageDown"}},
		{"C-Backspace", Key{Ctrl, "Backspace"}},
		{"S-Up", Key{Shift, "Up"}},
		{"F12", Key{0, "F12"}},
		{"C-+", Key{Ctrl, "+"}},
		{"C-=", Key{Ctrl, "="}},
		{"C--", Key{Ctrl, "-"}},
		{"C-0", Key{Ctrl, "0"}},
		{"-", Key{0, "-"}},
		{"C-é", Key{Ctrl, "É"}},
	}
	for _, tt := range tests {
		got, err := ParseKey(tt.in)
		if err != nil {
			t.Errorf("ParseKey(%q): %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("ParseKey(%q) = %v, want %v", tt.in, got, tt.want)
		}
		// The printed form parses back to the same key.
		if back, err := ParseKey(got.String()); err != nil || back != got {
			t.Errorf("ParseKey(%q) = %v, %v; want %v", got.String(), back, err, got)
		}
	}
	for _, in := range []string{"", "X-a", "C-", "C-ab", "Bogus", "C- "} {
		if k, err := ParseKey(in); err == nil {
			t.Errorf("ParseKey(%q) = %v, want an error", in, k)
		}
	}
}

func TestParseMods(t *testing.T) {
	tests := []struct {
		in   string
		want Mod
	}{
		{"", 0},
		{"C", Ctrl},
		{"A", Alt},
		{"S", Shift},
		{"C-S", Ctrl | Shift},
		{"A-C", Ctrl | Alt},
		{"S-A-C", Ctrl | Alt | Shift},
	}
	for _, tt := range tests {
		got, err := ParseMods(tt.in)
		if err != nil {
			t.Errorf("ParseMods(%q): %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("ParseMods(%q) = %v, want %v", tt.in, got, tt.want)
		}
		if back, err := ParseMods(got.String()); err != nil || back != got {
			t.Errorf("ParseMods(%q) = %v, %v; want %v", got.String(), back, err, got)
		}
	}
	for _, in := range []string{"X", "c", "C-", "-C", "C--S", "CS", "C-X"} {
		if m, err := ParseMods(in); err == nil {
			t.Errorf("ParseMods(%q) = %v, want an error", in, m)
		}
	}
}

func TestParseButtons(t *testing.T) {
	tests := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"1", B1},
		{"12", B1 | B2},
		{"31", B1 | B3},
		{"5", B5},
	}
	for _, tt := range tests {
		if got, err := ParseButtons(tt.in); err != nil || got != tt.want {
			t.Errorf("ParseButtons(%q) = %d, %v; want %d", tt.in, got, err, tt.want)
		}
	}
	for _, in := range []string{"0", "6", "a", "1 2"} {
		if b, err := ParseButtons(in); err == nil {
			t.Errorf("ParseButtons(%q) = %d, want an error", in, b)
		}
	}
}

func TestParseCommand(t *testing.T) {
	for c := Command(0); c < numCommands; c++ {
		got, ok := ParseCommand(c.String())
		if c == SendText || c == Cmd {
			if ok {
				t.Errorf("ParseCommand(%q) succeeded; %v needs an argument", c.String(), c)
			}
			continue
		}
		if !ok || got != c {
			t.Errorf("ParseCommand(%q) = %v, %v; want %v", c.String(), got, ok, c)
		}
	}
	if _, ok := ParseCommand("nonesuch"); ok {
		t.Error(`ParseCommand("nonesuch") succeeded`)
	}
}

func TestTable(t *testing.T) {
	tab := Default()
	k, _ := ParseKey("C-a")
	if a, ok := tab.Lookup(k); !ok || a.Command != Bol {
		t.Errorf("default C-a = %v, %v; want bol", a, ok)
	}
	for name, want := range map[string]Command{
		"S-Up":    SelectLineUp,
		"S-Down":  SelectLineDown,
		"S-Left":  SelectCharLeft,
		"S-Right": SelectCharRight,
		"C-+":     ZoomIn,
		"C-=":     ZoomIn,
		"C--":     ZoomOut,
		"C-0":     ZoomReset,
		"C-l":     Redraw,
		"F2":      Menu2,
		"F3":      Menu3,
		"C-d":     EOF,
	} {
		sk, _ := ParseKey(name)
		if a, ok := tab.Lookup(sk); !ok || a.Command != want {
			t.Errorf("default %s = %v, %v; want %v", name, a, ok, want)
		}
	}
	for name, want := range map[string]Action{
		"A-Left":  {Command: Cmd, Arg: "j"},
		"A-Right": {Command: Cmd, Arg: "j-"},
		"C-z":     {Command: Cmd, Arg: "u"},
		"C-y":     {Command: Cmd, Arg: "u-"},
		"C-S-z":   {Command: Cmd, Arg: "u-"},
	} {
		sk, _ := ParseKey(name)
		if a, ok := tab.Lookup(sk); !ok || a != want {
			t.Errorf("default %s = %+v, %v; want %+v", name, a, ok, want)
		}
	}
	for k := range tab.Keys() {
		if a, _ := tab.Lookup(k); a.Command == Suspend || a.Command == Send {
			t.Errorf("%v should not be bound by default (bound to %s)", a.Command, k)
		}
	}
	for c := range tab.Chords() {
		if c.Action.Command == Send {
			t.Errorf("send should not be bound to a default chord (%+v)", c)
		}
	}
	tab.Bind(k, Action{Command: Eol})
	if a, _ := tab.Lookup(k); a.Command != Eol {
		t.Errorf("rebound C-a = %v, want eol", a)
	}
	tab.Unbind(k)
	if _, ok := tab.Lookup(k); ok {
		t.Error("C-a still bound after Unbind")
	}

	if c, ok := tab.Chord(0, B1, B1|B2); !ok || c.Action.Command != Cut {
		t.Errorf("default chord 1 -> 12 = %v, %v; want cut", c, ok)
	}
	if c, ok := tab.Chord(Ctrl, B4, 0); !ok || c.Action.Command != ZoomIn {
		t.Errorf("default chord C + 4 -> none = %v, %v; want zoomin", c, ok)
	}
	if c, ok := tab.Chord(Ctrl, B5, 0); !ok || c.Action.Command != ZoomOut {
		t.Errorf("default chord C + 5 -> none = %v, %v; want zoomout", c, ok)
	}
	// Unbound modifier falls back to the unmodified chord for the same
	// button transition.
	if c, ok := tab.Chord(Alt, B4, 0); !ok || c.Action.Command != ScrollUpLine {
		t.Errorf("fallback chord A + 4 -> none = %v, %v; want scrollupline", c, ok)
	}
	// Binding a modified chord leaves the unmodified chord intact and takes
	// precedence when that modifier is held.
	tab.BindChord(Chord{Mods: Ctrl, From: B1, To: B1 | B2, Action: Action{Command: Snarf}})
	if c, _ := tab.Chord(Ctrl, B1, B1|B2); c.Action.Command != Snarf {
		t.Errorf("modified chord C + 1 -> 12 = %v, want snarf", c)
	}
	if c, _ := tab.Chord(0, B1, B1|B2); c.Action.Command != Cut {
		t.Errorf("unmodified chord 1 -> 12 = %v, want cut", c)
	}
	// Binding Command: None for a modifier suppresses fallback.
	tab.BindChord(Chord{Mods: Ctrl, From: B4, To: 0, Action: Action{Command: None}})
	if c, ok := tab.Chord(Ctrl, B4, 0); !ok || c.Action.Command != None {
		t.Errorf("suppressed chord C + 4 -> none = %v, %v; want none", c, ok)
	}
	// UnbindChord removes the modified chord so lookup falls back again.
	tab.UnbindChord(Ctrl, B4, 0)
	if c, ok := tab.Chord(Ctrl, B4, 0); !ok || c.Action.Command != ScrollUpLine {
		t.Errorf("unbound chord C + 4 -> none = %v, %v; want fallback scrollupline", c, ok)
	}
	tab.BindChord(Chord{From: B1, To: B1 | B2, Action: Action{Command: Snarf}})
	if c, _ := tab.Chord(0, B1, B1|B2); c.Action.Command != Snarf {
		t.Errorf("rebound chord = %v, want snarf", c)
	}
	if _, ok := tab.Chord(0, B2, B3); ok {
		t.Error("found a chord that was never bound")
	}
}
