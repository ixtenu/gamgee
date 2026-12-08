package core

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"unicode/utf8"

	"github.com/ixtenu/gamgee/internal/proto"
)

// TestSnarfLarge checks that Timportsnarf and Texportsnarf transfer snarf
// buffers larger than SNARFSIZE (32000) and larger than 65535 bytes without
// truncating, warning, or losing multi-byte UTF-8 characters.
func TestSnarfLarge(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// Both rune and byte counts exceed 65535, and they differ.
	imported := strings.Repeat("héllo world 0123456789\n", 3000) // 69000 runes, 72000 bytes
	importedRunes := utf8.RuneCountInString(imported)
	if len(imported) <= 65535 || importedRunes <= 65535 || len(imported) == importedRunes {
		t.Fatalf("bad imported test payload: %d bytes, %d runes", len(imported), importedRunes)
	}

	// File larger than 65535 bytes to snarf with Tsnarf and export via
	// Texportsnarf.
	fromDisk := strings.Repeat("αβγδεζηθικλμνξοπ\n", 2500) // 42500 runes, 82500 bytes
	fromDiskRunes := utf8.RuneCountInString(fromDisk)
	if len(fromDisk) <= 65535 || fromDiskRunes <= SNARFSIZE {
		t.Fatalf("bad disk test payload: %d bytes, %d runes", len(fromDisk), fromDiskRunes)
	}
	writeFile(t, "dst", "")
	writeFile(t, "src", fromDisk)

	synctest.Test(t, func(t *testing.T) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()

		send := func(typ proto.Tmesg, args ...any) {
			b := make([]byte, 3)
			b[0] = byte(typ)
			for _, x := range args {
				switch x := x.(type) {
				case uint16:
					b = binary.LittleEndian.AppendUint16(b, x)
				case uint32:
					b = binary.LittleEndian.AppendUint32(b, x)
				case uint64:
					b = binary.LittleEndian.AppendUint64(b, x)
				default:
					t.Fatalf("bad type in send: %T", x)
				}
			}
			binary.LittleEndian.PutUint16(b[1:], uint16(len(b)-3))
			if _, err := inW.Write(b); err != nil {
				t.Fatalf("write %v: %v", typ, err)
			}
		}

		frames := make(chan *proto.Hframe, 64)
		readErr := make(chan error, 1)
		go func() {
			for {
				m, err := proto.ReadHframe(outR)
				if err != nil {
					readErr <- err
					close(frames)
					return
				}
				frames <- m
			}
		}()

		var stderr bytes.Buffer
		hostDone := make(chan string, 1)
		go func() {
			status := Run(Config{Files: []string{"dst", "src"}}, inR, outW, &stderr)
			outW.Close()
			inR.Close()
			hostDone <- status
		}()

		// readUntil drains host messages, acknowledging Hack, until a
		// frame of want arrives.
		readUntil := func(want proto.Hmesg) *proto.Hframe {
			t.Helper()
			for m := range frames {
				if m.Typ == proto.Hack {
					send(proto.Tack)
				}
				if m.Typ == want {
					return m
				}
			}
			t.Fatalf("EOF waiting for %v", want)
			return nil
		}

		// Startup: Hversion, Hnewname/Hmovname for dst (tag 0) and src
		// (tag 1), then Tstartcmdfile (tag 2).
		send(proto.Tversion, uint16(2))
		send(proto.Tstartcmdfile, uint64(CmdFile))
		readUntil(proto.Hunlock)

		// Bind dst (tag 0) and src (tag 1).
		send(proto.Tstartfile, uint16(0), uint64(0x2000))
		readUntil(proto.Hunlock)
		send(proto.Tstartfile, uint16(1), uint64(0x2001))
		readUntil(proto.Hunlock)

		// Import >65535 bytes via Timportsnarf; Hsnarflen must report
		// the rune count.
		send(proto.Timportsnarf, uint32(len(imported)))
		if _, err := inW.Write([]byte(imported)); err != nil {
			t.Fatalf("write Timportsnarf payload: %v", err)
		}
		m := readUntil(proto.Hsnarflen)
		if got := int(binary.LittleEndian.Uint32(m.Data)); got != importedRunes {
			t.Errorf("Hsnarflen = %d, want %d", got, importedRunes)
		}

		// Export via Texportsnarf; Hsnarf must carry all bytes intact.
		send(proto.Texportsnarf)
		m = readUntil(proto.Hsnarf)
		if got := int(binary.LittleEndian.Uint32(m.Data)); got != len(imported) {
			t.Errorf("Hsnarf length = %d, want %d", got, len(imported))
		}
		if string(m.Extra) != imported {
			t.Errorf("Hsnarf payload mismatch: got %d bytes, want %d bytes", len(m.Extra), len(imported))
		}

		// Paste the imported snarf buffer into dst (tag 0) and write it
		// to disk.
		send(proto.Tpaste, uint16(0), uint32(0))
		readUntil(proto.Hunlockfile)
		send(proto.Twrite, uint16(0))
		readUntil(proto.Hunlock)

		// Snarf all of src (tag 1, >65535 bytes) and export it via
		// Texportsnarf.  There must be no truncation warning.
		send(proto.Tsnarf, uint16(1), uint32(0), uint32(fromDiskRunes))
		send(proto.Texportsnarf)
		m = readUntil(proto.Hsnarf)
		if got := int(binary.LittleEndian.Uint32(m.Data)); got != len(fromDisk) {
			t.Errorf("Hsnarf from disk length = %d, want %d", got, len(fromDisk))
		}
		if string(m.Extra) != fromDisk {
			t.Errorf("Hsnarf from disk payload mismatch: got %d bytes, want %d bytes", len(m.Extra), len(fromDisk))
		}
		// Flush the command window and verify nothing (such as a
		// truncation warning) was printed to it.
		send(proto.Tcmd, uint32(0))
		for m := range frames {
			if m.Typ == proto.Hack {
				send(proto.Tack)
			}
			if (m.Typ == proto.Hgrow || m.Typ == proto.Hgrowdata) && binary.LittleEndian.Uint16(m.Data) == 2 {
				t.Errorf("unexpected command-window output after Texportsnarf: %v", m)
			}
			if m.Typ == proto.Hunlock {
				break
			}
		}

		send(proto.Texit)
		inW.Close()
		for range frames {
		}
		outR.Close()
		if status := <-hostDone; status != "0" {
			t.Errorf("host status = %q, want 0", status)
		}
		if stderr.Len() != 0 {
			t.Errorf("unexpected stderr: %q", stderr.String())
		}
	})

	got, err := os.ReadFile("dst")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != imported {
		t.Errorf("dst on disk mismatch: got %d bytes, want %d bytes", len(got), len(imported))
	}
}

// TestRcvEOFInRawPayload checks that rcv returns 0 cleanly without corrupting
// host state when EOF arrives while reading the raw bytes that follow
// Timportsnarf or Tcmd.
func TestRcvEOFInRawPayload(t *testing.T) {
	t.Run("Timportsnarf", func(t *testing.T) {
		var msg []byte
		msg = append(msg, byte(Timportsnarf), 4, 0)
		msg = binary.LittleEndian.AppendUint32(msg, 10)
		msg = append(msg, "abc"...) // 7 bytes short before EOF

		var out bytes.Buffer
		s := newSam(bytes.NewReader(msg), &out, io.Discard)
		s.bufinsert(&s.snarfbuf, 0, []rune("keep"))
		if r := s.rcv(); r != 0 {
			t.Errorf("rcv = %d, want 0", r)
		}
		if got := string(s.snarfbuf.c); got != "keep" {
			t.Errorf("snarfbuf = %q, want %q", got, "keep")
		}
		if out.Len() != 0 {
			t.Errorf("unexpected output: %x", out.Bytes())
		}
	})

	t.Run("Tcmd", func(t *testing.T) {
		var msg []byte
		msg = append(msg, byte(Tcmd), 4, 0)
		msg = binary.LittleEndian.AppendUint32(msg, 10)
		msg = append(msg, "1d\n"...) // 7 bytes short before EOF

		var out bytes.Buffer
		s := newSam(bytes.NewReader(msg), &out, io.Discard)
		if r := s.rcv(); r != 0 {
			t.Errorf("rcv = %d, want 0", r)
		}
		if len(s.cmdq) != 0 || s.termlocked != 0 {
			t.Errorf("cmdq = %v, termlocked = %d; want empty and 0", s.cmdq, s.termlocked)
		}
		if out.Len() != 0 {
			t.Errorf("unexpected output: %x", out.Bytes())
		}
	})

	t.Run("Tlayout", func(t *testing.T) {
		var msg []byte
		msg = append(msg, byte(Tlayout), 4, 0)
		msg = binary.LittleEndian.AppendUint32(msg, 10)
		msg = append(msg, "{}"...) // 8 bytes short before EOF

		var out bytes.Buffer
		s := newSam(bytes.NewReader(msg), &out, io.Discard)
		s.waitlayout = true
		if r := s.rcv(); r != 0 {
			t.Errorf("rcv = %d, want 0", r)
		}
		if !s.waitlayout {
			t.Errorf("waitlayout = false, want true on truncated Tlayout")
		}
		if out.Len() != 0 {
			t.Errorf("unexpected output: %x", out.Bytes())
		}
	})
}
