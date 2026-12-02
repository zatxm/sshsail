package term

import (
	"slices"
	"unicode/utf8"
)

const (
	disambiguate uint32 = 1 << iota
	reportEvent
	reportShifted
	reportAll
	reportText
	kittySupportedFlags = disambiguate | reportEvent | reportShifted | reportAll | reportText
	kittyMaxStack       = 32
)

func (t *Terminal) KeyboardFlags() uint32 { return t.scr.kittyFlags }

func (t *Terminal) ResetKeyboard() {
	t.main.kittyFlags, t.alt.kittyFlags = 0, 0
	t.main.kittyStack, t.alt.kittyStack = nil, nil
}

func (t *Terminal) answerKittyFlags() {
	reply := number(append(t.scratch[:0], 27, '[', '?'), int(t.KeyboardFlags()))
	t.send(append(reply, 'u'))
}

func (t *Terminal) kittySet(flags uint32, mode int) {
	current := t.KeyboardFlags()
	switch mode {
	case 2:
		flags |= current
	case 3:
		flags = current &^ flags
	}
	t.scr.kittyFlags = flags & kittySupportedFlags
}

func (t *Terminal) kittyPush(flags uint32) {
	stack := t.scr.kittyStack
	if len(stack) == kittyMaxStack {
		stack = slices.Delete(stack, 0, 1)
	}
	t.scr.kittyStack = append(stack, t.KeyboardFlags())
	t.kittySet(flags, 1)
}

func (t *Terminal) kittyPop(count int) {
	stack := t.scr.kittyStack
	keep := len(stack) - min(len(stack), max(count, 0))
	switch {
	case keep == 0:
		t.scr.kittyFlags = 0
	case keep < len(stack):
		t.scr.kittyFlags = stack[keep]
	}
	t.scr.kittyStack = stack[:keep]
}

func (e KeyEvent) keySequence() (seq keySequence, named, valid bool) {
	if k, ok := keySequences[e.Key]; ok {
		return k, true, true
	}
	if e.Key == "Space" {
		return keySequence{32, 'u'}, false, true
	}
	r, n := utf8.DecodeRuneInString(e.Text)
	return keySequence{int(r), 'u'}, false, e.Key == "" && n > 0 && (r != utf8.RuneError || n > 1)
}

// EncodeKeyEvent preserves committed input method text unless the foreground
// program has requested individual key events.
func EncodeKeyEvent(e KeyEvent, flags uint32, appCursorKeys bool) []byte {
	flags &= kittySupportedFlags
	if flags == 0 {
		if e.Release {
			return nil
		}
		if e.Key == "" && e.Typed != "" && e.Modifiers&(ModifierAlt|ModifierControl|ModifierMeta) == 0 {
			return []byte(e.Typed)
		}
		return EncodeKey(e.Key, e.Modifiers, e.Text, appCursorKeys)
	}

	k, named, valid := e.keySequence()
	if !valid || e.Release && flags&reportEvent == 0 || isModifier(e.Key) && flags&reportAll == 0 {
		return nil
	}
	mods := e.Modifiers & (ModifierShift | ModifierAlt | ModifierControl | ModifierMeta)
	chord := mods&(ModifierAlt|ModifierControl) != 0
	escaped := flags&reportAll != 0 || mods&ModifierMeta != 0
	if named {
		keepPlain := mods == 0 && (e.Key == "Tab" || e.Key == "Backspace" || e.Key == "Enter")
		escaped = escaped || !keepPlain && flags&(reportEvent|disambiguate) != 0
	} else {
		escaped = escaped || chord && flags&disambiguate != 0
	}
	if !escaped {
		if e.Release {
			return nil
		}
		if named {
			return EncodeKey(e.Key, e.Modifiers, e.Text, appCursorKeys)
		}
		text := e.Typed
		if text == "" {
			text = e.Text
		}
		if text == "" {
			return nil
		}
		if chord {
			return EncodeKey(e.Key, e.Modifiers, e.Text, appCursorKeys)
		}
		return []byte(text)
	}

	out := []byte{27, '['}
	if k.final != '~' && k.final != 'u' && mods == 0 && flags&reportEvent == 0 {
		return append(out, k.final)
	}
	out = number(out, k.number)
	if !named && flags&reportShifted != 0 && mods&ModifierShift != 0 {
		r, n := utf8.DecodeRuneInString(e.Typed)
		if n == len(e.Typed) && r != utf8.RuneError && int(r) != k.number {
			out = number(append(out, ':'), int(r))
		}
	}
	fields := len(out)
	if mods != 0 || flags&reportEvent != 0 {
		out = number(append(out, ';'), int(mods)+1)
		if flags&reportEvent != 0 {
			kind := byte('1')
			if e.Release {
				kind = '3'
			} else if e.Repeat {
				kind = '2'
			}
			out = append(out, ':', kind)
		}
	}
	if k.final == 'u' && !e.Release && flags&(reportAll|reportText) == reportAll|reportText {
		separator := byte(';')
		for _, r := range e.Typed {
			if r < ' ' || r == 127 {
				continue
			}
			if len(out) == fields {
				out = append(out, ';', '1')
			}
			out = number(append(out, separator), int(r))
			separator = ':'
		}
	}
	return append(out, k.final)
}
