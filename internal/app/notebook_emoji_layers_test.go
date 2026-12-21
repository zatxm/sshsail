package app

import (
	"encoding/binary"
	"image"
	"image/color"
	"strings"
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
	font := notebookEmojiFont{system: src, cache: map[rune]image.Image{}}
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
	if src.readGlyph('A') != nil {
		t.Fatal("accepted a truncated layer table")
	}
}

type notebookTestEmojiSource struct{ img image.Image }

func (s notebookTestEmojiSource) readGlyph(rune) image.Image { return s.img }
func (notebookTestEmojiSource) close()                       {}

func TestNotebookEmojiFallback(t *testing.T) {
	for _, tc := range []struct {
		name         string
		pixel        color.RGBA
		wantFallback bool
	}{
		{"blank", color.RGBA{}, true},
		{"gray", color.RGBA{80, 80, 80, 255}, true},
		{"native", color.RGBA{230, 160, 0, 255}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			system := image.NewRGBA(image.Rect(3, 5, 10, 10))
			system.SetRGBA(4, 6, tc.pixel)
			font := notebookEmojiFont{system: notebookTestEmojiSource{system}, cache: map[rune]image.Image{}}
			img := font.glyph('😀')
			if !notebookEmojiHasColor(img) || img != font.glyph('😀') {
				t.Fatal("missing cached color glyph")
			}
			if usedFallback := img != system; usedFallback != tc.wantFallback {
				t.Fatalf("used fallback = %v, want %v", usedFallback, tc.wantFallback)
			}
		})
	}
}

func TestNotebookPickerEmojiUseSameLayout(t *testing.T) {
	font := notebookEmojiFont{cache: map[rune]image.Image{}}
	var count int
	for _, group := range notebookEmojiGroups {
		for _, r := range group.glyphs {
			img := font.glyph(r)
			if img == nil || img.Bounds().Empty() {
				t.Fatalf("missing bundled glyph %c", r)
			}
			if !notebookEmojiHasColor(img) && !strings.ContainsRune("🎬🖱🎧📞🔌💭⚫⚪🤍🖤🏴", r) {
				t.Errorf("unexpectedly monochrome bundled glyph %c", r)
			}
			count++
			if !isNotebookEmoji(r) {
				t.Fatalf("picker character %c would use a different font in the note", r)
			}
		}
	}
	t.Logf("verified %d picker glyphs", count)
}
