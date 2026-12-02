package mppc

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func wireBits(bits string) []byte {
	bits = strings.ReplaceAll(bits, " ", "")
	data := make([]byte, (len(bits)+7)/8)
	for i, b := range bits {
		if b == '1' {
			data[i/8] |= 0x80 >> uint(i%8)
		}
	}
	return data
}

func TestMPPCModesAndHistory(t *testing.T) {
	for _, tc := range []struct {
		mode    byte
		offsets []string
		lengths []int
	}{
		{TypeRDP4, []string{"1111 000010", "1110 00000000", "110 0000000000000"}, []int{2, 64, 320}},
		{TypeRDP5, []string{"11111 000010", "11110 00000000", "1110 00000000000", "110 0000000000000000"}, []int{2, 64, 320, 2368}},
	} {
		t.Run(fmt.Sprint(tc.mode), func(t *testing.T) {
			var decoder Decompressor
			mode := FlagCompressed | tc.mode
			input := wireBits("01011010 101100111 " + tc.offsets[0] + " 110 001")
			want := bytes.Repeat([]byte{0x5a, 0xe7}, 6)[:11]
			if got, err := decoder.Decompress(input, mode|FlagFlush); err != nil || !bytes.Equal(got, want) {
				t.Fatalf("literal and overlap: %x, %v, want %x", got, err, want)
			}
			for i, distance := range tc.lengths {
				history := bytes.Repeat([]byte("m"), distance)
				history[0] = 'A'
				history[1] = 'B'
				if _, err := decoder.Decompress(history, mode|FlagFlush); err != nil {
					t.Fatal(err)
				}
				got, err := decoder.Decompress(wireBits(tc.offsets[i]+"0"), mode)
				match := []byte("ABm")
				if distance == 2 {
					match = []byte("ABA")
				}
				if err != nil || !bytes.Equal(got, match) {
					t.Fatalf("distance %d: %q, %v", distance, got, err)
				}
			}
		})
	}
}

func TestMPPCFlushAfterInvalidPacket(t *testing.T) {
	var decoder Decompressor
	mode := FlagCompressed | TypeRDP4
	if _, err := decoder.Decompress([]byte{0xff}, mode); err == nil {
		t.Fatal("incomplete tuple accepted")
	}
	if _, err := decoder.Decompress([]byte("A"), mode); !errors.Is(err, errDesynchronized) {
		t.Fatalf("history status %v", err)
	}
	if got, err := decoder.Decompress([]byte("raw"), FlagFlush); err != nil || string(got) != "raw" {
		t.Fatalf("uncompressed flush: %q, %v", got, err)
	}
	if got, err := decoder.Decompress([]byte("cool"), mode); err != nil || string(got) != "cool" {
		t.Fatalf("history recovery: %q, %v", got, err)
	}
}

func TestMPPCMatchCanReadAcrossTheHistoryEdge(t *testing.T) {
	var decoder Decompressor
	initial := make([]byte, 8192)
	copy(initial[len(initial)-2:], "UV")
	if _, err := decoder.Decompress(initial, FlagCompressed); err != nil {
		t.Fatal(err)
	}
	got, err := decoder.Decompress(wireBits("1111 000010 1011"), FlagCompressed|FlagReset) // length seven
	if err != nil || string(got) != "UVUVUVU" {
		t.Fatalf("history wrap: %q %v", got, err)
	}
	packet := wireBits("1111 000000 0")
	if got, err := decoder.Decompress(packet, FlagCompressed|FlagReset); err != nil || string(got) != "UVU" {
		t.Fatalf("copy at reset position: %q %v", got, err)
	}
}
