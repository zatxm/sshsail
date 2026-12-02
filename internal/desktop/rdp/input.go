package rdp

import (
	"errors"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/zatxm/sshsail/internal/desktop"
)

type inputState struct {
	mu            sync.Mutex
	buttons       desktop.Buttons
	physicalShift bool
	synthetic     [128]bool
	shiftUsers    int
}

func (s *Session) SendPointer(x, y int, buttons desktop.Buttons) error {
	x, y = min(65535, max(0, x)), min(65535, max(0, y))
	in := &s.input
	in.mu.Lock()
	defer in.mu.Unlock()
	const supported = desktop.ButtonLeft | desktop.ButtonMiddle | desktop.ButtonRight
	delta := (in.buttons ^ buttons) & supported
	if delta == 0 {
		return s.client.SendMouse(x, y, 0x0800)
	}
	for _, button := range [...]struct {
		mask desktop.Buttons
		flag uint16
	}{
		{desktop.ButtonLeft, 0x1000}, {desktop.ButtonRight, 0x2000}, {desktop.ButtonMiddle, 0x4000},
	} {
		if delta&button.mask == 0 {
			continue
		}
		flags := button.flag
		if buttons&button.mask != 0 {
			flags |= 0x8000
		}
		if err := s.client.SendMouse(x, y, flags); err != nil {
			return err
		}
		in.buttons ^= button.mask
	}
	return nil
}
func (s *Session) SendWheel(x, y int, w desktop.Wheel, _ desktop.Buttons) error {
	x, y = min(65535, max(0, x)), min(65535, max(0, y))
	for axis, delta := range [...]int{w.Y, w.X} {
		delta = max(-10, min(10, delta))
		if delta == 0 {
			continue
		}
		if axis == 0 {
			delta = -delta
		}
		if err := s.client.SendMouseWheel(x, y, delta, axis == 1); err != nil {
			return err
		}
	}
	return nil
}

// A key may need a temporary Shift on a non-US physical keyboard. Keep that
// modifier held until every such key is released, including overlapping keys.
func (s *Session) SendKey(e desktop.KeyEvent) error {
	in := &s.input
	in.mu.Lock()
	defer in.mu.Unlock()
	shiftKey := keyCode(desktop.KeyShift)
	if e.Rune == 0 {
		code := keyCode(e.Key)
		if code == 0 {
			return nil
		}
		if e.Key == desktop.KeyShift {
			in.physicalShift = e.Down
			if in.shiftUsers > 0 {
				return nil
			}
		}
		return s.client.SendKeyboard(code, e.Down, e.Repeat)
	}
	key, ok := runeCode(e.Rune)
	if !ok {
		return s.unicodeKey(e.Rune, e.Down, e.Repeat)
	}
	if e.Down && key.shift && !in.physicalShift && !in.synthetic[key.code] {
		if in.shiftUsers == 0 {
			if err := s.client.SendKeyboard(shiftKey, true, false); err != nil {
				return err
			}
		}
		in.shiftUsers++
		in.synthetic[key.code] = true
	}
	err := s.client.SendKeyboard(key.code, e.Down, e.Repeat)
	if !e.Down && in.synthetic[key.code] {
		in.synthetic[key.code] = false
		in.shiftUsers--
		if in.shiftUsers == 0 && !in.physicalShift {
			return errors.Join(err, s.client.SendKeyboard(shiftKey, false, false))
		}
	}
	return err
}
func (s *Session) unicodeKey(r rune, down, repeat bool) error {
	if r < 32 || r == 127 || !utf8.ValidRune(r) {
		return nil
	}
	var buf [2]uint16
	for _, unit := range utf16.AppendRune(buf[:0], r) {
		if err := s.client.SendUnicode(unit, down, repeat); err != nil {
			return err
		}
	}
	return nil
}
func (s *Session) SendText(text string) error {
	if utf8.RuneCountInString(text) > 16<<10 {
		return errors.New("rdp: text too long to type")
	}
	in := &s.input
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, r := range text {
		for _, down := range [...]bool{true, false} {
			var err error
			if r == '\n' {
				err = s.client.SendKeyboard(keyCode(desktop.KeyEnter), down, false)
			} else {
				err = s.unicodeKey(r, down, false)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}
