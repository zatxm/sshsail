package app

import (
	"encoding/binary"
	"image"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
)

func TestNotebookEmojiLayers(t *testing.T) {
	// Exercise the Windows path without depending on a proprietary system font.
	face, err := sfnt.Parse(goregular.TTF)
	if err != nil {
		t.Fatal(err)
	}
	src := &notebookEmojiFile{
		font: face,
		colr: []byte{
			0, 0, 0, 1, 0, 0, 0, 14, 0, 0, 0, 20, 0, 2,
			0, 0, 0, 0, 0, 2, // one character with two layers
			0, 0, 0, 0, 0, 0, 0, 1,
		},
		cpal: []byte{
			0, 0, 0, 2, 0, 1, 0, 2, 0, 0, 0, 14, 0, 0,
			0, 0, 255, 255, 255, 0, 0, 255, // red, blue
		},
	}
	for offset, r := range map[int]rune{14: 'A', 20: 'O', 24: 'I'} {
		g, err := face.GlyphIndex(nil, r)
		if err != nil || g == 0 {
			t.Fatalf("missing fixture glyph %q", r)
		}
		binary.BigEndian.PutUint16(src.colr[offset:], uint16(g))
	}
	font := notebookEmojiFont{notebookEmojiSource: src, cache: map[rune]image.Image{}}
	img := font.glyph('A')
	if img == nil || max(img.Bounds().Dx(), img.Bounds().Dy()) != 44 || img != font.glyph('A') {
		t.Fatal("layered glyph was not rendered and cached")
	}
	var red, blue bool
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			r, _, b, a := img.At(x, y).RGBA()
			red = red || a > 0 && r > b
			blue = blue || a > 0 && b > r
		}
	}
	if !red || !blue {
		t.Fatal("missing glyph layers")
	}
	src.colr = src.colr[:26]
	if font.readGlyph('A') != nil {
		t.Fatal("accepted a truncated layer table")
	}
}

func TestNotebookPickerEmojiUseSameLayout(t *testing.T) {
	for _, group := range notebookEmojiGroups {
		for _, r := range group.glyphs {
			if !isNotebookEmoji(r) {
				t.Fatalf("picker character %c would use a different font in the note", r)
			}
		}
	}
}
