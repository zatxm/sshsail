package term

// KeyEvent contains a Fego key name, logical text and any committed IME text.
type KeyEvent struct {
	Key, Text, Typed string
	Modifiers        Modifiers
	Release, Repeat  bool
}
type Modifiers uint8

const (
	ModifierShift Modifiers = 1 << iota
	ModifierAlt
	ModifierControl
	ModifierMeta
)

func isModifier(name string) bool {
	switch name {
	case "ShiftLeft", "ShiftRight", "ControlLeft", "ControlRight", "AltLeft", "AltRight", "MetaLeft", "MetaRight":
		return true
	}
	return false
}
