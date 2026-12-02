package term

import (
	"sort"
)

func (t *Terminal) printASCII(data []byte) {
	t.clearStalePrompt()
	for len(data) > 0 {
		row := t.scr.lines[t.cy]
		n := min(len(data), t.cols-t.cx)
		if t.bulkPaint(row) && (t.modes.Autowrap || n == len(data)) {
			paintText(t, row, data[:n], 1)
			data = data[n:]
			if len(data) > 0 {
				t.wrap()
			}
			continue
		}
		t.putGlyph(rune(data[0]), 1)
		data = data[1:]
	}
}
func (t *Terminal) printRunes(runes []rune) {
	t.clearStalePrompt()
	for len(runes) > 0 {
		row := t.scr.lines[t.cy]
		width := Width(runes[0])
		if width > 0 && t.bulkPaint(row) {
			limit := min(len(runes), (t.cols-t.cx)/width)
			end := 0
			for end < limit && Width(runes[end]) == width {
				end++
			}
			if end > 0 {
				paintText(t, row, runes[:end], width)
				runes = runes[end:]
				continue
			}
		}
		t.putGlyph(runes[0], width)
		runes = runes[1:]
	}
}
func (t *Terminal) bulkPaint(row *line) bool {
	return !t.pend && !t.modes.Insert && t.pen.hyperlink == 0 && row.hyperlinks == nil && len(row.marks) == 0
}
func paintText[T byte | rune](t *Terminal, row *line, text []T, width int) {
	start := t.cx
	end := start + len(text)*width
	t.preparePaint(row, start, end)
	area := row.span(start, end-start)
	front := t.pen.cell()
	if width == 1 {
		for i, glyph := range text {
			front.R = rune(glyph)
			area[i] = front
		}
	} else {
		back := front
		front.Attr |= WideHead
		back.Attr |= WideTail
		for i, glyph := range text {
			front.R = rune(glyph)
			area[i*2], area[i*2+1] = front, back
		}
	}
	t.finishPaint(row, end, rune(text[len(text)-1]))
}

func (t *Terminal) print(r rune) {
	t.clearStalePrompt()
	if t.charsets[t.gl] == charsetGraphics && r >= 0x5f && r <= 0x7e {
		r = decLineDrawing[r-0x5f]
	}
	t.putGlyph(r, Width(r))
}
func (t *Terminal) putGlyph(r rune, width int) {
	if width == 0 {
		t.combine(r)
		return
	}
	width = min(width, t.cols)
	if t.pend {
		t.wrap()
	}
	row := t.scr.lines[t.cy]
	if width > t.cols-t.cx {
		if !t.modes.Autowrap {
			return
		}
		t.eraseRange(row, t.cx, t.cols)
		t.wrap()
		row = t.scr.lines[t.cy]
	}
	start, end := t.cx, t.cx+width
	if t.modes.Insert {
		t.insertCells(row, start, width)
	}
	t.preparePaint(row, start, end)
	row.dropMarks(start, end)
	pixels := row.span(start, width)
	head := t.pen.cell()
	head.R = r
	if width == 2 {
		head.Attr |= WideHead
		pixels[1] = t.pen.cell()
		pixels[1].Attr |= WideTail
	}
	pixels[0] = head
	row.setHyperlinkRange(start, end, t.pen.hyperlink)
	t.finishPaint(row, end, r)
}

// Sever a wide glyph only when the edit crosses its head/tail boundary.
func (t *Terminal) preparePaint(row *line, start, end int) {
	if start > 0 && row.cells[start].Attr&WideTail != 0 {
		row.orphan(start - 1)
	}
	if end < t.cols && row.cells[end].Attr&WideTail != 0 {
		row.orphan(end)
	}
}
func (t *Terminal) finishPaint(row *line, end int, r rune) {
	t.stamp(row)
	row.version++
	t.lastRune = r
	t.cx = min(t.cols-1, end)
	t.pend = end == t.cols && t.modes.Autowrap
}
func (t *Terminal) wrap() {
	t.scr.lines[t.cy].wrapped = true
	t.cx, t.pend = 0, false
	t.index()
}
func (t *Terminal) combine(r rune) {
	col := t.cx
	if !t.pend {
		col--
	}
	if col < 0 {
		return
	}
	row := t.scr.lines[t.cy]
	col = wideStart(row.cells, col)
	if row.cells[col].R == 0 || len(row.marks) >= maxMarks {
		return
	}
	i := sort.Search(len(row.marks), func(i int) bool { return int(row.marks[i].Col) > col })
	row.marks = append(row.marks, Mark{})
	copy(row.marks[i+1:], row.marks[i:])
	row.marks[i] = Mark{uint16(col), r}
	row.version++
}

var decLineDrawing = []rune("\u00a0◆▒␉␌␍␊°±␤␋┘┐┌└┼⎺⎻─⎼⎽├┤┴┬│≤≥π≠£·")
