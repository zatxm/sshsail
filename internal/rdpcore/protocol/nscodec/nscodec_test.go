package nscodec

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func bitmapStream(loss, subsample byte, planes ...[]byte) []byte {
	frame := make([]byte, 20)
	frame[16], frame[17] = loss, subsample
	for i, plane := range planes {
		binary.LittleEndian.PutUint32(frame[4*i:], uint32(len(plane)))
		frame = append(frame, plane...)
	}
	return frame
}

func TestChromaWithPaddedOddWidth(t *testing.T) {
	luma := []byte{100, 110, 120, 8, 9, 10, 11, 12, 200, 210, 220, 1, 2, 3, 4, 5, 20, 30, 40, 1, 2, 3, 4, 5}
	co := []byte{3, 50, 0, 0, 252, 0, 0, 0}
	cg := []byte{5, 10, 0, 0, 253, 5, 0, 0}
	raw := bitmapStream(2, 1, luma, co, cg)
	dst := make([]byte, 36)
	got, scratch, err := Decompress(dst, nil, 3, 3, raw, nil)
	want := []byte{
		96, 110, 84, 255, 106, 120, 94, 255, 200, 140, 0, 255,
		196, 210, 184, 255, 206, 220, 194, 255, 255, 240, 100, 255,
		18, 14, 34, 255, 28, 24, 44, 255, 30, 50, 30, 255,
	}
	if err != nil || !bytes.Equal(got, want) || &got[0] != &dst[0] || len(scratch) != 0 {
		t.Fatalf("RGBA = %v, scratch %d, err %v", got, len(scratch), err)
	}
}

func TestCompressedPlaneUsesExactRunAndTail(t *testing.T) {
	const width = 300
	luma := []byte{40, 40, 0xff, 0x27, 0x01, 0, 0, 120, 80, 60, 70, 90}
	zeroes := []byte{0, 0, 0xff, 0x28, 0x01, 0, 0, 0, 0, 0, 0}
	alpha := bytes.Repeat([]byte{123}, width)
	raw := bitmapStream(1, 0, luma, zeroes, zeroes, alpha)
	got, scratch, err := Decompress(nil, nil, width, 1, raw, nil)
	if err != nil || len(scratch) != 3*width {
		t.Fatalf("scratch %d, err %v", len(scratch), err)
	}
	for i, want := range append(bytes.Repeat([]byte{40}, 295), 120, 80, 60, 70, 90) {
		if pixel := got[i*4 : i*4+4]; !bytes.Equal(pixel, []byte{want, want, want, 123}) {
			t.Fatalf("pixel %d = %v", i, pixel)
		}
	}
	reused, expanded, err := Decompress(got, scratch, width, 1, raw, nil)
	if err != nil || &reused[0] != &got[0] || &expanded[0] != &scratch[0] {
		t.Fatalf("buffers were not reused: %v", err)
	}
	luma[3] = 0x29 // One byte longer than the available RLE output.
	if _, _, err = Decompress(got, scratch, width, 1, bitmapStream(1, 0, luma, zeroes, zeroes), nil); err == nil {
		t.Fatal("overlong RLE accepted")
	}
}

func TestInvalidNSCodecLengths(t *testing.T) {
	raw := bitmapStream(1, 0, []byte{4}, []byte{0}, []byte{0})
	for _, w := range []int{-1, 0, maxPixels + 1} {
		if _, _, err := Decompress(nil, nil, w, 1, raw, nil); err == nil {
			t.Fatalf("invalid width %d accepted", w)
		}
	}
	binary.LittleEndian.PutUint32(raw, 0xffffffff)
	if _, _, err := Decompress(nil, nil, 1, 1, raw, nil); err == nil {
		t.Fatal("invalid wire length accepted")
	}
}
