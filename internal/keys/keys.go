// Package keys defines the editing commands that keys and mouse chords can be
// bound to, and the table of bindings.
//
// The commands and the default chords are those of deadpixi's sam.
package keys

import (
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A Command is an editing action that a key or chord can run.
type Command int

const (
	None           Command = iota // do nothing
	Escape                        // select the text typed since the last command
	ScrollDown                    // scroll forward one window
	ScrollUp                      // scroll back one window
	ScrollDownLine                // scroll forward one line
	ScrollUpLine                  // scroll back one line
	Jump                          // switch between the command window and the last file
	CharRight
	CharLeft
	WordRight
	WordLeft
	LineDown
	LineUp
	SelectCharRight
	SelectCharLeft
	SelectLineDown
	SelectLineUp
	DelWord    // delete the word before the cursor
	DelWordFwd // delete the word after the cursor
	DelBol     // delete to the beginning of the line
	DelBS      // delete the character before the cursor
	Del        // delete the character after the cursor
	Snarf
	Cut
	Paste
	Exchange // exchange the snarf buffer with the system clipboard
	Eol
	Bol
	Tab      // insert a tab, or spaces if the file expands tabs
	Send     // send the selection (or token around cursor) to the command or shell window
	SendText // type the argument in the command window
	Cmd      // run the argument as a command without showing it
	Look     // search for the selected text
	Search   // search for the last regular expression
	Write
	Open      // open the file or address that the selection names
	Complete  // complete the file name before the cursor
	ZoomIn    // increase the font size
	ZoomOut   // decrease the font size
	ZoomReset // reset the font size to the configured size
	Menu2     // open the button 2 editing menu
	Menu3     // open the button 3 window and file menu
	NextWin   // focus the next open window
	PrevWin   // focus the previous open window
	Interrupt // interrupt a busy command or send SIGINT to the current shell window
	EOF       // send EOF to the current shell window
	Suspend   // suspend the editor in text mode (SIGTSTP)
	Redraw    // clear and redraw the screen in text mode
	numCommands
)

var commandNames = [numCommands]string{
	None:            "none",
	Escape:          "escape",
	ScrollDown:      "scrolldown",
	ScrollUp:        "scrollup",
	ScrollDownLine:  "scrolldownline",
	ScrollUpLine:    "scrollupline",
	Jump:            "jump",
	CharRight:       "charright",
	CharLeft:        "charleft",
	WordRight:       "wordright",
	WordLeft:        "wordleft",
	LineDown:        "linedown",
	LineUp:          "lineup",
	SelectCharRight: "selectcharright",
	SelectCharLeft:  "selectcharleft",
	SelectLineDown:  "selectlinedown",
	SelectLineUp:    "selectlineup",
	DelWord:         "delword",
	DelWordFwd:      "delwordfwd",
	DelBol:          "delbol",
	DelBS:           "delbs",
	Del:             "del",
	Snarf:           "snarf",
	Cut:             "cut",
	Paste:           "paste",
	Exchange:        "exchange",
	Eol:             "eol",
	Bol:             "bol",
	Tab:             "tab",
	Send:            "send",
	SendText:        "sendtext",
	Cmd:             "cmd",
	Look:            "look",
	Search:          "search",
	Write:           "write",
	Open:            "open",
	Complete:        "complete",
	ZoomIn:          "zoomin",
	ZoomOut:         "zoomout",
	ZoomReset:       "zoomreset",
	Menu2:           "menu2",
	Menu3:           "menu3",
	NextWin:         "nextwin",
	PrevWin:         "prevwin",
	Interrupt:       "interrupt",
	EOF:             "eof",
	Suspend:         "suspend",
	Redraw:          "redraw",
}

func (c Command) String() string {
	if 0 <= c && c < numCommands {
		return commandNames[c]
	}
	return fmt.Sprintf("Command(%d)", int(c))
}

// ParseCommand returns the command with the given name.  SendText and Cmd take
// an argument and are not accepted here; see Action.
func ParseCommand(name string) (Command, bool) {
	for c, n := range commandNames {
		if n == name && Command(c) != SendText && Command(c) != Cmd {
			return Command(c), true
		}
	}
	return None, false
}

// An Action is what a binding does: run a command, or insert a rune.
type Action struct {
	Command Command
	Arg     string // the text for SendText and Cmd
	Raw     rune   // if not zero, insert this rune instead of running Command
}

// A Mod is a set of modifier keys.
type Mod uint8

const (
	Ctrl Mod = 1 << iota
	Alt
	Shift
)

// ParseMods parses a set of modifier keys written as names joined by "-", such
// as "C", "C-S", or "A-C".  The modifiers are C (Control), A (Alt), and S
// (Shift).  The empty string is no modifiers.
func ParseMods(s string) (Mod, error) {
	if s == "" {
		return 0, nil
	}
	var m Mod
	for part := range strings.SplitSeq(s, "-") {
		switch part {
		case "C":
			m |= Ctrl
		case "A":
			m |= Alt
		case "S":
			m |= Shift
		default:
			return 0, fmt.Errorf("bad modifiers %q: unknown modifier %q", s, part)
		}
	}
	return m, nil
}

func (m Mod) String() string {
	var parts []string
	if m&Ctrl != 0 {
		parts = append(parts, "C")
	}
	if m&Alt != 0 {
		parts = append(parts, "A")
	}
	if m&Shift != 0 {
		parts = append(parts, "S")
	}
	return strings.Join(parts, "-")
}

// A Key is a key press with its modifiers.  Name is an upper-case letter, a
// digit or punctuation mark, or one of the names in keyNames.
type Key struct {
	Mods Mod
	Name string
}

// keyNames are the named keys, in the spelling used by configuration files.
var keyNames = []string{
	"Escape", "Return", "Tab", "Space", "Backspace", "Delete",
	"Up", "Down", "Left", "Right", "Home", "End", "PageUp", "PageDown",
	"F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11", "F12",
}

// ParseKey parses a key written as modifiers and a key name joined by "-", such
// as "C-a", "C-S-s", or "Escape".  The modifiers are C (Control), A (Alt), and
// S (Shift).  Letters may be given in either case.
func ParseKey(s string) (Key, error) {
	var k Key
	rest := s
	for len(rest) > 2 && rest[1] == '-' {
		switch rest[0] {
		case 'C':
			k.Mods |= Ctrl
		case 'A':
			k.Mods |= Alt
		case 'S':
			k.Mods |= Shift
		default:
			return Key{}, fmt.Errorf("bad key %q: unknown modifier %q", s, rest[:1])
		}
		rest = rest[2:]
	}
	for _, name := range keyNames {
		if strings.EqualFold(rest, name) {
			k.Name = name
			return k, nil
		}
	}
	r, size := utf8.DecodeRuneInString(rest)
	if size == 0 || size != len(rest) || unicode.IsSpace(r) || unicode.IsControl(r) {
		return Key{}, fmt.Errorf("bad key %q: unknown key name %q", s, rest)
	}
	k.Name = string(unicode.ToUpper(r))
	return k, nil
}

func (k Key) String() string {
	var b strings.Builder
	if k.Mods&Ctrl != 0 {
		b.WriteString("C-")
	}
	if k.Mods&Alt != 0 {
		b.WriteString("A-")
	}
	if k.Mods&Shift != 0 {
		b.WriteString("S-")
	}
	b.WriteString(k.Name)
	return b.String()
}

// Mouse buttons, as bits of a button state.  Buttons 4 and 5 are the wheel
// turning up and down.
const (
	B1 = 1 << iota
	B2
	B3
	B4
	B5
)

// A Target says which window a chord's command applies to.
type Target int

const (
	Current Target = iota // the current window
	Mouse                 // the window under the pointer
)

// A Chord runs an action when the set of held mouse buttons changes from From
// to To while Mods are held.
type Chord struct {
	Mods     Mod
	From, To int
	Action   Action
	Target   Target
}

// ParseButtons parses a set of buttons written as digits, such as "12" for
// buttons 1 and 2 held together.  The empty string is no buttons.
func ParseButtons(s string) (int, error) {
	b := 0
	for _, r := range s {
		if r < '1' || r > '5' {
			return 0, fmt.Errorf("bad buttons %q: buttons are numbered 1 to 5", s)
		}
		b |= 1 << (r - '1')
	}
	return b, nil
}

// A Table holds key bindings and mouse chords.
type Table struct {
	keys   map[Key]Action
	chords []Chord
}

// NewTable returns a table with no bindings.
func NewTable() *Table {
	return &Table{keys: make(map[Key]Action)}
}

// Bind binds a key, replacing any earlier binding for it.
func (t *Table) Bind(k Key, a Action) { t.keys[k] = a }

// Unbind removes the binding for a key, so that it types its character.
func (t *Table) Unbind(k Key) { delete(t.keys, k) }

// Lookup returns the action bound to a key.
func (t *Table) Lookup(k Key) (Action, bool) {
	a, ok := t.keys[k]
	return a, ok
}

// Keys returns the keys that have bindings, in no particular order.
func (t *Table) Keys() iter.Seq[Key] { return maps.Keys(t.keys) }

// BindChord adds a chord, replacing any earlier chord for the same modifiers
// and change of buttons.
func (t *Table) BindChord(c Chord) {
	for i := range t.chords {
		if t.chords[i].Mods == c.Mods && t.chords[i].From == c.From && t.chords[i].To == c.To {
			t.chords[i] = c
			return
		}
	}
	t.chords = append(t.chords, c)
}

// UnbindChord removes the chord for the given modifiers and change of buttons.
func (t *Table) UnbindChord(mods Mod, from, to int) {
	for i := range t.chords {
		if t.chords[i].Mods == mods && t.chords[i].From == from && t.chords[i].To == to {
			t.chords = slices.Delete(t.chords, i, i+1)
			return
		}
	}
}

// Chord returns the chord for a change of buttons with the given modifiers.
// An exact modifier match takes precedence; if none is bound and mods is
// non-zero, it falls back to an unmodified chord for the same button change.
func (t *Table) Chord(mods Mod, from, to int) (Chord, bool) {
	if mods != 0 {
		for _, c := range t.chords {
			if c.Mods == mods && c.From == from && c.To == to {
				return c, true
			}
		}
	}
	for _, c := range t.chords {
		if c.Mods == 0 && c.From == from && c.To == to {
			return c, true
		}
	}
	return Chord{}, false
}

// Chords returns the chords that have bindings.
func (t *Table) Chords() iter.Seq[Chord] { return slices.Values(t.chords) }

// Default returns the built-in bindings.
func Default() *Table {
	t := NewTable()
	cmd := func(key string, c Command) {
		k, err := ParseKey(key)
		if err != nil {
			panic(err)
		}
		t.Bind(k, Action{Command: c})
	}
	cmdArg := func(key string, c Command, arg string) {
		k, err := ParseKey(key)
		if err != nil {
			panic(err)
		}
		t.Bind(k, Action{Command: c, Arg: arg})
	}
	raw := func(key string, r rune) {
		k, err := ParseKey(key)
		if err != nil {
			panic(err)
		}
		t.Bind(k, Action{Raw: r})
	}

	// Movement.
	cmd("Up", LineUp)
	cmd("Down", LineDown)
	cmd("Left", CharLeft)
	cmd("Right", CharRight)
	cmd("S-Up", SelectLineUp)
	cmd("S-Down", SelectLineDown)
	cmd("S-Left", SelectCharLeft)
	cmd("S-Right", SelectCharRight)
	cmd("Home", Bol)
	cmd("End", Eol)
	cmd("PageUp", ScrollUp)
	cmd("PageDown", ScrollDown)
	cmd("C-a", Bol)
	cmd("C-e", Eol)
	cmd("C-k", Jump)
	cmdArg("A-Left", Cmd, "j")
	cmdArg("A-Right", Cmd, "j-")

	// Deletion.
	cmd("Backspace", DelBS)
	cmd("Delete", Del)
	cmd("C-h", DelBS)
	cmd("C-w", DelWord)
	cmd("C-Backspace", DelWord)
	cmd("C-u", DelBol)

	// Insertion.
	cmd("Tab", Tab)
	cmd("C-f", Complete)
	raw("C-Tab", '\t')
	raw("Return", '\n')
	raw("C-j", '\n')
	cmd("Escape", Escape)

	// The snarf buffer and files.
	cmd("C-x", Cut)
	cmd("C-c", Snarf)
	cmd("C-v", Paste)
	cmd("C-q", Exchange)
	cmd("C-s", Write)

	// Undo.
	cmdArg("C-z", Cmd, "u")
	cmdArg("C-y", Cmd, "u-")
	cmdArg("C-S-z", Cmd, "u-")

	// Display.
	cmd("C-+", ZoomIn)
	cmd("C-=", ZoomIn)
	cmd("C--", ZoomOut)
	cmd("C-0", ZoomReset)
	cmd("C-l", Redraw)

	// Menus.
	cmd("F2", Menu2)
	cmd("F3", Menu3)

	// Shell windows.
	cmd("C-d", EOF)

	t.BindChord(Chord{From: B1, To: B1 | B2, Action: Action{Command: Cut}})
	t.BindChord(Chord{From: B1, To: B1 | B3, Action: Action{Command: Paste}})
	t.BindChord(Chord{From: B4, To: 0, Action: Action{Command: ScrollUpLine}, Target: Mouse})
	t.BindChord(Chord{From: B5, To: 0, Action: Action{Command: ScrollDownLine}, Target: Mouse})
	t.BindChord(Chord{Mods: Ctrl, From: B4, To: 0, Action: Action{Command: ZoomIn}})
	t.BindChord(Chord{Mods: Ctrl, From: B5, To: 0, Action: Action{Command: ZoomOut}})
	return t
}
