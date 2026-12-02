package nla

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rc4"
	"encoding/binary"
	"errors"
)

// Each NTLM direction consumes its own RC4 stream and sequence numbers.
type ntlmDirection struct {
	signing     [16]byte
	sealing     [16]byte
	stream      *rc4.Cipher
	seq         uint32
	keyExchange bool
}

func ntlmDigest(key []byte, suffix string) (result [16]byte) {
	h := md5.New()
	h.Write(key)
	h.Write([]byte(suffix))
	h.Sum(result[:0])
	return result
}

func ntlmKeys(session [16]byte, flags uint32, direction string) ntlmDirection {
	keyBytes := 5
	if flags&nt128 != 0 {
		keyBytes = 16
	} else if flags&nt56 != 0 {
		keyBytes = 7
	}
	prefix := "session key to " + direction + " "
	d := ntlmDirection{
		signing:     ntlmDigest(session[:], prefix+"signing key magic constant\x00"),
		sealing:     ntlmDigest(session[:keyBytes], prefix+"sealing key magic constant\x00"),
		keyExchange: flags&ntKeyExchange != 0,
	}
	d.stream, _ = rc4.NewCipher(d.sealing[:])
	return d
}

func (d *ntlmDirection) signature(stream *rc4.Cipher, seq uint32, plain []byte) (sig [16]byte) {
	sig[0] = 1
	binary.LittleEndian.PutUint32(sig[12:], seq)
	sum := macMD5(d.signing[:], sig[12:], plain)
	if d.keyExchange {
		stream.XORKeyStream(sum[:8], sum[:8])
	}
	copy(sig[4:], sum[:8])
	return sig
}

// SPNEGO signs the initial mechanism list at sequence zero using a fresh
// stream. CredSSP messages then use the ordinary per-direction streams.
func (d *ntlmDirection) mechanismMIC(list []byte) [16]byte {
	stream, _ := rc4.NewCipher(d.sealing[:])
	return d.signature(stream, 0, list)
}

func (d *ntlmDirection) wrap(plain []byte) []byte {
	msg := make([]byte, 16+len(plain))
	d.stream.XORKeyStream(msg[16:], plain)
	sig := d.signature(d.stream, d.seq, plain)
	d.seq++
	copy(msg, sig[:])
	return msg
}

func (d *ntlmDirection) unwrap(msg []byte) ([]byte, error) {
	if len(msg) < 16 {
		return nil, errors.New("truncated NTLM sealed message")
	}
	plain := make([]byte, len(msg)-16)
	d.stream.XORKeyStream(plain, msg[16:])
	sig := d.signature(d.stream, d.seq, plain)
	d.seq++
	if !hmac.Equal(msg[:16], sig[:]) {
		clear(plain)
		return nil, errors.New("invalid NTLM message signature")
	}
	return plain, nil
}
