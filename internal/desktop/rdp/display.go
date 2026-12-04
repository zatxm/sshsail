package rdp

import (
	"image"
	"sync"

	"github.com/zatxm/sshsail/internal/desktop"
	rdpcore "github.com/zatxm/sshsail/internal/rdpcore"
)

// rdpcore owns the decoded pixels. Only changed coordinates cross from its
// receive loop to the UI goroutine, which borrows one reusable strip of pixels.
type displayState struct {
	mu     sync.Mutex
	bounds image.Rectangle
	resize bool
	damage desktop.Damage
	band   []byte
}

func (d *displayState) setBounds(r image.Rectangle) {
	d.bounds = r
	d.resize = true
	d.damage = desktop.Damage{}
	d.damage.Add(r)
}
func (s *Session) bindDisplay() {
	s.client.OnDamage(s.invalidate)
	s.client.OnPointer(s.onPointer)
	s.client.OnResize(func(w, h int) { s.invalidate(0, 0, w, h); _ = s.client.RefreshRect(0, 0, w, h) })
}
func (s *Session) invalidate(x, y, w, h int) {
	width, height := s.client.FramebufferDims()
	bounds := image.Rect(0, 0, width, height)
	if bounds.Empty() {
		return
	}
	r := image.Rectangle{Min: image.Pt(x, y), Max: image.Pt(x+w, y+h)}.Intersect(bounds)
	d := &s.screen
	d.mu.Lock()
	resized := d.bounds != bounds
	if resized {
		d.setBounds(bounds)
	} else if !d.resize {
		d.damage.Add(r)
	}
	d.mu.Unlock()
	if resized || !r.Empty() {
		s.wake()
	}
}
func (s *Session) Size() (int, int) {
	d := &s.screen
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bounds.Dx(), d.bounds.Dy()
}
func (s *Session) Present(dst desktop.Presenter) bool {
	d := &s.screen
	d.mu.Lock()
	dirty, bounds, resize := d.damage, d.bounds, d.resize
	d.damage, d.resize = desktop.Damage{}, false
	n := 0
	for _, r := range dirty.Rectangles() {
		n = max(n, 4*r.Dx()*min(64, r.Dy()))
	}
	if cap(d.band) < n {
		d.band = make([]byte, n)
	}
	band := d.band
	d.mu.Unlock()
	if resize {
		dst.Resize(bounds.Dx(), bounds.Dy())
	}
	for _, r := range dirty.Rectangles() {
		rows := min(64, r.Dy())
		s.client.ReadRectBGRA(band[:4*r.Dx()*rows], r.Min.X, r.Min.Y, r.Dx(), r.Dy(), rows, dst.Update)
	}
	return resize || len(dirty.Rectangles()) > 0
}
func (s *Session) SetActive(active bool) { _ = s.client.SetOutputSuppressed(!active) }
func (s *Session) CanResize() bool       { return s.client.CanResize() }
func (s *Session) Resize(w, h int, scale float32) error {
	w, h = clampSize(w, h)
	return s.client.ResizeDisplay(w, h, scalePercent(scale))
}
func (s *Session) onPointer(p *rdpcore.PointerUpdate) {
	kind := desktop.PointerHidden
	var shape desktop.PointerShape
	switch p.Type {
	case rdpcore.PointerNull:
	case rdpcore.PointerDefault:
		kind = desktop.PointerSystem
	case rdpcore.PointerShape:
		w, h := int(p.Width), int(p.Height)
		if w > 0 && h > 0 && int64(w)*int64(h)*4 <= int64(len(p.Data)) {
			pixels := make([]byte, w*h*4)
			for i := 0; i < len(pixels); i += 4 {
				pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = p.Data[i+2], p.Data[i+1], p.Data[i], p.Data[i+3]
			}
			kind = desktop.PointerBitmap
			shape = desktop.PointerShape{Width: w, Height: h, HotX: int(p.HotSpotX), HotY: int(p.HotSpotY), BGRA: pixels}
		}
	default:
		return // Includes cache misses. The core resolves successful hits.
	}
	s.mu.Lock()
	select {
	case <-s.done:
		s.mu.Unlock()
		return
	default:
	}
	s.cursor, s.cursorKind = shape, kind
	s.cursorRevision++
	s.mu.Unlock()
	s.wake()
}
func (s *Session) PointerShape() (desktop.PointerKind, desktop.PointerShape, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursorKind, s.cursor, s.cursorRevision
}
