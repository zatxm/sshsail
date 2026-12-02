// Package caps handles the capability sets negotiated by RDP Demand Active
// and Confirm Active. Wire identifiers are defined in MS-RDPBCGR 2.2.7.
package caps

import (
	"encoding/binary"
	"log/slog"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/nscodec"
)

const (
	TypeGeneral          uint16 = 1
	TypeBitmap           uint16 = 2
	TypeOrder            uint16 = 3
	TypeControl          uint16 = 5
	TypeActivation       uint16 = 7
	TypePointer          uint16 = 8
	TypeShare            uint16 = 9
	TypeColorCache       uint16 = 10
	TypeSound            uint16 = 12
	TypeInput            uint16 = 13
	TypeFont             uint16 = 14
	TypeBrush            uint16 = 15
	TypeGlyphCache       uint16 = 16
	TypeBitmapCacheV2    uint16 = 19
	TypeVirtualChannel   uint16 = 20
	TypeCompDesk         uint16 = 25
	TypeMultifragUpdate  uint16 = 26
	TypeLargePointer     uint16 = 27
	TypeSurfaceCommands  uint16 = 28
	TypeBitmapCodecs     uint16 = 29
	TypeFrameAcknowledge uint16 = 30
)

type CapabilitySet struct {
	Type    uint16
	Payload []byte
}

// BuildConfirmCapabilities advertises the paths supported by the client.
// Optional surface operations depend on both the graphics profile and the peer.
func BuildConfirmCapabilities(width, height, depth uint16, gfx bool, peer uint32, beeps bool) ([]byte, uint16) {
	wire := make([]byte, 0, 512)
	var count uint16
	section := func(id uint16, payloadSize int) []byte {
		count++
		wire = binary.LittleEndian.AppendUint16(wire, id)
		wire = binary.LittleEndian.AppendUint16(wire, uint16(payloadSize+4))
		start := len(wire)
		wire = append(wire, make([]byte, payloadSize)...)
		return wire[start:]
	}
	optional := func(id uint16) bool { return peer&(1<<id) != 0 }
	u16, u32 := binary.LittleEndian.PutUint16, binary.LittleEndian.PutUint32

	general := section(TypeGeneral, 20)
	for i, value := range [...]uint16{1, 3, 0x0200, 0, 0, 0x040d} {
		u16(general[i*2:], value)
	}

	bitmap := section(TypeBitmap, 24)
	for i, value := range [...]uint16{depth, 1, 1, 1, width, height, 0, 1, 1, 0, 1} {
		u16(bitmap[i*2:], value)
	}

	orders := section(TypeOrder, 84)
	u16(orders[20:], 1) // save bitmap x granularity
	u16(orders[22:], 20)
	u16(orders[26:], 1) // maximum order level
	u16(orders[30:], 0x002a)
	for _, id := range [...]byte{0, 1, 2, 3, 4, 8, 10, 11, 19, 20, 21, 22, 24, 25, 26, 27} {
		orders[32+id] = 1
	}
	u32(orders[72:], 230400)
	u16(orders[80:], 1252)

	bitmapCache := section(TypeBitmapCacheV2, 36)
	bitmapCache[3] = 3
	for i, cells := range [...]uint32{120, 120, 336} {
		u32(bitmapCache[4+4*i:], cells)
	}

	pointer := section(TypePointer, 6)
	u16(pointer, 1)
	u16(pointer[2:], 20)
	u16(pointer[4:], 20)

	input := section(TypeInput, 84)
	u16(input, 1) // scancode input
	u32(input[4:], 0x0409)
	u32(input[8:], 4)
	u32(input[16:], 12)

	u32(section(TypeBrush, 4), 1)
	glyphs := section(TypeGlyphCache, 48)
	for i, maxCell := range [...]uint16{4, 4, 8, 8, 16, 32, 64, 128, 256, 2048} {
		entries := uint16(254)
		if i == 9 {
			entries = 64
		}
		u16(glyphs[4*i:], entries)
		u16(glyphs[4*i+2:], maxCell)
	}
	u16(glyphs[40:], 256)
	u16(glyphs[42:], 256)
	u16(glyphs[44:], 2)

	u32(section(TypeVirtualChannel, 4), 1)
	sound := section(TypeSound, 4)
	if beeps {
		u16(sound, 1)
	}
	control := section(TypeControl, 8)
	u16(control[4:], 2)
	u16(control[6:], 2)
	section(TypeActivation, 8)
	section(TypeShare, 4)
	u16(section(TypeColorCache, 4), 6)
	u16(section(TypeFont, 4), 1)

	if optional(TypeMultifragUpdate) {
		u32(section(TypeMultifragUpdate, 4), 3<<20)
	}
	if optional(TypeLargePointer) {
		u16(section(TypeLargePointer, 2), 1)
	}
	if optional(TypeCompDesk) {
		u16(section(TypeCompDesk, 2), 1)
	}
	if gfx {
		if optional(TypeSurfaceCommands) {
			u32(section(TypeSurfaceCommands, 8), 0x52)
		}
		if optional(TypeBitmapCodecs) {
			codecs := section(TypeBitmapCodecs, 23)
			codecs[0] = 1
			copy(codecs[1:], nscodec.CodecGUID[:])
			codecs[17] = 1 // NSCodec ID
			u16(codecs[18:], 3)
			copy(codecs[20:], []byte{1, 1, 3})
		}
		if optional(TypeFrameAcknowledge) {
			u32(section(TypeFrameAcknowledge, 4), 32)
		}
	}
	return wire, count
}

// DecodeCapabilitySets returns the complete prefix advertised by the peer.
// Size the allocation from bytes actually received instead of the advertised count.
func DecodeCapabilitySets(_ *slog.Logger, data []byte, count uint16) ([]CapabilitySet, error) {
	limit := min(int(count), len(data)/4)
	parsed := make([]CapabilitySet, 0, limit)
	for range limit {
		if len(data) < 4 {
			break
		}
		size := int(binary.LittleEndian.Uint16(data[2:]))
		if size < 4 || size > len(data) {
			break
		}
		parsed = append(parsed, CapabilitySet{
			Type:    binary.LittleEndian.Uint16(data),
			Payload: data[4:size:size],
		})
		data = data[size:]
	}
	return parsed, nil
}
