package lineedit

import (
	"errors"
	"io"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

type keyKind int

const (
	keyNone keyKind = iota
	keyRune
	keyCtrl
	keyEnter
	keyBackspace
	keyDelete
	keyTab
	keyEscape
	keyUp
	keyDown
	keyLeft
	keyRight
	keyHome
	keyEnd
	keyWordLeft
	keyWordRight
	keyKillWordFwd
	keyKillWordBwd
	keyHistFirst
	keyHistLast
	keyPasteStart
	keyPasteEnd
	keyResize
	keyResumed
	keyEOF
)

type keyEvent struct {
	kind keyKind
	r    rune
}

var (
	errResize  = errors.New("resize")
	errResumed = errors.New("resumed")
	errTimeout = errors.New("timeout")
)

const escTimeout = 50 * time.Millisecond

// readByte returns the next unread byte from the input buffer or underlying
// reader.  If timeout >= 0 and no byte is immediately available, it waits at
// most timeout before returning errTimeout.
func (e *Editor) readByte(timeout time.Duration) (byte, error) {
	if len(e.pending) > 0 {
		b := e.pending[0]
		e.pending = e.pending[1:]
		return b, nil
	}
	if e.tty != nil {
		if err := e.tty.poll(timeout); err != nil {
			return 0, err
		}
	} else if timeout >= 0 {
		// Non-TTY reader (used in unit tests): there is no timed poll,
		// so try a single read; EOF reports a timeout for bare Escape.
		var tmp [64]byte
		n, err := e.in.Read(tmp[:])
		if n > 0 {
			e.pending = append(e.pending, tmp[:n]...)
			b := e.pending[0]
			e.pending = e.pending[1:]
			return b, nil
		}
		if err == io.EOF {
			return 0, errTimeout
		}
		return 0, err
	}
	var tmp [64]byte
	n, err := e.in.Read(tmp[:])
	if n > 0 {
		e.pending = append(e.pending, tmp[:n]...)
		b := e.pending[0]
		e.pending = e.pending[1:]
		return b, nil
	}
	if err == nil {
		if e.tty != nil {
			return 0, ErrStopped
		}
		return 0, io.EOF
	}
	if e.tty != nil && (errors.Is(err, io.EOF) || errors.Is(err, syscall.EIO)) {
		return 0, ErrStopped
	}
	return 0, err
}

func (e *Editor) unreadBytes(b []byte) {
	if len(b) == 0 {
		return
	}
	next := make([]byte, len(b)+len(e.pending))
	copy(next, b)
	copy(next[len(b):], e.pending)
	e.pending = next
}

// readSeqByte reads the next byte of an in-progress multi-byte sequence
// (UTF-8 or escape), deferring resize and resume notifications until the next
// top-level read so mid-sequence signals do not corrupt or drop input.
func (e *Editor) readSeqByte(timeout time.Duration) (byte, error) {
	var deadline time.Time
	if timeout >= 0 {
		deadline = time.Now().Add(timeout)
	}
	for {
		rem := timeout
		if timeout >= 0 {
			rem = time.Until(deadline)
			if rem <= 0 {
				return 0, errTimeout
			}
		}
		b, err := e.readByte(rem)
		if errors.Is(err, errResize) {
			e.pendingResize = true
			continue
		}
		if errors.Is(err, errResumed) {
			e.pendingResumed = true
			continue
		}
		return b, err
	}
}

// readKey decodes the next keystroke, escape sequence, or UTF-8 rune from input.
func (e *Editor) readKey() (keyEvent, error) {
	if e.pendingResumed {
		e.pendingResumed = false
		return keyEvent{kind: keyResumed}, nil
	}
	if e.pendingResize {
		e.pendingResize = false
		return keyEvent{kind: keyResize}, nil
	}
	timedOut := false
	for {
		timeout := time.Duration(-1)
		if e.tty != nil && e.idle != nil && len(e.pending) == 0 {
			timeout = e.idle(timedOut)
		}
		timedOut = false
		b, err := e.readByte(timeout)
		if err != nil {
			if errors.Is(err, errTimeout) {
				timedOut = true
				continue
			}
			if errors.Is(err, errResize) {
				return keyEvent{kind: keyResize}, nil
			}
			if errors.Is(err, errResumed) {
				return keyEvent{kind: keyResumed}, nil
			}
			if errors.Is(err, io.EOF) {
				return keyEvent{kind: keyEOF}, nil
			}
			return keyEvent{}, err
		}

		if e.pasting {
			ev, ok, err := e.readPasteByte(b)
			if err != nil {
				return keyEvent{}, err
			}
			if ok {
				return ev, nil
			}
			continue
		}

		if b == '\x1b' {
			return e.readEscape()
		}
		if b >= utf8.RuneSelf {
			r := e.decodeUTF8(b)
			return keyEvent{kind: keyRune, r: r}, nil
		}
		switch b {
		case '\r', '\n':
			return keyEvent{kind: keyEnter}, nil
		case '\t':
			return keyEvent{kind: keyTab}, nil
		case 0x7f, 0x08: // DEL / BS (Ctrl-H)
			return keyEvent{kind: keyBackspace}, nil
		}
		if b < 0x20 {
			return keyEvent{kind: keyCtrl, r: rune(b + '@')}, nil
		}
		return keyEvent{kind: keyRune, r: rune(b)}, nil
	}
}

const pasteEndSeq = "\x1b[201~"

// readPasteByte interprets one byte received while bracketed paste is active.
// All editing bindings are suppressed; only paste-end (ESC [ 2 0 1 ~) and line
// breaks are recognized.  Paste-end is matched incrementally without a timeout
// so a marker split across delayed reads still terminates the paste.
func (e *Editor) readPasteByte(b byte) (keyEvent, bool, error) {
	if e.pasteMatch > 0 {
		if b == pasteEndSeq[e.pasteMatch] {
			e.pasteMatch++
			if e.pasteMatch == len(pasteEndSeq) {
				e.pasteMatch = 0
				return keyEvent{kind: keyPasteEnd}, true, nil
			}
			return keyEvent{}, false, nil
		}
		// Mismatch: drop the leading ESC, keep any matched suffix bytes
		// from pasteEndSeq[1:matched], and reprocess b.
		matched := e.pasteMatch
		e.pasteMatch = 0
		var replay []byte
		if matched > 1 {
			replay = append(replay, pasteEndSeq[1:matched]...)
		}
		replay = append(replay, b)
		e.unreadBytes(replay)
		return keyEvent{}, false, nil
	}
	if b == '\n' && e.eatLF {
		e.eatLF = false
		return keyEvent{}, false, nil
	}
	e.eatLF = false

	if b == '\x1b' {
		e.pasteMatch = 1
		return keyEvent{}, false, nil
	}
	if b == '\r' {
		e.eatLF = true
		return keyEvent{kind: keyEnter}, true, nil
	}
	if b == '\n' {
		return keyEvent{kind: keyEnter}, true, nil
	}
	if b == '\t' {
		return keyEvent{kind: keyRune, r: '\t'}, true, nil
	}
	if b < 0x20 || b == 0x7f {
		return keyEvent{}, false, nil
	}
	if b >= utf8.RuneSelf {
		r := e.decodeUTF8(b)
		if unicode.IsControl(r) {
			return keyEvent{}, false, nil
		}
		return keyEvent{kind: keyRune, r: r}, true, nil
	}
	return keyEvent{kind: keyRune, r: rune(b)}, true, nil
}

// readLiteral reads the next single byte or UTF-8 rune verbatim for Ctrl-V
// quoted insert.  Resize and resume events are returned so the caller can
// redraw and keep waiting.
func (e *Editor) readLiteral() (keyEvent, error) {
	if e.pendingResumed {
		e.pendingResumed = false
		return keyEvent{kind: keyResumed}, nil
	}
	if e.pendingResize {
		e.pendingResize = false
		return keyEvent{kind: keyResize}, nil
	}
	b, err := e.readByte(-1)
	if err != nil {
		if errors.Is(err, errResize) {
			return keyEvent{kind: keyResize}, nil
		}
		if errors.Is(err, errResumed) {
			return keyEvent{kind: keyResumed}, nil
		}
		if errors.Is(err, io.EOF) {
			return keyEvent{kind: keyEOF}, nil
		}
		return keyEvent{}, err
	}
	if b >= utf8.RuneSelf {
		return keyEvent{kind: keyRune, r: e.decodeUTF8(b)}, nil
	}
	if b == 0 || b == '\n' {
		return keyEvent{kind: keyNone}, nil
	}
	return keyEvent{kind: keyRune, r: rune(b)}, nil
}

func (e *Editor) decodeUTF8(b0 byte) rune {
	var buf [utf8.UTFMax]byte
	buf[0] = b0
	n := 1
	for n < utf8.UTFMax && !utf8.FullRune(buf[:n]) {
		b, err := e.readSeqByte(escTimeout)
		if err != nil {
			break
		}
		buf[n] = b
		n++
	}
	r, w := utf8.DecodeRune(buf[:n])
	if w < n {
		e.unreadBytes(buf[w:n])
	}
	return r
}

func (e *Editor) readEscape() (keyEvent, error) {
	b1, err := e.readSeqByte(escTimeout)
	if err != nil {
		if errors.Is(err, errTimeout) || errors.Is(err, io.EOF) {
			return keyEvent{kind: keyEscape}, nil
		}
		return keyEvent{}, err
	}
	switch b1 {
	case '[':
		return e.readCSI()
	case 'O':
		return e.readSS3()
	case 'b', 'B':
		return keyEvent{kind: keyWordLeft}, nil
	case 'f', 'F':
		return keyEvent{kind: keyWordRight}, nil
	case 'd', 'D':
		return keyEvent{kind: keyKillWordFwd}, nil
	case 0x7f, 0x08:
		return keyEvent{kind: keyKillWordBwd}, nil
	case '<':
		return keyEvent{kind: keyHistFirst}, nil
	case '>':
		return keyEvent{kind: keyHistLast}, nil
	case '\x1b':
		// Double Escape: treat the second Escape as bare Escape (or
		// start of an Alt-prefixed CSI such as ESC ESC [ D).
		b2, err := e.readSeqByte(escTimeout)
		if err != nil {
			if errors.Is(err, ErrStopped) {
				return keyEvent{}, err
			}
			return keyEvent{kind: keyEscape}, nil
		}
		if b2 == '[' {
			ev, err := e.readCSI()
			if err != nil {
				return keyEvent{}, err
			}
			switch ev.kind {
			case keyLeft:
				return keyEvent{kind: keyWordLeft}, nil
			case keyRight:
				return keyEvent{kind: keyWordRight}, nil
			case keyDelete:
				return keyEvent{kind: keyKillWordFwd}, nil
			}
			return keyEvent{kind: keyNone}, nil
		}
		e.unreadBytes([]byte{b2})
		return keyEvent{kind: keyEscape}, nil
	default:
		return keyEvent{kind: keyNone}, nil
	}
}

func (e *Editor) readSS3() (keyEvent, error) {
	b, err := e.readSeqByte(escTimeout)
	if err != nil {
		if errors.Is(err, ErrStopped) {
			return keyEvent{}, err
		}
		return keyEvent{kind: keyNone}, nil
	}
	switch b {
	case 'A':
		return keyEvent{kind: keyUp}, nil
	case 'B':
		return keyEvent{kind: keyDown}, nil
	case 'C':
		return keyEvent{kind: keyRight}, nil
	case 'D':
		return keyEvent{kind: keyLeft}, nil
	case 'H':
		return keyEvent{kind: keyHome}, nil
	case 'F':
		return keyEvent{kind: keyEnd}, nil
	case 'c': // rxvt/urxvt Ctrl-Right
		return keyEvent{kind: keyWordRight}, nil
	case 'd': // rxvt/urxvt Ctrl-Left
		return keyEvent{kind: keyWordLeft}, nil
	default:
		return keyEvent{kind: keyNone}, nil
	}
}

func (e *Editor) readCSI() (keyEvent, error) {
	var params []byte
	var final byte
	for range 32 {
		b, err := e.readSeqByte(escTimeout)
		if err != nil {
			if errors.Is(err, ErrStopped) {
				return keyEvent{}, err
			}
			return keyEvent{kind: keyNone}, nil
		}
		if b >= 0x40 && b <= 0x7e {
			final = b
			break
		}
		params = append(params, b)
	}
	if final == 0 {
		return keyEvent{kind: keyNone}, nil
	}
	return parseCSI(string(params), final), nil
}

func parseCSI(params string, final byte) keyEvent {
	// Parse semicolon-separated numeric parameters; empty fields default to 0.
	var nums []int
	if params != "" {
		parts := strings.Split(params, ";")
		nums = make([]int, len(parts))
		for i, p := range parts {
			if p == "" {
				nums[i] = 0
				continue
			}
			n, err := strconv.Atoi(p)
			if err != nil {
				// Private-mode or malformed CSI sequence (such as SGR
				// mouse); ignore cleanly.
				return keyEvent{kind: keyNone}
			}
			nums[i] = n
		}
	}

	param := func(idx int) int {
		if idx < len(nums) {
			return nums[idx]
		}
		return 0
	}

	// Standard xterm modifier encoding: 2=Shift, 3=Alt, 5=Ctrl, etc.
	hasWordMod := func(mod int) bool {
		return mod == 3 || mod == 5
	}

	switch final {
	case 'A':
		if len(nums) == 0 {
			return keyEvent{kind: keyUp}
		}
	case 'B':
		if len(nums) == 0 {
			return keyEvent{kind: keyDown}
		}
	case 'C':
		if len(nums) == 0 {
			return keyEvent{kind: keyRight}
		}
		if (len(nums) == 1 && hasWordMod(nums[0])) || (len(nums) == 2 && hasWordMod(nums[1])) {
			return keyEvent{kind: keyWordRight}
		}
	case 'D':
		if len(nums) == 0 {
			return keyEvent{kind: keyLeft}
		}
		if (len(nums) == 1 && hasWordMod(nums[0])) || (len(nums) == 2 && hasWordMod(nums[1])) {
			return keyEvent{kind: keyWordLeft}
		}
	case 'H':
		if len(nums) == 0 {
			return keyEvent{kind: keyHome}
		}
	case 'F':
		if len(nums) == 0 {
			return keyEvent{kind: keyEnd}
		}
	case '~':
		switch param(0) {
		case 1, 7:
			if len(nums) == 1 {
				return keyEvent{kind: keyHome}
			}
		case 4, 8:
			if len(nums) == 1 {
				return keyEvent{kind: keyEnd}
			}
		case 3:
			if len(nums) == 1 {
				return keyEvent{kind: keyDelete}
			}
			if len(nums) == 2 && hasWordMod(param(1)) {
				return keyEvent{kind: keyKillWordFwd}
			}
		case 27:
			// xterm modifyOtherKeys: CSI 27 ; mod ; code ~
			if len(nums) == 3 && hasWordMod(param(1)) && (param(2) == 127 || param(2) == 8) {
				return keyEvent{kind: keyKillWordBwd}
			}
		case 200:
			return keyEvent{kind: keyPasteStart}
		case 201:
			return keyEvent{kind: keyPasteEnd}
		}
	case 'u':
		// CSI u (kitty / fixterms): CSI code ; mod u
		if len(nums) == 2 && hasWordMod(param(1)) && (param(0) == 127 || param(0) == 8) {
			return keyEvent{kind: keyKillWordBwd}
		}
	}
	return keyEvent{kind: keyNone}
}
