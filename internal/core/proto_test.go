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

// TestJumpOriginProtocol checks Tview, Hjumpto, FeatureJumpOrigin gating,
// origin tracking across edits (including snapping to start of line when a
// deletion crosses a saved origin), B samefile:line origin preservation, and
// ignoring Tview for unknown tags.
func TestJumpOriginProtocol(t *testing.T) {
	runCase := func(t *testing.T, withFeature bool) []string {
		t.Helper()
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)

		var content strings.Builder
		for i := 1; i <= 20; i++ {
			content.WriteString("line ")
			content.WriteByte(byte('0' + i/10))
			content.WriteByte(byte('0' + i%10))
			content.WriteByte('\n')
		}
		writeFile(t, "a.txt", content.String())

		var got []string
		synctest.Test(t, func(t *testing.T) {
			inR, inW := io.Pipe()
			outR, outW := io.Pipe()
			term := NewTerm(outR, inW)

			done := make(chan string, 1)
			go func() {
				status := Run(Config{Files: []string{"a.txt"}}, inR, outW, io.Discard)
				outW.Close()
				inR.Close()
				done <- status
			}()

			term.Send(proto.Tversion, uint16(2))
			if withFeature {
				term.Send(proto.Tfeatures, uint32(proto.FeatureOptions|proto.FeatureConfig|proto.FeatureLayout|proto.FeatureJumpOrigin))
			}
			wait := func() []string {
				var lines []string
				for {
					batch := term.Wait()
					lines = append(lines, batch...)
					acked := false
					for _, l := range batch {
						if l == "Hack" {
							term.Send(proto.Tack)
							acked = true
						}
					}
					if !acked {
						return lines
					}
				}
			}
			term.Send(proto.Tstartcmdfile, uint64(CmdFile))
			wait()

			// Open a.txt (tag 0).  Each "line NN\n" is 8 runes.
			term.Send(proto.Tstartfile, uint16(0), uint64(0x2000))
			wait()

			// Report scroll origin at line 5 (offset 32) and jump to line 15
			// via B a.txt:15.
			if withFeature {
				term.Send(proto.Tview, uint16(0), uint32(32))
				// Unknown tag must be ignored silently without hiccough.
				term.Send(proto.Tview, uint16(99), uint32(10))
			}
			term.Send(proto.Tworkfile, uint16(0), uint32(40), uint32(48)) // line 6
			term.Cmd("B a.txt:15\n")
			wait()

			// Insert 4 runes at start of file (leaving dot at #0,#4);
			// saved origin 32 shifts to 36 and saved dot [40,48] shifts to
			// [44,52].
			term.Cmd("0a/xxxx/\n")
			wait()

			// Report current scroll origin (offset 80) before stepping
			// back, then step forward to confirm dot (#0,#4) and origin 80
			// were saved in the forward slot.
			if withFeature {
				term.Send(proto.Tview, uint16(0), uint32(80))
			}
			term.Cmd("j\n")
			for _, line := range wait() {
				if strings.HasPrefix(line, "Hjumpto ") || strings.HasPrefix(line, "Hmoveto ") {
					got = append(got, "back1: "+line)
				}
			}

			term.Cmd("j-\n")
			for _, line := range wait() {
				if strings.HasPrefix(line, "Hjumpto ") || strings.HasPrefix(line, "Hmoveto ") {
					got = append(got, "fwd1: "+line)
				}
			}

			// Delete across the saved origin 36 (delete runes [30, 40), which
			// cuts across the newline before line 5).  Saved origin should snap
			// back to the start of line 4 (offset 28 = 4 + 3*8).
			term.Cmd("#30,#40d\n")
			wait()

			term.Cmd("j\n")
			for _, line := range wait() {
				if strings.HasPrefix(line, "Hjumpto ") || strings.HasPrefix(line, "Hmoveto ") {
					got = append(got, "back2: "+line)
				}
			}

			term.Send(proto.Texit)
			wait()
			outR.Close()
			inW.Close()
			if status := <-done; status != "0" {
				t.Errorf("host status = %q, want 0", status)
			}
		})
		return got
	}

	t.Run("withFeature", func(t *testing.T) {
		got := runCase(t, true)
		want := []string{
			"back1: Hjumpto tag=0 p=44 origin=36",
			"fwd1: Hjumpto tag=0 p=0 origin=80",
			"back2: Hjumpto tag=0 p=34 origin=28",
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	})

	t.Run("withoutFeature", func(t *testing.T) {
		got := runCase(t, false)
		want := []string{
			"back1: Hmoveto tag=0 p=44",
			"fwd1: Hmoveto tag=0 p=0",
			"back2: Hmoveto tag=0 p=34",
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	})
}

// TestOversizedHostFrames checks that long search patterns (Hsetpat) and long
// file names (Hmovname) stay within DATASIZE bytes on the wire instead of
// emitting invalid frames or panicking in outsend.
func TestOversizedHostFrames(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// 1500 3-byte runes = 4500 UTF-8 bytes (> 2*DATASIZE, within BLOCKSIZE).
	longPat := strings.Repeat("世", 1500)
	longName := strings.Repeat("界", 1500)
	writeFile(t, "a.txt", longPat+"\n")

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

		sendCmd := func(cmd string) {
			send(proto.Tcmd, uint32(len(cmd)))
			if _, err := inW.Write([]byte(cmd)); err != nil {
				t.Fatalf("write Tcmd: %v", err)
			}
		}

		frames := make(chan *proto.Hframe, 64)
		go func() {
			for {
				m, err := proto.ReadHframe(outR)
				if err != nil {
					close(frames)
					return
				}
				frames <- m
			}
		}()

		var stderr bytes.Buffer
		done := make(chan string, 1)
		go func() {
			status := Run(Config{Files: []string{"a.txt"}}, inR, outW, &stderr)
			outW.Close()
			inR.Close()
			done <- status
		}()

		readUntilUnlock := func() []*proto.Hframe {
			t.Helper()
			var got []*proto.Hframe
			for m := range frames {
				if len(m.Data) > DATASIZE {
					t.Errorf("frame %v payload %d bytes exceeds DATASIZE (%d)", m.Typ, len(m.Data), DATASIZE)
				}
				got = append(got, m)
				if m.Typ == proto.Hack {
					send(proto.Tack)
				}
				if m.Typ == proto.Hunlock {
					return got
				}
			}
			t.Fatalf("EOF waiting for Hunlock (stderr=%q)", stderr.String())
			return nil
		}

		send(proto.Tversion, uint16(2))
		send(proto.Tfeatures, uint32(proto.FeatureOptions))
		send(proto.Tstartcmdfile, uint64(CmdFile))
		readUntilUnlock()
		send(proto.Tstartfile, uint16(0), uint64(0x2000))
		readUntilUnlock()

		// Long search pattern -> Hsetpat.
		sendCmd("/" + longPat + "/\n")
		got := readUntilUnlock()
		sawPat := false
		for _, m := range got {
			if m.Typ == proto.Hsetpat {
				sawPat = true
				if !utf8.Valid(m.Data) {
					t.Errorf("Hsetpat payload is not valid UTF-8")
				}
			}
		}
		if !sawPat {
			t.Error("expected Hsetpat after search")
		}

		// Long file name -> Hmovname (both directly and during undo).
		sendCmd("f " + longName + "\n")
		got = readUntilUnlock()
		sawName := false
		for _, m := range got {
			if m.Typ == proto.Hmovname {
				sawName = true
				if len(m.Data) < 2 || !utf8.Valid(m.Data[2:]) {
					t.Errorf("Hmovname payload is not valid UTF-8")
				}
			}
		}
		if !sawName {
			t.Error("expected Hmovname after f")
		}

		// Undo and redo the rename while outbuffered is true.
		sendCmd("u\n")
		readUntilUnlock()
		sendCmd("u-\n")
		readUntilUnlock()

		send(proto.Texit)
		for range frames {
		}
		outR.Close()
		inW.Close()
		if status := <-done; status != "0" {
			t.Errorf("host status = %q (stderr=%q), want 0", status, stderr.String())
		}
	})
}

// TestTermWriteLong checks that graphical-mode diagnostic output exceeding
// STRSIZE (4096 runes) neither overflows the stack before Tstartcmdfile nor
// panics in loginsert once the command file exists.
func TestTermWriteLong(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// 1. After Tstartcmdfile: an error message longer than STRSIZE (such as
	// reloading a file whose name is close to STRSIZE) must be written to
	// s.cmd without panicking in loginsert.
	t.Run("afterCmdFile", func(t *testing.T) {
		// Fits in STRSIZE as a file name, but error_r wraps it past
		// STRSIZE when os.Open fails with ENAMETOOLONG.
		longName := "/" + strings.Repeat("a", STRSIZE-5)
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
					}
				}
				binary.LittleEndian.PutUint16(b[1:], uint16(len(b)-3))
				_, _ = inW.Write(b)
			}

			frames := make(chan *proto.Hframe, 64)
			go func() {
				for {
					m, err := proto.ReadHframe(outR)
					if err != nil {
						close(frames)
						return
					}
					frames <- m
				}
			}()

			var stderr bytes.Buffer
			done := make(chan string, 1)
			go func() {
				status := Run(Config{Files: []string{longName}}, inR, outW, &stderr)
				outW.Close()
				inR.Close()
				done <- status
			}()

			readUntilUnlock := func() {
				t.Helper()
				for m := range frames {
					if m.Typ == proto.Hack {
						send(proto.Tack)
					}
					if m.Typ == proto.Hunlock {
						return
					}
				}
				t.Fatalf("EOF waiting for Hunlock (stderr=%q)", stderr.String())
			}

			send(proto.Tversion, uint16(2))
			send(proto.Tstartcmdfile, uint64(CmdFile))
			readUntilUnlock()

			cmd := "e\n"
			send(proto.Tcmd, uint32(len(cmd)))
			_, _ = inW.Write([]byte(cmd))
			readUntilUnlock()

			send(proto.Texit)
			for range frames {
			}
			outR.Close()
			inW.Close()
			if status := <-done; status != "0" {
				t.Errorf("host status = %q (stderr=%q), want 0", status, stderr.String())
			}
		})
	})

	// 2. Before Tstartcmdfile: startup warnings totaling more than STRSIZE
	// must be buffered in s.cmdstr and inserted cleanly into s.cmd on
	// Tstartcmdfile without recursing or panicking, preserving order.
	t.Run("beforeCmdFile", func(t *testing.T) {
		warnings := make([]string, 100)
		var wantBuf strings.Builder
		for i := range warnings {
			tag := string([]byte{'0' + byte(i/10), '0' + byte(i%10)})
			warnings[i] = tag + ":" + strings.Repeat("w", 50)
			wantBuf.WriteString("?warning: ")
			wantBuf.WriteString(warnings[i])
			wantBuf.WriteByte('\n')
		}
		want := wantBuf.String()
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
					}
				}
				binary.LittleEndian.PutUint16(b[1:], uint16(len(b)-3))
				_, _ = inW.Write(b)
			}

			frames := make(chan *proto.Hframe, 64)
			go func() {
				for {
					m, err := proto.ReadHframe(outR)
					if err != nil {
						close(frames)
						return
					}
					frames <- m
				}
			}()

			var stderr bytes.Buffer
			done := make(chan string, 1)
			go func() {
				status := Run(Config{Warnings: warnings}, inR, outW, &stderr)
				outW.Close()
				inR.Close()
				done <- status
			}()

			send(proto.Tversion, uint16(2))
			send(proto.Tstartcmdfile, uint64(CmdFile))
			var cmdTag uint16
			for m := range frames {
				if m.Typ == proto.Hbindname {
					cmdTag = binary.LittleEndian.Uint16(m.Data)
				}
				if m.Typ == proto.Hack {
					send(proto.Tack)
				}
				if m.Typ == proto.Hunlock {
					break
				}
			}

			// Read back the entire command window via Trequest and
			// verify every warning is present and in order.
			var got strings.Builder
			for off := 0; off < len(want); {
				n := min(len(want)-off, TBLOCKSIZE)
				send(proto.Trequest, cmdTag, uint32(off), uint16(n))
				for m := range frames {
					if m.Typ == proto.Hack {
						send(proto.Tack)
					}
					if m.Typ == proto.Hdata {
						got.Write(m.Data[6:])
						break
					}
				}
				off += n
			}
			if got.String() != want {
				t.Errorf("cmd window content mismatch: got %d bytes, want %d bytes", got.Len(), len(want))
			}

			send(proto.Texit)
			for range frames {
			}
			outR.Close()
			inW.Close()
			if status := <-done; status != "0" {
				t.Errorf("host status = %q (stderr=%q), want 0", status, stderr.String())
			}
		})
	})
}

// TestOutflushDeferral checks that outflush defers mutating terminal messages
// (including trailing raw payloads) in strict FIFO order until Tack arrives,
// and clears waitack if an allowed message triggers hiccough inside outflush.
func TestOutflushDeferral(t *testing.T) {
	t.Run("defers raw payloads and preserves FIFO order", func(t *testing.T) {
		var wire bytes.Buffer
		// 1. Timportsnarf("snarfed") — mutating, must be deferred.
		wire.Write([]byte{byte(Timportsnarf), 4, 0})
		wire.Write(binary.LittleEndian.AppendUint32(nil, 7))
		wire.WriteString("snarfed")
		// 2. Tcmd("1p\n") — normally outflushSafe, but must be deferred
		//    after Timportsnarf so strict wire order is preserved.
		wire.Write([]byte{byte(Tcmd), 4, 0})
		wire.Write(binary.LittleEndian.AppendUint32(nil, 3))
		wire.WriteString("1p\n")
		// 3. Tack — ends outflush immediately.
		wire.Write([]byte{byte(Tack), 0, 0})

		var out bytes.Buffer
		s := newSam(bytes.NewReader(wire.Bytes()), &out, io.Discard)
		s.outbuffered = true
		s.outT0(Hunlock) // give outflush something buffered to send
		s.outflush()

		// Neither deferred message should have run during outflush.
		if got := string(s.snarfbuf.c); got != "" {
			t.Fatalf("snarfbuf mutated during outflush: %q", got)
		}
		if len(s.cmdq) != 0 || s.termlocked != 0 {
			t.Fatalf("Tcmd ran ahead of deferred Timportsnarf: cmdq=%v termlocked=%d", s.cmdq, s.termlocked)
		}
		if len(s.deferred) != 2 {
			t.Fatalf("len(deferred) = %d, want 2", len(s.deferred))
		}

		// Draining deferred messages replays them in exact wire order.
		if r := s.rcv(); r == 0 {
			t.Fatal("first deferred rcv returned 0")
		}
		if got := string(s.snarfbuf.c); got != "snarfed" {
			t.Errorf("snarfbuf = %q, want %q", got, "snarfed")
		}
		if len(s.cmdq) != 0 {
			t.Errorf("cmdq = %v after first rcv, want empty", s.cmdq)
		}

		if r := s.rcv(); r == 0 {
			t.Fatal("second deferred rcv returned 0")
		}
		if len(s.cmdq) != 1 || string(s.cmdq[0]) != "1p\n" || s.termlocked != 1 {
			t.Errorf("cmdq=%q termlocked=%d, want [\"1p\\n\"] and 1", s.cmdq, s.termlocked)
		}
		if len(s.deferred) != 0 {
			t.Errorf("len(deferred) = %d, want 0", len(s.deferred))
		}
	})

	t.Run("unknown tag inside outflush is ignored without unwinding", func(t *testing.T) {
		var wire bytes.Buffer
		// Stale Tcheck, Trequest, and Torigin with unknown tags arriving while
		// outflush awaits Tack must be ignored without unwinding outflush or
		// leaving outbuffered false; Tack then finishes outflush cleanly.
		wire.Write([]byte{byte(Tcheck), 2, 0, 0x99, 0x00})
		wire.Write([]byte{byte(Trequest), 8, 0, 0x99, 0x00, 0, 0, 0, 0, 10, 0})
		wire.Write([]byte{byte(Torigin), 10, 0, 0x99, 0x00, 0, 0, 0, 0, 1, 0, 0, 0})
		wire.Write([]byte{byte(Tack), 0, 0})

		var out bytes.Buffer
		s := newSam(bytes.NewReader(wire.Bytes()), &out, io.Discard)
		s.outbuffered = true
		s.outT0(Hunlock)
		s.outflush()
		if s.waitack {
			t.Error("waitack remained true after outflush")
		}
		if !s.outbuffered {
			t.Error("outbuffered was not restored to true after outflush")
		}
		if s.outmsg != 0 {
			t.Errorf("outmsg = %d, want 0", s.outmsg)
		}
	})

	t.Run("unwind inside outflush restores waitack and outbuffered", func(t *testing.T) {
		var wire bytes.Buffer
		// An invalid message type (> TMAX) panics inside outflush; defer must
		// restore waitack, outmsg, and outbuffered.
		wire.Write([]byte{byte(TMAX + 1), 0, 0})

		var out bytes.Buffer
		s := newSam(bytes.NewReader(wire.Bytes()), &out, io.Discard)
		s.outbuffered = true
		s.outT0(Hunlock)

		unwound := false
		func() {
			defer func() {
				if recover() != nil {
					unwound = true
				}
			}()
			s.outflush()
		}()
		if !unwound {
			t.Fatal("expected unwind from invalid message type")
		}
		if s.waitack {
			t.Error("waitack remained true after unwind inside outflush")
		}
		if !s.outbuffered {
			t.Error("outbuffered remained false after unwind inside outflush")
		}
	})
}

// TestStartNewFileLockFeature checks that Tstartnewfile locks the terminal and
// emits Hunlock only when the terminal opted in with FeatureLockNewfile.
func TestStartNewFileLockFeature(t *testing.T) {
	for _, optIn := range []bool{false, true} {
		name := "classic"
		if optIn {
			name = "opt-in"
		}
		t.Run(name, func(t *testing.T) {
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
							t.Fatalf("bad type: %T", x)
						}
					}
					binary.LittleEndian.PutUint16(b[1:], uint16(len(b)-3))
					if _, err := inW.Write(b); err != nil {
						t.Fatalf("write %v: %v", typ, err)
					}
				}

				frames := make(chan *proto.Hframe, 64)
				go func() {
					for {
						m, err := proto.ReadHframe(outR)
						if err != nil {
							close(frames)
							return
						}
						frames <- m
					}
				}()

				hostDone := make(chan string, 1)
				go func() {
					status := Run(Config{}, inR, outW, io.Discard)
					outW.Close()
					inR.Close()
					hostDone <- status
				}()

				drain := func() []proto.Hmesg {
					var seen []proto.Hmesg
					for {
						synctest.Wait()
						select {
						case m, ok := <-frames:
							if !ok {
								return seen
							}
							seen = append(seen, m.Typ)
							if m.Typ == proto.Hack {
								send(proto.Tack)
							}
						default:
							return seen
						}
					}
				}

				send(proto.Tversion, uint16(VERSION))
				if optIn {
					send(proto.Tfeatures, uint32(proto.FeatureLockNewfile))
				}
				send(proto.Tstartcmdfile, uint64(0x1000))
				drain()

				send(proto.Tstartnewfile, uint64(0x2000))
				seen := drain()
				gotUnlock := false
				for _, typ := range seen {
					if typ == proto.Hunlock {
						gotUnlock = true
					}
				}
				if gotUnlock != optIn {
					t.Errorf("Hunlock seen = %v, want %v (messages: %v)", gotUnlock, optIn, seen)
				}

				send(proto.Texit)
				drain()
				inW.Close()
				<-hostDone
			})
		})
	}
}

func TestTransformDeferredShellMessages(t *testing.T) {
	mkPoint := func(typ Tmesg, tag uint16, p0 uint32, extra ...byte) deferredMsg {
		b := make([]byte, 6+len(extra))
		binary.LittleEndian.PutUint16(b[0:2], tag)
		binary.LittleEndian.PutUint32(b[2:6], p0)
		copy(b[6:], extra)
		return deferredMsg{typ: typ, data: b}
	}
	mkRange := func(typ Tmesg, tag uint16, p0, p1 uint32, extra ...byte) deferredMsg {
		b := make([]byte, 10+len(extra))
		binary.LittleEndian.PutUint16(b[0:2], tag)
		binary.LittleEndian.PutUint32(b[2:6], p0)
		binary.LittleEndian.PutUint32(b[6:10], p1)
		copy(b[10:], extra)
		return deferredMsg{typ: typ, data: b}
	}
	u32 := func(m deferredMsg, off int) uint32 {
		return binary.LittleEndian.Uint32(m.data[off : off+4])
	}

	s := newSam(strings.NewReader(""), io.Discard, io.Discard)
	s.deferred = []deferredMsg{
		// 0: Tshelltype at p0=2 (== outpt) -> shifts on insert at 2.
		mkPoint(Tshelltype, 5, 2, 0, 0, 'x'),
		// 1: Tshelltype with ShellTypeAtEnd -> untouched.
		mkPoint(Tshelltype, 5, 2, byte(proto.ShellTypeAtEnd), 0, 'y'),
		// 2: Tshellcut in history [0, 2] ending at outpt -> [0, 2].
		mkRange(Tshellcut, 5, 0, 2, 0, 0),
		// 3: Tshellcut [2, 5] -> [9, 12], trim [0, 4) -> [5, 8].
		mkRange(Tshellcut, 5, 2, 5, 0, 0),
		// 4: Tshellcut straddling outpt [1, 4] -> collapsed empty.
		mkRange(Tshellcut, 5, 1, 4, 0, 0),
		// 5: Tpaste at p0=4 -> 11 -> 7.
		mkPoint(Tpaste, 5, 4),
		// 6: Tdclick at p1=3 -> 10 -> 6.
		mkPoint(Tdclick, 5, 3),
		// 7: Tcomplete at p=5 -> 12 -> 8.
		mkPoint(Tcomplete, 5, 5),
		// 8: Tsnarf [2, 5] -> [5, 8].
		mkRange(Tsnarf, 5, 2, 5),
		// 9: Tlook straddling outpt [1, 4] -> canceled.
		mkRange(Tlook, 5, 1, 4),
		// 10: Tsend deleted by scrollback trim [0, 2] -> canceled.
		mkRange(Tsend, 5, 0, 2),
		// 11: Tplumb [2, 5] -> [5, 8].
		mkRange(Tplumb, 5, 2, 5),
		// 12: Tworkfile [2, 5] -> [5, 8].
		mkRange(Tworkfile, 5, 2, 5),
		// 13: Different tag (9) -> untouched.
		mkRange(Tshellcut, 9, 2, 5, 0, 0),
		// 14: Tline at p=5 -> 12 -> 8.
		mkPoint(Tline, 5, 5, byte(proto.LineEol), 0),
	}

	s.transformDeferred([]shellEdit{
		{tag: 5, isDelete: false, p0: 2, n: 7},
		{tag: 5, isDelete: true, p0: 0, n: 4},
	})

	if got := u32(s.deferred[0], 2); got != 5 {
		t.Errorf("Tshelltype p0 = %d, want 5", got)
	}
	if got := u32(s.deferred[1], 2); got != 2 {
		t.Errorf("Tshelltype(AtEnd) p0 = %d, want 2", got)
	}
	if p0, p1 := u32(s.deferred[2], 2), u32(s.deferred[2], 6); p0 != 0 || p1 != 0 {
		t.Errorf("Tshellcut history [0,2] after trim [0,4) = [%d,%d], want [0,0]", p0, p1)
	}
	if p0, p1 := u32(s.deferred[3], 2), u32(s.deferred[3], 6); p0 != 5 || p1 != 8 {
		t.Errorf("Tshellcut input [2,5] = [%d,%d], want [5,8]", p0, p1)
	}
	if p0, p1 := u32(s.deferred[4], 2), u32(s.deferred[4], 6); p0 != p1 {
		t.Errorf("straddling Tshellcut = [%d,%d], want empty", p0, p1)
	}
	if got := u32(s.deferred[5], 2); got != 7 {
		t.Errorf("Tpaste p0 = %d, want 7", got)
	}
	if got := u32(s.deferred[6], 2); got != 6 {
		t.Errorf("Tdclick p1 = %d, want 6", got)
	}
	if got := u32(s.deferred[7], 2); got != 8 {
		t.Errorf("Tcomplete p = %d, want 8", got)
	}
	if p0, p1 := u32(s.deferred[8], 2), u32(s.deferred[8], 6); p0 != 5 || p1 != 8 {
		t.Errorf("Tsnarf = [%d,%d], want [5,8]", p0, p1)
	}
	if !s.deferred[9].canceled {
		t.Errorf("straddling Tlook was not canceled")
	}
	if !s.deferred[10].canceled {
		t.Errorf("fully-trimmed Tsend was not canceled")
	}
	if p0, p1 := u32(s.deferred[11], 2), u32(s.deferred[11], 6); p0 != 5 || p1 != 8 || s.deferred[11].canceled {
		t.Errorf("Tplumb = [%d,%d] canceled=%v, want [5,8] false", p0, p1, s.deferred[11].canceled)
	}
	if got := u32(s.deferred[14], 2); got != 8 {
		t.Errorf("Tline p = %d, want 8", got)
	}
	if p0, p1 := u32(s.deferred[12], 2), u32(s.deferred[12], 6); p0 != 5 || p1 != 8 {
		t.Errorf("Tworkfile = [%d,%d], want [5,8]", p0, p1)
	}
	if p0, p1 := u32(s.deferred[13], 2), u32(s.deferred[13], 6); p0 != 2 || p1 != 5 {
		t.Errorf("other-tag Tshellcut = [%d,%d], want [2,5]", p0, p1)
	}
}

func TestTlookBadTagUnlocksTerminal(t *testing.T) {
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
				}
			}
			binary.LittleEndian.PutUint16(b[1:], uint16(len(b)-3))
			if _, err := inW.Write(b); err != nil {
				t.Fatal(err)
			}
		}
		frames := make(chan *proto.Hframe, 64)
		go func() {
			for {
				m, err := proto.ReadHframe(outR)
				if err != nil {
					close(frames)
					return
				}
				frames <- m
			}
		}()
		hostDone := make(chan string, 1)
		go func() {
			status := Run(Config{}, inR, outW, io.Discard)
			outW.Close()
			inR.Close()
			hostDone <- status
		}()
		drain := func() []proto.Hmesg {
			var seen []proto.Hmesg
			for {
				synctest.Wait()
				select {
				case m, ok := <-frames:
					if !ok {
						return seen
					}
					seen = append(seen, m.Typ)
					if m.Typ == proto.Hack {
						send(proto.Tack)
					}
				default:
					return seen
				}
			}
		}

		send(proto.Tversion, uint16(VERSION))
		send(proto.Tstartcmdfile, uint64(0x1000))
		drain()

		// Tlook referencing a nonexistent tag must still unlock the terminal.
		send(proto.Tlook, uint16(0x99), uint32(0), uint32(0))
		seen := drain()
		unlocked := false
		for _, typ := range seen {
			if typ == proto.Hunlock {
				unlocked = true
			}
		}
		if !unlocked {
			t.Errorf("bad-tag Tlook did not emit Hunlock; messages=%v", seen)
		}

		send(proto.Texit)
		drain()
		inW.Close()
		<-hostDone
	})
}

func TestStartSnarfMultiByteTruncation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		// 20000 3-byte runes = 60000 bytes (< 32000 runes, > SNARFSIZE bytes,
		// and 30000 3-byte runes = 90000 bytes would overflow uint16).
		payload := strings.Repeat("日", 30000) // 30000 runes, 90000 UTF-8 bytes
		if err := os.WriteFile("u.txt", []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}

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
				case string:
					b = append(b, x...)
				}
			}
			binary.LittleEndian.PutUint16(b[1:], uint16(len(b)-3))
			if _, err := inW.Write(b); err != nil {
				t.Fatal(err)
			}
		}

		frames := make(chan *proto.Hframe, 128)
		go func() {
			for {
				m, err := proto.ReadHframe(outR)
				if err != nil {
					close(frames)
					return
				}
				frames <- m
			}
		}()
		hostDone := make(chan string, 1)
		go func() {
			status := Run(Config{Files: []string{"u.txt"}}, inR, outW, io.Discard)
			outW.Close()
			inR.Close()
			hostDone <- status
		}()

		var gotSnarf []byte
		drain := func() {
			for {
				synctest.Wait()
				select {
				case m, ok := <-frames:
					if !ok {
						return
					}
					if m.Typ == proto.Hack {
						send(proto.Tack)
					}
					if m.Typ == proto.Hsetsnarf {
						gotSnarf = append([]byte(nil), m.Extra...)
					}
				default:
					return
				}
			}
		}

		send(proto.Tversion, uint16(VERSION))
		send(proto.Tstartcmdfile, uint64(0x1000))
		drain()

		// Bind u.txt (tag 0), snarf all 30000 3-byte runes, then export via Tstartsnarf.
		send(proto.Tstartfile, uint16(0), uint64(0x2000))
		drain()
		send(proto.Tsnarf, uint16(0), uint32(0), uint32(30000))
		send(proto.Tstartsnarf)
		drain()

		if len(gotSnarf) == 0 || len(gotSnarf) > SNARFSIZE {
			t.Fatalf("Hsetsnarf length = %d, want in (0, %d]", len(gotSnarf), SNARFSIZE)
		}
		if !utf8.Valid(gotSnarf) {
			t.Error("truncated Hsetsnarf payload is not valid UTF-8")
		}
		// Ensure protocol stayed synchronized by cleanly exiting.
		send(proto.Texit)
		drain()
		inW.Close()
		if status := <-hostDone; status != "0" {
			t.Errorf("host exit status = %q, want 0", status)
		}
	})
}
