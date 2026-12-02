// Package nscodec decodes the RDP bitmap stream defined by MS-RDPNSC 2.2.2.
package nscodec

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
)

// CodecGUID identifies NSCodec in the Bitmap Codecs Capability Set.
var CodecGUID = [16]byte{0xb9, 0x1b, 0x8d, 0xca, 0x0f, 0x00, 0x4f, 0x15, 0x58, 0x9f, 0xae, 0x2d, 0x1a, 0x87, 0xe2, 0xd6}

const (
	headerBytes    = 20
	maxPixels      = 16 << 20
	parallelPixels = 1 << 20
)

var errPlaneRLE = errors.New("invalid run-length encoding")

// Decompress produces RGBA in wire row order. It borrows the input for raw
// planes and uses scratch only for planes that actually need expansion.
func Decompress(dst, scratch []byte, width, height int, stream []byte, _ *slog.Logger) ([]byte, []byte, error) {
	if width <= 0 || height <= 0 || width > maxPixels/height {
		return dst, scratch, errors.New("nscodec: dimensions out of range")
	}
	if len(stream) < headerBytes {
		return dst, scratch, errors.New("nscodec: incomplete bitmap header")
	}
	loss, subsample := stream[16], stream[17]
	if loss < 1 || loss > 7 || subsample > 1 {
		return dst, scratch, errors.New("nscodec: invalid color parameters")
	}

	lumaStride, chromaStride, chromaRows := width, width, height
	if subsample != 0 {
		lumaStride = (width + 7) &^ 7
		chromaStride = lumaStride / 2
		chromaRows = (height + 1) / 2
	}
	pixels := width * height
	chromaSize := chromaStride * chromaRows
	expanded := [...]int{lumaStride * height, chromaSize, chromaSize, pixels}
	var planes [4][]byte
	var compressed [4]bool
	body := stream[headerBytes:]
	need := 0
	for i, size := range expanded {
		count := binary.LittleEndian.Uint32(stream[4*i:])
		if uint64(count) > uint64(len(body)) || uint64(count) > uint64(size) {
			return dst, scratch, fmt.Errorf("nscodec: invalid length for plane %d", i)
		}
		if i == 3 && count == 0 {
			break
		}
		n := int(count)
		planes[i], body = body[:n], body[n:]
		if n != size {
			if n < 4 {
				return dst, scratch, fmt.Errorf("nscodec: incomplete RLE for plane %d", i)
			}
			compressed[i] = true
			need += size
		}
	}

	scratch = resize(scratch, need)
	work := scratch
	for i, size := range expanded {
		if compressed[i] {
			plane := work[:size]
			work = work[size:]
			if err := expandPlane(plane, planes[i]); err != nil {
				return dst, scratch, fmt.Errorf("nscodec: plane %d: %w", i, err)
			}
			planes[i] = plane
		}
	}

	dst = resize(dst, pixels*4)
	compose := func(first, last int) {
		for y := first; y < last; y++ {
			pos := y * width
			lumaOff := y * lumaStride
			chromaOff := (y >> subsample) * chromaStride
			rgba := dst[pos*4 : (pos+width)*4]
			luma := planes[0][lumaOff : lumaOff+width]
			co := planes[1][chromaOff : chromaOff+chromaStride]
			cg := planes[2][chromaOff : chromaOff+chromaStride]
			opacity := planes[3]
			if opacity != nil {
				opacity = opacity[pos : pos+width]
			}
			for x, yValue := range luma {
				c := x >> subsample
				halfCo := int(int8(co[c] << (loss - 1)))
				halfCg := int(int8(cg[c] << (loss - 1)))
				baseline := int(yValue) - halfCg
				a := byte(255)
				if opacity != nil {
					a = opacity[x]
				}
				pixel := rgba[x*4 : x*4+4]
				pixel[0], pixel[1], pixel[2], pixel[3] = clamp(baseline+halfCo), clamp(int(yValue)+halfCg), clamp(baseline-halfCo), a
			}
		}
	}
	workers := min(runtime.GOMAXPROCS(0), height, 8)
	if pixels < parallelPixels || workers <= 1 {
		compose(0, height)
	} else {
		var wg sync.WaitGroup
		for worker := range workers {
			wg.Go(func() { compose(height*worker/workers, height*(worker+1)/workers) })
		}
		wg.Wait()
	}
	return dst, scratch, nil
}

func expandPlane(dst, raw []byte) error {
	end := len(dst) - 4
	tail := len(raw) - 4
	segments := raw[:tail]
	written := 0
	for len(segments) > 0 {
		value := segments[0]
		segments = segments[1:]
		count := uint32(1)
		if len(segments) > 0 && segments[0] == value {
			if len(segments) < 2 {
				return errPlaneRLE
			}
			factor := segments[1]
			segments = segments[2:]
			count = uint32(factor) + 2
			if factor == 255 {
				if len(segments) < 4 {
					return errPlaneRLE
				}
				count = binary.LittleEndian.Uint32(segments)
				segments = segments[4:]
				if count < 2 {
					return errPlaneRLE
				}
			}
		}
		if count > uint32(end-written) {
			return errPlaneRLE
		}
		run := dst[written : written+int(count)]
		run[0] = value
		for filled := 1; filled < len(run); filled *= 2 {
			copy(run[filled:], run[:filled])
		}
		written += int(count)
	}
	if written != end {
		return errPlaneRLE
	}
	copy(dst[end:], raw[tail:])
	return nil
}

func resize(buf []byte, size int) []byte {
	if cap(buf) < size {
		return make([]byte, size)
	}
	return buf[:size]
}

func clamp(n int) byte { return byte(min(255, max(0, n))) }
