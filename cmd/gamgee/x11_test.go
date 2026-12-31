//go:build linux && !nogui

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"net"
	"slices"
	"time"
)

// An x11 is a connection to an X server that speaks just enough of the protocol
// to do what a window manager does when the user presses a window's close
// button: send the window a WM_DELETE_WINDOW message.  It also reads what a
// window manager reads, the window's properties.  The tests run with no window
// manager, and cannot use Xlib, since a test cannot use cgo.
type x11 struct {
	conn    net.Conn
	root    uint32 // the first screen's root window
	resBase uint32 // base for client-allocated XIDs
	resMask uint32
	nextID  uint32
	events  [][]byte // events read while waiting for a reply
}

var le = binary.LittleEndian

// An x11Error is an error the server sent in answer to a request.
type x11Error struct{ code, major byte }

func (e *x11Error) Error() string {
	return fmt.Sprintf("X error %d in answer to request %d", e.code, e.major)
}

const (
	x11BadWindow = 3
	x11IOTimeout = 10 * time.Second
)

// dialX11 connects to the X server of the given display number, which must let
// local clients in without authorization, as an Xwayland started with no -auth
// does.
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
	_ = conn.SetDeadline(time.Now().Add(x11IOTimeout))
	x := &x11{conn: conn}
	if err := x.setup(); err != nil {
		conn.Close()
		return nil, err
	}
	return x, nil
}

func (x *x11) Close() error { return x.conn.Close() }

// setup opens the connection: little-endian, protocol 11.0, no authorization.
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
	default: // wants authorization
		return errors.New("X server wants authorisation")
	}
	// The first screen begins with its root window, after the fixed part,
	// the vendor's name, and the pixmap formats.
	if len(data) < 32 {
		return errors.New("X server sent too short a setup")
	}
	x.resBase = le.Uint32(data[4:])
	x.resMask = le.Uint32(data[8:])
	off := 32 + pad4(int(le.Uint16(data[16:]))) + 8*int(data[21])
	if len(data) < off+4 {
		return errors.New("X server sent too short a setup")
	}
	x.root = le.Uint32(data[off:])
	return nil
}

func (x *x11) newID() uint32 {
	x.nextID++
	return x.resBase | (x.nextID & x.resMask)
}

func pad4(n int) int { return (n + 3) &^ 3 }

// request sends a request and returns its reply if it has one.
func (x *x11) request(req []byte, reply bool) ([]byte, error) {
	_ = x.conn.SetDeadline(time.Now().Add(x11IOTimeout))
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
		default:
			x.events = append(x.events, buf)
		}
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
	x11Window   = 33
)

// property returns the value of property prop of window w if it is of the given
// type, up to 4*words bytes of it, and its format: whether it is a list of 8-,
// 16- or 32-bit values.  The format is 0 if w has no such property.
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

// cardinals returns the value of property prop of window w, a list of 32-bit
// numbers, up to words of them.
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

// geometry returns where window w lies on the root window, and its size.
func (x *x11) geometry(w uint32) (image.Rectangle, error) {
	req := make([]byte, 8)
	req[0] = 14 // GetGeometry
	le.PutUint16(req[2:], 2)
	le.PutUint32(req[4:], w)
	r, err := x.request(req, true)
	if err != nil {
		return image.Rectangle{}, err
	}
	size := image.Pt(int(le.Uint16(r[16:])), int(le.Uint16(r[18:])))
	req = make([]byte, 16)
	req[0] = 40 // TranslateCoordinates, of w's origin to the root's
	le.PutUint16(req[2:], 4)
	le.PutUint32(req[4:], w)
	le.PutUint32(req[8:], x.root)
	r, err = x.request(req, true)
	if err != nil {
		return image.Rectangle{}, err
	}
	at := image.Pt(int(int16(le.Uint16(r[12:]))), int(int16(le.Uint16(r[14:]))))
	return image.Rectangle{Min: at, Max: at.Add(size)}, nil
}

// An x11Pointer moves the pointer and presses its buttons as though the user
// did, through the XTEST extension.
type x11Pointer struct {
	x      *x11
	opcode byte // XTEST's
}

// hasExtension reports whether the server advertises the named X11 extension.
func (x *x11) hasExtension(name string) (bool, error) {
	req := make([]byte, 8+pad4(len(name)))
	req[0] = 98 // QueryExtension
	le.PutUint16(req[2:], uint16(len(req)/4))
	le.PutUint16(req[4:], uint16(len(name)))
	copy(req[8:], name)
	r, err := x.request(req, true)
	if err != nil {
		return false, err
	}
	return r[8] != 0, nil
}

// resizeWindow resizes window w to width by height, requests an Expose across
// it, and waits until the server has processed both requests.
func (x *x11) resizeWindow(w uint32, width, height int) error {
	req := make([]byte, 20)
	req[0] = 12 // ConfigureWindow
	le.PutUint16(req[2:], 5)
	le.PutUint32(req[4:], w)
	le.PutUint16(req[8:], 0x000C) // width | height
	le.PutUint32(req[12:], uint32(width))
	le.PutUint32(req[16:], uint32(height))
	if _, err := x.request(req, false); err != nil {
		return err
	}
	clr := make([]byte, 16)
	clr[0] = 61 // ClearArea
	clr[1] = 1  // exposures = True
	le.PutUint16(clr[2:], 4)
	le.PutUint32(clr[4:], w)
	if _, err := x.request(clr, false); err != nil {
		return err
	}
	_, err := x.request([]byte{43, 0, 1, 0}, true) // GetInputFocus, to wait
	return err
}

// pixel returns the RGB color of the pixel at (px, py) inside window w.
func (x *x11) pixel(w uint32, px, py int) (color.NRGBA, error) {
	req := make([]byte, 20)
	req[0] = 73 // GetImage
	req[1] = 2  // ZPixmap
	le.PutUint16(req[2:], 5)
	le.PutUint32(req[4:], w)
	le.PutUint16(req[8:], uint16(int16(px)))
	le.PutUint16(req[10:], uint16(int16(py)))
	le.PutUint16(req[12:], 1)
	le.PutUint16(req[14:], 1)
	le.PutUint32(req[16:], 0xFFFFFFFF)
	r, err := x.request(req, true)
	if err != nil {
		return color.NRGBA{}, err
	}
	if len(r) < 36 {
		return color.NRGBA{}, fmt.Errorf("short GetImage reply: %d bytes", len(r))
	}
	return color.NRGBA{R: r[34], G: r[33], B: r[32], A: 0xFF}, nil
}

// pointer returns an x11Pointer, if the server has XTEST.
func (x *x11) pointer() (*x11Pointer, error) {
	const name = "XTEST"
	req := make([]byte, 8+pad4(len(name)))
	req[0] = 98 // QueryExtension
	le.PutUint16(req[2:], uint16(len(req)/4))
	le.PutUint16(req[4:], uint16(len(name)))
	copy(req[8:], name)
	r, err := x.request(req, true)
	if err != nil {
		return nil, err
	}
	if r[8] == 0 {
		return nil, errors.New("X server has no XTEST")
	}
	return &x11Pointer{x: x, opcode: r[9]}, nil
}

// Kinds of input that an x11Pointer fakes.
const (
	x11ButtonPress   = 4
	x11ButtonRelease = 5
	x11MotionNotify  = 6
)

// fake has the server act on input of the given kind, and waits until it has.
// detail is the button pressed or released; a motion is to pt on the root
// window.
func (p *x11Pointer) fake(kind, detail byte, pt image.Point) error {
	req := make([]byte, 36)
	req[0] = p.opcode
	req[1] = 2 // FakeInput
	le.PutUint16(req[2:], 9)
	req[4] = kind
	req[5] = detail
	// at once (time 0), on the root window
	le.PutUint32(req[12:], p.x.root)
	le.PutUint16(req[24:], uint16(int16(pt.X)))
	le.PutUint16(req[26:], uint16(int16(pt.Y)))
	if _, err := p.x.request(req, false); err != nil {
		return err
	}
	_, err := p.x.request([]byte{43, 0, 1, 0}, true) // GetInputFocus, to wait
	return err
}

func (p *x11Pointer) move(pt image.Point) error { return p.fake(x11MotionNotify, 0, pt) }
func (p *x11Pointer) press(b byte) error        { return p.fake(x11ButtonPress, b, image.Point{}) }
func (p *x11Pointer) release(b byte) error      { return p.fake(x11ButtonRelease, b, image.Point{}) }

// X11 event codes and masks used by the XDND test client.
const (
	x11PropertyNotify   = 28
	x11SelectionRequest = 30
	x11SelectionNotify  = 31
	x11ClientMessage    = 33

	x11PropertyDelete     = 1
	x11PropertyChangeMask = 1 << 22
)

func (x *x11) createWindow() (uint32, error) {
	wid := x.newID()
	req := make([]byte, 32)
	req[0] = 1 // CreateWindow
	le.PutUint16(req[2:], 8)
	le.PutUint32(req[4:], wid)
	le.PutUint32(req[8:], x.root)
	le.PutUint16(req[16:], 1) // width
	le.PutUint16(req[18:], 1) // height
	le.PutUint16(req[22:], 2) // InputOnly
	if _, err := x.request(req, false); err != nil {
		return 0, err
	}
	return wid, nil
}

func (x *x11) changeEventMask(w, mask uint32) error {
	req := make([]byte, 16)
	req[0] = 2 // ChangeWindowAttributes
	le.PutUint16(req[2:], 4)
	le.PutUint32(req[4:], w)
	le.PutUint32(req[8:], 1<<11) // CWEventMask
	le.PutUint32(req[12:], mask)
	_, err := x.request(req, false)
	return err
}

func (x *x11) changeProperty(w, prop, typ uint32, format byte, data []byte) error {
	req := make([]byte, 24+pad4(len(data)))
	req[0] = 18 // ChangeProperty, Replace
	le.PutUint16(req[2:], uint16(len(req)/4))
	le.PutUint32(req[4:], w)
	le.PutUint32(req[8:], prop)
	le.PutUint32(req[12:], typ)
	req[16] = format
	le.PutUint32(req[20:], uint32(len(data)/(int(format)/8)))
	copy(req[24:], data)
	_, err := x.request(req, false)
	return err
}

func (x *x11) setSelectionOwner(owner, selection uint32) error {
	req := make([]byte, 16)
	req[0] = 22 // SetSelectionOwner
	le.PutUint16(req[2:], 4)
	le.PutUint32(req[4:], owner)
	le.PutUint32(req[8:], selection)
	_, err := x.request(req, false)
	return err
}

func (x *x11) sendEvent(dest uint32, ev []byte) error {
	req := make([]byte, 44)
	req[0] = 25 // SendEvent, not propagated
	le.PutUint16(req[2:], 11)
	le.PutUint32(req[4:], dest)
	copy(req[12:], ev[:32])
	_, err := x.request(req, false)
	return err
}

func (x *x11) sendClientMessage(dest, evWin, msgType uint32, d [5]uint32) error {
	ev := make([]byte, 32)
	ev[0] = x11ClientMessage
	ev[1] = 32
	le.PutUint32(ev[4:], evWin)
	le.PutUint32(ev[8:], msgType)
	for i, v := range d {
		le.PutUint32(ev[12+4*i:], v)
	}
	return x.sendEvent(dest, ev)
}

func (x *x11) sendSelectionNotify(requestor, selection, target, prop, ts uint32) error {
	ev := make([]byte, 32)
	ev[0] = x11SelectionNotify
	le.PutUint32(ev[4:], ts)
	le.PutUint32(ev[8:], requestor)
	le.PutUint32(ev[12:], selection)
	le.PutUint32(ev[16:], target)
	le.PutUint32(ev[20:], prop)
	return x.sendEvent(requestor, ev)
}

func (x *x11) nextEvent() ([]byte, error) {
	if len(x.events) > 0 {
		ev := x.events[0]
		x.events = x.events[1:]
		return ev, nil
	}
	_ = x.conn.SetDeadline(time.Now().Add(x11IOTimeout))
	buf := make([]byte, 32)
	if _, err := io.ReadFull(x.conn, buf); err != nil {
		return nil, err
	}
	if buf[0] == 0 {
		return nil, &x11Error{code: buf[1], major: buf[10]}
	}
	return buf, nil
}

func (x *x11) waitClientMessage(msgType uint32) ([5]uint32, error) {
	for {
		ev, err := x.nextEvent()
		if err != nil {
			return [5]uint32{}, err
		}
		if ev[0]&0x7f == x11ClientMessage && le.Uint32(ev[8:]) == msgType {
			var d [5]uint32
			for i := range d {
				d[i] = le.Uint32(ev[12+4*i:])
			}
			return d, nil
		}
	}
}

func (x *x11) waitSelectionRequest(selection uint32) (requestor, target, prop, ts uint32, err error) {
	for {
		ev, err := x.nextEvent()
		if err != nil {
			return 0, 0, 0, 0, err
		}
		if ev[0]&0x7f == x11SelectionRequest && le.Uint32(ev[16:]) == selection {
			return le.Uint32(ev[12:]), le.Uint32(ev[20:]), le.Uint32(ev[24:]), le.Uint32(ev[4:]), nil
		}
	}
}

func (x *x11) waitPropertyDelete(w, prop uint32) error {
	for {
		ev, err := x.nextEvent()
		if err != nil {
			return err
		}
		if ev[0]&0x7f == x11PropertyNotify && le.Uint32(ev[4:]) == w && le.Uint32(ev[8:]) == prop && ev[16] == x11PropertyDelete {
			return nil
		}
	}
}
