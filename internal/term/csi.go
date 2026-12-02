package term

import "strconv"

func (t *Terminal) escDispatch(command byte) {
	switch command {
	case 'D', 'E', 'M':
		t.pend = false
		if command == 'M' {
			t.reverseIndex()
			return
		}
		if command == 'E' {
			t.cx = 0
		}
		t.index()
	case 'H':
		t.tabs[t.cx] = true
	case '7':
		t.saveCursor()
	case '8':
		t.restoreCursor()
	case 'c':
		t.Reset()
	case 'Z':
		t.identify()
	case '=', '>':
		t.modes.AppKeypad = command == '='
	case 'n', 'o':
		t.gl = command - 'n' + 2
	}
}

func (t *Terminal) escDispatchInter(inter, command byte) {
	if inter >= '(' && inter <= '+' {
		t.charsets[inter-'('] = charsetASCII
		if command == '0' || command == '2' {
			t.charsets[inter-'('] = charsetGraphics
		}
	} else if inter == '#' && command == '8' {
		t.top, t.bot = 0, t.rows-1
		t.cx, t.cy, t.pend = 0, 0, false
		for _, row := range t.scr.lines {
			row.fill(0, t.cols, Cell{R: 'E'})
			row.marks = row.marks[:0]
			row.hyperlinks = nil
			row.version++
		}
	}
}

func (t *Terminal) arg(index, fallback int) int {
	if index < t.np && t.params[index] >= 0 {
		return int(t.params[index])
	}
	return fallback
}

func (t *Terminal) csiDispatch(command byte) {
	if t.ninter != 0 {
		if t.ninter != 1 {
			return
		}
		switch t.inter[0] {
		case ' ':
			if t.priv == 0 && command == 'q' {
				t.setCursorStyle(t.arg(0, 0))
			}
		case '!':
			if t.priv == 0 && command == 'p' {
				t.softReset()
			}
		case '$':
			if (t.priv == 0 || t.priv == '?') && command == 'p' {
				mode := t.arg(0, 0)
				t.replyCSI(t.priv, "$y", mode, t.modeState(mode, t.priv == '?'))
			}
		}
		return
	}
	if t.priv == 0 {
		t.control(command)
		return
	}
	param := t.arg(0, 0)
	switch t.priv {
	case '?':
		switch command {
		case 'h', 'l':
			t.applyModes(command == 'h')
		case 'J', 'K':
			t.control(command)
		case 'u':
			t.answerKittyFlags()
		case 'n':
			t.reportStatus('?')
		}
	case '>':
		switch command {
		case 'c':
			t.replyCSI('>', "c", 1, 10, 0)
		case 'q':
			t.send(append(t.scratch[:0], "\x1bP>|SshSail\x1b\\"...))
		case 'u':
			t.kittyPush(uint32(param))
		}
	case '=':
		if command == 'u' {
			t.kittySet(uint32(param), t.arg(1, 1))
		}
	case '<':
		if command == 'u' {
			t.kittyPop(max(1, param))
		}
	}
}

func (t *Terminal) control(command byte) {
	n := max(1, t.arg(0, 1))
	switch command {
	case 'A', 'F', 'B', 'E', 'e':
		lo, hi := 0, t.rows-1
		if command != 'e' {
			if t.cy >= t.top {
				lo = t.top
			}
			if t.cy <= t.bot {
				hi = t.bot
			}
		}
		delta := n
		if command == 'A' || command == 'F' {
			delta = -n
		}
		t.cy, t.pend = clampInt(t.cy+delta, lo, hi), false
		if command == 'E' || command == 'F' {
			t.cx = 0
		}
	case 'C', 'a':
		t.cx, t.pend = min(t.cx+n, t.cols-1), false
	case 'D':
		t.cx, t.pend = max(t.cx-n, 0), false
	case 'G', 0x60:
		t.cx, t.pend = min(n-1, t.cols-1), false
	case 'H', 'f':
		t.moveTo(n, max(1, t.arg(1, 1)))
	case 'd':
		t.moveTo(n, t.cx+1)
	case 'I':
		t.tabForward(n)
	case 'Z':
		t.tabBackward(n)
	case '@', 'P', 'X':
		row := t.scr.lines[t.cy]
		switch command {
		case '@':
			t.insertCells(row, t.cx, n)
		case 'P':
			t.shiftRow(row, t.cx, n, false)
		case 'X':
			t.eraseRange(row, t.cx, t.cx+n)
		}
	case 'L', 'M':
		if t.cy >= t.top && t.cy <= t.bot {
			t.pend = false
			t.rotate(t.cy, t.bot, n, command == 'M', false)
		}
	case 'S':
		t.scrollUp(n)
	case 'T':
		if t.np < 2 {
			t.scrollDown(n)
		}
	case 'J':
		t.eraseDisplay(t.arg(0, 0))
	case 'K':
		row := t.scr.lines[t.cy]
		switch t.arg(0, 0) {
		case 0:
			t.eraseRange(row, t.cx, t.cols)
		case 1:
			t.eraseRange(row, 0, t.cx+1)
		case 2:
			t.eraseLine2(row)
		}
	case 'b':
		if t.lastRune != 0 {
			for range n {
				t.print(t.lastRune)
			}
		}
	case 'h', 'l':
		t.applyModes(command == 'h')
	case 'm':
		t.sgr()
	case 's', 'u':
		if t.np == 0 {
			if command == 's' {
				t.saveCursor()
			} else {
				t.restoreCursor()
			}
		}
	case 'g':
		if t.arg(0, 0) == 0 {
			t.tabs[t.cx] = false
		} else if t.arg(0, 0) == 3 {
			clear(t.tabs)
		}
	case 'r':
		first, last := n, t.arg(1, t.rows)
		if last == 0 {
			last = t.rows
		}
		last = min(last, t.rows)
		if first < last {
			t.top, t.bot = first-1, last-1
			t.moveTo(1, 1)
		}
	case 'c':
		if t.arg(0, 0) == 0 {
			t.identify()
		}
	case 'n':
		t.reportStatus(0)
	case 't':
		t.reportSize(t.arg(0, 0))
	}
}

func (t *Terminal) moveTo(row, column int) {
	base, bottom := 0, t.rows-1
	if t.modes.Origin {
		base, bottom = t.top, t.bot
	}
	t.cx = min(max(1, column)-1, t.cols-1)
	t.cy = min(base+max(1, row)-1, bottom)
	t.pend = false
}

func appendCSI(out []byte, prefix byte, suffix string, values ...int) []byte {
	out = append(out, '\x1b', '[')
	if prefix != 0 {
		out = append(out, prefix)
	}
	for i, value := range values {
		if i != 0 {
			out = append(out, ';')
		}
		out = strconv.AppendInt(out, int64(value), 10)
	}
	return append(out, suffix...)
}

func (t *Terminal) replyCSI(prefix byte, suffix string, values ...int) {
	t.send(appendCSI(t.scratch[:0], prefix, suffix, values...))
}

func (t *Terminal) identify() {
	t.replyCSI('?', "c", 62, 22)
}

func (t *Terminal) reportStatus(prefix byte) {
	switch t.arg(0, 0) {
	case 5:
		if prefix == 0 {
			t.replyCSI(0, "n", 0)
		}
	case 6:
		y := t.cy + 1
		if t.modes.Origin {
			y -= t.top
		}
		t.replyCSI(prefix, "R", y, t.cx+1)
	}
}

func (t *Terminal) reportSize(query int) {
	switch query {
	case 18, 19:
		t.replyCSI(0, "t", query-10, t.rows, t.cols)
	case 14, 15, 16:
		if t.cellPixelsW == 0 || t.cellPixelsH == 0 {
			return
		}
		h, w := t.cellPixelsH, t.cellPixelsW
		if query != 16 {
			h, w = h*t.rows, w*t.cols
		}
		t.replyCSI(0, "t", query-10, h, w)
	}
}
