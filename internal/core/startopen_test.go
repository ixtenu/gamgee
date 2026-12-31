package core_test

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ixtenu/gamgee/internal/core"
	"github.com/ixtenu/gamgee/internal/link"
	"github.com/ixtenu/gamgee/internal/proto"
)

// TestStartOpenRequiresFeature verifies that the host sends Hcurrent for the
// first command-line file during Tstartcmdfile only when the terminal
// advertises proto.FeatureStartOpen, keeping -R / classic samterm compatible
// and leaving the startup file unread until requested (even after an error).
func TestStartOpenRequiresFeature(t *testing.T) {
	runHandshake := func(t *testing.T, features uint32) ([]*proto.Hframe, func(proto.Tmesg, []byte) []*proto.Hframe) {
		t.Helper()
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("hello\n"), 0o666); err != nil {
			t.Fatal(err)
		}

		l := link.New(nil)
		done := make(chan string, 1)
		go func() {
			done <- core.Run(core.Config{Files: []string{"f.txt"}}, l.Host(), l.Host(), os.Stderr)
			l.Done()
		}()
		t.Cleanup(func() {
			l.Close()
			<-done
		})

		parseFrames := func(raw []byte) []*proto.Hframe {
			r := bytes.NewReader(raw)
			var out []*proto.Hframe
			for r.Len() > 0 {
				f, err := proto.ReadHframe(r)
				if err != nil {
					t.Fatalf("ReadHframe: %v", err)
				}
				out = append(out, f)
			}
			return out
		}
		sendMsg := func(typ proto.Tmesg, payload []byte) []*proto.Hframe {
			send := func(mt proto.Tmesg, p []byte) {
				msg := make([]byte, 3+len(p))
				msg[0] = byte(mt)
				binary.LittleEndian.PutUint16(msg[1:], uint16(len(p)))
				copy(msg[3:], p)
				l.Send(msg)
			}
			send(typ, payload)
			var all []*proto.Hframe
			for {
				l.WaitIdle()
				got := parseFrames(l.Recv())
				all = append(all, got...)
				if len(got) > 0 && got[len(got)-1].Typ == proto.Hack {
					send(proto.Tack, nil)
					continue
				}
				return all
			}
		}

		l.WaitIdle()
		_ = parseFrames(l.Recv()) // Hversion + startup file menu entries
		sendMsg(proto.Tversion, []byte{2, 0})
		if features != 0 {
			var fb [4]byte
			binary.LittleEndian.PutUint32(fb[:], features)
			sendMsg(proto.Tfeatures, fb[:])
		}
		frames := sendMsg(proto.Tstartcmdfile, make([]byte, 8))
		return frames, sendMsg
	}

	t.Run("without_feature", func(t *testing.T) {
		frames, sendMsg := runHandshake(t, 0)
		// Only Hcurrent for ~~sam~~ (tag 1) should arrive, not for f.txt (tag 0).
		for _, f := range frames {
			if f.Typ == proto.Hcurrent && binary.LittleEndian.Uint16(f.Data) == 0 {
				t.Fatalf("unexpected Hcurrent for startup file without FeatureStartOpen: %v", frames)
			}
		}

		// A failed command before f.txt is opened must leave f.txt unread
		// so opening it afterward reads its contents from disk.
		var typ [10]byte
		binary.LittleEndian.PutUint16(typ[0:], 1) // ~~sam~~ tag
		copy(typ[6:], "zzz\n")
		_ = sendMsg(proto.Ttype, typ[:])

		var start [10]byte
		binary.LittleEndian.PutUint16(start[0:], 0) // f.txt tag
		frames = sendMsg(proto.Tstartfile, start[:])
		sawGrow := false
		for _, f := range frames {
			if (f.Typ == proto.Hgrow || f.Typ == proto.Hgrowdata) && binary.LittleEndian.Uint16(f.Data) == 0 {
				sawGrow = true
			}
		}
		if !sawGrow {
			t.Errorf("f.txt did not load from disk after earlier error; frames = %v", frames)
		}
	})

	t.Run("with_feature", func(t *testing.T) {
		frames, _ := runHandshake(t, proto.FeatureStartOpen)
		hcurIdx, unlockIdx := -1, -1
		for i, f := range frames {
			if f.Typ == proto.Hcurrent && binary.LittleEndian.Uint16(f.Data) == 0 {
				hcurIdx = i
			}
			if f.Typ == proto.Hunlock {
				unlockIdx = i
			}
		}
		if hcurIdx < 0 || unlockIdx < 0 || hcurIdx > unlockIdx {
			var names []string
			for _, f := range frames {
				names = append(names, f.String())
			}
			t.Fatalf("want Hcurrent(tag=0) before Hunlock; got %s", strings.Join(names, ", "))
		}
	})
}
