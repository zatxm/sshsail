package main

import (
	"fmt"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func (c *notebookCanvas) layoutNoteViewport(viewport ui.Rect, initial bool) {
	previousRight := c.pageRight
	c.pageRight, c.pageBottom = 0, 0
	top := float32(1000000)
	include := func(b notebookBlock) {
		top = min(top, float32(b.Y))
		c.pageRight = max(c.pageRight, float32(b.X+b.Width)+16)
		c.pageBottom = max(c.pageBottom, float32(b.Y)+c.blockHeight(b)+16)
	}
	for _, b := range c.page.Blocks {
		include(b)
	}
	if c.draft != nil {
		include(*c.draft)
	}
	for _, stroke := range c.page.Ink {
		b, pad := stroke.bounds, stroke.Width/2
		top = min(top, b.Y-pad)
		c.pageRight = max(c.pageRight, b.X+b.W+pad+16)
		c.pageBottom = max(c.pageBottom, b.Y+b.H+pad+16)
	}
	// Keep the view fixed under the pointer while a block is being moved or resized.
	contracted := c.pageRight < previousRight && c.drag.id == "" && (c.drawing == nil || !c.drawing.mode)
	initialFit := initial && (len(c.page.Blocks) != 0 || len(c.page.Ink) != 0)
	if c.compact && !c.manualZoom && (initialFit || contracted) {
		if initialFit {
			c.y = max(0, top-12)
		} else {
			c.y = max(0, min(c.y, c.pageBottom-viewport.H/c.zoom))
		}
		left := c.pageRight
		for _, b := range c.page.Blocks {
			if float32(b.Y) < c.y+viewport.H/c.zoom {
				left = min(left, float32(b.X))
			}
		}
		for _, stroke := range c.page.Ink {
			if stroke.bounds.Y-stroke.Width/2 < c.y+viewport.H/c.zoom {
				left = min(left, stroke.bounds.X-stroke.Width/2)
			}
		}
		left = max(0, left-12)
		zoom := max(.35, min(1, viewport.W/max(1, c.pageRight-left)))
		if initialFit || zoom > c.zoom {
			c.x = left
		}
		c.zoom = zoom
		c.zoomTag.SetText(fmt.Sprintf("%.0f%%", c.zoom*100))
	}
	if c.compact || contracted {
		c.x = max(0, min(c.x, c.pageRight-viewport.W/c.zoom))
	}
	if c.compact {
		c.y = max(0, min(c.y, c.pageBottom-viewport.H/c.zoom))
	}
	c.horizontalBar.Refresh()
}

func (c *notebookCanvas) revealBlock(b notebookBlock) {
	r := c.lastViewport
	w, h := r.W/c.zoom, r.H/c.zoom
	x, y := float32(b.X), float32(b.Y)
	if x < c.x || x+min(float32(b.Width), w) > c.x+w {
		c.x = max(0, x-8/c.zoom)
	}
	if y < c.y || y+min(c.blockHeight(b), h) > c.y+h {
		c.y = max(0, y-8/c.zoom)
	}
}

const (
	notebookScrollInset = 4
	notebookThumbMin    = 28
)

func (c *notebookCanvas) horizontalBarMetrics(width float32) (start, size, limit float32) {
	length := max(0, width-2*notebookScrollInset)
	viewport := c.lastViewport.W / c.zoom
	limit = c.pageRight - viewport
	if limit <= 0 || length <= 0 {
		return 0, length, 0
	}
	size = min(length, max(notebookThumbMin, length*viewport/c.pageRight))
	return min(c.x, limit) / limit * (length - size), size, limit
}

func (c *notebookCanvas) newHorizontalBar() *ui.Element {
	return ui.Canvas(1, 10, func(p *ui.Painter) {
		r := p.Bounds()
		start, size, limit := c.horizontalBarMetrics(r.W)
		if limit <= 0 {
			return
		}
		ink := ui.Light.Muted
		ink.A = 104
		if c.drag.mode == "scroll-x" {
			ink.A = 180
		}
		p.RoundRect(ui.Rect{X: notebookScrollInset + start, Y: (r.H - 3) / 2, W: size, H: 3}, 1.5, ink)
	}).Height(10).FillWidth()
}

func (c *notebookCanvas) horizontalBarPointer(e fego.Event) bool {
	if c.drag.mode != "scroll-x" && e.Kind != fego.PointerDown {
		return false
	}
	scale := c.scale()
	x, y := e.X/scale, e.Y/scale
	bar := c.horizontalBar.Bounds()
	start, size, limit := c.horizontalBarMetrics(bar.W)
	at := x - bar.X - notebookScrollInset
	switch e.Kind {
	case fego.PointerDown:
		if e.Button != 1 || limit <= 0 || !tabElementHit(c.horizontalBar, x, y) {
			return false
		}
		grab := size / 2
		if at >= start && at < start+size {
			grab = at - start
		}
		c.drag = notebookDrag{mode: "scroll-x", x: grab}
	case fego.PointerCancel:
		c.drag = notebookDrag{}
		c.horizontalBar.Refresh()
		return true
	case fego.Scroll:
		return true
	}
	c.x = max(0, min(1, (at-c.drag.x)/max(1, bar.W-2*notebookScrollInset-size))) * limit
	if e.Kind == fego.PointerUp {
		c.drag = notebookDrag{}
	}
	c.layout()
	return true
}
