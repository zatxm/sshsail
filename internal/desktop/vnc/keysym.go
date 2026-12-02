package vnc

import (
	"unicode/utf8"

	"github.com/zatxm/sshsail/internal/desktop"
)

func keysymFor(e desktop.KeyEvent) uint32 {
	if e.Rune != 0 {
		r := e.Typed
		if r == 0 {
			r = e.Rune
		}
		if !utf8.ValidRune(r) || r < ' ' || r == 127 {
			return 0
		}
		if r > 255 {
			return 1<<24 | uint32(r)
		}
		return uint32(r)
	}
	switch e.Key {
	case desktop.KeyEnter, desktop.KeyTab, desktop.KeyEscape, desktop.KeyBackspace, desktop.KeyDelete, desktop.KeyInsert,
		desktop.KeyMenu, desktop.KeyMeta, desktop.KeyShift, desktop.KeyAlt, desktop.KeyControl, desktop.KeyCapsLock:
		return uint32(e.Key)
	}
	if e.Key >= desktop.KeyHome && e.Key <= desktop.KeyEnd || e.Key >= desktop.KeyF1 && e.Key <= desktop.KeyF12 {
		return uint32(e.Key)
	}
	return 0
}
