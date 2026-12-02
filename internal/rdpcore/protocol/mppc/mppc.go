// Package mppc expands the 8 KiB and 64 KiB RDP bulk compression streams
// described in MS-RDPBCGR 3.1.8.
package mppc

import (
	"bytes"
	"errors"
	"io"
)

const (
	TypeRDP4 = 0
	TypeRDP5 = 1

	FlagCompressed byte = 0x20
	FlagReset      byte = 0x40
	FlagFlush      byte = 0x80
)

var (
	errMalformed      = errors.New("mppc: invalid compressed packet")
	errDesynchronized = errors.New("mppc: waiting for history flush")
)

type Decompressor struct {
	history        [65536]byte
	cursor         int
	desynchronized bool
}

// Decompress returns bytes independent of the decoder's history. An
// uncompressed packet is returned as-is after applying its history flags.
func (d *Decompressor) Decompress(data []byte, flags byte) ([]byte, error) {
	if flags&FlagFlush != 0 {
		clear(d.history[:])
		d.cursor = 0
		d.desynchronized = false
	} else if flags&FlagReset != 0 {
		d.cursor = 0
	}
	if flags&FlagCompressed == 0 {
		return data, nil
	}
	if d.desynchronized {
		return nil, errDesynchronized
	}

	mode := flags & 15
	switch mode {
	case TypeRDP4, TypeRDP5:
	default:
		return nil, errors.New("mppc: unsupported compression type")
	}
	window, lengthBits := 8192, 12
	if mode == TypeRDP5 {
		window, lengthBits = 65536, 15
	}
	start := d.cursor
	if start > window {
		return nil, errMalformed
	}
	stream := bitStream{data: data}
	end, err := expand(d.history[:window], start, &stream, mode == TypeRDP5, lengthBits)
	if err != nil {
		// A partial packet may already have modified the shared history.
		d.desynchronized = true
		return nil, err
	}
	d.cursor = end
	return bytes.Clone(d.history[start:end]), nil
}

type bitStream struct {
	data     []byte
	bits     uint64
	buffered int
}

func (b *bitStream) remaining() int { return b.buffered + len(b.data)*8 }

func (b *bitStream) take(n int) int {
	for b.buffered < n && len(b.data) != 0 {
		b.bits = b.bits<<8 | uint64(b.data[0])
		b.buffered += 8
		b.data = b.data[1:]
	}
	if b.buffered < n {
		return -1
	}
	b.buffered -= n
	return int(b.bits>>b.buffered) & ((1 << n) - 1)
}

func expand(history []byte, write int, bits *bitStream, big bool, longest int) (int, error) {
	for bits.remaining() >= 8 {
		prefix := bits.take(1)
		if prefix == 0 {
			if write == len(history) {
				return 0, errMalformed
			}
			history[write] = byte(bits.take(7))
			write++
			continue
		}
		if bits.take(1) == 0 {
			value := bits.take(7)
			if value < 0 {
				return 0, io.ErrUnexpectedEOF
			}
			if write == len(history) {
				return 0, errMalformed
			}
			history[write] = byte(value) | 0x80
			write++
			continue
		}

		distance := offset(bits, big)
		length := matchLength(bits, longest)
		if distance < 0 || length < 0 {
			return 0, io.ErrUnexpectedEOF
		}
		if distance == 0 {
			distance = len(history)
		}
		if distance > len(history) || length > len(history)-write {
			return 0, errMalformed
		}
		extendMatch(history, write, distance, length)
		write += length
	}
	if bits.take(bits.remaining()) != 0 {
		return 0, errMalformed
	}
	return write, nil
}

func offset(bits *bitStream, big bool) int {
	// Initial 11 has already been consumed. Each additional 1 selects a
	// smaller backward distance, until the shortest prefix is reached.
	width, base := 13, 320
	if big {
		width, base = 16, 2368
	}
	if bits.take(1) == 1 {
		if !big {
			width, base = 8, 64
		} else if bits.take(1) == 0 {
			width, base = 11, 320
			return takeOffset(bits, width, base)
		} else {
			width, base = 8, 64
		}
		if bits.take(1) == 1 {
			width, base = 6, 0
		}
	}
	return takeOffset(bits, width, base)
}

func takeOffset(bits *bitStream, width, base int) int {
	value := bits.take(width)
	if value < 0 {
		return -1
	}
	return value + base
}

func matchLength(bits *bitStream, longest int) int {
	for width := 1; width <= longest; width++ {
		switch bits.take(1) {
		case 0:
			if width == 1 {
				return 3
			}
			value := bits.take(width)
			if value < 0 {
				return -1
			}
			return 1<<width | value
		case -1:
			return -1
		}
	}
	return -1
}

func extendMatch(history []byte, dst, distance, n int) {
	mask := len(history) - 1
	src := (dst - distance) & mask
	if src < dst {
		seed := min(n, distance)
		span := history[dst : dst+n]
		copy(span, history[src:src+seed])
		for done := seed; done < n; {
			done += copy(span[done:], span[:done])
		}
		return
	}
	for i := range n {
		history[dst+i] = history[(src+i)&mask]
	}
}
