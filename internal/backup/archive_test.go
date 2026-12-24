package backup

import (
	"bytes"
	"testing"
)

func TestOpenInPlace(t *testing.T) {
	const pass = "backup-test"
	raw, err := Seal(Records{"item": []byte(`"value"`)}, pass)
	if err != nil {
		t.Fatal(err)
	}
	original := bytes.Clone(raw)
	if _, err := Open(raw, pass); err != nil || !bytes.Equal(raw, original) {
		t.Fatal("regular open should preserve the encrypted archive", err)
	}
	items, err := OpenInPlace(raw, pass)
	if err != nil || string(items["item"]) != `"value"` || bytes.Contains(raw, []byte("value")) {
		t.Fatal("in-place restore failed or plaintext was not cleared", err)
	}
	original[len(original)-1] ^= 1
	if _, err := OpenInPlace(original, pass); err == nil {
		t.Fatal("accepted a corrupted archive")
	}
}
