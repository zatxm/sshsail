package orders

import "image"

const savedPixels = 480 * 480

// DesktopSaveCache stores saved framebuffer regions in the linear RDP save area.
type DesktopSaveCache struct {
	pixels []byte
}

func (c *DesktopSaveCache) Save(offset uint32, left, top, right, bottom int, fb []byte, fbW, fbH int) {
	start, end, row, clip := savedArea(offset, left, top, right, bottom, fb, fbW, fbH)
	if clip.Empty() {
		return
	}
	if end > cap(c.pixels) {
		replacement := make([]byte, end, min(savedPixels*4, max(end, 2*cap(c.pixels))))
		copy(replacement, c.pixels)
		c.pixels = replacement
	} else if end > len(c.pixels) {
		c.pixels = c.pixels[:end]
	}
	saved := c.pixels[start:end]
	clear(saved)
	for y := clip.Min.Y; y < clip.Max.Y; y++ {
		screen := (fbH-1-y)*fbW*4 + clip.Min.X*4
		cache := (y-top)*row + (clip.Min.X-left)*4
		n := clip.Dx() * 4
		copy(saved[cache:cache+n], fb[screen:screen+n])
	}
}

func (c *DesktopSaveCache) Restore(offset uint32, left, top, right, bottom int, fb []byte, fbW, fbH int) (x, y, w, h int) {
	start, end, row, clip := savedArea(offset, left, top, right, bottom, fb, fbW, fbH)
	if clip.Empty() || end > len(c.pixels) {
		return 0, 0, 0, 0
	}
	saved := c.pixels[start:end]
	for y := clip.Min.Y; y < clip.Max.Y; y++ {
		screen := (fbH-1-y)*fbW*4 + clip.Min.X*4
		cache := (y-top)*row + (clip.Min.X-left)*4
		n := clip.Dx() * 4
		copy(fb[screen:screen+n], saved[cache:cache+n])
	}
	return clip.Min.X, clip.Min.Y, clip.Dx(), clip.Dy()
}

func savedArea(offset uint32, left, top, right, bottom int, fb []byte, fbW, fbH int) (start, end, row int, clip image.Rectangle) {
	if offset >= savedPixels || left > right || top > bottom ||
		fbW <= 0 || fbH <= 0 || fbH > len(fb)/4/fbW {
		return
	}
	w, h := right-left+1, bottom-top+1
	if w <= 0 || h <= 0 || h > (savedPixels-int(offset))/w {
		return
	}
	start = int(offset) * 4
	row = w * 4
	end = start + row*h
	clip = image.Rect(left, top, right+1, bottom+1).Intersect(image.Rect(0, 0, fbW, fbH))
	return
}
