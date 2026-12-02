package caps

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/nscodec"
)

func TestConfirmCapabilities(t *testing.T) {
	const bitmapCacheHostSupport = 18
	const peer = 1<<TypeLargePointer | 1<<TypeBitmapCodecs | 1<<TypeFrameAcknowledge | 1<<bitmapCacheHostSupport
	for _, gfx := range []bool{false, true} {
		wire, count := BuildConfirmCapabilities(1366, 768, 24, gfx, peer, gfx)
		list, err := DecodeCapabilitySets(nil, wire, count)
		if err != nil || len(list) != int(count) {
			t.Fatalf("decoded %d of %d capabilities: %v", len(list), count, err)
		}
		got := make(map[uint16][]byte)
		for _, section := range list {
			if _, duplicate := got[section.Type]; duplicate {
				t.Fatalf("duplicate capability %d", section.Type)
			}
			got[section.Type] = section.Payload
		}
		bmp := got[TypeBitmap]
		if len(bmp) != 24 || binary.LittleEndian.Uint16(bmp) != 24 ||
			binary.LittleEndian.Uint16(bmp[8:]) != 1366 || binary.LittleEndian.Uint16(bmp[10:]) != 768 {
			t.Fatalf("invalid bitmap capability %x", bmp)
		}
		sound := got[TypeSound]
		if len(sound) != 4 || (binary.LittleEndian.Uint16(sound) != 0) != gfx {
			t.Fatalf("invalid sound settings %x", sound)
		}
		if _, ok := got[TypeLargePointer]; !ok || got[bitmapCacheHostSupport] != nil {
			t.Fatalf("invalid optional capabilities")
		}
		codecs := got[TypeBitmapCodecs]
		if gfx {
			want := append([]byte{1}, nscodec.CodecGUID[:]...)
			want = append(want, 1, 3, 0, 1, 1, 3)
			if !bytes.Equal(codecs, want) || got[TypeFrameAcknowledge] == nil {
				t.Fatalf("invalid graphics capabilities: %x", codecs)
			}
		} else if codecs != nil || got[TypeFrameAcknowledge] != nil {
			t.Fatalf("included graphics capabilities while graphics are disabled")
		}
	}
}

func TestDecodeCapabilitiesKeepsCompletePrefix(t *testing.T) {
	for _, tail := range [][]byte{{1}, {2, 0, 3, 0}, {2, 0, 12, 0}} {
		data := append([]byte{1, 0, 5, 0, 0x25}, tail...)
		got, err := DecodeCapabilitySets(nil, data, 65535)
		if err != nil || len(got) != 1 || got[0].Type != 1 || !bytes.Equal(got[0].Payload, []byte{0x25}) {
			t.Fatalf("unexpected result: %+v, %v", got, err)
		}
	}
}
