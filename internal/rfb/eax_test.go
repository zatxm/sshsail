package rfb

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

func TestEAXAuthenticatesBeforeDecrypting(t *testing.T) {
	// AES-EAX vector from Appendix G of The EAX Mode of Operation.
	decode := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	key := decode("91945d3f4dcbee0bf45ef52255f095a4")
	nonce := decode("becaf043b0a23d843194ba972c66debd")
	header := decode("fa3bfd4806eb53fa")
	plaintext := []byte{0xf7, 0xfb}
	want := decode("19dd5c4c9331049d0bdab0277408f67967e5")
	c, err := newEAXCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	encrypted := make([]byte, len(want))
	c.encrypt(encrypted, nonce, plaintext, header)
	if !bytes.Equal(encrypted, want) {
		t.Fatalf("ciphertext: %x", encrypted)
	}
	header[0] ^= 1
	if p, err := c.decrypt(nonce, encrypted, header); p != nil || !errors.Is(err, ErrProtocol) {
		t.Fatal("unauthenticated data returned", err)
	}
	header[0] ^= 1
	if p, err := c.decrypt(nonce, encrypted, header); err != nil || !bytes.Equal(p, plaintext) {
		t.Fatal("valid payload rejected", err)
	}
}
