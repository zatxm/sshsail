package rfx

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"slices"
)

const (
	cavideoChannels   = 0xccc2
	cavideoContext    = 0xccc3
	cavideoFrameBegin = 0xccc4
	cavideoFrameEnd   = 0xccc5
	cavideoRegion     = 0xccc6
	cavideoExtension  = 0xccc7
	cavideoRegionID   = 0xcac1
	cavideoTilesetID  = 0xcac2
	cavideoTileID     = 0xcac3
	rfxRLGR1          = 1
	rfxRLGR3          = 4
)

const tilePixels = tileSize * tileSize

// RemoteFXDecoder reads MS-RDPRFX CAVIDEO blocks. Header parameters carry over
// between messages. The coefficient and pixel buffers hold only one tile.
type RemoteFXDecoder struct {
	frame   image.Rectangle
	entropy uint16
	updates []image.Rectangle
	planes  []int16
	scratch []int16
	pixels  []byte
}

func NewRemoteFXDecoder(_ *slog.Logger) *RemoteFXDecoder {
	return &RemoteFXDecoder{}
}

type emitTile func(x, y, w, h int, pixels []byte, stride int)

// rfxBlock consumes one TS_RFX_BLOCKT and confines its body to the declared span.
func rfxBlock(stream []byte) (id uint16, body, remaining []byte, err error) {
	if len(stream) < 6 {
		return 0, nil, nil, errors.New("rfx: incomplete block header")
	}
	id = binary.LittleEndian.Uint16(stream)
	n := binary.LittleEndian.Uint32(stream[2:])
	if n < 6 || uint64(n) > uint64(len(stream)) {
		return id, nil, nil, fmt.Errorf("rfx: invalid block 0x%04x length %d", id, n)
	}
	return id, stream[6:n], stream[n:], nil
}

// Decode emits only the portions of decoded tiles inside the update region.
// The callback borrows its pixel slice until the next tile is decoded.
func (d *RemoteFXDecoder) Decode(stream []byte, emit func(x, y, w, h int, pixels []byte, stride int)) error {
	d.updates = d.updates[:0]
	for len(stream) != 0 {
		id, body, left, err := rfxBlock(stream)
		if err != nil {
			return err
		}
		stream = left
		switch id {
		case cavideoChannels:
			if len(body) < 6 || body[0] == 0 {
				return errors.New("rfx: channel dimensions missing")
			}
			d.frame = image.Rect(0, 0, int(binary.LittleEndian.Uint16(body[2:])), int(binary.LittleEndian.Uint16(body[4:])))
		case cavideoContext:
			if len(body) < 7 || binary.LittleEndian.Uint16(body[3:]) != tileSize {
				return errors.New("rfx: unsupported context tile size")
			}
			entropy := (binary.LittleEndian.Uint16(body[5:]) >> 9) & 15
			if entropy != rfxRLGR1 && entropy != rfxRLGR3 {
				return fmt.Errorf("rfx: unsupported entropy mode %d", entropy)
			}
			d.entropy = entropy
		case cavideoFrameBegin, cavideoFrameEnd:
			d.updates = d.updates[:0]
		case cavideoRegion:
			if err := d.readRegion(body); err != nil {
				return err
			}
		case cavideoExtension:
			if err := d.readTiles(body, emit); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *RemoteFXDecoder) readRegion(body []byte) error {
	if len(body) < 9 {
		return errors.New("rfx: incomplete region")
	}
	n := int(binary.LittleEndian.Uint16(body[3:]))
	region, tail := body[5:], 5+n*8
	if tail+4 > len(body) || binary.LittleEndian.Uint16(body[tail:]) != cavideoRegionID {
		return errors.New("rfx: invalid update region")
	}
	d.updates = d.updates[:0]
	if n == 0 && !d.frame.Empty() {
		d.updates = append(d.updates, d.frame)
		return nil
	}

	d.updates = slices.Grow(d.updates, n)
	for range n {
		x := int(binary.LittleEndian.Uint16(region))
		y := int(binary.LittleEndian.Uint16(region[2:]))
		width := int(binary.LittleEndian.Uint16(region[4:]))
		height := int(binary.LittleEndian.Uint16(region[6:]))
		d.updates = append(d.updates, image.Rect(x, y, x+width, y+height))
		region = region[8:]
	}
	return nil
}

func (d *RemoteFXDecoder) readTiles(body []byte, emit emitTile) error {
	if len(body) < 16 || binary.LittleEndian.Uint16(body[2:]) != cavideoTilesetID {
		return errors.New("rfx: invalid tileset header")
	}
	n := int(binary.LittleEndian.Uint16(body[10:]))
	if n == 0 {
		// An idle frame can have an empty tileset.
		return nil
	}
	tableBytes := int(body[8]) * 5
	payload := body[16:]
	if tableBytes == 0 || tableBytes > 75 || tableBytes > len(payload) {
		return errors.New("rfx: invalid tileset quantizers")
	}
	tables := payload[:tableBytes]
	payload = payload[tableBytes:]
	// Some encoders count an extra block header in tilesDataSize. Use the
	// available bytes and check every tile's own declared length.
	tileBytes := binary.LittleEndian.Uint32(body[12:])
	if uint64(tileBytes) < uint64(len(payload)) {
		payload = payload[:tileBytes]
	}
	mode := (binary.LittleEndian.Uint16(body[6:]) >> 10) & 15
	if mode == 0 {
		mode = d.entropy
	}
	if mode != rfxRLGR1 && mode != rfxRLGR3 {
		return fmt.Errorf("rfx: invalid tileset entropy mode %d", mode)
	}
	for i := range n {
		kind, tile, remaining, err := rfxBlock(payload)
		if err != nil {
			return fmt.Errorf("rfx: tile %d: %w", i, err)
		}
		if kind != cavideoTileID {
			return fmt.Errorf("rfx: unexpected tile block 0x%04x", kind)
		}
		if err := d.drawTile(tile, tables, mode, emit); err != nil {
			return err
		}
		payload = remaining
	}
	return nil
}

func (d *RemoteFXDecoder) drawTile(tile, tables []byte, mode uint16, emit emitTile) error {
	if len(tile) < 13 {
		return errors.New("rfx: incomplete tile")
	}
	payload := tile[13:]
	var encoded [3][]byte
	var quantizers [3][]byte
	for i := range encoded {
		length := int(binary.LittleEndian.Uint16(tile[7+2*i:]))
		table := int(tile[i]) * 5
		if length > len(payload) || table+5 > len(tables) {
			return errors.New("rfx: invalid tile component")
		}
		encoded[i], payload = payload[:length], payload[length:]
		quantizers[i] = tables[table : table+5]
	}
	x := tileSize * int(binary.LittleEndian.Uint16(tile[3:]))
	y := tileSize * int(binary.LittleEndian.Uint16(tile[5:]))
	bounds := image.Rect(x, y, x+tileSize, y+tileSize)
	rendered := false
	for _, update := range d.updates {
		part := bounds.Intersect(update)
		if part.Empty() {
			continue
		}
		if !rendered {
			d.reconstructTile(encoded, quantizers, mode)
			rendered = true
		}
		start := ((part.Min.Y-y)*tileSize + part.Min.X - x) * 4
		emit(part.Min.X, part.Min.Y, part.Dx(), part.Dy(), d.pixels[start:], tileSize*4)
	}
	return nil
}

// TS_RFX_CODEC_QUANT transmits the ten exponents in this subband order.
var quantizedBands = [...]struct{ offset, size int }{
	{offLL3, 64}, {offLH3, 64}, {offHL3, 64}, {offHH3, 64},
	{offLH2, 256}, {offHL2, 256}, {offHH2, 256},
	{offLH1, 1024}, {offHL1, 1024}, {offHH1, 1024},
}

func (d *RemoteFXDecoder) reconstructTile(encoded, quants [3][]byte, mode uint16) {
	if d.planes == nil {
		work := make([]int16, 4*tilePixels)
		d.planes, d.scratch = work[:3*tilePixels], work[3*tilePixels:]
		d.pixels = make([]byte, 4*tilePixels)
	}
	for i, stream := range encoded {
		plane := d.planes[i*tilePixels:][:tilePixels]
		decodeCoefficients(plane, stream, mode == rfxRLGR3)
		differentialDecode(plane[offLL3:], 64)
		for index, band := range quantizedBands {
			packed := quants[i][index/2]
			shift := (packed >> uint(4*(index%2))) & 15
			if shift > 1 {
				values := plane[band.offset:][:band.size]
				for j := range values {
					values[j] <<= shift - 1
				}
			}
		}
		inverseDWT(plane, d.scratch)
	}
	y, cb, cr := d.planes[:tilePixels], d.planes[tilePixels:2*tilePixels], d.planes[2*tilePixels:]
	ycbcrToRGBA(d.pixels, y, cb, cr)
}
