package lineedit

import (
	"bytes"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/clipperhouse/displaywidth"

	"github.com/ixtenu/gamgee/internal/frame"
)

func sanitizeCluster(cluster []rune) []rune {
	for i, r := range cluster {
		if r >= 0x80 && r <= 0x9f {
			out := slices.Clone(cluster)
			for j := i; j < len(out); j++ {
				if out[j] >= 0x80 && out[j] <= 0x9f {
					out[j] = utf8.RuneError
				}
			}
			return out
		}
	}
	return cluster
}

// clusterWidth returns the terminal column width of one grapheme cluster at
// display column col.
func clusterWidth(cluster []rune, col int) int {
	if len(cluster) == 0 {
		return 0
	}
	if len(cluster) == 1 {
		r := cluster[0]
		if r == '\t' {
			return 8 - (col % 8)
		}
		if r < 0x20 || r == 0x7f {
			return 2
		}
	}
	return displaywidth.String(string(sanitizeCluster(cluster)))
}

// writeCluster appends the terminal rendering of cluster to dst and returns its
// display width at column col.  Tabs are rendered as spaces so erasing and
// cursor math match the terminal reliably, C0/DEL bytes use caret notation, and
// C1 control runes use U+FFFD so they cannot corrupt terminal escape state.
func writeCluster(dst *bytes.Buffer, cluster []rune, col int) int {
	w := clusterWidth(cluster, col)
	if len(cluster) == 1 {
		r := cluster[0]
		if r == '\t' {
			for range w {
				dst.WriteByte(' ')
			}
			return w
		}
		if r < 0x20 || r == 0x7f {
			dst.WriteByte('^')
			dst.WriteByte(byte(r ^ 0x40))
			return 2
		}
	}
	for _, r := range sanitizeCluster(cluster) {
		dst.WriteRune(r)
	}
	return w
}

// layoutResult holds the rendered bytes and terminal row/column coordinates of
// the cursor and end of text.
type layoutResult struct {
	rendered     []byte
	curRow       int
	curCol       int
	endRow       int
	endCol       int
	exactEndFill bool // text ended exactly at the right margin (VT100 pending wrap)
}

func layoutLine(prefix string, buf []rune, cursor int, cols int) layoutResult {
	if cols <= 0 {
		cols = defaultCols
	}
	var dst bytes.Buffer
	row, col := 0, 0
	curSet := false
	curRow, curCol := 0, 0

	place := func(cl []rune, markCursor bool) {
		// Tabs and caret-escaped control bytes emit multiple printable
		// ASCII bytes, which the terminal wraps one column at a time
		// rather than as a single wide cell.
		if len(cl) == 1 && (cl[0] == '\t' || cl[0] < 0x20 || cl[0] == 0x7f) {
			if col == cols {
				row++
				col = 0
			}
			if markCursor {
				curRow, curCol = row, col
			}
			w := writeCluster(&dst, cl, col)
			for range w {
				if col == cols {
					row++
					col = 0
				}
				col++
			}
			return
		}
		w := clusterWidth(cl, col)
		if w > 0 && (col == cols || (col > 0 && col+w > cols)) {
			row++
			col = 0
		}
		if markCursor {
			if col == cols {
				curRow, curCol = row+1, 0
			} else {
				curRow, curCol = row, col
			}
		}
		writeCluster(&dst, cl, col)
		col = min(col+w, cols)
	}

	if prefix != "" {
		pr := []rune(prefix)
		frame.EachCluster(pr, func(start, end int) bool {
			place(pr[start:end], false)
			return true
		})
	}

	curRow, curCol = row, col
	frame.EachCluster(buf, func(start, end int) bool {
		mark := !curSet && start >= cursor
		if mark {
			curSet = true
		}
		place(buf[start:end], mark)
		return true
	})
	if !curSet {
		if col == cols {
			curRow, curCol = row+1, 0
		} else {
			curRow, curCol = row, col
		}
	}

	exactEndFill := col == cols
	if exactEndFill {
		row++
		col = 0
	}
	return layoutResult{
		rendered:     dst.Bytes(),
		curRow:       curRow,
		curCol:       curCol,
		endRow:       row,
		endCol:       col,
		exactEndFill: exactEndFill,
	}
}

func appendCSI(dst *bytes.Buffer, n int, cmd byte) {
	if n <= 0 {
		return
	}
	dst.WriteString("\x1b[")
	dst.WriteString(strconv.Itoa(n))
	dst.WriteByte(cmd)
}

// redraw updates the terminal display to show prefix followed by buf with the
// cursor at rune offset cursor.
//
// While the input has stayed within a single row, redraw uses relative cursor
// motion rather than '\r' so that output without a trailing newline (such as p
// on a file lacking a final newline) is not overwritten.  Once the line wraps,
// it switches to absolute multi-row positioning with '\r' and erase-to-end-of-
// screen so all wrapped rows redraw cleanly.
func (e *Editor) redraw(prefix string, buf []rune, cursor int) {
	lay := layoutLine(prefix, buf, cursor, e.cols)
	var out bytes.Buffer

	if !e.wrapped && lay.endRow == 0 && !lay.exactEndFill {
		appendCSI(&out, e.prevCurCol, 'D')
		out.Write(lay.rendered)
		out.WriteString("\x1b[K")
		appendCSI(&out, lay.endCol-lay.curCol, 'D')
	} else {
		e.wrapped = true
		appendCSI(&out, e.prevCurRow, 'A')
		out.WriteString("\r\x1b[J")
		out.Write(lay.rendered)
		if lay.exactEndFill {
			out.WriteString("\r\n")
		}
		appendCSI(&out, lay.endRow-lay.curRow, 'A')
		out.WriteByte('\r')
		appendCSI(&out, lay.curCol, 'C')
	}

	e.prevCurRow = lay.curRow
	e.prevCurCol = lay.curCol
	e.prevEndRow = lay.endRow
	e.prevEndCol = lay.endCol
	if out.Len() > 0 {
		_, _ = e.out.Write(out.Bytes())
	}
}

// finishLine moves the cursor to the end of the rendered input and writes
// trailer (for example "\r\n" on Enter or "^C\r\n" on Control-C).
func (e *Editor) finishLine(trailer string) {
	var out bytes.Buffer
	if e.wrapped {
		appendCSI(&out, e.prevEndRow-e.prevCurRow, 'B')
		out.WriteByte('\r')
		appendCSI(&out, e.prevEndCol, 'C')
	} else {
		appendCSI(&out, e.prevEndCol-e.prevCurCol, 'C')
	}
	out.WriteString(trailer)
	_, _ = e.out.Write(out.Bytes())
	e.resetDisplay()
}

// clearScreen clears the terminal screen, homes the cursor, and resets display
// tracking so the next redraw paints from the top-left corner.
func (e *Editor) clearScreen() {
	_, _ = e.out.Write([]byte("\x1b[2J\x1b[H"))
	e.resetDisplay()
}

func (e *Editor) resetDisplay() {
	e.prevCurRow = 0
	e.prevCurCol = 0
	e.prevEndRow = 0
	e.prevEndCol = 0
	e.wrapped = false
}
