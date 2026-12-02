package term

// SGR 1 through 9 set attributes, and 22 through 29 remove them.
var enableAttributes = [...]Attr{0, Bold, Dim, Italic, Underline, Blink, Blink, Inverse, Hidden, Strike}
var disableAttributes = [...]Attr{Bold | Dim, Italic, Underline, Blink, 0, Inverse, Hidden, Strike}

func (t *Terminal) sgr() {
	if t.np == 0 {
		t.pen = pen{}
		return
	}
	for i := 0; i < t.np; {
		code := t.arg(i, 0)
		end := i + 1
		for end < t.np && t.colon[end] {
			end++
		}
		switch {
		case code == 0:
			t.pen = pen{}
		case code >= 1 && code <= 9:
			flag := enableAttributes[code]
			if code == 4 && end > i+1 && t.params[i+1] == 0 {
				t.pen.attr &^= flag
			} else {
				t.pen.attr |= flag
			}
		case code == 21:
			t.pen.attr |= Underline
		case code >= 22 && code <= 29:
			t.pen.attr &^= disableAttributes[code-22]
		case code == 38 || code == 48 || code == 58:
			var color Color
			var ok bool
			if end > i+1 {
				color, _, ok = sgrColor(t.params[i+1:end], true)
			} else {
				var consumed int
				color, consumed, ok = sgrColor(t.params[end:t.np], false)
				end += consumed
			}
			if ok && code == 38 {
				t.pen.fg = color
			} else if ok && code == 48 {
				t.pen.bg = color
			}
		case code >= 30 && code <= 37:
			t.pen.fg = Indexed(uint8(code - 30))
		case code >= 40 && code <= 47:
			t.pen.bg = Indexed(uint8(code - 40))
		case code >= 90 && code <= 97:
			t.pen.fg = Indexed(uint8(code - 82))
		case code >= 100 && code <= 107:
			t.pen.bg = Indexed(uint8(code - 92))
		case code == 39:
			t.pen.fg = 0
		case code == 49:
			t.pen.bg = 0
		}
		i = end
	}
}

func sgrColor(values []int32, colon bool) (Color, int, bool) {
	component := func(at int) uint8 { return uint8(clampInt(int(values[at]), 0, 255)) }
	if len(values) == 0 {
		return 0, 0, false
	}
	switch values[0] {
	case 5:
		if len(values) >= 2 {
			return Indexed(component(1)), 2, true
		}
		return 0, len(values), false
	case 2:
		first := 1
		if colon && len(values) >= 5 {
			first = 2 // A color-space identifier precedes RGB in the ISO form.
		}
		if len(values) >= first+3 {
			return RGB(component(first), component(first+1), component(first+2)), first + 3, true
		}
		return 0, len(values), false
	}
	return 0, 1, false
}
