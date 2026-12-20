//go:build linux && !nogui

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
)

// A waylandProxy sits between a Wayland client and headless weston, forwarding
// messages and ancillary file descriptors unchanged while tracking the client's
// xdg_toplevel object ID so a test can inject an xdg_toplevel.close event as a
// compositor does when the user clicks the close button.
type waylandProxy struct {
	socket   string
	upstream string
	ln       *net.UnixListener

	mu     sync.Mutex
	closed bool
	conns  []*waylandConn
	wg     sync.WaitGroup
}

// Wayland uses host byte order on the wire.
var ne = binary.NativeEndian

// Wayland object IDs and opcodes inspected or synthesized by the proxy.
const (
	wlDisplayID = 1

	wlDisplayGetRegistry = 1 // client -> server: new_id(wl_registry)
	wlDisplayDeleteID    = 1 // server -> client: uint32(id)

	wlRegistryBind = 0 // client -> server: name, interface, version, new_id

	wlXdgWmBaseDestroy       = 0 // client -> server
	wlXdgWmBaseGetXdgSurface = 2 // client -> server: new_id(xdg_surface), surface

	wlXdgSurfaceDestroy     = 0 // client -> server
	wlXdgSurfaceGetToplevel = 1 // client -> server: new_id(xdg_toplevel)

	wlXdgToplevelDestroy = 0 // client -> server
	wlXdgToplevelClose   = 1 // server -> client
)

// startWaylandProxy listens on a fresh Unix socket and proxies Wayland
// connections to upstream for the length of the test.
func startWaylandProxy(t *testing.T, upstream string) *waylandProxy {
	t.Helper()
	sock := filepath.Join(testTempDir(t), "wl")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	p := &waylandProxy{socket: sock, upstream: upstream, ln: ln}
	p.wg.Add(1)
	go p.accept()
	t.Cleanup(p.close)
	return p
}

func (p *waylandProxy) close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	conns := slices.Clone(p.conns)
	p.mu.Unlock()

	p.ln.Close()
	for _, c := range conns {
		c.close()
	}
	p.wg.Wait()
}

func (p *waylandProxy) accept() {
	defer p.wg.Done()
	for {
		client, err := p.ln.AcceptUnix()
		if err != nil {
			return
		}
		server, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: p.upstream, Net: "unix"})
		if err != nil {
			client.Close()
			continue
		}
		c := newWaylandConn(client, server)
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			c.close()
			return
		}
		p.conns = append(p.conns, c)
		p.wg.Add(1)
		p.mu.Unlock()
		go p.serve(c)
	}
}

func (p *waylandProxy) serve(c *waylandConn) {
	defer func() {
		c.close()
		p.mu.Lock()
		if i := slices.Index(p.conns, c); i >= 0 {
			p.conns = slices.Delete(p.conns, i, i+1)
		}
		p.mu.Unlock()
		p.wg.Done()
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = c.forwardServer()
		c.close()
	}()
	_ = c.forwardClient()
	c.close()
	<-done
}

// activeToplevel returns the sole active xdg_toplevel across proxied
// connections, and the total count of active toplevels.
func (p *waylandProxy) activeToplevel() (conn *waylandConn, id uint32, count int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		if tid, n := c.activeToplevel(); n > 0 {
			conn, id = c, tid
			count += n
		}
	}
	return conn, id, count
}

// closeWindow sends an xdg_toplevel.close event to the editor's Wayland window,
// as a compositor does when the user clicks its close button.
func (p *waylandProxy) closeWindow(e *editor) {
	e.t.Helper()
	var conn *waylandConn
	var id uint32
	e.waitFor("the editor's Wayland window", func() bool {
		var n int
		conn, id, n = p.activeToplevel()
		if n > 1 {
			e.t.Fatalf("%d Wayland windows on proxy, want 1", n)
		}
		return n == 1
	})
	if err := conn.sendClose(id); err != nil {
		e.t.Fatal(err)
	}
}

// A waylandConn is one proxied client-to-compositor Wayland connection.
type waylandConn struct {
	client    *net.UnixConn
	server    *net.UnixConn
	closeOnce sync.Once
	writeMu   sync.Mutex // serializes writes to client

	mu          sync.Mutex
	registries  map[uint32]bool
	wmBases     map[uint32]bool
	xdgSurfaces map[uint32]bool
	toplevels   map[uint32]bool
}

func newWaylandConn(client, server *net.UnixConn) *waylandConn {
	return &waylandConn{
		client:      client,
		server:      server,
		registries:  make(map[uint32]bool),
		wmBases:     make(map[uint32]bool),
		xdgSurfaces: make(map[uint32]bool),
		toplevels:   make(map[uint32]bool),
	}
}

func (c *waylandConn) close() {
	c.closeOnce.Do(func() {
		c.client.Close()
		c.server.Close()
	})
}

func (c *waylandConn) activeToplevel() (id uint32, count int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for tid := range c.toplevels {
		id = tid
		count++
	}
	return id, count
}

func (c *waylandConn) sendClose(id uint32) error {
	var msg [8]byte
	ne.PutUint32(msg[0:4], id)
	ne.PutUint32(msg[4:8], uint32(len(msg))<<16|wlXdgToplevelClose)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writeWaylandChunk(c.client, msg[:], nil)
}

func (c *waylandConn) forwardClient() error {
	buf := make([]byte, 32*1024)
	oob := make([]byte, syscall.CmsgSpace(64*4))
	var pending []byte
	for {
		data, fds, err := readWaylandChunk(c.client, buf, oob)
		if err != nil {
			return err
		}
		// Inspect before forwarding so the toplevel ID is recorded
		// before the compositor replies with xdg_surface.configure.
		pending = append(pending, data...)
		off := 0
		for len(pending)-off >= 8 {
			size := int(ne.Uint32(pending[off+4:off+8]) >> 16)
			if size < 8 || size%4 != 0 {
				closeFDs(fds)
				return fmt.Errorf("wayland proxy: bad client message size %d", size)
			}
			if len(pending)-off < size {
				break
			}
			c.inspectClient(pending[off : off+size])
			off += size
		}
		pending = append(pending[:0], pending[off:]...)
		if err := writeWaylandChunk(c.server, data, fds); err != nil {
			return err
		}
	}
}

func (c *waylandConn) forwardServer() error {
	buf := make([]byte, 32*1024)
	oob := make([]byte, syscall.CmsgSpace(64*4))
	var pending []byte
	var pendingFDs []int
	defer func() { closeFDs(pendingFDs) }()
	for {
		data, fds, err := readWaylandChunk(c.server, buf, oob)
		if err != nil {
			return err
		}
		pending = append(pending, data...)
		pendingFDs = append(pendingFDs, fds...)
		off := 0
		for len(pending)-off >= 8 {
			size := int(ne.Uint32(pending[off+4:off+8]) >> 16)
			if size < 8 || size%4 != 0 {
				return fmt.Errorf("wayland proxy: bad server message size %d", size)
			}
			if len(pending)-off < size {
				break
			}
			c.inspectServer(pending[off : off+size])
			off += size
		}
		// Forward only complete messages so sendClose always injects on
		// a message boundary.
		if off > 0 {
			sendFDs := pendingFDs
			pendingFDs = nil
			c.writeMu.Lock()
			werr := writeWaylandChunk(c.client, pending[:off], sendFDs)
			c.writeMu.Unlock()
			if werr != nil {
				return werr
			}
			pending = append(pending[:0], pending[off:]...)
		}
	}
}

func (c *waylandConn) inspectClient(msg []byte) {
	obj := ne.Uint32(msg[0:4])
	op := uint16(ne.Uint32(msg[4:8]) & 0xffff)
	payload := msg[8:]

	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case obj == wlDisplayID && op == wlDisplayGetRegistry:
		if len(payload) >= 4 {
			c.registries[ne.Uint32(payload[0:4])] = true
		}
	case c.registries[obj] && op == wlRegistryBind:
		if len(payload) < 4 {
			return
		}
		iface, rest, ok := parseWaylandString(payload[4:])
		if ok && len(rest) >= 8 && iface == "xdg_wm_base" {
			c.wmBases[ne.Uint32(rest[4:8])] = true
		}
	case c.wmBases[obj]:
		switch op {
		case wlXdgWmBaseDestroy:
			delete(c.wmBases, obj)
		case wlXdgWmBaseGetXdgSurface:
			if len(payload) >= 4 {
				c.xdgSurfaces[ne.Uint32(payload[0:4])] = true
			}
		}
	case c.xdgSurfaces[obj]:
		switch op {
		case wlXdgSurfaceDestroy:
			delete(c.xdgSurfaces, obj)
		case wlXdgSurfaceGetToplevel:
			if len(payload) >= 4 {
				c.toplevels[ne.Uint32(payload[0:4])] = true
			}
		}
	case c.toplevels[obj] && op == wlXdgToplevelDestroy:
		delete(c.toplevels, obj)
	}
}

func (c *waylandConn) inspectServer(msg []byte) {
	obj := ne.Uint32(msg[0:4])
	op := uint16(ne.Uint32(msg[4:8]) & 0xffff)
	payload := msg[8:]
	if obj != wlDisplayID || op != wlDisplayDeleteID || len(payload) < 4 {
		return
	}
	id := ne.Uint32(payload[0:4])
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.registries, id)
	delete(c.wmBases, id)
	delete(c.xdgSurfaces, id)
	delete(c.toplevels, id)
}

// parseWaylandString decodes a Wayland wire string (a 32-bit length including
// the terminating NUL, followed by 4-byte-aligned bytes) and returns the
// unencoded string and the remaining bytes.
func parseWaylandString(b []byte) (string, []byte, bool) {
	if len(b) < 4 {
		return "", nil, false
	}
	n := ne.Uint32(b[:4])
	if n == 0 {
		return "", b[4:], true
	}
	if n > uint32(len(b)-4) {
		return "", nil, false
	}
	padded := pad4(int(n))
	if 4+padded > len(b) {
		return "", nil, false
	}
	return strings.TrimSuffix(string(b[4:4+int(n)]), "\x00"), b[4+padded:], true
}

func readWaylandChunk(conn *net.UnixConn, buf, oob []byte) ([]byte, []int, error) {
	n, oobn, flags, _, err := conn.ReadMsgUnix(buf, oob)
	if err != nil {
		return nil, nil, err
	}
	var fds []int
	if oobn > 0 {
		msgs, perr := syscall.ParseSocketControlMessage(oob[:oobn])
		if perr != nil {
			return nil, nil, perr
		}
		for _, m := range msgs {
			if m.Header.Level == syscall.SOL_SOCKET && m.Header.Type == syscall.SCM_RIGHTS {
				rfds, perr := syscall.ParseUnixRights(&m)
				if perr != nil {
					closeFDs(fds)
					return nil, nil, perr
				}
				for _, fd := range rfds {
					syscall.CloseOnExec(fd)
				}
				fds = append(fds, rfds...)
			}
		}
	}
	if flags&syscall.MSG_CTRUNC != 0 {
		closeFDs(fds)
		return nil, nil, errors.New("wayland proxy: control message truncated")
	}
	if n == 0 && len(fds) == 0 {
		return nil, nil, io.EOF
	}
	return buf[:n], fds, nil
}

func writeWaylandChunk(conn *net.UnixConn, data []byte, fds []int) error {
	defer closeFDs(fds)
	var oob []byte
	if len(fds) > 0 {
		oob = syscall.UnixRights(fds...)
	}
	for len(data) > 0 || len(oob) > 0 {
		n, _, err := conn.WriteMsgUnix(data, oob, nil)
		if err != nil {
			return err
		}
		if n == 0 && len(oob) == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
		oob = nil
	}
	return nil
}

func closeFDs(fds []int) {
	for _, fd := range fds {
		syscall.Close(fd)
	}
}
