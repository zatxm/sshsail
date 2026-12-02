// Package orders decodes MS-RDPEGDI drawing commands and their caches.
package orders

// Wire identifiers for the primary drawing commands SshSail advertises.
const (
	OrderDstBlt     = 0x00
	OrderPatBlt     = 0x01
	OrderScrBlt     = 0x02
	OrderLineTo     = 0x09
	OrderOpaqueRect = 0x0a
	OrderSaveBitmap = 0x0b
	OrderMemBlt     = 0x0d
	OrderMem3Blt    = 0x0e
	OrderFastIndex  = 0x13
	OrderPolygonSC  = 0x14
	OrderPolygonCB  = 0x15
	OrderPolyline   = 0x16
	OrderFastGlyph  = 0x18
	OrderEllipseSC  = 0x19
	OrderEllipseCB  = 0x1a
	OrderGlyphIndex = 0x1b
)

const (
	SecondaryBitmapUncompressed = 0x00
	SecondaryCacheColorTable    = 0x01
	SecondaryCacheBitmap        = 0x02
	SecondaryCacheGlyph         = 0x03
	SecondaryBitmapUncompV2     = 0x04
	SecondaryBitmapCompV2       = 0x05
	SecondaryCacheBrush         = 0x07
	SecondaryBitmapCompV3       = 0x08
)

var primaryMaskBytes = [...]uint8{
	OrderDstBlt:     1,
	OrderPatBlt:     2,
	OrderScrBlt:     1,
	OrderLineTo:     2,
	OrderOpaqueRect: 1,
	OrderSaveBitmap: 1,
	OrderMemBlt:     2,
	OrderMem3Blt:    3,
	OrderFastIndex:  2,
	OrderPolygonSC:  1,
	OrderPolygonCB:  2,
	OrderPolyline:   1,
	OrderFastGlyph:  2,
	OrderEllipseSC:  1,
	OrderEllipseCB:  2,
	OrderGlyphIndex: 3,
}

type Bounds struct{ Left, Top, Right, Bottom int16 }

// Order describes an update as seen by a synchronous DecodeOrders callback.
// SecData borrows the input; the callback must copy any bytes it retains.
type Order struct {
	Type, SecondaryType byte
	HasBounds           bool
	IsSecondary         bool
	ExtraFlags          uint16
	FieldFlags          uint32
	SecData             []byte
}

type OrderCallback func(*DecoderState, *Order)
