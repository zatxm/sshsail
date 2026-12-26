package term

import (
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestAlternateScreenFirstUse(t *testing.T) {
	grid := New(8, 2, 20)
	io.WriteString(grid, "shell")
	grid.Resize(12, 4)
	if grid.alt.lines != nil || grid.Clone().alt.lines != nil {
		t.Fatal("unused alternate screen allocated")
	}
	io.WriteString(grid, "\x1b[41m\x1b[?47h")
	checkInvariants(t, grid)
	if grid.Row(0).Cells[0].BG != 0 {
		t.Fatal("unused screen inherited the current background")
	}
	io.WriteString(grid, "\x1b[Hvim\x1b[?47l")
	assertScreen(t, grid, "shell")
	io.WriteString(grid, "\x1b[?47h")
	assertScreen(t, grid, "vim")

	grid.Reset()
	io.WriteString(grid, "\x1b[41m")
	grid.Resize(12, 5)
	io.WriteString(grid, "\x1b[?47h")
	if grid.Row(0).Cells[0].BG != 0 || grid.Row(4).Cells[0].BG != Indexed(1) {
		t.Fatal("only the added row should inherit the background")
	}
	grid.Reset()
	io.WriteString(grid, "\x1b[42m\x1b[?1049h")
	if grid.Row(0).Cells[0].BG != Indexed(2) {
		t.Fatal("clearing the alternate screen lost the current background")
	}
}

func TestClearScrollbackReleasesReflow(t *testing.T) {
	grid := New(80, 4, 20)
	io.WriteString(grid, strings.Repeat("x", 800))
	grid.Resize(10, 4)
	if cap(grid.reflow.rows) == 0 || cap(grid.reflow.cells) == 0 {
		t.Fatal("expected reflow buffers")
	}
	before := grid.Text()
	grid.ClearScrollback()
	assertScreen(t, grid, before)
	if cap(grid.reflow.rows) != 0 || cap(grid.reflow.cells) != 0 {
		t.Fatal("cleared scrollback kept reflow buffers")
	}
}

func TestReflowReconstructsLogicalLines(t *testing.T) {
	grid := New(18, 4, 80)
	io.WriteString(grid, "ship-logs: west dock\r\nstatus green\r\nsh$ ")
	first := grid.Row(0).ID
	for _, width := range []int{8, 3, 9, 5, 26} {
		grid.Resize(width, 4)
		checkInvariants(t, grid)
		if got := string(grid.AppendRetainedText(nil)); got != "ship-logs: west dock\nstatus green\nsh$" {
			t.Fatalf("width %d retained %q", width, got)
		}
	}
	assertLocation(t, grid, 4, 2)
	if grid.Scrollback() != 0 || grid.Row(0).ID != first || grid.histBytes != grid.historyBytes() {
		t.Fatal("reflow lost the first line identity or left stale history")
	}

	bottom := New(9, 3, 30)
	io.WriteString(bottom, "older\r\nnewer\r\nweather=bright-now\r\n> ")
	bottom.Resize(22, 3)
	assertScreen(t, bottom, "newer\nweather=bright-now\n>")
	assertLocation(t, bottom, 2, 2)

	short := New(14, 5, 25)
	io.WriteString(short, "obsolete\r\n\x1b[2J\x1b[Hready> import config\r\n$ ")
	short.Resize(24, 5)
	assertScreen(t, short, "ready> import config\n$")
	assertLocation(t, short, 2, 1)
}

func TestReflowCursorAndSoftWrapsUsePhysicalRows(t *testing.T) {
	grid := New(19, 4, 20)
	io.WriteString(grid, "log: transfer ready\r\x1b[9C")
	grid.Resize(6, 4)
	if !grid.Row(0).Wrapped || !grid.Row(1).Wrapped || !grid.Row(2).Wrapped || grid.Row(3).Wrapped {
		t.Fatal("soft wrap boundaries do not match the physical rows")
	}
	assertLocation(t, grid, 3, 1)
	if cell := grid.Row(1).Cells[3].R; cell != 's' {
		t.Fatalf("cursor moved to %q", cell)
	}
	grid.Resize(24, 4)
	assertLocation(t, grid, 9, 0)
}

func TestReflowKeepsWideCellsMarksColorsAndLinks(t *testing.T) {
	grid := New(20, 4, 30)
	grid.SetClock(func() int64 { return 509 })
	const link = "https://terminal.example/guide"
	io.WriteString(grid, "id=\x1b[36;45m航u\u0308\x1b]8;;"+link+"\x07go\x1b]8;;\x07")
	cells := slices.Clone(grid.Row(0).Cells)
	grid.Resize(4, 4)
	checkInvariants(t, grid)
	row := grid.Row(1)
	if row.Cells[0].R != '航' || row.Cells[0].Attr&WideHead == 0 || row.Cells[1].Attr&WideTail == 0 ||
		!slices.Equal(row.Marks, []Mark{{Col: 2, R: '\u0308'}}) {
		t.Fatalf("wide cell or mark lost during wrap: %v %v", row.Cells, row.Marks)
	}
	if linked, ok := grid.LinksAt(BufferPosition{Line: 1, Column: 3}); !ok || linked.Target != link {
		t.Fatalf("link after narrowing: %+v, %t", linked, ok)
	}
	grid.Resize(20, 4)
	row = grid.Row(0)
	if !slices.Equal(row.Cells, cells) || row.Written != 509 || !slices.Equal(row.Marks, []Mark{{Col: 5, R: '\u0308'}}) {
		t.Fatal("wide screen lost the original styling, mark or timestamp")
	}
	if linked, ok := grid.LinksAt(BufferPosition{Line: 0, Column: 7}); !ok || linked.Target != link {
		t.Fatalf("link after widening: %+v, %t", linked, ok)
	}
	grid.Resize(1, 4)
	checkInvariants(t, grid)
	grid.Resize(4, 4)
	checkInvariants(t, grid)
}

func TestReflowUsesEditsFromWrappedRows(t *testing.T) {
	for _, tc := range []struct{ edit, want string }{
		{"JK", "frontJKXYZ"},
		{"\x1b[K", "front"},
		{"\x1b[2P", "frontXYZ"},
		{"\x1b[2@", "front  vwX"},
	} {
		grid := New(16, 4, 20)
		io.WriteString(grid, "frontvwXYZ")
		grid.Resize(5, 4)
		io.WriteString(grid, "\x1b[2;1H"+tc.edit)
		grid.Resize(16, 4)
		if got := grid.RowText(0); got != tc.want {
			t.Errorf("edit %q produced %q, want %q", tc.edit, got, tc.want)
		}
	}
}

func TestHistoryAndAlternateScreenDuringReflow(t *testing.T) {
	t.Run("history joins and splits", func(t *testing.T) {
		grid := New(6, 2, 12)
		io.WriteString(grid, "backup event\r\nOK\r\n$ ")
		grid.Resize(15, 2)
		if grid.Scrollback() != 1 {
			t.Fatalf("wide scrollback = %d", grid.Scrollback())
		}
		grid.Resize(5, 2)
		if got := string(grid.AppendRetainedText(nil)); got != "backup event\nOK\n$" {
			t.Fatalf("narrow retained text = %q", got)
		}
		if grid.Scrollback() != 3 || grid.LineNumber(0) != 4 || grid.histBytes != grid.historyBytes() {
			t.Fatal("scrollback position or accounting was not restored")
		}
	})
	t.Run("cleared rows stay in history", func(t *testing.T) {
		grid := New(16, 3, 20)
		io.WriteString(grid, "job 1\r\njob 2\r\njob 3\x1b[H\x1b[2Jready> ")
		grid.Resize(16, 7)
		assertScreen(t, grid, "ready>")
		assertLocation(t, grid, 7, 0)
		if !grid.Scroll(3) || grid.RowText(0) != "job 1" || grid.RowText(2) != "job 3" {
			t.Fatal("the cleared screen is no longer accessible in scrollback")
		}
	})
	t.Run("main grid reflows behind the pager", func(t *testing.T) {
		grid := New(12, 4, 20)
		io.WriteString(grid, "result: all set\r\nsh$ \x1b[?1049h\x1b[Hpager line")
		grid.Resize(6, 4)
		assertScreen(t, grid, "pager")
		grid.Resize(12, 4)
		assertScreen(t, grid, "pager")
		grid.Resize(6, 4)
		io.WriteString(grid, "\x1b[?1049l")
		assertScreen(t, grid, "result\n: all\nset\nsh$")
		assertLocation(t, grid, 4, 3)
	})
	t.Run("history limit applies after narrowing", func(t *testing.T) {
		grid := New(24, 3, 4)
		for n := range 18 {
			io.WriteString(grid, fmt.Sprintf("frame %02d complete\r\n", n))
		}
		grid.Resize(6, 3)
		checkInvariants(t, grid)
		if grid.Scrollback() != 4 {
			t.Fatalf("narrow scrollback = %d", grid.Scrollback())
		}
	})
}

func TestResizeKeepsSavedCursorReachable(t *testing.T) {
	for _, tc := range []struct{ save, restore string }{
		{"\x1b7", "\x1b8"},
		{"\x1b[?1049h", "\x1b[?1049l"},
	} {
		grid := New(9, 31, 60)
		io.WriteString(grid, "transcript open\x1b[27;9H"+tc.save)
		grid.Resize(9, 3)
		grid.Resize(17, 4)
		io.WriteString(grid, tc.restore+"*")
		checkInvariants(t, grid)
		cursor := grid.Cursor()
		if cursor.X < 0 || cursor.X >= grid.cols || cursor.Y < 0 || cursor.Y >= grid.rows {
			t.Fatalf("save %q restored outside the grid at %d,%d", tc.save, cursor.X, cursor.Y)
		}
	}
}

func TestReflowRetainedTextAcrossRandomDimensions(t *testing.T) {
	rng := rand.New(rand.NewPCG(1039, 7))
	fragments := []string{"cargo ", "货物", "a\u0300", "\x1b[33mwarning\x1b[0m", "\r\n", "record#98172 "}
	for n := range 160 {
		var input strings.Builder
		for range 36 {
			input.WriteString(fragments[rng.IntN(len(fragments))])
		}
		reference := New(800, 4, 800)
		io.WriteString(reference, input.String())
		want := string(reference.AppendRetainedText(nil))
		resized := New(15, 4, 800)
		io.WriteString(resized, input.String())
		for range 7 {
			resized.Resize(2+rng.IntN(25), 1+rng.IntN(9))
			checkInvariants(t, resized)
		}
		resized.Resize(800, 4)
		checkInvariants(t, resized)
		if got := string(resized.AppendRetainedText(nil)); got != want {
			t.Fatalf("case %d retained %q, want %q", n, got, want)
		}
	}
}
