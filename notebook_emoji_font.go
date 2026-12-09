package main

import (
	"encoding/binary"
	"image"
	"image/png"
	"io"
	"os"

	"golang.org/x/image/draw"
	"golang.org/x/image/font/sfnt"
)

type notebookEmojiFont struct {
	file   *os.File
	font   *sfnt.Font
	index  []byte
	bitmap int64
	length int64
	cache  map[rune]image.Image
}

func openNotebookEmojiFont() *notebookEmojiFont {
	for _, path := range []string{
		"/usr/share/fonts/truetype/noto/NotoColorEmoji.ttf",
		"/usr/share/fonts/noto/NotoColorEmoji.ttf",
		"/usr/share/fonts/google-noto-emoji/NotoColorEmoji.ttf",
	} {
		if file, err := os.Open(path); err == nil {
			if font := readNotebookEmojiFont(file); font != nil {
				return font
			}
			file.Close()
		}
	}
	return nil
}

func readNotebookEmojiFont(file *os.File) *notebookEmojiFont {
	font, err := sfnt.ParseReaderAt(file)
	if err != nil {
		return nil
	}
	var header [12]byte
	if _, err := file.ReadAt(header[:], 0); err != nil {
		return nil
	}
	src := &notebookEmojiFont{file: file, font: font, cache: make(map[rune]image.Image)}
	u16, u32 := binary.BigEndian.Uint16, binary.BigEndian.Uint32
	for i := int64(0); i < int64(u16(header[4:])); i++ {
		var entry [16]byte
		if _, err := file.ReadAt(entry[:], 12+16*i); err != nil {
			return nil
		}
		offset, size := int64(u32(entry[8:])), int64(u32(entry[12:]))
		switch string(entry[:4]) {
		case "CBLC":
			if size < 8 || size > 1<<20 {
				return nil
			}
			src.index = make([]byte, size)
			if _, err := file.ReadAt(src.index, offset); err != nil {
				return nil
			}
		case "CBDT":
			src.bitmap, src.length = offset, size
		}
	}
	if len(src.index) < 8 || src.length == 0 {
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
	glyph := font.readGlyph(r)
	font.cache[r] = glyph
	return glyph
}

func (font *notebookEmojiFont) readGlyph(r rune) image.Image {
	glyph, err := font.font.GlyphIndex(nil, r)
	if err != nil || glyph == 0 {
		return nil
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

func (font *notebookEmojiFont) decodeGlyph(start, length int64, format uint16) image.Image {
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
	return r >= 0x1F300 && r <= 0x1FAFF
}

func (c *notebookCanvas) emojiGlyph(r rune) image.Image {
	if !c.emojiChecked {
		c.emojiFont = openNotebookEmojiFont()
		c.emojiChecked = true
	}
	if c.emojiFont == nil {
		return nil
	}
	return c.emojiFont.glyph(r)
}
