package orders

import "encoding/binary"

var HatchPatterns = makeHatches()

func makeHatches() (result [6][8]byte) {
	for row := range 8 {
		horizontal := byte(0)
		if row == 3 {
			horizontal = 0xff
		}
		forward, backward := byte(0x80>>row), byte(1<<row)
		for i, line := range [...]byte{horizontal, 0x08, forward, backward, horizontal | 0x08, forward | backward} {
			result[i][row] = line
		}
	}
	return result
}

type CachedBrush struct {
	Mono     bool
	MonoData [8]byte   // top-down, most significant bit first
	Data     [256]byte // RGBA pixels
}

type BrushCache struct {
	entries [64]*CachedBrush
}

func (c *BrushCache) Get(index uint8) *CachedBrush {
	if int(index) >= len(c.entries) {
		return nil
	}
	return c.entries[index]
}

func (c *BrushCache) Reset() { clear(c.entries[:]) }

// DecodeCacheBrush receives an 8x8 brush, either raw pixels or four colors
// with a two-bit index for each pixel (MS-RDPEGDI Cache Brush).
func DecodeCacheBrush(cache *BrushCache, wire []byte, screenDepth int, palette *[256][3]byte) {
	if len(wire) < 6 || int(wire[0]) >= len(cache.entries) || wire[2] != 8 || wire[3] != 8 {
		return
	}
	id, format, n := wire[0], wire[1], int(wire[5])
	wire = wire[6:]
	if n == 0 && format == 6 && len(wire) >= 256 {
		n = 256 // a full 32-bit brush takes 256 bytes
	}
	if n > len(wire) {
		return
	}
	data := wire[:n]
	var brush CachedBrush
	if format == 1 {
		if n != 8 {
			return
		}
		brush.Mono = true
		for i, v := range data {
			brush.MonoData[7-i] = v
		}
	} else {
		if format < 3 || format > 6 {
			return
		}
		width := int(format) - 2
		depth := width * 8
		if width == 2 && screenDepth == 15 {
			depth = 15
		}
		switch n {
		case 64 * width:
			for i := range 64 {
				pixel := brushPixel(data[i*width:], depth, palette)
				copy(brush.Data[i*4:], pixel[:])
			}
		case 16 + 4*width:
			var colours [4][4]byte
			for i := range colours {
				colours[i] = brushPixel(data[16+i*width:], depth, palette)
			}
			for i := range 64 {
				index := (data[i/4] >> (6 - 2*(i%4))) & 3
				copy(brush.Data[i*4:], colours[index][:])
			}
		default:
			return
		}
	}
	entry := cache.entries[id]
	if entry == nil {
		entry = new(CachedBrush)
		cache.entries[id] = entry
	}
	*entry = brush
}

func brushPixel(data []byte, depth int, palette *[256][3]byte) [4]byte {
	switch depth {
	case 8:
		r, g, b := ColourToRGBA(uint32(data[0]), 8, palette)
		return [4]byte{r, g, b, 255}
	case 15, 16:
		word := binary.LittleEndian.Uint16(data)
		r, g, b := ColourToRGBA(uint32(word), depth, nil)
		return [4]byte{r, g, b, 255}
	default:
		return [4]byte{data[2], data[1], data[0], 255}
	}
}
