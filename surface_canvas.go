package main

import (
	"image"
	"math"

	"github.com/zatxm/fego/v26/ui"
)

// canvasFrame shows a remote framebuffer inside the workspace canvas, for
// desktops where the app cannot embed a child window.
type canvasFrame struct {
	canvas *ui.Element
	frame  *image.RGBA
}

func (c *canvasFrame) resizeFrame(size image.Point) {
	c.frame = image.NewRGBA(image.Rectangle{Max: size})
}

// updateFrame copies BGRX remote pixels into the opaque RGBA frame.
func (c *canvasFrame) updateFrame(x, y, w, h int, pixels []byte, stride int) {
	if c.frame == nil {
		return
	}
	r := image.Rect(x, y, x+w, y+h).Intersect(c.frame.Rect)
	for j := r.Min.Y; j < r.Max.Y; j++ {
		dst := c.frame.Pix[c.frame.PixOffset(r.Min.X, j):][:r.Dx()*4]
		src := pixels[(j-y)*stride+(r.Min.X-x)*4:][:r.Dx()*4]
		for i := 0; i < len(dst); i += 4 {
			dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i+2], src[i+1], src[i], 255
		}
	}
}

func (c *canvasFrame) paintFrame(p *ui.Painter, view, fit image.Rectangle) {
	r := p.Bounds()
	p.Rect(r, ui.RGB(23, 23, 23))
	if c.frame == nil || fit.Empty() || view.Empty() {
		return
	}
	k := r.W / float32(view.Dx())
	p.Image(c.frame, ui.Rect{X: float32(fit.Min.X) * k, Y: float32(fit.Min.Y) * k, W: float32(fit.Dx()) * k, H: float32(fit.Dy()) * k})
}

// fitRemote centers size in view, preserving its aspect ratio.
func fitRemote(size image.Point, view image.Rectangle) image.Rectangle {
	if size.X <= 0 || size.Y <= 0 || view.Empty() {
		return image.Rectangle{}
	}
	vw, vh := view.Dx(), view.Dy()
	k := min(float64(vw)/float64(size.X), float64(vh)/float64(size.Y))
	w, h := max(1, int(math.Round(k*float64(size.X)))), max(1, int(math.Round(k*float64(size.Y))))
	return image.Rect(0, 0, w, h).Add(image.Pt((vw-w)/2, (vh-h)/2))
}
