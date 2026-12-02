package orders

// DecoderState retains the current values of all primary drawing fields,
// including those omitted by subsequent orders. Each wire type has its own
// state, even when two types encode their fields in the same way.
type DecoderState struct {
	DebugBailReason string
	Bounds          Bounds
	LastOrderType   byte

	DstBlt     DstBltState
	PatBlt     PatBltState
	ScrBlt     ScrBltState
	MemBlt     MemBltState
	Mem3Blt    Mem3BltState
	OpaqueRect OpaqueRectState
	SaveBitmap SaveBitmapState

	LineTo    LineToState
	Polyline  PolylineState
	PolygonSC PolygonSCState
	PolygonCB PolygonCBState
	EllipseSC EllipseSCState
	EllipseCB EllipseCBState

	GlyphIndex GlyphIndexState
	FastIndex  FastIndexState
	FastGlyph  FastIndexState
}

type DstBltState struct {
	Left, Top, Width, Height int16
	Rop                      byte
}

type PatBltState struct {
	Left, Top, Width, Height int16
	BackColor, ForeColor     uint32
	Rop                      byte
	BrushOrgX, BrushOrgY     byte
	BrushStyle, BrushHatch   byte
	BrushExtra               [7]byte
}

type ScrBltState struct {
	Left, Top, Width, Height int16
	SrcLeft, SrcTop          int16
	Rop                      byte
}

type MemBltState struct {
	Left, Top, Width, Height int16
	SrcLeft, SrcTop          int16
	CacheID, CacheIndex      uint16
	Rop                      byte
}

type Mem3BltState struct {
	BackColor, ForeColor     uint32
	Left, Top, Width, Height int16
	SrcLeft, SrcTop          int16
	CacheID, CacheIndex      uint16
	Unknown                  uint16 // reserved trailing field
	Rop                      byte
	BrushOrgX, BrushOrgY     byte
	BrushStyle, BrushHatch   byte
	BrushExtra               [7]byte
}

type OpaqueRectState struct {
	Left, Top, Width, Height int16
	ColorR, ColorG, ColorB   byte
}

type SaveBitmapState struct {
	Offset                   uint32
	Left, Top, Right, Bottom int16
	Action                   byte
}

type LineToState struct {
	BackColor, PenColor uint32
	StartX, StartY      int16
	EndX, EndY          int16
	BackMode            uint16
	Rop2, PenStyle      byte
	PenWidth            byte
}

type PolylineState struct {
	VarBytes                      [256]byte
	PenColor                      uint32
	StartX, StartY                int16
	BrushCacheEntry               uint16
	Rop2, NumDeltaEntries, VarLen byte
}

type PolygonSCState struct {
	VarBytes                [256]byte
	Color                   uint32
	X, Y                    int16
	Rop2, FillMode          byte
	NumDeltaEntries, VarLen byte
}

type PolygonCBState struct {
	VarBytes                [256]byte
	BackColor, ForeColor    uint32
	X, Y                    int16
	Rop2, FillMode          byte
	BrushOrgX, BrushOrgY    byte
	BrushStyle, BrushHatch  byte
	BrushExtra              [7]byte
	NumDeltaEntries, VarLen byte
}

type EllipseSCState struct {
	Color                    uint32
	Left, Top, Right, Bottom int16
	Rop2, FillMode           byte
}

type EllipseCBState struct {
	BackColor, ForeColor     uint32
	Left, Top, Right, Bottom int16
	Rop2, FillMode           byte
	BrushOrgX, BrushOrgY     byte
	BrushStyle, BrushHatch   byte
	BrushExtra               [7]byte
}

type GlyphIndexState struct {
	VarBytes                         [256]byte
	BackColor, ForeColor             uint32
	BkLeft, BkTop, BkRight, BkBottom int16
	OpLeft, OpTop, OpRight, OpBottom int16
	X, Y                             int16
	CacheID, FlAccel, UlCharInc      byte
	FOpRedundant, VarLen             byte
	BrushOrgX, BrushOrgY             byte
	BrushStyle, BrushHatch           byte
	BrushExtra                       [7]byte
}

type FastIndexState struct {
	VarBytes                         [256]byte
	BackColor, ForeColor             uint32
	BkLeft, BkTop, BkRight, BkBottom int16
	OpLeft, OpTop, OpRight, OpBottom int16
	X, Y                             int16
	FDrawing                         uint16
	CacheID, VarLen                  byte
}
