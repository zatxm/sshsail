// Package pointer decodes the cursor updates in MS-RDPBCGR.
package pointer

import (
	"encoding/binary"
	"errors"
	"log/slog"
)

const (
	UpdatePtrNull     byte = 0x05
	UpdatePtrDefault  byte = 0x06
	UpdatePtrPosition byte = 0x08
	UpdatePtrColor    byte = 0x09
	UpdatePtrCached   byte = 0x0a
	UpdatePtrNew      byte = 0x0b
	UpdatePtrLarge    byte = 0x0c
)

const (
	MsgPtrPosition uint16 = 1
	MsgPtrSystem   uint16 = 3
	MsgPtrColor    uint16 = 6
	MsgPtrNew      uint16 = 7
	MsgPtrCached   uint16 = 8
	MsgPtrLarge    uint16 = 9

	SystemPtrNull    uint32 = 0
	SystemPtrDefault uint32 = 0x7f00
)

var (
	errShort = errors.New("incomplete RDP pointer")
	errShape = errors.New("unsupported RDP pointer geometry or pixel depth")
	errMask  = errors.New("invalid RDP pointer mask length")
)

type PointerUpdate struct {
	CacheIndex         uint16
	HotSpotX, HotSpotY uint16
	Width, Height      uint16
	Data               []byte // Top-down RGBA.
}

func DecodeSystem(data []byte) (uint32, error) {
	if len(data) < 4 {
		return 0, errShort
	}
	return binary.LittleEndian.Uint32(data), nil
}

func DecodeCached(data []byte) (uint16, error) {
	if len(data) < 2 {
		return 0, errShort
	}
	return binary.LittleEndian.Uint16(data), nil
}

func DecodeColorPointer(_ *slog.Logger, buf, data []byte) (PointerUpdate, []byte, error) {
	return decodeShape(buf, data, 24, false)
}

func DecodeNewPointer(_ *slog.Logger, buf, data []byte) (PointerUpdate, []byte, error) {
	return decodeWithDepth(buf, data, false)
}

func DecodeLargePointer(_ *slog.Logger, buf, data []byte) (PointerUpdate, []byte, error) {
	return decodeWithDepth(buf, data, true)
}

func decodeWithDepth(buf, data []byte, large bool) (PointerUpdate, []byte, error) {
	if len(data) < 2 {
		return PointerUpdate{}, buf, errShort
	}
	return decodeShape(buf, data[2:], int(binary.LittleEndian.Uint16(data)), large)
}

func decodeShape(buf, data []byte, depth int, large bool) (PointerUpdate, []byte, error) {
	header, limit := 14, 96
	if large {
		header, limit = 18, 384
	}
	if len(data) < header {
		return PointerUpdate{}, buf, errShort
	}

	width := int(binary.LittleEndian.Uint16(data[6:]))
	height := int(binary.LittleEndian.Uint16(data[8:]))
	if width == 0 || width > limit || height == 0 || height > limit {
		return PointerUpdate{}, buf, errShape
	}
	storageBits := depth
	switch depth {
	case 15:
		storageBits = 16
	case 1, 16, 24, 32:
	default:
		return PointerUpdate{}, buf, errShape
	}

	andBytes := uint32(binary.LittleEndian.Uint16(data[10:]))
	xorBytes := uint32(binary.LittleEndian.Uint16(data[12:]))
	if large {
		andBytes = binary.LittleEndian.Uint32(data[10:])
		xorBytes = binary.LittleEndian.Uint32(data[14:])
	}
	andStride := maskStride(width)
	xorStride := maskStride(width * storageBits)
	if xorBytes != uint32(xorStride*height) ||
		(andBytes != uint32(andStride*height) && !(andBytes == 0 && depth == 32)) {
		return PointerUpdate{}, buf, errMask
	}
	index := binary.LittleEndian.Uint16(data)
	hotX := min(binary.LittleEndian.Uint16(data[2:]), uint16(width-1))
	hotY := min(binary.LittleEndian.Uint16(data[4:]), uint16(height-1))
	data = data[header:]
	used := int(xorBytes + andBytes)
	if len(data) < used {
		return PointerUpdate{}, buf, errShort
	}
	xor, and := data[:xorBytes], data[xorBytes:used]
	size := width * height * 4
	if cap(buf) < size {
		buf = make([]byte, size)
	}
	buf = buf[:size]
	decodePixels(buf, width, height, depth, xorStride, andStride, xor, and)
	return PointerUpdate{
		CacheIndex: index,
		HotSpotX:   hotX,
		HotSpotY:   hotY,
		Width:      uint16(width),
		Height:     uint16(height),
		Data:       buf,
	}, buf, nil
}

func maskStride(bits int) int { return ((bits + 15) / 16) * 2 }

func decodePixels(dst []byte, width, height, depth, xorStride, andStride int, xor, and []byte) {
	trueAlpha := len(and) == 0
	if depth == 32 && !trueAlpha {
		for i := 3; i < len(xor); i += 4 {
			if xor[i] != 0 {
				trueAlpha = true
				break
			}
		}
	}
	inverted := false
	for y := range height {
		sourceY := height - 1 - y
		if depth == 1 {
			sourceY = y // Monochrome masks follow the on-screen row order.
		}
		source := xor[sourceY*xorStride : (sourceY+1)*xorStride]
		var mask []byte
		if len(and) != 0 {
			mask = and[sourceY*andStride : (sourceY+1)*andStride]
		}
		scanline := dst[y*width*4 : (y+1)*width*4]
		for x := range width {
			hidden := len(mask) != 0 && maskBit(mask, x)
			var r, g, b, a byte
			switch depth {
			case 1:
				if maskBit(source, x) {
					r, g, b = 255, 255, 255
				}
			case 15, 16:
				value := binary.LittleEndian.Uint16(source[2*x:])
				blue := byte(value & 31)
				b = spread5(blue)
				if depth == 15 {
					r, g = spread5(byte(value>>10)&31), spread5(byte(value>>5)&31)
				} else {
					green := byte(value>>5) & 63
					r, g = spread5(byte(value>>11)), green<<2|green>>4
				}
			case 24:
				b, g, r = source[x*3], source[x*3+1], source[x*3+2]
			case 32:
				b, g, r, a = source[x*4], source[x*4+1], source[x*4+2], source[x*4+3]
			}
			if trueAlpha {
				if hidden {
					a = 0
				}
			} else {
				switch {
				case !hidden:
					a = 255
				case r|g|b != 0:
					// Alpha 1 is a temporary marker for an XOR-with-desktop
					// pixel. This path contains only binary alpha.
					r, g, b, a = 0, 0, 0, 1
					inverted = true
				}
			}
			pixel := scanline[x*4 : x*4+4]
			pixel[0], pixel[1], pixel[2], pixel[3] = r, g, b, a
		}
	}
	if inverted {
		outlineInverted(dst, width, height)
	}
}

func maskBit(mask []byte, x int) bool { return mask[x/8]&(0x80>>(x%8)) != 0 }
func spread5(n byte) byte             { return n<<3 | n>>2 }

// A composited cursor cannot invert the desktop. Give these pixels a white
// outline so they stay visible against light and dark backgrounds.
func outlineInverted(dst []byte, width, height int) {
	for y := range height {
		for x := range width {
			a := (y*width+x)*4 + 3
			if dst[a] != 1 {
				continue
			}
			dst[a] = 255
			for yy := max(0, y-1); yy <= min(height-1, y+1); yy++ {
				for xx := max(0, x-1); xx <= min(width-1, x+1); xx++ {
					i := (yy*width + xx) * 4
					pixel := dst[i : i+4]
					if pixel[3] == 0 {
						pixel[0], pixel[1], pixel[2], pixel[3] = 255, 255, 255, 255
					}
				}
			}
		}
	}
}
