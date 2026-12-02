package clearcodec

import (
	"encoding/binary"
	"fmt"
	"math/bits"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/nscodec"
)

func (d *Decoder) paintSubcodecs(dst []byte, width, height int, stream []byte) error {
	stride := width * 4
	for len(stream) != 0 {
		if len(stream) < 13 {
			return errTruncated
		}
		x := int(binary.LittleEndian.Uint16(stream))
		y := int(binary.LittleEndian.Uint16(stream[2:]))
		w := int(binary.LittleEndian.Uint16(stream[4:]))
		h := int(binary.LittleEndian.Uint16(stream[6:]))
		n := binary.LittleEndian.Uint32(stream[8:])
		kind := stream[12]
		stream = stream[13:]
		if uint64(n) > uint64(len(stream)) {
			return errTruncated
		}
		if w < 1 || h < 1 || x+w > width || y+h > height {
			return errBounds
		}
		bitmap := stream[:n]
		stream = stream[n:]
		rect := dst[y*stride+x*4:]
		switch kind {
		case 0:
			if len(bitmap) != w*h*3 {
				return errTruncated
			}
			for row := range h {
				line := rect[row*stride : row*stride+w*4]
				for col := range w {
					rgba := color(bitmap[col*3:])
					copy(line[col*4:], rgba[:])
				}
				bitmap = bitmap[w*3:]
			}
		case 1:
			var err error
			d.nscPixels, d.nscScratch, err = nscodec.Decompress(d.nscPixels[:0], d.nscScratch, w, h, bitmap, d.log)
			if err != nil {
				return fmt.Errorf("clearcodec: NSCodec: %w", err)
			}
			for row := range h {
				copy(rect[row*stride:], d.nscPixels[row*w*4:(row+1)*w*4])
			}
		case 2:
			if err := paintPalette(rect, stride, w, h, bitmap); err != nil {
				return err
			}
		default:
			// An unknown subcodec leaves the earlier layers visible.
		}
	}
	return nil
}

func paintPalette(dst []byte, stride, width, height int, stream []byte) error {
	if len(stream) == 0 {
		return errTruncated
	}
	count := int(stream[0])
	if count < 1 || count > 127 || len(stream) < 1+3*count {
		return errBounds
	}
	palette := stream[1 : 1+3*count]
	stream = stream[1+3*count:]
	indexBits := max(1, bits.Len(uint(count-1)))
	mask := byte(1<<indexBits) - 1
	remaining := width * height
	rowLeft := width

	for len(stream) != 0 {
		end := int(stream[0] & mask)
		depth := int(stream[0] >> indexBits)
		start := end - depth
		repeat, rest, err := runLength(stream[1:])
		if err != nil {
			return err
		}
		if start < 0 || end >= count || uint64(repeat)+uint64(depth)+1 > uint64(remaining) {
			return errBounds
		}
		stream = rest
		remaining -= int(repeat) + depth + 1
		rgba := color(palette[start*3:])
		for run := int(repeat) + 1; run > 0; {
			span := min(run, rowLeft)
			paintRun(dst[:span*4], rgba)
			dst, rowLeft = nextPixels(dst, span, rowLeft, width, stride)
			run -= span
		}
		for i := start + 1; i <= end; i++ {
			pixel := color(palette[i*3:])
			copy(dst, pixel[:])
			dst, rowLeft = nextPixels(dst, 1, rowLeft, width, stride)
		}
	}
	if remaining != 0 {
		return errTruncated
	}
	return nil
}

func nextPixels(dst []byte, n, rowLeft, width, stride int) ([]byte, int) {
	rowLeft -= n
	offset := n * 4
	if rowLeft == 0 {
		offset += stride - width*4
		rowLeft = width
	}
	return dst[min(offset, len(dst)):], rowLeft
}
