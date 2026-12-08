package term

import (
	"flag"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ixtenu/gamgee/internal/testar"
)

var update = flag.Bool("update", false, "rewrite the expected output in testdata")

// TestRaspScript runs each testdata/rasp/*.txtar script against a Rasp and
// compares what the queries print with the "output" section.  The cases come
// from plan9port's Go port, where the same scripts are also run against the C
// implementation.
//
// Script commands, one per line:
//
//	resize A OLD NEW	replace OLD runes at A with a hole of NEW
//	data P0 P1 TEXT		fill [P0,P1) with TEXT (rune length P1-P0)
//	fill P0 P1 C		fill [P0,P1) with repeated character C
//	clean			coalesce adjacent sections
//	clear			drop the sections, keep nrunes
//	init			reset to empty
//	nrunes			print "nrunes = N"
//	load P0 P1		print load's present text (holes skipped)
//	missing P0 P1		print missing
//	contig P0 P1 T		print contig (T=1 present, T=0 absent)
//	sects			print the section list: +N present, -N hole
//	#...			comment (ignored)
func TestRaspScript(t *testing.T) {
	files, err := filepath.Glob("testdata/rasp/*.txtar")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no testdata/rasp/*.txtar cases")
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".txtar")
		t.Run(name, func(t *testing.T) {
			ar := testar.Open(t, file)
			script := string(ar.ReadFile("script"))
			if script == "" {
				t.Fatal("missing script")
			}
			out := runRaspScript(t, script)
			if *update {
				ar.WriteFile("output", []byte(out))
				ar.Save(t)
			}
			want := string(ar.ReadFile("output"))
			if out != want {
				t.Errorf("wrong output\nhave:\n\t%s\nwant:\n\t%s",
					strings.ReplaceAll(out, "\n", "\n\t"),
					strings.ReplaceAll(want, "\n", "\n\t"))
			}
		})
	}
}

func runRaspScript(t *testing.T, script string) string {
	t.Helper()
	atoi := func(s string) int {
		n, err := strconv.Atoi(s)
		if err != nil {
			t.Fatalf("bad number %q", s)
		}
		return n
	}
	tm := &Term{}
	r := new(Rasp)
	r.init()
	var out strings.Builder
	for line := range strings.Lines(script) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		switch f[0] {
		case "resize":
			r.resize(atoi(f[1]), atoi(f[2]), atoi(f[3]))
		case "data":
			rest := strings.SplitN(line, " ", 4)
			if len(rest) < 4 {
				t.Fatalf("bad data: %q", line)
			}
			p0, p1 := atoi(rest[1]), atoi(rest[2])
			text := []rune(rest[3])
			if len(text) != p1-p0 {
				t.Fatalf("data: TEXT has %d runes, want %d", len(text), p1-p0)
			}
			r.data(p0, p1, text)
		case "fill":
			p0, p1 := atoi(f[1]), atoi(f[2])
			text := make([]rune, p1-p0)
			for i := range text {
				text[i] = rune(f[3][0])
			}
			r.data(p0, p1, text)
		case "clean":
			r.clean()
		case "clear":
			r.clear()
		case "init":
			r.init()
		case "nrunes":
			fmt.Fprintf(&out, "nrunes = %d\n", r.nrunes)
		case "load":
			p0, p1 := atoi(f[1]), atoi(f[2])
			fmt.Fprintf(&out, "load %d %d = \"%s\"\n", p0, p1, string(tm.load(r, p0, p1)))
		case "missing":
			p0, p1 := atoi(f[1]), atoi(f[2])
			fmt.Fprintf(&out, "missing %d %d = %d\n", p0, p1, r.missing(p0, p1))
		case "contig":
			p0, p1, tf := atoi(f[1]), atoi(f[2]), atoi(f[3])
			fmt.Fprintf(&out, "contig %d %d %d = %d\n", p0, p1, tf, r.contig(p0, p1, tf != 0))
		case "sects":
			fmt.Fprintf(&out, "sects =")
			for s := r.sect; s != nil; s = s.next {
				if s.text != nil {
					fmt.Fprintf(&out, " +%d", s.nrunes)
				} else {
					fmt.Fprintf(&out, " -%d", s.nrunes)
				}
			}
			fmt.Fprintf(&out, " (nrunes %d)\n", r.nrunes)
		default:
			t.Fatalf("unknown command %q", line)
		}
	}
	return out.String()
}

func TestRaspReversedRange(t *testing.T) {
	tm := &Term{}
	var r Rasp
	r.init()
	r.resize(0, 0, 100)
	if got := r.missing(60, 40); got != 0 {
		t.Errorf("missing(60, 40) in hole = %d, want 0", got)
	}
	if got := r.contig(60, 40, false); got != 0 {
		t.Errorf("contig(60, 40, false) in hole = %d, want 0", got)
	}
	if got := tm.load(&r, 60, 40); len(got) != 0 {
		t.Errorf("load(60, 40) in hole = %q, want empty", string(got))
	}

	r.data(0, 100, []rune(strings.Repeat("a", 100)))
	if got := r.missing(60, 40); got != 0 {
		t.Errorf("missing(60, 40) in text = %d, want 0", got)
	}
	if got := r.contig(60, 40, true); got != 0 {
		t.Errorf("contig(60, 40, true) in text = %d, want 0", got)
	}
	if got := tm.load(&r, 60, 40); len(got) != 0 {
		t.Errorf("load(60, 40) in text = %q, want empty", string(got))
	}
}
