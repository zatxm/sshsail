package term

import "slices"

func (t *Terminal) histAt(index int) *line {
	return t.hist[(t.histHead+index)%len(t.hist)]
}

func lineHistoryBytes(row *line) int {
	n := historyLineOverhead + cap(row.cells)*historyCellBytes + cap(row.marks)*historyMarkBytes
	if links := row.hyperlinks; links != nil {
		n += historyLinkOverhead + cap(*links)*historyLinkBytes
	}
	return n
}

func (t *Terminal) historyBytes() int {
	sum := 0
	for i := range t.histCount {
		sum += lineHistoryBytes(t.histAt(i))
	}
	return sum
}

func (t *Terminal) removeHistoryAt(slot int) *line {
	row := t.hist[slot]
	t.hist[slot] = nil
	t.histCount--
	t.histBytes -= lineHistoryBytes(row)
	if t.histCount == 0 {
		t.histHead = 0
	}
	return row
}

func (t *Terminal) dropOldest() *line {
	slot := t.histHead
	row := t.removeHistoryAt(slot)
	if t.histCount > 0 {
		t.histHead = (slot + 1) % len(t.hist)
	}
	return row
}

func (t *Terminal) trimHistory() {
	for t.histBudget > 0 && t.histBytes > t.histBudget && t.histCount != 0 {
		row := t.dropOldest()
		if t.histSpare == nil {
			t.histSpare = row
		}
	}
	t.view = min(t.view, t.histCount)
}

// A clear preserves text above the last nonblank line, including empty rows
// within that range. Trailing blank rows stay off the scrollback.
func (t *Terminal) pushScreenToHistory() {
	rows := t.scr.lines
	limit := len(rows)
	for limit > 0 && !t.lineHasContent(rows[limit-1]) {
		limit--
	}
	for i, row := range rows[:limit] {
		t.pushHistory(row)
		rows[i] = t.recycle(row)
	}
}

func (t *Terminal) lineHasContent(row *line) bool {
	if len(row.marks) > 0 {
		return true
	}
	for _, cell := range row.cells[:min(row.used, t.cols)] {
		if cell.R != 0 && cell.R != ' ' {
			return true
		}
	}
	return false
}

func (t *Terminal) pushHistory(source *line) {
	t.scrolled++
	if t.histMax == 0 {
		return
	}
	if t.hist == nil {
		t.hist = make([]*line, t.histMax)
	}
	var row *line
	switch {
	case t.histCount == len(t.hist):
		row = t.dropOldest()
	case t.histSpare != nil:
		row, t.histSpare = t.histSpare, nil
	default:
		row = &line{}
	}
	size := source.retainedWidth()
	if cap(row.cells) < size || cap(row.cells) > 4*size+64 {
		row.cells = make([]Cell, size)
	}
	row.cells = row.cells[:size]
	copy(row.cells, source.cells)
	row.used = size
	row.marks = append(row.marks[:0], source.marks...)
	links := source.hyperlinks
	switch {
	case size == 0 || links == nil:
		row.hyperlinks = nil
	case row.hyperlinks == nil:
		cloned := slices.Clone((*links)[:size])
		row.hyperlinks = &cloned
	default:
		*row.hyperlinks = append((*row.hyperlinks)[:0], (*links)[:size]...)
	}
	row.id, row.at, row.version, row.wrapped = source.id, source.at, source.version, source.wrapped
	t.hist[(t.histHead+t.histCount)%len(t.hist)] = row
	t.histBytes += lineHistoryBytes(row)
	t.histCount++
	if t.view > 0 {
		t.view++
	}
	t.trimHistory()
}

func (t *Terminal) popHistory() *line {
	slot := (t.histHead + t.histCount - 1) % len(t.hist)
	row := t.removeHistoryAt(slot)
	t.scrolled--
	t.fitCols(row)
	row.used = len(row.cells)
	t.view = min(t.view, t.histCount)
	return row
}

func (t *Terminal) clearHistory() {
	t.hist, t.histSpare = nil, nil
	t.reflow = reflow{}
	t.histHead, t.histCount, t.histBytes, t.view = 0, 0, 0, 0
}

func (t *Terminal) replaceHistoryRows(rows []*line) {
	n := min(len(rows), t.histMax)
	kept := rows[len(rows)-n:]
	t.scrolled = t.scrolled - uint64(t.histCount) + uint64(n)
	if n > 0 && t.hist == nil {
		t.hist = make([]*line, t.histMax)
	}
	clear(t.hist)
	t.histHead, t.histCount, t.histBytes = 0, n, 0
	for i, row := range kept {
		row.cells = row.cells[:row.retainedWidth()]
		row.used = len(row.cells)
		if cap(row.cells) > 4*row.used+64 {
			row.cells = slices.Clone(row.cells)
		}
		if row.used == 0 {
			row.hyperlinks = nil
		} else if links := row.hyperlinks; links != nil {
			*links = (*links)[:row.used]
			if cap(*links) > 4*row.used+64 {
				*links = slices.Clone(*links)
			}
		}
		t.hist[i] = row
		t.histBytes += lineHistoryBytes(row)
	}
	t.trimHistory()
}

func (row *line) retainedWidth() int {
	n := min(row.used, len(row.cells))
	for n != 0 && row.cells[n-1] == (Cell{}) && row.hyperlinkAt(n-1) == 0 {
		n--
	}
	return n
}
