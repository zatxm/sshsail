//go:build darwin || windows

package main

import (
	"image"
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
func (a *workspace) newDisplay(*tab) (*surface, error) {
	return &surface{canvasFrame: canvasFrame{canvas: a.canvas}}, nil
}

// A desktop starts the replacement workspace after it exits.
func (a *workspace) deferStart(func()) bool { return false }

type surface struct {
	canvasFrame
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
	s.resizeFrame(size)
	s.fitView()
}
func (s *surface) Update(x, y, w, h int, pixels []byte, stride int) {
	s.updateFrame(x, y, w, h, pixels, stride)
}
func (s *surface) fitView() {
	s.fit = fitRemote(s.size, s.view)
	s.canvas.Refresh()
}
func (s *surface) drawDamage()         { s.canvas.Refresh() }
func (s *surface) paint(p *ui.Painter) { s.paintFrame(p, s.view, s.fit) }
