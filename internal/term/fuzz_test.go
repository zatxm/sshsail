package term

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func checkInvariants(tb testing.TB, term *Terminal) {
	tb.Helper()
	cols, rows := term.Size()
	if cols != clampInt(cols, 1, maxCols) || rows != clampInt(rows, 1, maxRows) {
		tb.Fatalf("grid escaped its size bounds: %d by %d", cols, rows)
	}
	if term.cx != clampInt(term.cx, 0, cols-1) || term.cy != clampInt(term.cy, 0, rows-1) {
		tb.Fatalf("cursor escaped its grid: %d,%d in %dx%d", term.cx, term.cy, cols, rows)
	}
	marginHeight := term.bot - term.top + 1
	if marginHeight < min(2, rows) || term.top < 0 || term.bot >= rows {
		tb.Fatalf("scroll region %d..%d in %d rows", term.top, term.bot, rows)
	}
	for _, grid := range []*screen{&term.main, &term.alt} {
		buffer := grid.lines
		if grid == &term.alt && buffer == nil && !term.onAlt {
			continue
		}
		if len(buffer) != rows {
			tb.Fatalf("screen has %d rows of %d", len(buffer), rows)
		}
		for y, line := range buffer {
			if line == nil || len(line.cells) != cols {
				tb.Fatalf("invalid screen row %d", y)
			}
			checkRow(tb, line)
		}
	}
	if len(term.tabs) != cols {
		tb.Fatal("tab stops and grid width disagree")
	}
	size := term.Scrollback()
	if size < 0 || size > min(term.ScrollbackLimit(), len(term.hist)) ||
		term.ViewOffset() != clampInt(term.ViewOffset(), 0, size) ||
		uint64(size) > term.scrolled || size != 0 && term.histHead >= len(term.hist) {
		tb.Fatalf("invalid history geometry, %d stored and viewport %d", size, term.ViewOffset())
	}
	if term.histBudget > 0 && term.histBytes > term.histBudget || len(term.Title()) > maxTitle*4 {
		tb.Fatal("terminal storage exceeded its limit")
	}
	for i := range size {
		checkRow(tb, term.histAt(i))
	}
	for y := range rows {
		if len(term.Row(y).Cells) > cols {
			tb.Fatalf("viewport row %d exceeds column count", y)
		}
	}
}

func checkRow(t testing.TB, row *line) {
	t.Helper()
	width := len(row.cells)
	if row.used < 0 || row.used > width || len(row.marks) > maxMarks ||
		row.hyperlinks != nil && len(*row.hyperlinks) != width {
		t.Fatalf("inconsistent row metadata for width %d", width)
	}
	markIndex := 0
	expectTail := false
	for x, cell := range row.cells {
		if x >= row.used && (cell != (Cell{}) || row.hyperlinkAt(x) != 0) {
			t.Fatalf("row has content beyond column %d", row.used)
		}
		isTail := cell.Attr&WideTail != 0
		if isTail != expectTail {
			t.Fatalf("unpaired wide glyph at column %d", x)
		}
		expectTail = cell.Attr&WideHead != 0
		whileHere := 0
		for markIndex < len(row.marks) && int(row.marks[markIndex].Col) == x {
			whileHere++
			markIndex++
		}
		if whileHere > 0 && cell.R == 0 {
			t.Fatalf("mark attached to empty cell %d", x)
		}
	}
	if expectTail || markIndex < len(row.marks) {
		t.Fatal("dangling wide glyph or unsorted combining marks")
	}
}

var terminalSamples = []string{
	"\x1b[?2004h\x1b[32mdev\x1b[m@server:~$ make\r\n",
	"\x1b[38;5;100mindexed\x1b[48:2::1:3:8m background\x1b[m\r\n",
	"界🙂幅 and a\u0300E\u0308\r\n",
	"\x1b[?1049h\x1b[2;5r\x1b[5;3Himage\r\nrow\x1b[r\x1b[?1049l",
	"\x1b]0;構建🙂\x1b\\\x1b[6n\x1b[>c",
	"\x1b]8;id=help;https://example.test/help/終端\x1b\\manual\x1b]8;;\a",
	"\x1b]52;c;dGVzdA==\a\x1b]0;ab\x18\x1bPdiscard\x1a\x1b]2;restored\a",
	"\x1b(0lqqk\x1b(B\r\n\x1b[3@new\x1b[2P\x1b[5X\t!",
	"\x1b[3;7r\x1b[7;1H\n\n\x1b[2S\x1b[1T\x1b[r",
}

func sameTerminalOutput(t *testing.T, want, got *Terminal) {
	t.Helper()
	if want.Modes() != got.Modes() || want.Cursor() != got.Cursor() || want.Title() != got.Title() ||
		want.Scrollback() != got.Scrollback() || want.ViewOffset() != got.ViewOffset() {
		t.Fatal("write boundaries changed terminal metadata")
	}
	for i := range want.bufferLineCount() {
		a, b := want.bufferLine(i), got.bufferLine(i)
		if a.wrapped != b.wrapped || !slices.Equal(a.cells, b.cells) || !slices.Equal(a.marks, b.marks) {
			t.Fatalf("write boundaries changed retained row %d", i)
		}
		for x := range a.cells {
			if a.hyperlinkAt(x) != b.hyperlinkAt(x) {
				t.Fatalf("write boundaries changed link at %d,%d", x, i)
			}
		}
	}
}

func TestWriteBoundariesPreserveScreen(t *testing.T) {
	data := []byte(strings.Join(terminalSamples, "") + "\x1b]0;" + strings.Repeat("文", maxOSC) + "\a")
	whole := New(38, 10, 40)
	whole.Write(data)
	rng := rand.New(rand.NewPCG(821, 32))
	for repeat := 0; repeat < 100; repeat++ {
		chunked := New(38, 10, 40)
		for start := 0; start < len(data); {
			chunk := repeat%8 + 1
			if repeat > 7 {
				chunk = 1 + rng.IntN(32)
			}
			stop := min(len(data), start+chunk)
			chunked.Write(data[start:stop])
			start = stop
		}
		checkInvariants(t, chunked)
		sameTerminalOutput(t, whole, chunked)
	}
}

func TestUnboundedParametersDoNotChangeGridSize(t *testing.T) {
	term := New(23, 8, 17)
	term.Write([]byte("a" + strings.Repeat("\x1b[999999999999", 2) + "H"))
	for _, operation := range "AMPSX@" {
		term.Write([]byte("\x1b[9999999999999999" + string(operation)))
	}
	term.Write([]byte("\x1b[" + strings.Repeat("1;", 500) + "m"))
	checkInvariants(t, term)
}

func TestScrollbackBudgetKeepsNewestRowsUnderSustainedOutput(t *testing.T) {
	term := New(118, 36, 1000)
	data := []byte(strings.Repeat("aa\x1b[31mxyz\x1b[m", 18) + "\r\n")
	for range 20000 {
		term.Write(data)
	}
	checkInvariants(t, term)
	if term.Scrollback() != 1000 || term.histBytes != term.historyBytes() {
		t.Fatalf("history accounting after repeated rollover: %d rows, %d bytes", term.histCount, term.histBytes)
	}
}

func FuzzTerminalChunks(f *testing.F) {
	for _, sample := range terminalSamples {
		f.Add([]byte(sample), uint16(227))
	}
	f.Add([]byte("\x1b[4;1H\xfe逃\x1b]2;unfinished\x1a\x1b[2@b"), uint16(19))
	f.Fuzz(func(t *testing.T, input []byte, schedule uint16) {
		if len(input) > 8192 {
			return
		}
		rng := rand.New(rand.NewPCG(uint64(schedule), 61))
		cols, rows := 1+rng.IntN(42), 1+rng.IntN(13)
		combined, chunked := New(cols, rows, 9), New(cols, rows, 9)
		var fullReplies, chunkReplies []byte
		combined.SetReply(func(p []byte) { fullReplies = append(fullReplies, p...) })
		chunked.SetReply(func(p []byte) {
			if len(p) > 256 {
				t.Fatalf("query sent %d bytes", len(p))
			}
			chunkReplies = append(chunkReplies, p...)
		})
		combined.Write(input)
		for left := input; len(left) > 0; {
			step := min(len(left), 1+rng.IntN(57))
			chunked.Write(left[:step])
			left = left[step:]
		}
		checkInvariants(t, combined)
		checkInvariants(t, chunked)
		sameTerminalOutput(t, combined, chunked)
		if !slices.Equal(fullReplies, chunkReplies) {
			t.Fatal("fragmenting the terminal stream changed a protocol reply")
		}
		for range 3 {
			chunked.Resize(1+rng.IntN(42), 1+rng.IntN(13))
			chunked.Scroll(rng.IntN(7) - 3)
			checkInvariants(t, chunked)
		}
	})
}
