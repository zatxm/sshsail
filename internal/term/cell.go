package term

type ColorKind uint8

const (
	DefaultColor ColorKind = iota
	PaletteColor
	TrueColor
)

// Color stores the selector in the high byte and either an ANSI palette slot
// or RGB components in the low bytes. The zero value uses the theme.
type Color uint32

const colorSelectorShift = 24

func Indexed(slot uint8) Color {
	return Color(uint32(PaletteColor)<<colorSelectorShift | uint32(slot))
}

func RGB(red, green, blue uint8) Color {
	payload := uint32(red)<<16 | uint32(green)<<8 | uint32(blue)
	return Color(uint32(TrueColor)<<colorSelectorShift | payload)
}

func (c Color) Kind() ColorKind { return ColorKind(c >> colorSelectorShift) }
func (c Color) Index() uint8    { return uint8(c & 0xff) }
func (c Color) Components() (uint8, uint8, uint8) {
	v := uint32(c)
	return uint8(v >> 16), uint8(v >> 8), uint8(v)
}

type Attr uint16

const (
	Bold Attr = 1 << iota
	Dim
	Italic
	Underline
	Blink
	Inverse
	Hidden
	Strike
	WideHead
	WideTail
)

type Cell struct {
	R    rune // Zero denotes an unprinted cell or the tail of a wide glyph.
	FG   Color
	BG   Color
	Attr Attr
}

type Mark struct {
	Col uint16
	R   rune
}

type line struct {
	id         uint64
	at         int64
	cells      []Cell
	marks      []Mark
	hyperlinks *[]uint32
	used       int
	version    uint32
	wrapped    bool
}

// Row borrows the grid's cells and marks until the next mutation. Use ID and
// Version to identify a particular revision when caching rendered output.
type Row struct {
	Cells   []Cell
	Marks   []Mark
	ID      uint64
	Version uint32
	Used    int
	Wrapped bool
	Written int64 // Unix seconds, or zero when no timestamp was captured.
}
