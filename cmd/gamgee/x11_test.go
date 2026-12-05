//go:build linux && !nogui

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"time"
)

// An x11 is a connection to an X server that speaks just enough of the
// protocol to do what a window manager does when the user presses a
// window's close button: send the window a WM_DELETE_WINDOW message. It
// also reads what a window manager reads, the window's properties. The
// tests run with no window manager, and cannot use Xlib, since a test
// cannot use cgo.
type x11 struct {
	conn net.Conn
	root uint32 // the first screen's root window
}

var le = binary.LittleEndian

// An x11Error is an error the server sent in answer to a request.
type x11Error struct{ code, major byte }

func (e *x11Error) Error() string {
	return fmt.Sprintf("X error %d in answer to request %d", e.code, e.major)
}

const x11BadWindow = 3

// dialX11 connects to the X server of the given display number, which must
// let local clients in without authorisation, as an Xwayland started with
// no -auth does.
func dialX11(display int) (*x11, error) {
	var conn net.Conn
	var err error
	// The abstract socket first, as Xlib does on Linux.
	for _, path := range []string{"@/tmp/.X11-unix/X%d", "/tmp/.X11-unix/X%d"} {
		conn, err = net.DialTimeout("unix", fmt.Sprintf(path, display), 5*time.Second)
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	x := &x11{conn: conn}
	if err := x.setup(); err != nil {
		conn.Close()
		return nil, err
	}
	return x, nil
}

func (x *x11) Close() error { return x.conn.Close() }

// setup opens the connection: little-endian, protocol 11.0, no
// authorisation.
func (x *x11) setup() error {
	if _, err := x.conn.Write([]byte{'l', 0, 11, 0, 0, 0, 0, 0, 0, 0, 0, 0}); err != nil {
		return err
	}
	head := make([]byte, 8)
	if _, err := io.ReadFull(x.conn, head); err != nil {
		return err
	}
	data := make([]byte, 4*int(le.Uint16(head[6:])))
	if _, err := io.ReadFull(x.conn, data); err != nil {
		return err
	}
	switch head[0] {
	case 0: // failed, with a reason
		return fmt.Errorf("X server refused the connection: %s", data[:min(int(head[1]), len(data))])
	case 1:
	default: // wants authorisation
		return errors.New("X server wants authorisation")
	}
	// The first screen begins with its root window, after the fixed part,
	// the vendor's name and the pixmap formats.
	if len(data) < 32 {
		return errors.New("X server sent too short a setup")
	}
	off := 32 + pad4(int(le.Uint16(data[16:]))) + 8*int(data[21])
	if len(data) < off+4 {
		return errors.New("X server sent too short a setup")
	}
	x.root = le.Uint32(data[off:])
	return nil
}

func pad4(n int) int { return (n + 3) &^ 3 }

// request sends a request and returns its reply if it has one.
func (x *x11) request(req []byte, reply bool) ([]byte, error) {
	if _, err := x.conn.Write(req); err != nil {
		return nil, err
	}
	if !reply {
		return nil, nil
	}
	for {
		buf := make([]byte, 32)
		if _, err := io.ReadFull(x.conn, buf); err != nil {
			return nil, err
		}
		switch buf[0] {
		case 0:
			return nil, &x11Error{code: buf[1], major: buf[10]}
		case 1:
			more := make([]byte, 4*int(le.Uint32(buf[4:])))
			if _, err := io.ReadFull(x.conn, more); err != nil {
				return nil, err
			}
			return append(buf, more...), nil
		}
		// An event, though none were asked for.
	}
}

// atom returns the atom with the given name.
func (x *x11) atom(name string) (uint32, error) {
	req := make([]byte, 8+pad4(len(name)))
	req[0] = 16 // InternAtom, creating it if need be
	le.PutUint16(req[2:], uint16(len(req)/4))
	le.PutUint16(req[4:], uint16(len(name)))
	copy(req[8:], name)
	r, err := x.request(req, true)
	if err != nil {
		return 0, err
	}
	return le.Uint32(r[8:]), nil
}

// children returns the children of window w.
func (x *x11) children(w uint32) ([]uint32, error) {
	req := make([]byte, 8)
	req[0] = 15 // QueryTree
	le.PutUint16(req[2:], 2)
	le.PutUint32(req[4:], w)
	r, err := x.request(req, true)
	if err != nil {
		return nil, err
	}
	ws := make([]uint32, le.Uint16(r[16:]))
	for i := range ws {
		ws[i] = le.Uint32(r[32+4*i:])
	}
	return ws, nil
}

// Types of property.
const (
	x11Atom     = 4
	x11Cardinal = 6
	x11String   = 31
)

// property returns the value of property prop of window w if it is of the
// given type, up to 4*words bytes of it, and its format: whether it is a
// list of 8-, 16- or 32-bit values. The format is 0 if w has no such
// property.
func (x *x11) property(w, prop, typ, words uint32) (format byte, val []byte, err error) {
	req := make([]byte, 24)
	req[0] = 20 // GetProperty
	le.PutUint16(req[2:], 6)
	le.PutUint32(req[4:], w)
	le.PutUint32(req[8:], prop)
	le.PutUint32(req[12:], typ)
	le.PutUint32(req[20:], words)
	r, err := x.request(req, true)
	if err != nil {
		return 0, nil, err
	}
	if le.Uint32(r[8:]) != typ {
		return 0, nil, nil // none, or of another type
	}
	n := int(le.Uint32(r[16:])) * int(r[1]) / 8
	return r[1], r[32 : 32+n], nil
}

// cardinals returns the value of property prop of window w, a list of
// 32-bit numbers, up to words of them.
func (x *x11) cardinals(w, prop, typ, words uint32) ([]uint32, error) {
	format, val, err := x.property(w, prop, typ, words)
	if err != nil || format != 32 {
		return nil, err
	}
	vs := make([]uint32, len(val)/4)
	for i := range vs {
		vs[i] = le.Uint32(val[4*i:])
	}
	return vs, nil
}

// atoms returns the value of property prop of window w, a list of atoms.
func (x *x11) atoms(w, prop uint32) ([]uint32, error) {
	return x.cardinals(w, prop, x11Atom, 256) // as many as anyone sets
}

// closable returns the top-level windows that accept WM_DELETE_WINDOW.
func (x *x11) closable() ([]uint32, error) {
	protocols, err := x.atom("WM_PROTOCOLS")
	if err != nil {
		return nil, err
	}
	del, err := x.atom("WM_DELETE_WINDOW")
	if err != nil {
		return nil, err
	}
	top, err := x.children(x.root)
	if err != nil {
		return nil, err
	}
	var ws []uint32
	for _, w := range top {
		as, err := x.atoms(w, protocols)
		var xerr *x11Error
		if errors.As(err, &xerr) && xerr.code == x11BadWindow {
			continue // gone since
		} else if err != nil {
			return nil, err
		}
		if slices.Contains(as, del) {
			ws = append(ws, w)
		}
	}
	return ws, nil
}

// deleteWindow sends window w what a window manager sends it when the user
// presses its close button, and waits until the server has passed it on.
func (x *x11) deleteWindow(w uint32) error {
	protocols, err := x.atom("WM_PROTOCOLS")
	if err != nil {
		return err
	}
	del, err := x.atom("WM_DELETE_WINDOW")
	if err != nil {
		return err
	}
	req := make([]byte, 44)
	req[0] = 25 // SendEvent, not propagated
	le.PutUint16(req[2:], 11)
	le.PutUint32(req[4:], w)
	// An event mask of none sends the event to the client that made w.
	ev := req[12:]
	ev[0] = 33 // ClientMessage
	ev[1] = 32 // of 32-bit values
	le.PutUint32(ev[4:], w)
	le.PutUint32(ev[8:], protocols)
	le.PutUint32(ev[12:], del)
	// and CurrentTime, which is 0
	if _, err := x.request(req, false); err != nil {
		return err
	}
	_, err = x.request([]byte{43, 0, 1, 0}, true) // GetInputFocus, to wait
	return err
}
