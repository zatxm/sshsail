package term

import (
	"slices"
	"unicode/utf8"
)

// ScreenDiff turns an accepted Mosh screen into the next screen. A nil
// baseline or a changed grid size requires a complete repaint.
func ScreenDiff(from, to *Terminal) []byte {
	if to == nil || from == to {
		return nil
	}
	w := frameWriter{x: -1}
	var previous []*line
	if from != nil && from.cols == to.cols && from.rows == to.rows && from.onAlt == to.onAlt {
		previous = from.scr.lines
	}
	shift, bottom := 0, 0
	if previous == nil {
		w.data = append(w.data, "\x1b[r\x1b[0m\x1b[H\x1b[2J"...)
		w.penSet = true
	} else if shift, bottom = scrollDistance(previous, to.scr.lines); shift > 0 {
		w.rendition(pen{})
		if bottom < to.rows {
			w.data = appendCSI(w.data, 0, "r", 1, bottom)
		}
		w.move(bottom-1, 0)
		for range shift {
			w.data = append(w.data, '\n')
		}
		if bottom < to.rows {
			w.data = appendCSI(w.data, 0, "r")
		}
	}
	painted := len(w.data) != 0
	for y, next := range to.scr.lines {
		var old *line
		switch {
		case previous == nil, y < bottom && y+shift >= bottom:
		case y < bottom:
			old = previous[y+shift]
		default:
			old = previous[y]
		}
		w.x = -1
		painted = w.row(y, next, old) || painted
	}
	if painted || from == nil || from.cx != to.cx || from.cy != to.cy {
		w.x = -1
		w.move(to.cy, to.cx)
	}
	return displayModes(w.data, from, to)
}

// A row keeps its ID when moved and gets a fresh one when recycled. Match
// the retained prefix of the next screen against the old rows to preserve
// the scrollback without treating identical blank rows as a scroll.
func scrollDistance(old, next []*line) (int, int) {
	if len(old) < 2 || old[0].id == next[0].id {
		return 0, 0
	}
	for offset := 1; offset < len(old); offset++ {
		if old[offset].id != next[0].id || !equalGridRow(old[offset], next[0]) {
			continue
		}
		end := offset + 1
		for end < len(old) && old[end].id == next[end-offset].id {
			end++
		}
		return offset, end
	}
	return 0, 0
}

func equalGridRow(a, b *line) bool {
	return slices.Equal(a.cells, b.cells) && slices.Equal(a.marks, b.marks)
}

type frameWriter struct {
	data   []byte
	x      int
	pen    pen
	penSet bool
}

func (w *frameWriter) move(y, x int) {
	if w.x != x {
		w.data = appendCSI(w.data, 0, "H", y+1, x+1)
		w.x = x
	}
}

// row walks the two sparse combining-mark lists along with the cells. It
// travels once through a row and emits an erase for a run of changed blanks.
func (w *frameWriter) row(y int, next, old *line) bool {
	if old != nil && equalGridRow(old, next) {
		return false
	}
	var oldCells []Cell
	var oldMarks []Mark
	if old != nil {
		oldCells, oldMarks = old.cells, old.marks
	}
	length := len(next.cells)
	nextMarks := next.marks
	startSize := len(w.data)
	for x := 0; x < length; {
		cell := next.cells[x]
		if cell.Attr&WideTail != 0 {
			x++
			continue
		}
		n := 1
		if cell.Attr&WideHead != 0 && x+1 < length {
			n = 2
		}
		marks := marksInColumn(&nextMarks, x)
		before := marksInColumn(&oldMarks, x)
		same := cell == frameCellAt(oldCells, x) && slices.Equal(marks, before)
		if n == 2 {
			same = same && next.cells[x+1] == frameCellAt(oldCells, x+1)
		}
		if same {
			x += n
			continue
		}
		style := pen{fg: cell.FG, bg: cell.BG, attr: cell.Attr &^ (WideHead | WideTail)}
		w.move(y, x)
		w.rendition(style)
		if cell.R == 0 && style.fg == 0 && style.attr == 0 && len(marks) == 0 {
			end := x + 1
			for end < length && next.cells[end] == cell &&
				(len(nextMarks) == 0 || int(nextMarks[0].Col) > end) {
				end++
			}
			w.data = appendCSI(w.data, 0, "X", end-x)
			x = end
			continue
		}
		w.glyph(cell.R)
		for _, mark := range marks {
			w.glyph(mark.R)
		}
		x += n
		w.x = x
	}
	return len(w.data) != startSize
}

func frameCellAt(cells []Cell, x int) Cell {
	if x < len(cells) {
		return cells[x]
	}
	return Cell{}
}

func marksInColumn(marks *[]Mark, x int) []Mark {
	remaining := *marks
	for len(remaining) > 0 && int(remaining[0].Col) < x {
		remaining = remaining[1:]
	}
	n := 0
	for n < len(remaining) && int(remaining[n].Col) == x {
		n++
	}
	*marks = remaining[n:]
	return remaining[:n]
}

func (w *frameWriter) glyph(r rune) {
	if r < ' ' || r == 0x7f {
		r = ' '
	}
	w.data = utf8.AppendRune(w.data, r)
}

func (w *frameWriter) rendition(style pen) {
	if w.penSet && w.pen == style {
		return
	}
	w.pen, w.penSet = style, true
	var args [19]int
	codes := args[:1] // SGR 0 resets any parts not present in this style.
	for code := 1; code < len(enableAttributes); code++ {
		if code != 6 && style.attr&enableAttributes[code] != 0 {
			codes = append(codes, code)
		}
	}
	codes = colorCodes(codes, 38, style.fg)
	codes = colorCodes(codes, 48, style.bg)
	w.data = appendCSI(w.data, 0, "m", codes...)
}

func colorCodes(codes []int, channel int, color Color) []int {
	switch color.Kind() {
	case PaletteColor:
		return append(codes, channel, 5, int(color.Index()))
	case TrueColor:
		r, g, b := color.Components()
		return append(codes, channel, 2, int(r), int(g), int(b))
	}
	return codes
}

func displayModes(out []byte, from, to *Terminal) []byte {
	var before Modes
	before.CursorVisible = true
	var title string
	if from != nil {
		before, title = from.modes, from.title
	}
	if title != to.title {
		out = append(out, "\x1b]0;"...)
		for _, r := range to.title {
			if r >= ' ' && r != 0x7f {
				out = utf8.AppendRune(out, r)
			}
		}
		out = append(out, '\a')
	}
	for _, mode := range [...]struct {
		no         int
		old, state bool
	}{
		{25, before.CursorVisible, to.modes.CursorVisible},
		{1, before.AppCursorKeys, to.modes.AppCursorKeys},
		{2004, before.BracketedPaste, to.modes.BracketedPaste},
		{5, before.ReverseVideo, to.modes.ReverseVideo},
		{1004, before.FocusReporting, to.modes.FocusReporting},
		{9001, before.Win32Input, to.modes.Win32Input},
	} {
		if mode.old != mode.state {
			command := "l"
			if mode.state {
				command = "h"
			}
			out = appendCSI(out, '?', command, mode.no)
		}
	}
	out = replaceDECMode(out, mouseProtocols[before.Mouse], mouseProtocols[to.modes.Mouse])
	out = replaceDECMode(out, mouseFormats[before.MouseEncoding], mouseFormats[to.modes.MouseEncoding])
	code := cursorStyleCode(to)
	if (from == nil && code != 0) || (from != nil && code != cursorStyleCode(from)) {
		out = appendCSI(out, 0, " q", code)
	}
	return out
}

func replaceDECMode(out []byte, old, next int) []byte {
	if old != next {
		if old != 0 {
			out = appendCSI(out, '?', "l", old)
		}
		if next != 0 {
			out = appendCSI(out, '?', "h", next)
		}
	}
	return out
}

func cursorStyleCode(t *Terminal) int {
	if !t.cursorStyled {
		return 0
	}
	code := 1
	switch t.cursor {
	case CursorUnderline:
		code = 3
	case CursorBar:
		code = 5
	}
	if t.cursorSteady {
		code++
	}
	return code
}
