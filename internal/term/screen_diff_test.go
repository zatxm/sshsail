package term

import (
	"slices"
	"testing"
)

func TestScreenDiffPreservesScrollbackAndRendition(t *testing.T) {
	old := New(18, 4, 20)
	old.Write([]byte("first\r\nsecond\r\nthird\r\nfourth"))
	view := New(18, 4, 20)
	view.Write(ScreenDiff(nil, old))

	next := old.Clone()
	next.Write([]byte("\r\n\x1b[1;38:2::18:52:86m界Cafe\u0301\x1b[0m"))
	next.Write([]byte("\x1b[?25l\x1b[?1002;1006h\x1b[6 q"))
	view.Write(ScreenDiff(old, next))

	for y := 0; y < next.rows; y++ {
		actual, want := view.Row(y), next.Row(y)
		if !slices.Equal(actual.Cells, want.Cells) || !slices.Equal(actual.Marks, want.Marks) {
			t.Fatalf("screen differs at row %d", y)
		}
	}
	if !view.cursorSteady || view.cursor != CursorBar || view.modes != next.modes {
		t.Fatalf("incorrect display mode or cursor")
	}
	if view.histCount != 1 || view.histAt(0).cells[0].R != 'f' {
		t.Fatal("scrolled-off row did not reach scrollback")
	}

	cleared := next.Clone()
	cleared.Write([]byte("\x1b[?1003;1005h\x1b[4;2H\x1b[2X"))
	view.Write(ScreenDiff(next, cleared))
	if !slices.Equal(view.Row(3).Cells, cleared.Row(3).Cells) || view.modes != cleared.modes {
		t.Fatal("incremental update did not erase split wide character or switch mouse modes")
	}
	if len(ScreenDiff(cleared, cleared.Clone())) != 0 {
		t.Fatal("identical snapshots sent an update")
	}
}
