package rle

import (
	"bytes"
	"testing"
)

func TestInterleavedOrders(t *testing.T) {
	tests := []struct {
		name               string
		width, height, bpp int
		wire, want         []byte
	}{
		{"fixed masks", 8, 3, 8, []byte{0x68, 0x11, 0xf9, 0xfa}, []byte{
			0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x11,
			0xee, 0xee, 0x11, 0x11, 0x11, 0x11, 0x11, 0x11,
			0x11, 0xee, 0xee, 0x11, 0x11, 0x11, 0x11, 0x11,
		}},
		{"background crossing a line", 4, 4, 8, []byte{4, 1, 11}, []byte{
			0, 0, 0, 0, 0, 0xff, 0, 0, 0, 0xff, 0, 0, 0, 0xff, 0, 0,
		}},
		{"background at first line transition", 4, 3, 8, []byte{4, 4, 4}, []byte{
			0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0, 0, 0,
		}},
		{"dither RGB", 4, 1, 24, []byte{0xe2, 1, 2, 3, 4, 5, 6}, []byte{
			1, 2, 3, 4, 5, 6, 1, 2, 3, 4, 5, 6,
		}},
		{"RGB555 white", 2, 1, 15, []byte{0xfd, 0xfe}, []byte{0xff, 0x7f, 0, 0}},
		{"mega run", 257, 1, 16, []byte{0xf3, 1, 1, 0x56, 0x34}, bytes.Repeat([]byte{0x56, 0x34}, 257)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dst := bytes.Repeat([]byte{0x7e}, len(tt.want))
			got, err := DecompressInto(dst[:0], tt.width, tt.height, tt.bpp, tt.wire)
			if err != nil || !bytes.Equal(got, tt.want) || &got[0] != &dst[0] {
				t.Fatalf("got %x, error %v", got, err)
			}
		})
	}
}

func TestInterleavedRejectsMalformedOrders(t *testing.T) {
	for _, wire := range [][]byte{
		nil, {0x80, 0}, {0xe3, 1, 2}, {0x64}, {0x63, 0xf0},
		{0x42}, {0xfd, 0x63}, {0xf0, 4}, {0xf0, 0, 0},
		{0xf5, 4, 0}, {0x64, 3, 0xfd},
	} {
		if _, err := Decompress(4, 1, 8, wire); err == nil {
			t.Errorf("accepted %x", wire)
		}
	}
}
