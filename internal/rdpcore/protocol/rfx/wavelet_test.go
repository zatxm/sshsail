package rfx

import (
	"bytes"
	"encoding/binary"
	"log/slog"
	"os"
	"slices"
	"testing"
)

func TestWaveletLiftingAtBothEdges(t *testing.T) {
	var ordinary [4]int16
	liftSymmetricRow(ordinary[:], []int16{11, 13}, []int16{-3, 8})
	if ordinary != [4]int16{14, 6, 10, 26} {
		t.Fatalf("symmetric edge filter: %v", ordinary)
	}
	var extrapolated [6]int16
	liftExtrapolatedRow(extrapolated[:], []int16{11, 13, 17, 19}, []int16{-3, 8})
	if extrapolated != [6]int16{14, 6, 11, 28, 13, 16} {
		t.Fatalf("reduce-extrapolate edge filter: %v", extrapolated)
	}
}

func TestWaveletColorConversionSaturatesWithoutWrapping(t *testing.T) {
	var y, cb, cr [tilePixels]int16
	var pixels [tilePixels * 4]byte
	cb[1], cr[1] = -32768, 32767
	cb[2], cr[2] = 32767, -32768
	ycbcrToRGBA(pixels[:], y[:], cb[:], cr[:])
	for i, want := range [][4]byte{
		{128, 128, 128, 255}, {255, 0, 0, 255}, {0, 255, 255, 255},
	} {
		if !bytes.Equal(pixels[i*4:][:4], want[:]) {
			t.Fatalf("pixel %d: %v, want %v", i, pixels[i*4:][:4], want)
		}
	}
}

func wireBlock(kind uint16, body []byte) []byte {
	h := binary.LittleEndian.AppendUint16(nil, kind)
	h = binary.LittleEndian.AppendUint32(h, uint32(6+len(body)))
	return append(h, body...)
}

func TestClassicRemoteFXClipsUpdateAndReusesStorage(t *testing.T) {
	d := NewRemoteFXDecoder(nil)
	region := wireBlock(cavideoRegion, []byte{1, 0, 1, 1, 0, 3, 0, 4, 0, 2, 0, 3, 0, 0xc1, 0xca, 1, 0})
	tile := wireBlock(cavideoTileID, make([]byte, 13))
	tileSet := []byte{1, 0, 0xc2, 0xca, 0, 0, 0, 0, 1, 64, 1, 0, 25, 0, 0, 0, 0x66, 0x66, 0x66, 0x66, 0x66}
	packet := append(region, wireBlock(cavideoExtension, append(tileSet, tile...))...)
	header := wireBlock(cavideoContext, []byte{1, 0xff, 0, 64, 0, 0, 2})
	if err := d.Decode(header, nil); err != nil || d.pixels != nil {
		t.Fatalf("decoder allocated a tile while receiving context: %v", err)
	}

	var seen [4]int
	render := func(x, y, w, h int, pixels []byte, stride int) {
		seen = [4]int{x, y, w, h}
		if stride != 256 || !bytes.Equal(pixels[:4], []byte{128, 128, 128, 255}) {
			t.Fatal("bad pixel or stride")
		}
	}
	if err := d.Decode(packet, render); err != nil {
		t.Fatal(err)
	}
	if seen != [4]int{3, 4, 2, 3} {
		t.Fatalf("clip rectangle %v", seen)
	}
	pixels := &d.pixels[0]
	if err := d.Decode(packet, render); err != nil {
		t.Fatal(err)
	}
	if pixels != &d.pixels[0] {
		t.Fatal("decoder replaced warmed pixel storage")
	}
}

func TestProgressiveRegionRepeatedTilePreservesOrder(t *testing.T) {
	wire, err := os.ReadFile("testdata/menu-update.rfx")
	if err != nil {
		t.Fatal(err)
	}
	var firstTwo [][]byte
	for len(firstTwo) < 2 {
		kind, body, tail, err := rfxBlock(wire)
		if err != nil {
			t.Fatal(err)
		}
		if kind == blockRegion {
			firstTwo = append(firstTwo, body)
		}
		wire = tail
	}
	a, b := firstTwo[0], firstTwo[1]
	firstTileOffset := func(body []byte) int {
		return 12 + int(binary.LittleEndian.Uint16(body[1:]))*8 + int(body[3])*5 + int(body[4])*16
	}
	aStart, bStart := firstTileOffset(a), firstTileOffset(b)
	if !bytes.Equal(a[12:aStart], b[12:bStart]) {
		t.Fatal("fixture regions have different geometry or quantizers")
	}
	collected := slices.Clone(a[:aStart])
	for _, body := range [][]byte{a[aStart:], b[bStart:], a[aStart:], b[bStart:]} {
		collected = append(collected, body...)
	}
	binary.LittleEndian.PutUint16(collected[6:], 4)
	binary.LittleEndian.PutUint32(collected[8:], uint32(len(collected)-aStart))
	d := NewDecoder(slog.New(slog.DiscardHandler))
	decoded, err := d.Decode(wireBlock(blockRegion, collected), 19)
	if err != nil || len(decoded) != 1 || len(decoded[0].Tiles) != 4 {
		t.Fatalf("repeated tile region did not render: %v", err)
	}
	tiles := decoded[0].Tiles
	for _, tile := range tiles {
		defer tile.Release()
	}
	if !bytes.Equal(tiles[0].Data, tiles[2].Data) || !bytes.Equal(tiles[1].Data, tiles[3].Data) ||
		bytes.Equal(tiles[0].Data, tiles[1].Data) || len(d.workers) != 1 {
		t.Fatal("updates to the same tile were reordered")
	}
}
