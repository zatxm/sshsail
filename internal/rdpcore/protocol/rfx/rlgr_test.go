package rfx

import (
	"slices"
	"testing"
)

func TestRLGRDecodesSignedCoefficients(t *testing.T) {
	// The first five bits encode minus one in run mode. The remaining
	// bits encode either +1 or a pair of minus ones in Golomb-Rice mode.
	for _, tc := range []struct {
		input  []byte
		decode func([]int16, []byte) []int16
		want   []int16
	}{
		{[]byte{0xa6}, rlgr1Decode, []int16{-1, 1, 0, 0}},
		{[]byte{0xa6, 0x40}, rlgr3Decode, []int16{-1, -1, -1, 0}},
		{[]byte{0}, rlgr1Decode, []int16{0, 0, 0, 0}},
		{nil, rlgr3Decode, []int16{0, 0, 0, 0}},
	} {
		dst := []int16{99, 99, 99, 99}
		if got := tc.decode(dst, tc.input); !slices.Equal(got, tc.want) {
			t.Errorf("wire %x decoded as %v, expected %v", tc.input, got, tc.want)
		}
	}
}

func TestRemoteFXBitWindowCrossesRefillAndKeepsTail(t *testing.T) {
	input := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xfe, 0x83, 0x90}
	reader := bitReader{data: input}
	ones, done := reader.unary(^uint64(0))
	if !done || ones != 71 || reader.remaining() != 16 {
		t.Fatalf("unary code %d, complete %t, remaining %d", ones, done, reader.remaining())
	}
	if got := reader.readBits(13); got != 0x1072 {
		t.Fatalf("13-bit value = %04x", got)
	}
	if got := reader.readBits(6); got != 0 || reader.remaining() != 0 {
		t.Fatalf("padded final bits = %x, remaining %d", got, reader.remaining())
	}
}
