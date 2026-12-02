package main

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

// Keep a display copy of the active note only. The stored Markdown and the
// editor always use the source, with its original line endings.
type noteReader struct {
	source, display string
	breaks          []int // offsets of visual line breaks, in display runes
	width, size     float32
	selection       fego.AccessNode
	pending         bool
}

func (n *notesView) noteReaderCanvas(f *sessionNoteFields) *ui.Element {
	return ui.Canvas(0, 0, func(p *ui.Painter) {
		if n.sessionDetail != f || n.sessionEditing != nil && n.sessionEditing.input == f.body {
			return
		}
		scale := float32(1)
		if n.a.w != nil {
			_, _, scale = n.a.w.Size()
		}
		// Leave room for the TextArea's inset and the vertical scrollbar.
		width := max(1, f.body.Bounds().W-32) * scale
		size := n.a.cfg.colorTheme().FontSize * scale
		r := &f.reader
		if r.source == f.note.Body && r.width == width && r.size == size {
			return
		}
		r.source, r.width, r.size = f.note.Body, width, size
		r.display, r.breaks = wrapNoteForDisplay(r.source, width, func(line string) float32 {
			w, _ := p.Measure(line, size, false)
			return w
		})
		r.pending = true
	}).Fill()
}

func (a *workspace) applySessionNoteWrap() {
	if a.noteOwner == nil || a.notes == nil {
		return
	}
	n := a.notes
	if f := n.sessionDetail; f != nil && f.reader.pending && (n.sessionEditing == nil || n.sessionEditing.input != f.body) {
		f.reader.pending = false
		f.body.SetText(f.reader.display)
	}
}

func wrapNoteForDisplay(source string, width float32, measure func(string) float32) (string, []int) {
	var breaks []int
	var display strings.Builder
	var start, lineStart, runes int
	for line := range strings.SplitSeq(source, "\n") {
		part := line
		for part != "" {
			n := noteLinePrefix(part, width, measure)
			runes += utf8.RuneCountInString(part[:n])
			if n == len(part) {
				break
			}
			lineStart += n
			display.WriteString(source[start:lineStart])
			display.WriteByte('\n')
			breaks = append(breaks, runes+len(breaks))
			start = lineStart
			part = part[n:]
		}
		lineStart += len(part) + 1
		runes++
	}
	if len(breaks) == 0 {
		return source, nil
	}
	display.WriteString(source[start:])
	return display.String(), breaks
}

func noteLinePrefix(text string, width float32, measure func(string) float32) int {
	// Only probe around the current line, even when the rest is a long URL.
	next := func(n int) int {
		for n < len(text) && !utf8.RuneStart(text[n]) {
			n++
		}
		return n
	}
	low, high := 0, next(min(len(text), 48))
	for measure(text[:high]) <= width {
		if high == len(text) {
			return high
		}
		low, high = high, next(min(len(text), 2*high))
	}
	for low+1 < high {
		mid := next((low + high) / 2)
		if mid == high {
			break
		}
		if measure(text[:mid]) <= width {
			low = mid
		} else {
			high = mid
		}
	}
	if low == 0 {
		_, low = utf8.DecodeRuneInString(text)
		return low
	}
	// Prefer a word boundary and leave whitespace intact for copying.
	if at := strings.LastIndexFunc(text[:low], unicode.IsSpace); at >= 0 {
		_, n := utf8.DecodeRuneInString(text[at:])
		return at + n
	}
	return low
}

func (a *workspace) noteReaderFocus() *noteReader {
	if a.noteOwner == nil || a.notes == nil {
		return nil
	}
	f := a.notes.sessionDetail
	if f == nil || len(f.reader.breaks) == 0 || !f.body.ContainsFocus() ||
		a.notes.sessionEditing != nil && a.notes.sessionEditing.input == f.body {
		return nil
	}
	return &f.reader
}

func (r *noteReader) copySelection(s string) string {
	node := r.selection
	if node.Value != r.display || !node.Focused || node.SelectionStart >= node.SelectionEnd {
		return s
	}
	start := node.SelectionStart
	lo := sort.SearchInts(r.breaks, start)
	hi := sort.SearchInts(r.breaks, node.SelectionEnd)
	if lo == hi {
		return s
	}
	var out strings.Builder
	out.Grow(max(0, len(s)-(hi-lo)))
	j := 0
	for i, ch := range s {
		if lo < hi && start == r.breaks[lo] && ch == '\n' {
			out.WriteString(s[j:i])
			j = i + 1
			lo++
		}
		start++
	}
	out.WriteString(s[j:])
	return out.String()
}
