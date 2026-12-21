package app

import (
	"encoding/binary"
	"image"
	"image/png"
	"io"
	"strings"

	"github.com/zatxm/sshsail/assets"
	"golang.org/x/image/draw"
	"golang.org/x/image/font/sfnt"
)

type notebookEmojiSource interface {
	readGlyph(rune) image.Image
	close()
}

type notebookEmojiFont struct {
	system   notebookEmojiSource
	fallback *notebookEmojiFile
	cache    map[rune]image.Image
}

type notebookEmojiFile struct {
	file       io.ReaderAt
	font       *sfnt.Font
	index      []byte
	colr, cpal []byte
	bitmap     int64
	length     int64
}

func (font *notebookEmojiFile) close() {
	if file, ok := font.file.(io.Closer); ok {
		file.Close()
	}
}

func readNotebookEmojiFont(file io.ReaderAt) *notebookEmojiFile {
	font, err := sfnt.ParseReaderAt(file)
	if err != nil {
		return nil
	}
	var header [12]byte
	if _, err := file.ReadAt(header[:], 0); err != nil {
		return nil
	}
	src := &notebookEmojiFile{file: file, font: font}
	u16, u32 := binary.BigEndian.Uint16, binary.BigEndian.Uint32
	for i := int64(0); i < int64(u16(header[4:])); i++ {
		var entry [16]byte
		if _, err := file.ReadAt(entry[:], 12+16*i); err != nil {
			return nil
		}
		offset, size := int64(u32(entry[8:])), int64(u32(entry[12:]))
		switch tag := string(entry[:4]); tag {
		case "CBLC", "COLR", "CPAL":
			if size < 8 || size > 4<<20 {
				return nil
			}
			data := make([]byte, size)
			if _, err := file.ReadAt(data, offset); err != nil {
				return nil
			}
			switch tag {
			case "CBLC":
				src.index = data
			case "COLR":
				src.colr = data
			case "CPAL":
				src.cpal = data
			}
		case "CBDT":
			src.bitmap, src.length = offset, size
		}
	}
	if (len(src.index) < 8 || src.length == 0) && (len(src.colr) < 14 || len(src.cpal) < 14) {
		return nil
	}
	return src
}

func (font *notebookEmojiFont) glyph(r rune) image.Image {
	if glyph, ok := font.cache[r]; ok {
		return glyph
	}
	if len(font.cache) >= 128 {
		clear(font.cache)
	}
	var glyph image.Image
	if font.system != nil {
		glyph = font.system.readGlyph(r)
	}
	// Some native fonts return an outline even when the color layers are
	// unavailable. Check the pixels once per cache miss, not on every paint.
	if !notebookEmojiHasColor(glyph) {
		if font.fallback == nil {
			font.fallback = readNotebookEmojiFont(strings.NewReader(assets.NotebookEmoji))
		}
		if font.fallback != nil {
			if alt := font.fallback.readGlyph(r); alt != nil {
				glyph = alt
			}
		}
	}
	font.cache[r] = glyph
	return glyph
}

func notebookEmojiHasColor(img image.Image) bool {
	pixels, ok := img.(image.RGBA64Image)
	if !ok {
		return false
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := pixels.RGBA64At(x, y)
			if c.A > 0 && max(c.R, c.G, c.B)-min(c.R, c.G, c.B) > 8*257 {
				return true
			}
		}
	}
	return false
}

func (font *notebookEmojiFile) readGlyph(r rune) image.Image {
	glyph, err := font.font.GlyphIndex(nil, r)
	if err != nil || glyph == 0 {
		return nil
	}
	if len(font.colr) >= 14 && len(font.cpal) >= 14 {
		return font.layeredGlyph(glyph)
	}
	u16, u32 := binary.BigEndian.Uint16, binary.BigEndian.Uint32
	data := font.index
	strikes := min(int(u32(data[4:])), (len(data)-8)/48)
	for i := range strikes {
		strike := data[8+48*i : 56+48*i]
		if uint16(glyph) < u16(strike[40:]) || uint16(glyph) > u16(strike[42:]) {
			continue
		}
		base, entries := int(u32(strike)), int(u32(strike[8:]))
		if base < 0 || base > len(data) || entries > (len(data)-base)/8 {
			continue
		}
		for j := range entries {
			at := base + 8*j
			first, last := u16(data[at:]), u16(data[at+2:])
			if uint16(glyph) < first || uint16(glyph) > last {
				continue
			}
			section := base + int(u32(data[at+4:]))
			if section < base || section > len(data)-8 {
				continue
			}
			table := data[section:]
			number, start := int(glyph)-int(first), int64(u32(table[4:]))
			switch u16(table) {
			case 1:
				at := 8 + 4*number
				if at+8 <= len(table) {
					first, last := int64(u32(table[at:])), int64(u32(table[at+4:]))
					return font.decodeGlyph(start+first, last-first, u16(table[2:]))
				}
			case 3:
				at := 8 + 2*number
				if at+4 <= len(table) {
					return font.decodeGlyph(start+int64(u16(table[at:])), int64(u16(table[at+2:]))-int64(u16(table[at:])), u16(table[2:]))
				}
			}
		}
	}
	return nil
}

func (font *notebookEmojiFile) decodeGlyph(start, length int64, format uint16) image.Image {
	var metrics int64
	switch format {
	case 17:
		metrics = 5
	case 18:
		metrics = 8
	case 19:
	default:
		return nil
	}
	skip := metrics + 4
	if length <= skip || length > 256<<10 || start < 0 || start+length > font.length {
		return nil
	}
	pngData := io.NewSectionReader(font.file, font.bitmap+start+skip, length-skip)
	cfg, err := png.DecodeConfig(pngData)
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 256 || cfg.Height > 256 {
		return nil
	}
	pngData.Seek(0, io.SeekStart)
	img, err := png.Decode(pngData)
	if err != nil {
		return nil
	}
	size := max(cfg.Width, cfg.Height)
	scaled := image.NewRGBA(image.Rect(0, 0, max(1, cfg.Width*44/size), max(1, cfg.Height*44/size)))
	draw.CatmullRom.Scale(scaled, scaled.Bounds(), img, img.Bounds(), draw.Src, nil)
	return scaled
}

func isNotebookEmoji(r rune) bool {
	return r >= 0x1F300 && r <= 0x1FAFF ||
		r >= 0x2000 && r < 0x3000 && strings.ContainsRune("‼ℹ⌚⌨⏰☎☕♟⚙⚠⚡⚪⚫⚽⚾⛔⛰⛳⛵✅✈✏✨❄❌❓❗⭐", r)
}

func (c *notebookCanvas) emojiGlyph(r rune) image.Image {
	if c.emojiFont == nil {
		c.emojiFont = &notebookEmojiFont{system: openNotebookEmojiSource(), cache: make(map[rune]image.Image)}
	}
	return c.emojiFont.glyph(r)
}
