package term

type reflow struct {
	rows  []*line
	cells []Cell
	links []uint32
	marks []reflowMark
}

type reflowMark struct {
	column int
	rune   rune
}

// An anchor enters as a buffer coordinate and leaves as a new buffer
// coordinate. Cursor anchors also preserve unprinted columns they sit on.
type resizeAnchor struct {
	row, col   int
	offset     int
	keepColumn bool
}

func (t *Terminal) reflowMain() {
	screen := &t.main
	visibleRows := len(screen.lines)
	total := t.histCount + visibleRows
	promptRow, havePrompt := t.promptForResize()
	textEnd := total
	if havePrompt {
		textEnd = t.histCount + promptRow
		t.resizePrompt(promptRow)
	}

	widthChangedLayout := !t.onAlt && t.cx >= t.cols || screen.saved.valid && screen.saved.x >= t.cols
	if !widthChangedLayout {
		for i := range textEnd {
			row := t.mainRow(i)
			if row.wrapped || row.contentWidth() > t.cols {
				widthChangedLayout = true
				break
			}
		}
	}
	if !widthChangedLayout {
		return
	}

	caret := resizeAnchor{row: t.histCount + t.cy, col: t.cx, keepColumn: true}
	savedY := min(screen.saved.y, visibleRows-1)
	saved := resizeAnchor{row: t.histCount + savedY, col: min(screen.saved.x, t.cols-1), keepColumn: true}
	top := resizeAnchor{row: t.histCount}
	var positions [3]*resizeAnchor
	anchors := append(positions[:0], &top)
	if !t.onAlt {
		anchors = append(anchors, &caret)
	}
	if screen.saved.valid {
		anchors = append(anchors, &saved)
	}
	// An anchor is consumed exactly once. This also prevents a relocated row
	// number from being matched again against the old buffer.
	unmapped := anchors
	work := &t.reflow
	work.rows = work.rows[:0]
	for start := 0; start < textEnd; {
		end := start + 1
		for end < textEnd && t.mainRow(end-1).wrapped {
			end++
		}
		var local [3]*resizeAnchor
		count := 0
		next := unmapped[:0]
		for _, a := range unmapped {
			if a.row < end {
				local[count] = a
				count++
			} else {
				next = append(next, a)
			}
		}
		unmapped = next
		t.reflowGroup(start, end, local[:count])
		start = end
	}
	promptStart := len(work.rows)
	for i := textEnd; i < total; i++ {
		work.rows = append(work.rows, t.mainRow(i))
	}
	for _, a := range unmapped {
		a.row = promptStart + a.row - textEnd
		a.col = min(a.col, t.cols-1)
	}

	first := top.row
	follow := &caret
	previousY := t.cy
	if t.onAlt {
		follow = nil
		if screen.saved.valid {
			follow, previousY = &saved, savedY
		}
	}
	if follow != nil && (previousY == visibleRows-1 || follow.row >= first+visibleRows) {
		first = follow.row - visibleRows + 1
	}
	first = clampInt(first, 0, len(work.rows)-1)
	for i := range screen.lines {
		if next := first + i; next < len(work.rows) {
			row := work.rows[next]
			t.fitCols(row)
			screen.lines[i] = row
		} else {
			screen.lines[i] = t.allocLine()
		}
	}
	t.replaceHistoryRows(work.rows[:first])
	work.release()
	if !t.onAlt {
		t.cx, t.cy = caret.col, clampInt(caret.row-first, 0, visibleRows-1)
	}
	if screen.saved.valid {
		screen.saved.x, screen.saved.y = saved.col, clampInt(saved.row-first, 0, visibleRows-1)
	}
	if havePrompt {
		t.promptLine = t.scrolled + uint64(clampInt(promptStart-first, 0, visibleRows-1)) + 1
	}
}

func (t *Terminal) mainRow(index int) *line {
	if index < t.histCount {
		return t.histAt(index)
	}
	return t.main.lines[index-t.histCount]
}

func (t *Terminal) reflowGroup(start, end int, anchors []*resizeAnchor) {
	work := &t.reflow
	first := t.mainRow(start)
	if start+1 == end {
		width := first.contentWidth()
		for _, a := range anchors {
			if a.keepColumn {
				width = max(width, a.col+1)
			}
		}
		if width <= t.cols {
			for _, a := range anchors {
				a.row, a.col = len(work.rows), min(a.col, t.cols-1)
			}
			first.wrapped = false
			work.rows = append(work.rows, first)
			return
		}
	}

	work.cells, work.links, work.marks = work.cells[:0], work.links[:0], work.marks[:0]
	for i := start; i < end; i++ {
		row := t.mainRow(i)
		size := row.contentWidth()
		for _, a := range anchors {
			if a.row == i && a.keepColumn {
				size = max(size, min(a.col+1, len(row.cells)))
			}
		}
		at := len(work.cells)
		for _, a := range anchors {
			if a.row == i {
				a.offset = at + min(max(size-1, 0), a.col)
			}
		}
		work.cells = append(work.cells, row.cells[:size]...)
		if row.hyperlinks != nil || len(work.links) != 0 {
			work.links = append(work.links, make([]uint32, at+size-len(work.links))...)
			if row.hyperlinks != nil {
				copy(work.links[at:], *row.hyperlinks)
			}
		}
		for _, mark := range row.marks {
			if column := int(mark.Col); column < size {
				work.marks = append(work.marks, reflowMark{column: at + column, rune: mark.R})
			}
		}
	}

	marks := work.marks
	previous := start
	var mapped [3]bool
	for offset := 0; ; {
		stop := min(offset+t.cols, len(work.cells))
		if stop < len(work.cells) && t.cols > 1 && work.cells[stop].Attr&WideTail != 0 {
			stop--
		}
		var row *line
		if previous < end {
			row = t.mainRow(previous)
			row.version++
			previous++
		} else {
			t.nextID++
			row = &line{id: t.nextID, at: first.at}
		}
		row.cells = append(row.cells[:0], work.cells[offset:stop]...)
		row.used = stop - offset
		row.wrapped = stop < len(work.cells)
		resliceRowLinks(row, work.links, offset, stop)
		row.marks = row.marks[:0]
		if t.cols == 1 && len(row.cells) == 1 {
			t.repairWide(row, 0)
		}
		for len(marks) != 0 && marks[0].column < stop {
			mark := marks[0]
			marks = marks[1:]
			column := mark.column - offset
			if row.cells[column].R != 0 && len(row.marks) < maxMarks {
				row.marks = append(row.marks, Mark{Col: uint16(column), R: mark.rune})
			}
		}
		for i, a := range anchors {
			if !mapped[i] && (a.offset < stop || !row.wrapped) {
				a.row, a.col = len(work.rows), clampInt(a.offset-offset, 0, t.cols-1)
				mapped[i] = true
			}
		}
		work.rows = append(work.rows, row)
		if !row.wrapped {
			break
		}
		offset = stop
	}
}

func resliceRowLinks(row *line, links []uint32, start, end int) {
	if len(links) == 0 {
		row.hyperlinks = nil
		return
	}
	rowLinks := links[start:end]
	for _, id := range rowLinks {
		if id != 0 {
			if row.hyperlinks == nil {
				var storage []uint32
				row.hyperlinks = &storage
			}
			*row.hyperlinks = append((*row.hyperlinks)[:0], rowLinks...)
			return
		}
	}
	row.hyperlinks = nil
}

func (work *reflow) release() {
	clear(work.rows)
	work.rows = work.rows[:0]
	if cap(work.cells) > 1<<16 {
		work.cells, work.links, work.marks = nil, nil, nil
	}
}

func (row *line) contentWidth() int {
	for i := min(row.used, len(row.cells)) - 1; i >= 0; i-- {
		cell := row.cells[i]
		if cell.R != 0 || cell.Attr != 0 || row.hyperlinkAt(i) != 0 {
			return i + 1
		}
	}
	return 0
}
