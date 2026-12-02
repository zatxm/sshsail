package term

import "strings"

// InputEnvironment reports the charset and an available UTF-8 locale of the
// foreground shell.
type InputEnvironment struct{ Charset, Locale string }

func (t *Terminal) SetInputEnvironment(fn func(InputEnvironment)) { t.inputEnvironmentFn = fn }

func (t *Terminal) inputEnvironmentReport(value string) {
	if t.inputEnvironmentFn == nil {
		return
	}
	charset, locale, ok := strings.Cut(value, ";")
	if !ok || len(locale) > 128 {
		return
	}
	switch charset {
	case "utf8", "other", "unknown":
	default:
		return
	}
	for _, b := range []byte(locale) {
		letter := b | 0x20
		if letter >= 'a' && letter <= 'z' || b >= '0' && b <= '9' || strings.IndexByte("_.@-", b) >= 0 {
			continue
		}
		return
	}
	t.inputEnvironmentFn(InputEnvironment{Charset: charset, Locale: locale})
}
