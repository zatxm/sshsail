package rdp

import "github.com/zatxm/sshsail/internal/desktop"

type scancode struct {
	code  uint16
	shift bool
}

var scanKeys = map[desktop.Key]uint16{
	desktop.KeyLeft: 0xe04b, desktop.KeyUp: 0xe048, desktop.KeyRight: 0xe04d, desktop.KeyDown: 0xe050,
	desktop.KeyPageDown: 0xe051, desktop.KeyPageUp: 0xe049, desktop.KeyHome: 0xe047, desktop.KeyEnd: 0xe04f, desktop.KeyInsert: 0xe052, desktop.KeyDelete: 0xe053,
	desktop.KeyEscape: 1, desktop.KeyTab: 15, desktop.KeyBackspace: 14, desktop.KeyEnter: 28, desktop.KeyCapsLock: 58, desktop.KeyMeta: 0xe05b, desktop.KeyMenu: 0xe05d,
	desktop.KeyShift: 42, desktop.KeyAlt: 56, desktop.KeyControl: 29, desktop.KeyF11: 87, desktop.KeyF12: 88,
}

func keyCode(key desktop.Key) uint16 {
	if key >= desktop.KeyF1 && key <= desktop.KeyF10 {
		return 59 + uint16(key-desktop.KeyF1)
	}
	return scanKeys[key]
}

// Index by printable ASCII instead of hashing each character. Index zero in
// these strings corresponds to scan code 0; NUL entries have no text mapping.
var printable = func() (table [128]scancode) {
	plain := "\x00\x00" + "1234567890-=" + "\x00\x00" + "qwertyuiop[]" + "\x00\x00" + "asdfghjkl;'`" + "\x00\\zxcvbnm,./"
	upper := "\x00\x00" + "!@#$%^&*()_+" + "\x00\x00" + "QWERTYUIOP{}" + "\x00\x00" + "ASDFGHJKL:\"~" + "\x00|ZXCVBNM<>?"
	for code, r := range plain {
		if r != 0 {
			table[r] = scancode{code: uint16(code)}
			table[upper[code]] = scancode{code: uint16(code), shift: true}
		}
	}
	table[' '] = scancode{code: 0x39}
	return
}()

func runeCode(r rune) (scancode, bool) {
	if r < 0 || r >= rune(len(printable)) {
		return scancode{}, false
	}
	s := printable[r]
	return s, s.code != 0
}
