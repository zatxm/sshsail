package clearcodec

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func frame(seq, flags byte, glyph uint16, residual, bands, sub []byte) []byte {
	packet := []byte{flags, seq}
	if flags&glyphIndexFlag != 0 {
		packet = binary.LittleEndian.AppendUint16(packet, glyph)
	}
	if flags&glyphHitFlag != 0 {
		return packet
	}
	layers := [][]byte{residual, bands, sub}
	for _, layer := range layers {
		packet = binary.LittleEndian.AppendUint32(packet, uint32(len(layer)))
	}
	for _, layer := range layers {
		packet = append(packet, layer...)
	}
	return packet
}

func subrect(x, y, w, h uint16, codec byte, bitmap []byte) []byte {
	var header []byte
	for _, field := range []uint16{x, y, w, h} {
		header = binary.LittleEndian.AppendUint16(header, field)
	}
	header = binary.LittleEndian.AppendUint32(header, uint32(len(bitmap)))
	return append(append(header, codec), bitmap...)
}

func TestClearCodecCompositeAndGlyphReplay(t *testing.T) {
	d := New(nil)
	residual := []byte{8, 7, 6, 12}
	// x=[1,3], y=[0,1]. First column supplies one pixel, the second
	// reuses the short column at y=1, and the third reuses the full column.
	bands := []byte{
		1, 0, 3, 0, 0, 0, 1, 0, 9, 8, 7,
		0, 1, 1, 2, 3,
		0, 0x40, 1,
		0, 0x80,
	}
	raw := subrect(0, 1, 1, 1, 0, []byte{200, 100, 50})
	// 3 palette entries, depth 2 and stop index 2, with one extra start pixel.
	palette := []byte{3, 11, 12, 13, 21, 22, 23, 31, 32, 33, 10, 1}
	sub := append(raw, subrect(0, 2, 4, 1, 2, palette)...)
	out, err := d.Decompress(nil, 4, 3, frame(0, glyphIndexFlag, 27, residual, bands, sub))
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		6, 7, 8, 255, 3, 2, 1, 255, 7, 8, 9, 255, 3, 2, 1, 255,
		50, 100, 200, 255, 7, 8, 9, 255, 3, 2, 1, 255, 7, 8, 9, 255,
		13, 12, 11, 255, 13, 12, 11, 255, 23, 22, 21, 255, 33, 32, 31, 255,
	}
	if !bytes.Equal(out, want) {
		t.Fatalf("pixels %v, want %v", out, want)
	}
	// Cached glyph data represents linear pixels, reusable at another aspect ratio.
	clear(out)
	replay, err := d.Decompress(out, 3, 4, frame(1, glyphIndexFlag|glyphHitFlag, 27, nil, nil, nil))
	if err != nil || !bytes.Equal(replay, want) || &replay[0] != &out[0] {
		t.Fatalf("glyph replay pixels %v (%v)", replay, err)
	}
}

func TestClearCodecRunLengthsAndRecovery(t *testing.T) {
	d := New(nil)
	// Test all three length encodings, including the uint32 form.
	stripe := []byte{15, 30, 60, 1, 14, 28, 56, 255, 0x00, 0x01, 12, 24, 48, 255, 255, 255, 0x00, 0x01, 0x01, 0x00}
	out, err := d.Decompress(nil, 257, 257, frame(255, 0, 0, stripe, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range map[int][]byte{0: {60, 30, 15, 255}, 1: {56, 28, 14, 255}, 256: {56, 28, 14, 255}, 257: {48, 24, 12, 255}, 66048: {48, 24, 12, 255}} {
		if !bytes.Equal(out[4*i:4*i+4], want) {
			t.Errorf("pixel %d was %v", i, out[4*i:4*i+4])
		}
	}
	if _, err := d.Decompress(nil, 1, 1, frame(2, 0, 0, nil, nil, nil)); err == nil {
		t.Fatal("sequence mismatch after wraparound was missed")
	}
	if _, err := d.Decompress(nil, 1, 1, frame(7, restartColumnsFlag, 0, []byte{1, 2, 3, 1}, nil, nil)); err != nil {
		t.Fatalf("cache reset did not resume decoding: %v", err)
	}
	d.ResetState()
	if _, err := d.Decompress(nil, 1, 1, frame(0, 0, 0, []byte{0, 0, 0, 1}, nil, nil)); err != nil {
		t.Fatalf("graphics reset did not allow a new sequence: %v", err)
	}
}

func TestClearCodecRejectsOverflowsAndTruncation(t *testing.T) {
	packet := frame(0, 0, 0, []byte{1, 2, 3, 4}, nil, nil)
	for length := range len(packet) {
		if _, err := New(nil).Decompress(nil, 2, 2, packet[:length]); err == nil {
			t.Errorf("accepted %d/%d bytes of frame", length, len(packet))
		}
	}
	for _, tc := range []struct {
		name string
		w, h int
		wire []byte
	}{
		{"surface too large", 65535, 65535, packet},
		{"residual overflow", 1, 1, packet},
		{"residual uint32 overflow", 1, 1, frame(0, 0, 0, []byte{0, 0, 0, 255, 255, 255, 255, 255, 255, 255}, nil, nil)},
		{"subrect crosses row", 2, 2, frame(0, 0, 0, nil, nil, subrect(1, 0, 2, 1, 0, make([]byte, 6)))},
		{"subrect not filled", 2, 2, frame(0, 0, 0, nil, nil, subrect(0, 0, 2, 2, 2, []byte{1, 3, 2, 1, 0, 1}))},
		{"glyph too large", 33, 33, frame(0, glyphIndexFlag, 1, nil, nil, nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(nil).Decompress(nil, tc.w, tc.h, tc.wire); err == nil {
				t.Fatal("invalid frame was decoded")
			}
		})
	}
}

func TestClearCodecAllocatesCachesOnUse(t *testing.T) {
	d := New(nil)
	wire := frame(0, 0, 0, []byte{10, 20, 30, 2}, nil, nil)
	dst := make([]byte, 8)
	allocations := testing.AllocsPerRun(32, func() {
		d.ResetState()
		if _, err := d.Decompress(dst, 2, 1, wire); err != nil {
			t.Fatal(err)
		}
	})
	if allocations != 0 || d.columns != nil || d.shortColumns != nil || d.glyphs != nil {
		t.Fatalf("residual-only frames allocated or created caches: %.1f allocations", allocations)
	}
}
