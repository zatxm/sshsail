package term

func (t *Terminal) eraseLine2(row *line) {
	t.eraseRange(row, 0, t.cols)
	row.wrapped = false
}

func (t *Terminal) eraseDisplay(area int) {
	if area == 3 {
		t.clearHistory()
		t.version++
		return
	}
	rows := t.scr.lines
	first, last := 0, len(rows)
	switch area {
	case 0:
		t.eraseRange(rows[t.cy], t.cx, t.cols)
		first = t.cy + 1
	case 1:
		t.eraseRange(rows[t.cy], 0, t.cx+1)
		last = t.cy
	case 2:
		if !t.onAlt {
			t.pushScreenToHistory()
		}
	default:
		return
	}
	for _, row := range rows[first:last] {
		t.eraseLine2(row)
	}
}

func (t *Terminal) insertCells(row *line, start, count int) {
	t.shiftRow(row, start, count, true)
}

func (t *Terminal) shiftRow(row *line, start, count int, insert bool) {
	count = min(count, t.cols-start)
	if count <= 0 {
		return
	}
	// Copy the same span across the characters, links and combining marks.
	from, to := start+count, start
	blankStart, blankEnd := t.cols-count, t.cols
	delta, keepFrom, keepUntil := -count, start+count, t.cols
	if insert {
		row.touch(t.cols)
		from, to = to, from
		blankStart, blankEnd = start, start+count
		delta, keepFrom, keepUntil = count, start, t.cols-count
	}
	length := t.cols - start - count
	copy(row.cells[to:to+length], row.cells[from:from+length])
	if row.hyperlinks != nil {
		links := *row.hyperlinks
		copy(links[to:to+length], links[from:from+length])
		clear(links[blankStart:blankEnd])
	}
	row.fill(blankStart, blankEnd, t.blankCell())
	marks := row.marks[:0]
	for _, mark := range row.marks {
		col := int(mark.Col)
		if col >= start {
			if col < keepFrom || col >= keepUntil {
				continue
			}
			mark.Col = uint16(col + delta)
		}
		marks = append(marks, mark)
	}
	row.marks = marks
	t.repairWide(row, start-1)
	t.repairWide(row, to)
	if insert {
		t.repairWide(row, t.cols-1)
	}
	row.version++
}
