package term

import (
	"encoding/json"
	"image"
	"slices"

	"github.com/ixtenu/gamgee/internal/proto"
)

// hgetlayout serializes the terminal's current window layout and sends it to
// the host in Tlayout.
func (t *Term) hgetlayout() {
	sz := t.screen.Size()
	layout := proto.Layout{
		Screen: [2]int{sz.X, sz.Y},
	}
	if t.pxPerDp > 0 && sz.X > 0 && sz.Y > 0 {
		layout.DpScreen = [2]float64{
			float64(sz.X) / float64(t.pxPerDp),
			float64(sz.Y) / float64(t.pxPerDp),
		}
	}
	// List windows back to front so Hsetlayout can rebuild llist in order.
	for i := len(t.llist) - 1; i >= 0; i-- {
		l := t.llist[i]
		if !l.open || l.text == nil || l.text.tag == Untagged {
			continue
		}
		r := l.entire.Sub(t.screen.Min)
		tx := l.text
		layout.Windows = append(layout.Windows, proto.WindowLayout{
			Tag:     tx.tag,
			Rect:    [4]int{r.Min.X, r.Min.Y, r.Max.X, r.Max.Y},
			Origin:  l.origin,
			P0:      l.p0,
			P1:      l.p1,
			SelBack: l.selback && l.p0 != l.p1,
			Color:   l.color,
			Current: l == t.which,
			Work:    l == t.work,
			Jump:    l == t.flast,
			Front:   l == &tx.l[tx.front],
		})
	}
	data, err := json.Marshal(&layout)
	if err != nil {
		t.errs = append(t.errs, "Tlayout: "+err.Error())
		data = []byte("{}")
	}
	t.outstart(proto.Tlayout)
	t.outlong(len(data))
	t.outsend()
	if len(data) > 0 {
		t.send(data)
	}
}

// hsetlayout replaces the open windows with those described by Hsetlayout,
// scaling rectangles proportionally to t.screen and binding each referenced
// file to its host tag so visible windows immediately request their text.
func (t *Term) hsetlayout(data []byte) {
	var layout proto.SetLayout
	if err := json.Unmarshal(data, &layout); err != nil {
		t.errs = append(t.errs, "Hsetlayout: "+err.Error())
		return
	}
	if len(layout.Windows) == 0 {
		return
	}

	t.dismissPopup()
	t.ClearPreedit()
	t.typestart = -1
	t.typeend = -1
	t.typeesc = -1
	t.modified = false
	t.chordedit = chordEdit{}
	if t.mode != nil {
		t.waitUp()
	}
	t.mode = nil
	t.menu = nil
	t.sweep = nil
	t.which = nil
	t.work = nil
	t.flast = nil

	// Close any existing non-command windows cleanly.
	for _, tx := range slices.Clone(t.text) {
		if tx == nil || tx == &t.cmd {
			continue
		}
		for i := range tx.l {
			if tx.l[i].open {
				t.close(&tx.l[i])
			}
		}
	}
	for tok, tx := range t.texttoken {
		if tx == &t.cmd {
			continue
		}
		for i := range tx.l {
			if tx.l[i].open {
				t.flclose(&tx.l[i])
			}
		}
		tx.nwin = 0
		tx.rasp.clear()
		delete(t.texttoken, tok)
	}

	// Detach existing command window frames while keeping t.cmd.rasp intact.
	for i := range t.cmd.l {
		if t.cmd.l[i].open {
			t.cmd.l[i].f.Clear()
			t.cmd.l[i].open = false
			t.cmd.l[i].ready = false
		}
	}
	t.cmd.nwin = 0
	t.cmd.front = 0
	for i := range t.cmd.origins {
		t.cmd.origins[i].stale = true
	}
	for i := range t.cmd.linenavs {
		t.cmd.linenavs[i].stale = true
	}
	t.cmd.dclick = dclickNone
	t.llist = nil

	// Bind every non-command file that has windows in layout.
	for _, lf := range layout.Files {
		m := t.whichmenu(lf.Tag)
		if m < 0 || lf.Tag == t.cmd.tag {
			continue
		}
		tx := new(Text)
		t.inittext(tx)
		tx.tag = lf.Tag
		if lf.Tab > 0 {
			tx.tab = lf.Tab
		}
		tx.expand = lf.Expand
		tx.indent = lf.Indent
		tx.shell = lf.Shell
		tx.shellAlive = lf.ShellAlive
		tx.shellPWD = lf.ShellPWD
		if lf.Shell {
			t.menuShell[m] = shellMeta{
				shell:  true,
				alive:  lf.ShellAlive,
				placed: true,
				pwd:    lf.ShellPWD,
			}
		}
		tx.rasp.init()
		if lf.Runes > 0 {
			tx.rasp.resize(0, 0, lf.Runes)
		}
		t.text[m] = tx
	}

	from := image.Pt(layout.Screen[0], layout.Screen[1])
	var wantWhich, wantWork, wantFlast *Flayer
	frontSet := make(map[*Text]bool)
	maxColor := -1

	// layout.Windows is back to front; llinsert pushes each to the front of
	// t.llist, reproducing the saved stacking order.
	for _, w := range layout.Windows {
		var tx *Text
		if w.Tag == t.cmd.tag {
			tx = &t.cmd
		} else if m := t.whichmenu(w.Tag); m >= 0 {
			tx = t.text[m]
		}
		if tx == nil {
			continue
		}
		l := t.findl(tx)
		if l == nil {
			continue
		}
		saved := image.Rect(w.Rect[0], w.Rect[1], w.Rect[2], w.Rect[3]).Canon()
		r := t.scaleRect(saved, from)

		l.open = true
		l.text = tx
		if tx != &t.cmd {
			l.color = max(w.Color, 0)
			if l.color > maxColor {
				maxColor = l.color
			}
		}
		tx.nwin++
		t.llinsert(l)
		l.visible = visNone
		l.ready = false
		l.marked = false
		l.scrolling = false
		l.scrollpend = 0
		l.click = 0
		l.cleargoal()
		l.clearcenter()
		l.clearjump()
		l.clearfollow()
		l.f.Init(t.flrect(l, r), t.m, t.tabwidth(l))
		if from.X > 0 && from.Y > 0 {
			l.anchor = saved
			l.anchorScreen = from
		} else {
			l.anchor = l.entire.Sub(t.screen.Min)
			l.anchorScreen = t.screen.Size()
		}

		if tx == &t.cmd || tx.shell {
			end := tx.rasp.nrunes
			l.origin = 0
			l.p0 = end
			l.p1 = end
			l.selback = false
		} else {
			n := tx.rasp.nrunes
			l.origin = min(max(w.Origin, 0), n)
			l.p0 = min(max(w.P0, 0), n)
			l.p1 = min(max(w.P1, l.p0), n)
			l.selback = w.SelBack && l.p0 != l.p1
		}

		if w.Front {
			tx.front = t.windex(tx, l)
			frontSet[tx] = true
		} else if !frontSet[tx] {
			tx.front = t.windex(tx, l)
		}
		if w.Current {
			wantWhich = l
		}
		if w.Work && tx != &t.cmd {
			wantWork = l
		}
		if w.Jump {
			wantFlast = l
		}
	}

	if maxColor >= 0 {
		t.nextcolor = maxColor + 1
	}

	// Never leave the terminal without a command window.
	if t.cmd.nwin == 0 {
		r := t.cmdRect()
		l := &t.cmd.l[0]
		l.open = true
		l.text = &t.cmd
		t.cmd.nwin = 1
		t.cmd.front = 0
		t.llinsert(l)
		l.visible = visNone
		l.ready = false
		l.marked = false
		l.scrolling = false
		l.scrollpend = 0
		l.click = 0
		l.cleargoal()
		l.clearcenter()
		l.clearjump()
		l.f.Init(t.flrect(l, r), t.m, t.tabwidth(l))
		l.anchor = l.entire.Sub(t.screen.Min)
		l.anchorScreen = t.screen.Size()
		end := t.cmd.rasp.nrunes
		l.origin = 0
		l.p0 = end
		l.p1 = end
		l.selback = false
	}

	for m, tx := range t.text {
		if tx != nil && tx != &t.cmd {
			if tx.nwin == 0 {
				tx.rasp.clear()
				t.text[m] = nil
			} else if tx.l[tx.front].open {
				tx.reportedOrigin = tx.l[tx.front].origin
			}
		}
	}

	if wantWhich != nil && wantWhich.open {
		t.which = wantWhich
	} else {
		t.which = &t.cmd.l[t.cmd.front]
	}
	if wantWork != nil && wantWork.open {
		t.work = wantWork
	} else {
		for _, l := range t.llist {
			if l.open && l.text != &t.cmd {
				t.work = l
				break
			}
		}
	}
	if wantFlast != nil && wantFlast.open {
		t.flast = wantFlast
	}

	t.newvisibilities()
	for _, tx := range t.text {
		if tx != nil && tx.shell {
			t.sendWinsize(tx)
		}
	}
	for i := range t.cmd.l {
		if lp := &t.cmd.l[i]; lp.open && lp.visible != visNone {
			t.center(lp, t.cmd.rasp.nrunes)
		}
	}
}
