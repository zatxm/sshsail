package sec

import (
	"bytes"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"hash"
	"sync"
)

const (
	Method40Bit   uint32 = 1
	Method128Bit  uint32 = 2
	Method56Bit   uint32 = 8
	packetsPerKey        = 4096
	signatureSize        = 8
)

var ErrPacketSignature = errors.New("RDP: invalid encrypted packet signature")

var (
	pad1 = bytes.Repeat([]byte{0x36}, 40)
	pad2 = bytes.Repeat([]byte{0x5c}, 48)
)

type RDPCrypto struct {
	method uint32
	mac    key
	tx, rx traffic
}

type key struct {
	bytes [16]byte
	size  int
}

func makeKey(value [16]byte, method uint32) key {
	k := key{bytes: value, size: len(value)}
	if method != Method128Bit {
		k.size = 8
		k.bytes[0] = 0xd1
		if method == Method40Bit {
			k.bytes[1], k.bytes[2] = 0x26, 0x9e
		}
	}
	return k
}

type traffic struct {
	mu                sync.Mutex
	initial, current  key
	cipher            *rc4.Cipher
	sequence          uint32
	packets           int
	digest, signature hash.Hash
}

func (t *traffic) start(k key) error {
	t.initial, t.current = k, k
	t.digest, t.signature = sha1.New(), md5.New()
	var err error
	t.cipher, err = rc4.NewCipher(k.bytes[:k.size])
	return err
}

// NewRDPCrypto creates distinct RC4 streams for the two directions.
func NewRDPCrypto(client, server []byte, method uint32) (*RDPCrypto, error) {
	if len(client) != randomSize || len(server) != randomSize {
		return nil, errors.New("RDP: invalid session random length")
	}
	if method != Method128Bit && method != Method56Bit && method != Method40Bit {
		return nil, errors.New("RDP: unsupported Standard Security encryption method")
	}
	var preMaster [48]byte
	copy(preMaster[:24], client)
	copy(preMaster[24:], server)
	master := stretch(preMaster[:], [...]string{"A", "BB", "CCC"}, client, server)
	session := stretch(master[:], [...]string{"X", "YY", "ZZZ"}, client, server)
	c := &RDPCrypto{method: method, mac: makeKey([16]byte(session[:16]), method)}
	var final [16 + randomSize*2]byte
	copy(final[16:], client)
	copy(final[16+randomSize:], server)
	copy(final[:16], session[32:])
	if err := c.tx.start(makeKey(md5.Sum(final[:]), method)); err != nil {
		return nil, err
	}
	copy(final[:16], session[16:])
	if err := c.rx.start(makeKey(md5.Sum(final[:]), method)); err != nil {
		return nil, err
	}
	return c, nil
}

func stretch(secret []byte, labels [3]string, client, server []byte) (result [48]byte) {
	for i, label := range labels {
		hash := sha1.New()
		hash.Write([]byte(label))
		hash.Write(secret)
		hash.Write(client)
		hash.Write(server)
		digest := hash.Sum(nil)
		sum := md5.New()
		sum.Write(secret)
		sum.Write(digest)
		sum.Sum(result[:16*i])
	}
	return result
}

func (t *traffic) beforePacket(method uint32) {
	if t.packets < packetsPerKey {
		return
	}
	t.digest.Reset()
	t.digest.Write(t.initial.bytes[:t.initial.size])
	t.digest.Write(pad1)
	t.digest.Write(t.current.bytes[:t.current.size])
	var inner [sha1.Size]byte
	t.digest.Sum(inner[:0])
	t.signature.Reset()
	t.signature.Write(t.initial.bytes[:t.initial.size])
	t.signature.Write(pad2)
	t.signature.Write(inner[:])
	var next [md5.Size]byte
	t.signature.Sum(next[:0])
	keyBytes := next[:t.current.size]
	temporary, _ := rc4.NewCipher(keyBytes)
	temporary.XORKeyStream(keyBytes, keyBytes)
	t.current = makeKey(next, method)
	t.cipher, _ = rc4.NewCipher(t.current.bytes[:t.current.size])
	t.packets = 0
}

func (t *traffic) mac(out []byte, mac key, plaintext []byte, flags uint16) {
	var word [4]byte
	binary.LittleEndian.PutUint32(word[:], uint32(len(plaintext)))
	t.digest.Reset()
	t.digest.Write(mac.bytes[:mac.size])
	t.digest.Write(pad1)
	t.digest.Write(word[:])
	t.digest.Write(plaintext)
	if flags&SecureChecksum != 0 {
		binary.LittleEndian.PutUint32(word[:], t.sequence)
		t.digest.Write(word[:])
	}
	var inner [sha1.Size]byte
	t.digest.Sum(inner[:0])
	t.signature.Reset()
	t.signature.Write(mac.bytes[:mac.size])
	t.signature.Write(pad2)
	t.signature.Write(inner[:])
	var full [md5.Size]byte
	t.signature.Sum(full[:0])
	copy(out, full[:signatureSize])
}

const encryptedHeaderSize = basicHeaderSize + signatureSize

func (c *RDPCrypto) Encrypt(plaintext []byte, flags uint16) []byte {
	wire := make([]byte, encryptedHeaderSize+len(plaintext))
	c.seal(wire, plaintext, flags)
	return wire
}

// EncryptInPlace signs the plaintext after the reserved header then encrypts it.
func (c *RDPCrypto) EncryptInPlace(wire []byte, flags uint16) {
	c.seal(wire, wire[encryptedHeaderSize:], flags)
}

func (c *RDPCrypto) seal(wire, plaintext []byte, flags uint16) {
	t := &c.tx
	t.mu.Lock()
	defer t.mu.Unlock()
	t.beforePacket(c.method)
	binary.LittleEndian.PutUint32(wire, uint32(flags|Encrypt))
	t.mac(wire[basicHeaderSize:encryptedHeaderSize], c.mac, plaintext, flags)
	t.cipher.XORKeyStream(wire[encryptedHeaderSize:], plaintext)
	t.sequence++
	t.packets++
}

// Decrypt reads the packet after the security header and verifies the MAC
// before returning a subslice of the packet with the plaintext.
func (c *RDPCrypto) Decrypt(data []byte, flags uint16) ([]byte, error) {
	if len(data) < signatureSize {
		return nil, errors.New("RDP: missing packet signature")
	}
	t := &c.rx
	t.mu.Lock()
	defer t.mu.Unlock()
	t.beforePacket(c.method)
	plain := data[signatureSize:]
	t.cipher.XORKeyStream(plain, plain)
	var expected [signatureSize]byte
	t.mac(expected[:], c.mac, plain, flags)
	t.sequence++
	t.packets++
	if subtle.ConstantTimeCompare(data[:signatureSize], expected[:]) != 1 {
		clear(plain)
		return nil, ErrPacketSignature
	}
	return plain, nil
}
