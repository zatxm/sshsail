package term

import "testing"

func TestBufferSearchAcrossWrapsAndHighlightBoundaries(t *testing.T) {
	screen := New(4, 5, 0)
	screen.Write([]byte("AB界cd\r\nAbcd\r\n\x1b[8msecret\x1b[0m"))
	matches, more := screen.Search(nil, "界C", 1)
	if more || len(matches) != 1 || matches[0].Start != (BufferPosition{Line: 0, Column: 2}) || matches[0].End != (BufferPosition{Line: 1, Column: 1}) {
		t.Fatal(matches, more)
	}
	if hit, _ := screen.Search(nil, "dab", 5); len(hit) != 0 {
		t.Fatal("search crossed a hard line break", hit)
	}
	if hit, _ := screen.Search(nil, "secret", 5); len(hit) != 0 {
		t.Fatal("search disclosed concealed text", hit)
	}
	hits, start, truncated := screen.SearchFrom(nil, "ab", 1, 2, true)
	if !truncated || start != 0 || len(hits) != 1 || hits[0].Start.Line != 2 {
		t.Fatal(hits, start, truncated)
	}
}
func TestLinksKeepWideCellsAndFindTheNextURL(t *testing.T) {
	screen := New(16, 4, 0)
	screen.Write([]byte("\x1b]8;;https://example.test/海\a海图\x1b]8;;\a (https://node.test/a(b)), next"))
	links, more := screen.Links(nil, 2)
	if more || len(links) != 2 || links[0].End.Column != 4 || links[1].Target != "https://node.test/a(b)" {
		t.Fatal(links, more)
	}
	if link, ok := screen.LinksAt(BufferPosition{0, 1}); !ok || link.Target != links[0].Target {
		t.Fatal(link, ok)
	}
	if link, ok := screen.LinksAt(links[1].End); ok {
		t.Fatal("link's exclusive endpoint selected", link)
	}
	if _, truncated := screen.Links(nil, 1); !truncated {
		t.Fatal("missed more links")
	}
}
