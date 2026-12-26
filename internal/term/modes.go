package term

func (t *Terminal) applyModes(enabled bool) {
	private := t.priv == '?'
	for _, param := range t.params[:t.np] {
		mode := int(param)
		if flag := t.modeFlag(mode, private); flag != nil {
			*flag = enabled
		} else if private {
			t.applyDECMode(mode, enabled)
		}
	}
}

func (t *Terminal) modeFlag(code int, private bool) *bool {
	m := &t.modes
	if !private {
		switch code {
		case 4:
			return &m.Insert
		case 20:
			return &m.Newline
		}
		return nil
	}
	switch code {
	case 1:
		return &m.AppCursorKeys
	case 5:
		return &m.ReverseVideo
	case 25:
		return &m.CursorVisible
	case 1004:
		return &m.FocusReporting
	case 1007:
		return &m.AlternateScroll
	case 2004:
		return &m.BracketedPaste
	case 9001:
		if win32InputSupported {
			return &m.Win32Input
		}
	}
	return nil
}

var mouseProtocols = [...]int{0, 9, 1000, 1002, 1003}
var mouseFormats = [...]int{0, 1005, 1006, 1015}

func (t *Terminal) applyDECMode(code int, enabled bool) {
	switch code {
	case 6:
		t.modes.Origin = enabled
		t.moveTo(1, 1)
	case 7:
		t.modes.Autowrap = enabled
		t.pend = enabled && t.pend
	case 47, 1047, 1049:
		if enabled {
			if !t.onAlt && code == 1049 {
				t.saveCursor()
			}
			t.switchBuffer(true, code == 1049)
		} else if t.onAlt {
			t.switchBuffer(false, code == 1047)
			if code == 1049 {
				t.restoreCursor()
			}
		}
	case 1048:
		if enabled {
			t.saveCursor()
		} else {
			t.restoreCursor()
		}
	case 2026:
		t.setSync(enabled)
	default:
		if code <= 0 {
			return
		}
		for i, protocol := range mouseProtocols {
			if code == protocol {
				mode := MouseMode(i)
				if enabled {
					t.modes.Mouse = mode
				} else if t.modes.Mouse == mode {
					t.modes.Mouse = MouseOff
				}
				return
			}
		}
		for i, format := range mouseFormats {
			if code == format {
				mode := MouseEncoding(i)
				if enabled {
					t.modes.MouseEncoding = mode
				} else if t.modes.MouseEncoding == mode {
					t.modes.MouseEncoding = MouseEncodingX10
				}
				return
			}
		}
	}
}

func (t *Terminal) switchBuffer(alt, discardAlt bool) {
	if alt == t.onAlt {
		return
	}
	if alt && t.alt.lines == nil {
		t.alt.lines = t.blankLines()
	}
	if discardAlt {
		for i, row := range t.alt.lines {
			t.alt.lines[i] = t.recycle(row)
		}
	}
	t.scr = &t.main
	if alt {
		t.scr = &t.alt
		t.inputStartSet, t.view = false, 0
	}
	t.onAlt, t.modes.AltScreen = alt, alt
	t.top, t.bot, t.pend = 0, t.rows-1, false
	t.generation++
	t.version++
}

func (t *Terminal) modeState(code int, private bool) int {
	if flag := t.modeFlag(code, private); flag != nil {
		return decModeStatus(*flag)
	}
	if private {
		switch code {
		case 6:
			return decModeStatus(t.modes.Origin)
		case 7:
			return decModeStatus(t.modes.Autowrap)
		case 47, 1047, 1049:
			return decModeStatus(t.onAlt)
		case 9, 1000, 1002, 1003:
			return decModeStatus(mouseProtocols[t.modes.Mouse] == code)
		case 1005, 1006, 1015:
			return decModeStatus(mouseFormats[t.modes.MouseEncoding] == code)
		case 2026:
			return decModeStatus(t.modes.Sync)
		}
	}
	return 0
}

func decModeStatus(enabled bool) int {
	if enabled {
		return 1
	}
	return 2
}

func (t *Terminal) saveCursor() {
	t.scr.saved = savedCursor{
		valid: true, x: t.cx, y: t.cy, pen: t.pen, pend: t.pend,
		charsets: t.charsets, gl: t.gl, origin: t.modes.Origin,
	}
}

func (t *Terminal) restoreCursor() {
	state := t.scr.saved
	t.cx, t.cy = min(state.x, t.cols-1), min(state.y, t.rows-1)
	t.pen, t.pend = state.pen, state.pend
	t.charsets, t.gl, t.modes.Origin = state.charsets, state.gl, state.origin
}

func (t *Terminal) softReset() {
	t.modes.Insert = false
	t.modes.Origin = false
	t.modes.AppCursorKeys = false
	t.modes.AppKeypad = false
	t.modes.CursorVisible = true
	t.top, t.bot = 0, t.rows-1
	t.scr.saved = savedCursor{}
	t.pen = pen{}
	t.charsets, t.gl = [4]charset{}, 0
	t.cursor, t.cursorStyled, t.cursorSteady = t.defaultCursor, false, false
}

func (t *Terminal) setCursorStyle(code int) {
	t.cursor = CursorBlock
	switch code {
	case 3, 4:
		t.cursor = CursorUnderline
	case 5, 6:
		t.cursor = CursorBar
	}
	t.cursorStyled = true
	t.cursorSteady = code >= 2 && code <= 6 && code%2 == 0
}
