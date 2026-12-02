package term

import (
	"strings"
	"unicode"
)

// End is the first cell after the last matched rune.
type SearchMatch struct{ Start, End BufferPosition }

func (t *Terminal) Search(dst []SearchMatch, query string, limit int) ([]SearchMatch, bool) {
	dst = dst[:0]
	if limit <= 0 {
		return dst, false
	}
	for match := range t.matches(query) {
		if len(dst) == limit {
			return dst, true
		}
		dst = append(dst, match)
	}
	return dst, false
}

func (t *Terminal) SearchFrom(dst []SearchMatch, query string, limit, line int, backward bool) ([]SearchMatch, int, bool) {
	dst = dst[:0]
	if limit <= 0 {
		return dst, -1, false
	}
	var ascending, wrapped matchWindow
	total := 0
	for match := range t.matches(query) {
		total++
		eligible := match.End.Line >= line
		if backward {
			eligible = match.Start.Line <= line
		}
		if eligible {
			ascending.push(match, limit, backward)
		} else {
			wrapped.push(match, limit, backward)
		}
	}
	if total == 0 {
		return dst, -1, false
	}
	remaining := limit - len(ascending.values)
	selected := ascending.values
	spill := wrapped.chronological()
	if backward {
		dst = append(dst, ascending.chronological()...)
		dst = append(dst, spill[max(0, len(spill)-remaining):]...)
		first := len(selected) - 1
		if first < 0 {
			first = len(dst) - 1
		}
		return dst, first, total > limit
	}
	dst = append(dst, spill[:min(len(spill), remaining)]...)
	first := len(dst)
	if len(selected) == 0 {
		first = 0
	}
	dst = append(dst, selected...)
	return dst, first, total > limit
}

type matchWindow struct {
	values      []SearchMatch
	overwritten int
}

func (w *matchWindow) push(hit SearchMatch, limit int, tail bool) {
	if len(w.values) < limit {
		w.values = append(w.values, hit)
	} else if tail {
		w.values[w.overwritten%limit] = hit
		w.overwritten++
	}
}
func (w matchWindow) chronological() []SearchMatch {
	if w.overwritten == 0 {
		return w.values
	}
	pos := w.overwritten % len(w.values)
	if pos == 0 {
		return w.values
	}
	ordered := append(make([]SearchMatch, 0, len(w.values)), w.values[pos:]...)
	return append(ordered, w.values[:pos]...)
}

// KMP preserves overlapping matches without materializing scrollback as text.
func (t *Terminal) matches(query string) func(func(SearchMatch) bool) {
	return func(yield func(SearchMatch) bool) {
		if query == "" || strings.ContainsAny(query, "\r\n") {
			return
		}
		needle := []rune(strings.ToLower(query))
		jumps := make([]int, len(needle))
		prefix := 0
		for i := 1; i < len(needle); i++ {
			prefix = advanceMatch(needle, jumps, prefix, needle[i])
			jumps[i] = prefix
		}
		locations := make([]BufferPosition, len(needle))
		matched, cursor := 0, 0
		visit := func(r rune, cell textCell) bool {
			matched = advanceMatch(needle, jumps, matched, unicode.ToLower(r))
			locations[cursor] = cell.at
			cursor++
			if cursor == len(needle) {
				cursor = 0
			}
			if matched < len(needle) {
				return true
			}
			matched = jumps[matched-1]
			return yield(SearchMatch{Start: locations[cursor], End: cell.after})
		}
		for cell, boundary := range t.textCells(0, t.bufferLineCount()) {
			if boundary {
				matched, cursor = 0, 0
				continue
			}
			if !visit(cell.glyph, cell) {
				return
			}
			for _, mark := range cell.marks {
				if !visit(mark.R, cell) {
					return
				}
			}
		}
	}
}
func advanceMatch(pattern []rune, rollback []int, prefix int, next rune) int {
	for prefix > 0 && pattern[prefix] != next {
		prefix = rollback[prefix-1]
	}
	if pattern[prefix] == next {
		return prefix + 1
	}
	return prefix
}
