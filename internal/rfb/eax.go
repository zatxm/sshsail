package rfb

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
)

const eaxTagSize = aes.BlockSize
const eaxMaxRecord = 65535

type eaxCipher struct {
	cipher.Block
	subkeys [2][16]byte
}

func newEAXCipher(key []byte) (*eaxCipher, error) {
	if len(key) != 16 && len(key) != 32 {
		return nil, errors.New("rfb: invalid EAX key size")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	e := &eaxCipher{Block: block}
	var l [16]byte
	block.Encrypt(l[:], l[:])
	for i := range e.subkeys {
		top := l[0] >> 7
		for j := 0; j < 15; j++ {
			l[j] = l[j]<<1 | l[j+1]>>7
		}
		l[15] = l[15]<<1 ^ (0x87 & (0 - top))
		e.subkeys[i] = l
	}
	return e, nil
}

// EAX uses separate CMAC domains for nonce, associated data and ciphertext.
func (e *eaxCipher) mac(domain byte, data []byte) (result [16]byte) {
	result[15] = domain
	if len(data) == 0 {
		for i, k := range e.subkeys[0] {
			result[i] ^= k
		}
		e.Encrypt(result[:], result[:])
		return result
	}
	for len(data) > 16 {
		e.Encrypt(result[:], result[:])
		for i, b := range data[:16] {
			result[i] ^= b
		}
		data = data[16:]
	}
	e.Encrypt(result[:], result[:])
	for i, b := range data {
		result[i] ^= b
	}
	last := 0
	if len(data) != 16 {
		result[len(data)] ^= 0x80
		last = 1
	}
	for i, k := range e.subkeys[last] {
		result[i] ^= k
	}
	e.Encrypt(result[:], result[:])
	return result
}

func (e *eaxCipher) xorTag(nonce *[16]byte, header, ciphertext []byte) (tag [16]byte) {
	h, d := e.mac(1, header), e.mac(2, ciphertext)
	for i := range tag {
		tag[i] = nonce[i] ^ h[i] ^ d[i]
	}
	return tag
}
func (e *eaxCipher) encrypt(dst, nonce, plain, header []byte) {
	n := e.mac(0, nonce)
	body := dst[:len(plain)]
	cipher.NewCTR(e.Block, n[:]).XORKeyStream(body, plain)
	tag := e.xorTag(&n, header, body)
	copy(dst[len(plain):], tag[:])
}
func (e *eaxCipher) decrypt(nonce, packet, header []byte) ([]byte, error) {
	if len(packet) < eaxTagSize {
		return nil, fmt.Errorf("%w: short EAX authentication tag", ErrProtocol)
	}
	size := len(packet) - eaxTagSize
	body := packet[:size]
	n := e.mac(0, nonce)
	tag := e.xorTag(&n, header, body)
	if subtle.ConstantTimeCompare(tag[:], packet[size:]) != 1 {
		return nil, fmt.Errorf("%w: EAX authentication failed", ErrProtocol)
	}
	cipher.NewCTR(e.Block, n[:]).XORKeyStream(body, body)
	return body, nil
}

type eaxDirection struct {
	sync.Mutex
	key       *eaxCipher
	nonce     [16]byte
	exhausted bool
	wire      []byte
}

func (d *eaxDirection) advance() {
	for i := range d.nonce {
		d.nonce[i]++
		if d.nonce[i] != 0 {
			return
		}
	}
	d.exhausted = true
}

type eaxConn struct {
	net.Conn
	in, out eaxDirection
	pending []byte
	mu      sync.Mutex
	failed  error
}

func newEAXConn(wire net.Conn, readKey, writeKey []byte) (net.Conn, error) {
	if wire == nil {
		return nil, errors.New("rfb: missing EAX transport")
	}
	r, err := newEAXCipher(readKey)
	if err != nil {
		return nil, err
	}
	w, err := newEAXCipher(writeKey)
	if err != nil {
		return nil, err
	}
	return &eaxConn{Conn: wire, in: eaxDirection{key: r}, out: eaxDirection{key: w}}, nil
}
func (c *eaxConn) failure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failed
}
func (c *eaxConn) abort(err error) error {
	c.mu.Lock()
	if c.failed == nil {
		c.failed = err
	}
	failure := c.failed
	c.mu.Unlock()
	_ = c.Conn.Close()
	return failure
}
func (c *eaxConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	d := &c.in
	d.Lock()
	defer d.Unlock()
	for len(c.pending) == 0 {
		if err := c.failure(); err != nil {
			return 0, err
		}
		if d.exhausted {
			return 0, c.abort(fmt.Errorf("%w: EAX receive nonce exhausted", ErrProtocol))
		}
		var h [2]byte
		if n, err := io.ReadFull(c.Conn, h[:]); err != nil {
			if n == 0 {
				return 0, err
			}
			return 0, c.abort(err)
		}
		wire := buffer(&d.wire, int(binary.BigEndian.Uint16(h[:]))+eaxTagSize)
		if _, err := io.ReadFull(c.Conn, wire); err != nil {
			return 0, c.abort(err)
		}
		plain, err := d.key.decrypt(d.nonce[:], wire, h[:])
		if err != nil {
			return 0, c.abort(err)
		}
		d.advance()
		c.pending = plain
	}
	if err := c.failure(); err != nil {
		return 0, err
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}
func (c *eaxConn) Write(p []byte) (int, error) {
	d := &c.out
	d.Lock()
	defer d.Unlock()
	written := 0
	for len(p) > 0 {
		if err := c.failure(); err != nil {
			return written, err
		}
		if d.exhausted {
			return written, c.abort(fmt.Errorf("%w: EAX send nonce exhausted", ErrProtocol))
		}
		n := min(len(p), eaxMaxRecord)
		record := buffer(&d.wire, 2+n+eaxTagSize)
		binary.BigEndian.PutUint16(record[:2], uint16(n))
		d.key.encrypt(record[2:], d.nonce[:], p[:n], record[:2])
		sent, err := writeRecord(c.Conn, record)
		if sent == len(record) {
			written += n
			d.advance()
		}
		if err != nil {
			return written, c.abort(err)
		}
		p = p[n:]
	}
	return written, nil
}
func writeRecord(w io.Writer, record []byte) (int, error) {
	done := 0
	for done < len(record) {
		n, err := w.Write(record[done:])
		if n < 0 || n > len(record)-done {
			return done, io.ErrShortWrite
		}
		done += n
		if err != nil {
			return done, err
		}
		if n == 0 {
			return done, io.ErrShortWrite
		}
	}
	return done, nil
}
