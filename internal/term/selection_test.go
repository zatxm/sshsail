package term

import (
	"io"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSelectionAcrossWrapAndLineBreak(t *testing.T) {
	grid := New(5, 4, 15)
	// Several writes split the combining glyph and the wide glyph across
	// input boundaries, just as a PTY can.
	for _, part := range []string{"xy\xe8", "\x88\xb0u\xcc", "\x88QZ!", "\r\nOK"} {
		io.WriteString(grid, part)
	}
	start, end := Position{0, 3}, Position{2, 0} // Start inside the wide glyph.
	const want = "舰u\u0308QZ!\nO"
	if text := grid.SelectedText(start, end); text != want {
		t.Fatalf("forward selection %q, want %q", text, want)
	}
	if text := grid.SelectedText(end, start); text != want {
		t.Fatalf("reverse selection %q, want %q", text, want)
	}
	if text := grid.SelectedText(Position{-2, -7}, Position{2, 80}); text != "xy"+want+"K" {
		t.Fatalf("selection clamped at viewport edges: %q", text)
	}
}

func TestSelectionKeepsSpacesWhereTheLineWraps(t *testing.T) {
	grid := New(5, 3, 5)
	io.WriteString(grid, "dock no.7")
	if got := grid.SelectedText(Position{0, 0}, Position{1, 3}); got != "dock no.7" {
		t.Fatalf("copy lost the space at the wrap: %q", got)
	}
}

func TestSelectionRectangleUsesPhysicalRows(t *testing.T) {
	grid := New(4, 4, 14)
	io.WriteString(grid, "1234ABCD\r\n\r\n仕z\u0301")
	point := func(r, c int) Point { return grid.PointAt(Position{r, c}) }
	for _, tc := range []struct {
		a, b Point
		want string
	}{
		{point(0, 1), point(1, 2), "23\nBC"},
		{point(1, 2), point(0, 1), "23\nBC"},
		{point(1, 1), point(3, 3), "BCD\n\n仕z\u0301"},
		{point(2, 0), point(2, 3), ""},
	} {
		if text := grid.BlockRange(tc.a, tc.b); text != tc.want {
			t.Errorf("rectangle %v..%v = %q, want %q", tc.a, tc.b, text, tc.want)
		}
	}
}

func TestSelectionWordsFollowSeparatorsAndCellWidths(t *testing.T) {
	grid := New(38, 1, 0)
	io.WriteString(grid, "bin/tools_v2 轻舟::前")
	for _, tc := range []struct {
		at               int
		separators, want string
	}{
		{1, "", "bin"},
		{5, "", "tools_v2"},
		{5, ":", "bin/tools_v2"},
		{14, "", "轻舟"}, // The second column of the first glyph.
		{17, "", "::"},
		{17, ":", "::"},
		{20, ":", "前"},
	} {
		grid.SetWordSeparators(tc.separators)
		a, b := grid.WordBounds(Position{Column: tc.at})
		if text := grid.SelectedText(a, b); text != tc.want {
			t.Errorf("column %d with separators %q = %q, want %q", tc.at, tc.separators, text, tc.want)
		}
	}
}

func TestSelectionCoordinatesRemainValidWhileHistoryMoves(t *testing.T) {
	grid := New(12, 3, 2)
	io.WriteString(grid, "day0\r\nday1\r\nday2")
	top := grid.PointAt(Position{0, 1})
	bottom := grid.PointAt(Position{1, 3})
	for _, output := range []string{"", "\r\nday3\r\nday4", "\r\nday5\r\nday6"} {
		io.WriteString(grid, output)
		grid.Scroll(1)
		text, block := "ay0\nday1", "ay0\nay1"
		if output == "\r\nday5\r\nday6" {
			text, block = "ay2", "ay2"
		}
		if got := grid.SelectedRange(top, bottom); got != text {
			t.Errorf("stream %q selection = %q, want %q", output, got, text)
		}
		if got := grid.BlockRange(top, bottom); got != block {
			t.Errorf("stream %q rectangle = %q, want %q", output, got, block)
		}
		grid.ScrollToBottom()
	}
}

func TestSelectAllUsesCurrentBufferAndLeavesViewportInPlace(t *testing.T) {
	grid := New(6, 3, 2)
	if _, _, ok := grid.AllTextRange(); ok {
		t.Fatal("blank terminal reported a selection")
	}
	io.WriteString(grid, "log0\r\nlog1\r\nlonger-than\r\n航a\u0300\r\nready")
	grid.Scroll(1)
	verify := func(want string) {
		t.Helper()
		offset := grid.ViewOffset()
		a, b, ok := grid.AllTextRange()
		if !ok || grid.SelectedRange(a, b) != want || grid.ViewOffset() != offset {
			t.Fatalf("viewport %d selected %q, want %q", grid.ViewOffset(), grid.SelectedRange(a, b), want)
		}
	}
	verify("log1\nlonger-than\n航a\u0300\nready")
	io.WriteString(grid, "\x1b[?1049h\x1b[Hmenu")
	verify("menu")
	io.WriteString(grid, "\x1b[?1049l")
	verify("log1\nlonger-than\n航a\u0300\nready")
}

func FuzzSelectionIsSymmetric(f *testing.F) {
	f.Add("船が来た\r\nbackup", 2, 60)
	f.Add("build\x1b[35mrelease\x1b[0m\r\n\xffend", 0, 22)
	f.Fuzz(func(t *testing.T, output string, first, last int) {
		grid := New(18, 4, 5)
		io.WriteString(grid, output)
		a := grid.clampPosition(Position{(first >> 5) & 7, first & 31})
		b := grid.clampPosition(Position{(last >> 5) & 7, last & 31})
		if got := grid.SelectedText(a, b); !utf8.ValidString(got) || got != grid.SelectedText(b, a) {
			t.Fatal("linear selection produced invalid or order-dependent text")
		}
		p, q := grid.PointAt(a), grid.PointAt(b)
		if got := grid.BlockRange(p, q); !utf8.ValidString(got) || got != grid.BlockRange(q, p) {
			t.Fatal("rectangular selection produced invalid or order-dependent text")
		}
	})
}

func BenchmarkTerminalSelection(b *testing.B) {
	grid := New(100, 32, 80)
	io.WriteString(grid, strings.Repeat(strings.Repeat("docs/航运_2026 ", 5)+"\r\n", 30))
	b.Run("copy", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			grid.SelectedText(Position{0, 0}, Position{31, 94})
		}
	})
	b.Run("word", func(b *testing.B) {
		grid.SetWordSeparators("/")
		b.ReportAllocs()
		for b.Loop() {
			grid.WordBounds(Position{Column: 12})
		}
	})
}
