package term

import (
	"io"
	"slices"
	"strings"
	"testing"
)

func assertScreen(tb testing.TB, screen *Terminal, text string) {
	tb.Helper()
	if current := screen.Text(); current != text {
		tb.Fatalf("visible text %q, expected %q", current, text)
	}
}

func assertLocation(tb testing.TB, screen *Terminal, col, row int) {
	tb.Helper()
	c := screen.Cursor()
	if [2]int{c.X, c.Y} != [2]int{col, row} {
		tb.Fatalf("cursor is %+v, expected column %d and row %d", c, col, row)
	}
}

func TestTerminalDisplaySequences(t *testing.T) {
	scenarios := []struct {
		name   string
		input  string
		screen string
		x, y   int
	}{
		{"LF retains horizontal position", "tag\n!", "tag\n   !", 4, 1},
		{"right edge before hard newline", "marker\r\n>", "marker\n>", 1, 1},
		{"soft wraps after another glyph", "markerx", "marker\nx", 1, 1},
		{"replace last column with wrapping disabled", "\x1b[?7h\x1b[?7lmarker!+", "marke+", 5, 0},
		{"backspace clears deferred wrap", "marker\b!", "mark!r", 5, 0},
		{"relative moves stop at the edge", "\x1b[2;4H\x1b[36B\x1b[99C#", "\n\n\n     #", 5, 3},
		{"vertical next and previous line", "\x1b[4;5H\x1b[2F>\x1b[2E!", "\n>\n\n!", 1, 3},
		{"ordinary empty coordinate fields", "\x1b[;4Hz\x1b[3d!\x1b[2G?", "   z\n\n ?  !", 2, 2},
		{"insert and delete characters", "sailor\x1b[1;2H\x1b[2@--\x1b[2P", "s--l", 3, 0},
		{"erase characters without moving", "sailor\x1b[1;3H\x1b[2X", "sa  or", 2, 0},
		{"clear right through end of screen", "east\r\nwest\r\nnorth\x1b[2;3H\x1b[J", "east\nwe", 2, 1},
		{"clear left through start of screen", "east\r\nwest\r\nnorth\x1b[2;3H\x1b[1J", "\n   t\nnorth", 2, 1},
		{"clear line and repeat preceding glyph", "abc\x1b[2K\x1b[1G-\x1b[3b", "----", 4, 0},
		{"read line uses insert mode", "dock\x1b[2G\x1b[4h>!\x1b[4l", "d>!ock", 3, 0},
		{"ins and del inside scroll region", "one\r\ntwo\r\ntri\r\nfour\x1b[2;3r\x1b[2;1H\x1b[L\x1b[M", "one\ntwo\n\nfour", 0, 1},
		{"index at bottom margin", "top\r\nmid\r\nbot\r\nend\x1b[2;3r\x1b[3;1H\n!", "top\nbot\n!\nend", 1, 2},
		{"reverse index at top margin", "top\r\nmid\r\nbot\r\nend\x1b[2;3r\x1b[2;1H\x1bM!", "top\n!\nmid\nend", 1, 1},
		{"screen alignment test", "\x1b#8", strings.Repeat("EEEEEE\n", 3) + "EEEEEE", 0, 0},
		{"invalid UTF-8 replaced before ASCII resumes", "\xffx\x80z", "�x�z", 4, 0},
		{"cancel and substitute abandon incomplete CSI", "q\x1b[2;\x18W\x1b[3\x1aE", "qWE", 3, 0},
		{"newline in CSI remains a newline", "go\x1b[3\nCr", "go\n     r", 5, 1},
		{"C1 byte is not a string introducer", "\x9d1", "�1", 2, 0},
		{"DEC line drawing followed by ASCII", "\x1b(0mqj\x1b(B#", "└─┘#", 4, 0},
	}
	for _, tc := range scenarios {
		t.Run(tc.name, func(t *testing.T) {
			grid := New(6, 4, 7)
			io.WriteString(grid, tc.input)
			assertScreen(t, grid, tc.screen)
			assertLocation(t, grid, tc.x, tc.y)
		})
	}
}

func TestCursorSaveRestoresRendition(t *testing.T) {
	grid := New(9, 4, 0)
	io.WriteString(grid, "\x1b[2;5H\x1b[1;36m\x1b7\x1b[0m\x1b[Hstart\x1b8Q")
	assertLocation(t, grid, 5, 1)
	if v := grid.Row(1).Cells[4]; v.R != 'Q' || v.FG != Indexed(6) || v.Attr&Bold == 0 {
		t.Fatalf("restored cell %+v", v)
	}
	io.WriteString(grid, "\x1b[s\x1b[4;1H\x1b[u")
	assertLocation(t, grid, 5, 1)
}

func TestHorizontalTabStops(t *testing.T) {
	grid := New(23, 2, 0)
	io.WriteString(grid, "\t+")
	assertLocation(t, grid, 9, 0)
	io.WriteString(grid, "\x1b[3g\x1b[12G\x1bH\r\t*")
	assertLocation(t, grid, 12, 0)
	io.WriteString(grid, "\x1b[Z")
	assertLocation(t, grid, 11, 0)
	io.WriteString(grid, "\t")
	assertLocation(t, grid, 22, 0)
}

func TestTerminalRenditionAndEraseColor(t *testing.T) {
	grid := New(13, 2, 0)
	io.WriteString(grid, "\x1b[1;2;3;4;5;7;8;9;38;5;172;48:2::11:29:47mX")
	wantAttr := Bold | Dim | Italic | Underline | Blink | Inverse | Hidden | Strike
	if c := grid.Row(0).Cells[0]; c.FG != Indexed(172) || c.BG != RGB(11, 29, 47) || c.Attr != wantAttr {
		t.Fatalf("combined rendition %+v", c)
	}
	io.WriteString(grid, "\x1b[22;23;24;25;27;28;29;39mY\x1b[2K")
	for i, c := range grid.Row(0).Cells {
		if c.R != 0 || c.BG != RGB(11, 29, 47) {
			t.Fatalf("erase cell %d %+v", i, c)
		}
	}
	io.WriteString(grid, "\x1b[95;104mZ\x1b[49;39mW")
	row := grid.Row(0).Cells
	if row[2].FG != Indexed(13) || row[2].BG != Indexed(12) || row[3].FG != 0 || row[3].BG != 0 {
		t.Fatal("bright colors or default-color restoration failed")
	}
}

func TestSplitUTF8AndWideCharacterEdits(t *testing.T) {
	grid := New(9, 3, 0)
	for _, b := range []byte("帆a\u0308\u0301🚢?") {
		grid.Write([]byte{b})
	}
	assertScreen(t, grid, "帆a\u0308\u0301🚢?")
	row := grid.Row(0)
	if row.Cells[0].Attr&WideHead == 0 || row.Cells[1].Attr&WideTail == 0 || row.Cells[3].Attr&WideHead == 0 {
		t.Fatalf("wide glyph slots %+v", row.Cells[:5])
	}
	if !slices.Equal(row.Marks, []Mark{{2, '\u0308'}, {2, '\u0301'}}) {
		t.Fatalf("combining marks %+v", row.Marks)
	}
	io.WriteString(grid, "\x1b[1;2H!\x1b[1;5HX")
	assertScreen(t, grid, " !a\u0308\u0301 X?")
	io.WriteString(grid, "\x1b[1;3Hq")
	if len(grid.Row(0).Marks) != 0 {
		t.Fatal("overwritten base kept its combining marks")
	}
	single := New(1, 3, 0)
	io.WriteString(single, "🚢.帆")
	checkInvariants(t, single)
}

func TestScrollbackAndViewportKeepLogicalHistory(t *testing.T) {
	grid := New(12, 3, 4)
	io.WriteString(grid, "older\r\n\x1b[32mcolored\x1b[m\r\nslide")
	before := grid.Row(1).ID
	io.WriteString(grid, "\r\narrive")
	if grid.Row(0).ID != before || grid.Scrollback() != 1 {
		t.Fatal("scrolling changed the identity of a retained line")
	}
	grid.Scroll(1)
	first := grid.Row(0).ID
	io.WriteString(grid, "\r\nanother")
	if grid.Row(0).ID != first || grid.Cursor().Visible || grid.Row(1).Cells[0].FG != Indexed(2) {
		t.Fatal("scrollback viewport moved with incoming output")
	}
	grid.ScrollToBottom()
	io.WriteString(grid, "\r\nend-0\r\nend-1\r\nend-2")
	grid.SetScrollbackLimit(2)
	if grid.Scrollback() != 2 || grid.ScrollbackLimit() != 2 {
		t.Fatal("resized history did not keep the newest two lines")
	}
	if got := string(grid.AppendRetainedText(nil)); !strings.HasSuffix(got, "arrive\nanother\nend-0\nend-1\nend-2") || strings.Contains(got, "older") {
		t.Fatalf("retained data %q", got)
	}
	grid.SetScrollbackLimit(0)
	if grid.Scrollback() != 0 || grid.ViewOffset() != 0 {
		t.Fatal("zero-sized history retained a viewport")
	}
}

func TestClearCommandsPreserveTheRightBuffer(t *testing.T) {
	grid := New(12, 4, 8)
	io.WriteString(grid, "compile\r\nqueued")
	io.WriteString(grid, "\x1b[H\x1b[2J")
	assertScreen(t, grid, "")
	if n := grid.Scrollback(); n != 2 {
		t.Fatalf("ED2 recorded %d rows, expected only content", n)
	}
	io.WriteString(grid, "\x1b[2;1Hready>")
	if !grid.ClearScreen() || grid.Scrollback() != 0 {
		t.Fatal("clear did not drop history")
	}
	assertScreen(t, grid, "ready>")
	assertLocation(t, grid, 6, 0)
	io.WriteString(grid, "\x1b[?1049h\x1b[Hpager")
	if grid.ClearScreen() {
		t.Fatal("clear modified an application-owned screen")
	}
	io.WriteString(grid, "\x1b[2J\x1b[?1049l")
	assertScreen(t, grid, "ready>")
	assertLocation(t, grid, 6, 0)
}

func TestRetainedTranscriptHidesConcealedText(t *testing.T) {
	grid := New(5, 2, 12)
	io.WriteString(grid, "trace-07\r\n\x1b[8mpin\x1b[28m!\r\nend")
	got := string(grid.AppendRetainedText([]byte("log:\n")))
	if !strings.HasPrefix(got, "log:\ntrace-07\n") || strings.Contains(got, "pin") || !strings.HasSuffix(got, "!\nend") {
		t.Fatalf("retained transcript %q", got)
	}
}

func TestTerminalQueriesAtRuntime(t *testing.T) {
	grid := New(38, 9, 0)
	grid.SetDefaultColors([3]uint8{23, 55, 90}, [3]uint8{10, 20, 30})
	var reply string
	grid.SetReply(func(p []byte) { reply += string(p) })
	queries := []struct{ command, response string }{
		{"\x1b[5n", "\x1b[0n"},
		{"\x1b[2;8H\x1b[?6n", "\x1b[?2;8R"},
		{"\x1b[3;7r\x1b[?6h\x1b[3;4H\x1b[6n", "\x1b[3;4R"},
		{"\x1b[0c\x1b[>c\x1bZ", "\x1b[?62;22c\x1b[>1;10;0c\x1b[?62;22c"},
		{"\x1b[?1004h\x1b[?1004$p\x1b[?1004l\x1b[?1004$p\x1b[?8800$p", "\x1b[?1004;1$y\x1b[?1004;2$y\x1b[?8800;0$y"},
		{"\x1b]10;?\a\x1b]11;?\x1b\\", "\x1b]10;rgb:1717/3737/5a5a\x1b\\\x1b]11;rgb:0a0a/1414/1e1e\x1b\\"},
		{"\x1b[>q", "\x1bP>|SshSail\x1b\\"},
		{"\x1b[16t\x1b[14t\x1b[18t", "\x1b[8;9;38t"},
	}
	for _, tc := range queries {
		reply = ""
		io.WriteString(grid, tc.command)
		if reply != tc.response {
			t.Fatalf("reply to %q = %q, expected %q", tc.command, reply, tc.response)
		}
	}
	grid.Resize(41, 10)
	grid.SetCellPixels(9, 18)
	reply = ""
	io.WriteString(grid, "\x1b[16t\x1b[14t\x1b[15t\x1b[19t")
	if reply != "\x1b[6;18;9t\x1b[4;180;369t\x1b[5;180;369t\x1b[9;10;41t" {
		t.Fatalf("resize reply %q", reply)
	}
}

func TestTerminalModeResetAndCursorPresentation(t *testing.T) {
	grid := New(20, 3, 0)
	base := grid.Modes()
	io.WriteString(grid, "\x1b[?1;2004;1004;1007h\x1b[?25l\x1b=\x1b[4h")
	m := grid.Modes()
	if !m.AppCursorKeys || !m.BracketedPaste || !m.FocusReporting || !m.AlternateScroll ||
		m.CursorVisible || !m.AppKeypad || !m.Insert {
		t.Fatalf("enabled modes %+v", m)
	}
	io.WriteString(grid, "\x1b[?1;2004;1004;1007l\x1b[?25h\x1b>\x1b[4l")
	if grid.Modes().AlternateScroll {
		t.Fatal("disabled alternate wheel mode is still active")
	}
	io.WriteString(grid, "\x1b[?1007h")
	if grid.Modes() != base {
		t.Fatal("mode reset did not restore startup state")
	}
	io.WriteString(grid, "\x1b[4 q")
	if c := grid.Cursor(); c.Style != CursorUnderline || !c.Steady {
		t.Fatalf("steady underline %+v", c)
	}
	io.WriteString(grid, "\x1b[5 q\x1b[20hx\ny")
	if c := grid.Cursor(); c.Style != CursorBar || c.Steady || c.X != 1 || c.Y != 1 {
		t.Fatalf("blinking bar with newline mode %+v", c)
	}
	io.WriteString(grid, "\x1b[?25l\x1b[4h\x1b[!p")
	if m := grid.Modes(); !m.CursorVisible || m.Insert {
		t.Fatalf("DECSTR result %+v", m)
	}
	io.WriteString(grid, "\x1b[31m\x1b[?1h\x1bc!")
	assertScreen(t, grid, "!")
	if grid.Modes().AppCursorKeys || grid.Row(0).Cells[0].FG != 0 {
		t.Fatal("RIS did not reset terminal state")
	}
}

func TestSynchronizedOutputThroughTerminalReset(t *testing.T) {
	grid := New(22, 2, 0)
	type transition struct {
		hold bool
		text string
	}
	var seen []transition
	grid.SetSyncHold(func(hold bool) { seen = append(seen, transition{hold, grid.Text()}) })
	io.WriteString(grid, "run\x1b[?2026hning\x1b[?2026l\r\n")
	io.WriteString(grid, "\x1b[?2026hworking\x1bc")
	if grid.Modes().Sync || len(seen) != 4 || seen[0] != (transition{true, "run"}) ||
		seen[1] != (transition{false, "running"}) || !seen[2].hold || seen[3].hold {
		t.Fatalf("synchronized update callbacks %+v", seen)
	}
	assertScreen(t, grid, "")
}

func TestOperatingSystemStringsDoNotLeakIntoDisplay(t *testing.T) {
	grid := New(26, 2, 0)
	io.WriteString(grid, "ok\x1b]0;状态🙂\x1b\\\x1b_omit\x1b\\\x1b^drop\x1b\\")
	if grid.Title() != "状态🙂" {
		t.Fatalf("title %q", grid.Title())
	}
	io.WriteString(grid, "\x1b]2;"+strings.Repeat("字", maxOSC+5)+"\x1b\\!")
	if grid.Title() != "状态🙂" {
		t.Fatal("oversized OSC replaced useful title")
	}
	assertScreen(t, grid, "ok!")
}

func TestGridResizeKeepsCursorReachable(t *testing.T) {
	grid := New(17, 5, 20)
	io.WriteString(grid, "A\r\nB\r\nC\r\nD\r\ncmd>")
	grid.Resize(17, 2)
	assertScreen(t, grid, "D\ncmd>")
	assertLocation(t, grid, 4, 1)
	if grid.Scrollback() != 3 {
		t.Fatal("height reduction lost the top of the screen")
	}
	io.WriteString(grid, "\x1b[?1049h\x1b[Hprogress area")
	grid.Resize(9, 2)
	assertScreen(t, grid, "progress")
	grid.Resize(14, 4)
	io.WriteString(grid, "\x1b[?1049l")
	checkInvariants(t, grid)
	for _, dims := range [][2]int{{0, -1}, {2, 0}, {7, 12}, {18, 4}} {
		grid.Resize(dims[0], dims[1])
		checkInvariants(t, grid)
	}
}

func TestGridReuseAndStyledBurst(t *testing.T) {
	grid := New(132, 34, 80)
	grid.Resize(116, 34)
	grid.Resize(124, 34)
	if allocs := testing.AllocsPerRun(32, func() {
		grid.Resize(116, 34)
		grid.Resize(124, 34)
	}); allocs != 0 {
		t.Fatalf("warm blank-grid resize allocated %.1f times", allocs)
	}
	line := strings.Repeat("Aa9-! ", 20)
	io.WriteString(grid, "\x1b[38;2;9;8;7m"+line)
	for i, c := range grid.Row(0).Cells[:len(line)] {
		if c.R != rune(line[i]) || c.FG != RGB(9, 8, 7) {
			t.Fatalf("styled text at column %d is %+v", i, c)
		}
	}
}

func TestLogicalLinesUseWrittenCellsAcrossWraps(t *testing.T) {
	grid := New(6, 4, 10)
	io.WriteString(grid, "ab cd 船锚e\u0301   ")
	got, id, ok := grid.LogicalLineText(1, 30)
	if !ok || id != grid.Row(0).ID || got != "ab cd 船锚e\u0301 " {
		t.Fatalf("wrapped line = %q, id %d, found %t", got, id, ok)
	}
	if text, _, ok := grid.LogicalLineText(1, 10); ok || text != "" {
		t.Fatal("logical line exceeded the supplied byte budget")
	}
	io.WriteString(grid, "\r\n<(路)>")
	if word := grid.TokenAt(Position{Row: 3, Column: 3}); word != "路" {
		t.Fatalf("token inside a wide glyph = %q", word)
	}
}
