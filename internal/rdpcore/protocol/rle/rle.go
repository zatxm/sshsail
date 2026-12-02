// Package rle decodes RDP bitmap compression.
package rle

import (
	"encoding/binary"
	"errors"
)

var (
	errBitmapSize   = errors.New("rdp bitmap RLE: invalid dimensions or pixel depth")
	errBitmapStream = errors.New("rdp bitmap RLE: invalid or incomplete pixel stream")
)

const (
	backgroundRun = iota
	foregroundRun
	maskedImage
	colorRun
	colorImage
	_
	newForegroundRun
	newForegroundImage
	ditherRun
	specialMask3
	specialMask5
	_
	_
	whitePixel
	blackPixel
)

func Decompress(width, height, bpp int, src []byte) ([]byte, error) {
	return DecompressInto(nil, width, height, bpp, src)
}

// DecompressInto writes packed pixels in bottom-up wire order into dst.
func DecompressInto(dst []byte, width, height, bpp int, src []byte) ([]byte, error) {
	if (bpp != 8 && bpp != 15 && bpp != 16 && bpp != 24) ||
		width <= 0 || height <= 0 || width > 7680 || height > 7680 {
		return nil, errBitmapSize
	}
	const maxPixelsInOrder = 2 * 65535
	pixels := width * height
	if len(src) < (pixels+maxPixelsInOrder-1)/maxPixelsInOrder {
		return nil, errBitmapStream
	}
	bytesPerPixel := (bpp + 7) / 8
	size := pixels * bytesPerPixel
	if cap(dst) < size {
		dst = make([]byte, size)
	} else {
		dst = dst[:size]
	}
	remaining := src
	stride := width * bytesPerPixel
	white := pixelBytes(1<<bpp - 1)
	fg := white
	firstRow, afterBackground := true, false
	for at := 0; at < size; {
		if len(remaining) == 0 {
			return nil, errBitmapStream
		}
		code, pixels, wire := nextOrder(remaining)
		if code == ditherRun {
			pixels *= 2
		}
		if pixels <= 0 || pixels > (size-at)/bytesPerPixel {
			return nil, errBitmapStream
		}
		if firstRow && at >= stride {
			firstRow, afterBackground = false, false
		}
		if code == newForegroundRun || code == newForegroundImage {
			if len(wire) < bytesPerPixel {
				return nil, errBitmapStream
			}
			copy(fg[:], wire[:bytesPerPixel])
			wire = wire[bytesPerPixel:]
			code -= newForegroundRun - foregroundRun
		}
		out := dst[at : at+pixels*bytesPerPixel]
		switch code {
		case colorImage:
			if len(wire) < len(out) {
				return nil, errBitmapStream
			}
			copy(out, wire[:len(out)])
			wire = wire[len(out):]
		case ditherRun, colorRun:
			seed := bytesPerPixel
			if code == ditherRun {
				seed *= 2
			}
			if len(wire) < seed {
				return nil, errBitmapStream
			}
			repeatPixels(out, wire[:seed])
			wire = wire[seed:]
		case blackPixel, whitePixel:
			if code == blackPixel {
				clear(out)
			} else {
				copy(out, white[:bytesPerPixel])
			}
		case backgroundRun:
			if firstRow {
				clear(out)
			} else {
				repeatPixels(out, dst[at-stride:at-stride+min(stride, len(out))])
			}
			if afterBackground {
				// The insertion becomes part of the preceding row for later
				// pixels in this run as well.
				for pos := 0; pos < len(out); pos += stride {
					if firstRow && pos > 0 {
						break
					}
					for i := 0; i < bytesPerPixel; i++ {
						out[pos+i] ^= fg[i]
					}
				}
			}
		case foregroundRun:
			if firstRow {
				repeatPixels(out, fg[:bytesPerPixel])
			} else {
				for i := range out {
					out[i] = dst[at-stride+i] ^ fg[i%bytesPerPixel]
				}
			}
		case maskedImage, specialMask3, specialMask5:
			masks := [1]byte{3}
			if code == specialMask5 {
				masks[0] = 5
			}
			mapBytes := masks[:]
			if code == maskedImage {
				n := (pixels + 7) / 8
				if len(wire) < n {
					return nil, errBitmapStream
				}
				mapBytes, wire = wire[:n], wire[n:]
			}
			for p := range pixels {
				for channel := range bytesPerPixel {
					i := p*bytesPerPixel + channel
					var value byte
					if !firstRow {
						value = dst[at-stride+i]
					}
					if mapBytes[p/8]&(1<<(p%8)) != 0 {
						value ^= fg[channel]
					}
					out[i] = value
				}
			}
		default:
			return nil, errBitmapStream
		}
		afterBackground = code == backgroundRun
		at += len(out)
		remaining = wire
	}
	if len(remaining) != 0 {
		return nil, errBitmapStream
	}
	return dst, nil
}

func nextOrder(src []byte) (code, count int, rest []byte) {
	lead := int(src[0])
	rest = src[1:]
	if lead >= 0xf0 {
		code = lead & 15
		switch code {
		case specialMask3, specialMask5:
			return code, 8, rest
		case whitePixel, blackPixel:
			return code, 1, rest
		}
		if len(rest) < 2 {
			return code, 0, nil
		}
		return code, int(binary.LittleEndian.Uint16(rest)), rest[2:]
	}
	code, count, extension := lead>>5, lead&31, 32
	if lead >= 0xc0 {
		code, count, extension = lead>>4-6, lead&15, 16
	}
	image := code == maskedImage || code == newForegroundImage
	if count == 0 {
		if len(rest) == 0 {
			return code, 0, nil
		}
		if image {
			extension = 1
		}
		return code, int(rest[0]) + extension, rest[1:]
	}
	if image {
		count *= 8
	}
	return code, count, rest
}

func pixelBytes(value int) [3]byte {
	return [3]byte{byte(value), byte(value >> 8), byte(value >> 16)}
}

func repeatPixels(out, seed []byte) {
	for n := copy(out, seed); n < len(out); {
		n += copy(out[n:], out[:n])
	}
}
