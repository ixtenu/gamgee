package proto

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
)

func buildFrame(typ Hmesg, data, extra []byte) []byte {
	raw := make([]byte, 0, 3+len(data)+len(extra))
	raw = append(raw, byte(typ))
	raw = binary.LittleEndian.AppendUint16(raw, uint16(len(data)))
	raw = append(raw, data...)
	raw = append(raw, extra...)
	return raw
}

// TestReadHframeExtra checks ReadHframe for messages followed by raw bytes
// outside the frame (Hsnarf, Hsetsnarf, and Hplumb), especially around
// ReadHframe's initial 128-byte buffer capacity and above 65535 bytes.
func TestReadHframeExtra(t *testing.T) {
	t.Run("Hsnarf", func(t *testing.T) {
		for _, n := range []int{0, 1, 5, 120, 121, 122, 123, 124, 125, 126, 127, 128, 129, 1000, 1001, 32000, 70000} {
			var data [4]byte
			binary.LittleEndian.PutUint32(data[:], uint32(n))
			extra := bytes.Repeat([]byte("a"), n)
			wire := buildFrame(Hsnarf, data[:], extra)

			m, err := ReadHframe(bytes.NewReader(wire))
			if err != nil {
				t.Fatalf("n=%d: ReadHframe: %v", n, err)
			}
			if m.Typ != Hsnarf || !bytes.Equal(m.Data, data[:]) || !bytes.Equal(m.Extra, extra) || !bytes.Equal(m.Raw, wire) {
				t.Fatalf("n=%d: frame mismatch (typ=%v, data=%x, len(extra)=%d, len(raw)=%d)", n, m.Typ, m.Data, len(m.Extra), len(m.Raw))
			}
			wantStr := fmt.Sprintf("Hsnarf %d %q", n, string(extra))
			if n > 1000 {
				wantStr = fmt.Sprintf("Hsnarf %d %q", n, strings.Repeat("a", 1000)+"...")
			}
			if got := m.String(); got != wantStr {
				t.Errorf("n=%d: String() = %q, want %q", n, got, wantStr)
			}
		}
	})

	for _, typ := range []Hmesg{Hsetsnarf, Hplumb} {
		t.Run(typ.String(), func(t *testing.T) {
			for _, n := range []int{0, 1, 5, 122, 123, 124, 125, 126, 127, 128, 129, 32000} {
				var data [2]byte
				binary.LittleEndian.PutUint16(data[:], uint16(n))
				extra := bytes.Repeat([]byte("b"), n)
				wire := buildFrame(typ, data[:], extra)

				m, err := ReadHframe(bytes.NewReader(wire))
				if err != nil {
					t.Fatalf("n=%d: ReadHframe: %v", n, err)
				}
				if m.Typ != typ || !bytes.Equal(m.Data, data[:]) || !bytes.Equal(m.Extra, extra) || !bytes.Equal(m.Raw, wire) {
					t.Fatalf("n=%d: frame mismatch (typ=%v, data=%x, len(extra)=%d, len(raw)=%d)", n, m.Typ, m.Data, len(m.Extra), len(m.Raw))
				}
			}
		})
	}
}

func TestReadHframeAdditions(t *testing.T) {
	t.Run("Hoptions", func(t *testing.T) {
		var data [6]byte
		binary.LittleEndian.PutUint16(data[0:], 3)
		binary.LittleEndian.PutUint16(data[2:], 4)
		binary.LittleEndian.PutUint16(data[4:], OptionExpand|OptionIndent)
		wire := buildFrame(Hoptions, data[:], nil)

		m, err := ReadHframe(bytes.NewReader(wire))
		if err != nil {
			t.Fatalf("ReadHframe: %v", err)
		}
		if !bytes.Equal(m.Raw, wire) {
			t.Errorf("Raw = %x, want %x", m.Raw, wire)
		}
		if got, want := m.String(), "Hoptions tag=3 tab=4 flags=3"; got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	})

	t.Run("Hcomplete", func(t *testing.T) {
		data := make([]byte, 6)
		binary.LittleEndian.PutUint16(data[0:], 1)
		binary.LittleEndian.PutUint32(data[2:], 18)
		data = append(data, "b/"...)
		wire := buildFrame(Hcomplete, data, nil)

		m, err := ReadHframe(bytes.NewReader(wire))
		if err != nil {
			t.Fatalf("ReadHframe: %v", err)
		}
		if !bytes.Equal(m.Raw, wire) {
			t.Errorf("Raw = %x, want %x", m.Raw, wire)
		}
		if got, want := m.String(), `Hcomplete tag=1 p=18 "b/"`; got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	})

	t.Run("Hgetlayout", func(t *testing.T) {
		wire := buildFrame(Hgetlayout, nil, nil)
		m, err := ReadHframe(bytes.NewReader(wire))
		if err != nil {
			t.Fatalf("ReadHframe: %v", err)
		}
		if m.Typ != Hgetlayout || m.String() != "Hgetlayout" {
			t.Errorf("got typ=%v str=%q", m.Typ, m.String())
		}
	})

	t.Run("Hsetlayout", func(t *testing.T) {
		extra := []byte(`{"screen":[80,24],"windows":[]}`)
		var data [4]byte
		binary.LittleEndian.PutUint32(data[:], uint32(len(extra)))
		wire := buildFrame(Hsetlayout, data[:], extra)
		m, err := ReadHframe(bytes.NewReader(wire))
		if err != nil {
			t.Fatalf("ReadHframe: %v", err)
		}
		if m.Typ != Hsetlayout || !bytes.Equal(m.Extra, extra) || !bytes.Equal(m.Raw, wire) {
			t.Fatalf("frame mismatch: typ=%v extra=%q", m.Typ, m.Extra)
		}
		if got, want := m.String(), fmt.Sprintf("Hsetlayout %d", len(extra)); got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	})

	t.Run("Hjumpto", func(t *testing.T) {
		var data [10]byte
		binary.LittleEndian.PutUint16(data[0:], 2)
		binary.LittleEndian.PutUint32(data[2:], 145)
		binary.LittleEndian.PutUint32(data[6:], 120)
		wire := buildFrame(Hjumpto, data[:], nil)

		m, err := ReadHframe(bytes.NewReader(wire))
		if err != nil {
			t.Fatalf("ReadHframe: %v", err)
		}
		if !bytes.Equal(m.Raw, wire) {
			t.Errorf("Raw = %x, want %x", m.Raw, wire)
		}
		if got, want := m.String(), "Hjumpto tag=2 p=145 origin=120"; got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	})

	t.Run("Hcandidates", func(t *testing.T) {
		data := make([]byte, 14)
		binary.LittleEndian.PutUint16(data[0:], 1)
		binary.LittleEndian.PutUint32(data[2:], 25)
		binary.LittleEndian.PutUint32(data[6:], 5)
		binary.LittleEndian.PutUint16(data[10:], CompleteQuote)
		binary.LittleEndian.PutUint16(data[12:], 3)
		data = append(data, "alpha.txt\nalphabet.txt"...)
		wire := buildFrame(Hcandidates, data, nil)

		m, err := ReadHframe(bytes.NewReader(wire))
		if err != nil {
			t.Fatalf("ReadHframe: %v", err)
		}
		if !bytes.Equal(m.Raw, wire) {
			t.Errorf("Raw = %x, want %x", m.Raw, wire)
		}
		want := `Hcandidates tag=1 p=25 total=5 flags=1 prefix=3 "alpha.txt\nalphabet.txt"`
		if got := m.String(); got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	})

	t.Run("Hshell", func(t *testing.T) {
		data := make([]byte, 4)
		binary.LittleEndian.PutUint16(data[0:], 4)
		binary.LittleEndian.PutUint16(data[2:], ShellAlive|ShellFocus)
		data = append(data, "/tmp/work"...)
		wire := buildFrame(Hshell, data, nil)

		m, err := ReadHframe(bytes.NewReader(wire))
		if err != nil {
			t.Fatalf("ReadHframe: %v", err)
		}
		if !bytes.Equal(m.Raw, wire) {
			t.Errorf("Raw = %x, want %x", m.Raw, wire)
		}
		if got, want := m.String(), `Hshell tag=4 flags=3 "/tmp/work"`; got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	})
}

func TestReadHframeTruncated(t *testing.T) {
	var snarfHdr [4]byte
	binary.LittleEndian.PutUint32(snarfHdr[:], 10)
	var setSnarfHdr [2]byte
	binary.LittleEndian.PutUint16(setSnarfHdr[:], 10)

	cases := []struct {
		name string
		wire []byte
	}{
		{"empty", nil},
		{"header", []byte{byte(Hoptions), 6}},
		{"data", []byte{byte(Hoptions), 6, 0, 1, 2}},
		{"Hsnarf extra", buildFrame(Hsnarf, snarfHdr[:], []byte("short"))},
		{"Hsetlayout extra", buildFrame(Hsetlayout, snarfHdr[:], []byte("short"))},
		{"Hsetsnarf extra", buildFrame(Hsetsnarf, setSnarfHdr[:], []byte("short"))},
		{"Hplumb extra", buildFrame(Hplumb, setSnarfHdr[:], []byte("short"))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ReadHframe(bytes.NewReader(tc.wire)); err == nil {
				t.Errorf("ReadHframe(%x) succeeded, want error", tc.wire)
			}
		})
	}
}
