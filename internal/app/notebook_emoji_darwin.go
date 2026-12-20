package app

import (
	"image"
	"runtime"
	"sync"
	"unicode/utf16"

	"github.com/ebitengine/purego"
)

// Resolve Core Text only when a notebook first needs a color glyph.
type macEmojiAPI struct {
	stringNew      func(uintptr, string, uint32) uintptr
	release        func(uintptr)
	fontNew        func(uintptr, float64, uintptr) uintptr
	glyphs         func(uintptr, *uint16, *uint16, int) bool
	draw           func(uintptr, *uint16, *[2]float64, int, uintptr)
	rgb            func() uintptr
	releaseRGB     func(uintptr)
	releaseContext func(uintptr)
	bitmap         func(*byte, int, int, int, int, uintptr, uint32) uintptr
}

var loadMacEmojiAPI = sync.OnceValue(func() *macEmojiAPI {
	api := &macEmojiAPI{}
	for framework, symbols := range map[string]map[string]any{
		"CoreFoundation": {
			"CFStringCreateWithCString": &api.stringNew,
			"CFRelease":                 &api.release,
		},
		"CoreText": {
			"CTFontCreateWithName":         &api.fontNew,
			"CTFontGetGlyphsForCharacters": &api.glyphs,
			"CTFontDrawGlyphs":             &api.draw,
		},
		"CoreGraphics": {
			"CGColorSpaceCreateDeviceRGB": &api.rgb,
			"CGColorSpaceRelease":         &api.releaseRGB,
			"CGBitmapContextCreate":       &api.bitmap,
			"CGContextRelease":            &api.releaseContext,
		},
	} {
		lib, err := purego.Dlopen("/System/Library/Frameworks/"+framework+".framework/"+framework, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			return nil
		}
		for name, fn := range symbols {
			addr, err := purego.Dlsym(lib, name)
			if err != nil {
				return nil
			}
			purego.RegisterFunc(fn, addr)
		}
	}
	return api
})

type macEmojiFont struct {
	*macEmojiAPI
	font, space uintptr
}

func openNotebookEmojiSource() notebookEmojiSource {
	api := loadMacEmojiAPI()
	if api == nil {
		return nil
	}
	const utf8Encoding = 0x08000100
	name := api.stringNew(0, "AppleColorEmoji", utf8Encoding)
	if name == 0 {
		return nil
	}
	defer api.release(name)
	font := api.fontNew(name, 44, 0)
	if font == 0 {
		return nil
	}
	space := api.rgb()
	if space == 0 {
		api.release(font)
		return nil
	}
	return &macEmojiFont{api, font, space}
}

func (f *macEmojiFont) close() {
	f.release(f.font)
	f.releaseRGB(f.space)
}

func (f *macEmojiFont) readGlyph(r rune) image.Image {
	chars := utf16.Encode([]rune{r})
	var glyphs [2]uint16
	// A supplementary character uses two UTF-16 units but one drawable glyph.
	f.glyphs(f.font, &chars[0], &glyphs[0], len(chars))
	if glyphs[0] == 0 {
		return nil
	}
	const size = 64
	const rgba = 0x4001 // 32-bit big endian, premultiplied alpha last
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	var pin runtime.Pinner
	pin.Pin(&img.Pix[0])
	defer pin.Unpin()
	ctx := f.bitmap(&img.Pix[0], size, size, 8, img.Stride, f.space, rgba)
	if ctx == 0 {
		return nil
	}
	f.draw(f.font, &glyphs[0], &[2]float64{8, 16}, 1, ctx)
	f.releaseContext(ctx)

	// Remove the baseline padding before fitting the glyph into the text line.
	var bounds image.Rectangle
	for y := range size {
		for x := range size {
			if img.Pix[y*img.Stride+x*4+3] != 0 {
				bounds = bounds.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if bounds.Empty() {
		return nil
	}
	return img.SubImage(bounds)
}
