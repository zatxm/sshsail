package app

import (
	"errors"
	"image"
	"os"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/shape"
	x "github.com/jezek/xgb/xproto"
	"github.com/zatxm/fego/v26/ui"
	"go.uber.org/zap"
)

// Fego owns the top-level window. Remote desktop surfaces use X11 children.
type desktop struct {
	c                            *xgb.Conn
	root, window                 x.Window
	stateAtom                    x.Atom
	shapeChecked, shapeSupported bool
}

func openDesktop(title string) (*desktop, error) {
	xgb.Logger, _ = zap.NewStdLogAt(zap.L().Named("xgb"), zap.WarnLevel)
	c, err := xgb.NewConn()
	if err != nil {
		return nil, err
	}
	d := &desktop{c: c, root: x.Setup(c).DefaultScreen(c).Root}
	atom := func(name string) x.Atom {
		a, e := x.InternAtom(c, false, uint16(len(name)), name).Reply()
		if e != nil {
			return 0
		}
		return a.Atom
	}
	name := atom("_NET_WM_NAME")
	match := func(w x.Window) bool {
		r, e := x.GetProperty(c, false, w, name, x.GetPropertyTypeAny, 0, 64).Reply()
		return e == nil && string(r.Value) == title
	}
	list, _ := x.GetProperty(c, false, d.root, atom("_NET_CLIENT_LIST"), x.AtomWindow, 0, 16384).Reply()
	if list != nil {
		for i := 0; i+4 <= len(list.Value); i += 4 {
			w := x.Window(xgb.Get32(list.Value[i:]))
			if match(w) {
				d.window = w
				break
			}
		}
	}
	// A freshly mapped window can precede the WM's client list or be reparented inside a frame.
	if d.window == 0 {
		var search func(x.Window, int) x.Window
		search = func(parent x.Window, depth int) x.Window {
			tree, e := x.QueryTree(c, parent).Reply()
			if e != nil {
				return 0
			}
			for i := len(tree.Children) - 1; i >= 0; i-- {
				w := tree.Children[i]
				if match(w) {
					return w
				}
				if depth > 0 {
					if found := search(w, depth-1); found != 0 {
						return found
					}
				}
			}
			return 0
		}
		d.window = search(d.root, 2)
	}
	if d.window == 0 {
		c.Close()
		return nil, errors.New("未找到SshSail的X11窗口")
	}
	d.stateAtom = atom("_NET_WM_STATE")
	if err := x.ChangeWindowAttributesChecked(c, d.window, x.CwEventMask, []uint32{x.EventMaskPropertyChange}).Check(); err != nil {
		c.Close()
		return nil, err
	}
	return d, nil
}
func (d *desktop) container() (x.Window, error) {
	w, err := x.NewWindowId(d.c)
	if err != nil {
		return 0, err
	}
	err = x.CreateWindowChecked(d.c, 0, w, d.window, 0, 0, 1, 1, 0, x.WindowClassInputOutput, 0, x.CwBackPixel|x.CwEventMask, []uint32{0xffffff, x.EventMaskSubstructureNotify}).Check()
	return w, err
}
func (d *desktop) geometry(w x.Window, r image.Rectangle) {
	x.ConfigureWindow(d.c, w, x.ConfigWindowX|x.ConfigWindowY|x.ConfigWindowWidth|x.ConfigWindowHeight, []uint32{uint32(r.Min.X), uint32(r.Min.Y), uint32(max(1, r.Dx())), uint32(max(1, r.Dy()))})
}
func (d *desktop) events(post func(func()), expose func(x.Window), windowStateChanged func()) {
	for {
		ev, err := d.c.WaitForEvent()
		if ev == nil && err == nil {
			return
		}
		if err != nil {
			zap.L().Warn("X11事件错误", zap.Error(err))
			continue
		}
		switch e := ev.(type) {
		case x.PropertyNotifyEvent:
			if e.Window == d.window && e.Atom == d.stateAtom {
				post(windowStateChanged)
			}
		case x.ExposeEvent:
			if e.Count == 0 {
				post(func() { expose(e.Window) })
			}

		}
	}
}
func (a *workspace) expose(id x.Window) {
	if a.active != nil && a.active.parent == id && a.active.remote != nil && a.active.visible {
		s := a.active.remote.surface
		s.draw(s.fit)
	}
}

type platformTab struct{ parent x.Window }

func (a *workspace) initDesktop(title string, previous *os.File) (err error) {
	if a.nativeWayland() {
		a.restartHandoff = previous
		return nil
	}
	a.d, err = openDesktop(title)
	if err != nil {
		return err
	}
	a.titleMove, a.titleMinimize = a.w.UseClientTitleBar()
	if a.titleMove != nil {
		a.titleBar.Children(a.windowTitleBar()).Hidden(false)
	}
	go a.d.events(a.post, a.expose, a.captureWindowState)
	if previous != nil {
		if err := a.d.finishRestart(previous); err != nil {
			return err
		}
		a.w.Activate()
	}
	return nil
}

func (a *workspace) closeDesktop() {
	if a.d != nil {
		a.d.c.Close()
	}
}
func (a *workspace) fileDialogParent() any {
	if a.d != nil {
		return int(a.d.window)
	}
	return nil
}

// deferStart runs launch after a restarted workspace has handed over. Native
// Wayland cannot query map state, so the handover waits for the first frame.
func (a *workspace) deferStart(launch func()) bool {
	parent := a.restartHandoff
	if parent == nil {
		return false
	}
	a.w.OnReady(func() {
		go func() {
			if err := handOff(parent); err != nil {
				zap.L().Warn("等待旧窗口退出失败", zap.Error(err))
			}
			a.post(func() {
				a.restartHandoff = nil
				a.w.Activate()
				launch()
			})
		}()
	})
	return true
}

func (a *workspace) newDisplay(t *tab) (*surface, error) {
	if a.d == nil {
		return &surface{canvasFrame: canvasFrame{canvas: a.canvas}}, nil
	}
	w, err := a.d.container()
	if err != nil {
		return nil, err
	}
	s, err := newSurface(a.d, w)
	if err != nil {
		x.DestroyWindow(a.d.c, w)
		return nil, err
	}
	t.parent = w
	return s, nil
}
func (s *surface) paint(p *ui.Painter) {
	if s.canvas != nil {
		s.paintFrame(p, s.view, s.fit)
	}
}

// The remote desktop is a child window. Leave the parent visible where the
// progress card overlaps it without resizing the remote framebuffer.
func (s *surface) clipAppOverlay(overlay image.Rectangle) {
	if s.canvas != nil {
		return
	}
	hole := overlay.Intersect(s.geometry).Sub(s.geometry.Min)
	size := s.geometry.Size()
	if hole == s.overlayClip && (hole.Empty() || size == s.overlayClipSize) {
		return
	}
	s.overlayClip, s.overlayClipSize = hole, size
	if !s.d.shapeChecked {
		s.d.shapeChecked = true
		s.d.shapeSupported = shape.Init(s.d.c) == nil
	}
	if !s.d.shapeSupported {
		return
	}
	if hole.Empty() {
		shape.Mask(s.d.c, shape.SoSet, shape.SkBounding, s.window, 0, 0, 0)
		return
	}
	parts := [4]image.Rectangle{
		image.Rect(0, 0, size.X, hole.Min.Y),
		image.Rect(0, hole.Max.Y, size.X, size.Y),
		image.Rect(0, hole.Min.Y, hole.Min.X, hole.Max.Y),
		image.Rect(hole.Max.X, hole.Min.Y, size.X, hole.Max.Y),
	}
	var clips [4]x.Rectangle
	n := 0
	for _, r := range parts {
		if !r.Empty() {
			clips[n] = x.Rectangle{X: int16(r.Min.X), Y: int16(r.Min.Y), Width: uint16(r.Dx()), Height: uint16(r.Dy())}
			n++
		}
	}
	shape.Rectangles(s.d.c, shape.SoSet, shape.SkBounding, x.ClipOrderingUnsorted, s.window, 0, 0, clips[:n])
}

func (s *surface) layout(rect image.Rectangle, show bool) {
	if s.canvas != nil {
		return
	}
	if show && s.geometry != rect {
		s.d.geometry(s.window, rect)
		s.geometry = rect
	}
	if s.visible == show {
		return
	}
	s.visible = show
	if show {
		x.MapWindow(s.d.c, s.window)
	} else {
		x.UnmapWindow(s.d.c, s.window)
	}
}
