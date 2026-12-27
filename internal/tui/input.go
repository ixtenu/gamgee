package tui

import (
	"fmt"
	"image"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v3"

	"github.com/ixtenu/gamgee/internal/keys"
)

func (u *ui) handleEvent(ev tcell.Event, stopClipTimer func()) error {
	if u.logw != nil {
		fmt.Fprintf(u.logw, "gamgee: input: %T %+v\n", ev, ev)
	}
	switch e := ev.(type) {
	case *tcell.EventResize:
		// Prefer the TTY's current size when available: tcell posts
		// EventResize asynchronously, so older resize events (or a
		// stale CSI 18t reply after Resume) can arrive out of order.
		w, h := e.Size()
		sz := image.Pt(max(w, 1), max(h, 1))
		if tty, ok := u.screen.Tty(); ok && tty != nil {
			if ws, err := tty.WindowSize(); err == nil && ws.Width > 0 && ws.Height > 0 {
				sz = image.Pt(ws.Width, ws.Height)
			}
		}
		if sz != u.size {
			u.size = sz
			u.term.Resize(image.Rectangle{Max: sz})
		}
		u.needSync = true

	case *tcell.EventFocus:
		if e.Focused && !u.focused {
			u.checkDisk = true
		}
		u.focused = e.Focused

	case *tcell.EventPaste:
		if e.Start() {
			u.pasting = true
			u.pasteEatLF = false
			u.pasteEndMatch = 0
			u.pasteBuf.Reset()
		} else if u.pasting {
			u.flushPasteEndPartial()
			u.finishPaste()
		}

	case *tcell.EventClipboard:
		stopClipTimer()
		if u.clipWaiting {
			u.clipWaiting = false
			u.clipReadDead = false
			u.term.Clipboard(e.Data())
		}

	case *tcell.EventKey:
		u.handleKey(e)

	case *tcell.EventMouse:
		u.handleMouse(e)

	case *tcell.EventError:
		if e.Unwrap() == nil {
			return fmt.Errorf("terminal input error")
		}
		return fmt.Errorf("terminal input: %w", e)
	}
	return nil
}

func tcellMods(m tcell.ModMask) keys.Mod {
	var mods keys.Mod
	if m&tcell.ModCtrl != 0 {
		mods |= keys.Ctrl
	}
	if m&tcell.ModAlt != 0 {
		mods |= keys.Alt
	}
	if m&tcell.ModShift != 0 {
		mods |= keys.Shift
	}
	return mods
}

var keyNames = map[tcell.Key]string{
	tcell.KeyLeft:      "Left",
	tcell.KeyRight:     "Right",
	tcell.KeyUp:        "Up",
	tcell.KeyDown:      "Down",
	tcell.KeyHome:      "Home",
	tcell.KeyEnd:       "End",
	tcell.KeyPgUp:      "PageUp",
	tcell.KeyPgDn:      "PageDown",
	tcell.KeyEnter:     "Return",
	tcell.KeyEscape:    "Escape",
	tcell.KeyBackspace: "Backspace",
	tcell.KeyDelete:    "Delete",
	tcell.KeyTab:       "Tab",
	tcell.KeyF1:        "F1",
	tcell.KeyF2:        "F2",
	tcell.KeyF3:        "F3",
	tcell.KeyF4:        "F4",
	tcell.KeyF5:        "F5",
	tcell.KeyF6:        "F6",
	tcell.KeyF7:        "F7",
	tcell.KeyF8:        "F8",
	tcell.KeyF9:        "F9",
	tcell.KeyF10:       "F10",
	tcell.KeyF11:       "F11",
	tcell.KeyF12:       "F12",
}

func resolveKey(e *tcell.EventKey) (k keys.Key, named, ok bool) {
	if e.Modifiers()&(tcell.ModMeta|tcell.ModHyper) != 0 {
		return keys.Key{}, false, false
	}
	mods := tcellMods(e.Modifiers())
	tk := e.Key()
	switch tk {
	case tcell.KeyShift, tcell.KeyCtrl, tcell.KeyAlt, tcell.KeyMeta, tcell.KeyHyper,
		tcell.KeyCapsLock, tcell.KeyScrollLock, tcell.KeyNumLock:
		return keys.Key{}, false, false
	case tcell.KeyBacktab:
		return keys.Key{Mods: mods | keys.Shift, Name: "Tab"}, true, true
	case tcell.KeyLF:
		return keys.Key{Mods: mods | keys.Ctrl, Name: "J"}, false, true
	case tcell.KeyNUL:
		return keys.Key{Mods: mods | keys.Ctrl, Name: "Space"}, true, true
	}
	if name, found := keyNames[tk]; found {
		return keys.Key{Mods: mods, Name: name}, true, true
	}
	if tk >= tcell.KeyCtrlA && tk <= tcell.KeyCtrlZ {
		name := string(rune('A' + (tk - tcell.KeyCtrlA)))
		return keys.Key{Mods: mods | keys.Ctrl, Name: name}, false, true
	}
	if tk >= tcell.KeySOH && tk <= tcell.KeySUB {
		name := string(rune('A' + (tk - tcell.KeySOH)))
		return keys.Key{Mods: mods | keys.Ctrl, Name: name}, false, true
	}
	if tk == tcell.KeyRune {
		s := e.Str()
		if s == " " {
			return keys.Key{Mods: mods, Name: "Space"}, true, true
		}
		rs := []rune(s)
		if len(rs) != 1 || unicode.IsSpace(rs[0]) || unicode.IsControl(rs[0]) {
			return keys.Key{}, false, false
		}
		return keys.Key{Mods: mods, Name: string(unicode.ToUpper(rs[0]))}, false, true
	}
	return keys.Key{}, false, false
}

func (u *ui) handleKey(e *tcell.EventKey) {
	if !e.Pressed() {
		return
	}
	if u.pasting {
		u.handlePasteKey(e)
		return
	}

	k, named, ok := resolveKey(e)
	if ok {
		bound := u.term.KeyBound(k)
		if !bound && k.Mods&keys.Shift != 0 && !named {
			rs := []rune(k.Name)
			if len(rs) == 1 && !unicode.IsLetter(rs[0]) {
				// Shift+/ produces "?" with ModShift; match a
				// binding written without the redundant Shift.
				alt := k
				alt.Mods &^= keys.Shift
				if u.term.KeyBound(alt) {
					k = alt
					bound = true
				}
			}
		}
		if bound {
			u.term.Key(k)
			return
		}
	}
	if e.Key() == tcell.KeyRune && e.Str() != "" &&
		e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt|tcell.ModMeta|tcell.ModHyper) == 0 {
		u.term.Type(e.Str())
	}
}

const tuiPasteEnd = "[201~"

func (u *ui) flushPasteEndPartial() {
	if u.pasteEndMatch > 1 {
		u.pasteBuf.WriteString(tuiPasteEnd[:u.pasteEndMatch-1])
	}
	u.pasteEndMatch = 0
}

func (u *ui) finishPaste() {
	u.pasting = false
	u.pasteEatLF = false
	u.pasteEndMatch = 0
	if u.pasteBuf.Len() > 0 {
		u.term.PasteText(u.pasteBuf.String())
		u.pasteBuf.Reset()
	}
}

func (u *ui) handlePasteKey(e *tcell.EventKey) {
	// If tcell's escape timer split ESC [201~ into KeyEscape (or Alt+[)
	// followed by literal runes, recognize the split end marker so pasting
	// does not stay stuck forever.
	if e.Key() == tcell.KeyEscape && e.Modifiers() == tcell.ModNone {
		u.pasteEatLF = false
		u.flushPasteEndPartial()
		u.pasteEndMatch = 1
		return
	}
	if e.Key() == tcell.KeyRune && e.Modifiers() == tcell.ModAlt && e.Str() == "[" {
		u.pasteEatLF = false
		u.flushPasteEndPartial()
		u.pasteEndMatch = 2
		return
	}
	if u.pasteEndMatch > 0 {
		if e.Key() == tcell.KeyRune && e.Modifiers() == tcell.ModNone &&
			e.Str() == tuiPasteEnd[u.pasteEndMatch-1:u.pasteEndMatch] {
			u.pasteEndMatch++
			if u.pasteEndMatch == len(tuiPasteEnd)+1 {
				u.finishPaste()
			}
			return
		}
		u.flushPasteEndPartial()
	}

	eatLF := u.pasteEatLF
	u.pasteEatLF = false
	switch e.Key() {
	case tcell.KeyEnter:
		u.pasteBuf.WriteByte('\n')
		u.pasteEatLF = true
	case tcell.KeyLF, tcell.KeyCtrlJ:
		if !eatLF {
			u.pasteBuf.WriteByte('\n')
		}
	case tcell.KeyTab:
		u.pasteBuf.WriteByte('\t')
	case tcell.KeyRune:
		u.pasteBuf.WriteString(e.Str())
	}
}

func (u *ui) handleMouse(e *tcell.EventMouse) {
	x, y := e.Position()
	pt := image.Pt(x, y)
	var msec uint32 = 1
	if d := e.When().Sub(u.startTime); d > 0 {
		msec = uint32(d/time.Millisecond) + 1
	}
	mods := tcellMods(e.Modifiers())
	bm := e.Buttons()
	b := 0
	if bm&tcell.ButtonPrimary != 0 {
		b |= keys.B1
	}
	if bm&tcell.ButtonMiddle != 0 {
		b |= keys.B2
	}
	if bm&tcell.ButtonSecondary != 0 {
		// Shift turns the right button into the middle one if the
		// terminal emulator delivers Shift+Right-Click.
		if e.Modifiers()&tcell.ModShift != 0 {
			b |= keys.B2
			mods &^= keys.Shift
		} else {
			b |= keys.B3
		}
	}
	if bm&(tcell.WheelUp|tcell.WheelDown) != 0 {
		btn := keys.B5
		if bm&tcell.WheelUp != 0 {
			btn = keys.B4
		}
		n := 1
		if u.term.WheelScrolls(mods, b, btn) {
			n = u.wheelLines()
		}
		for range n {
			u.term.Mouse(pt, b|btn, mods, msec)
			u.term.Mouse(pt, b, mods, msec)
		}
		return
	}
	u.term.Mouse(pt, b, mods, msec)
}
