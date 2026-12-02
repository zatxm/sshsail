package rfx

import (
	"encoding/binary"
	"math/bits"
)

// The window keeps the next bit in the high position. Byte-aligned blocks are
// loaded together to avoid reading the wire one bit at a time.
type bitReader struct {
	data   []byte
	window uint64
	valid  uint32
}

func (r *bitReader) remaining() int {
	return len(r.data)*8 + int(r.valid)
}

func (r *bitReader) fill() {
	if r.valid == 0 && len(r.data) >= 8 {
		r.window = binary.BigEndian.Uint64(r.data)
		r.data, r.valid = r.data[8:], 64
		return
	}
	if r.valid <= 32 && len(r.data) >= 4 {
		r.window |= uint64(binary.BigEndian.Uint32(r.data)) << (32 - r.valid)
		r.data = r.data[4:]
		r.valid += 32
		return
	}
	for len(r.data) != 0 && r.valid <= 56 {
		r.window |= uint64(r.data[0]) << (56 - r.valid)
		r.data = r.data[1:]
		r.valid += 8
	}
}

func (r *bitReader) readBit() uint32 {
	if r.valid == 0 {
		r.fill()
		if r.valid == 0 {
			return 0
		}
	}
	bit := uint32(r.window >> 63)
	r.window <<= 1
	r.valid--
	return bit
}

func (r *bitReader) readBits(n uint32) uint32 {
	if r.valid < n {
		r.fill()
	}
	value := uint32(r.window >> (64 - n))
	used := min(r.valid, n)
	r.window <<= used
	r.valid -= used
	return value
}

// unary consumes repeated bits and the terminating opposite bit. xor is all
// ones for a run of ones, or zero for a run of zeros.
func (r *bitReader) unary(xor uint64) (uint32, bool) {
	var count uint32
	for {
		if r.valid == 0 {
			r.fill()
			if r.valid == 0 {
				return count, false
			}
		}
		prefix := uint32(bits.LeadingZeros64(r.window ^ xor))
		if prefix < r.valid {
			r.window <<= prefix + 1
			r.valid -= prefix + 1
			return count + prefix, true
		}
		count += r.valid
		r.window, r.valid = 0, 0
	}
}

const riceScale = 3
const maxRiceParameter = 80

type riceDecoder struct {
	bitReader
	parameter uint32
}

// A Golomb-Rice value has a unary quotient followed by the low k bits.
func (d *riceDecoder) value() (uint32, bool) {
	q, complete := d.unary(^uint64(0))
	k := d.parameter >> riceScale
	if !complete || q > (131070>>k) || d.remaining() < int(k) {
		return 0, false
	}
	v := (q << k) | d.readBits(k)
	switch {
	case q == 0:
		d.parameter -= min(d.parameter, 2)
	case q > 1:
		d.parameter = min(maxRiceParameter, d.parameter+q)
	}
	return v, true
}

func zigzag(code uint32) int16 {
	return int16(int32(code>>1) ^ -int32(code&1))
}

func rlgr1Decode(dst []int16, data []byte) []int16 {
	decodeCoefficients(dst, data, false)
	return dst
}

func rlgr3Decode(dst []int16, data []byte) []int16 {
	decodeCoefficients(dst, data, true)
	return dst
}

// RLGR1 and RLGR3 share the zero-run mode. In the other mode RLGR3 reads the
// sum of two folded coefficients, then the first summand.
func decodeCoefficients(dst []int16, data []byte, pairs bool) (nonzero bool) {
	clear(dst)
	wire := riceDecoder{bitReader: bitReader{data: data}, parameter: 8}
	var runParameter uint32 = 8
	for len(dst) != 0 {
		k := runParameter >> riceScale
		if k != 0 {
			quotient, complete := wire.unary(0)
			if !complete {
				return
			}
			var skip int
			for range quotient {
				skip += 1 << k
				if skip >= len(dst) {
					return
				}
				runParameter = min(maxRiceParameter, runParameter+4)
				k = runParameter >> riceScale
			}
			if wire.remaining() < int(k)+1 {
				return
			}
			skip += int(wire.readBits(k))
			if skip >= len(dst) {
				return
			}
			negative := wire.readBit() != 0
			code, ok := wire.value()
			if !ok || code >= 32768 || !negative && code == 32767 {
				return
			}
			number := int32(code) + 1
			if negative {
				number = -number
			}
			nonzero = true
			dst[skip] = int16(number)
			dst = dst[skip+1:]
			runParameter -= min(runParameter, 6)
			continue
		}

		value, ok := wire.value()
		if !ok {
			return
		}
		if !pairs {
			if value > 65535 {
				return
			}
			if value == 0 {
				runParameter += 3
			} else {
				runParameter -= min(runParameter, 3)
			}
			nonzero = nonzero || value != 0
			dst[0] = zigzag(value)
			dst = dst[1:]
			continue
		}
		num := uint32(bits.Len32(value))
		if wire.remaining() < int(num) {
			return
		}
		first := wire.readBits(num)
		second := value - first
		if first > 65535 || second > 65535 {
			return
		}
		if value == 0 {
			runParameter += 6
		} else if first != 0 && second != 0 {
			runParameter -= min(runParameter, 6)
		}
		nonzero = nonzero || value != 0
		dst[0] = zigzag(first)
		if len(dst) > 1 {
			dst[1] = zigzag(second)
		}
		dst = dst[min(2, len(dst)):]
	}
	return
}
