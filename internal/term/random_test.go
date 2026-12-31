package term_test

import (
	"flag"
	"fmt"
	"image"
	"math/rand/v2"
	"os"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/keys"
	"github.com/ixtenu/gamgee/internal/term"
)

var (
	randomSeeds  = flag.Int("random-seeds", 200, "how many sequences TestRandomInput tries")
	randomEvents = flag.Int("random-events", 1000, "how many events are in each")
)

// TestRandomInput throws random mouse and keyboard input at a terminal joined
// to a real host and checks that nothing panics, that the two never fall out of
// step, and that the host is still answering at the end.  It is not looking for
// wrong results, only for input that breaks the editor.
//
// What is typed can end up in the command window and be run, so it is drawn
// from characters that cannot start a shell command or name a file outside the
// test's directory.
func TestRandomInput(t *testing.T) {
	seeds, events := *randomSeeds, *randomEvents
	alphabet := []rune("abcdefxyz  ,.;:(){}0123\t\n\n")
	boundKeys := []string{
		"Up", "Down", "Left", "Right", "S-Up", "S-Down", "S-Left", "S-Right",
		"C-Left", "C-Right", "C-Delete",
		"Home", "End", "PageUp", "PageDown",
		"Backspace", "Delete", "Tab", "Escape", "C-a", "C-e", "C-k", "C-l", "C-h",
		"C-w", "C-u", "C-x", "C-c", "C-v", "C-q", "C-Backspace", "C-Tab", "C-f",
		"C-z", "C-y", "C-S-z",
		"C-+", "C-=", "C--", "C-0", "A-Left", "A-Right", "A-Return",
		"F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11", "F12",
		"Return", "Space", "S-Tab", "A-Up", "A-Down", "C-Up", "C-Down",
	}
	tab := keys.Default()
	for name, cmd := range map[string]keys.Command{
		"C-Left":   keys.WordLeft,
		"C-Right":  keys.WordRight,
		"C-Delete": keys.DelWordFwd,
		"A-Return": keys.Send,
		"F9":       keys.Menu2,
		"F10":      keys.Menu3,
		"F11":      keys.NextWin,
		"F12":      keys.PrevWin,
	} {
		k, err := keys.ParseKey(name)
		if err != nil {
			t.Fatal(err)
		}
		tab.Bind(k, keys.Action{Command: cmd})
	}
	tab.BindChord(keys.Chord{
		Mods:   keys.Alt,
		From:   0,
		To:     keys.B2,
		Action: keys.Action{Command: keys.Send},
		Target: keys.Mouse,
	})
	for name, cmd := range map[string]string{
		"F1": "u",
		"F2": "=",
		"F3": "a\nx\n.",
		"F4": "999d",
		"F5": "{",
		"F6": "C",
		"F7": "S sess.toml",
		"F8": "L sess.toml",
	} {
		k, err := keys.ParseKey(name)
		if err != nil {
			t.Fatal(err)
		}
		tab.Bind(k, keys.Action{Command: keys.Cmd, Arg: cmd})
	}
	var text strings.Builder
	for i := range 80 {
		fmt.Fprintf(&text, "line %d of the file, with\ta tab and (some brackets)\n", i)
	}
	for seed := range uint64(seeds) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			t.Setenv("HOME", dir)
			for _, name := range []string{"a.txt", "b.txt"} {
				if err := os.WriteFile(name, []byte(text.String()), 0o666); err != nil {
					t.Fatal(err)
				}
			}
			rng := rand.New(rand.NewPCG(seed, 1))
			var reloadSeq atomic.Int64
			var reloadPending bool
			var zoomPending bool
			var s *session
			s = &session{
				t:                 t,
				size:              image.Pt(50, 24),
				msec:              1000,
				keys:              tab,
				focusFollowsMouse: seed%2 == 1,
				reloadConfig: func() (core.HostConfig, error) {
					n := reloadSeq.Add(1)
					w := 4
					if n%2 == 0 {
						w = 8
					}
					exp := n%2 == 1
					return core.HostConfig{Options: core.OptionSet{Tab: &w, Expand: &exp}}, nil
				},
				onReload: func() {
					reloadPending = true
				},
				onZoom: func(int) {
					zoomPending = true
				},
				onRedraw: func() {},
			}
			var log []string
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("the events of seed %d:\n%s", seed, strings.Join(log, "\n"))
				}
			})
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("panic: %v\n%s", r, debug.Stack())
				}
			}()
			s.start([]string{"a.txt", "b.txt"})
			defer s.stop()

			buttons := 0
			point := func() image.Point {
				// A little beyond the screen on every side.
				return image.Pt(rng.IntN(s.size.X+4)-2, rng.IntN(s.size.Y+4)-2)
			}
			randMods := func() keys.Mod {
				switch rng.IntN(4) {
				case 1:
					return keys.Ctrl
				case 2:
					return keys.Alt
				case 3:
					return keys.Shift
				default:
					return 0
				}
			}
			pt := point()
			for range events {
				if s.link.Finished() {
					return // a random command told the host to quit
				}
				switch n := rng.IntN(100); {
				case n < 30: // move
					pt = point()
					log = append(log, fmt.Sprintf("mouse %d %d %d", pt.X, pt.Y, buttons))
					s.mouse(pt, buttons)
				case n < 60: // press or release one button
					buttons ^= 1 << rng.IntN(3)
					mods := randMods()
					log = append(log, fmt.Sprintf("mouse %d %d %d %s", pt.X, pt.Y, buttons, mods))
					s.mouseMod(pt, buttons, mods)
				case n < 65: // the wheel
					b := keys.B4 << rng.IntN(2)
					mods := randMods()
					log = append(log, fmt.Sprintf("wheel %d %s", b, mods))
					s.mouseMod(pt, buttons|b, mods)
					s.mouseMod(pt, buttons, mods)
				case n < 70: // time passes with the mouse still
					k := 1 + rng.IntN(5)
					log = append(log, fmt.Sprintf("tick %d", k))
					for range k {
						s.msec += uint32(term.TickInterval / time.Millisecond)
						if s.term.Ticking() {
							s.term.Tick()
							s.settle()
						}
					}
				case n < 85:
					r := alphabet[rng.IntN(len(alphabet))]
					log = append(log, fmt.Sprintf("type %q", r))
					s.term.Type(string(r))
					s.settle()
				case n < 96:
					name := boundKeys[rng.IntN(len(boundKeys))]
					k, err := keys.ParseKey(name)
					if err != nil {
						t.Fatal(err)
					}
					log = append(log, "key "+name)
					s.term.Key(k)
					s.settle()
				case n < 97: // as when open fails
					log = append(log, "message")
					s.term.Message("?open: nothing.c: no such file")
					s.settle()
				case n < 98:
					s.size = image.Pt(20+rng.IntN(60), 6+rng.IntN(30))
					log = append(log, fmt.Sprintf("resize %d %d", s.size.X, s.size.Y))
					s.term.Resize(image.Rectangle{Max: s.size})
					s.settle()
				case n < 99:
					log = append(log, "focus")
					s.term.CheckDisk()
					s.settle()
				default:
					s.msec += 2000 // long enough to separate two clicks
				}
				// Building the scene walks every window's
				// layout.
				if reloadPending {
					reloadPending = false
					s.term.SetFocusFollowsMouse(reloadSeq.Load()%2 == 1)
				}
				if zoomPending {
					zoomPending = false
					s.term.SetMetrics(term.CellMetrics)
					s.settle()
				}
				s.term.Scene()
				if msg := s.term.CheckInvariants(); msg != "" {
					t.Fatal(msg)
				}
			}
			// Dismiss any keyboard mode, let go of the mouse, and
			// see that the host still answers.
			s.term.Key(keys.Key{Name: "Escape"})
			s.mouse(pt, 0)
			s.mouse(image.Pt(-5, -5), 0)
		})
	}
}
