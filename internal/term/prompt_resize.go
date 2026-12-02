package term

func (t *Terminal) promptForResize() (int, bool) {
	if !t.promptActive || t.onAlt {
		return 0, false
	}
	row := int(t.promptLine) - int(t.scrolled) - 1
	if row > t.cy || row >= len(t.main.lines) {
		return 0, false
	}
	return max(0, row), true
}

// Keep the shell's original prompt until its line editor redraws on resize.
func (t *Terminal) resizePrompt(first int) {
	rows := t.main.lines
	if !t.promptStale || len(t.promptSaved) == 0 {
		t.dropPromptRows()
		t.promptSaved = append(t.promptSaved, rows[first:t.cy+1]...)
		t.promptCol = t.cx
	}
	t.promptStale = true
	t.cx = min(t.promptCol, t.cols-1)
	for i, original := range t.promptSaved {
		y := first + i
		if y >= len(rows) {
			break
		}
		var row *line
		if rows[y] == original {
			row = t.allocLine()
		} else {
			row = t.recycle(rows[y])
		}
		rows[y] = row
		width := copy(row.cells, original.cells)
		row.used, row.wrapped = min(original.used, width), original.wrapped
		if original.hyperlinks != nil {
			links := make([]uint32, width)
			copy(links, *original.hyperlinks)
			row.hyperlinks = &links
		}
		for _, mark := range original.marks {
			if int(mark.Col) >= width {
				break
			}
			row.marks = append(row.marks, mark)
		}
		if width > 0 {
			t.repairWide(row, width-1)
		}
	}
}

func (t *Terminal) clearStalePrompt() {
	if !t.promptStale {
		return
	}
	if t.onAlt {
		t.promptStale = false
		t.dropPromptRows()
		return
	}
	current := t.scrolled + uint64(t.cy) + 1
	if t.promptLine != current || t.cx > t.promptStart {
		return
	}
	rows := t.main.lines
	last := min(len(rows), t.cy+len(t.promptSaved))
	for y := t.cy; y < last; y++ {
		rows[y] = t.recycle(rows[y])
	}
	t.promptStale = false
	t.dropPromptRows()
}

func (t *Terminal) dropPromptRows() {
	clear(t.promptSaved)
	t.promptSaved = t.promptSaved[:0]
}
