package term

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type Position struct{ Row, Column int }
type Point struct {
	Line   uint64
	Column int
}

func (t *Terminal) SetWordSeparators(separators string) { t.wordSeparators = separators }
func (t *Terminal) PointAt(at Position) Point           { return Point{t.LineNumber(at.Row), at.Column} }

func (t *Terminal) lineBase() uint64 {
	position := t.scrolled + 1
	if !t.onAlt {
		position -= uint64(t.histCount)
	}
	return position
}
func pointLess(a, b Point) bool { return a.Line < b.Line || a.Line == b.Line && a.Column < b.Column }
func (t *Terminal) retainedPoint(at Point) Point {
	first := t.lineBase()
	last := first + uint64(t.bufferLineCount()-1)
	return Point{min(max(at.Line, first), last), min(max(at.Column, 0), t.cols-1)}
}
func (t *Terminal) clampPosition(at Position) Position {
	return Position{min(max(0, at.Row), t.rows-1), min(max(0, at.Column), t.cols-1)}
}
func (t *Terminal) AllTextRange() (Point, Point, bool) {
	first := Point{Line: t.lineBase()}
	for index := t.bufferLineCount() - 1; index >= 0; index-- {
		row := t.rowOf(t.bufferLine(index))
		if end := selectionEnd(row, 0, row.Used); end > 0 {
			return first, Point{first.Line + uint64(index), end - 1}, true
		}
	}
	return Point{}, Point{}, false
}

func (t *Terminal) SelectedText(anchor, focus Position) string {
	return t.SelectedRange(t.PointAt(t.clampPosition(anchor)), t.PointAt(t.clampPosition(focus)))
}
func (t *Terminal) SelectedRange(anchor, focus Point) string {
	return t.copyRange(anchor, focus, false)
}
func (t *Terminal) BlockRange(anchor, focus Point) string { return t.copyRange(anchor, focus, true) }

func (t *Terminal) copyRange(anchor, focus Point, block bool) string {
	if t.bufferLineCount() == 0 {
		return ""
	}
	anchor, focus = t.retainedPoint(anchor), t.retainedPoint(focus)
	if pointLess(focus, anchor) {
		anchor, focus = focus, anchor
	}
	base := t.lineBase()
	from, to := int(anchor.Line-base), int(focus.Line-base)
	var text []byte
	for index := from; index <= to; index++ {
		row := t.rowOf(t.bufferLine(index))
		left, right := 0, t.cols
		if block {
			left, right = min(anchor.Column, focus.Column), max(anchor.Column, focus.Column)+1
			left = wideStart(row.Cells, left)
		} else {
			if index == from {
				left = wideStart(row.Cells, anchor.Column)
			}
			if index == to {
				right = focus.Column + 1
			}
		}
		end := min(right, row.Used)
		if block || index == to || !row.Wrapped {
			end = selectionEnd(row, left, right)
		}
		text = appendRowText(text, row, left, end)
		if index != to && (block || !row.Wrapped) {
			text = append(text, '\n')
		}
	}
	return string(text)
}

// Trim unwritten padding and spaces at the end of the copied span. A wide
// tail that belongs to a copied glyph remains part of its coordinate range.
func selectionEnd(row Row, left, right int) int {
	right = min(right, len(row.Cells))
	mark := len(row.Marks) - 1
	for c := right - 1; c >= left; c-- {
		for mark >= 0 && int(row.Marks[mark].Col) > c {
			mark--
		}
		if mark >= 0 && int(row.Marks[mark].Col) == c {
			return c + 1
		}
		cell := row.Cells[c]
		if cell.Attr&WideTail != 0 {
			if c > left && row.Cells[c-1].R != 0 && row.Cells[c-1].R != ' ' {
				return c + 1
			}
		} else if cell.R != 0 && cell.R != ' ' {
			return c + 1
		}
	}
	return left
}
func appendRowText(dst []byte, row Row, first, last int) []byte {
	marks := row.Marks
	for col := first; col < last; col++ {
		if col >= len(row.Cells) {
			dst = append(dst, ' ')
			continue
		}
		cell := row.Cells[col]
		if cell.Attr&WideTail != 0 {
			continue
		}
		r := cell.R
		if r == 0 {
			r = ' '
		}
		dst = utf8.AppendRune(dst, r)
		for len(marks) > 0 && int(marks[0].Col) < col {
			marks = marks[1:]
		}
		for len(marks) > 0 && int(marks[0].Col) == col {
			dst = utf8.AppendRune(dst, marks[0].R)
			marks = marks[1:]
		}
	}
	return dst
}
func wideStart(cells []Cell, col int) int {
	if col > 0 && col < len(cells) && cells[col].Attr&WideTail != 0 {
		return col - 1
	}
	return col
}
func wideWidth(cells []Cell, col int) int {
	if col < len(cells) && cells[col].Attr&WideHead != 0 {
		return 2
	}
	return 1
}
func (t *Terminal) wordClass(cells []Cell, col int) byte {
	if col >= len(cells) {
		return 0
	}
	r := cells[col].R
	if r == 0 || unicode.IsSpace(r) {
		return 0
	}
	separators := t.wordSeparators
	if separators != "" {
		if strings.ContainsRune(separators, r) {
			return 2
		}
		return 1
	}
	if r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) {
		return 1
	}
	return 2
}
func (t *Terminal) wordEdges(cells []Cell, column int) (int, int) {
	column = wideStart(cells, column)
	class := t.wordClass(cells, column)
	left := column
	for left > 0 {
		candidate := wideStart(cells, left-1)
		if t.wordClass(cells, candidate) != class {
			break
		}
		left = candidate
	}
	right := column + wideWidth(cells, column)
	for right < t.cols && t.wordClass(cells, right) == class {
		right += wideWidth(cells, right)
	}
	return left, min(t.cols, right) - 1
}
func (t *Terminal) WordBounds(at Position) (Position, Position) {
	at = t.clampPosition(at)
	l, r := t.wordEdges(t.Row(at.Row).Cells, at.Column)
	return Position{at.Row, l}, Position{at.Row, r}
}
func (t *Terminal) WordRange(at Point) (Point, Point) {
	if t.bufferLineCount() == 0 {
		return at, at
	}
	at = t.retainedPoint(at)
	l, r := t.wordEdges(t.bufferLine(int(at.Line-t.lineBase())).cells, at.Column)
	return Point{at.Line, l}, Point{at.Line, r}
}
func (t *Terminal) LineRange(at Point) (Point, Point) {
	if t.bufferLineCount() == 0 {
		return at, at
	}
	at = t.retainedPoint(at)
	base := t.lineBase()
	index := int(at.Line - base)
	return Point{Line: base + uint64(t.linkGroupStart(index))}, Point{base + uint64(t.linkGroupEnd(index)-1), t.cols - 1}
}
func (t *Terminal) TokenAt(at Position) string {
	at = t.clampPosition(at)
	row := t.Row(at.Row)
	nonblank := func(col int) bool {
		if col >= len(row.Cells) {
			return false
		}
		cell := row.Cells[col]
		return cell.Attr&WideTail != 0 || (cell.R != 0 && !unicode.IsSpace(cell.R))
	}
	if !nonblank(at.Column) {
		return ""
	}
	i, j := at.Column, at.Column+1
	for i > max(0, at.Column-512) && nonblank(i-1) {
		i--
	}
	for j < min(t.cols, at.Column+513) && nonblank(j) {
		j++
	}
	text := string(appendRowText(nil, row, i, selectionEnd(row, i, j)))
	return strings.TrimRight(strings.TrimLeft(text, "([{<\"'\x60"), ")]}>\"'\x60,;:!?.")
}
