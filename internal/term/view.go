package term

import (
	"bytes"
	"slices"
	"unicode/utf8"
)

// Single-character cell labels, so repainting a screen does not allocate.
var asciiCellText = func() (text [utf8.RuneSelf]string) {
	for i := range text {
		text[i] = string(rune(i))
	}
	return
}()

const maxCellText = 4096

// GlyphCache reuses single-rune labels when drawing a terminal.
type GlyphCache map[rune]string

func (cache *GlyphCache) Text(r rune) string {
	if r >= 0 && r < utf8.RuneSelf {
		return asciiCellText[r]
	}
	if s, ok := (*cache)[r]; ok {
		return s
	}
	if *cache == nil || len(*cache) >= maxCellText {
		*cache = make(map[rune]string)
	}
	s := string(r)
	(*cache)[r] = s
	return s
}

func (t *Terminal) Cursor() Cursor {
	y := t.cy + t.view
	return Cursor{
		X: t.cx, Y: y, Style: t.cursor, Steady: t.cursorSteady,
		Visible: y < t.rows && t.modes.CursorVisible,
	}
}

func (t *Terminal) lineAt(y int) *line {
	if offset := y - t.view; offset >= 0 {
		return t.scr.lines[offset]
	} else {
		return t.histAt(t.histCount + offset)
	}
}

func (t *Terminal) Row(y int) Row {
	return t.rowOf(t.lineAt(y))
}

func (t *Terminal) rowOf(source *line) Row {
	visible := min(len(source.cells), t.cols)
	cells := source.cells[:visible]
	if visible != 0 && cells[visible-1].Attr&WideHead != 0 {
		visible--
		bg := cells[visible].BG
		cells = cells[:visible]
		if bg != 0 {
			// A history row can be wider than the current grid. Never mutate
			// the stored half: it may become visible at a later width.
			cells = append(slices.Clone(cells), Cell{BG: bg})
		}
	}
	marks := source.marks
	for len(marks) != 0 && int(marks[len(marks)-1].Col) >= visible {
		marks = marks[:len(marks)-1]
	}
	return Row{
		ID: source.id, Version: source.version,
		Cells: cells, Marks: marks, Used: min(source.used, len(cells)),
		Written: source.at, Wrapped: source.wrapped,
	}
}

func (t *Terminal) RetainedFrom() (uint64, bool) {
	return t.lineBase(), t.bufferLineCount() > 0
}

func (t *Terminal) LineNumber(y int) uint64 {
	return (t.scrolled + 1 - uint64(t.view)) + uint64(y)
}

func (t *Terminal) LineID(number uint64) (uint64, bool) {
	base := t.lineBase()
	if number >= base {
		index := number - base
		if index < uint64(t.bufferLineCount()) {
			return t.bufferLine(int(index)).id, true
		}
	}
	return 0, false
}

func (t *Terminal) Scroll(delta int) bool {
	if !t.onAlt {
		next := clampInt(t.view+delta, 0, t.histCount)
		if next != t.view {
			t.view = next
			t.version++
			return true
		}
	}
	return false
}

func (t *Terminal) ClearScrollback() int {
	released := t.histBytes
	if t.hist != nil || t.histSpare != nil || t.view > 0 {
		t.clearHistory()
		t.version++
	}
	return released
}

// ClearScreen retains the active input row and its cursor column. An
// alternate screen is owned by its application and cannot be cleared here.
func (t *Terminal) ClearScreen() bool {
	if t.onAlt {
		return false
	}
	rows := t.main.lines
	if t.cy > 0 {
		rows[0], rows[t.cy] = rows[t.cy], rows[0]
	}
	t.cy = 0
	rows[0].wrapped = false
	for _, row := range rows[1:] {
		t.eraseLine2(row)
	}
	t.clearHistory()
	t.generation++
	t.version++
	return true
}

func (t *Terminal) SetScrollbackLimit(limit int) {
	limit = max(0, limit)
	if limit == t.histMax {
		return
	}
	t.histMax = limit
	if limit == 0 {
		t.clearHistory()
		t.version++
	} else if t.hist != nil {
		remain := min(limit, t.histCount)
		dropped := t.histCount - remain
		next := make([]*line, limit)
		for i := range remain {
			next[i] = t.histAt(dropped + i)
		}
		t.hist, t.histCount, t.histHead = next, remain, 0
		t.histBytes = t.historyBytes()
		t.trimHistory()
		t.version++
	}
}

func (t *Terminal) RowText(y int) string {
	var initial [128]byte
	row := t.lineAt(y)
	view := Row{Cells: row.cells, Marks: row.marks}
	data := appendRowText(initial[:0], view, 0, min(t.cols, len(view.Cells)))
	return string(bytes.TrimRight(data, " "))
}

// AppendCellText exports an exact range, including unprinted spaces. The
// interval must start and stop between glyphs.
func (t *Terminal) AppendCellText(dst []byte, y, first, end int) ([]byte, bool) {
	if y < 0 || y >= t.rows || first < 0 || first > end || end > t.cols {
		return dst, false
	}
	row := t.lineAt(y)
	if first < end && (wideStart(row.cells, first) != first ||
		end < t.cols && wideStart(row.cells, end) != end) {
		return dst, false
	}
	return appendRowText(dst, Row{Cells: row.cells, Marks: row.marks}, first, end), true
}

func (t *Terminal) Text() string {
	var out []byte
	last := 0
	for y := range t.rows {
		if y != 0 {
			out = append(out, '\n')
		}
		start := len(out)
		row := t.lineAt(y)
		view := Row{Cells: row.cells, Marks: row.marks}
		out = appendRowText(out, view, 0, min(t.cols, len(view.Cells)))
		out = out[:start+len(bytes.TrimRight(out[start:], " "))]
		if len(out) > start {
			last = len(out)
		}
	}
	return string(out[:last])
}

// AppendRetainedText includes scrollback and joins automatic wraps. Concealed
// characters and their combining marks never leave the buffer through this API.
func (t *Terminal) AppendRetainedText(dst []byte) []byte {
	begin := len(dst)
	for i := range t.bufferLineCount() {
		row := t.bufferLine(i)
		start := len(dst)
		if row.wrapped {
			// Keep spaces inside the logical line but skip unused cells at
			// the right edge, such as when a wide character moves down.
			dst = appendVisibleCells(dst, row, min(t.cols, row.used))
			continue
		}
		dst = appendVisibleCells(dst, row, t.cols)
		dst = dst[:start+len(bytes.TrimRight(dst[start:], " "))]
		dst = append(dst, '\n')
	}
	return dst[:begin+len(bytes.TrimRight(dst[begin:], "\n"))]
}

func appendVisibleCells(dst []byte, row *line, cols int) []byte {
	marks := row.marks
	for x, cell := range row.cells[:min(cols, len(row.cells))] {
		for len(marks) > 0 && int(marks[0].Col) < x {
			marks = marks[1:]
		}
		switch {
		case cell.Attr&WideTail != 0:
			continue
		case cell.Attr&Hidden != 0:
			dst = append(dst, ' ')
		default:
			if cell.R == 0 {
				cell.R = ' '
			}
			dst = utf8.AppendRune(dst, cell.R)
			for len(marks) > 0 && int(marks[0].Col) == x {
				dst = utf8.AppendRune(dst, marks[0].R)
				marks = marks[1:]
			}
		}
	}
	return dst
}
