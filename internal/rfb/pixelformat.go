package rfb

import "encoding/binary"

type PixelFormat uint8

const (
	Pixel32 PixelFormat = iota
	Pixel16
	Pixel8
)

type colorField struct {
	mask  uint16
	shift byte
}
type pixelLayout struct {
	bytes, depth byte
	fields       [3]colorField
}

var formats = [...]pixelLayout{
	{4, 24, [3]colorField{{255, 16}, {255, 8}, {255, 0}}},
	{2, 16, [3]colorField{{31, 11}, {63, 5}, {31, 0}}},
	{1, 8, [3]colorField{{7, 0}, {7, 3}, {3, 6}}},
}

func (f PixelFormat) layout() pixelLayout {
	if int(f) >= len(formats) {
		return formats[Pixel32]
	}
	return formats[f]
}
func (f PixelFormat) size() int           { return int(f.layout().bytes) }
func (f PixelFormat) compressedSize() int { return min(3, f.size()) }
func (f PixelFormat) pack() []byte {
	layout := f.layout()
	p := make([]byte, 20, 64)
	p[4], p[5], p[7] = 8*layout.bytes, layout.depth, 1
	for i, ch := range layout.fields {
		binary.BigEndian.PutUint16(p[8+2*i:], ch.mask)
		p[14+i] = ch.shift
	}
	return p
}
func makeRamp(mask uint16) (v [64]byte) {
	for i := uint16(0); i <= mask; i++ {
		v[i] = byte((i*255 + mask/2) / mask)
	}
	return v
}

var scale2, scale3, scale5, scale6 = makeRamp(3), makeRamp(7), makeRamp(31), makeRamp(63)

var color8 = func() (table [256]uint32) {
	for i := range table {
		table[i] = uint32(scale2[i>>6]) | uint32(scale3[(i>>3)&7])<<8 | uint32(scale3[i&7])<<16
	}
	return table
}()

func color16(pixel uint16) uint32 {
	return uint32(scale5[pixel&31]) | uint32(scale6[(pixel>>5)&63])<<8 | uint32(scale5[pixel>>11])<<16
}

func (f PixelFormat) color(b []byte) (out [4]byte) {
	switch f {
	case Pixel16:
		binary.LittleEndian.PutUint32(out[:], color16(binary.LittleEndian.Uint16(b)))
	case Pixel8:
		binary.LittleEndian.PutUint32(out[:], color8[b[0]])
	default:
		copy(out[:3], b)
	}
	return out
}

// Widen from low to high only when source and destination do not overlap.
func (f PixelFormat) expand(dst, src []byte) {
	switch f {
	case Pixel8:
		for i, pixel := range src {
			binary.LittleEndian.PutUint32(dst[4*i:], color8[pixel])
		}
	case Pixel16:
		for i := range len(src) / 2 {
			pixel := binary.LittleEndian.Uint16(src[2*i:])
			binary.LittleEndian.PutUint32(dst[4*i:], color16(pixel))
		}
	}
}
