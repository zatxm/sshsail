package pointer

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func pointerHeader(w, h, and, xor uint16) []byte {
	var data []byte
	for _, v := range []uint16{7, 10, 9, w, h, and, xor} {
		data = binary.LittleEndian.AppendUint16(data, v)
	}
	return data
}

func TestColorPointerUsesPaddedBottomUpRows(t *testing.T) {
	data := pointerHeader(1, 2, 4, 8)
	data = append(data, 33, 22, 11, 0, 90, 70, 50, 0)
	data = append(data, 0, 0, 0, 0)
	buf := make([]byte, 8)
	shape, reused, err := DecodeColorPointer(nil, buf, data)
	if err != nil || !bytes.Equal(shape.Data, []byte{50, 70, 90, 255, 11, 22, 33, 255}) ||
		shape.CacheIndex != 7 || shape.HotSpotX != 0 || shape.HotSpotY != 1 || &reused[0] != &buf[0] {
		t.Fatalf("decoded %+v, err %v", shape, err)
	}
}

func TestAlphaPointerWithAndWithoutMask(t *testing.T) {
	for _, masked := range []bool{false, true} {
		var and uint16
		if masked {
			and = 2
		}
		head := append([]byte{32, 0}, pointerHeader(3, 1, and, 12)...)
		data := append(head, 9, 8, 7, 0, 30, 40, 50, 1, 70, 80, 90, 129)
		lastAlpha := byte(129)
		if masked {
			data = append(data, 0x20, 0)
			lastAlpha = 0
		}
		shape, _, err := DecodeNewPointer(nil, nil, data)
		if err != nil || !bytes.Equal(shape.Data, []byte{7, 8, 9, 0, 50, 40, 30, 1, 90, 80, 70, lastAlpha}) {
			t.Fatalf("masked %t: pixels %v, err %v", masked, shape.Data, err)
		}
	}
}

func TestMonochromePointerOutlinesOnlyInvertedPixels(t *testing.T) {
	data := append([]byte{1, 0}, pointerHeader(3, 2, 4, 4)...)
	data = append(data, 0x40, 0, 0, 0, 0xe0, 0, 0x60, 0)
	shape, _, err := DecodeNewPointer(nil, nil, data)
	white, black := []byte{255, 255, 255, 255}, []byte{0, 0, 0, 255}
	want := bytes.Join([][]byte{white, black, white, black, white, white}, nil)
	if err != nil || !bytes.Equal(shape.Data, want) {
		t.Fatalf("pixels %v, err %v", shape.Data, err)
	}
}

func TestLargePointerRejectsOversizeAndTruncation(t *testing.T) {
	data := append([]byte{32, 0}, pointerHeader(384, 1, 0, 0)[:10]...)
	data = binary.LittleEndian.AppendUint32(data, 0)
	data = binary.LittleEndian.AppendUint32(data, 384*4)
	shape, _, err := DecodeLargePointer(nil, nil, append(bytes.Clone(data), make([]byte, 384*4)...))
	if err != nil || shape.Width != 384 || len(shape.Data) != 384*4 {
		t.Fatalf("valid large pointer rejected: width %d, err %v", shape.Width, err)
	}
	if _, _, err := DecodeLargePointer(nil, nil, data); !errors.Is(err, errShort) {
		t.Fatalf("truncated reply: %v", err)
	}
	binary.LittleEndian.PutUint16(data[8:], 385)
	if _, _, err := DecodeLargePointer(nil, nil, data); !errors.Is(err, errShape) {
		t.Fatalf("oversize reply: %v", err)
	}
}

func TestPackedColorPointerChannels(t *testing.T) {
	for _, tc := range []struct {
		depth      byte
		red, green uint16
	}{
		{15, 0x7c00, 0x03e0},
		{16, 0xf800, 0x07e0},
	} {
		data := append([]byte{tc.depth, 0}, pointerHeader(3, 1, 2, 6)...)
		for _, pixel := range []uint16{tc.red, tc.green, 0x001f} {
			data = binary.LittleEndian.AppendUint16(data, pixel)
		}
		data = append(data, 0, 0)
		shape, _, err := DecodeNewPointer(nil, nil, data)
		want := []byte{255, 0, 0, 255, 0, 255, 0, 255, 0, 0, 255, 255}
		if err != nil || !bytes.Equal(shape.Data, want) {
			t.Fatalf("%d-bit pointer pixels %v, err %v", tc.depth, shape.Data, err)
		}
	}
}
