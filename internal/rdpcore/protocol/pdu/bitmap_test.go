package pdu

import (
	"bytes"
	"testing"
)

func TestDecodeBitmapUpdateReusesSmallBuffer(t *testing.T) {
	packet := []byte{
		1, 0, 2, 0,
		3, 0, 5, 0, 6, 0, 7, 0, 4, 0, 3, 0, 16, 0, 1, 4, 2, 0, 0x63, 0x92,
		2, 0, 4, 0, 2, 0, 4, 0, 1, 0, 1, 0, 24, 0, 0, 0, 4, 0, 5, 6, 7, 0,
	}
	var scratch [8]BitmapData
	got, err := DecodeBitmapUpdate(scratch[:0], packet)
	if err != nil || len(got) != 2 || &got[0] != &scratch[0] {
		t.Fatalf("decode: %+v, %v", got, err)
	}
	if r := got[0]; r.DestLeft != 3 || r.DestTop != 5 || r.DestRight != 6 || r.DestBottom != 7 ||
		r.Width != 4 || r.Height != 3 || r.BitsPerPixel != 16 || r.Flags != BitmapCompression|NoBitmapCompressionHdr ||
		!bytes.Equal(r.Data, []byte{0x63, 0x92}) || &r.Data[0] != &packet[22] || cap(r.Data) != len(r.Data) {
		t.Fatalf("first rectangle: %+v", r)
	}
	if r := got[1]; r.Flags != 0 || !bytes.Equal(r.Data, []byte{5, 6, 7, 0}) {
		t.Fatalf("second rectangle: %+v", r)
	}
	if n := testing.AllocsPerRun(100, func() {
		if _, err := DecodeBitmapUpdate(scratch[:0], packet); err != nil {
			t.Fatal(err)
		}
	}); n != 0 {
		t.Fatalf("decode with scratch allocates %g times", n)
	}
	for i := 0; i < len(packet); i++ {
		if _, err := DecodeBitmapUpdate(nil, packet[:i]); err == nil {
			t.Fatalf("accepted a packet truncated to %d bytes", i)
		}
	}
	for _, bad := range [][]byte{{0, 0, 0, 0}, {1, 0, 255, 255}} {
		if _, err := DecodeBitmapUpdate(nil, bad); err == nil {
			t.Fatalf("accepted invalid update %x", bad)
		}
	}
}
