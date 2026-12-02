package term

import (
	"strconv"
	"unicode/utf8"
)

// Both keyboard protocols identify navigation keys by CSI parameter and final byte.
type keySequence struct {
	number int
	final  byte
}

var keySequences = map[string]keySequence{
	"Escape": {27, 'u'}, "Enter": {13, 'u'}, "Backspace": {127, 'u'}, "Tab": {9, 'u'},
	"ArrowUp": {1, 'A'}, "ArrowDown": {1, 'B'}, "ArrowRight": {1, 'C'}, "ArrowLeft": {1, 'D'},
	"Home": {1, 'H'}, "End": {1, 'F'},
	"Insert": {2, '~'}, "Delete": {3, '~'}, "PageUp": {5, '~'}, "PageDown": {6, '~'},
	"F1": {1, 'P'}, "F2": {1, 'Q'}, "F3": {1, 'R'}, "F4": {1, 'S'},
	"F5": {15, '~'}, "F6": {17, '~'}, "F7": {18, '~'}, "F8": {19, '~'},
	"F9": {20, '~'}, "F10": {21, '~'}, "F11": {23, '~'}, "F12": {24, '~'},
	"ShiftLeft": {57441, 'u'}, "ControlLeft": {57442, 'u'}, "AltLeft": {57443, 'u'}, "MetaLeft": {57444, 'u'},
	"ShiftRight": {57447, 'u'}, "ControlRight": {57448, 'u'}, "AltRight": {57449, 'u'}, "MetaRight": {57450, 'u'},
}

func number(dst []byte, n int) []byte { return strconv.AppendInt(dst, int64(n), 10) }

// EncodeKey handles a legacy terminal key, including application cursor mode.
func EncodeKey(key string, modifiers Modifiers, text string, appCursorKeys bool) []byte {
	if modifiers&ModifierMeta != 0 {
		letter, ok := CommandLineEdit(key, modifiers)
		if !ok {
			return nil
		}
		return []byte{letter[0] & 31}
	}
	mods := modifiers & (ModifierShift | ModifierAlt | ModifierControl)
	var prefix []byte
	if mods&ModifierAlt != 0 {
		prefix = []byte{27}
	}
	seq, named := keySequences[key]
	switch key {
	case "":
		r, size := utf8.DecodeRuneInString(text)
		if size == 0 || size != len(text) {
			return nil
		}
		if mods&ModifierControl == 0 {
			return utf8.AppendRune(prefix, r)
		}
		b, ok := asciiControl(r)
		if !ok {
			return nil
		}
		return append(prefix, b)
	case "Space":
		if mods&ModifierControl != 0 {
			return append(prefix, 0)
		}
		return append(prefix, ' ')
	case "Tab":
		if mods&ModifierShift != 0 {
			return []byte("\x1b[Z")
		}
		return append(prefix, '\t')
	case "Backspace":
		if mods&ModifierControl != 0 {
			return append(prefix, 8)
		}
		return append(prefix, 127)
	case "Escape":
		return append(prefix, 27)
	case "Enter":
		if mods&^ModifierAlt == 0 {
			return append(prefix, '\r')
		}
	default:
		if !named || seq.final == 'u' {
			return nil
		}
	}
	if mods == 0 && seq.final != '~' {
		introducer := byte('[')
		if appCursorKeys || (seq.final >= 'P' && seq.final <= 'S') {
			introducer = 'O'
		}
		return []byte{27, introducer, seq.final}
	}
	out := number([]byte{27, '['}, seq.number)
	if mods != 0 {
		out = number(append(out, ';'), int(mods)+1)
	}
	return append(out, seq.final)
}

var lineEdits = map[string]string{"ArrowLeft": "a", "ArrowRight": "e", "Backspace": "u"}

// CommandLineEdit maps the three macOS editing chords to readline operations.
func CommandLineEdit(key string, modifiers Modifiers) (string, bool) {
	if modifiers != ModifierMeta {
		return "", false
	}
	letter, mapped := lineEdits[key]
	return letter, mapped
}

func asciiControl(r rune) (byte, bool) {
	switch {
	case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '[' && r <= '_':
		return byte(r) & 31, true
	case r >= '3' && r <= '7':
		return byte(27 + r - '3'), true
	}
	switch r {
	case '2', ' ', '@':
		return 0, true
	case '~':
		return 30, true
	case '/':
		return 31, true
	case '?', '8':
		return 127, true
	default:
		return 0, false
	}
}

func EncodePaste(text string, bracketed bool) []byte {
	var out []byte
	if bracketed {
		out = make([]byte, 0, len(text)+12)
		out = append(out, "\x1b[200~"...)
	} else {
		out = make([]byte, 0, len(text))
	}
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch c {
		case '\n':
			c = '\r'
		case '\r':
			if i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
		case 27:
			if bracketed {
				continue
			}
		}
		out = append(out, c)
	}
	if bracketed {
		out = append(out, "\x1b[201~"...)
	}
	return out
}
