package core

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
)

// A ScriptSource is one piece of a stream-mode (-S) script: either inline
// commands (from -e or a positional argument) or a file name (from -f; "-"
// reads from standard input).
type ScriptSource struct {
	Value  string
	IsFile bool
}

// SetStreamArgs assigns the non-flag arguments for a stream-mode session.  When
// no -e or -f scripts were given, the first argument is the script and the rest
// are input files; otherwise every argument is an input file.  It fails if no
// script was given or if both the script and the input would read standard
// input.
func (c *Config) SetStreamArgs(args []string) error {
	if len(c.Scripts) == 0 {
		if len(args) == 0 {
			return errors.New("stream mode requires a script")
		}
		c.Scripts = []ScriptSource{{Value: args[0]}}
		args = args[1:]
	}
	c.Files = args
	scriptStdin := false
	for _, p := range c.Scripts {
		if p.IsFile && p.Value == "-" {
			scriptStdin = true
			break
		}
	}
	inputStdin := len(c.Files) == 0 || slices.Contains(c.Files, "-")
	if scriptStdin && inputStdin {
		return errors.New("cannot read both the script and the input from standard input")
	}
	return nil
}

// runStream runs one stream-editor session: it reads the script sources, loads
// the input files (or standard input) into a single nameless buffer with the
// whole input selected, runs the script, and unless cfg.NoPrint is set prints
// the resulting buffer to standard output.
func (s *Sam) runStream(cfg *Config) string {
	script, err := readScript(cfg.Scripts, s.in)
	if err != nil {
		fmt.Fprintf(s.err, "gamgee: %v\n", err)
		return "1"
	}

	f := s.newfile()
	s.current(f)

	var r io.Reader = s.in
	if len(cfg.Files) > 0 {
		sr := &streamReader{files: cfg.Files, stdin: s.in}
		defer sr.Close()
		r = sr
	}
	if err := s.loadStream(f, r); err != nil {
		fmt.Fprintf(s.err, "gamgee: %v\n", err)
		return "1"
	}
	s.seq++

	s.inbr = bufio.NewReader(bytes.NewReader(script))
	s.inpendn = 0
	s.linep = 0
	s.line[0] = 0
	s.eof = false

	if !s.protect(func() {
		s.cmdloop()
		if !cfg.NoPrint && s.curfile != nil {
			if s.curfile.unread {
				s.load(s.curfile)
			}
			s.addr = Address{r: Range{0, s.curfile.b.nc()}, f: s.curfile}
			s.display(s.curfile)
		}
	}) {
		return "1"
	}
	return "0"
}

// readScript reads and concatenates the stream-mode script pieces in order.
// Each non-empty piece that does not end in a newline is given one so adjacent
// pieces do not run together and the final command terminates cleanly.
func readScript(parts []ScriptSource, stdin io.Reader) ([]byte, error) {
	var buf bytes.Buffer
	for _, p := range parts {
		var data []byte
		if p.IsFile {
			var err error
			if p.Value == "-" {
				data, err = io.ReadAll(stdin)
			} else {
				data, err = os.ReadFile(p.Value)
			}
			if err != nil {
				return nil, err
			}
		} else {
			data = []byte(p.Value)
		}
		if len(data) == 0 {
			continue
		}
		buf.Write(data)
		if data[len(data)-1] != '\n' {
			buf.WriteByte('\n')
		}
	}
	return buf.Bytes(), nil
}

// loadStream reads the concatenated stream input into f, decoding non-UTF-8
// bytes and NULs as raw runes, converting CR LF line endings to LF, selecting
// the entire buffer, and reporting any raw-byte or mixed-ending warnings.
func (s *Sam) loadStream(f *File, r io.Reader) error {
	var ends lineends
	var runes []rune
	buf := make([]byte, 32*1024)
	b := 0
	raw := 0
	for {
		n, err := r.Read(buf[b:])
		if n > 0 {
			n += b
			chunk, used, nr := decode(nil, buf[:n], false)
			b = copy(buf, buf[used:n])
			raw += nr
			runes = append(runes, ends.convert(chunk)...)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if b > 0 {
		chunk, _, nr := decode(nil, buf[:b], true)
		raw += nr
		runes = append(runes, ends.convert(chunk)...)
	}
	if cr := ends.finish(); cr != nil {
		runes = append(runes, cr...)
	}
	if len(runes) > 0 {
		s.bufinsert(&f.b, 0, runes)
	}
	f.unread = false
	f.found = ends.found()
	f.cleanseq = f.seq
	f.ndot = Address{r: Range{0, f.b.nc()}, f: f}
	s.fileupdate(f, true, false)
	s.warnraw(raw)
	s.warneol(f, nil, &ends)
	return nil
}

// streamReader concatenates a sequence of named files (with "-" meaning stdin),
// opening and closing one file at a time so large argument lists do not exhaust
// file descriptors.
type streamReader struct {
	files []string
	stdin io.Reader
	idx   int
	cur   io.Reader
	close io.Closer
}

func (r *streamReader) Read(p []byte) (int, error) {
	for {
		if r.cur == nil {
			if r.idx >= len(r.files) {
				return 0, io.EOF
			}
			name := r.files[r.idx]
			r.idx++
			if name == "-" {
				r.cur = r.stdin
				r.close = nil
			} else {
				f, err := os.Open(name)
				if err != nil {
					return 0, err
				}
				r.cur = f
				r.close = f
			}
		}
		n, err := r.cur.Read(p)
		if n > 0 {
			if err == io.EOF {
				r.closeCur()
				return n, nil
			}
			return n, err
		}
		if err == io.EOF {
			r.closeCur()
			continue
		}
		r.closeCur()
		return 0, err
	}
}

func (r *streamReader) closeCur() {
	if r.close != nil {
		r.close.Close()
		r.close = nil
	}
	r.cur = nil
}

func (r *streamReader) Close() {
	r.closeCur()
}
