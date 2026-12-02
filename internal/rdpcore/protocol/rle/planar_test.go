package rle

import (
	"bytes"
	"testing"
)

func TestPlanarPredictorSurvivesZeroSegments(t *testing.T) {
	// Red changes from 50 to 48 between rows. Green and blue retain
	// their previous values. The leading zero is an empty segment.
	packet := []byte{0x30, 0, 0x13, 50, 0x13, 3, 0x13, 80, 0x04, 0x13, 120, 0x04}
	expected := append(bytes.Repeat([]byte{50, 80, 120, 255}, 4), bytes.Repeat([]byte{48, 80, 120, 255}, 4)...)
	decoded, err := DecompressPlanar(make([]byte, 0, len(expected)), 4, 2, packet)
	if err != nil || !bytes.Equal(decoded, expected) {
		t.Fatalf("%v: %v", decoded, err)
	}
	for i := range packet {
		if _, err := DecompressPlanar(nil, 4, 2, packet[:i]); err == nil {
			t.Errorf("accepted truncated frame at %d", i)
		}
	}
}
func TestPlanarChromaRoundsUpOddRowsAndColumns(t *testing.T) {
	packet := []byte{0x2b, 90, 110, 105, 120, 110, 112, 91, 130, 113, 1, 4, 255, 251, 9, 8, 253, 241, 0}
	// Expected RGBA was decoded independently by FreeRDP.
	expected := []byte{
		50, 126, 58, 255, 70, 146, 78, 255, 57, 137, 89, 255,
		80, 156, 88, 255, 70, 146, 78, 255, 64, 144, 96, 255,
		107, 79, 99, 255, 146, 118, 138, 255, 193, 53, 153, 255,
	}
	decoded, err := DecompressPlanar(nil, 3, 3, packet)
	if err != nil || !bytes.Equal(decoded, expected) {
		t.Fatalf("%v: %v", decoded, err)
	}
}
