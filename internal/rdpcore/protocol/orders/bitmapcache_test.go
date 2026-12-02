package orders

import (
	"bytes"
	"testing"
)

func TestBitmapCacheV1PreservesBottomUpPaddedRows(t *testing.T) {
	var cache BitmapCache
	cache.Init([NumBitmapCaches]int{2})
	const index = 1
	data := []byte{0, 0, 1, 2, 24, 8, 0, index, 0,
		0x10, 0x20, 0x30, 0xee,
		0x40, 0x50, 0x60, 0xee,
	}
	DecodeCacheBitmapV1(&cache, 0, data, false, nil, nil)
	entry := cache.Get(0, index)
	want := []byte{0x30, 0x20, 0x10, 255, 0x60, 0x50, 0x40, 255}
	if entry == nil || entry.Width != 1 || entry.Height != 2 || !bytes.Equal(entry.Data, want) {
		t.Fatalf("unexpected cached rows: %+v", entry)
	}
	DecodeCacheBitmapV1(&cache, 0, data[:len(data)-1], false, nil, nil)
	if !bytes.Equal(entry.Data, want) {
		t.Fatal("truncated order replaced valid pixels")
	}
	cache.Reset()
	if cache.Get(0, index) != nil || entry.Data != nil {
		t.Fatal("reset retained the bitmap")
	}
}

func TestBitmapCacheV2WaitingListAndCompactLength(t *testing.T) {
	var cache BitmapCache
	cache.Init([NumBitmapCaches]int{180})
	const mode24 = 5 << 3
	const waiting = 0x0800
	data := append([]byte{0x80, 0x80, 1, 0x41, 0x80, 0x80, 0x80}, make([]byte, 384)...)
	copy(data[7:], []byte{0x12, 0x34, 0x56})
	DecodeCacheBitmapV2(&cache, mode24|waiting, data, false, nil, nil)
	got := cache.Get(0, WaitingListIndex)
	if got == nil || got.Width != 128 || got.Height != 1 || !bytes.Equal(got.Data[:4], []byte{0x56, 0x34, 0x12, 255}) {
		t.Fatal("two-byte dimension/length failed to decode")
	}
	if cache.Get(0, 128) != nil {
		t.Fatal("waiting-list update polluted the indexed slot")
	}
	DecodeCacheBitmapV2(&cache, mode24, data, false, nil, nil)
	if cache.Get(0, 128) == nil {
		t.Fatal("normal bitmap was not stored in its indexed slot")
	}
}

func TestBitmapCacheV2WithCompressionHeader(t *testing.T) {
	var cache BitmapCache
	cache.Init([NumBitmapCaches]int{2})
	const mode32 = 6 << 3
	const square = 0x80
	// One opaque planar pixel: format header then the R, G and B planes.
	data := []byte{1, 12, 1, 0, 0, 4, 0, 4, 0, 4, 0, 0x20, 0x83, 0x47, 0x22}
	scratch := DecodeCacheBitmapV2(&cache, mode32|square, data, true, nil, nil)
	entry := cache.Get(0, 1)
	want := []byte{0x83, 0x47, 0x22, 255}
	if entry == nil || !bytes.Equal(entry.Data, want) || !bytes.Equal(scratch, want) {
		t.Fatalf("bitmap with compression header did not decode: %+v (%x)", entry, scratch)
	}
}
