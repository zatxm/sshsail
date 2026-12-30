package app

import (
	"math"
	"slices"
	"strings"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

const (
	notebookInkPointLimit  = 24000
	notebookInkStrokeLimit = 2048
	notebookInkUndoLimit   = 40
)

type notebookInkPoint [2]float32

type notebookStroke struct {
	Points    []notebookInkPoint
	Color     uint32
	Width     float32
	Highlight bool `json:",omitempty"`
	bounds    ui.Rect
}

func (s *notebookStroke) addPoint(p notebookInkPoint) {
	r := s.bounds
	if len(s.Points) == 0 {
		r = ui.Rect{X: p[0], Y: p[1]}
	}
	x, y := min(r.X, p[0]), min(r.Y, p[1])
	s.bounds = ui.Rect{X: x, Y: y, W: max(r.X+r.W, p[0]) - x, H: max(r.Y+r.H, p[1]) - y}
	s.Points = append(s.Points, p)
}

func (s *notebookStroke) measure() {
	points := s.Points
	s.Points = points[:0]
	for _, p := range points {
		s.addPoint(p)
	}
}

func (p notebookPage) inkPointCount() int {
	total := 0
	for _, stroke := range p.Ink {
		total += len(stroke.Points)
	}
	return total
}

func (p notebookPage) validInk() bool {
	if len(p.Ink) > notebookInkStrokeLimit || p.inkPointCount() > notebookInkPointLimit {
		return false
	}
	for _, stroke := range p.Ink {
		if len(stroke.Points) == 0 || stroke.Color > 0xFFFFFF || !(stroke.Width >= 1 && stroke.Width <= 24) {
			return false
		}
		for _, point := range stroke.Points {
			if !(point[0] >= 0 && point[0] <= 1000000 && point[1] >= 0 && point[1] <= 1000000) {
				return false
			}
		}
	}
	return true
}

type notebookInkTool uint8

const (
	notebookPen notebookInkTool = iota
	notebookHighlighter
	notebookEraser
)

type notebookInkStyle struct {
	color uint32
	width float32
}

type notebookInkItem struct {
	index  int
	stroke notebookStroke
}

type notebookInkEdit struct {
	erase bool
	items []notebookInkItem
}

type notebookDrawing struct {
	layer                    *ui.Element
	undoButton, redoButton   *ui.Element
	colorButton, widthButton *ui.Element
	toolButtons              [3]*ui.Element
	mode, mounted, active    bool
	tool, brush              notebookInkTool
	styles                   [2]notebookInkStyle
	live                     notebookStroke
	last                     notebookInkPoint
	erased                   map[int]bool
	undo, redo               []notebookInkEdit
	points                   int
	path                     ui.Path
}

func (c *notebookCanvas) initDrawing() {
	if c.drawing != nil {
		return
	}
	d := &notebookDrawing{
		styles: [2]notebookInkStyle{{color: 0x242424, width: 3}, {color: 0xF6DF21, width: 16}},
		points: c.page.inkPointCount(),
	}
	c.drawing = d
	for i := range c.page.Ink {
		c.page.Ink[i].measure()
	}
	d.layer = ui.Canvas(1, 1, c.paintInk).Fill()
}

func (c *notebookCanvas) drawingPointer(e fego.Event) bool {
	d := c.drawing
	if d == nil || !d.mode || c.drag.mode != "" {
		return false
	}
	r, scale := c.layer.Bounds(), c.scale()
	x, y := e.X/scale-r.X, e.Y/scale-r.Y
	inside := x >= 0 && x < r.W && y >= 0 && y < r.H
	at := notebookInkPoint{
		min(1000000, max(0, c.x+max(0, min(x, r.W))/c.zoom)),
		min(1000000, max(0, c.y+max(0, min(y, r.H))/c.zoom)),
	}
	switch e.Kind {
	case fego.PointerDown:
		if d.active {
			return true
		}
		if !inside || e.Button == 2 {
			return false
		}
		if e.Button != 1 {
			return true
		}
		if d.tool != notebookEraser && (len(c.page.Ink) >= notebookInkStrokeLimit || d.points >= notebookInkPointLimit) {
			c.message(c.host.tr("页面笔迹已达上限"))
			return true
		}
		d.active, d.last = true, at
		if d.tool == notebookEraser {
			c.eraseInk(at, at)
		} else {
			style := d.styles[d.brush]
			d.live = notebookStroke{Color: style.color, Width: style.width, Highlight: d.tool == notebookHighlighter}
			d.live.addPoint(at)
			d.layer.Refresh()
		}
		return true
	case fego.PointerMove:
		if inside {
			c.host.setNotebookCursor("crosshair")
		} else {
			c.host.setNotebookCursor("")
		}
		if d.active {
			c.extendInk(at, false)
		}
		return d.active || inside
	case fego.PointerUp:
		if !d.active {
			return inside && e.Button != 2
		}
		if e.Button != 1 {
			return true
		}
		c.extendInk(at, true)
		c.finishInk(true)
		return true
	case fego.PointerCancel:
		if d.active {
			c.finishInk(false)
			return true
		}
	case fego.Scroll:
		return d.active
	}
	return false
}

func (c *notebookCanvas) extendInk(at notebookInkPoint, final bool) {
	d := c.drawing
	if d.tool == notebookEraser {
		if at != d.last {
			c.eraseInk(d.last, at)
			d.last = at
		}
		return
	}
	if d.points+len(d.live.Points) >= notebookInkPointLimit {
		return
	}
	dx, dy := (at[0]-d.last[0])*c.zoom, (at[1]-d.last[1])*c.zoom
	if dx*dx+dy*dy >= 2.25 || (final && at != d.last) {
		d.live.addPoint(at)
		d.last = at
		d.layer.Refresh()
	}
}

func (c *notebookCanvas) eraseInk(from, to notebookInkPoint) {
	d := c.drawing
	changed := false
	for i, stroke := range c.page.Ink {
		if !d.erased[i] && stroke.inkHit(from, to, 5/c.zoom) {
			if d.erased == nil {
				d.erased = make(map[int]bool)
			}
			d.erased[i], changed = true, true
		}
	}
	if changed {
		d.layer.Refresh()
	}
}

func (c *notebookCanvas) finishInk(commit bool) {
	d := c.drawing
	if !d.active {
		return
	}
	var edit notebookInkEdit
	if commit {
		if len(d.live.Points) != 0 {
			edit.items = []notebookInkItem{{index: len(c.page.Ink), stroke: d.live}}
		} else if len(d.erased) != 0 {
			edit.erase = true
			edit.items = make([]notebookInkItem, 0, len(d.erased))
			for i := len(c.page.Ink) - 1; i >= 0; i-- {
				if d.erased[i] {
					edit.items = append(edit.items, notebookInkItem{index: i, stroke: c.page.Ink[i]})
				}
			}
		}
	}
	d.active, d.live, d.erased = false, notebookStroke{}, nil
	if len(edit.items) == 0 {
		d.layer.Refresh()
		return
	}
	if len(d.undo) == notebookInkUndoLimit {
		d.undo = slices.Delete(d.undo, 0, 1)
	}
	d.undo = append(d.undo, edit)
	d.redo = nil
	c.applyInkEdit(edit, true)
}

func (c *notebookCanvas) stepInk(redo bool) {
	d := c.drawing
	if d == nil || d.active {
		return
	}
	from, to := &d.undo, &d.redo
	if redo {
		from, to = to, from
	}
	if len(*from) == 0 {
		return
	}
	last := len(*from) - 1
	edit := (*from)[last]
	*from = slices.Delete(*from, last, last+1)
	*to = append(*to, edit)
	c.applyInkEdit(edit, redo)
}

func (c *notebookCanvas) applyInkEdit(edit notebookInkEdit, forward bool) {
	d := c.drawing
	if edit.erase == forward {
		for _, item := range edit.items {
			c.page.Ink = slices.Delete(c.page.Ink, item.index, item.index+1)
			d.points -= len(item.stroke.Points)
		}
	} else {
		for i := len(edit.items) - 1; i >= 0; i-- {
			item := edit.items[i]
			c.page.Ink = slices.Insert(c.page.Ink, item.index, item.stroke)
			d.points += len(item.stroke.Points)
		}
	}
	c.refreshDrawingToolbar()
	c.changed()
	c.layout()
}

func (c *notebookCanvas) drawingKey(e fego.Event) bool {
	if c.drawing == nil || !c.drawing.mode || e.Kind != fego.KeyDown || e.Alt {
		return false
	}
	if !c.drawingToggle.ContainsFocus() && !c.drawingTools.ContainsFocus() && !c.layer.ContainsFocus() {
		return false
	}
	if e.Key == "Escape" {
		c.toggleDrawing()
		return true
	}
	if !e.Control && !e.Super {
		return false
	}
	switch strings.ToLower(e.Key) {
	case "z":
		c.stepInk(e.Shift)
	case "y":
		c.stepInk(true)
	default:
		return false
	}
	return true
}

func (s notebookStroke) inkHit(from, to notebookInkPoint, radius float32) bool {
	radius += s.Width / 2
	b := s.bounds
	if max(from[0], to[0]) < b.X-radius || min(from[0], to[0]) > b.X+b.W+radius ||
		max(from[1], to[1]) < b.Y-radius || min(from[1], to[1]) > b.Y+b.H+radius {
		return false
	}
	distance := radius * radius
	if len(s.Points) == 1 {
		return inkDistanceSquared(s.Points[0], from, to) <= distance
	}
	for i := 1; i < len(s.Points); i++ {
		a, b := s.Points[i-1], s.Points[i]
		if inkCross(a, b, from)*inkCross(a, b, to) < 0 && inkCross(from, to, a)*inkCross(from, to, b) < 0 ||
			inkDistanceSquared(a, from, to) <= distance || inkDistanceSquared(b, from, to) <= distance ||
			inkDistanceSquared(from, a, b) <= distance || inkDistanceSquared(to, a, b) <= distance {
			return true
		}
	}
	return false
}

func inkCross(a, b, p notebookInkPoint) float32 {
	return (b[0]-a[0])*(p[1]-a[1]) - (b[1]-a[1])*(p[0]-a[0])
}

func inkDistanceSquared(p, a, b notebookInkPoint) float32 {
	dx, dy := b[0]-a[0], b[1]-a[1]
	x, y := p[0]-a[0], p[1]-a[1]
	if size := dx*dx + dy*dy; size > 0 {
		t := min(1, max(0, (x*dx+y*dy)/size))
		x, y = x-t*dx, y-t*dy
	}
	return x*x + y*y
}

func (c *notebookCanvas) paintInk(p *ui.Painter) {
	d, r := c.drawing, p.Bounds()
	for i, s := range c.page.Ink {
		if d.erased[i] {
			continue
		}
		b, pad := s.bounds, s.Width/2
		if b.X+b.W+pad >= c.x && b.X-pad <= c.x+r.W/c.zoom &&
			b.Y+b.H+pad >= c.y && b.Y-pad <= c.y+r.H/c.zoom {
			c.paintStroke(p, s)
		}
	}
	if len(d.live.Points) != 0 {
		c.paintStroke(p, d.live)
	}
}

func (c *notebookCanvas) paintStroke(p *ui.Painter, s notebookStroke) {
	color := ui.RGB(uint8(s.Color>>16), uint8(s.Color>>8), uint8(s.Color))
	width := s.Width * c.zoom
	point := func(i int) notebookInkPoint {
		q := s.Points[i]
		return notebookInkPoint{(q[0] - c.x) * c.zoom, (q[1] - c.y) * c.zoom}
	}
	first := point(0)
	path := &c.drawing.path
	path.Reset()
	if s.Highlight {
		color.A = 96
		if len(s.Points) == 1 {
			p.Rect(ui.Rect{X: first[0] - width/4, Y: first[1] - width/2, W: width / 2, H: width}, color)
			return
		}
		highlightPath(path, len(s.Points), point, width/2)
		p.FillPath(path, color)
		return
	}
	if len(s.Points) == 1 {
		p.Circle(first[0], first[1], width/2, color)
		return
	}
	path.MoveTo(first[0], first[1])
	for i := 1; i+1 < len(s.Points); i++ {
		a, b := point(i), point(i+1)
		path.QuadTo(a[0], a[1], (a[0]+b[0])/2, (a[1]+b[1])/2)
	}
	last := point(len(s.Points) - 1)
	path.LineTo(last[0], last[1])
	p.StrokePath(path, width, color)
}

// Combine the flat-ended segments before blending so a highlighter stroke has even opacity.
func highlightPath(path *ui.Path, count int, point func(int) notebookInkPoint, radius float32) {
	a := point(0)
	var lastX, lastY float32
	for i := 1; i < count; i++ {
		b := point(i)
		dx, dy := b[0]-a[0], b[1]-a[1]
		length := float32(math.Hypot(float64(dx), float64(dy)))
		if length == 0 {
			continue
		}
		nx, ny := -dy*radius/length, dx*radius/length
		path.MoveTo(a[0]+nx, a[1]+ny)
		path.LineTo(a[0]-nx, a[1]-ny)
		path.LineTo(b[0]-nx, b[1]-ny)
		path.LineTo(b[0]+nx, b[1]+ny)
		path.Close()
		cross := lastX*ny - lastY*nx
		if cross > 0 {
			path.MoveTo(a[0], a[1])
			path.LineTo(a[0]-lastX, a[1]-lastY)
			path.LineTo(a[0]-nx, a[1]-ny)
			path.Close()
		} else if cross < 0 {
			path.MoveTo(a[0], a[1])
			path.LineTo(a[0]+nx, a[1]+ny)
			path.LineTo(a[0]+lastX, a[1]+lastY)
			path.Close()
		}
		a, lastX, lastY = b, nx, ny
	}
}
