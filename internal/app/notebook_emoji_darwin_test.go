package app

import "testing"

func TestNotebookAppleColorEmoji(t *testing.T) {
	src := openNotebookEmojiSource()
	if src == nil {
		t.Fatal("Apple Color Emoji unavailable")
	}
	defer src.close()
	for _, r := range "😀🐸☕" {
		img := src.readGlyph(r)
		if img == nil {
			t.Fatalf("no image for %c", r)
		}
		b := img.Bounds()
		colored := false
		for y := b.Min.Y; y < b.Max.Y && !colored; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				red, green, blue, alpha := img.At(x, y).RGBA()
				if alpha != 0 && (red != green || green != blue) {
					colored = true
					break
				}
			}
		}
		if !colored {
			t.Errorf("no colored pixels for %c", r)
		}
	}
}
