package mosh

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"errors"
	"math/bits"
)

// Mosh uses RFC7253 with AES-128, an empty associated-data string and a
// 128-bit tag. All per-packet state is local to the call.
type word [aes.BlockSize]byte
type OCB struct {
	aes       cipher.Block
	tail, tag word
	masks     [bits.UintSize]word
}

func doubled(v word) (next word) {
	for i := 0; i < len(v)-1; i++ {
		next[i] = v[i]<<1 | v[i+1]>>7
	}
	next[15] = v[15]<<1 ^ (0-(v[0]>>7))&0x87
	return next
}
func NewOCB(key []byte) (*OCB, error) {
	if len(key) != 16 {
		return nil, errors.New("Mosh requires a 128-bit key")
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	o := &OCB{aes: block}
	block.Encrypt(o.tail[:], o.tail[:])
	o.tag = doubled(o.tail)
	mask := o.tag
	for i := range o.masks {
		mask = doubled(mask)
		o.masks[i] = mask
	}
	return o, nil
}
func (o *OCB) offset(nonce []byte) word {
	var input word
	input[15-len(nonce)] = 1
	copy(input[16-len(nonce):], nonce)
	shift := input[15] & 63
	input[15] &= 0xc0
	var stretch [24]byte
	o.aes.Encrypt(stretch[:16], input[:])
	for i := range 8 {
		stretch[16+i] = stretch[i] ^ stretch[i+1]
	}
	var offset word
	byteStart, bit := int(shift/8), shift%8
	for i := range offset {
		offset[i] = stretch[byteStart+i]<<bit | stretch[byteStart+i+1]>>(8-bit)
	}
	return offset
}
func (w *word) add(v word) {
	for i := range w {
		w[i] ^= v[i]
	}
}
func (o *OCB) transform(dst, src, nonce []byte, opening bool) word {
	offset := o.offset(nonce)
	var check, buf word
	for i := 1; len(src) >= 16; i++ {
		offset.add(o.masks[bits.TrailingZeros(uint(i))])
		buf = word(src[:16])
		if !opening {
			check.add(buf)
		}
		buf.add(offset)
		if opening {
			o.aes.Decrypt(buf[:], buf[:])
		} else {
			o.aes.Encrypt(buf[:], buf[:])
		}
		buf.add(offset)
		if opening {
			check.add(buf)
		}
		copy(dst, buf[:])
		dst = dst[16:]
		src = src[16:]
	}
	if len(src) > 0 {
		offset.add(o.tail)
		o.aes.Encrypt(buf[:], offset[:])
		subtle.XORBytes(dst, src, buf[:len(src)])
		partial := src
		if opening {
			partial = dst[:len(src)]
		}
		for i, v := range partial {
			check[i] ^= v
		}
		check[len(src)] ^= 0x80
	}
	check.add(offset)
	check.add(o.tag)
	o.aes.Encrypt(check[:], check[:])
	return check
}
func (o *OCB) Encrypt(nonce, plain []byte) []byte {
	if len(nonce) < 1 || len(nonce) > 15 {
		panic("invalid OCB nonce length")
	}
	out := make([]byte, len(plain)+16)
	tag := o.transform(out[:len(plain)], plain, nonce, false)
	copy(out[len(plain):], tag[:])
	return out
}
func (o *OCB) Decrypt(nonce, packet []byte) []byte {
	if len(nonce) < 1 || len(nonce) > 15 || len(packet) < 16 {
		return nil
	}
	n := len(packet) - 16
	out := make([]byte, n)
	tag := o.transform(out, packet[:n], nonce, true)
	if subtle.ConstantTimeCompare(tag[:], packet[n:]) != 1 {
		clear(out)
		return nil
	}
	return out
}
