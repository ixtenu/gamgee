package pty

import (
	"net/url"
	"os"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// OpKind describes one sanitized output operation at a shell window's output
// point.
type OpKind int

const (
	// OpText inserts Text at the output point.
	OpText OpKind = iota
	// OpBackspace deletes N runes immediately before the output point,
	// stopping at the start of the current line.
	OpBackspace
	// OpClearLine deletes from the start of the current line up to the
	// output point (for bare carriage-return progress overwrites).
	OpClearLine
)

// Op is one output operation produced by Sanitizer.Feed.
type Op struct {
	Kind OpKind
	Text []rune
	N    int
}

// Result is the output of Sanitizer.Feed.
type Result struct {
	Ops []Op
	// PWD is non-empty when an OSC 7 or plan9port awd escape sequence
	// announced a new working directory.
	PWD string
}

const (
	maxEchoBuf          = 64 * 1024
	maxEchoPrompt       = 256
	maxEchoRedrawSpaces = 4096
	maxEchoRedraws      = 4
	maxEscLen           = 4096
)

type echoRedrawState uint8

const (
	echoRedrawNone echoRedrawState = iota
	echoRedrawCR1
	echoRedrawBlank
	echoRedrawCR2
	echoRedrawPrompt
)

type escState uint8

const (
	stateNormal escState = iota
	stateEsc
	stateCSI
	stateOSC
	stateOSCEsc
	stateEscInter
	stateString
	stateStringEsc
)

// LooksLikePasswordPrompt reports whether line (typically the text between the
// last newline and the output point) ends with a password or passphrase prompt
// such as "Password: " or "Enter passphrase for key: ".
func LooksLikePasswordPrompt(line string) bool {
	s := strings.TrimRight(line, " \t")
	if !strings.HasSuffix(s, ":") {
		return false
	}
	low := strings.ToLower(s)
	return strings.Contains(low, "password") || strings.Contains(low, "passphrase")
}

// Sanitizer turns a raw PTY output byte stream into clean buffer operations:
// it cancels echoed input, normalizes CR LF, handles bare CR line overwrites
// and backspaces, drops NULs and BELs, extracts working-directory updates from
// OSC 7 and plan9port's ESC];...BEL (awd), strips remaining CSI/OSC escape
// sequences, and preserves multi-byte UTF-8 split across read boundaries.
type Sanitizer struct {
	hostname string

	echo            []byte
	echoPos         int
	echoHeld        []byte
	echoPrompt      []byte
	echoLine1       bool
	echoRedraw      echoRedrawState
	echoRedrawPos   int
	echoRedrawSpace int
	echoRedrawCount int

	state       escState
	escBuf      []byte
	escOverflow bool
	escInterN   int
	pendingCR   bool
	utf8Buf     [utf8.UTFMax]byte
	utf8Len     int
}

// NewSanitizer returns a Sanitizer for a local shell.  hostname is used to
// validate OSC 7 file://host/path URIs; if empty, os.Hostname is queried.
func NewSanitizer(hostname string) *Sanitizer {
	if hostname == "" {
		hostname, _ = os.Hostname()
	}
	return &Sanitizer{hostname: hostname}
}

// RecordSent records bytes written to the PTY so that when the PTY echoes them
// back, Feed suppresses the duplicate copy.
func (s *Sanitizer) RecordSent(b []byte) {
	s.RecordSentPrompt(nil, b)
}

// RecordSentPrompt is like RecordSent, and also records the prompt text that
// preceded the submitted line on the current buffer line.  If a line-editing
// shell redraws that prompt line before or during echo (for example, after
// SIGWINCH under TERM=dumb), Feed cancels the redrawn prompt along with the
// echoed line.
func (s *Sanitizer) RecordSentPrompt(prompt, b []byte) {
	if len(b) == 0 {
		return
	}
	if s.echoPos > 0 {
		copy(s.echo, s.echo[s.echoPos:])
		s.echo = s.echo[:len(s.echo)-s.echoPos]
		s.echoPos = 0
		s.echoLine1 = false
		s.echoPrompt = s.echoPrompt[:0]
		s.echoRedraw = echoRedrawNone
		s.echoRedrawPos = 0
		s.echoRedrawSpace = 0
		s.echoRedrawCount = 0
	}
	if len(s.echo)+len(b) > maxEchoBuf {
		s.resetEcho()
		if len(b) > maxEchoBuf {
			return
		}
	}
	if len(s.echo) == 0 && len(prompt) > 0 && len(prompt) <= maxEchoPrompt && validEchoPrompt(prompt) {
		s.echoPrompt = append(s.echoPrompt[:0], prompt...)
		s.echoLine1 = true
		s.echoRedraw = echoRedrawNone
		s.echoRedrawPos = 0
		s.echoRedrawSpace = 0
		s.echoRedrawCount = 0
	}
	s.echo = append(s.echo, b...)
}

func validEchoPrompt(prompt []byte) bool {
	for _, c := range prompt {
		if c == '\r' || c == '\n' {
			return false
		}
	}
	return true
}

func (s *Sanitizer) resetEcho() {
	s.echo = s.echo[:0]
	s.echoPos = 0
	s.echoHeld = s.echoHeld[:0]
	s.echoPrompt = s.echoPrompt[:0]
	s.echoLine1 = false
	s.echoRedraw = echoRedrawNone
	s.echoRedrawPos = 0
	s.echoRedrawSpace = 0
	s.echoRedrawCount = 0
}

// ClearEcho discards any expected echo bytes (for example, on interrupt).
func (s *Sanitizer) ClearEcho() {
	s.resetEcho()
}

// Feed processes raw PTY output bytes and returns the resulting buffer
// operations and any directory announcement parsed from OSC 7 or awd.
func (s *Sanitizer) Feed(raw []byte) Result {
	var res Result
	b := s.cancelEcho(raw)
	for _, c := range b {
		if s.state != stateNormal {
			s.feedEsc(c, &res)
			continue
		}
		if s.utf8Len > 0 {
			if c&0xC0 == 0x80 {
				s.utf8Buf[s.utf8Len] = c
				s.utf8Len++
				if utf8.FullRune(s.utf8Buf[:s.utf8Len]) {
					buf := s.utf8Buf[:s.utf8Len]
					s.utf8Len = 0
					for len(buf) > 0 {
						r, sz := utf8.DecodeRune(buf)
						s.emitRune(r, &res)
						buf = buf[sz:]
					}
				}
				continue
			}
			// Interrupted multi-byte sequence: flush replacement and reprocess c.
			s.utf8Len = 0
			s.emitRune(utf8.RuneError, &res)
		}

		if c >= utf8.RuneSelf {
			if s.pendingCR {
				s.pendingCR = false
				s.emitClearLine(&res)
			}
			if c < 0xC2 || c > 0xF4 {
				s.emitRune(utf8.RuneError, &res)
				continue
			}
			s.utf8Buf[0] = c
			s.utf8Len = 1
			continue
		}

		switch c {
		case 0x00, 0x07:
			// Drop NUL and standalone BEL.
		case '\r':
			s.pendingCR = true
		case '\n':
			s.pendingCR = false
			s.emitRune('\n', &res)
		case '\b':
			if s.pendingCR {
				s.pendingCR = false
				s.emitClearLine(&res)
			}
			s.emitBackspace(&res)
		case 0x1b:
			s.state = stateEsc
			s.escBuf = s.escBuf[:0]
		default:
			if s.pendingCR {
				s.pendingCR = false
				s.emitClearLine(&res)
			}
			s.emitRune(rune(c), &res)
		}
	}
	return res
}

func (s *Sanitizer) cancelEcho(p []byte) []byte {
	if s.echoPos >= len(s.echo) {
		return p
	}
	mismatch := func(i int) []byte {
		held := s.echoHeld
		s.echo = s.echo[:0]
		s.echoPos = 0
		s.echoPrompt = s.echoPrompt[:0]
		s.echoLine1 = false
		s.echoRedraw = echoRedrawNone
		s.echoRedrawPos = 0
		s.echoRedrawSpace = 0
		s.echoRedrawCount = 0
		if len(held) > 0 {
			out := make([]byte, len(held)+len(p)-i)
			copy(out, held)
			copy(out[len(held):], p[i:])
			s.echoHeld = s.echoHeld[:0]
			return out
		}
		return p[i:]
	}

	i := 0
	for i < len(p) && s.echoPos < len(s.echo) {
		switch s.echoRedraw {
		case echoRedrawCR1:
			if s.echo[s.echoPos] == '\n' && p[i] == '\n' {
				// Normal CR LF completing the echoed line.
				s.echoRedraw = echoRedrawNone
				s.echoHeld = s.echoHeld[:0]
				s.echoLine1 = false
				s.echoPos++
				i++
				continue
			}
			if len(s.echoPrompt) > 0 && s.echoPrompt[0] != ' ' && p[i] == s.echoPrompt[0] {
				s.echoRedrawCount++
				s.echoHeld = append(s.echoHeld, p[i])
				i++
				if len(s.echoPrompt) == 1 {
					s.echoRedraw = echoRedrawNone
					s.echoPos = 0
				} else {
					s.echoRedraw = echoRedrawPrompt
					s.echoRedrawPos = 1
				}
				continue
			}
			if p[i] == ' ' {
				s.echoRedrawCount++
				s.echoHeld = append(s.echoHeld, p[i])
				s.echoRedraw = echoRedrawBlank
				s.echoRedrawSpace = 1
				i++
				continue
			}
			if p[i] == '\r' {
				s.echoRedrawCount++
				s.echoHeld = append(s.echoHeld, p[i])
				s.echoRedraw = echoRedrawCR2
				i++
				continue
			}
			return mismatch(i)

		case echoRedrawBlank:
			if p[i] == ' ' && s.echoRedrawSpace < maxEchoRedrawSpaces {
				s.echoHeld = append(s.echoHeld, p[i])
				s.echoRedrawSpace++
				i++
				continue
			}
			if p[i] == '\r' {
				s.echoHeld = append(s.echoHeld, p[i])
				s.echoRedraw = echoRedrawCR2
				i++
				continue
			}
			return mismatch(i)

		case echoRedrawCR2:
			if len(s.echoPrompt) > 0 && p[i] == s.echoPrompt[0] {
				s.echoHeld = append(s.echoHeld, p[i])
				i++
				if len(s.echoPrompt) == 1 {
					s.echoRedraw = echoRedrawNone
					s.echoPos = 0
				} else {
					s.echoRedraw = echoRedrawPrompt
					s.echoRedrawPos = 1
				}
				continue
			}
			return mismatch(i)

		case echoRedrawPrompt:
			if p[i] == s.echoPrompt[s.echoRedrawPos] {
				s.echoHeld = append(s.echoHeld, p[i])
				s.echoRedrawPos++
				i++
				if s.echoRedrawPos >= len(s.echoPrompt) {
					s.echoRedraw = echoRedrawNone
					s.echoRedrawPos = 0
					s.echoPos = 0
				}
				continue
			}
			return mismatch(i)
		}

		if p[i] == s.echo[s.echoPos] {
			if p[i] == '\n' {
				// Completed an echoed line: commit its suppression.
				s.echoHeld = s.echoHeld[:0]
				s.echoLine1 = false
			} else {
				s.echoHeld = append(s.echoHeld, p[i])
			}
			s.echoPos++
			i++
			continue
		}
		if p[i] == '\r' && s.echoLine1 && len(s.echoPrompt) > 0 && s.echoRedrawCount < maxEchoRedraws {
			// A line-editing shell (such as bash's readline under
			// TERM=dumb) responds to SIGWINCH by redrawing the
			// prompt line with CR, blanking spaces, CR, prompt,
			// and any already-echoed prefix before continuing to
			// echo the command.  When s.echo[s.echoPos] == '\n',
			// echoRedrawCR1 still accepts a following LF as normal
			// CR LF.
			s.echoHeld = append(s.echoHeld, p[i])
			s.echoRedraw = echoRedrawCR1
			i++
			continue
		}
		if s.echo[s.echoPos] == '\n' && p[i] == '\r' {
			s.echoHeld = append(s.echoHeld, p[i])
			i++
			continue
		}
		if p[i] == ' ' && i+1 < len(p) && p[i+1] == '\b' {
			// Some line-editing shells (such as ksh93 under TERM=dumb) emit
			// a no-op space-backspace pair mid-echo.  Hold it so a later
			// mismatch still restores the raw bytes.
			s.echoHeld = append(s.echoHeld, ' ', '\b')
			i += 2
			continue
		}
		// Mismatch: stop suppressing echo and return any tentatively
		// matched bytes from the incomplete line.
		return mismatch(i)
	}
	if s.echoPos >= len(s.echo) {
		s.resetEcho()
	}
	return p[i:]
}

func (s *Sanitizer) feedEsc(c byte, res *Result) {
	switch s.state {
	case stateEsc:
		switch {
		case c == 0x1b:
			// Back-to-back ESC: remain in stateEsc so the second
			// ESC introduces the following sequence.
			s.escBuf = s.escBuf[:0]
		case c == '[':
			s.state = stateCSI
			s.escBuf = s.escBuf[:0]
		case c == ']':
			s.state = stateOSC
			s.escBuf = s.escBuf[:0]
			s.escOverflow = false
		case c == 'P' || c == 'X' || c == '^' || c == '_' || c == 'k':
			// DCS, SOS, PM, APC, and screen/tmux title strings end at ST (ESC \).
			s.state = stateString
		case c >= 0x20 && c <= 0x2f:
			// ECMA-48 nF intermediate sequence (e.g., ESC ( B, ESC % G, ESC # 8).
			s.state = stateEscInter
			s.escInterN = 1
		default:
			// Two-byte escape sequence (e.g. ESC =, ESC >, ESC M): drop.
			s.state = stateNormal
		}

	case stateEscInter:
		if c >= 0x20 && c <= 0x2f && s.escInterN < 16 {
			s.escInterN++
			return
		}
		if c == 0x1b {
			s.state = stateEsc
			s.escBuf = s.escBuf[:0]
			return
		}
		s.state = stateNormal

	case stateString:
		if c == 0x1b {
			s.state = stateStringEsc
		} else if c == 0x18 || c == 0x1a {
			s.state = stateNormal
		}

	case stateStringEsc:
		if c == '\\' {
			s.state = stateNormal
			return
		}
		s.state = stateEsc
		s.escBuf = s.escBuf[:0]
		s.feedEsc(c, res)

	case stateCSI:
		if c >= 0x40 && c <= 0x7e {
			if c == 'K' && len(s.escBuf) < 256 {
				switch string(s.escBuf) {
				case "2":
					s.pendingCR = false
					s.emitClearLine(res)
				case "", "0":
					if s.pendingCR {
						s.pendingCR = false
						s.emitClearLine(res)
					}
				case "1":
					if !s.pendingCR {
						s.emitClearLine(res)
					}
				}
			}
			s.state = stateNormal
			s.escBuf = s.escBuf[:0]
			return
		}
		if len(s.escBuf) >= 256 {
			s.state = stateNormal
			s.escBuf = s.escBuf[:0]
			return
		}
		if c == 0x1b {
			s.state = stateEsc
			s.escBuf = s.escBuf[:0]
			return
		}
		s.escBuf = append(s.escBuf, c)

	case stateOSC:
		if c == 0x07 {
			if !s.escOverflow {
				s.finishOSC(res)
			}
			s.state = stateNormal
			s.escBuf = s.escBuf[:0]
			s.escOverflow = false
			return
		}
		if c == 0x1b {
			s.state = stateOSCEsc
			return
		}
		if len(s.escBuf) < maxEscLen {
			s.escBuf = append(s.escBuf, c)
		} else {
			s.escOverflow = true
		}

	case stateOSCEsc:
		if c == '\\' {
			if !s.escOverflow {
				s.finishOSC(res)
			}
			s.state = stateNormal
			s.escBuf = s.escBuf[:0]
			s.escOverflow = false
			return
		}
		// Not ST: terminate OSC and treat c as start of a new escape.
		s.state = stateEsc
		s.escBuf = s.escBuf[:0]
		s.escOverflow = false
		s.feedEsc(c, res)
	}
}

func (s *Sanitizer) finishOSC(res *Result) {
	payload := string(s.escBuf)
	if dir, ok := parseOSC7(payload, s.hostname); ok {
		res.PWD = dir
		return
	}
	if dir, ok := parseAWD(payload); ok {
		res.PWD = dir
	}
}

// parseOSC7 parses an OSC 7 payload ("7;file://host/path") and returns a clean
// absolute local directory path.
func parseOSC7(payload, localHost string) (string, bool) {
	rawURI, ok := strings.CutPrefix(payload, "7;")
	if !ok {
		return "", false
	}
	u, err := url.Parse(rawURI)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return "", false
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") &&
		(localHost == "" || !sameHost(u.Host, localHost)) {
		return "", false
	}
	p := u.Path
	if !validPWDPath(p) {
		return "", false
	}
	return path.Clean(p), true
}

func validPWDPath(p string) bool {
	if !path.IsAbs(p) || !utf8.ValidString(p) {
		return false
	}
	for _, r := range p {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func sameHost(a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	// Match short hostname against FQDN.
	sa, _, _ := strings.Cut(a, ".")
	sb, _, _ := strings.Cut(b, ".")
	return sa != "" && strings.EqualFold(sa, sb)
}

// parseAWD parses plan9port's awd label sequence (";/path/to/dir/-host" or
// ";/path/to/dir") and returns a clean absolute directory path.
func parseAWD(payload string) (string, bool) {
	rest, ok := strings.CutPrefix(payload, ";")
	if !ok || rest == "" || rest == "*9term-hold+" {
		return "", false
	}
	if i := strings.LastIndexByte(rest, '/'); i >= 0 && i+1 < len(rest) && rest[i+1] == '-' {
		if i == 0 {
			rest = "/"
		} else {
			rest = rest[:i]
		}
	}
	if !validPWDPath(rest) {
		return "", false
	}
	return path.Clean(rest), true
}

func (s *Sanitizer) emitRune(r rune, res *Result) {
	if n := len(res.Ops); n > 0 && res.Ops[n-1].Kind == OpText {
		res.Ops[n-1].Text = append(res.Ops[n-1].Text, r)
		return
	}
	res.Ops = append(res.Ops, Op{Kind: OpText, Text: []rune{r}})
}

func (s *Sanitizer) emitBackspace(res *Result) {
	if n := len(res.Ops); n > 0 {
		last := &res.Ops[n-1]
		switch last.Kind {
		case OpText:
			// Never backspace past a newline in the current chunk.
			if len(last.Text) > 0 && last.Text[len(last.Text)-1] != '\n' {
				last.Text = last.Text[:len(last.Text)-1]
				if len(last.Text) == 0 {
					res.Ops = res.Ops[:n-1]
				}
				return
			}
			if len(last.Text) > 0 && last.Text[len(last.Text)-1] == '\n' {
				return
			}
		case OpBackspace:
			last.N++
			return
		case OpClearLine:
			// Already at start of current line.
			return
		}
	}
	res.Ops = append(res.Ops, Op{Kind: OpBackspace, N: 1})
}

func (s *Sanitizer) emitClearLine(res *Result) {
	for len(res.Ops) > 0 {
		last := &res.Ops[len(res.Ops)-1]
		switch last.Kind {
		case OpText:
			for i := len(last.Text) - 1; i >= 0; i-- {
				if last.Text[i] == '\n' {
					last.Text = last.Text[:i+1]
					return
				}
			}
			// Entire text op was on the current line; drop it and keep looking.
			res.Ops = res.Ops[:len(res.Ops)-1]
		case OpBackspace:
			res.Ops = res.Ops[:len(res.Ops)-1]
		case OpClearLine:
			return
		}
	}
	res.Ops = append(res.Ops, Op{Kind: OpClearLine})
}
