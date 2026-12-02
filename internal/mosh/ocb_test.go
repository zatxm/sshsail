package mosh

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"testing"
)

// The digest covers 64 distinct nonce offsets and empty, partial, single-
// and multi-block plaintexts. The oracle is OpenSSL's AES-128-OCB.
func TestOCBInteroperability(t *testing.T) {
	key := []byte("terminal-testkey")
	codec, err := NewOCB(key)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	for seq := range 64 {
		nonce := make([]byte, 12)
		nonce[0] = 0xa5
		nonce[11] = byte(seq)
		for _, size := range []int{0, 1, 15, 16, 17, 31, 32, 512, 1501} {
			input := make([]byte, size)
			for i := range input {
				input[i] = byte(i*37 + seq)
			}
			packet := codec.Encrypt(nonce, input)
			digest.Write(packet)
			got := codec.Decrypt(nonce, packet)
			if got == nil || !bytes.Equal(got, input) {
				t.Fatalf("decode nonce %d size %d", seq, size)
			}
			packet[len(packet)-1] ^= 1
			if codec.Decrypt(nonce, packet) != nil {
				t.Fatal("accepted an incorrect tag")
			}
		}
	}
	if fmt.Sprintf("%x", digest.Sum(nil)) != "aca301f1aa04249546b8e6b3cc37319cd6618c71ea2d84a4b0c17b2ca96a3983" {
		t.Fatal("ciphertext or tag differs from OpenSSL")
	}
	if _, err := NewOCB(key[:15]); err == nil {
		t.Fatal("accepted a short key")
	}
}
