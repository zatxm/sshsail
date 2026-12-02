// Package zgfx decodes RDP 8.0 graphics bulk compression (MS-RDPEGFX 3.1.9.1).
package zgfx

import (
	"encoding/binary"
	"errors"
	"io"
	"slices"
)

const (
	windowSize = 2_500_000
	maxSegment = 65535
	maxMessage = 64 << 20
)

var errEncoding = errors.New("zgfx: invalid RDP graphics compression stream")

type Decompressor struct {
	history [windowSize]byte
	cursor  int
}

func (d *Decompressor) Reset() {
	clear(d.history[:])
	d.cursor = 0
}

// Decompress appends a single or multipart graphics message to dst. Only a
// complete message advances the shared dictionary.
func (d *Decompressor) Decompress(dst, src []byte) ([]byte, error) {
	start := len(dst)
	if len(src) < 2 {
		return dst, io.ErrUnexpectedEOF
	}
	switch src[0] {
	case 0xe0:
		decoded, err := d.segment(dst, src[1:], start, maxSegment)
		if err != nil {
			return dst, err
		}
		dst = decoded
	case 0xe1:
		if len(src) < 7 {
			return dst, io.ErrUnexpectedEOF
		}
		count := int(binary.LittleEndian.Uint16(src[1:]))
		total := binary.LittleEndian.Uint32(src[3:])
		data := src[7:]
		if count == 0 || total > maxMessage || count > len(data)/5 || uint64(total) > uint64(count)*maxSegment {
			return dst, errEncoding
		}
		for range count {
			if len(data) < 4 {
				return dst[:start], io.ErrUnexpectedEOF
			}
			size := binary.LittleEndian.Uint32(data)
			data = data[4:]
			if size == 0 || uint64(size) > uint64(len(data)) {
				return dst[:start], io.ErrUnexpectedEOF
			}
			limit := min(maxSegment, int(total)-(len(dst)-start))
			decoded, err := d.segment(dst, data[:size], start, limit)
			if err != nil {
				return dst[:start], err
			}
			dst, data = decoded, data[size:]
		}
		if len(data) != 0 || len(dst)-start != int(total) {
			return dst[:start], errEncoding
		}
	default:
		return dst, errEncoding
	}
	d.remember(dst[start:])
	return dst, nil
}

func (d *Decompressor) segment(dst, src []byte, start, limit int) ([]byte, error) {
	if len(src) == 0 {
		return dst, io.ErrUnexpectedEOF
	}
	header, src := src[0], src[1:]
	if header&0x20 == 0 {
		if len(src) > limit {
			return dst, errEncoding
		}
		return append(dst, src...), nil
	}
	if len(src) < 2 || len(src) > maxSegment+1001 || src[len(src)-1] > 7 {
		return dst, errEncoding
	}
	bits := segmentBits{data: src[:len(src)-1], end: (len(src)-1)*8 - int(src[len(src)-1])}
	stop := len(dst) + limit
	for bits.pos < bits.end {
		n := min(9, bits.end-bits.pos)
		tok := prefixes[bits.peek(n)<<(9-n)]
		if tok.width == 0 || int(tok.width) > n {
			return dst, errEncoding
		}
		bits.pos += int(tok.width)
		value := bits.take(int(tok.extra))
		if value < 0 {
			return dst, io.ErrUnexpectedEOF
		}
		value += tok.base
		if !tok.match {
			if len(dst) == stop {
				return dst, errEncoding
			}
			dst = append(dst, byte(value))
			continue
		}
		if value == 0 {
			size := bits.take(15)
			offset := (bits.pos + 7) / 8
			if size < 0 || size > stop-len(dst) || offset*8+size*8 > bits.end {
				return dst, errEncoding
			}
			dst = append(dst, bits.data[offset:offset+size]...)
			bits.pos = (offset + size) * 8
			continue
		}
		length := bits.matchLength()
		if value > windowSize || length < 0 || length > stop-len(dst) {
			return dst, errEncoding
		}
		dst = d.match(dst, start, value, length)
	}
	return dst, nil
}

// Seed the match from prior packets and this packet, then repeat the seed for
// an overlapping LZ match. No dictionary bytes are written until validation.
func (d *Decompressor) match(dst []byte, start, distance, length int) []byte {
	end := len(dst)
	from := end - distance
	dst = slices.Grow(dst, length)[:end+length]
	result := dst[end:]
	seed := min(distance, length)
	before := min(seed, max(0, start-from))
	if before != 0 {
		historyPos := d.cursor - (start - from)
		if historyPos < 0 {
			historyPos += windowSize
		}
		first := copy(result[:before], d.history[historyPos:])
		copy(result[first:before], d.history[:before-first])
	}
	if before < seed {
		copy(result[before:seed], dst[from+before:from+seed])
	}
	for copied := seed; copied < length; {
		copied += copy(result[copied:], result[:copied])
	}
	return dst
}

func (d *Decompressor) remember(data []byte) {
	if len(data) >= windowSize {
		copy(d.history[:], data[len(data)-windowSize:])
		d.cursor = 0
		return
	}
	n := copy(d.history[d.cursor:], data)
	copy(d.history[:], data[n:])
	d.cursor = (d.cursor + len(data)) % windowSize
}

type segmentBits struct {
	data     []byte
	pos, end int
}

func (b *segmentBits) peek(n int) int {
	if n == 0 {
		return 0
	}
	i := b.pos / 8
	span := b.pos%8 + n
	var value uint32
	if len(b.data)-i >= 4 {
		value = binary.BigEndian.Uint32(b.data[i:])
		return int(value>>(32-span)) & ((1 << n) - 1)
	}
	size := (span + 7) / 8
	for _, field := range b.data[i : i+size] {
		value = value<<8 | uint32(field)
	}
	return int(value>>(size*8-span)) & ((1 << n) - 1)
}

func (b *segmentBits) take(n int) int {
	if n > b.end-b.pos {
		return -1
	}
	v := b.peek(n)
	b.pos += n
	return v
}

func (b *segmentBits) matchLength() int {
	for width := 1; width <= 15; width++ {
		switch b.take(1) {
		case -1:
			return -1
		case 0:
			if width == 1 {
				return 3
			}
			suffix := b.take(width)
			if suffix < 0 {
				return -1
			}
			return 1<<width | suffix
		}
	}
	return -1
}

type token struct {
	width, extra uint8
	base         int
	match        bool
}

var prefixes = func() [512]token {
	var lookup [512]token
	fill := func(code string, extra uint8, base int, match bool) {
		prefix := 0
		for _, ch := range code {
			prefix = prefix*2 + int(ch-'0')
		}
		spread := 1 << (9 - len(code))
		for i := prefix * spread; i < (prefix+1)*spread; i++ {
			lookup[i] = token{uint8(len(code)), extra, base, match}
		}
	}
	fill("0", 8, 0, false)
	for _, entry := range [...]struct {
		prefix string
		bits   uint8
		base   int
	}{
		{"10001", 5, 0}, {"10010", 7, 32}, {"10011", 9, 160}, {"10100", 10, 672},
		{"10101", 12, 1696}, {"101100", 14, 5792}, {"101101", 15, 22176}, {"1011100", 18, 54944},
		{"1011101", 20, 317088}, {"10111100", 20, 1365664}, {"10111101", 21, 2414240},
	} {
		fill(entry.prefix, entry.bits, entry.base, true)
	}
	// Longer match prefixes encode distances beyond the RDP 8.0 window.
	for _, entry := range [...]struct {
		prefix string
		value  int
	}{
		{"11000", 0}, {"11001", 1}, {"110100", 2}, {"110101", 3}, {"110110", 255},
		{"1101110", 4}, {"1101111", 5}, {"1110000", 6}, {"1110001", 7}, {"1110010", 8},
		{"1110011", 9}, {"1110100", 10}, {"1110101", 11}, {"1110110", 58}, {"1110111", 59},
		{"1111000", 60}, {"1111001", 61}, {"1111010", 62}, {"1111011", 63}, {"1111100", 64},
		{"1111101", 128}, {"11111100", 12}, {"11111101", 56}, {"11111110", 57}, {"11111111", 102},
	} {
		fill(entry.prefix, 0, entry.value, false)
	}
	return lookup
}()
