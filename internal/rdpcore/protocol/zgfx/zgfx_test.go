package zgfx

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func compressedSegment(bits string, raw []byte) []byte {
	bits = strings.ReplaceAll(bits, " ", "")
	length := (len(bits) + 7) / 8
	out := make([]byte, 1+length)
	out[0] = 0x24
	for i, b := range bits {
		if b == '1' {
			out[1+i/8] |= 0x80 >> uint(i%8)
		}
	}
	out = append(out, raw...)
	pad := length*8 - len(bits)
	if len(raw) != 0 {
		pad = 0
	}
	return append(out, byte(pad))
}

func multipart(size uint32, segments ...[]byte) []byte {
	wire := binary.LittleEndian.AppendUint16([]byte{0xe1}, uint16(len(segments)))
	wire = binary.LittleEndian.AppendUint32(wire, size)
	for _, part := range segments {
		wire = binary.LittleEndian.AppendUint32(wire, uint32(len(part)))
		wire = append(wire, part...)
	}
	return wire
}

func TestZGFXCopiesFromPriorSegmentsAndOverlaps(t *testing.T) {
	var d Decompressor
	packet := multipart(11, []byte{4, 'K', 'S'}, compressedSegment("10001 00010 110 001", nil))
	got, err := d.Decompress([]byte("prefix:"), packet)
	if err != nil || string(got) != "prefix:KSKSKSKSKSK" {
		t.Fatalf("multipart match: %q, %v", got, err)
	}
	keep := compressedSegment("10001 00011 0", nil)
	if got, err := d.Decompress(got[:0], append([]byte{0xe0}, keep...)); err != nil || string(got) != "KSK" {
		t.Fatalf("cross-message match: %q, %v", got, err)
	}
}

func TestZGFXRawRunAndInvalidTotalDoNotChangeHistory(t *testing.T) {
	var d Decompressor
	rawRun := compressedSegment("10001 00000 000000000000011", []byte("abc"))
	if out, err := d.Decompress(nil, append([]byte{0xe0}, rawRun...)); err != nil || !bytes.Equal(out, []byte("abc")) {
		t.Fatalf("raw run: %q, %v", out, err)
	}
	if _, err := d.Decompress(nil, multipart(4, []byte{4, 'x', 'y', 'z'})); err == nil {
		t.Fatal("incomplete multipart accepted")
	}
	match := compressedSegment("10001 00011 0", nil)
	if out, err := d.Decompress(nil, append([]byte{0xe0}, match...)); err != nil || string(out) != "abc" {
		t.Fatalf("history after rejected message: %q, %v", out, err)
	}
	d.Reset()
	if out, err := d.Decompress(nil, append([]byte{0xe0}, match...)); err != nil || !bytes.Equal(out, []byte{0, 0, 0}) {
		t.Fatalf("history after reset: %x, %v", out, err)
	}
}
