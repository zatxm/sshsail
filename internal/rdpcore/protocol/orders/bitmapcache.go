package orders

import (
	"encoding/binary"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/rle"
)

const (
	NumBitmapCaches  = 5
	WaitingListIndex = 0x7fff
)

type CachedBitmap struct {
	Width, Height int
	Data          []byte // bottom-up RGBA
}

// The final slot of each cell holds its nonpersistent waiting-list bitmap.
type BitmapCache struct {
	cells [NumBitmapCaches][]CachedBitmap
}

func (c *BitmapCache) Init(sizes [NumBitmapCaches]int) {
	for id, count := range sizes {
		c.cells[id] = make([]CachedBitmap, count+1)
	}
}

func (c *BitmapCache) entry(id, index int) *CachedBitmap {
	if id < 0 || id >= len(c.cells) {
		return nil
	}
	cell := c.cells[id]
	if index == WaitingListIndex {
		index = len(cell) - 1
	} else if index >= len(cell)-1 {
		return nil
	}
	if index < 0 {
		return nil
	}
	return &cell[index]
}

func (c *BitmapCache) Get(id, index int) *CachedBitmap {
	entry := c.entry(id, index)
	if entry == nil || entry.Width == 0 {
		return nil
	}
	return entry
}

func (c *BitmapCache) Reset() {
	for _, cell := range c.cells {
		clear(cell)
	}
}

func (e *CachedBitmap) pixels(width, height int) []byte {
	e.Width, e.Height = width, height
	size := width * height * 4
	if cap(e.Data) < size {
		e.Data = make([]byte, size)
	} else {
		e.Data = e.Data[:size]
	}
	return e.Data
}

type cacheOrder struct {
	id, index            int
	width, height, depth int
	compressed           bool
	hasHeader            bool
	length               int
}

// DecodeCacheBitmapV1 reads the fixed fields of the MS-RDPEGDI Revision 1 order.
func DecodeCacheBitmapV1(cache *BitmapCache, flags uint16, data []byte, compressed bool, scratch []byte, palette *[256][3]byte) []byte {
	if len(data) < 9 {
		return scratch
	}
	order := cacheOrder{
		id:         int(data[0]),
		width:      int(data[2]),
		height:     int(data[3]),
		depth:      int(data[4]),
		length:     int(binary.LittleEndian.Uint16(data[5:7])),
		index:      int(binary.LittleEndian.Uint16(data[7:9])),
		compressed: compressed,
		hasHeader:  compressed && flags&0x0400 == 0,
	}
	return order.store(cache, data[9:], scratch, palette)
}

// The first octet holds the count of following bytes in either one bit
// (dimensions and index) or two bits (length).
type cacheOrderReader struct {
	data  []byte
	short bool
}

func (r *cacheOrderReader) packed(countBits int) int {
	if len(r.data) == 0 {
		r.short = true
		return 0
	}
	shift := 8 - countBits
	extra := int(r.data[0] >> shift)
	if len(r.data) <= extra {
		r.short = true
		return 0
	}

	value := int(r.data[0]) & (1<<shift - 1)
	for _, octet := range r.data[1 : 1+extra] {
		value = value<<8 | int(octet)
	}
	r.data = r.data[1+extra:]
	return value
}

// DecodeCacheBitmapV2 reads compact fields and selects the revision 2 cache slot.
func DecodeCacheBitmapV2(cache *BitmapCache, flags uint16, data []byte, compressed bool, scratch []byte, palette *[256][3]byte) []byte {
	const (
		square        = 0x0080
		persistentKey = 0x0100
		noHeader      = 0x0400
		waiting       = 0x0800
	)
	mode := int(flags >> 3 & 7)
	if mode < 3 || mode > 6 {
		return scratch
	}
	if flags&persistentKey != 0 {
		if len(data) < 8 {
			return scratch
		}
		data = data[8:]
	}
	reader := cacheOrderReader{data: data}
	width := reader.packed(1)
	height := width
	if flags&square == 0 {
		height = reader.packed(1)
	}
	length := reader.packed(2)
	index := reader.packed(1)
	if reader.short {
		return scratch
	}
	if flags&waiting != 0 {
		index = WaitingListIndex
	}
	order := cacheOrder{
		id: int(flags & 7), index: index,
		width: width, height: height, depth: (mode - 2) * 8,
		length: length, compressed: compressed,
		hasHeader: compressed && flags&noHeader == 0,
	}
	return order.store(cache, reader.data, scratch, palette)
}

func (o cacheOrder) store(cache *BitmapCache, data, scratch []byte, palette *[256][3]byte) []byte {
	slot := cache.entry(o.id, o.index)
	w, h := o.width, o.height
	const maxCacheSide = 256
	if slot == nil || w < 1 || h < 1 || w > maxCacheSide || h > maxCacheSide {
		return scratch
	}
	switch o.depth {
	case 8, 15, 16, 24, 32:
	default:
		return scratch
	}
	if o.length > len(data) {
		return scratch
	}
	body := data[:o.length]
	if o.hasHeader {
		if len(body) < 8 {
			return scratch
		}
		mainBytes := int(binary.LittleEndian.Uint16(body[2:4]))
		if mainBytes > len(body)-8 {
			return scratch
		}
		body = body[8 : 8+mainBytes]
	}

	if o.compressed && o.depth == 32 {
		pixels, err := rle.DecompressPlanar(scratch, w, h, body)
		if err == nil {
			copy(slot.pixels(w, h), pixels)
			return pixels
		}
		return scratch
	}

	packed := w * ((o.depth + 7) / 8)
	stride := packed
	if o.compressed {
		pixels, err := rle.DecompressInto(scratch, w, h, o.depth, body)
		if err != nil {
			return scratch
		}
		body, scratch = pixels, pixels
	} else {
		padded := (packed + 3) &^ 3
		if len(body) >= padded*h {
			stride = padded
		} else if len(body) != packed*h {
			return scratch
		}
	}

	// Wire rows and cache rows both put the bottom scanline first.
	dst := slot.pixels(w, h)
	for y := range h {
		cacheRowRGBA(dst[y*w*4:(y+1)*w*4], body[y*stride:y*stride+packed], o.depth, palette)
	}
	return scratch
}

func cacheRowRGBA(dst, src []byte, depth int, palette *[256][3]byte) {
	width := len(dst) / 4
	switch depth {
	case 8:
		for x, index := range src {
			r, g, b := ColourToRGBA(uint32(index), depth, palette)
			copy(dst[x*4:], []byte{r, g, b, 255})
		}
	case 15, 16:
		for x := range width {
			v := binary.LittleEndian.Uint16(src[x*2:])
			r, g, b := ColourToRGBA(uint32(v), depth, nil)
			copy(dst[x*4:], []byte{r, g, b, 255})
		}
	case 24, 32:
		step := depth / 8
		for x := range width {
			p := src[x*step:]
			copy(dst[x*4:], []byte{p[2], p[1], p[0], 255})
		}
	}
}
