package term

type BufferPosition struct{ Line, Column int }

type textCell struct {
	at, after BufferPosition
	glyph     rune
	marks     []Mark
	link      uint32
}

// Iterate cells in retained order. A boundary has no cell and distinguishes
// hard line breaks from automatic wraps. Wide tails never emit a second rune.
func (t *Terminal) textCells(first, last int) func(func(textCell, bool) bool) {
	return func(yield func(textCell, bool) bool) {
		for index := first; index < last; index++ {
			row := t.bufferLine(index)
			stop := len(row.cells)
			for stop > 0 {
				c := row.cells[stop-1]
				hasMark := len(row.marks) > 0 && int(row.marks[len(row.marks)-1].Col) >= stop-1
				if hasMark || c.Attr&WideTail != 0 || (c.R != 0 && c.R != ' ') {
					break
				}
				stop--
			}
			marks := row.marks
			for col, c := range row.cells[:stop] {
				if c.Attr&WideTail != 0 {
					continue
				}
				for len(marks) > 0 && int(marks[0].Col) < col {
					marks = marks[1:]
				}
				count := 0
				for count < len(marks) && int(marks[count].Col) == col {
					count++
				}
				symbol := c.R
				attached := marks[:count]
				if symbol < 32 || symbol >= 127 && symbol < 160 || c.Attr&Hidden != 0 {
					symbol = ' '
					attached = nil
				}
				width := 1
				if c.Attr&WideHead != 0 {
					width = 2
				}
				cell := textCell{at: BufferPosition{index, col}, after: BufferPosition{index, min(t.cols, col+width)}, glyph: symbol, marks: attached, link: row.hyperlinkAt(col)}
				if !yield(cell, false) {
					return
				}
				marks = marks[count:]
			}
			if !row.wrapped && !yield(textCell{}, true) {
				return
			}
		}
	}
}

func (t *Terminal) bufferLineCount() int {
	if t.onAlt {
		return len(t.alt.lines)
	}
	return t.histCount + len(t.main.lines)
}
func (t *Terminal) bufferLine(index int) *line {
	if t.onAlt {
		return t.alt.lines[index]
	}
	mainIndex := index - t.histCount
	if mainIndex >= 0 {
		return t.main.lines[mainIndex]
	}
	return t.histAt(index)
}
func (t *Terminal) ViewLine(row int) int {
	if row < 0 || row >= t.rows {
		return -1
	}
	if !t.onAlt {
		row += t.histCount - t.view
	}
	return row
}
func (t *Terminal) RevealLine(line int) bool {
	if t.onAlt || line < 0 || line >= t.bufferLineCount() {
		return false
	}
	offset := max(0, min(t.histCount, t.histCount-line+t.rows/2))
	if offset == t.view {
		return false
	}
	t.view = offset
	t.version++
	return true
}
func (t *Terminal) linkGroupStart(index int) int {
	for index > 0 && t.bufferLine(index-1).wrapped {
		index--
	}
	return index
}
func (t *Terminal) linkGroupEnd(index int) int {
	for last := t.bufferLineCount(); index < last; index++ {
		if !t.bufferLine(index).wrapped {
			return index + 1
		}
	}
	return index
}
func beforePosition(a, b BufferPosition) bool {
	return a.Line < b.Line || a.Line == b.Line && a.Column < b.Column
}
