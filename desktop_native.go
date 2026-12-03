//go:build darwin || windows

package main

import (
	"image"
	"math"
	"os"

	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) beginRestart(path string) error {
	a.restartPath = path
	a.app.Quit()
	return nil
}
func previousWorkspace() *os.File { return nil }

type desktop struct{}
type platformTab struct{}

func (a *workspace) initDesktop(string, *os.File) error { return nil }
func (a *workspace) closeDesktop()                      {}
func (a *workspace) fileDialogParent() any              { return nil }
func (a *workspace) newDisplay(*tab) (*surface, error)  { return &surface{canvas: a.canvas}, nil }

type surface struct {
	canvas    *ui.Element
	frame     *image.RGBA
	size      image.Point
	view, fit image.Rectangle
}

func (s *surface) close()                           { s.frame = nil }
func (s *surface) layout(_ image.Rectangle, _ bool) {}
func (s *surface) clipAppOverlay(image.Rectangle)   {}
func (s *surface) Resize(w, h int) {
	size := image.Pt(w, h)
	if size == s.size {
		return
	}
	s.size = size
	s.frame = image.NewRGBA(image.Rectangle{Max: size})
	s.fitView()
}
func (s *surface) Update(x, y, w, h int, pixels []byte, stride int) {
	for j := 0; j < h; j++ {
		dst := s.frame.Pix[s.frame.PixOffset(x, y+j):][:w*4]
		src := pixels[j*stride:][:w*4]
		for i := 0; i < len(dst); i += 4 {
			dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i+2], src[i+1], src[i], 255
		}
	}
}
func (s *surface) fitView() {
	defer s.canvas.Refresh()
	if s.size.X == 0 || s.size.Y == 0 || s.view.Empty() {
		s.fit = image.Rectangle{}
		return
	}
	vw, vh := s.view.Dx(), s.view.Dy()
	k := min(float64(vw)/float64(s.size.X), float64(vh)/float64(s.size.Y))
	w, h := max(1, int(math.Round(k*float64(s.size.X)))), max(1, int(math.Round(k*float64(s.size.Y))))
	s.fit = image.Rect(0, 0, w, h).Add(image.Pt((vw-w)/2, (vh-h)/2))
}
func (s *surface) drawDamage() { s.canvas.Refresh() }
func (s *surface) paint(p *ui.Painter) {
	r := p.Bounds()
	p.Rect(r, ui.RGB(23, 23, 23))
	if s.frame == nil || s.fit.Empty() || s.view.Empty() {
		return
	}
	k := r.W / float32(s.view.Dx())
	p.Image(s.frame, ui.Rect{X: float32(s.fit.Min.X) * k, Y: float32(s.fit.Min.Y) * k, W: float32(s.fit.Dx()) * k, H: float32(s.fit.Dy()) * k})
}
