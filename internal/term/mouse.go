package term

import (
	"math"
	"unicode/utf8"
)

type MouseMode uint8

const (
	MouseOff MouseMode = iota
	MouseX10
	MouseButton
	MouseDrag
	MouseAny
)

type MouseEncoding uint8

const (
	MouseEncodingX10 MouseEncoding = iota
	MouseEncodingUTF8
	MouseEncodingSGR
	MouseEncodingURXVT
)

type MouseEventKind uint8

const (
	MousePress MouseEventKind = iota + 1
	MouseRelease
	MouseMotion
	MouseWheel
)

type MouseEventButton uint8

const (
	MouseButtonNone MouseEventButton = iota
	MouseButtonLeft
	MouseButtonMiddle
	MouseButtonRight
	MouseWheelUp
	MouseWheelDown
	MouseWheelLeft
	MouseWheelRight
)

type MouseModifiers uint8

const (
	MouseModifierShift MouseModifiers = 1 << iota
	MouseModifierMeta
	MouseModifierControl
)

type MouseEvent struct {
	Column, Row int // Grid coordinates before conversion to the wire format.
	Kind        MouseEventKind
	Button      MouseEventButton
	Modifiers   MouseModifiers
}

func mouseReportButton(mode MouseMode, event MouseEvent) (int, bool) {
	button := int(event.Button) - int(MouseButtonLeft)
	physical := button >= 0 && button < 3
	switch event.Kind {
	case MousePress:
		return button, physical
	case MouseRelease:
		return button, physical && mode != MouseX10
	case MouseWheel:
		if event.Button >= MouseWheelUp && event.Button <= MouseWheelRight {
			return 64 + int(event.Button-MouseWheelUp), true
		}
	case MouseMotion:
		if physical && mode >= MouseDrag {
			return button | 32, true
		}
		if mode == MouseAny && event.Button == MouseButtonNone {
			return 3 | 32, true
		}
	}
	return 0, false
}

// AppendMouse uses the tracking mode to filter events, then encodes the
// accepted report in the format last selected by the application.
func AppendMouse(dst []byte, modes Modes, event MouseEvent) ([]byte, bool) {
	if modes.Mouse == MouseOff || event.Column < 0 || event.Row < 0 {
		return dst, false
	}
	button, send := mouseReportButton(modes.Mouse, event)
	if !send {
		return dst, false
	}
	released := event.Kind == MouseRelease
	if released && modes.MouseEncoding != MouseEncodingSGR {
		button = 3
	}
	button |= int(event.Modifiers&7) << 2
	x, y := min(event.Column, math.MaxInt-1)+1, min(event.Row, math.MaxInt-1)+1
	switch modes.MouseEncoding {
	case MouseEncodingSGR:
		end := "M"
		if released {
			end = "m"
		}
		return appendCSI(dst, '<', end, button, x, y), true
	case MouseEncodingURXVT:
		return appendCSI(dst, 0, "M", button+32, x, y), true
	case MouseEncodingUTF8:
		dst = append(dst, '\x1b', '[', 'M', byte(button+32))
		dst = utf8.AppendRune(dst, rune(32+min(x, 2015)))
		return utf8.AppendRune(dst, rune(32+min(y, 2015))), true
	case MouseEncodingX10:
		return append(dst, '\x1b', '[', 'M', byte(button+32), byte(32+min(x, 223)), byte(32+min(y, 223))), true
	default:
		return dst, false
	}
}
