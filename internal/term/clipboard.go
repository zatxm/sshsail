package term

import (
	"bytes"
	"encoding/base64"
	"unicode/utf8"
)

// ClipboardWrite is a validated text-only clipboard write from OSC 52.
type ClipboardWrite struct{ Selection, Text string }

func (t *Terminal) osc52(body []byte) {
	if t.clipboardFn == nil {
		return
	}
	selection, payload, ok := bytes.Cut(body, []byte{';'})
	if !ok || len(selection) > 16 || bytes.Equal(payload, []byte{'?'}) {
		return
	}
	name := "c"
	if len(selection) > 0 {
		if !bytes.ContainsRune(selection, 'c') {
			return
		}
		for _, b := range selection {
			if bytes.IndexByte([]byte("cpqs01234567"), b) < 0 {
				return
			}
		}
		name = string(selection)
	}
	decoder := base64.RawStdEncoding
	if len(payload) > 0 && payload[len(payload)-1] == '=' {
		decoder = base64.StdEncoding
	}
	text, err := decoder.Strict().AppendDecode(make([]byte, 0, decoder.DecodedLen(len(payload))), payload)
	if err != nil || !utf8.Valid(text) || bytes.IndexByte(text, 0) >= 0 {
		return
	}
	t.clipboardFn(ClipboardWrite{Selection: name, Text: string(text)})
}
