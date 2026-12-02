package term

import "slices"

func (t *Terminal) LogicalLineRange(row int) (first, last int, ok bool) {
	if t == nil {
		return 0, 0, false
	}
	index := t.ViewLine(row)
	if index < 0 || index >= t.bufferLineCount() {
		return 0, 0, false
	}
	return t.linkGroupStart(index), t.linkGroupEnd(index) - 1, true
}
func (t *Terminal) RowIsWrapped(row int) bool {
	if t == nil {
		return false
	}
	i := t.ViewLine(row)
	if i < 0 || i >= t.bufferLineCount() {
		return false
	}
	return t.bufferLine(i).wrapped || (i > 0 && t.bufferLine(i-1).wrapped)
}
func (t *Terminal) LogicalLineRows(row int) []Row {
	first, last, ok := t.LogicalLineRange(row)
	if !ok {
		return nil
	}
	result := make([]Row, last-first+1)
	for i := range result {
		result[i] = t.rowOf(t.bufferLine(first + i))
	}
	return result
}
func (t *Terminal) RetainedRow(index int) (Row, bool) {
	if t == nil || index < 0 || index >= t.bufferLineCount() {
		return Row{}, false
	}
	return t.rowOf(t.bufferLine(index)), true
}

// LogicalLineText joins automatic wraps. Spaces written before a wrap remain
// part of the text. Blank cells beyond the last printed glyph do not.
func (t *Terminal) LogicalLineText(row, budget int) (string, uint64, bool) {
	if budget <= 0 {
		return "", 0, false
	}
	first, last, ok := t.LogicalLineRange(row)
	if !ok || last-first >= budget {
		return "", 0, false
	}
	var initial [256]byte
	text := initial[:0]
	for index := first; index <= last; index++ {
		row := t.rowOf(t.bufferLine(index))
		end := selectionEnd(row, 0, row.Used)
		if index != last {
			// At an automatic wrap, an explicitly written space still belongs
			// to the logical line. Only unprinted cells are padding.
			for col, cell := range slices.Backward(row.Cells[end:row.Used]) {
				if cell.R != 0 {
					end += col + 1
					break
				}
			}
		}
		text = appendRowText(text, row, 0, end)
		if len(text) > budget {
			return "", 0, false
		}
	}
	return string(text), t.bufferLine(first).id, true
}
