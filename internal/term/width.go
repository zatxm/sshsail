package term

import (
	"unicode"

	eastasian "golang.org/x/text/width"
)

// Width reports the cursor advance for one scalar in a UTF-8 terminal.
func Width(r rune) int {
	if r < 0x300 {
		return 1
	}
	// These ranges contain the ideographs and Hangul syllables seen most often.
	if (r >= 0x3400 && r <= 0x4dbf) || (r >= 0x4e00 && r <= 0x9fff) || (r >= 0xac00 && r <= 0xd7a3) {
		return 2
	}
	if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
		return 0
	}
	switch eastasian.LookupRune(r).Kind() {
	case eastasian.EastAsianWide, eastasian.EastAsianFullwidth:
		return 2
	default:
		return 1
	}
}
