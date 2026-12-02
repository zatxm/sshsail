package term

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type Link struct {
	Start, End BufferPosition
	Target     string
}

func (t *Terminal) Links(dst []Link, limit int) ([]Link, bool) {
	dst = dst[:0]
	if limit <= 0 {
		return dst, false
	}
	for link := range t.links(0, t.bufferLineCount()) {
		if len(dst) >= limit {
			return dst, true
		}
		dst = append(dst, link)
	}
	return dst, false
}
func (t *Terminal) LinksAt(at BufferPosition) (Link, bool) {
	if at.Line < 0 || at.Line >= t.bufferLineCount() {
		return Link{}, false
	}
	for link := range t.links(t.linkGroupStart(at.Line), t.linkGroupEnd(at.Line)) {
		if beforePosition(at, link.Start) {
			return Link{}, false
		}
		if beforePosition(at, link.End) {
			return link, true
		}
	}
	return Link{}, false
}
func (t *Terminal) links(first, last int) func(func(Link) bool) {
	return func(yield func(Link) bool) {
		var raw urlCandidate
		var explicit Link
		var linkID uint32
		flush := func() bool {
			if linkID != 0 {
				linkID = 0
				if explicit.Target != "" {
					return yield(explicit)
				}
			}
			return true
		}
		for cell, boundary := range t.textCells(first, last) {
			if boundary {
				if !flush() || !raw.finish(yield) {
					return
				}
				raw.previous = 0
				continue
			}
			if cell.link != linkID {
				if !flush() {
					return
				}
				if cell.link != 0 {
					if !raw.finish(yield) {
						return
					}
					linkID = cell.link
					explicit = Link{Start: cell.at, Target: t.hyperlinkTarget(linkID)}
				}
				raw.previous = 0
			}
			if linkID != 0 {
				explicit.End = cell.after
				continue
			}
			if !raw.receive(cell.glyph, cell, yield) {
				return
			}
			for _, mark := range cell.marks {
				if !raw.receive(mark.R, cell, yield) {
					return
				}
			}
		}
		if flush() {
			raw.finish(yield)
		}
	}
}

type urlCandidate struct {
	previous              rune
	start, end            BufferPosition
	scheme                [8]byte
	schemePos, schemeSize int
	head                  int
	content               []byte
	good                  int
	overlong              bool
	brackets              [3]int
}

func (u *urlCandidate) receive(r rune, cell textCell, yield func(Link) bool) bool {
	previous := u.previous
	u.previous = r
	if u.head > 0 {
		if urlDelimiter(r) || u.unmatchedCloser(r) {
			return u.finish(yield)
		}
		if !u.overlong {
			const maxURLBytes = 8 << 10
			if len(u.content)+utf8.RuneLen(r) > maxURLBytes {
				u.overlong = true
				return true
			}
			u.content = utf8.AppendRune(u.content, r)
			if !strings.ContainsRune(".,;:!?#&", r) {
				u.good, u.end = len(u.content), cell.after
			}
		}
		return true
	}
	lower := r
	if r >= 'A' && r <= 'Z' {
		lower = r + ('a' - 'A')
	}
	if u.schemePos == 4 && lower == 's' {
		u.schemeSize = 8
	}
	protocol := "http://"
	if u.schemeSize == 8 {
		protocol = "https://"
	}
	if u.schemePos > 0 && lower == rune(protocol[u.schemePos]) {
		u.scheme[u.schemePos] = byte(r)
		u.schemePos++
		if u.schemePos == len(protocol) {
			u.head = len(protocol)
			u.content = append(u.content[:0], u.scheme[:u.head]...)
		}
		return true
	}
	u.schemePos, u.schemeSize = 0, 0
	if lower == 'h' && urlBoundary(previous) {
		u.start = cell.at
		u.scheme[0] = byte(r)
		u.schemePos = 1
	}
	return true
}
func (u *urlCandidate) unmatchedCloser(r rune) bool {
	const open = "([{"
	const close = ")]}"
	if i := strings.IndexRune(open, r); i >= 0 {
		u.brackets[i]++
		return false
	}
	if i := strings.IndexRune(close, r); i >= 0 {
		if u.brackets[i] == 0 {
			return true
		}
		u.brackets[i]--
	}
	return false
}
func (u *urlCandidate) finish(yield func(Link) bool) bool {
	again := true
	if !u.overlong && u.head > 0 && u.good > u.head {
		uri := string(u.content[:u.good])
		if urlHasHost(uri[u.head:]) {
			again = yield(Link{Start: u.start, End: u.end, Target: uri})
		}
	}
	u.schemePos, u.schemeSize, u.head, u.good = 0, 0, 0, 0
	u.content = u.content[:0]
	u.overlong = false
	u.brackets = [3]int{}
	return again
}
func urlBoundary(r rune) bool {
	return r > 127 || !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || strings.ContainsRune("_.+-", r))
}
func urlDelimiter(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune("<>\"'\x60\\，。；：！？、（）［］｛｝【】《》〈〉“”‘’", r)
}
func urlHasHost(authority string) bool {
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	if i := strings.LastIndexByte(authority, '@'); i >= 0 {
		authority = authority[i+1:]
	}
	if strings.HasPrefix(authority, "[") {
		return strings.IndexByte(authority, ']') > 1
	}
	if i := strings.LastIndexByte(authority, ':'); i >= 0 {
		authority = authority[:i]
	}
	return strings.IndexFunc(authority, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) >= 0
}
