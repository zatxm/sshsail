package main

import (
	"errors"
	xr "github.com/jezek/xgb/render"
	x "github.com/jezek/xgb/xproto"
	"image"
	"math"
)

// The protocol decoder owns the local framebuffer. On X11, keep the display
// copy on the X server and upload damage in bounded bands, including on
// XWayland. Native Wayland has no child windows; the workspace canvas paints
// the frame instead.
type surface struct {
	canvasFrame
	visible           bool
	overlayClip       image.Rectangle
	overlayClipSize   image.Point
	geometry          image.Rectangle
	maxPayload        int
	d                 *desktop
	window            x.Window
	gc                x.Gcontext
	pix               x.Pixmap
	src, dst          xr.Picture
	format            xr.Pictformat
	size              image.Point
	view, fit, damage image.Rectangle
	buffer            []byte
}

func newSurface(d *desktop, w x.Window) (*surface, error) {
	if err := xr.Init(d.c); err != nil {
		return nil, err
	}
	if _, err := xr.QueryVersion(d.c, 0, 11).Reply(); err != nil {
		return nil, err
	}
	formats, err := xr.QueryPictFormats(d.c).Reply()
	if err != nil {
		return nil, err
	}
	setup := x.Setup(d.c)
	screen := setup.DefaultScreen(d.c)
	s := &surface{d: d, window: w, maxPayload: min(240<<10, int(setup.MaximumRequestLength)*4-32)}
	for _, sc := range formats.Screens {
		for _, dep := range sc.Depths {
			for _, v := range dep.Visuals {
				if v.Visual == screen.RootVisual {
					s.format = v.Format
				}
			}
		}
	}
	if s.format == 0 || screen.RootDepth != 24 {
		return nil, errors.New("远程桌面需要24位X11 TrueColor显示")
	}
	if s.dst, err = xr.NewPictureId(d.c); err != nil {
		return nil, err
	}
	if err = xr.CreatePictureChecked(d.c, s.dst, x.Drawable(w), s.format, 0, nil).Check(); err != nil {
		return nil, err
	}
	if s.gc, err = x.NewGcontextId(d.c); err == nil {
		err = x.CreateGCChecked(d.c, s.gc, x.Drawable(w), 0, nil).Check()
	}
	if err != nil {
		xr.FreePicture(d.c, s.dst)
		return nil, err
	}
	x.ChangeWindowAttributes(d.c, w, x.CwBackPixel|x.CwEventMask, []uint32{0x171717, x.EventMaskExposure})
	return s, nil
}
func (s *surface) freeSource() {
	if s.src != 0 {
		xr.FreePicture(s.d.c, s.src)
		s.src = 0
	}
	if s.pix != 0 {
		x.FreePixmap(s.d.c, s.pix)
		s.pix = 0
	}
}
func (s *surface) close() {
	s.buffer = nil
	if s.canvas != nil {
		s.frame = nil
		return
	}
	s.freeSource()
	xr.FreePicture(s.d.c, s.dst)
	x.FreeGC(s.d.c, s.gc)
	x.DestroyWindow(s.d.c, s.window)
}
func (s *surface) Resize(w, h int) {
	if s.size == image.Pt(w, h) {
		return
	}
	if s.canvas != nil {
		s.size = image.Pt(w, h)
		s.resizeFrame(s.size)
		s.fitView()
		return
	}
	s.freeSource()
	s.size = image.Pt(w, h)
	s.damage = image.Rectangle{}
	if w < 1 || h < 1 {
		return
	}
	c := s.d.c
	s.pix, _ = x.NewPixmapId(c)
	s.src, _ = xr.NewPictureId(c)
	x.CreatePixmap(c, 24, s.pix, x.Drawable(s.window), uint16(w), uint16(h))
	xr.CreatePicture(c, s.src, x.Drawable(s.pix), s.format, 0, nil)
	s.fitView()
}
func (s *surface) Update(left, top, w, h int, p []byte, stride int) {
	if s.canvas != nil {
		s.updateFrame(left, top, w, h, p, stride)
		return
	}
	if s.pix == 0 || w < 1 || h < 1 {
		return
	}
	s.damage = s.damage.Union(image.Rect(left, top, left+w, top+h))
	rowBytes := w * 4
	rows := max(1, s.maxPayload/rowBytes)
	for y := 0; y < h; y += rows {
		n := min(h-y, rows)
		data := p[y*stride:]
		if stride == rowBytes || n == 1 {
			data = data[:n*rowBytes]
		} else {
			bytes := n * rowBytes
			if cap(s.buffer) < bytes {
				s.buffer = make([]byte, bytes)
			}
			data = s.buffer[:bytes]
			for i := range n {
				copy(data[i*rowBytes:(i+1)*rowBytes], p[(y+i)*stride:(y+i)*stride+rowBytes])
			}
		}
		x.PutImage(s.d.c, x.ImageFormatZPixmap, x.Drawable(s.pix), s.gc, uint16(w), uint16(n), int16(left), int16(top+y), 0, 24, data)
	}
}
func (s *surface) fitView() {
	if s.canvas != nil {
		s.fit = fitRemote(s.size, s.view)
		s.canvas.Refresh()
		return
	}
	if s.src == 0 || s.view.Empty() {
		return
	}
	w, h := s.size.X, s.size.Y
	vw, vh := s.view.Dx(), s.view.Dy()
	ratio := min(float64(vw)/float64(w), float64(vh)/float64(h))
	dw, dh := max(1, int(math.Round(float64(w)*ratio))), max(1, int(math.Round(float64(h)*ratio)))
	left, top := (vw-dw)/2, (vh-dh)/2
	s.fit = image.Rect(left, top, left+dw, top+dh)
	xr.SetPictureTransform(s.d.c, s.src, xr.Transform{Matrix11: xr.Fixed(float64(w) * 65536 / float64(dw)), Matrix22: xr.Fixed(float64(h) * 65536 / float64(dh)), Matrix33: 65536})
	xr.SetPictureFilter(s.d.c, s.src, 8, "bilinear", nil)
	x.ClearArea(s.d.c, false, s.window, 0, 0, 0, 0)
	s.draw(s.fit)
}

// Convert source damage to destination pixels using the same 16.16 transform
// as XRender. Bilinear sampling includes the neighboring source pixel.
func scaledDamage(damage image.Rectangle, size image.Point, fit image.Rectangle) image.Rectangle {
	if fit.Empty() || damage.Empty() || size.X <= 0 || size.Y <= 0 {
		return image.Rectangle{}
	}
	bounds := image.Rectangle{Max: size}
	r := damage.Inset(-1).Intersect(bounds)
	if r.Empty() {
		return image.Rectangle{}
	}
	stepX, stepY := (size.X<<16)/fit.Dx(), (size.Y<<16)/fit.Dy()
	dest := image.Rect((r.Min.X<<16)/stepX, (r.Min.Y<<16)/stepY, ((r.Max.X<<16)+stepX-1)/stepX, ((r.Max.Y<<16)+stepY-1)/stepY)
	return dest.Add(fit.Min).Intersect(fit)
}
func (s *surface) drawDamage() {
	if s.canvas != nil {
		s.canvas.Refresh()
		return
	}
	s.draw(scaledDamage(s.damage, s.size, s.fit))
	s.damage = image.Rectangle{}
}
func (s *surface) draw(r image.Rectangle) {
	if s.src == 0 || r.Empty() {
		return
	}
	origin := r.Min.Sub(s.fit.Min)
	xr.Composite(s.d.c, xr.PictOpSrc, s.src, 0, s.dst, int16(origin.X), int16(origin.Y), 0, 0, int16(r.Min.X), int16(r.Min.Y), uint16(r.Dx()), uint16(r.Dy()))
}
