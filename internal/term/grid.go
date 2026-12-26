package term

import (
	"slices"
	"sort"
)

func (t *Terminal) blankCell() Cell {
	return Cell{BG: t.pen.bg}
}

func (t *Terminal) resizeTabs(previous []bool) {
	retained := min(len(previous), t.cols)
	if cap(previous) < t.cols {
		t.tabs = make([]bool, t.cols)
		copy(t.tabs, previous)
	} else {
		t.tabs = previous[:t.cols]
	}
	for i := retained; i < len(t.tabs); i++ {
		t.tabs[i] = i != 0 && i%8 == 0
	}
}

// An unused screen starts with the default background, independent of the pen.
func (t *Terminal) blankLines() []*line {
	rows := make([]*line, t.rows)
	for i := range rows {
		t.nextID++
		rows[i] = &line{id: t.nextID, cells: make([]Cell, t.cols)}
	}
	return rows
}

func (t *Terminal) allocLine() *line {
	return t.recycle(new(line))
}

func (t *Terminal) recycle(row *line) *line {
	cells := row.cells
	blank := t.blankCell()
	if cap(cells) < t.cols {
		row.cells = make([]Cell, t.cols)
	} else {
		row.cells = cells[:t.cols]
		clearTo := min(row.used, t.cols)
		if len(cells) < t.cols {
			clearTo = t.cols // The previous row may have been clipped.
		}
		if blank == (Cell{}) {
			clear(row.cells[:clearTo])
		}
	}
	row.used = 0
	if blank != (Cell{}) {
		row.fill(0, t.cols, blank)
	}
	row.marks = row.marks[:0]
	row.hyperlinks = nil
	row.at, row.version, row.wrapped = 0, 0, false
	t.nextID++
	row.id = t.nextID
	return row
}

func (row *line) touch(end int) {
	row.used = max(row.used, min(end, len(row.cells)))
}

func (row *line) span(start, count int) []Cell {
	stop := start + count
	row.touch(stop)
	return row.cells[start:stop]
}

func (row *line) fill(start, end int, cell Cell) {
	data := row.cells[start:end]
	if cell == (Cell{}) {
		clear(data)
		return
	}
	for i := range data {
		data[i] = cell
	}
	row.touch(end)
}

func (row *line) dropMarks(start, stop int) {
	marks := row.marks
	if len(marks) == 0 || int(marks[0].Col) >= stop || int(marks[len(marks)-1].Col) < start {
		return
	}
	left := sort.Search(len(marks), func(i int) bool { return int(marks[i].Col) >= start })
	right := left
	for right < len(marks) && int(marks[right].Col) < stop {
		right++
	}
	row.marks = slices.Delete(marks, left, right)
}

func (row *line) orphan(col int) {
	cell := &row.cells[col]
	cell.R, cell.Attr, cell.FG = 0, 0, 0
	if slots := row.hyperlinks; slots != nil && col < len(*slots) {
		(*slots)[col] = 0
	}
	row.dropMarks(col, col+1)
}

func (t *Terminal) repairWide(row *line, col int) {
	columns := row.cells
	if col < 0 || col >= len(columns) {
		return
	}
	leftMissing := col == 0 || columns[col-1].Attr&WideHead == 0
	rightMissing := col+1 == len(columns) || columns[col+1].Attr&WideTail == 0
	attrs := columns[col].Attr
	if (attrs&WideTail != 0 && leftMissing) || (attrs&WideHead != 0 && rightMissing) {
		row.orphan(col)
	}
}

func (t *Terminal) eraseRange(row *line, start, stop int) {
	start, stop = max(start, 0), min(stop, t.cols)
	if start >= stop {
		return
	}
	row.fill(start, stop, t.blankCell())
	row.dropMarks(start, stop)
	if slots := row.hyperlinks; slots != nil {
		if start == 0 && stop == t.cols {
			row.hyperlinks = nil
		} else {
			clear((*slots)[start:stop])
		}
	}
	t.repairWide(row, start-1)
	t.repairWide(row, stop)
	row.version++
	if row.at != 0 || row.used > 0 {
		t.stamp(row)
	}
}

func (t *Terminal) index() {
	if t.cy == t.bot {
		t.scrollUp(1)
	} else {
		t.cy = min(t.cy+1, t.rows-1)
	}
}

func (t *Terminal) reverseIndex() {
	if t.cy == t.top {
		t.scrollDown(1)
	} else {
		t.cy = max(0, t.cy-1)
	}
}

func (t *Terminal) scrollUp(n int) {
	t.rotate(t.top, t.bot, n, true, t.top == 0 && !t.onAlt)
}

func (t *Terminal) scrollDown(n int) {
	t.rotate(t.top, t.bot, n, false, false)
}

// Resize preserves the position of the live cursor. Only the main buffer
// reflows; a full-screen application receives the new grid geometry.
func (t *Terminal) Resize(cols, rows int) {
	cols = clampInt(cols, 1, maxCols)
	rows = clampInt(rows, 1, maxRows)
	if cols != t.cols {
		t.cols = cols
		t.inputStartSet = false
		t.resizeTabs(t.tabs)
		t.reflowMain()
	} else if rows == t.rows {
		return
	}
	for _, grid := range [2]*screen{&t.main, &t.alt} {
		if grid.lines == nil {
			// Only newly added rows can give an unused alternate screen a color.
			if rows <= t.rows || t.pen.bg == 0 {
				continue
			}
			grid.lines = t.blankLines()
		}
		active := grid == t.scr
		current := grid.lines
		for _, row := range current {
			t.fitCols(row)
		}
		grid.lines = t.resizeRows(current, rows, active, grid == &t.main)
	}
	t.rows, t.top, t.bot = rows, 0, rows-1
	t.cx, t.cy = clampInt(t.cx, 0, cols-1), clampInt(t.cy, 0, rows-1)
	t.pend = false
	t.view = min(t.view, t.histCount)
	t.version++
}

func (t *Terminal) resizeRows(current []*line, height int, active, retainHistory bool) []*line {
	delta := height - len(current)
	if delta == 0 {
		return current
	}
	if delta < 0 {
		cut := 0
		if active {
			cut = max(0, t.cy-height+1)
			t.cy -= cut
		}
		if retainHistory {
			for _, row := range current[:cut] {
				t.pushHistory(row)
			}
		}
		if cut != 0 {
			copy(current, current[cut:cut+height])
		}
		clear(current[height:])
		return current[:height]
	}

	restore := 0
	if active && retainHistory && t.cy == len(current)-1 {
		restore = min(delta, t.histCount)
		t.cy += restore
	}
	before := len(current)
	grown := slices.Grow(current, delta)[:height]
	copy(grown[restore:], grown[:before])
	for i := restore - 1; i >= 0; i-- {
		grown[i] = t.popHistory()
	}
	for i := before + restore; i < height; i++ {
		grown[i] = t.allocLine()
	}
	return grown
}

func (t *Terminal) fitCols(row *line) {
	oldWidth := len(row.cells)
	if oldWidth < t.cols {
		row.cells = slices.Grow(row.cells, t.cols-oldWidth)[:t.cols]
		clear(row.cells[oldWidth:])
	} else if oldWidth > t.cols {
		clipped := row.used > t.cols
		row.cells = row.cells[:t.cols]
		row.used = min(row.used, t.cols)
		last := t.cols - 1
		if row.cells[last].Attr&WideHead != 0 {
			row.orphan(last)
			clipped = true
		}
		oldMarks := len(row.marks)
		row.dropMarks(t.cols, oldWidth)
		if clipped || oldMarks != len(row.marks) {
			row.version++
		}
	}
	row.fitHyperlinks(t.cols)
}
