// Package lineedit provides interactive readline-style line editing for
// Gamgee's line-editor mode (-d) when attached to a terminal.
//
// The terminal enters raw mode only for the duration of ReadLine and is
// restored to its original cooked mode before each line is returned, so
// command output, diagnostics, and shell commands keep standard terminal
// behavior.
package lineedit

import (
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ixtenu/gamgee/internal/frame"
)

// ErrInterrupt is returned by ReadLine when the user cancels input with
// Control-C.
var ErrInterrupt = errors.New("interrupt")

// ErrStopped is returned by ReadLine when the stop channel passed to SetStop
// is closed or the terminal hangs up.
var ErrStopped = errors.New("stopped")

const (
	defaultCols = 80
	maxHistory  = 1000
)

type killDir int

const (
	killNone killDir = iota
	killFwd
	killBwd
)

type ttyBackend interface {
	enterRaw() error
	leaveRaw()
	width() int
	poll(timeout time.Duration) error
	suspend(before func()) (bool, error)
	setStop(stop <-chan struct{})
	close() error
}

// Editor reads interactive lines with emacs/readline keybindings and
// session-only in-memory history.
type Editor struct {
	in   io.Reader
	out  io.Writer
	tty  ttyBackend
	idle func(timedOut bool) time.Duration

	cols       int
	history    []string
	killBuf    []rune
	lastKill   killDir
	lastSearch string

	// Input buffering across ReadLine calls so typeahead and multi-line
	// pastes never lose bytes.
	pending        []byte
	pasting        bool
	eatLF          bool
	pasteMatch     int
	pendingResize  bool
	pendingResumed bool

	// Display state for the line currently being edited.
	prevCurRow int
	prevCurCol int
	prevEndRow int
	prevEndCol int
	wrapped    bool
}

// New creates a line editor reading from in and writing terminal updates to
// out.  Both files should be terminals (IsTerminal).  Call Close when done to
// release the internal signal pipe.
func New(in, out *os.File) *Editor {
	tty := newUnixTTY(in, out)
	cols := defaultCols
	if tty != nil {
		if w := tty.width(); w > 0 {
			cols = w
		}
	}
	return &Editor{
		in:   in,
		out:  out,
		tty:  tty,
		cols: cols,
	}
}

// newStreamEditor creates an Editor over arbitrary streams for testing.
func newStreamEditor(in io.Reader, out io.Writer, cols int) *Editor {
	if cols <= 0 {
		cols = defaultCols
	}
	return &Editor{
		in:   in,
		out:  out,
		cols: cols,
	}
}

// Close releases any OS resources held by the editor.
func (e *Editor) Close() error {
	if e.tty != nil {
		return e.tty.close()
	}
	return nil
}

// SetStop configures a channel whose closure interrupts ReadLine and returns
// ErrStopped after restoring cooked mode.  When a non-nil stop channel is set,
// the caller owns termination signals (SIGHUP, SIGTERM, and SIGINT) and the
// editor watches only SIGWINCH and stop.
func (e *Editor) SetStop(stop <-chan struct{}) {
	if e.tty != nil {
		e.tty.setStop(stop)
	}
}

// SetIdle configures a callback invoked while ReadLine waits for terminal
// input.  timedOut is true when the previous wait expired without input.  The
// callback returns how long to wait before being called again, or a negative
// duration to wait indefinitely.
func (e *Editor) SetIdle(fn func(timedOut bool) time.Duration) {
	e.idle = fn
}

// ReadLine reads one interactively edited line (without a trailing newline).
// It returns io.EOF on Control-D on an empty line or underlying EOF, and
// ErrInterrupt on Control-C.  When recordHistory is true, a non-empty submitted
// line is appended to the in-memory history.
func (e *Editor) ReadLine(recordHistory bool) (string, error) {
	if e.tty != nil {
		if err := e.tty.enterRaw(); err != nil {
			return "", err
		}
		defer e.tty.leaveRaw()
		if w := e.tty.width(); w > 0 {
			e.cols = w
		}
	}

	e.resetDisplay()
	e.lastKill = killNone

	var (
		buf       []rune
		cursor    int
		histIdx   = len(e.history)
		histEdits = make(map[int][]rune)

		searching     bool
		searchForward bool
		searchQuery   []rune
		searchIdx     int
		searchMatched bool
		savedBuf      []rune
		savedCursor   int
		savedHistIdx  int
	)

	searchPrefix := func() string {
		var label string
		switch {
		case searchForward && searchMatched:
			label = "(i-search)"
		case searchForward:
			label = "(failed i-search)"
		case searchMatched:
			label = "(reverse-i-search)"
		default:
			label = "(failed reverse-i-search)"
		}
		return label + "'" + string(searchQuery) + "': "
	}

	redrawCurrent := func() {
		if searching {
			e.redraw(searchPrefix(), buf, cursor)
		} else {
			e.redraw("", buf, cursor)
		}
	}

	handleResize := func() {
		oldCols := e.cols
		if e.tty != nil {
			if w := e.tty.width(); w > 0 {
				e.cols = w
			}
		}
		if e.cols != oldCols {
			prefix := ""
			if searching {
				prefix = searchPrefix()
			}
			lay := layoutLine(prefix, buf, cursor, e.cols)
			if e.wrapped || e.prevEndRow > 0 || lay.endRow > 0 || lay.exactEndFill {
				_, _ = e.out.Write([]byte("\r\n"))
				e.resetDisplay()
			}
		}
		redrawCurrent()
	}

	runSearch := func(start int, forward bool) bool {
		q := string(searchQuery)
		if q == "" {
			return false
		}
		if forward {
			for i := max(start, 0); i < len(e.history); i++ {
				if idx := strings.Index(e.history[i], q); idx >= 0 {
					searchIdx = i
					buf = []rune(e.history[i])
					cursor = utf8.RuneCountInString(e.history[i][:idx])
					histIdx = i
					return true
				}
			}
			return false
		}
		for i := min(start, len(e.history)-1); i >= 0; i-- {
			if idx := strings.Index(e.history[i], q); idx >= 0 {
				searchIdx = i
				buf = []rune(e.history[i])
				cursor = utf8.RuneCountInString(e.history[i][:idx])
				histIdx = i
				return true
			}
		}
		return false
	}

	exitSearch := func(restore bool) {
		if len(searchQuery) > 0 {
			e.lastSearch = string(searchQuery)
		}
		searching = false
		if restore {
			buf = slices.Clone(savedBuf)
			cursor = savedCursor
			histIdx = savedHistIdx
		} else if histIdx != savedHistIdx {
			histEdits[savedHistIdx] = slices.Clone(savedBuf)
		}
	}

	gotoHistory := func(newIdx int) {
		if newIdx < 0 || newIdx > len(e.history) || newIdx == histIdx {
			return
		}
		histEdits[histIdx] = slices.Clone(buf)
		histIdx = newIdx
		if edited, ok := histEdits[histIdx]; ok {
			buf = slices.Clone(edited)
		} else if histIdx < len(e.history) {
			buf = []rune(e.history[histIdx])
		} else {
			buf = nil
		}
		cursor = len(buf)
	}

	recordKill := func(killed []rune, dir killDir) {
		if len(killed) == 0 {
			return
		}
		if e.lastKill != killNone {
			if dir == killFwd {
				e.killBuf = append(e.killBuf, killed...)
			} else {
				e.killBuf = slices.Concat(killed, e.killBuf)
			}
		} else {
			e.killBuf = slices.Clone(killed)
		}
		e.lastKill = dir
	}

	submit := func() (string, error) {
		e.finishLine("\r\n")
		line := string(buf)
		if recordHistory && line != "" {
			e.addHistory(line)
		}
		return line, nil
	}

	for {
		ev, err := e.readKey()
		if err != nil {
			if errors.Is(err, ErrStopped) && (len(buf) > 0 || searching) {
				e.finishLine("\r\n")
			}
			return "", err
		}

		// Handle events that behave the same in search and edit modes.
		switch ev.kind {
		case keyResize:
			handleResize()
			continue
		case keyResumed:
			if e.tty != nil {
				if w := e.tty.width(); w > 0 {
					e.cols = w
				}
			}
			e.resetDisplay()
			redrawCurrent()
			continue
		case keyPasteStart:
			if searching {
				exitSearch(false)
				e.redraw("", buf, cursor)
			}
			e.pasting = true
			e.pasteMatch = 0
			continue
		case keyPasteEnd:
			e.pasting = false
			e.eatLF = false
			e.pasteMatch = 0
			continue
		case keyEOF:
			if len(buf) == 0 && !searching {
				return "", io.EOF
			}
			if searching {
				exitSearch(false)
				e.redraw("", buf, cursor)
			}
			return submit()
		case keyNone:
			continue
		}

		if searching {
			if ev.kind == keyCtrl {
				switch ev.r {
				case 'R':
					searchForward = false
					if len(searchQuery) == 0 && e.lastSearch != "" {
						searchQuery = []rune(e.lastSearch)
						searchMatched = runSearch(len(e.history)-1, false)
					} else if len(searchQuery) > 0 {
						searchMatched = runSearch(searchIdx-1, false)
					}
					redrawCurrent()
					continue
				case 'S':
					searchForward = true
					if len(searchQuery) == 0 && e.lastSearch != "" {
						searchQuery = []rune(e.lastSearch)
						searchMatched = runSearch(0, true)
					} else if len(searchQuery) > 0 {
						searchMatched = runSearch(searchIdx+1, true)
					}
					redrawCurrent()
					continue
				case 'G':
					exitSearch(true)
					e.redraw("", buf, cursor)
					continue
				case 'C':
					exitSearch(false)
					e.pasting = false
					e.eatLF = false
					e.finishLine("^C\r\n")
					return "", ErrInterrupt
				case 'L':
					e.clearScreen()
					redrawCurrent()
					continue
				case 'Z':
					if err := e.suspendAndRedraw(redrawCurrent); err != nil {
						return "", err
					}
					continue
				}
			}
			switch ev.kind {
			case keyRune:
				searchQuery = append(searchQuery, ev.r)
				start := len(e.history) - 1
				if searchForward {
					start = 0
					if searchIdx < len(e.history) {
						start = searchIdx
					}
				} else if searchIdx < len(e.history) {
					start = searchIdx
				}
				searchMatched = runSearch(start, searchForward)
				redrawCurrent()
				continue
			case keyBackspace:
				if len(searchQuery) > 0 {
					prev := frame.PrevCluster(searchQuery, len(searchQuery))
					searchQuery = searchQuery[:prev]
				}
				if len(searchQuery) == 0 {
					buf = slices.Clone(savedBuf)
					cursor = savedCursor
					histIdx = savedHistIdx
					searchIdx = len(e.history)
					searchMatched = true
				} else {
					start := len(e.history) - 1
					if searchForward {
						start = 0
					}
					searchMatched = runSearch(start, searchForward)
				}
				redrawCurrent()
				continue
			case keyEscape:
				exitSearch(false)
				e.redraw("", buf, cursor)
				continue
			case keyEnter:
				exitSearch(false)
				e.redraw("", buf, cursor)
				return submit()
			default:
				// Any other navigation or editing key exits
				// search mode, keeping the match, and then runs
				// normally below.
				exitSearch(false)
				if ev.kind == keyCtrl && ev.r == 'D' && len(buf) == 0 {
					e.redraw("", buf, cursor)
				}
			}
		}

		// Track whether this command was a kill; all other commands
		// break the kill-append streak.
		wasKill := false

		switch ev.kind {
		case keyEnter:
			return submit()

		case keyTab:
			buf = slices.Insert(buf, cursor, '\t')
			cursor++

		case keyRune:
			buf = slices.Insert(buf, cursor, ev.r)
			cursor++
			// Batch any consecutive printable ASCII runes already
			// buffered (for example, during a paste) to avoid
			// redrawing after every byte.
			for len(e.pending) > 0 {
				nb := e.pending[0]
				if nb < 0x20 || nb >= 0x7f {
					break
				}
				e.pending = e.pending[1:]
				buf = slices.Insert(buf, cursor, rune(nb))
				cursor++
			}

		case keyLeft:
			cursor = frame.PrevCluster(buf, cursor)

		case keyRight:
			cursor = frame.NextCluster(buf, cursor)

		case keyHome:
			cursor = 0

		case keyEnd:
			cursor = len(buf)

		case keyWordLeft:
			cursor = prevWord(buf, cursor)

		case keyWordRight:
			cursor = nextWord(buf, cursor)

		case keyBackspace:
			if cursor > 0 {
				prev := frame.PrevCluster(buf, cursor)
				buf = slices.Delete(buf, prev, cursor)
				cursor = prev
			}

		case keyDelete:
			if cursor < len(buf) {
				next := frame.NextCluster(buf, cursor)
				buf = slices.Delete(buf, cursor, next)
			}

		case keyKillWordFwd:
			wasKill = true
			if end := nextWord(buf, cursor); end > cursor {
				recordKill(buf[cursor:end], killFwd)
				buf = slices.Delete(buf, cursor, end)
			}

		case keyKillWordBwd:
			wasKill = true
			if start := prevWord(buf, cursor); start < cursor {
				recordKill(buf[start:cursor], killBwd)
				buf = slices.Delete(buf, start, cursor)
				cursor = start
			}

		case keyUp:
			gotoHistory(histIdx - 1)

		case keyDown:
			gotoHistory(histIdx + 1)

		case keyHistFirst:
			if len(e.history) > 0 {
				gotoHistory(0)
			}

		case keyHistLast:
			gotoHistory(len(e.history))

		case keyEscape:
			// Bare Escape outside search mode is a no-op.

		case keyCtrl:
			switch ev.r {
			case 'A':
				cursor = 0
			case 'E':
				cursor = len(buf)
			case 'B':
				cursor = frame.PrevCluster(buf, cursor)
			case 'F':
				cursor = frame.NextCluster(buf, cursor)
			case 'P':
				gotoHistory(histIdx - 1)
			case 'N':
				gotoHistory(histIdx + 1)
			case 'D':
				if len(buf) == 0 {
					return "", io.EOF
				}
				if cursor < len(buf) {
					next := frame.NextCluster(buf, cursor)
					buf = slices.Delete(buf, cursor, next)
				}
			case 'K':
				wasKill = true
				if cursor < len(buf) {
					recordKill(buf[cursor:], killFwd)
					buf = buf[:cursor]
				}
			case 'U':
				wasKill = true
				if cursor > 0 {
					recordKill(buf[:cursor], killBwd)
					buf = slices.Delete(buf, 0, cursor)
					cursor = 0
				}
			case 'W':
				wasKill = true
				if start := prevUnixWord(buf, cursor); start < cursor {
					recordKill(buf[start:cursor], killBwd)
					buf = slices.Delete(buf, start, cursor)
					cursor = start
				}
			case 'Y':
				if len(e.killBuf) > 0 {
					buf = slices.Insert(buf, cursor, e.killBuf...)
					cursor += len(e.killBuf)
				}
			case 'T':
				buf, cursor = transposeClusters(buf, cursor)
			case 'L':
				e.clearScreen()
			case 'R':
				searching = true
				searchForward = false
				searchQuery = nil
				searchIdx = len(e.history)
				searchMatched = true
				savedBuf = slices.Clone(buf)
				savedCursor = cursor
				savedHistIdx = histIdx
			case 'V':
				for {
					lev, err := e.readLiteral()
					if err != nil {
						if errors.Is(err, ErrStopped) && len(buf) > 0 {
							e.finishLine("\r\n")
						}
						return "", err
					}
					if lev.kind == keyResize {
						handleResize()
						continue
					}
					if lev.kind == keyResumed {
						if e.tty != nil {
							if w := e.tty.width(); w > 0 {
								e.cols = w
							}
						}
						e.resetDisplay()
						e.redraw("", buf, cursor)
						continue
					}
					if lev.kind == keyEOF {
						return "", io.EOF
					}
					if lev.kind == keyRune {
						buf = slices.Insert(buf, cursor, lev.r)
						cursor++
					}
					break
				}
			case 'C':
				e.pasting = false
				e.eatLF = false
				e.pasteMatch = 0
				e.finishLine("^C\r\n")
				return "", ErrInterrupt
			case 'Z':
				if err := e.suspendAndRedraw(redrawCurrent); err != nil {
					return "", err
				}
				continue
			}
		}

		if !wasKill {
			e.lastKill = killNone
		}
		redrawCurrent()
	}
}

func (e *Editor) suspendAndRedraw(redraw func()) error {
	if e.tty == nil {
		return nil
	}
	suspended, err := e.tty.suspend(func() {
		e.finishLine("\r\n")
	})
	if err != nil {
		return err
	}
	if !suspended {
		return nil
	}
	if w := e.tty.width(); w > 0 {
		e.cols = w
	}
	e.resetDisplay()
	redraw()
	return nil
}

func (e *Editor) addHistory(line string) {
	if n := len(e.history); n > 0 && e.history[n-1] == line {
		return
	}
	e.history = append(e.history, line)
	if len(e.history) > maxHistory {
		e.history = slices.Delete(e.history, 0, len(e.history)-maxHistory)
	}
}

func isWordCluster(cluster []rune) bool {
	if len(cluster) == 0 {
		return false
	}
	return unicode.IsLetter(cluster[0]) || unicode.IsDigit(cluster[0])
}

func prevWord(buf []rune, pos int) int {
	for pos > 0 {
		p := frame.PrevCluster(buf, pos)
		if isWordCluster(buf[p:pos]) {
			break
		}
		pos = p
	}
	for pos > 0 {
		p := frame.PrevCluster(buf, pos)
		if !isWordCluster(buf[p:pos]) {
			break
		}
		pos = p
	}
	return pos
}

func nextWord(buf []rune, pos int) int {
	n := len(buf)
	for pos < n {
		p := frame.NextCluster(buf, pos)
		if isWordCluster(buf[pos:p]) {
			break
		}
		pos = p
	}
	for pos < n {
		p := frame.NextCluster(buf, pos)
		if !isWordCluster(buf[pos:p]) {
			break
		}
		pos = p
	}
	return pos
}

func prevUnixWord(buf []rune, pos int) int {
	for pos > 0 && unicode.IsSpace(buf[pos-1]) {
		pos--
	}
	for pos > 0 && !unicode.IsSpace(buf[pos-1]) {
		pos--
	}
	return pos
}

func transposeClusters(buf []rune, cursor int) ([]rune, int) {
	if len(buf) == 0 || cursor == 0 {
		return buf, cursor
	}
	var c1Start, mid, c2End int
	if cursor == len(buf) {
		mid = frame.PrevCluster(buf, cursor)
		if mid == 0 {
			return buf, cursor
		}
		c1Start = frame.PrevCluster(buf, mid)
		c2End = cursor
	} else {
		c1Start = frame.PrevCluster(buf, cursor)
		mid = cursor
		c2End = frame.NextCluster(buf, cursor)
	}
	c1 := slices.Clone(buf[c1Start:mid])
	c2 := slices.Clone(buf[mid:c2End])
	copy(buf[c1Start:], c2)
	copy(buf[c1Start+len(c2):], c1)
	return buf, c2End
}
