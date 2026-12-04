package desktop

import (
	"image"
	"sync"
)

// Frame stores packed BGRX pixels. Present borrows their backing array only
// while it holds the lock, so small updates need no additional full-size copy.
type Frame struct {
	mu     sync.Mutex
	bounds image.Rectangle
	pixels []byte
	damage Damage
	reset  bool
	notify func()
}

func NewFrame(notify func()) *Frame { return &Frame{notify: notify} }

func (f *Frame) Size() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bounds.Dx(), f.bounds.Dy()
}

// Release drops the frame after the decoder stops updating it.
func (f *Frame) Release() {
	f.mu.Lock()
	f.bounds, f.damage = image.Rectangle{}, Damage{}
	f.pixels, f.reset = nil, false
	f.mu.Unlock()
}

func (f *Frame) Resize(w, h int) {
	// RFB validates dimensions on receipt. Also keep allocations bounded when
	// Frame is used directly or is handed invalid sizes by another backend.
	if w < 0 || h < 0 || w > 16384 || h > 16384 || int64(w)*int64(h) > 7680*4320 {
		w, h = 0, 0
	}
	f.mu.Lock()
	f.bounds = image.Rect(0, 0, w, h)
	f.pixels = nil
	f.damage, f.reset = Damage{}, true
	f.mu.Unlock()
	f.wakeup()
}

func (f *Frame) wakeup() {
	if f.notify != nil {
		f.notify()
	}
}

func region(x, y, w, h int) image.Rectangle {
	if w <= 0 || h <= 0 {
		return image.Rectangle{}
	}
	return image.Rectangle{Min: image.Pt(x, y), Max: image.Pt(x+w, y+h)}
}

func (f *Frame) paint(area image.Rectangle, draw func(image.Rectangle, int) bool) {
	f.mu.Lock()
	visible := area.Intersect(f.bounds)
	if visible.Empty() {
		f.mu.Unlock()
		return
	}
	stride := 4 * f.bounds.Dx()
	if f.pixels == nil {
		f.pixels = make([]byte, stride*f.bounds.Dy())
	}
	ok := draw(visible, stride)
	if ok {
		if f.reset {
			visible = f.bounds
			f.damage = Damage{}
		}
		f.damage.Add(visible)
	}
	f.mu.Unlock()
	if ok {
		f.wakeup()
	}
}

func (f *Frame) Update(x, y, w, h int, src []byte, pitch int) {
	if w <= 0 || h <= 0 || w > len(src)/4 || pitch/4 < w || h-1 > (len(src)-4*w)/pitch {
		return
	}
	f.paint(region(x, y, w, h), func(r image.Rectangle, stride int) bool {
		i := (r.Min.Y-y)*pitch + 4*(r.Min.X-x)
		j := r.Min.Y*stride + 4*r.Min.X
		for range r.Dy() {
			copy(f.pixels[j:], src[i:i+4*r.Dx()])
			i += pitch
			j += stride
		}
		return true
	})
}

func (f *Frame) Fill(x, y, w, h int, b, g, red byte) {
	f.paint(region(x, y, w, h), func(r image.Rectangle, stride int) bool {
		off := r.Min.Y*stride + 4*r.Min.X
		line := f.pixels[off : off+4*r.Dx()]
		copy(line, []byte{b, g, red, 0})
		for n := 4; n < len(line); {
			n += copy(line[n:], line[:n])
		}
		for range r.Dy() - 1 {
			off += stride
			copy(f.pixels[off:], line)
		}
		return true
	})
}

func (f *Frame) Copy(x, y, w, h, fromX, fromY int) {
	dst, src := region(x, y, w, h), region(fromX, fromY, w, h)
	f.paint(dst, func(r image.Rectangle, stride int) bool {
		if r != dst || src.Empty() || !src.In(f.bounds) {
			return false
		}
		i, j := fromY*stride+fromX*4, y*stride+x*4
		if y > fromY {
			i += (h - 1) * stride
			j += (h - 1) * stride
			stride = -stride
		}
		for range h {
			copy(f.pixels[j:j+w*4], f.pixels[i:i+w*4])
			i += stride
			j += stride
		}
		return true
	})
}

func (f *Frame) Present(dst Presenter) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Wait for the first decoded rectangle before publishing a nonempty
	// resize. The server can stay at 0x0 until screen sharing is approved.
	if len(f.damage.Rectangles()) == 0 && !(f.reset && f.bounds.Empty()) {
		return false
	}
	stride := f.bounds.Dx() * 4
	if f.reset {
		dst.Resize(f.bounds.Dx(), f.bounds.Dy())
		f.reset = false
	}
	for _, r := range f.damage.Rectangles() {
		dst.Update(r.Min.X, r.Min.Y, r.Dx(), r.Dy(), f.pixels[r.Min.Y*stride+4*r.Min.X:], stride)
	}
	f.damage = Damage{}
	return true
}
