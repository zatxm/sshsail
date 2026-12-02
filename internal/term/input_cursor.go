package term

const maxInputMove = 4096

func (t *Terminal) markPromptStart(own bool) {
	t.dropPromptRows()
	t.promptStale = false
	t.promptActive = own && !t.onAlt && !t.pend
	if t.promptActive {
		t.promptLine, t.promptStart = t.scrolled+uint64(t.cy)+1, t.cx
	}
}

func (t *Terminal) markInputStart(own bool) {
	t.inputStartSet = own && !t.onAlt && !t.pend
	if t.inputStartSet {
		t.inputStart = Point{Line: t.scrolled + uint64(t.cy) + 1, Column: t.cx}
	}
}

// InputMove determines how many left or right arrow keys a shell editor
// needs to reach the clicked column of its current logical input line.
func (t *Terminal) InputMove(position Position) (int, bool) {
	if !t.inputStartSet || t.onAlt || t.pend ||
		position.Row < 0 || position.Row >= t.rows || position.Column < 0 || position.Column >= t.cols {
		return 0, false
	}
	base := t.lineBase()
	prompt, click := t.inputStart, t.PointAt(position)
	cursor := Point{Line: t.scrolled + uint64(t.cy) + 1, Column: t.cx}
	end := max(click.Line, cursor.Line)
	if prompt.Line < base || pointLess(click, prompt) || pointLess(cursor, prompt) ||
		end-base >= uint64(t.bufferLineCount()) {
		return 0, false
	}
	for i := int(prompt.Line - base); i < int(end-base); i++ {
		if !t.bufferLine(i).wrapped {
			return 0, false
		}
	}
	target := t.bufferLine(int(click.Line - base))
	if click.Line == end {
		stop := target.contentWidth()
		if cursor.Line == end {
			stop = max(stop, cursor.Column)
		}
		click.Column = min(click.Column, stop)
	}
	if click.Column > 0 && click.Column < len(target.cells) {
		click.Column = wideStart(target.cells, click.Column)
	}
	if pointLess(click, prompt) {
		return 0, false
	}
	first, last, sign := cursor, click, 1
	if pointLess(click, cursor) {
		first, last, sign = click, cursor, -1
	}
	total := 0
	for i := first.Line; i <= last.Line; i++ {
		from, to := 0, t.cols
		if i == first.Line {
			from = first.Column
		}
		if i == last.Line {
			to = last.Column
		}
		total += to - from
		cells := t.bufferLine(int(i - base)).cells
		for _, cell := range cells[min(from, len(cells)):min(to, len(cells))] {
			if cell.Attr&WideTail != 0 {
				total--
			}
		}
		if total > maxInputMove {
			return 0, false
		}
	}
	return sign * total, true
}
