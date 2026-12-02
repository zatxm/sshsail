package charset

import (
	"bytes"
	"testing"
)

func TestSplitGb18030Character(t *testing.T) {
	plain := []byte("⌘中文𠀀\r\n")
	encoded := EncodeInput(plain, "GB18030")
	if bytes.Equal(plain, encoded) {
		t.Fatal("encode failed")
	}
	d := NewDecoder("GB18030")
	var b []byte
	for _, v := range encoded {
		b = d.Append(b, []byte{v})
	}
	b = d.Flush(b)
	if !bytes.Equal(b, plain) {
		t.Fatalf("%q", b)
	}
	d.Reset()
	b = d.Append(nil, []byte{0x81})
	if len(b) != 0 || len(d.Flush(nil)) == 0 {
		t.Fatal("incomplete trailing input lost")
	}
}
