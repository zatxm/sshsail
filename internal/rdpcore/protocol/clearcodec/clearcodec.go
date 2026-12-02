// Package clearcodec decodes the MS-RDPEGFX 2.2.4.1 bitmap stream.
package clearcodec

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
)

const (
	glyphIndexFlag     = 1
	glyphHitFlag       = 2
	restartColumnsFlag = 4

	fullColumnSlots  = 1 << 15
	shortColumnSlots = 1 << 14
	glyphSlots       = 4000
	maxGlyphPixels   = 1024
	maxBandRows      = 52
	maxBitmapPixels  = (512 << 20) / 4 // RDP graphics surface budget
)

var (
	errTruncated = errors.New("clearcodec: incomplete bitmap")
	errBounds    = errors.New("clearcodec: invalid pixel bounds")
)

// Decoder owns the sequence and caches for one graphics connection.
type Decoder struct {
	log          *slog.Logger
	haveSequence bool
	nextSequence byte

	columns, shortColumns [][]byte
	columnNext, shortNext int
	glyphs                [][]byte
	nscPixels, nscScratch []byte
}

func New(log *slog.Logger) *Decoder {
	return &Decoder{log: log}
}

// ResetState lets a new graphics surface start its own sequence. Cache cursor
// resets are signaled separately in the ClearCodec stream.
func (d *Decoder) ResetState() {
	d.haveSequence = false
}

// Decompress returns top-down RGBA. It reuses dst when its capacity permits.
func (d *Decoder) Decompress(dst []byte, width, height int, stream []byte) ([]byte, error) {
	if width < 1 || height < 1 || width > 65535 || height > 65535 || width > maxBitmapPixels/height {
		return dst, errBounds
	}
	if len(stream) < 2 {
		return dst, errTruncated
	}
	flags, seq := stream[0], stream[1]
	body := stream[2:]
	outOfOrder := d.haveSequence && seq != d.nextSequence
	expected := d.nextSequence
	d.nextSequence, d.haveSequence = seq+1, true
	if flags&restartColumnsFlag != 0 {
		d.columnNext, d.shortNext = 0, 0
	}
	if outOfOrder && flags&restartColumnsFlag == 0 {
		return dst, fmt.Errorf("clearcodec: sequence %d, expected %d", seq, expected)
	}

	glyph := -1
	if flags&glyphIndexFlag != 0 {
		if len(body) < 2 {
			return dst, errTruncated
		}
		glyph = int(binary.LittleEndian.Uint16(body))
		body = body[2:]
		if glyph >= glyphSlots || width*height > maxGlyphPixels {
			return dst, errBounds
		}
	}
	size := width * height * 4
	if flags&glyphHitFlag != 0 {
		if glyph < 0 || len(body) != 0 || len(d.glyphs) == 0 || len(d.glyphs[glyph]) != size {
			return dst, errors.New("clearcodec: invalid glyph cache reference")
		}
		dst = buffer(dst, size)
		copy(dst, d.glyphs[glyph])
		return dst, nil
	}

	layers, err := compositeLayers(body)
	if err != nil {
		return dst, err
	}
	dst = buffer(dst, size)
	clear(dst)
	if err := paintResidual(dst, layers[0]); err != nil {
		return dst, err
	}
	if err := d.paintBands(dst, width, height, layers[1]); err != nil {
		return dst, err
	}
	if err := d.paintSubcodecs(dst, width, height, layers[2]); err != nil {
		return dst, err
	}
	if glyph >= 0 {
		if d.glyphs == nil {
			d.glyphs = make([][]byte, glyphSlots)
		}
		slot := buffer(d.glyphs[glyph], size)
		copy(slot, dst)
		d.glyphs[glyph] = slot
	}
	return dst, nil
}

func compositeLayers(body []byte) ([3][]byte, error) {
	var layers [3][]byte
	if len(body) < 12 {
		return layers, errTruncated
	}
	header, payload := body[:12], body[12:]
	for i := range layers {
		count := binary.LittleEndian.Uint32(header[i*4:])
		if uint64(count) > uint64(len(payload)) {
			return layers, errTruncated
		}
		layers[i], payload = payload[:count], payload[count:]
	}
	return layers, nil
}

func buffer(dst []byte, n int) []byte {
	if cap(dst) < n {
		return make([]byte, n)
	}
	return dst[:n]
}

func color(p []byte) [4]byte { return [4]byte{p[2], p[1], p[0], 255} }

func paintRun(dst []byte, rgba [4]byte) {
	if len(dst) == 0 {
		return
	}
	copy(dst, rgba[:])
	// Doubling fills long runs using the same bulk copy as a scanline.
	for painted := 4; painted < len(dst); {
		painted += copy(dst[painted:], dst[:painted])
	}
}

func runLength(stream []byte) (uint32, []byte, error) {
	if len(stream) == 0 {
		return 0, nil, errTruncated
	}
	if stream[0] < 255 {
		return uint32(stream[0]), stream[1:], nil
	}
	if len(stream) < 3 {
		return 0, nil, errTruncated
	}
	if short := binary.LittleEndian.Uint16(stream[1:]); short != 65535 {
		return uint32(short), stream[3:], nil
	}
	if len(stream) < 7 {
		return 0, nil, errTruncated
	}
	return binary.LittleEndian.Uint32(stream[3:]), stream[7:], nil
}

func paintResidual(dst, stream []byte) error {
	for len(stream) != 0 {
		if len(stream) < 4 {
			return errTruncated
		}
		pixel := color(stream)
		count, rest, err := runLength(stream[3:])
		if err != nil {
			return err
		}
		if count == 0 || uint64(count) > uint64(len(dst)/4) {
			return errBounds
		}
		paintRun(dst[:int(count)*4], pixel)
		dst, stream = dst[int(count)*4:], rest
	}
	return nil
}
