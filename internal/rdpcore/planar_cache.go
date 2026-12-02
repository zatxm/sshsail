package rdp

import (
	"bytes"
	"hash/maphash"
)

type bitmapTile struct {
	width, height int
	wire, decoded []byte
}

type bitmapTileSet struct {
	tiles  [2]bitmapTile
	victim bool
}

type bitmapTileCache struct {
	seed maphash.Seed
	sets [16]bitmapTileSet
}

func (cache *bitmapTileCache) set(width, height int, wire []byte) *bitmapTileSet {
	if width > 64 || height > 64 || len(wire) == 0 || len(wire) > 4096 {
		return nil
	}
	if cache.seed == (maphash.Seed{}) {
		cache.seed = maphash.MakeSeed()
	}
	hash := maphash.Bytes(cache.seed, wire)
	return &cache.sets[hash%uint64(len(cache.sets))]
}

func (cache *bitmapTileCache) find(width, height int, wire []byte) *bitmapTile {
	if set := cache.set(width, height, wire); set != nil {
		for i := range set.tiles {
			tile := &set.tiles[i]
			if tile.width == width && tile.height == height && bytes.Equal(tile.wire, wire) {
				set.victim = i == 0
				return tile
			}
		}
	}
	return nil
}

func (cache *bitmapTileCache) store(width, height int, wire, pixels []byte) {
	set := cache.set(width, height, wire)
	if set == nil {
		return
	}
	index := 0
	if set.victim {
		index = 1
	}
	set.victim = !set.victim
	tile := &set.tiles[index]
	tile.width, tile.height = width, height
	tile.wire = append(tile.wire[:0], wire...)
	tile.decoded = append(tile.decoded[:0], pixels...)
}
