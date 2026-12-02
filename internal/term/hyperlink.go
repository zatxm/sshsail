package term

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type hyperlinkRecord struct {
	target string
	token  uint32
}

func (l *line) hyperlinkAt(col int) uint32 {
	if l.hyperlinks == nil || col < 0 || col >= len(*l.hyperlinks) {
		return 0
	}
	return (*l.hyperlinks)[col]
}
func (l *line) setHyperlink(col int, id uint32) { l.setHyperlinkRange(col, col+1, id) }
func (l *line) setHyperlinkRange(first, last int, id uint32) {
	if l.hyperlinks == nil && id == 0 {
		return
	}
	l.fitHyperlinks(len(l.cells))
	if l.hyperlinks == nil {
		store := make([]uint32, len(l.cells))
		l.hyperlinks = &store
	}
	row := *l.hyperlinks
	if id == 0 {
		clear(row[first:last])
		return
	}
	for c := first; c < last; c++ {
		row[c] = id
	}
}
func (l *line) fitHyperlinks(cols int) {
	if l.hyperlinks == nil {
		return
	}
	row := *l.hyperlinks
	if cap(row) < cols {
		extended := make([]uint32, cols)
		copy(extended, row)
		*l.hyperlinks = extended
	} else {
		resized := row[:cols]
		if cols > len(row) {
			clear(resized[len(row):])
		}
		*l.hyperlinks = resized
	}
}

func (t *Terminal) internHyperlink(data []byte) uint32 {
	if len(data) == 0 || len(data) > maxHyperlinkTarget || !utf8.Valid(data) {
		return 0
	}
	target := string(data)
	if strings.IndexFunc(target, unicode.IsControl) >= 0 {
		return 0
	}
	if id, ok := t.hyperlinkByTarget[target]; ok {
		return id
	}
	if t.hyperlinkByTarget == nil {
		t.hyperlinkByTarget = make(map[string]uint32)
	}
	if t.nextHyperlink == ^uint32(0) {
		t.nextHyperlink = 0
		clear(t.hyperlinkByTarget)
		t.hyperlinks = t.hyperlinks[:0]
	}
	id := t.nextHyperlink + 1
	t.nextHyperlink = id
	slot := int((id - 1) % maxHyperlinks)
	value := hyperlinkRecord{token: id, target: target}
	if slot < len(t.hyperlinks) {
		delete(t.hyperlinkByTarget, t.hyperlinks[slot].target)
		t.hyperlinks[slot] = value
	} else {
		t.hyperlinks = append(t.hyperlinks, value)
	}
	t.hyperlinkByTarget[target] = id
	return id
}
func (t *Terminal) hyperlinkTarget(id uint32) string {
	if id == 0 {
		return ""
	}
	index := (id - 1) % maxHyperlinks
	if int(index) < len(t.hyperlinks) {
		row := t.hyperlinks[index]
		if row.token == id {
			return row.target
		}
	}
	return ""
}
