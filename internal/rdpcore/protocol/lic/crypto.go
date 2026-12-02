package lic

import (
	"bytes"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"math"
)

const preMasterSize = 48

type LicenseCrypto struct {
	signing, stream [md5.Size]byte
}

// DeriveLicenseKeys derives keys with the random order specified for licensing
// in MS-RDPELE 5.1.2, independently of Standard RDP transport keys.
func DeriveLicenseKeys(secret, clientRandom, serverRandom []byte) (*LicenseCrypto, error) {
	if len(secret) != preMasterSize || len(clientRandom) != randomSize || len(serverRandom) != randomSize {
		return nil, errWire
	}
	master := licenseHash(secret, clientRandom, serverRandom)
	session := licenseHash(master[:], serverRandom, clientRandom)
	var final [md5.Size + 2*randomSize]byte
	copy(final[:16], session[16:32])
	copy(final[16:48], clientRandom)
	copy(final[48:], serverRandom)
	return &LicenseCrypto{signing: [16]byte(session[:16]), stream: md5.Sum(final[:])}, nil
}

func licenseHash(secret, first, second []byte) (out [48]byte) {
	for i, label := range [...]string{"A", "BB", "CCC"} {
		inner := sha1.New()
		inner.Write([]byte(label))
		inner.Write(secret)
		inner.Write(first)
		inner.Write(second)
		var digest [sha1.Size]byte
		inner.Sum(digest[:0])
		outer := md5.New()
		outer.Write(secret)
		outer.Write(digest[:])
		outer.Sum(out[:i*16])
	}
	return out
}

// Each licensing field starts at the beginning of its own RC4 stream.
func (c *LicenseCrypto) crypt(out, in []byte) {
	stream, _ := rc4.NewCipher(c.stream[:])
	stream.XORKeyStream(out, in)
}

var (
	licensePad1 = bytes.Repeat([]byte{0x36}, 40)
	licensePad2 = bytes.Repeat([]byte{0x5c}, 48)
)

func (c *LicenseCrypto) sign(fields ...[]byte) (out [md5.Size]byte) {
	inner := sha1.New()
	inner.Write(c.signing[:])
	inner.Write(licensePad1)
	var size uint32
	for _, f := range fields {
		size += uint32(len(f))
	}
	var count [4]byte
	binary.LittleEndian.PutUint32(count[:], size)
	inner.Write(count[:])
	for _, f := range fields {
		inner.Write(f)
	}
	var digest [sha1.Size]byte
	inner.Sum(digest[:0])
	outer := md5.New()
	outer.Write(c.signing[:])
	outer.Write(licensePad2)
	outer.Write(digest[:])
	outer.Sum(out[:0])
	return out
}

// ChallengeReply verifies the server challenge and returns the next licensing PDU.
func (c *LicenseCrypto) ChallengeReply(body []byte) ([]byte, error) {
	const responseHead = 8
	const hwidSize = 20
	const fixed = preambleSize + 2*4 + responseHead + hwidSize + md5.Size
	if len(body) < 4 {
		return nil, errWire
	}
	// Servers use different values in the challenge blob's type field.
	_, cipherText, signature, err := readBlob(body[4:])
	if err != nil || len(signature) != md5.Size || len(cipherText) == 0 || len(cipherText) > math.MaxUint16-fixed {
		return nil, errWire
	}
	challenge := make([]byte, responseHead+len(cipherText))
	c.crypt(challenge[responseHead:], cipherText)
	want := c.sign(challenge[responseHead:])
	if subtle.ConstantTimeCompare(signature, want[:]) != 1 {
		return nil, errors.New("RDP: invalid licensing challenge signature")
	}
	u16 := binary.LittleEndian.PutUint16
	u16(challenge, 0x0100)     // platform challenge version
	u16(challenge[2:], 0xff00) // non-Windows client
	u16(challenge[4:], 3)      // full license chain
	u16(challenge[6:], uint16(len(cipherText)))
	var hardware [hwidSize]byte
	binary.LittleEndian.PutUint32(hardware[:], clientPlatformID)
	responseMAC := c.sign(challenge, hardware[:])
	c.crypt(challenge, challenge)
	c.crypt(hardware[:], hardware[:])
	out := licensePacket(challengeResponse, fixed+len(cipherText))
	out = appendBlob(out, blobEncrypted, challenge)
	out = appendBlob(out, blobEncrypted, hardware[:])
	return append(out, responseMAC[:]...), nil
}
