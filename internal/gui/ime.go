//go:build !nogui

package gui

import (
	"image"
	"slices"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/ixtenu/gamgee/internal/term"
)

// imeState bridges Gio's input-method events and commands (Wayland
// text-input-v3 and X11 IBus) with the terminal's preedit and editing methods.
type imeState struct {
	// Gio's view of the editor state, updated as Gio's IME events arrive
	// and as we send SelectionCmd and SnippetCmd.
	gioSel       key.Range
	gioComposing bool
	gioCompose   key.Range

	// The preedit last passed to the terminal, kept so a later batch that
	// updates only the preedit selection knows the composing runes.
	preeditRunes []rune
	preeditSel   key.Range

	// When the terminal clears a preedit on its own (for example, on a
	// click or a bound key), Gio cancels composition on the next update
	// and echoes a clearPreedit sequence back on the following frame.
	// cancelPending suppresses that echo so it does not alter the file.
	cancelPending bool
	cancelling    key.Range

	// suppressSel skips the SelectionEvent paired with a suppressed
	// EditorInsert so it does not begin a batch and resurrect a cleared
	// preedit.
	suppressSel bool

	// The last SelectionCmd and Snippet sent to Gio, so unchanged state is
	// not resent every frame.
	lastSel  key.SelectionCmd
	lastSnip key.Snippet
	sent     bool

	batch imeBatch
}

// imeBatch collects a contiguous run of IME events (EditEvent,
// CompositionEvent, SelectionEvent) within a single frame.  Gio sends
// EditEvent before the CompositionEvent that marks whether the inserted text
// is preedit or a commit, so batching lets us distinguish the two cleanly.
type imeBatch struct {
	active     bool
	hadPreedit bool
	delBefore  int
	delAfter   int
	commit     []rune
	committed  bool

	hasPending bool
	pendRange  key.Range // range in Gio coordinates covered by pendRunes
	pendRunes  []rune

	preedit    []rune
	preeditSel key.Range // selection within preedit
}

func (b *imeBatch) flushPending() {
	if !b.hasPending {
		return
	}
	b.commit = append(b.commit, b.pendRunes...)
	b.committed = true
	b.hasPending = false
	b.pendRunes = nil
}

func (m *imeState) begin() {
	if m.batch.active {
		return
	}
	m.batch = imeBatch{
		active:     true,
		hadPreedit: m.gioComposing && !m.cancelPending,
	}
	if m.batch.hadPreedit {
		m.batch.preedit = slices.Clone(m.preeditRunes)
		m.batch.preeditSel = m.preeditSel
	}
}

// discard drops the pending IME event batch without altering Gio's tracked
// editor state, forcing sync to re-send the terminal's true state (and cancel
// any composition Gio just started for a dead key).  On macOS, Gio emits
// EditEvent (from interpretKeyEvents) before the matching key.Event, so a
// bound Option or printable key discards the text that interpretKeyEvents just
// produced.
func (m *imeState) discard() {
	m.suppressSel = false
	if !m.batch.active {
		return
	}
	m.sent = false
	m.batch = imeBatch{}
}

func (m *imeState) edit(e key.EditEvent, suppress bool) {
	r := normRange(e.Range)
	runes := []rune(e.Text)
	if suppress {
		// Gio's EditorInsert already advanced Gio's selection and
		// snippet; mark sent=false so sync restores the terminal's
		// true state, and ignore the paired SelectionEvent.
		pos := r.Start + len(runes)
		m.gioSel = key.Range{Start: pos, End: pos}
		m.suppressSel = true
		m.sent = false
		return
	}
	m.suppressSel = false
	m.begin()
	b := &m.batch

	// Swallow Gio's clearPreedit echo after an external cancellation.  If a
	// different edit arrives instead (for example, when Wayland skipped
	// clearPreedit), abandon the stale cancellation so the new edit runs
	// normally.
	wasStaleCancel := false
	if m.cancelPending {
		if r == m.cancelling && len(runes) == 0 {
			m.cancelPending = false
			m.gioComposing = false
			m.gioSel = key.Range{Start: r.Start, End: r.Start}
			m.sent = false
			return
		}
		m.cancelPending = false
		m.gioComposing = false
		m.sent = false
		wasStaleCancel = true
	}

	// Clearing or replacing the active composing region.
	if m.gioComposing && r == m.gioCompose {
		b.flushPending()
		b.preedit = nil
		b.preeditSel = key.Range{}
		m.gioComposing = false
		m.gioSel = key.Range{Start: r.Start, End: r.Start}
		if len(runes) > 0 {
			// IBus replaces the preedit range directly with the
			// next preedit or with committed text; wait for the
			// following CompositionEvent to tell which.
			b.hasPending = true
			b.pendRange = key.Range{Start: r.Start, End: r.Start + len(runes)}
			b.pendRunes = runes
			m.gioSel = key.Range{Start: r.Start + len(runes), End: r.Start + len(runes)}
		}
		return
	}

	b.flushPending()
	sel := normRange(m.gioSel)
	if !wasStaleCancel && !m.gioComposing && (r.Start < sel.Start || r.End > sel.End) {
		// Surrounding-text deletion (Wayland delete_surrounding_text).
		before := max(sel.Start-r.Start, 0)
		after := max(r.End-sel.End, 0)
		if before > 0 {
			if len(b.commit) >= before {
				b.commit = b.commit[:len(b.commit)-before]
			} else {
				b.delBefore += before - len(b.commit)
				b.commit = b.commit[:0]
			}
		}
		b.delAfter += after
		b.committed = true
		m.gioSel = key.Range{Start: r.Start, End: r.Start}
		if len(runes) > 0 {
			b.hasPending = true
			b.pendRange = key.Range{Start: r.Start, End: r.Start + len(runes)}
			b.pendRunes = runes
			m.gioSel = key.Range{Start: r.Start + len(runes), End: r.Start + len(runes)}
		}
		return
	}

	// Normal edit at the selection: XKB typing, IME commit, or new preedit.
	b.hasPending = true
	b.pendRange = key.Range{Start: r.Start, End: r.Start + len(runes)}
	b.pendRunes = runes
	m.gioSel = key.Range{Start: r.Start + len(runes), End: r.Start + len(runes)}
}

func (m *imeState) composition(e key.CompositionEvent) {
	m.suppressSel = false
	m.begin()
	b := &m.batch
	r := key.Range(e)
	if r.Start < 0 {
		if m.cancelPending {
			m.cancelPending = false
			m.gioComposing = false
			m.sent = false
			return
		}
		b.flushPending()
		m.gioComposing = false
		b.preedit = nil
		b.preeditSel = key.Range{}
		return
	}
	r = normRange(r)
	m.cancelPending = false
	m.gioComposing = true
	m.gioCompose = r
	if b.hasPending && b.pendRange == r {
		b.preedit = b.pendRunes
		b.hasPending = false
		b.pendRunes = nil
	} else if r.Start == r.End {
		b.preedit = nil
	}
	b.preeditSel = key.Range{Start: len(b.preedit), End: len(b.preedit)}
}

func (m *imeState) selection(e key.SelectionEvent) {
	r := key.Range(e)
	if m.suppressSel {
		m.suppressSel = false
		m.gioSel = r
		m.sent = false
		return
	}
	m.begin()
	m.gioSel = r
	if m.gioComposing {
		s0 := min(max(r.Start-m.gioCompose.Start, 0), len(m.batch.preedit))
		s1 := min(max(r.End-m.gioCompose.Start, 0), len(m.batch.preedit))
		if s0 > s1 {
			s0, s1 = s1, s0
		}
		m.batch.preeditSel = key.Range{Start: s0, End: s1}
	}
}

func (m *imeState) snippet(key.SnippetEvent) {
	m.sent = false
}

func (m *imeState) focus(gtx layout.Context, e key.FocusEvent) {
	if e.Focus {
		// Tell Gio that this handler accepts text input, which enables
		// Wayland's zwp_text_input_v3 protocol.
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
		m.sent = false
	}
}

// flush applies the collected IME event batch to t.
func (m *imeState) flush(t *term.Term) {
	m.suppressSel = false
	b := &m.batch
	if !b.active {
		return
	}
	b.flushPending()
	if b.committed || b.delBefore > 0 || b.delAfter > 0 {
		t.IMECommit(b.delBefore, b.delAfter, string(b.commit))
		m.preeditRunes = nil
		m.preeditSel = key.Range{}
	}
	if m.gioComposing && !m.cancelPending && len(b.preedit) > 0 {
		t.SetPreedit(string(b.preedit), b.preeditSel.Start, b.preeditSel.End)
		m.preeditRunes = slices.Clone(b.preedit)
		m.preeditSel = b.preeditSel
	} else if b.hadPreedit || (m.gioComposing && !m.cancelPending) {
		t.ClearPreedit()
		m.preeditRunes = nil
		m.preeditSel = key.Range{}
	}
	m.batch = imeBatch{}
}

// sync reports the terminal's selection, caret geometry, and surrounding text
// to Gio so the input method can place its candidate window and stay in sync.
func (m *imeState) sync(gtx layout.Context, tag event.Tag, t *term.Term, caret key.Caret, compBounds image.Rectangle) {
	st := t.IMEState()
	if st.Composing && t.Busy() {
		// While queued IME commits wait behind a busy host, hold off on
		// pushing a pre-commit snippet/selection so Gio does not cancel
		// the active composition before the commit drains.
		m.sent = false
		return
	}

	// If Gio still believes a composition is active but the terminal has
	// cleared it (for example, on a click or a bound key), tell Gio so it
	// cancels composition with the input method.
	forceCancel := false
	if !st.Composing && m.gioComposing && !m.cancelPending {
		m.cancelPending = true
		m.cancelling = m.gioCompose
		m.preeditRunes = nil
		m.preeditSel = key.Range{}
		m.sent = false
		forceCancel = true
	}

	selCmd := key.SelectionCmd{
		Tag:               tag,
		Range:             key.Range{Start: st.Sel0, End: st.Sel1},
		Caret:             caret,
		CompositionBounds: compBounds,
	}
	snip := key.Snippet{
		Range: key.Range{Start: st.Start, End: st.End},
		Text:  st.Text,
	}

	// Gio cancels composition only when Selection.Range changes or the new
	// snippet disagrees with the old one.  If both happen to agree despite
	// clearing preedit (for example, an empty file with the cursor at 0),
	// nudge Selection.Range so Gio's clearPreedit is guaranteed to run.
	if forceCancel && selCmd.Range == m.gioSel && snippetsConsistent(m.lastSnip, snip) {
		if selCmd.Range.Start != m.cancelling.End || selCmd.Range.End != m.cancelling.End {
			selCmd.Range = key.Range{Start: m.cancelling.End, End: m.cancelling.End}
		} else if selCmd.Range.Start != m.cancelling.Start || selCmd.Range.End != m.cancelling.Start {
			selCmd.Range = key.Range{Start: m.cancelling.Start, End: m.cancelling.Start}
		}
	}

	if !m.sent || selCmd != m.lastSel {
		gtx.Execute(selCmd)
		m.lastSel = selCmd
		m.gioSel = selCmd.Range
	}
	if !m.sent || snip != m.lastSnip {
		gtx.Execute(key.SnippetCmd{Tag: tag, Snippet: snip})
		m.lastSnip = snip
	}
	m.sent = true
}

// imeGeometry returns the caret and composition bounds of the current window
// in pixel coordinates for key.SelectionCmd.
func (u *ui) imeGeometry(scene *term.Scene) (key.Caret, image.Rectangle) {
	var cur *term.Window
	for i := range scene.Windows {
		if scene.Windows[i].Current {
			cur = &scene.Windows[i]
			break
		}
	}
	if cur == nil {
		return key.Caret{}, image.Rectangle{}
	}
	var comp image.Rectangle
	for _, r := range cur.Preedit {
		comp = comp.Union(r)
	}
	var topLeft image.Point
	switch {
	case len(cur.Preedit) > 0 && len(cur.Selection) > 0:
		// Anchor the candidate popup under the active conversion clause.
		topLeft = cur.Selection[0].Min
	case cur.Tick:
		topLeft = cur.TickAt
	case len(cur.Selection) > 0:
		topLeft = cur.Selection[0].Min
	case len(cur.Preedit) > 0:
		topLeft = cur.Preedit[0].Min
	default:
		topLeft = cur.Text.Min
	}
	ascent := u.font.ascent
	descent := u.font.height - ascent
	return key.Caret{
		Pos:     f32.Pt(float32(topLeft.X), float32(topLeft.Y+ascent)),
		Ascent:  float32(ascent),
		Descent: float32(descent),
	}, comp
}

func normRange(r key.Range) key.Range {
	if r.Start > r.End {
		r.Start, r.End = r.End, r.Start
	}
	return r
}

// snippetsConsistent matches Gio's areSnippetsConsistent in app/ime.go.
func snippetsConsistent(old, new key.Snippet) bool {
	r := old.Range
	r.Start = max(r.Start, new.Start)
	r.End = max(r.End, r.Start)
	r.End = min(r.End, new.End)
	return snippetSub(old, r) == snippetSub(new, r)
}

func snippetSub(s key.Snippet, r key.Range) string {
	for r.Start > s.Start && r.Start < s.End {
		_, n := utf8.DecodeRuneInString(s.Text)
		s.Text = s.Text[n:]
		s.Start++
	}
	for r.End < s.End && r.End > s.Start {
		_, n := utf8.DecodeLastRuneInString(s.Text)
		s.Text = s.Text[:len(s.Text)-n]
		s.End--
	}
	return s.Text
}
