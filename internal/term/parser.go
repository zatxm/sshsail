package term

import (
	"bytes"
	"unicode/utf8"
)

type parseState uint8

const (
	stGround parseState = iota
	stEscape
	stCSI
	stOSC
	stString
	stStringEnd
)

const maxParams = 32

// The scanner keeps incomplete controls and UTF-8 between writes. Parameters
// refer to the current CSI and are exposed to the screen's command handlers.
type parser struct {
	state, stringMode            parseState
	partial                      [utf8.UTFMax]byte
	partialLen, partialSize      uint8
	escInter                     byte
	params                       [maxParams]int32
	colon                        [maxParams]bool
	np, ninter                   int
	inter                        [2]byte
	priv                         byte
	digits                       int32
	parameter, subparam, invalid bool

	osc         []byte
	oscOverflow bool
	scratch     []byte
}

func (t *Terminal) Write(p []byte) (int, error) {
	size := len(p)
	if size == 0 {
		return 0, nil
	}
	t.clockValid = false
	for len(p) > 0 {
		if t.state == stGround && t.partialLen == 0 && t.charsets[t.gl] == charsetASCII {
			if n := t.printText(p); n > 0 {
				p = p[n:]
				continue
			}
		}
		if t.state == stOSC || t.state == stString {
			block := p
			for i, b := range p {
				if b < 32 {
					block = p[:i]
					break
				}
			}
			if len(block) > 0 {
				if t.state == stOSC && !t.oscOverflow {
					n := min(len(block), maxOSC-len(t.osc))
					t.osc = append(t.osc, block[:n]...)
					t.oscOverflow = n < len(block)
				}
				p = p[len(block):]
				continue
			}
		}
		t.scan(p[0])
		p = p[1:]
	}
	t.version++
	return size, nil
}

func (t *Terminal) printText(data []byte) int {
	if data[0] < 32 || data[0] == 127 {
		return 0
	}
	if data[0] < 127 {
		end := 1
		for end < len(data) && data[end] >= 32 && data[end] < 127 {
			end++
		}
		t.printASCII(data[:end])
		return end
	}
	t.runBuf = t.runBuf[:0]
	offset := 0
	for offset < len(data) && len(t.runBuf) < maxTextRun {
		b := data[offset]
		if b < 32 || b == 127 {
			break
		}
		r, n := utf8.DecodeRune(data[offset:])
		if r == utf8.RuneError && n == 1 {
			break
		}
		t.runBuf = append(t.runBuf, r)
		offset += n
	}
	if offset > 0 {
		t.printRunes(t.runBuf)
	}
	return offset
}

func (t *Terminal) scan(b byte) {
	if b == 0x18 || b == 0x1a {
		t.discardString()
		t.partialLen = 0
		t.state = stGround
		return
	}
	if t.state == stStringEnd {
		if b == '\\' {
			t.state = stGround
			if t.stringMode == stOSC {
				t.completeOSC()
			}
			return
		}
		// An ESC followed by a new control restarts parsing without dispatching
		// the unfinished operating-system command.
		t.discardString()
		t.state = stEscape
	}
	if b == 0x1b {
		if t.partialLen > 0 {
			t.partialLen = 0
			t.print(utf8.RuneError)
		}
		if t.state == stOSC || t.state == stString {
			t.stringMode, t.state = t.state, stStringEnd
		} else {
			t.state = stEscape
		}
		t.escInter = 0
		return
	}
	switch t.state {
	case stGround:
		t.printByte(b)
	case stEscape:
		t.escapeByte(b)
	case stCSI:
		t.csiByte(b)
	case stOSC:
		if b == 7 {
			t.state = stGround
			t.completeOSC()
		}
	}
}

func (t *Terminal) printByte(b byte) {
	if t.partialLen > 0 {
		if b&0xc0 == 0x80 {
			t.partial[t.partialLen] = b
			t.partialLen++
			if t.partialLen == t.partialSize {
				r, _ := utf8.DecodeRune(t.partial[:t.partialLen])
				t.partialLen = 0
				t.print(r)
			}
			return
		}
		t.partialLen = 0
		t.print(utf8.RuneError)
	}
	switch {
	case b < 32:
		t.controlByte(b)
	case b < 127:
		t.print(rune(b))
	case b == 127:
	case b < 0xc2 || b > 0xf4:
		t.print(utf8.RuneError)
	default:
		t.partial[0], t.partialLen = b, 1
		switch {
		case b < 0xe0:
			t.partialSize = 2
		case b < 0xf0:
			t.partialSize = 3
		default:
			t.partialSize = 4
		}
	}
}

func (t *Terminal) controlByte(b byte) {
	switch b {
	case 7:
		if t.bellFn != nil {
			t.bellFn()
		}
	case '\b':
		t.cx = max(0, t.cx-1)
		t.pend = false
	case '\t':
		t.tabForward(1)
	case '\n', '\v', '\f':
		t.pend = false
		t.index()
		if t.modes.Newline {
			t.cx = 0
		}
	case '\r':
		t.cx, t.pend = 0, false
	case 14, 15:
		t.gl = 15 - b
	}
}

func (t *Terminal) tabForward(n int) {
	t.pend = false
	for t.cx < t.cols-1 && n > 0 {
		t.cx++
		if t.tabs[t.cx] {
			n--
		}
	}
}
func (t *Terminal) tabBackward(n int) {
	t.pend = false
	for t.cx > 0 && n > 0 {
		t.cx--
		if t.tabs[t.cx] {
			n--
		}
	}
}

func (t *Terminal) escapeByte(b byte) {
	switch {
	case b < 32:
		t.controlByte(b)
		return
	case b < 48:
		t.escInter = b
		return
	case b >= 128:
		t.state = stGround
		t.printByte(b)
		return
	}
	t.state = stGround
	if t.escInter != 0 {
		t.escDispatchInter(t.escInter, b)
		return
	}
	switch b {
	case '[':
		t.np, t.ninter, t.priv = 0, 0, 0
		t.digits = -1
		t.parameter, t.subparam, t.invalid = false, false, false
		t.state = stCSI
	case ']':
		t.discardString()
		t.state = stOSC
	case 'P', 'X', '^', '_':
		t.state = stString
	default:
		t.escDispatch(b)
	}
}
func (t *Terminal) storeParameter() {
	if t.np < len(t.params) {
		t.params[t.np], t.colon[t.np] = t.digits, t.subparam
		t.np++
	}
	t.digits = -1
}
func (t *Terminal) csiByte(b byte) {
	switch {
	case b < 32:
		t.controlByte(b)
	case b >= 128:
		t.state = stGround
		t.printByte(b)
	case b == 127:
		return
	case b >= 64:
		t.state = stGround
		if !t.invalid {
			if t.parameter {
				t.storeParameter()
			}
			t.csiDispatch(b)
		}
	case t.invalid:
	case b < 48:
		if t.ninter < len(t.inter) {
			t.inter[t.ninter] = b
		}
		t.ninter = min(t.ninter+1, 3)
	case t.ninter > 0:
		t.invalid = true
	case b <= '9':
		t.digits = min(65535, max(t.digits, 0)*10+int32(b-'0'))
		t.parameter = true
	case b == ':' || b == ';':
		t.storeParameter()
		t.parameter, t.subparam = true, b == ':'
	case !t.parameter && t.priv == 0:
		t.priv = b
	default:
		t.invalid = true
	}
}
func (t *Terminal) discardString() {
	t.osc = t.osc[:0]
	t.oscOverflow = false
}
func (t *Terminal) completeOSC() {
	data, overflow := t.osc, t.oscOverflow
	t.discardString()
	if overflow {
		return
	}
	code, payload, _ := bytes.Cut(data, []byte{';'})
	if len(code) == 0 || len(code) > 6 {
		return
	}
	n := 0
	for _, b := range code {
		if b < '0' || b > '9' {
			return
		}
		n = n*10 + int(b-'0')
	}
	t.dispatchOSC(n, payload)
}
func (t *Terminal) send(data []byte) {
	t.scratch = data[:0]
	if t.replyFn != nil {
		t.replyFn(data)
	}
}
