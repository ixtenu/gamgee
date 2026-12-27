package core

// Saving and restoring editing sessions: the S and L commands and the -l
// startup flag.  In terminal mode, the host coordinates with the terminal over
// Hgetlayout/Tlayout and Hsetlayout (gated on proto.FeatureLayout) to include
// window geometry, z-order, scroll offsets, selections, and zerox clones.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ixtenu/gamgee/internal/proto"
	"github.com/ixtenu/gamgee/internal/session"
)

// S_cmd saves the current session to the named file, or to the default session
// file ($XDG_STATE_HOME/gamgee/session.toml) if no name is given.
func (s *Sam) S_cmd(f *File, cp *Cmd) bool {
	if s.stream {
		s.hiccough("?S is not allowed in stream mode")
	}
	path, isDefault := s.sessionPath(cp.ctext)
	if s.badwd {
		for _, g := range s.file {
			if g != s.cmd && !g.isShell() && len(g.name) > 0 && !isAbsRunes(g.name) {
				s.hiccough("?can't save session while relative files are open in a non-UTF-8 directory")
			}
		}
	}

	// Ask the terminal for its layout before snapshotting host buffers so
	// any buffered typing flushed ahead of Tlayout is included.
	var layout *proto.Layout
	if s.downloaded && s.termfeatures&proto.FeatureLayout != 0 {
		layout = s.requestLayout()
	}

	sess := s.buildSession(layout)
	if err := session.Write(path, sess, isDefault); err != nil {
		s.error_r(Ecreate, s.displayPath(path), s.oserr(err))
	}
	s.dprint("%s\n", s.displayPath(path))
	return true
}

// displayPath formats an absolute path the way file commands display it:
// relative to the current directory if inside it, otherwise with ~ for HOME.
func (s *Sam) displayPath(path string) string {
	return s.tilde(string(s.fixname([]rune(path))))
}

// L_cmd replaces the current session with the one saved in the named file, or
// the default session file if no name is given.  If any open file has unwritten
// changes, the first L warns like q; repeating L for the same path with no
// intervening edits proceeds and discards them.
func (s *Sam) L_cmd(f *File, cp *Cmd) bool {
	if s.stream {
		s.hiccough("?L is not allowed in stream mode")
	}
	if s.nest > 0 || s.inbrace > 0 {
		s.hiccough("?L is not allowed inside a loop or brace group")
	}
	path, _ := s.sessionPath(cp.ctext)
	sess, warnings, err := session.Read(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errIsDir) {
			s.error_r(Eopen, s.displayPath(path), s.oserr(err))
		}
		s.hiccough("?" + err.Error())
	}
	if !(s.loadok && s.loadpath == path) {
		for _, g := range s.file {
			if g != s.cmd && fileisdirty(g) {
				s.loadok = true
				s.loadpath = path
				s.error(Echanges)
			}
		}
	}
	s.loadok = false
	s.loadpath = ""
	s.loadSession(sess, warnings, false)
	return true
}

// sessionPath resolves the optional file argument of S or L to an absolute path
// (when possible) and reports whether the default session file was chosen.
func (s *Sam) sessionPath(ctext []rune) (path string, isDefault bool) {
	if len(ctext) == 0 || s.getname(nil, ctext, false) == 0 {
		p, err := session.Path()
		if err != nil {
			s.hiccough("?can't find session file: " + err.Error())
		}
		return p, true
	}
	p := s.genc
	if len(s.curwd) > 0 {
		p = cleanname(string(s.fullname(slices.Clone(s.genstr))))
	} else if abs, err := filepath.Abs(p); err == nil {
		p = cleanname(abs)
	}
	return p, false
}

// requestLayout sends Hgetlayout and waits for the terminal's Tlayout response.
func (s *Sam) requestLayout() *proto.Layout {
	s.waitlayout = true
	s.layoutdata = nil
	defer func() {
		s.waitlayout = false
		s.layoutdata = nil
	}()
	s.outT0(Hgetlayout)
	for s.waitlayout {
		if s.stopped() {
			s.abortstop()
		}
		if s.rcv() == 0 {
			s.abortstopStatus("eof")
		}
	}
	var layout proto.Layout
	if err := json.Unmarshal(s.layoutdata, &layout); err != nil {
		return nil
	}
	return &layout
}

// buildSession snapshots the host's state and optional terminal layout into a
// session.Session ready to write to disk.
func (s *Sam) buildSession(layout *proto.Layout) *session.Session {
	sess := &session.Session{
		Version:     session.Version,
		LastPattern: string(s.lastpat),
	}
	if len(s.curwd) > 0 {
		sess.Cwd = cleanname(string(s.curwd))
	}

	tagToIdx := make(map[int]int, len(s.file))
	shellTagToIdx := make(map[int]int)
	for _, g := range s.file {
		if g == s.cmd {
			continue
		}
		if g.isShell() {
			// Save only running interactive W shells; skip W cmd and exited windows.
			if g.shell.interactive && g.shell.alive {
				s.refreshShellPWD(g)
				sidx := len(sess.Shells)
				shellTagToIdx[g.tag] = sidx
				sess.Shells = append(sess.Shells, session.Shell{Dir: g.shell.pwd})
			}
			continue
		}
		idx := len(sess.Files)
		tagToIdx[g.tag] = idx
		sf := session.File{
			Unread: g.unread,
			Dirty:  fileisdirty(g),
		}
		if len(g.name) > 0 {
			sf.Name = cleanname(string(s.fullname(slices.Clone(g.name))))
		}
		if g.unread {
			if g.hasinitline {
				line := int(g.initline)
				sf.InitLine = &line
			}
		} else {
			if g.dot.r.p1 != 0 || g.dot.r.p2 != 0 {
				sf.Dot = []int{int(g.dot.r.p1), int(g.dot.r.p2)}
			}
			if g.mark.p1 != 0 || g.mark.p2 != 0 {
				sf.Mark = []int{int(g.mark.p1), int(g.mark.p2)}
			}
		}
		if sf.Dirty || (len(g.name) == 0 && g.b.nc() > 0) {
			if hasraw(g.b.c) {
				sf.TextBase64 = base64.StdEncoding.EncodeToString(encode(nil, g.b.c))
			} else {
				txt := string(g.b.c)
				sf.Text = &txt
			}
			if g.found.CRLF != nil {
				v := *g.found.CRLF
				sf.FoundCRLF = &v
			}
			if len(g.name) > 0 && g.disk.known() {
				sf.Disk = &session.Disk{
					Dev:   int64(g.disk.dev),
					Ino:   int64(g.disk.qid),
					Mtime: g.disk.mtime,
					Size:  g.disk.size,
				}
			}
		}
		if opts := optionsToSession(g.opts); !opts.Empty() {
			sf.Options = &opts
		}
		sess.Files = append(sess.Files, sf)
		if g == s.curfile {
			i := idx
			sess.CurrentFile = &i
		}
	}

	if layout != nil && layout.Screen[0] > 0 && layout.Screen[1] > 0 {
		sess.Screen = &session.Screen{
			Width:    layout.Screen[0],
			Height:   layout.Screen[1],
			DpWidth:  layout.DpScreen[0],
			DpHeight: layout.DpScreen[1],
		}
		for _, w := range layout.Windows {
			if s.cmd != nil && w.Tag == s.cmd.tag {
				sess.Windows = append(sess.Windows, session.Window{
					Command: true,
					Rect:    []int{w.Rect[0], w.Rect[1], w.Rect[2], w.Rect[3]},
					Current: w.Current,
					Front:   w.Front,
				})
				continue
			}
			if sidx, ok := shellTagToIdx[w.Tag]; ok {
				i := sidx
				sess.Windows = append(sess.Windows, session.Window{
					Shell:   &i,
					Rect:    []int{w.Rect[0], w.Rect[1], w.Rect[2], w.Rect[3]},
					Color:   w.Color,
					Current: w.Current,
					Work:    w.Work,
					Jump:    w.Jump,
					Front:   w.Front,
				})
				continue
			}
			idx, ok := tagToIdx[w.Tag]
			if !ok {
				continue
			}
			i := idx
			sw := session.Window{
				File:    &i,
				Rect:    []int{w.Rect[0], w.Rect[1], w.Rect[2], w.Rect[3]},
				Origin:  w.Origin,
				SelBack: w.SelBack,
				Color:   w.Color,
				Current: w.Current,
				Work:    w.Work,
				Jump:    w.Jump,
				Front:   w.Front,
			}
			if w.P0 != 0 || w.P1 != 0 {
				sw.Dot = []int{w.P0, w.P1}
			}
			sess.Windows = append(sess.Windows, sw)
		}
	}
	return sess
}

// loadSession restores sess into the host and, when the terminal supports
// FeatureLayout and sess has windows, sends Hsetlayout to restore them.
func (s *Sam) loadSession(sess *session.Session, warnings []string, startup bool) {
	if !startup {
		s.settempfile()
		for _, g := range s.tempfile {
			if g != s.cmd {
				s.delete(g)
			}
		}
		s.current(nil)
		s.lastfile = nil
		if s.merge.f != s.cmd {
			s.merge = Merge{}
		}
		s.clearjumps()
	}
	for _, w := range warnings {
		s.dprint("?warning: %s\n", w)
	}

	if sess.Cwd != "" {
		dir := expandname(sess.Cwd, s.home())
		if err := os.Chdir(dir); err != nil {
			s.dprint("?warning: chdir %q: %s\n", s.tilde(dir), s.oserr(err))
		}
		s.getcurwd()
	}

	if sess.LastPattern != "" {
		s.lastpat = []rune(sess.LastPattern)
		s.patset = true
	} else {
		if len(s.lastpat) > 0 && s.downloaded {
			s.patset = true
		} else {
			s.patset = false
		}
		s.lastpat = nil
	}

	sendLayout := s.downloaded && s.termfeatures&proto.FeatureLayout != 0 &&
		sess.Screen != nil && len(sess.Windows) > 0
	hasWindow := make([]bool, len(sess.Files))
	if sendLayout {
		for _, w := range sess.Windows {
			if !w.Command && w.File != nil {
				hasWindow[*w.File] = true
			}
		}
	}

	loaded := make([]*File, len(sess.Files))
	anyDirty := false
	for i, sf := range sess.Files {
		if s.stopped() {
			s.abortstop()
		}
		f := s.newfile()
		if sf.Options != nil {
			f.opts = sessionToOptions(*sf.Options)
		}
		var name []rune
		if sf.Name != "" {
			exp := expandname(sf.Name, s.home())
			name = s.fixname([]rune(exp))
		}
		s.logsetname(f, name)
		switch {
		case sf.Dirty || sf.HasText():
			s.restoreSessionDirty(f, name, sf)
		case len(name) == 0:
			f.unread = false
			f.cleanseq = f.seq
		case !sf.Unread || hasWindow[i]:
			s.restoreSessionClean(f, name)
		default:
			// Unread file with no window stays unread in the menu.
			if sf.InitLine != nil {
				f.initline = Posn(*sf.InitLine)
				f.hasinitline = true
			}
		}
		if !f.unread {
			f.dot.r = clampRange(sf.Dot, f.b.nc())
			f.ndot.r = f.dot.r
			f.mark = clampRange(sf.Mark, f.b.nc())
		}
		if fileisdirty(f) {
			anyDirty = true
		}
		loaded[i] = f
	}
	s.quitok = !anyDirty

	loadedShells := make([]*File, len(sess.Shells))
	if s.downloaded && s.termfeatures&proto.FeatureShell != 0 {
		fallbackDir := ""
		if len(s.curwd) > 0 {
			fallbackDir = cleanname(string(s.curwd))
		}
		for i, sh := range sess.Shells {
			if s.stopped() {
				s.abortstop()
			}
			dir := fallbackDir
			if sh.Dir != "" {
				cand := expandname(sh.Dir, s.home())
				if fi, err := os.Stat(cand); err == nil && fi.IsDir() {
					dir = cleanname(cand)
				} else {
					s.dprint("?warning: shell dir %q unavailable; using %q\n", s.tilde(cand), s.tilde(fallbackDir))
				}
			}
			wf, err := s.startShell("", dir, nil, false)
			if err != nil {
				s.dprint("?warning: starting shell: %v\n", err)
				continue
			}
			loadedShells[i] = wf
		}
	}

	var curFile *File
	if sendLayout {
		for _, w := range sess.Windows {
			if !w.Work || w.Command {
				continue
			}
			if w.File != nil {
				curFile = loaded[*w.File]
				break
			}
			if w.Shell != nil && loadedShells[*w.Shell] != nil {
				curFile = loadedShells[*w.Shell]
				break
			}
		}
	}
	if curFile == nil && sess.CurrentFile != nil {
		curFile = loaded[*sess.CurrentFile]
	}
	if curFile == nil && !s.downloaded && len(loaded) > 0 {
		curFile = loaded[0]
	}
	s.current(curFile)

	if sendLayout {
		s.sendSetLayout(sess, loaded, loadedShells)
	}
}

// readFileInto loads the disk file at name into an empty, unread f without
// calling hiccough on I/O errors.
func (s *Sam) readFileInto(f *File, name []rune) error {
	fd, err := os.Open(string(name))
	if err != nil {
		return err
	}
	defer fd.Close()
	if fi, statErr := fd.Stat(); statErr == nil && fi.IsDir() {
		return errIsDir
	}
	data, err := io.ReadAll(fd)
	if err != nil {
		return err
	}
	var ends lineends
	runes, _, raw := decode(make([]rune, 0, len(data)), data, true)
	runes = ends.all(runes)
	if len(runes) > 0 {
		s.bufinsert(&f.b, 0, runes)
	}
	f.unread = false
	f.found = ends.found()
	f.opensize = int64(len(data))
	f.cleanseq = f.seq
	f.closeok = true
	s.state(f, Clean)
	s.warnraw(raw)
	s.warneol(f, name, &ends)
	s.warnoversized(f, name, f.found, f.opensize)
	if di, ok := statfd(fd); ok {
		f.setdisk(di)
		s.checkqid(f)
	}
	return nil
}

func (s *Sam) restoreSessionClean(f *File, name []rune) {
	if err := s.readFileInto(f, name); err != nil {
		s.dprint("?warning: can't open \"%s\": %s\n", s.tilde(string(name)), s.oserr(err))
		f.unread = false
		f.cleanseq = f.seq
	}
}

// restoreSessionDirty restores a modified or nameless buffer from its embedded
// text.  For a named file that exists on disk, the disk contents are loaded
// first as the clean baseline and the saved text is applied as one undoable
// change, matching rescue restoration so u reverts to disk and w warns if the
// file changed on disk since the session was saved.
func (s *Sam) restoreSessionDirty(f *File, name []rune, sf session.File) {
	var text []rune
	var rawSize int64
	if sf.TextBase64 != "" {
		raw, _ := base64.StdEncoding.DecodeString(sf.TextBase64)
		rawSize = int64(len(raw))
		text, _, _ = decode(nil, raw, true)
	} else if sf.Text != nil {
		rawSize = int64(len(*sf.Text))
		text, _, _ = decode(nil, []byte(*sf.Text), true)
	}

	if len(name) != 0 {
		_ = s.readFileInto(f, name)
	}
	if f.unread {
		f.unread = false
		f.cleanseq = f.seq
		if sf.FoundCRLF != nil {
			v := *sf.FoundCRLF
			f.found.CRLF = &v
		}
		f.opensize = rawSize
		s.warnoversized(f, name, f.found, f.opensize)
	}

	old := f.b.c
	oldn, newn := Posn(len(old)), Posn(len(text))
	var pre, suf Posn
	for pre < oldn && pre < newn && old[pre] == text[pre] {
		pre++
	}
	for suf < oldn-pre && suf < newn-pre && old[oldn-1-suf] == text[newn-1-suf] {
		suf++
	}
	if pre < oldn || pre < newn {
		s.logdelete(f, pre, oldn-suf)
		for p := pre; p < newn-suf; {
			n := min(newn-suf-p, BLOCKSIZE)
			s.loginsert(f, oldn-suf, text[p:p+n])
			p += n
		}
		f.ndot.r = Range{pre, newn - suf}
		if s.fileupdate(f, false, false) {
			s.seq++
		}
	}
	if fileisdirty(f) {
		var di diskInfo
		if d := sf.Disk; d != nil {
			di = diskInfo{
				dev:   uint32(d.Dev),
				qid:   uint64(d.Ino),
				mtime: time.Unix(0, d.Mtime.UnixNano()),
				size:  d.Size,
			}
		}
		f.setdisk(di)
	}
}

// sendSetLayout initializes rasps for every file and shell with windows in sess
// and sends Hsetlayout to the terminal.
func (s *Sam) sendSetLayout(sess *session.Session, loaded, loadedShells []*File) {
	payload := proto.SetLayout{
		Screen: [2]int{sess.Screen.Width, sess.Screen.Height},
	}
	bound := make(map[*File]bool)
	frontDot := make(map[*File]Range)
	frontOrigin := make(map[*File]Posn)
	for _, w := range sess.Windows {
		if w.Command {
			if s.cmd == nil {
				continue
			}
			payload.Windows = append(payload.Windows, proto.WindowLayout{
				Tag:     s.cmd.tag,
				Rect:    [4]int{w.Rect[0], w.Rect[1], w.Rect[2], w.Rect[3]},
				Current: w.Current,
				Front:   w.Front,
			})
			continue
		}
		if w.Shell != nil {
			f := loadedShells[*w.Shell]
			if f == nil {
				continue
			}
			nc := int(f.b.nc())
			if !bound[f] {
				bound[f] = true
				f.rasp = Rasp{p: []uint32{}, init: true}
				if f.b.nc() > 0 {
					s.rgrow(&f.rasp, 0, f.b.nc())
				}
				o := s.options(f)
				o.Expand = false
				o.Indent = false
				f.toldopts = &o
				payload.Files = append(payload.Files, proto.SetLayoutFile{
					Tag:        f.tag,
					Runes:      nc,
					Tab:        o.Tab,
					Shell:      true,
					ShellAlive: f.shell.alive,
					ShellPWD:   f.shell.pwd,
				})
			}
			r := Range{f.b.nc(), f.b.nc()}
			if w.Front {
				frontDot[f] = r
				frontOrigin[f] = 0
			} else if _, seen := frontDot[f]; !seen {
				frontDot[f] = r
				frontOrigin[f] = 0
			}
			payload.Windows = append(payload.Windows, proto.WindowLayout{
				Tag:     f.tag,
				Rect:    [4]int{w.Rect[0], w.Rect[1], w.Rect[2], w.Rect[3]},
				Origin:  0,
				P0:      nc,
				P1:      nc,
				Color:   w.Color,
				Current: w.Current,
				Work:    w.Work,
				Jump:    w.Jump,
				Front:   w.Front,
			})
			continue
		}
		f := loaded[*w.File]
		nc := int(f.b.nc())
		r := clampRange(w.Dot, f.b.nc())
		origin := min(max(w.Origin, 0), nc)
		if origin >= nc && nc > 0 {
			// The file shrank on disk since saving; show its last
			// line rather than an empty view past EOF.
			p := nc - 1
			if p > 0 && f.b.c[p] == '\n' {
				p--
			}
			for p > 0 && f.b.c[p-1] != '\n' {
				p--
			}
			origin = p
		}
		if !bound[f] {
			bound[f] = true
			f.rasp = Rasp{p: []uint32{}, init: true}
			if f.b.nc() > 0 {
				s.rgrow(&f.rasp, 0, f.b.nc())
			}
			o := s.options(f)
			f.toldopts = &o
			payload.Files = append(payload.Files, proto.SetLayoutFile{
				Tag:    f.tag,
				Runes:  nc,
				Tab:    o.Tab,
				Expand: o.Expand,
				Indent: o.Indent,
			})
		}
		if w.Front {
			frontDot[f] = r
			frontOrigin[f] = Posn(origin)
		} else if _, seen := frontDot[f]; !seen {
			frontDot[f] = r
			frontOrigin[f] = Posn(origin)
		}
		payload.Windows = append(payload.Windows, proto.WindowLayout{
			Tag:     f.tag,
			Rect:    [4]int{w.Rect[0], w.Rect[1], w.Rect[2], w.Rect[3]},
			Origin:  origin,
			P0:      int(r.p1),
			P1:      int(r.p2),
			SelBack: w.SelBack && r.p1 != r.p2,
			Color:   w.Color,
			Current: w.Current,
			Work:    w.Work,
			Jump:    w.Jump,
			Front:   w.Front,
		})
	}
	for f, r := range frontDot {
		f.dot.r = r
		f.ndot.r = r
		f.tdot = r
		f.torigin = frontOrigin[f]
		f.hasOrigin = !f.isShell() && s.termfeatures&proto.FeatureJumpOrigin != 0
	}
	data, err := json.Marshal(&payload)
	if err != nil {
		return
	}
	s.outTl(Hsetlayout, Posn(len(data)))
	s.Write(s.out, data)
	s.layoutsent = true
}

func clampRange(r []int, nc Posn) Range {
	if len(r) != 2 {
		return Range{}
	}
	p1 := min(max(Posn(r[0]), 0), nc)
	p2 := min(max(Posn(r[1]), p1), nc)
	return Range{p1, p2}
}

func optionsToSession(o OptionSet) session.Options {
	cloneInt := func(p *int) *int {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	cloneBool := func(p *bool) *bool {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	return session.Options{
		Tab:     cloneInt(o.Tab),
		Expand:  cloneBool(o.Expand),
		Indent:  cloneBool(o.Indent),
		Trim:    cloneBool(o.Trim),
		FinalNL: cloneBool(o.FinalNL),
		Reload:  cloneBool(o.Reload),
		CRLF:    cloneBool(o.CRLF),
		Rescue:  cloneBool(o.Rescue),
	}
}

func sessionToOptions(o session.Options) OptionSet {
	cloneInt := func(p *int) *int {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	cloneBool := func(p *bool) *bool {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	return OptionSet{
		Tab:     cloneInt(o.Tab),
		Expand:  cloneBool(o.Expand),
		Indent:  cloneBool(o.Indent),
		Trim:    cloneBool(o.Trim),
		FinalNL: cloneBool(o.FinalNL),
		Reload:  cloneBool(o.Reload),
		CRLF:    cloneBool(o.CRLF),
		Rescue:  cloneBool(o.Rescue),
	}
}
