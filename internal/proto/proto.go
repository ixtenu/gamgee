// Package proto defines the wire protocol between the host (package core) and a
// terminal.
package proto

import (
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"strconv"
)

// A Tmesg is a type for a message sent by the terminal.
type Tmesg int

const (
	Tversion Tmesg = iota
	Tstartcmdfile
	Tcheck
	Trequest
	Torigin
	Tstartfile
	Tworkfile
	Ttype
	Tcut
	Tpaste
	Tsnarf
	Tstartnewfile
	Twrite
	Tclose
	Tlook
	Tsearch
	Tsend
	Tdclick
	Tstartsnarf
	Tsetsnarf
	Tack
	Texit
	Tplumb

	// The messages below are Gamgee's additions to sam's protocol.  A host
	// sends the H messages only in answer to the T messages, so a terminal
	// that never sends those never sees these.
	Texportsnarf // send me the snarf buffer, however long (answered by Hsnarf)
	Timportsnarf // replace the snarf buffer with the n[4] bytes that follow
	Tfeatures    // bits[4]: the additions this terminal understands
	Tcheckdisk   // see whether any file has changed on disk
	Tquit        // end as q does, but save unwritten changes rather than lose them
	Tmessage     // text[]: a line for the command window, such as a complaint
	Tcomplete    // tag[2] p[4]: complete the file name that ends at p (answered by Hcomplete)
	Tundo        // tag[2] bits[2]: undo the last paste, then the last cut, if nothing has changed the file since
	Tcmd         // n[4], then n bytes: run sam commands without inserting them into the command window
	Tlayout      // n[4], then n bytes: the terminal's current window layout (in answer to Hgetlayout)
	Tview        // tag[2] origin[4]: the file's front window scroll origin
	Tshelltype   // tag[2] p0[4] flags[2] text[]: host-routed typing in a shell window
	Tshellcut    // tag[2] p0[4] p1[4] flags[2]: host-routed cut/delete in a shell window
	Tshellsig    // tag[2] sig[2]: send SIGINT or EOF to a shell window's PTY
	Twinsize     // tag[2] cols[2] rows[2]: update a shell window's PTY size
	Tline        // tag[2] p[4] kind[2]: find a line boundary relative to p (answered by Hline)
)

// Bits of Tfeatures.
const (
	FeatureOptions      = 1 << iota // send Hoptions
	FeatureConfig                   // send Hconfig
	FeatureLayout                   // understand Hgetlayout and Hsetlayout
	FeatureJumpOrigin               // understand Hjumpto and send Tview
	FeatureCompleteList             // send Hcandidates on ambiguous Tcomplete
	FeatureShell                    // understand Hshell, shell Tsend tags, and shell T messages
	FeatureLockNewfile              // lock terminal around Tstartnewfile
	FeatureLineNav                  // understand Tline and Hline for line navigation across unloaded text
	FeatureStartOpen                // open and focus the first command-line file on startup
)

// Bits of Tundo.
const (
	UndoPaste = 1 << iota // undo the file's last Tpaste
	UndoCut               // then its last Tcut
)

// Bits of the flags of Tshelltype.
const (
	ShellTypeAtEnd  = 1 << iota // cursor was at end of buffer; insert at current end
	ShellTypePasted             // text came from a bracketed paste; do not auto-execute on newline
)

// Bits of the flags of Tshellcut.
const (
	ShellCutPasswordBS = 1 << iota // empty-selection backspace: send erase in password mode
	ShellCutSnarf                  // copy cut text into the snarf buffer
)

// Signal kinds for Tshellsig.
const (
	ShellSigIntr = 1 // interrupt (SIGINT)
	ShellSigEOF  = 2 // end of file (VEOF)
)

// Bits of the flags of Hshell.
const (
	ShellAlive = 1 << iota // process is still running
	ShellFocus             // focus this shell window on Hcurrent
)

// Target kinds for Tline.
const (
	LineBol  = iota // start of the line containing p
	LineEol         // end of the line containing p (before '\n' or EOF)
	LinePrev        // start of the line before the line containing p
	LineNext        // start of the line after the line containing p
)

// Bits of the flags of Hline.
const (
	LineFound = 1 << iota // a target line exists
	LineAtBol             // queried position p was already at the start of a line
)

var tname = [...]string{
	Tversion:      "Tversion",
	Tstartcmdfile: "Tstartcmdfile",
	Tcheck:        "Tcheck",
	Trequest:      "Trequest",
	Torigin:       "Torigin",
	Tstartfile:    "Tstartfile",
	Tworkfile:     "Tworkfile",
	Ttype:         "Ttype",
	Tcut:          "Tcut",
	Tpaste:        "Tpaste",
	Tsnarf:        "Tsnarf",
	Tstartnewfile: "Tstartnewfile",
	Twrite:        "Twrite",
	Tclose:        "Tclose",
	Tlook:         "Tlook",
	Tsearch:       "Tsearch",
	Tsend:         "Tsend",
	Tdclick:       "Tdclick",
	Tstartsnarf:   "Tstartsnarf",
	Tsetsnarf:     "Tsetsnarf",
	Tack:          "Tack",
	Texit:         "Texit",
	Tplumb:        "Tplumb",
	Texportsnarf:  "Texportsnarf",
	Timportsnarf:  "Timportsnarf",
	Tfeatures:     "Tfeatures",
	Tcheckdisk:    "Tcheckdisk",
	Tquit:         "Tquit",
	Tmessage:      "Tmessage",
	Tcomplete:     "Tcomplete",
	Tundo:         "Tundo",
	Tcmd:          "Tcmd",
	Tlayout:       "Tlayout",
	Tview:         "Tview",
	Tshelltype:    "Tshelltype",
	Tshellcut:     "Tshellcut",
	Tshellsig:     "Tshellsig",
	Twinsize:      "Twinsize",
	Tline:         "Tline",
}

func (t Tmesg) String() string {
	if 0 <= int(t) && int(t) < len(tname) {
		return tname[t]
	}
	return fmt.Sprintf("Ttype(%d)", int(t))
}

// An Hmesg is a type for a message sent by the host.
type Hmesg int

const (
	Hversion Hmesg = iota
	Hbindname
	Hcurrent
	Hnewname
	Hmovname
	Hgrow
	Hcheck0
	Hcheck
	Hunlock
	Hdata
	Horigin
	Hunlockfile
	Hsetdot
	Hgrowdata
	Hmoveto
	Hclean
	Hdirty
	Hcut
	Hsetpat
	Hdelname
	Hclose
	Hsetsnarf
	Hsnarflen
	Hack
	Hexit
	Hplumb

	Hsnarf      // the snarf buffer: n[4], then n bytes outside the frame
	Hoptions    // tag[2] tab[2] flags[2]: a file's editing options
	Hcomplete   // tag[2] p[4] text[]: what to type at p to complete the name there
	Hconfig     // the configuration file has been reloaded
	Hgetlayout  // send me the terminal's current window layout (answered by Tlayout)
	Hsetlayout  // restore the window layout: n[4], then n bytes outside the frame
	Hjumpto     // tag[2] p0[4] origin[4]: jump to p0, keeping origin if p0 is visible
	Hcandidates // tag[2] p[4] total[4] flags[2] prefix[2] names[]: ambiguous completion candidates (\n-separated)
	Hshell      // tag[2] flags[2] pwd[]: announce a shell window's state and working directory
	Hline       // tag[2] p[4] flags[2]: line boundary target for Tline
)

// Bits of the flags of Hoptions.
const (
	OptionExpand = 1 << iota // a tab types spaces
	OptionIndent             // a new line is indented like the one before
)

// Bits of the flags of Hcandidates.
const (
	CompleteQuote = 1 << iota // quote spaces, tabs, and backslashes when inserting a candidate
)

var hname = [...]string{
	Hversion:    "Hversion",
	Hbindname:   "Hbindname",
	Hcurrent:    "Hcurrent",
	Hnewname:    "Hnewname",
	Hmovname:    "Hmovname",
	Hgrow:       "Hgrow",
	Hcheck0:     "Hcheck0",
	Hcheck:      "Hcheck",
	Hunlock:     "Hunlock",
	Hdata:       "Hdata",
	Horigin:     "Horigin",
	Hunlockfile: "Hunlockfile",
	Hsetdot:     "Hsetdot",
	Hgrowdata:   "Hgrowdata",
	Hmoveto:     "Hmoveto",
	Hclean:      "Hclean",
	Hdirty:      "Hdirty",
	Hcut:        "Hcut",
	Hsetpat:     "Hsetpat",
	Hdelname:    "Hdelname",
	Hclose:      "Hclose",
	Hsetsnarf:   "Hsetsnarf",
	Hsnarflen:   "Hsnarflen",
	Hack:        "Hack",
	Hexit:       "Hexit",
	Hplumb:      "Hplumb",
	Hsnarf:      "Hsnarf",
	Hoptions:    "Hoptions",
	Hcomplete:   "Hcomplete",
	Hconfig:     "Hconfig",
	Hgetlayout:  "Hgetlayout",
	Hsetlayout:  "Hsetlayout",
	Hjumpto:     "Hjumpto",
	Hcandidates: "Hcandidates",
	Hshell:      "Hshell",
	Hline:       "Hline",
}

func (t Hmesg) String() string {
	if 0 <= int(t) && int(t) < len(hname) {
		return hname[t]
	}
	return fmt.Sprintf("Htype(%d)", int(t))
}

// An Hframe is a protocol message read from the host.
type Hframe struct {
	Typ   Hmesg
	Data  []byte
	Extra []byte
	Raw   []byte
}

func ReadHframe(r io.Reader) (*Hframe, error) {
	raw := make([]byte, 3, 128)
	if _, err := io.ReadFull(r, raw); err != nil {
		return nil, err
	}
	n := int(binary.LittleEndian.Uint16(raw[1:]))
	raw = slices.Grow(raw, n)[:3+n]
	data := raw[3:]
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	typ := Hmesg(raw[0])
	var extra []byte
	if (typ == Hplumb || typ == Hsetsnarf) && len(data) >= 2 {
		xn := int(binary.LittleEndian.Uint16(data[0:]))
		raw = slices.Grow(raw, xn)[:3+n+xn]
		data = raw[3 : 3+n]
		extra = raw[3+n:]
		if _, err := io.ReadFull(r, extra); err != nil {
			return nil, err
		}
	}
	if (typ == Hsnarf || typ == Hsetlayout) && len(data) >= 4 {
		xn := int(binary.LittleEndian.Uint32(data[0:]))
		raw = slices.Grow(raw, xn)[:3+n+xn]
		data = raw[3 : 3+n]
		extra = raw[3+n:]
		if _, err := io.ReadFull(r, extra); err != nil {
			return nil, err
		}
	}
	return &Hframe{typ, data, extra, raw}, nil
}

func short(b []byte, i int) string {
	if i+2 > len(b) {
		return "?"
	}
	return fmt.Sprint(binary.LittleEndian.Uint16(b[i:]))
}

func long(b []byte, i int) string {
	if i+4 > len(b) {
		return "?"
	}
	return fmt.Sprint(binary.LittleEndian.Uint32(b[i:]))
}

func vlong(b []byte, i int) string {
	if i+8 > len(b) {
		return "?"
	}
	return fmt.Sprint(binary.LittleEndian.Uint64(b[i:]))
}

func (m *Hframe) String() string {
	d := m.Data
	name := m.Typ.String()
	switch m.Typ {
	case Hack, Hunlock, Hexit, Hconfig, Hgetlayout:
		return name
	case Hsetlayout:
		return fmt.Sprintf("%s %v", name, long(d, 0))
	case Hplumb:
		// The payload carries an absolute wdir, so render only the name
		// to keep goldens stable; the raw-byte comparison still checks
		// the full message.
		return name
	case Hversion:
		return fmt.Sprintf("%s %v", name, short(d, 0))
	case Hsetsnarf:
		snarf := string(m.Extra)
		if len(snarf) > 1000 {
			snarf = snarf[:1000] + "..."
		}
		return fmt.Sprintf("%s %v %q", name, short(d, 0), snarf)
	case Hsnarf:
		snarf := string(m.Extra)
		if len(snarf) > 1000 {
			snarf = snarf[:1000] + "..."
		}
		return fmt.Sprintf("%s %v %q", name, long(d, 0), snarf)
	case Hoptions:
		return fmt.Sprintf("%s tag=%v tab=%v flags=%v", name, short(d, 0), short(d, 2), short(d, 4))
	case Hcurrent, Hnewname, Hclean, Hdirty, Hdelname, Hclose, Hcheck, Hcheck0, Hunlockfile:
		return fmt.Sprintf("%s tag=%v", name, short(d, 0))
	case Hsnarflen:
		return fmt.Sprintf("%s %v", name, long(d, 0))
	case Horigin, Hmoveto:
		return fmt.Sprintf("%s tag=%v p=%v", name, short(d, 0), long(d, 2))
	case Hgrow, Hcut, Hsetdot:
		return fmt.Sprintf("%s tag=%v p=%v n=%v", name, short(d, 0), long(d, 2), long(d, 6))
	case Hjumpto:
		return fmt.Sprintf("%s tag=%v p=%v origin=%v", name, short(d, 0), long(d, 2), long(d, 6))
	case Hbindname:
		return fmt.Sprintf("%s tag=%v", name, short(d, 0)) // omit ptr (terminal-chosen)
	case Hmovname:
		return fmt.Sprintf("%s tag=%v %q", name, short(d, 0), string(d[2:]))
	case Hsetpat:
		return fmt.Sprintf("%s %q", name, string(d))
	case Hdata, Hcomplete:
		return fmt.Sprintf("%s tag=%v p=%v %q", name, short(d, 0), long(d, 2), string(d[6:]))
	case Hcandidates:
		var names string
		if len(d) >= 14 {
			names = string(d[14:])
		}
		return fmt.Sprintf("%s tag=%v p=%v total=%v flags=%v prefix=%v %q",
			name, short(d, 0), long(d, 2), long(d, 6), short(d, 10), short(d, 12), names)
	case Hshell:
		var pwd string
		if len(d) >= 4 {
			pwd = string(d[4:])
		}
		return fmt.Sprintf("%s tag=%v flags=%v %q", name, short(d, 0), short(d, 2), pwd)
	case Hline:
		return fmt.Sprintf("%s tag=%v p=%v flags=%v", name, short(d, 0), long(d, 2), short(d, 6))
	case Hgrowdata:
		return fmt.Sprintf("%s tag=%v p=%v n=%v %q", name, short(d, 0), long(d, 2), long(d, 6), string(d[10:]))
	default:
		return name + " " + strconv.Quote(string(d))
	}
}
